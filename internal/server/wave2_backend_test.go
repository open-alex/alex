package server_test

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/server"
	"github.com/open-alex/alex/internal/store/fsroot"
	"github.com/open-alex/alex/internal/store/sqlite"
	"github.com/open-alex/alex/internal/vault"
)

func TestWave2BackendLiveWorkDeferGateSubgoalCriteriaAndBrainForget(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	scope := domain.DefaultAuthScope()
	homeDir := t.TempDir()
	home, err := fsroot.ResolveHome(homeDir)
	if err != nil {
		t.Fatalf("ResolveHome: %v", err)
	}
	hubRoot, err := home.OpenHub("default", true)
	if err != nil {
		t.Fatalf("OpenHub: %v", err)
	}
	t.Cleanup(func() { _ = hubRoot.Close() })

	dbPath := filepath.Join(homeDir, "hubs", "default", "db", "alex.db")
	metrics := obs.NewMetrics()
	st, err := sqlite.Open(ctx, dbPath, metrics)
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	auth := vault.NewAuthService(st.Auth())
	tok, err := auth.IssueAccessToken(ctx, scope, "test-wave2", []string{vault.ScopeAPIFull}, time.Hour)
	if err != nil {
		t.Fatalf("IssueAccessToken: %v", err)
	}
	sag2Idx, err := sqlite.OpenSAG2(ctx, hubRoot.SAG2DBPath())
	if err != nil {
		t.Fatalf("OpenSAG2: %v", err)
	}
	t.Cleanup(func() { _ = sag2Idx.Close() })
	eng := engine.NewService(st, metrics)
	t.Cleanup(eng.Close)
	srv := server.New(server.Config{
		HubID:      "default",
		ListenAddr: "127.0.0.1:0",
		SAG2Index:  sag2Idx,
	}, hubRoot, st, eng, auth, metrics, obs.NewLocalTracer(64))
	t.Cleanup(srv.Close)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	doReq := func(method, path string, body any) *http.Response {
		t.Helper()
		var buf bytes.Buffer
		if body != nil {
			b, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			buf.Write(b)
		}
		req, err := http.NewRequestWithContext(ctx, method, ts.URL+path, &buf)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	// 1. Subgoal blocking rule + metric editing + LiveWork verified N/M.
	due := time.Now().UTC().AddDate(0, 1, 0).Format(time.DateOnly)
	if err := eng.ChangeGoals(ctx, scope, domain.SeedDefaultSpaceID, "g-init-1", []domain.GoalChange{{
		Action:   "create",
		Name:     "发布稳定版",
		Standard: "完成核心回归\n指标达标",
		Next:     "运行压测",
		Due:      due,
		Kind:     "KPI",
		Metrics:  []domain.GoalMetric{{Name: "命中率", Unit: "%", Direction: "up", Baseline: 40, Current: 60, Target: 80}},
	}}); err != nil {
		t.Fatalf("create parent goal: %v", err)
	}
	goals, _, err := eng.GoalOverview(ctx, scope, domain.SeedDefaultSpaceID)
	if err != nil || len(goals) != 1 {
		t.Fatalf("list parent goal: %v len=%d", err, len(goals))
	}
	parent := goals[0]

	// Create an unfinished child goal NOT listed in parent's Standard.
	if err := eng.ChangeGoals(ctx, scope, domain.SeedDefaultSpaceID, "g-child-1", []domain.GoalChange{{
		Action:   "create",
		Parent:   parent.Id,
		Name:     "附加文档润色",
		Standard: "补充示例",
		Next:     "写完 FAQ",
		Due:      due,
	}}); err != nil {
		t.Fatalf("create child goal: %v", err)
	}

	// Edit parent's existing metric (current 60 -> 85, target 80) + verify criterion 1.
	if err := eng.ChangeGoals(ctx, scope, domain.SeedDefaultSpaceID, "g-edit-metric", []domain.GoalChange{
		{
			Action:   "edit",
			Id:       parent.Id,
			Version:  parent.Version,
			Name:     parent.Name,
			Standard: parent.Standard,
			Next:     parent.Next,
			Due:      parent.Due,
			Reason:   "更新指标当前值",
			Kind:     "KPI",
			Metrics:  []domain.GoalMetric{{Name: "命中率", Unit: "%", Direction: "up", Baseline: 40, Current: 85, Target: 80}},
		},
		{
			Action:    "progress",
			Id:        parent.Id,
			Version:   parent.Version + 1,
			Criterion: 1,
			Evidence:  "回归全绿",
			Next:      "验证指标",
			Note:      "已完成第 1 项",
		},
	}); err != nil {
		t.Fatalf("edit metric & check 1: %v", err)
	}

	// Verify LiveWork returns current goal with verified_count=1 / total_criteria=2.
	respLW := doReq(http.MethodGet, "/api/v1/spaces/"+domain.SeedDefaultSpaceID+"/live-work", nil)
	defer func() { _ = respLW.Body.Close() }()
	if respLW.StatusCode != http.StatusOK {
		t.Fatalf("live-work status=%d", respLW.StatusCode)
	}
	var lw openapi.LiveWorkSummaryDTO
	if err := json.UnmarshalRead(respLW.Body, &lw); err != nil {
		t.Fatalf("decode live-work: %v", err)
	}
	if lw.CurrentGoal == nil || lw.CurrentGoal.Id != parent.Id || lw.CurrentGoal.VerifiedCount != 1 || lw.CurrentGoal.TotalCriteria != 2 {
		t.Fatalf("expected live-work current goal verified 1/2, got %+v", lw.CurrentGoal)
	}

	// Verify criterion 2 and finish parent EVEN THOUGH non-criterion child "附加文档润色" is not done!
	if err := eng.ChangeGoals(ctx, scope, domain.SeedDefaultSpaceID, "g-finish-ok", []domain.GoalChange{
		{
			Action:    "progress",
			Id:        parent.Id,
			Version:   parent.Version + 2,
			Criterion: 2,
			Evidence:  "命中率 85% >= 80%",
			Next:      "准备收口",
			Note:      "指标达标",
		},
		{
			Action:  "finish",
			Id:      parent.Id,
			Version: parent.Version + 3,
			Note:    "全部核心标准达标，收口验收",
		},
	}); err != nil {
		t.Fatalf("non-criterion unfinished child must NOT block parent finish, got err: %v", err)
	}

	// Now create a parent with a short-named child ("验收") whose name appears in Standard text,
	// proving name substring NEVER falsely blocks; then explicitly add child.Id to RequiredChildren
	// and verify structured child ID DOES block parent finish!
	if err := eng.ChangeGoals(ctx, scope, domain.SeedDefaultSpaceID, "g-parent2", []domain.GoalChange{{
		Action:   "create",
		Name:     "安全加固",
		Standard: "完成沙箱隔离验收",
		Next:     "推进子目标",
		Due:      due,
	}}); err != nil {
		t.Fatal(err)
	}
	goals2, _, _ := eng.GoalOverview(ctx, scope, domain.SeedDefaultSpaceID)
	var parent2 domain.GoalRevision
	for _, g := range goals2 {
		if g.Name == "安全加固" {
			parent2 = g
		}
	}
	if err := eng.ChangeGoals(ctx, scope, domain.SeedDefaultSpaceID, "g-child2", []domain.GoalChange{{
		Action:   "create",
		Parent:   parent2.Id,
		Name:     "验收",
		Standard: "真机验证",
		Next:     "跑测试",
		Due:      due,
	}}); err != nil {
		t.Fatal(err)
	}
	goals3, _, _ := eng.GoalOverview(ctx, scope, domain.SeedDefaultSpaceID)
	var child2 domain.GoalRevision
	for _, g := range goals3 {
		if g.Parent == parent2.Id {
			child2 = g
		}
	}
	if parent2.ListsChildCriterion(child2) {
		t.Fatal("substring match on child Name must NOT qualify as structured child criterion")
	}
	reqChildren := []string{child2.Id}
	if err := eng.ChangeGoals(ctx, scope, domain.SeedDefaultSpaceID, "g-finish-blocked", []domain.GoalChange{
		{Action: "edit", Id: parent2.Id, Version: parent2.Version, Name: parent2.Name, Standard: parent2.Standard, Next: parent2.Next, Due: parent2.Due, Reason: "绑定子目标", RequiredChildren: &reqChildren},
		{Action: "progress", Id: parent2.Id, Version: parent2.Version + 1, Criterion: 1, Evidence: "提前记录", Next: "等待验收", Note: "尝试完成"},
		{Action: "finish", Id: parent2.Id, Version: parent2.Version + 2, Note: "强行验收"},
	}); err == nil {
		t.Fatal("structured RequiredChildren unfinished child MUST block parent finish")
	}

	// 2. Gate Defer: snoozes open gate without resolving/canceling!
	matter, err := eng.CreateMatter(ctx, scope, engine.CreateMatterInput{SpaceID: domain.SeedDefaultSpaceID, Title: "审批测试事项"})
	if err != nil {
		t.Fatal(err)
	}
	gate := domain.Gate{
		ID:       domain.NewID(),
		SpaceID:  domain.SeedDefaultSpaceID,
		MatterID: matter.ID,
		ThreadID: matter.ThreadID,
		Kind:     domain.GateKindHumanQuestion,
		Priority: domain.GatePriorityNormal,
		State:    domain.GateStateOpen,
		Title:    "是否推送配置？",
		Summary:  "需要确认是否应用到生产环境",
		Options:  []domain.GateOption{{ID: "continue", Label: "确认"}, {ID: "abort", Label: "拒绝"}},
	}
	if err := st.Gates().CreateGate(ctx, scope, gate); err != nil {
		t.Fatal(err)
	}
	snooze := 90
	deferNote := "开完会再看"
	respDefer := doReq(http.MethodPost, "/api/v1/gates/"+gate.ID+"/defer", openapi.DeferGateRequest{
		SnoozeMinutes: &snooze,
		Note:          &deferNote,
	})
	defer func() { _ = respDefer.Body.Close() }()
	if respDefer.StatusCode != http.StatusOK {
		t.Fatalf("defer gate status=%d", respDefer.StatusCode)
	}
	var deferredDTO openapi.GateDTO
	if err := json.UnmarshalRead(respDefer.Body, &deferredDTO); err != nil {
		t.Fatal(err)
	}
	if deferredDTO.State != "open" || deferredDTO.DeferredUntil == nil {
		t.Fatalf("unexpected deferred gate DTO: %+v", deferredDTO)
	}
	if deferredDTO.DecisionNote != nil && *deferredDTO.DecisionNote != "" {
		t.Fatalf("defer must NOT pollute decision_note, got %q", *deferredDTO.DecisionNote)
	}
	// Verify deferred gate is actually suppressed in LiveWork counts.needs until deferred_until passes.
	respLW2 := doReq(http.MethodGet, "/api/v1/spaces/"+domain.SeedDefaultSpaceID+"/live-work", nil)
	defer func() { _ = respLW2.Body.Close() }()
	var lw2 openapi.LiveWorkSummaryDTO
	if err := json.UnmarshalRead(respLW2.Body, &lw2); err != nil {
		t.Fatal(err)
	}
	if lw2.Counts.Needs != 0 {
		t.Fatalf("expected deferred gate suppressed from LiveWork counts.needs, got %d", lw2.Counts.Needs)
	}

	// 3. Brain Forget: writes doc, indexes into SAG2, forgets via DELETE, verifies disk+SAG2 gone & protected profile rejected!
	spaceID := domain.SeedDefaultSpaceID
	cat := "knowledge"
	slug := "temp-note"
	respW := doReq(http.MethodPost, "/api/v1/brain/docs", openapi.WriteBrainDocRequest{
		SpaceId:  &spaceID,
		Category: &cat,
		Slug:     &slug,
		Title:    "Temporary Note",
		Body:     "UniqueForgettableKeyword98765",
	})
	defer func() { _ = respW.Body.Close() }()
	if respW.StatusCode != http.StatusCreated {
		t.Fatalf("write brain doc status=%d", respW.StatusCode)
	}
	var savedDoc openapi.BrainDocDTO
	if err := json.UnmarshalRead(respW.Body, &savedDoc); err != nil {
		t.Fatal(err)
	}
	respDel := doReq(http.MethodDelete, "/api/v1/brain/docs?path="+savedDoc.Path, nil)
	defer func() { _ = respDel.Body.Close() }()
	if respDel.StatusCode != http.StatusNoContent {
		t.Fatalf("delete brain doc status=%d", respDel.StatusCode)
	}
	respRead := doReq(http.MethodGet, "/api/v1/brain/doc?path="+savedDoc.Path, nil)
	defer func() { _ = respRead.Body.Close() }()
	if respRead.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 after brain forget, got %d", respRead.StatusCode)
	}
	hits, err := sag2Idx.SearchBM25(ctx, scope, domain.SeedDefaultSpaceID, "UniqueForgettableKeyword98765", domain.VisibilityPrivate, 5)
	if err != nil || len(hits) != 0 {
		t.Fatalf("expected SAG2 index purged after brain forget, got hits=%d err=%v", len(hits), err)
	}
	forgetEvents, err := st.Events().QueryEvents(ctx, scope, domain.EventQuery{SpaceID: domain.SeedDefaultSpaceID, Limit: 50})
	if err != nil {
		t.Fatalf("query brain.forgotten events: %v", err)
	}
	foundForgotten := false
	for _, ev := range forgetEvents {
		if ev.Kind == "brain.forgotten" {
			foundForgotten = true
			break
		}
	}
	if !foundForgotten {
		t.Fatalf("expected brain.forgotten audit event, got %d events", len(forgetEvents))
	}
	respProtected := doReq(http.MethodDelete, "/api/v1/brain/docs?path=me/profile.md", nil)
	defer func() { _ = respProtected.Body.Close() }()
	if respProtected.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 forgetting protected me/profile.md, got %d", respProtected.StatusCode)
	}
}
