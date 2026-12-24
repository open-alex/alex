package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

func TestMissionSingleFlightFIFOMailbox(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	ag, _, err := h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	m, _, err := h.Store().CreateMission(ctx, domain.Mission{
		AgentID: ag.ID,
		Title:   "Ship Wave 1",
	}, "Complete Wave 1", []string{"no schema bump"}, []string{"M1"}, "owner")
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var dispatched []string
	seq := 0
	h.missionDispatchFn = func(_ context.Context, req SendRequest) (SendResult, error) {
		mu.Lock()
		defer mu.Unlock()
		seq++
		dispatched = append(dispatched, req.Prompt)
		return SendResult{
			ThreadID:  domain.ThreadID(fmt.Sprintf("thr_m_%d", seq)),
			SessionID: domain.SessionID(fmt.Sprintf("ses_m_%d", seq)),
		}, nil
	}

	r1, err := h.InstructMission(ctx, m.ID, MissionInstructRequest{Instruction: "step 1", AuthorID: "owner"})
	if err != nil || !r1.Dispatched || r1.SendResult.SessionID != "ses_m_1" {
		t.Fatalf("expected step 1 dispatched immediately, got %+v err=%v", r1, err)
	}
	r2, err := h.InstructMission(ctx, m.ID, MissionInstructRequest{Instruction: "step 2", AuthorID: "owner"})
	if err != nil || r2.Dispatched || r2.Item.Status != "pending" {
		t.Fatalf("expected step 2 queued pending (single-flight), got %+v err=%v", r2, err)
	}
	r3, err := h.InstructMission(ctx, m.ID, MissionInstructRequest{Instruction: "step 3", AuthorID: "owner"})
	if err != nil || r3.Dispatched || r3.QueueDepth != 3 {
		t.Fatalf("expected step 3 queued depth=3, got %+v err=%v", r3, err)
	}

	// Complete step 1 -> step 2 dispatches automatically.
	h.onMissionTurnFinished(ctx, m.ID, "ses_m_1", false, "")
	mu.Lock()
	if len(dispatched) != 2 {
		mu.Unlock()
		t.Fatalf("expected 2 dispatched after step 1 done, got %d", len(dispatched))
	}
	mu.Unlock()

	// Complete step 2 -> step 3 dispatches automatically.
	h.onMissionTurnFinished(ctx, m.ID, "ses_m_2", false, "")
	h.onMissionTurnFinished(ctx, m.ID, "ses_m_3", false, "")

	items, err := h.Store().ListMissionMailbox(ctx, m.ID)
	if err != nil || len(items) != 3 {
		t.Fatalf("expected 3 mailbox items, got %d err=%v", len(items), err)
	}
	for i, it := range items {
		want := fmt.Sprintf("step %d", i+1)
		if it.Instruction != want || it.Status != "done" {
			t.Fatalf("item[%d] expected instruction=%q status=done, got %+v", i, want, it)
		}
	}
}

