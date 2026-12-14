package engine_test

import (
	"encoding/json/v2"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
)

func TestGoalFollowupReadsCurrentRevisionOnly(t *testing.T) {
	t.Parallel()
	st, svc := openThreadTestEngine(t)
	ctx := t.Context()
	scope := domain.DefaultAuthScope()
	space := domain.SeedDefaultSpaceID
	create := domain.GoalChange{Action: "create", Name: "目录调整", Next: "旧的下一步", Due: "2030-01-01", Standard: "逐条核对"}
	other := create
	other.Name = "故障分析"
	other.Next = "无关目标细节"
	if err := svc.ChangeGoals(ctx, scope, space, "init", []domain.GoalChange{create, other}); err != nil {
		t.Fatal(err)
	}
	rows, err := svc.Goals(ctx, scope, space, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	var id string
	for _, row := range rows {
		if row.Name == create.Name {
			id = row.Id
		}
	}
	ask := func(text string) engine.FrontDeskResult {
		t.Helper()
		res, err := svc.SendFrontDeskMessage(ctx, scope, engine.SendFrontDeskInput{SpaceID: space, SourceChannel: "web", Origin: "web", Prompt: text})
		if err != nil || res.Turn == nil || res.Run != nil {
			t.Fatalf("goal receipt: %v %+v", err, res)
		}
		return res
	}
	first := ask("目录调整下一步呢？")
	if !strings.Contains(first.ReplyText, create.Next) {
		t.Fatal(first.ReplyText)
	}
	if err := svc.ChangeGoals(ctx, scope, space, "revise", []domain.GoalChange{
		{Id: id, Version: 1, Action: "decision", Note: "分组展示", Reason: "旧目录遗漏子项"},
		{Id: id, Version: 2, Action: "progress", Note: "刚完成复查", Next: "逐项补齐"},
	}); err != nil {
		t.Fatal(err)
	}
	// A fresh service has neither a native session nor an in-memory goal selection.
	svc = engine.NewService(st, obs.NewMetrics())
	follow := ask("隔了几周，为什么改了方案？还缺什么证据？")
	for _, want := range []string{"旧目录遗漏子项", "逐项补齐", "尚无有效证据", create.Standard, id} {
		if !strings.Contains(follow.ReplyText, want) {
			t.Fatalf("missing %s: %s", want, follow.ReplyText)
		}
	}
	for _, forbidden := range []string{create.Next, other.Name, other.Next} {
		if strings.Contains(follow.ReplyText, forbidden) {
			t.Fatal(follow.ReplyText)
		}
	}
	recent, err := st.Threads().ListRecentCompletedTurns(ctx, scope, first.MainThreadID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(recent) != 2 {
		t.Fatal("missing persisted receipt")
	}
	if got := engine.BuildTurnColdStartPrompt(nil, recent, "天气如何", 4000); got != "天气如何" {
		t.Fatal("goal receipt leaked into unrelated history", got)
	}
}

func TestGoalQuestionAfterMilestones(t *testing.T) {
	t.Parallel()
	st, svc := openThreadTestEngine(t)
	ctx, scope, space := t.Context(), domain.DefaultAuthScope(), domain.SeedDefaultSpaceID
	defer svc.Close()
	create := domain.GoalChange{Action: "create", Name: "目录调整", Next: "原定计划", Due: "2030-01-01", Standard: "逐条核对"}
	other := create
	other.Name = "故障分析"
	if err := svc.ChangeGoals(ctx, scope, space, "init", []domain.GoalChange{create, other}); err != nil {
		t.Fatal(err)
	}
	first, err := svc.SendFrontDeskMessage(ctx, scope, engine.SendFrontDeskInput{SpaceID: space, SourceChannel: "web", Origin: "web", Prompt: "目录调整下一步呢？"})
	if err != nil || first.Run != nil || !strings.Contains(first.ReplyText, create.Next) {
		t.Fatal("no goal anchor", err)
	}
	rows, err := svc.Goals(ctx, scope, space, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range rows {
		if g.Name == create.Name {
			if err := svc.ChangeGoals(ctx, scope, space, "revise", []domain.GoalChange{{Id: g.Id, Version: g.Version, Action: "progress", Note: "复查", Next: "逐项补齐"}}); err != nil {
				t.Fatal(err)
			}
		}
	}
	for range 10 {
		raw, err := json.Marshal(engine.MatterMilestonePayload{TenantID: scope.TenantID, UserID: scope.UserID, SpaceID: space, MatterID: domain.NewID(), MatterThreadID: domain.NewID(), OriginThreadID: first.MainThreadID, SourceChannel: "web", ToState: domain.MatterStateDone, Title: other.Name, Summary: "另一件事结束"})
		if err != nil {
			t.Fatal(err)
		}
		if err := svc.HandleMatterMilestoneOutbox(ctx, domain.OutboxTask{ID: domain.NewID(), PayloadJSON: raw}); err != nil {
			t.Fatal(err)
		}
	}
	restored := engine.NewService(st, obs.NewMetrics())
	defer restored.Close()
	follow, err := restored.SendFrontDeskMessage(ctx, scope, engine.SendFrontDeskInput{SpaceID: space, SourceChannel: "web", Origin: "web", Prompt: "隔了几周，为什么改了方案？还缺什么证据？"})
	if err != nil || follow.Run != nil || !strings.Contains(follow.ReplyText, "逐项补齐") || strings.Contains(follow.ReplyText, other.Name) {
		t.Fatalf("lost goal after milestone %v %q", err, follow.ReplyText)
	}
	// A read-only answer can restore the subject, never permission to execute it.
	next, err := restored.SendFrontDeskMessage(ctx, scope, engine.SendFrontDeskInput{SpaceID: space, SourceChannel: "web", Origin: "web", Prompt: "继续推进"})
	if err != nil || next.Run != nil || !strings.Contains(next.ReplyText, "未执行") {
		t.Fatalf("unexpected dispatch: %v %q", err, next.ReplyText)
	}
}

func TestGoalRetryKeepsOriginalSource(t *testing.T) {
	t.Parallel()
	st, svc := openThreadTestEngine(t)
	ctx := t.Context()
	scope := domain.DefaultAuthScope()
	space := domain.SeedDefaultSpaceID
	main, err := svc.EnsureMainThread(ctx, scope, space)
	if err != nil {
		t.Fatal(err)
	}
	g := domain.GoalChange{Action: "create", Thread: main.ID, Name: "回放核验", Next: "不得外传的卡点", Due: "2030-01-01", Standard: "核对样本"}
	if err := svc.ChangeGoals(ctx, scope, space, "seed", []domain.GoalChange{g}); err != nil {
		t.Fatal(err)
	}
	if err := st.Threads().UpsertThreadSession(ctx, scope, domain.ThreadSession{ThreadID: main.ID, NodeID: "node-1", HarnessInstanceID: "agy", NativeSessionID: "expired-session", WorkdirKey: domain.ActorWorkspaceKey("", "external", "remote")}); err != nil {
		t.Fatal(err)
	}
	res, err := svc.SendThreadTurn(ctx, scope, main.ID, engine.SendThreadTurnInput{SourceChannel: "external", Origin: "channel", SenderTrust: domain.SenderTrustOwner, SourceActor: "remote", Prompt: "回放核验下一步", HarnessInstanceID: "agy", ParkedSessionID: "expired-session"})
	if err != nil || res.Run == nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := st.Threads().CompleteTurn(ctx, scope, res.Turn.ID, domain.TurnStatusFailed, "", now); err != nil {
		t.Fatal(err)
	}
	from := domain.RunStateQueued
	for _, to := range []domain.RunState{domain.RunStateDispatching, domain.RunStateRunning, domain.RunStateFailedFatal} {
		patch := domain.RunPatch{UpdatedAt: now}
		if to == domain.RunStateFailedFatal {
			patch.ErrorCode = "exec_error"
			patch.ErrorMessage = `conversation "expired-session" not found`
		}
		if err := st.Runs().TransitionRunState(ctx, scope, res.Run.ID, from, to, patch); err != nil {
			t.Fatal(err)
		}
		from = to
	}
	failed, err := st.Runs().GetRun(ctx, scope, res.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	svc.OnRunTerminal(ctx, scope, failed, nil)
	tasks, err := st.Outbox().LeaseDueOutbox(ctx, now.Add(time.Minute), time.Minute, 10)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, task := range tasks {
		if task.Topic != engine.OutboxTopicNodeStartRun {
			continue
		}
		var p engine.DispatchStartRunPayload
		if err := json.Unmarshal(task.PayloadJSON, &p); err != nil {
			t.Fatal(err)
		}
		if p.TurnID != res.Turn.ID || strings.Contains(p.Prompt, g.Next) {
			t.Fatalf("foreign turn received goal context: %s", p.RunID)
		}
		count++
	}
	if count != 2 {
		t.Fatalf("expected first dispatch and retry, got %d", count)
	}
}

func TestGoalRouteKeepsOriginalWorkspace(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, svc := openThreadTestEngine(t)
	scope := domain.DefaultAuthScope()
	projRes, err := svc.CreateProject(ctx, scope, engine.CreateProjectInput{
		SpaceID: domain.SeedDefaultSpaceID,
		Slug:    "alex",
		Title:   "Alex",
	})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	proj := projRes.Project.Project
	repoRes, err := svc.CreateRepository(ctx, scope, engine.CreateRepositoryInput{
		SpaceID:   domain.SeedDefaultSpaceID,
		Name:      "open-alex/alex",
		Slug:      "alex",
		VCSType:   "git",
		RemoteURL: "https://github.com/open-alex/alex.git",
		ProjectID: proj.ID,
		InitialBindings: []engine.RepoBindingSpec{{
			NodeID:       "node-1",
			MountMode:    domain.RepoMountAttached,
			LocalPath:    "/tmp/alex-test",
			AllowPending: true,
		}},
	})
	if err != nil {
		t.Fatalf("CreateRepository: %v", err)
	}

	if len(repoRes.Repository.Bindings) > 0 {
		b := repoRes.Repository.Bindings[0]
		b.VerifyStatus = domain.RepoVerifyOKRW
		if err := st.Repositories().UpsertRepoNodeBinding(ctx, scope, b); err != nil {
			t.Fatalf("UpsertRepoNodeBinding: %v", err)
		}
	}

	th, err := svc.CreateThread(ctx, scope, engine.CreateThreadInput{Title: "原始成果", SpaceID: domain.SeedDefaultSpaceID})
	if err != nil {
		t.Fatal(err)
	}
	first, err := svc.SendThreadTurn(ctx, scope, th.ID, engine.SendThreadTurnInput{Prompt: "开始", RepoDir: "/tmp/original", BaseRef: "preserved", HarnessInstanceID: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	last := first.Run
	svc.SetTriageTestHooks(&stubClassifier{fn: func(string, []engine.TriageCandidate, int) engine.ClassifierOutput {
		return engine.ClassifierOutput{CandidateProbs: map[string]float64{th.ID: 1}, TargetChoice: th.ID, TargetConfidence: 1}
	}}, &stubGenerator{})
	for _, prompt := range []string{"Alex 项目上次为什么改？", "继续推进 open-alex/alex 的原工作"} {
		now := time.Now()
		if err := st.Threads().CompleteTurn(ctx, scope, last.TurnID, domain.TurnStatusSucceeded, "已记录", now); err != nil {
			t.Fatal(err)
		}
		from := domain.RunStateQueued
		for _, to := range []domain.RunState{domain.RunStateDispatching, domain.RunStateRunning, domain.RunStateSucceeded} {
			if err := st.Runs().TransitionRunState(ctx, scope, last.ID, from, to, domain.RunPatch{UpdatedAt: now}); err != nil {
				t.Fatal(err)
			}
			from = to
		}
		res, err := svc.SendFrontDeskMessage(ctx, scope, engine.SendFrontDeskInput{SpaceID: th.SpaceID, Prompt: prompt, HarnessInstanceID: "codex", SourceChannel: "web", Origin: "web"})
		if err != nil {
			t.Fatal(err)
		}
		if res.Run == nil || res.Run.ThreadID != th.ID || res.Run.RepoDir != first.Run.RepoDir || res.Run.NodeID != first.Run.NodeID || res.Run.BaseRef != "preserved" {
			t.Fatalf("changed workspace: %+v", res.Run)
		}
		last = res.Run
	}
}
