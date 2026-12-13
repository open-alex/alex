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

func TestGoalOverviewReadOnly(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	scope := domain.DefaultAuthScope()
	space := domain.SeedDefaultSpaceID
	db := filepath.Join(t.TempDir(), "goals.db")
	metrics := obs.NewMetrics()
	var srv *Server
	open := func() {
		st, err := sqlite.Open(ctx, db, metrics)
		if err != nil {
			t.Fatal(err)
		}
		srv = &Server{store: st, engine: engine.NewService(st, metrics)}
	}
	closeDB := func() {
		srv.engine.Close()
		if err := srv.store.Close(); err != nil {
			t.Fatal(err)
		}
	}
	open()
	defer closeDB()
	get := func(who domain.AuthScope, sp, query string, want int) []openapi.GoalRevision {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, "GET", "/api/v1/spaces/"+sp+"/goals"+query, nil)
		req.SetPathValue("space", sp)
		w := httptest.NewRecorder()
		srv.handleGoals(w, req, who)
		if w.Code != want || strings.Contains(w.Body.String(), "NEVER_EXPOSE") {
			t.Fatal("response", w.Code, want)
		}
		var rows []openapi.GoalRevision
		if want == 200 {
			if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil {
				t.Fatal(err)
			}
		}
		return rows
	}
	overview := func() map[string]openapi.GoalRevision {
		out := map[string]openapi.GoalRevision{}
		for _, row := range get(scope, space, "", 200) {
			out[row.Name] = row
		}
		return out
	}
	change := func(key string, cs ...domain.GoalChange) {
		t.Helper()
		if err := srv.engine.ChangeGoals(ctx, scope, space, key, cs); err != nil {
			t.Fatal(key, err)
		}
	}
	if len(overview()) != 0 {
		t.Fatal("expected empty workspace")
	}
	origin, err := srv.engine.CreateThread(ctx, scope, engine.CreateThreadInput{SpaceID: space, Title: "原始记录"})
	if err != nil {
		t.Fatal(err)
	}
	proof, err := srv.engine.CreateThread(ctx, scope, engine.CreateThreadInput{SpaceID: space, Title: "证据记录"})
	if err != nil {
		t.Fatal(err)
	}
	change("vision", domain.GoalChange{Action: "vision", Name: "可靠交接"})
	vision := overview()["可靠交接"].Id
	for _, name := range []string{"稳定性", "上手", "发布"} {
		change(name, domain.GoalChange{Action: "create", Name: name, Vision: vision, Standard: "逐条验证", Next: "核实差异", Due: "2035-01-01", Thread: origin.ID})
	}
	before := overview()
	if len(before) != 4 {
		t.Fatal("wrong goal count")
	}
	for _, g := range before {
		if g.Status != "vision" && (g.Matter != "" || g.Work == nil || g.Work.Execution != nil || g.Work.OriginThread != origin.ID) {
			t.Fatal("invented work", g.Name)
		}
	}
	m, err := srv.engine.CreateMatter(ctx, scope, engine.CreateMatterInput{Title: "合成事项", SpaceID: space, SourceChannel: "web"})
	if err != nil {
		t.Fatal(err)
	}
	change("evidence", domain.GoalChange{Action: "progress", Id: before["稳定性"].Id, Version: 1, Next: "复测", Note: "保留旧证据", Evidence: "旧标准记录", Thread: proof.ID},
		domain.GoalChange{Action: "progress", Id: before["上手"].Id, Version: 1, Next: "重新核对", Note: "历史核对", Evidence: "过期样本", Expires: "2001-01-01", Thread: proof.ID, Matter: m.ID},
		domain.GoalChange{Action: "progress", Id: before["发布"].Id, Version: 1, Next: "核实范围", Note: "共用来源", Blocker: "依赖授权", Matter: m.ID})
	change("standard", domain.GoalChange{Action: "edit", Id: before["稳定性"].Id, Version: 2, Next: "重新验证", Standard: "新的范围", Reason: "范围修订", Due: "2035-01-01"})
	now := time.Now().UTC()
	if err := srv.store.Nodes().UpsertNode(ctx, scope, domain.Node{ID: "fixture", State: domain.NodeStateOnline, CapacitySlots: 1}); err != nil {
		t.Fatal(err)
	}
	hub := NodeHub{store: srv.store, metrics: metrics}
	record := func(state domain.RunState, at time.Time) string {
		step := domain.Step{ID: domain.NewID(), MatterID: m.ID, Name: "NEVER_EXPOSE", Prompt: "NEVER_EXPOSE", State: domain.StepStateRunning, CreatedAt: at, UpdatedAt: at}
		if err := srv.store.Runs().CreateStep(ctx, scope, step); err != nil {
			t.Fatal(err)
		}
		r := domain.Run{ID: domain.NewID(), StepID: step.ID, MatterID: m.ID, State: domain.RunStateQueued, NodeID: "fixture", HarnessInstanceID: "mock", CreatedAt: at, UpdatedAt: at}
		if err := srv.store.Runs().CreateRun(ctx, scope, r); err != nil {
			t.Fatal(err)
		}
		ev := &nodepb.RunJournalEvent{RunId: r.ID, Kind: "terminal", Terminal: true, TerminalState: string(state), CostUsd: 0.125, Seq: 1, Summary: "NEVER_EXPOSE"}
		for _, seq := range []int64{1, 2} {
			ev.Seq = seq
			if err := hub.ingestRunJournalEvent(ctx, scope, "fixture", ev, func(context.Context, *nodepb.Envelope) error { return nil }); err != nil {
				t.Fatal(err)
			}
		}
		return r.ID
	}
	first := record(domain.RunStateSucceeded, now.Add(-time.Minute))
	success := overview()["发布"]
	if success.Status == "done" || success.Work.Execution == nil || success.Work.Execution.State != "succeeded" || success.Work.Execution.RunId != first {
		t.Fatal("run success promoted or missing")
	}
	last := record(domain.RunStateFailedFatal, now)
	if err := srv.store.Gates().CreateGate(ctx, scope, domain.Gate{ID: domain.NewID(), MatterID: m.ID, SpaceID: space, ThreadID: m.ThreadID, Kind: domain.GateKindHumanQuestion, State: domain.GateStateOpen, Title: "NEVER_EXPOSE", Summary: "NEVER_EXPOSE"}); err != nil {
		t.Fatal(err)
	}
	closeDB()
	open()
	for range 3 {
		rows := overview()
		if len(rows) != 4 || rows["稳定性"].Evidence != "" || rows["稳定性"].Matter != "" {
			t.Fatal("old evidence counted")
		}
		old := get(scope, space, "?goal="+before["稳定性"].Id, 200)
		if len(old) != 3 || old[1].Evidence != "旧标准记录" || old[1].ProofSource != proof.ID || old[1].Work != nil {
			t.Fatal("history changed")
		}
		for _, name := range []string{"上手", "发布"} {
			g := rows[name]
			if g.Work == nil || g.Work.Execution == nil || g.Work.Execution.RunId != last || g.Work.Execution.State != "failed_fatal" || g.Work.PendingGates != 1 || g.Work.GateState != "open" || g.Work.MatterThread != m.ThreadID || g.Work.OriginThread != origin.ID {
				t.Fatal("work mismatch", name, g.Work)
			}
		}
		if rows["上手"].Expires != "2001-01-01" || rows["上手"].ProofSource != proof.ID {
			t.Fatal("proof missing")
		}
	}
	foreign := scope
	foreign.UserID = "someone-else"
	get(foreign, space, "", 403)
	if _, err := srv.engine.CreateSpace(ctx, scope, engine.CreateSpaceInput{ID: "other", Name: "其他"}); err != nil {
		t.Fatal(err)
	}
	if len(get(scope, "other", "", 200)) != 0 {
		t.Fatal("cross-space")
	}
	for _, test := range []struct {
		principal domain.AuthScope
		space     string
	}{{scope, "other"}, {foreign, space}} {
		work, err := srv.store.Goals().GoalWork(ctx, test.principal, test.space, map[string]string{before["上手"].Id: m.ID}, now)
		if err != nil || len(work) != 0 {
			t.Fatal("scope leak", err)
		}
	}
	runs, err := srv.store.Runs().ListRunsByMatter(ctx, scope, m.ID)
	if err != nil || len(runs) != 2 {
		t.Fatal("unexpected dispatch", err)
	}
	spent, err := srv.store.Runs().SumSpentSince(ctx, scope, time.Time{})
	if err != nil || spent != 0.25 {
		t.Fatal("duplicate cost", spent, err)
	}
	actual, err := srv.store.Matters().GetMatter(ctx, scope, m.ID)
	if err != nil || actual.SpentUSD != 0.25 {
		t.Fatal("matter charge", actual.SpentUSD, err)
	}
	gates, err := srv.store.Gates().ListOpenGates(ctx, scope, space, 10)
	if err != nil || len(gates) != 1 {
		t.Fatal("approval changed", err)
	}
	tasks, err := srv.store.Outbox().LeaseDueOutbox(ctx, now.Add(time.Hour), time.Minute, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range tasks {
		if task.Topic == engine.OutboxTopicNodeStartRun {
			t.Fatal("unexpected launch")
		}
	}

	earlier := now.Add(-time.Hour)
	step := domain.Step{ID: domain.NewID(), MatterID: m.ID, Name: "parallel", State: domain.StepStateRunning, CreatedAt: earlier, UpdatedAt: earlier}
	if err := srv.store.Runs().CreateStep(ctx, scope, step); err != nil {
		t.Fatal(err)
	}
	r := domain.Run{ID: domain.NewID(), MatterID: m.ID, StepID: step.ID, State: domain.RunStateRunning, CreatedAt: earlier, UpdatedAt: now}
	if err := srv.store.Runs().CreateRun(ctx, scope, r); err != nil {
		t.Fatal(err)
	}
	hub.store = srv.store
	last = record(domain.RunStateSucceeded, time.Now())
	w := overview()["发布"].Work
	if w.ActiveRunStates == nil || len(*w.ActiveRunStates) != 1 || (*w.ActiveRunStates)[0] != "running" || w.Execution.RunId != last {
		t.Fatal("lost parallel execution or latest receipt")
	}
}
