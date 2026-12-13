package server

import (
	"context"
	"encoding/json/v2"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/api/gen/nodepb"
	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/sqlite"
)

func TestGoalRoutedReload(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	scope := domain.DefaultAuthScope()
	space := domain.SeedDefaultSpaceID
	path := filepath.Join(t.TempDir(), "hub.db")
	metrics := obs.NewMetrics()
	open := func() *sqlite.Store {
		st, err := sqlite.Open(ctx, path, metrics)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	st := open()
	svc := engine.NewService(st, metrics)
	now := time.Now()
	if err := st.Nodes().UpsertNode(ctx, scope, domain.Node{ID: "local", Name: "Local", State: domain.NodeStateOnline, CapacitySlots: 2, HarnessInstances: []string{"codex"}, LastHeartbeatAt: &now}); err != nil {
		t.Fatal(err)
	}
	th, err := svc.CreateThread(ctx, scope, engine.CreateThreadInput{Title: "复核", SpaceID: space, SourceChannel: "frontdesk"})
	if err != nil {
		t.Fatal(err)
	}
	hub := NodeHub{store: st, metrics: metrics}
	var mainID string
	answers := []string{strings.Repeat("长", maxSSEEventTextRunes+9) + "尾部证据", "待审批，未完成"}
	var queuedID string
	for i, body := range answers {
		res, err := svc.SendFrontDeskMessage(ctx, scope, engine.SendFrontDeskInput{TargetThreadID: th.ID, SpaceID: space, Prompt: "核对", SourceChannel: "web", Origin: "web", HarnessInstanceID: "codex"})
		if err != nil || res.Run == nil {
			t.Fatal(err)
		}
		if i == 1 {
			queued, err := svc.SendFrontDeskMessage(ctx, scope, engine.SendFrontDeskInput{TargetThreadID: th.ID, SpaceID: space, Prompt: "排队复核", SourceChannel: "web", Origin: "web", HarnessInstanceID: "codex"})
			if err != nil || !queued.Queued || queued.Turn == nil {
				t.Fatal(err, "missing queued receipt")
			}
			queuedID = queued.Turn.ID
			active := Server{store: st, engine: svc}
			detail := readExecutionDetail(t, &active, scope, queued.MainThreadID)
			last := detail.Turns[len(detail.Turns)-1]
			if last.Id != queuedID || last.Execution == nil || last.Execution.State != "queued" || last.Execution.RunId != "" {
				t.Fatal("queue mixed with active run", last.Execution)
			}
		}
		mainID = res.MainThreadID
		emit := func(seq int64, kind, payload string) {
			t.Helper()
			ev := &nodepb.RunJournalEvent{Seq: seq, Kind: kind, RunId: res.Run.ID, PayloadJson: []byte(payload), Summary: "仅摘要", Terminal: kind == "terminal"}
			if ev.Terminal {
				ev.TokensIn = 100
				ev.CacheReadTokens = new(int64(65))
				ev.CacheWriteTokens = new(int64(0))
				ev.CostUsd = 0.125
			}
			if err := hub.ingestRunJournalEvent(ctx, scope, "local", ev, func(context.Context, *nodepb.Envelope) error { return nil }); err != nil {
				t.Fatal(err)
			}
		}
		emit(1, "message", `{"item":{"type":"agent_message","text":"尚在检查，这是长进度信息"}}`)
		emit(2, "tool_call", `{"item":{"type":"command_execution","text":"TOOL_PRIVATE"}}`)
		pending, err := st.Threads().GetTurn(ctx, scope, res.Run.TurnID)
		if err != nil || pending.AssistantText != "" {
			t.Fatal("tool progress persisted as final", err)
		}
		if i == 0 {
			emit(3, "message", `{"item":{"type":"agent_message","text":"`+body+`"}}`)
			emit(4, "terminal", `{"type":"turn.completed"}`)
		} else {
			emit(3, "terminal", `{"result":"`+body+`"}`)
		}
		emit(3, "terminal", "{}")
		emit(5, "terminal", "{}")
		loaded, err := st.Runs().GetRun(ctx, scope, res.Run.ID)
		dto := toRunDTO(loaded)
		if err != nil || loaded.TokensIn != 100 || loaded.CostUSD != 0.125 || dto.CacheReadTokens == nil || *dto.CacheReadTokens != 65 || dto.CacheWriteTokens == nil || *dto.CacheWriteTokens != 0 || loaded.LastAckedSeq == 5 {
			t.Fatal("duplicate terminal usage", err, loaded.TokensIn)
		}
	}
	runs, err := st.Runs().ListRunsByThread(ctx, scope, th.ID)
	if err != nil || len(runs) != 2 {
		t.Fatal(err, len(runs))
	}
	svc.OnRunTerminal(ctx, scope, runs[1], nil)
	runs, err = st.Runs().ListRunsByThread(ctx, scope, th.ID)
	if err != nil || len(runs) != 3 {
		t.Fatal(err, len(runs))
	}
	if err := hub.ingestRunJournalEvent(ctx, scope, "local", &nodepb.RunJournalEvent{RunId: runs[2].ID, Seq: 1, Kind: "terminal", Terminal: true, PayloadJson: []byte(`{"result":"排队结果"}`)}, func(context.Context, *nodepb.Envelope) error { return nil }); err != nil {
		t.Fatal(err)
	}
	answers = append(answers, "排队结果")
	// A driver may persist a body before its stream fails. A later progress
	// heartbeat must not replace the time of the last substantive event.
	interrupted, err := svc.SendFrontDeskMessage(ctx, scope, engine.SendFrontDeskInput{TargetThreadID: th.ID, SpaceID: space, Prompt: "断流复核", SourceChannel: "web", Origin: "web", HarnessInstanceID: "codex"})
	if err != nil || interrupted.Run == nil {
		t.Fatal("interrupted", err)
	}
	if err := st.Runs().TransitionRunState(ctx, scope, interrupted.Run.ID, domain.RunStateQueued, domain.RunStateDispatching, domain.RunPatch{UpdatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	evidence := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	for i, kind := range []string{"started", "tool_call", "progress", "message", "terminal"} {
		ev := &nodepb.RunJournalEvent{RunId: interrupted.Run.ID, Seq: int64(i + 1), Kind: kind, OccurredAtUnixNs: evidence.Add(time.Duration(i) * time.Second).UnixNano()}
		switch kind {
		case "tool_call":
			ev.Summary = "command_execution [completed]: TOOL_PRIVATE"
		case "progress":
			ev.Summary = "heartbeat"
		case "message":
			ev.PayloadJson = []byte(`{"item":{"type":"agent_message","text":"断流前的正文"}}`)
		case "terminal":
			ev.Terminal = true
			ev.TerminalState = string(domain.RunStateFailedFatal)
			ev.ErrorCode = "execution_failed"
			ev.ErrorMessage = "TOOL_PRIVATE"
		}
		if err := hub.ingestRunJournalEvent(ctx, scope, "local", ev, func(context.Context, *nodepb.Envelope) error { return nil }); err != nil {
			t.Fatal(err)
		}
		if kind == "progress" {
			active := Server{store: st, engine: svc}
			detail := readExecutionDetail(t, &active, scope, mainID)
			h := detail.Turns[len(detail.Turns)-1].Execution
			if h == nil || h.State != "running" || h.Activity != "command" || h.ActivityAt == nil || !h.ActivityAt.Equal(evidence.Add(time.Second)) || h.RunId != interrupted.Run.ID {
				t.Fatal("activity", h)
			}
			for _, r := range detail.Runs {
				if domain.IsActiveRunState(domain.RunState(r.State)) {
					t.Fatal("idle main inherited target run")
				}
			}
			if detail.Turns[0].Execution == nil || detail.Turns[0].Execution.State != "succeeded" {
				t.Fatal("old receipt changed")
			}
			from := domain.RunStateRunning
			for _, to := range []domain.RunState{domain.RunStateAwaitingApproval, domain.RunStateOutcomeUnknown} {
				if err := st.Runs().TransitionRunState(ctx, scope, interrupted.Run.ID, from, to, domain.RunPatch{UpdatedAt: time.Now()}); err != nil {
					t.Fatal(err)
				}
				refreshed := readExecutionDetail(t, &active, scope, mainID)
				hint := refreshed.Turns[len(refreshed.Turns)-1].Execution
				if hint == nil || hint.State != string(to) || hint.ActivityAt == nil || !hint.ActivityAt.Equal(*h.ActivityAt) {
					t.Fatal("status conflict", hint)
				}
				from = to
			}
		}
	}
	answers = append(answers, "断流前的正文")
	svc.Close()
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st = open()
	defer func() {
		if err := st.Close(); err != nil {
			t.Error(err)
		}
	}()
	srv := Server{store: st, engine: engine.NewService(st, metrics)}
	defer srv.engine.Close()
	foreign := scope
	foreign.UserID = "another"
	for _, tc := range []struct {
		scope domain.AuthScope
		space string
	}{{foreign, space}, {scope, "other"}} {
		hints, hErr := st.Threads().ExecutionHints(ctx, tc.scope, tc.space, []string{interrupted.Run.ID})
		if hErr != nil || len(hints) != 0 {
			t.Fatal("cross-scope hint", hErr)
		}
		replies, err := st.Threads().RoutedReplies(ctx, tc.scope, tc.space, mainID, []string{queuedID})
		if err != nil || len(replies) != 0 {
			t.Fatal("cross-scope reply", err)
		}
	}
	for _, id := range []string{mainID, th.ID, mainID} {
		thread, err := st.Threads().GetThread(ctx, scope, id)
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		srv.writeThreadDetail(ctx, rec, scope, thread)
		var detail openapi.ThreadDetailResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil || len(detail.Turns) != len(answers) {
			t.Fatalf("reload %d %v %d", rec.Code, err, len(detail.Turns))
		}
		for i, turn := range detail.Turns {
			if i == len(answers)-1 {
				h := turn.Execution
				if id == th.ID {
					h = detail.Runs[len(detail.Runs)-1].Execution
				}
				if h == nil || h.State != "failed_fatal" || h.Activity != "run.message" || h.FinishedAt == nil || h.RunId != interrupted.Run.ID || h.ThreadId != th.ID {
					t.Fatal("lost failure", h)
				}
			}
			if turn.AssistantText != answers[i] {
				t.Fatalf("main=%t got %d bytes, want %d", id == mainID, len(turn.AssistantText), len(answers[i]))
			}
		}
		if strings.Contains(rec.Body.String(), "TOOL_PRIVATE") {
			t.Fatal("raw tool leak")
		}
	}
}

func readExecutionDetail(t *testing.T, s *Server, scope domain.AuthScope, id string) openapi.ThreadDetailResponse {
	t.Helper()
	thread, err := s.store.Threads().GetThread(t.Context(), scope, id)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	s.writeThreadDetail(t.Context(), rec, scope, thread)
	var detail openapi.ThreadDetailResponse
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &detail) != nil || strings.Contains(rec.Body.String(), "TOOL_PRIVATE") {
		t.Fatal("unsafe detail", rec.Code)
	}
	return detail
}