func TestMissionAutoPauseAfterThreeConsecutiveFailuresG06(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	ag, _, err := h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	m, _, err := h.Store().CreateMission(ctx, domain.Mission{
		AgentID: ag.ID,
		Title:   "Flaky Mission",
	}, "Initial goal", nil, nil, "owner")
	if err != nil {
		t.Fatal(err)
	}

	sub, unsub := h.Bus().Subscribe()
	defer unsub()

	failCount := 0
	h.missionDispatchFn = func(_ context.Context, _ SendRequest) (SendResult, error) {
		failCount++
		return SendResult{}, errors.New("node offline")
	}

	// Failure 1 -> active.
	res1, err := h.InstructMission(ctx, m.ID, MissionInstructRequest{Instruction: "try 1"})
	if err != nil || res1.Item.Status != "failed" || res1.Mission.Status != domain.MissionActive {
		t.Fatalf("try 1 unexpected: %+v err=%v", res1, err)
	}
	// Failure 2 -> active.
	res2, err := h.InstructMission(ctx, m.ID, MissionInstructRequest{Instruction: "try 2"})
	if err != nil || res2.Item.Status != "failed" || res2.Mission.Status != domain.MissionActive {
		t.Fatalf("try 2 unexpected: %+v err=%v", res2, err)
	}
	// Success resets consecutive failures to 0.
	_, paused, err := h.Store().RecordMissionOutcome(ctx, m.ID, false, MissionMaxConsecutiveFailures)
	if err != nil || paused {
		t.Fatalf("reset outcome failed: paused=%v err=%v", paused, err)
	}
	// Now 3 consecutive failures -> auto-paused!
	for i := 1; i <= 3; i++ {
		res, err := h.InstructMission(ctx, m.ID, MissionInstructRequest{Instruction: fmt.Sprintf("fail %d", i)})
		if err != nil {
			t.Fatalf("fail %d error: %v", i, err)
		}
		if i < 3 && res.Mission.Status != domain.MissionActive {
			t.Fatalf("expected active on fail %d, got %s", i, res.Mission.Status)
		}
		if i == 3 && res.Mission.Status != MissionPausedStatus {
			t.Fatalf("expected paused on fail 3, got %s", res.Mission.Status)
		}
	}

	if failCount != 5 {
		t.Fatalf("expected 5 total dispatch attempts, got %d", failCount)
	}
	var gotPausedEvent bool
	for drain := true; drain; {
		select {
		case ev := <-sub:
			if ev.Type == "mission.paused" {
				gotPausedEvent = true
			}
		default:
			drain = false
		}
	}
	if !gotPausedEvent {
		t.Fatal("expected mission.paused event after 3 consecutive failures")
	}
	// HTTP POST /api/v1/missions/{id}/instruct without resume=true MUST return 409 Conflict.
	handler := h.Handler()
	reqConflict := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/missions/"+string(m.ID)+"/instruct", bytes.NewBufferString(`{"instruction":"keep going"}`))
	recConflict := httptest.NewRecorder()
	handler.ServeHTTP(recConflict, reqConflict)
	if recConflict.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict on paused mission, got %d %s", recConflict.Code, recConflict.Body.String())
	}

	// Switch dispatch to healthy and resume=true + revise goal via HTTP endpoint.
	h.missionDispatchFn = func(_ context.Context, _ SendRequest) (SendResult, error) {
		return SendResult{ThreadID: "thr_ok", SessionID: "ses_ok"}, nil
	}
	reqResume := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/missions/"+string(m.ID)+"/instruct", bytes.NewBufferString(`{"instruction":"resume work","goal":"Revised goal v2","reason":"owner unblocked","resume":true}`))
	asOwner(reqResume)
	recResume := httptest.NewRecorder()
	handler.ServeHTTP(recResume, reqResume)
	if recResume.Code != http.StatusOK {
		t.Fatalf("expected 200 on resume instruct, got %d %s", recResume.Code, recResume.Body.String())
	}
	var out MissionInstructResult
	if err := json.Unmarshal(recResume.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !out.Dispatched || out.Mission.Status != domain.MissionActive || out.Revision == nil || out.Revision.RevisionNo != 2 {
		t.Fatalf("unexpected resume response: %+v", out)
	}

	// Verify GET /api/v1/missions/{id} exposes mailbox and consecutive_failures=0.
	reqGet := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/v1/missions/"+string(m.ID), nil)
	recGet := httptest.NewRecorder()
	handler.ServeHTTP(recGet, reqGet)
	if recGet.Code != http.StatusOK {
		t.Fatalf("GET mission failed: %d", recGet.Code)
	}
	var detail struct {
		ConsecutiveFailures int                      `json:"consecutive_failures"`
		Mailbox             []map[string]any         `json:"mailbox"`
		Revisions           []domain.MissionRevision `json:"revisions"`
	}
	if err := json.Unmarshal(recGet.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.ConsecutiveFailures != 0 || len(detail.Mailbox) != 6 || len(detail.Revisions) != 2 {
		t.Fatalf("unexpected mission detail: failures=%d mailbox=%d revs=%d", detail.ConsecutiveFailures, len(detail.Mailbox), len(detail.Revisions))
	}
}

func TestRecoverMissionMailboxes(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	ag, _, _ := h.EnsureDefaults(ctx)
	m, _, _ := h.Store().CreateMission(ctx, domain.Mission{AgentID: ag.ID, Title: "Crash Recovery"}, "Goal", nil, nil, "owner")

	item, _, err := h.Store().EnqueueMissionMailbox(ctx, m.ID, store.MissionMailboxItem{Instruction: "orphaned step"})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := h.Store().ClaimNextMissionMailboxItem(ctx, m.ID)
	if err != nil || claimed == nil || claimed.ID != item.ID || claimed.Status != "in_flight" {
		t.Fatalf("expected claimed in_flight item, got %+v err=%v", claimed, err)
	}
	// Single-flight blocks second claim while in_flight.
	if blocked, err := h.Store().ClaimNextMissionMailboxItem(ctx, m.ID); err != nil || blocked != nil {
		t.Fatalf("expected nil while in_flight, got %+v err=%v", blocked, err)
	}
	req := MissionInstructRequest{Instruction: "second", RequestID: "retry-after-restart"}
	pending, err := h.InstructMission(ctx, m.ID, req)
	if err != nil || pending.Dispatched {
		t.Fatalf("enqueue behind active run: %+v err=%v", pending, err)
	}
	n, err := h.RecoverMissionMailboxes(ctx)
	if err != nil || n != 1 {
		t.Fatalf("expected 1 recovered item, got n=%d err=%v", n, err)
	}
	again, err := h.InstructMission(ctx, m.ID, req)
	if err != nil || again.Item.ID != pending.Item.ID || again.Dispatched {
		t.Fatalf("retry must find pending receipt under review: %+v err=%v", again, err)
	}
	if _, err := h.InstructMission(ctx, m.ID, MissionInstructRequest{Instruction: "new"}); !errors.Is(err, store.ErrMissionReview) {
		t.Fatalf("must block new work during review: %v", err)
	}
	reclaimed, err := h.Store().ClaimNextMissionMailboxItem(ctx, m.ID)
	if !errors.Is(err, store.ErrMissionReview) || reclaimed != nil {
		t.Fatalf("ambiguous execution must block redispatch, got %+v err=%v", reclaimed, err)
	}
}

func (h *Hub) onMissionTurnFinished(ctx context.Context, mid domain.MissionID, sid domain.SessionID, failed bool, reason string) {
	status := "done"
	if failed {
		status = "failed"
	}
	_ = h.finishMission(ctx, mid, sid, "", status, reason)
	_, _, _ = h.DispatchNextMissionItem(ctx, mid)
}
