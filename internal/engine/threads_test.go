package engine_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/sqlite"
	"github.com/open-alex/alex/internal/testdb"
)

func openThreadTestEngine(t *testing.T) (*sqlite.Store, *engine.Service) {
	t.Helper()
	ctx := context.Background()
	st, err := sqlite.Open(ctx, testdb.Path(t), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	now := time.Now().UTC()
	if err := st.Nodes().UpsertNode(ctx, domain.DefaultAuthScope(), domain.Node{
		ID:               "node-1",
		Name:             "Workstation",
		SharedScope:      domain.SharedScopePersonal,
		State:            domain.NodeStateOnline,
		HarnessInstances: []string{"agy", "codex"},
		CapacitySlots:    4,
		LastHeartbeatAt:  &now,
	}); err != nil {
		t.Fatalf("UpsertNode: %v", err)
	}
	return st, engine.NewService(st, obs.NewMetrics())
}

func TestThreadNativeSessionResumeColdStartAndNoStepPollution(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	scope := domain.DefaultAuthScope()
	st, eng := openThreadTestEngine(t)

	main1, err := eng.EnsureMainThread(ctx, scope, "personal")
	if err != nil {
		t.Fatalf("EnsureMainThread: %v", err)
	}
	main2, err := eng.EnsureMainThread(ctx, scope, "personal")
	if err != nil || main1.ID != main2.ID || main1.Kind != domain.ThreadKindMain {
		t.Fatalf("expected idempotent main thread, got %+v vs %+v (err=%v)", main1, main2, err)
	}

	// Turn 1 on agy (cold start, no Matter or Step created).
	res1, err := eng.SendThreadTurn(ctx, scope, main1.ID, engine.SendThreadTurnInput{
		Prompt:            "你好，记住代号 Alpha",
		HarnessInstanceID: "agy",
		Workdir:           "/tmp/demo",
		SourceChannel:     "feishu:personal",
		SourceMessageID:   "om_in_1",
		SenderTrust:       domain.SenderTrustOwner,
	})
	if err != nil {
		t.Fatalf("SendThreadTurn 1: %v", err)
	}
	if res1.Queued || res1.Turn == nil || res1.Run == nil {
		t.Fatalf("expected immediate turn 1 dispatch, got %+v", res1)
	}
	t1, r1, m1 := *res1.Turn, *res1.Run, res1.LinkedMatter
	if m1 != nil || r1.StepID != "" || r1.TurnID != t1.ID || r1.ParkedSessionID != "" {
		t.Fatalf("unexpected turn 1 run: matter=%v run=%+v", m1, r1)
	}
	now := time.Now().UTC()
	if err := st.Threads().CompleteTurn(ctx, scope, t1.ID, domain.TurnStatusSucceeded, "已记住代号 Alpha。", now); err != nil {
		t.Fatalf("CompleteTurn: %v", err)
	}
	if err := st.Threads().UpsertThreadSession(ctx, scope, domain.ThreadSession{
		ThreadID:          main1.ID,
		NodeID:            "node-1",
		HarnessInstanceID: "agy",
		WorkdirKey:        domain.WorkspaceKey("/tmp/demo", ""),
		NativeSessionID:   "sess-agy-1",
		UpdatedAt:         now,
	}); err != nil {
		t.Fatalf("UpsertThreadSession: %v", err)
	}
	// Mark r1 succeeded so turn 1 is complete.
	_ = st.Runs().TransitionRunState(ctx, scope, r1.ID, domain.RunStateQueued, domain.RunStateDispatching, domain.RunPatch{UpdatedAt: now})
	_ = st.Runs().TransitionRunState(ctx, scope, r1.ID, domain.RunStateDispatching, domain.RunStateRunning, domain.RunPatch{UpdatedAt: now})
	_ = st.Runs().TransitionRunState(ctx, scope, r1.ID, domain.RunStateRunning, domain.RunStateSucceeded, domain.RunPatch{ParkedSessionID: "sess-agy-1", UpdatedAt: now})

	// Turn 2 on the same (thread, node, agy, workdir) MUST auto-resume sess-agy-1 with raw prompt.
	res2, err := eng.SendThreadTurn(ctx, scope, main1.ID, engine.SendThreadTurnInput{
		Prompt:            "刚才代号是什么？",
		HarnessInstanceID: "agy",
		Workdir:           "/tmp/demo",
		SourceChannel:     "web",
	})
	if err != nil {
		t.Fatalf("SendThreadTurn 2: %v", err)
	}
	if res2.Queued || res2.Run == nil {
		t.Fatalf("expected immediate turn 2 dispatch, got %+v", res2)
	}
	r2 := *res2.Run
	if r2.ParkedSessionID != "sess-agy-1" {
		t.Fatalf("expected auto-resumed sess-agy-1, got %q", r2.ParkedSessionID)
	}
	// Complete turn 2 before dispatching turn 3 so per-thread serial invariant allows immediate start.
	_ = st.Threads().CompleteTurn(ctx, scope, res2.Turn.ID, domain.TurnStatusSucceeded, "代号是 Alpha。", now.Add(time.Second))
	_ = st.Runs().TransitionRunState(ctx, scope, r2.ID, domain.RunStateQueued, domain.RunStateDispatching, domain.RunPatch{UpdatedAt: now.Add(time.Second)})
	_ = st.Runs().TransitionRunState(ctx, scope, r2.ID, domain.RunStateDispatching, domain.RunStateRunning, domain.RunPatch{UpdatedAt: now.Add(time.Second)})
	_ = st.Runs().TransitionRunState(ctx, scope, r2.ID, domain.RunStateRunning, domain.RunStateSucceeded, domain.RunPatch{ParkedSessionID: "sess-agy-1", UpdatedAt: now.Add(time.Second)})

	// Turn 3 switching harness to codex starts cold (empty parked_session_id) and injects prior user+assistant turn.
	res3, err := eng.SendThreadTurn(ctx, scope, main1.ID, engine.SendThreadTurnInput{
		Prompt:            "换 codex 接着检查",
		HarnessInstanceID: "codex",
		Workdir:           "/tmp/demo",
		SourceChannel:     "web",
	})
	if err != nil {
		t.Fatalf("SendThreadTurn 3: %v", err)
	}
	if res3.Queued || res3.Run == nil {
		t.Fatalf("expected immediate turn 3 dispatch, got %+v", res3)
	}
	r3 := *res3.Run
	if r3.ParkedSessionID != "" {
		t.Fatalf("expected fresh codex session, got %q", r3.ParkedSessionID)
	}
	tasks, err := st.Outbox().LeaseDueOutbox(ctx, now.Add(time.Second), time.Minute, 10)
	if err != nil {
		t.Fatalf("LeaseDueOutbox: %v", err)
	}
	var foundCodexPrompt string
	var foundAgy2Prompt string
	for _, task := range tasks {
		if strings.Contains(string(task.PayloadJSON), r3.ID) {
			foundCodexPrompt = string(task.PayloadJSON)
		}
		if strings.Contains(string(task.PayloadJSON), r2.ID) {
			foundAgy2Prompt = string(task.PayloadJSON)
		}
	}
	if strings.Contains(foundAgy2Prompt, "[Recent Conversation]") {
		t.Fatalf("resumed turn should keep raw prompt without cold-start wrapper, got %s", foundAgy2Prompt)
	}
	if !strings.Contains(foundCodexPrompt, "你好，记住代号 Alpha") || !strings.Contains(foundCodexPrompt, "已记住代号 Alpha。") {
		t.Fatalf("cold-start codex prompt missing prior turn user+assistant pair: %s", foundCodexPrompt)
	}

	// Confirm agy's parked session is still preserved independently alongside codex.
	if sess, ok, err := st.Threads().GetThreadSession(ctx, scope, main1.ID, "", "node-1", "agy", domain.WorkspaceKey("/tmp/demo", "")); err != nil || !ok || sess.NativeSessionID != "sess-agy-1" {
		t.Fatalf("expected agy session preserved, got ok=%v sess=%+v err=%v", ok, sess, err)
	}

	// Zero matters were created by casual dialogue.
	matters, err := st.Matters().ListMatters(ctx, scope, domain.MatterFilter{})
	if err != nil || len(matters) != 0 {
		t.Fatalf("expected 0 matters for main chat, got %d (err=%v)", len(matters), err)
	}

	// Run XOR invariant rejects both empty and both populated.
	if err := st.Runs().CreateRun(ctx, scope, domain.Run{NodeID: "node-1", HarnessInstanceID: "agy"}); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for orphan run, got %v", err)
	}
}

func TestInboundRoutingCitationPromoteAndKanbanMove(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	scope := domain.DefaultAuthScope()
	st, eng := openThreadTestEngine(t)

	// 1. Default P2P routes directly into Space canonical main Thread (not a child session).
	rMain, err := eng.ResolveInboundRoute(ctx, scope, engine.RouteInboundChannelInput{
		Channel:    "feishu:personal",
		SessionKey: "oc_p2p_1",
		ChatID:     "oc_p2p_1",
		ChatType:   "p2p",
		SpaceID:    "personal",
		P2PMode:    "main",
	})
	if err != nil {
		t.Fatalf("ResolveInboundRoute main: %v", err)
	}
	if rMain.Thread.Kind != domain.ThreadKindMain || rMain.MatchedBy != "main_thread" {
		t.Fatalf("expected main_thread binding, got kind=%s matched=%s", rMain.Thread.Kind, rMain.MatchedBy)
	}

	// Seed a completed turn and an active triggering turn on main so fork snapshot captures both.
	seedDone, err := st.Threads().CreateTurn(ctx, scope, domain.Turn{
		ID:            "turn-seed-1",
		TenantID:      scope.TenantID,
		ThreadID:      rMain.Thread.ID,
		SourceChannel: "feishu:personal",
		Origin:        "channel",
		UserText:      "cache-01 刚才内存飙到了 86%",
		AssistantText: "初步排查是 session:tmp:* 缺少 TTL。",
		Status:        domain.TurnStatusSucceeded,
		CreatedAt:     time.Now().UTC().Add(-2 * time.Minute),
	})
	if err != nil {
		t.Fatalf("seed turn 1: %v", err)
	}
	seedActive, err := st.Threads().CreateTurn(ctx, scope, domain.Turn{
		ID:            "turn-seed-2",
		TenantID:      scope.TenantID,
		ThreadID:      rMain.Thread.ID,
		SourceChannel: "web",
		Origin:        "web",
		UserText:      "拉个事项继续跟进清理方案",
		Status:        domain.TurnStatusRunning,
		CreatedAt:     time.Now().UTC().Add(-1 * time.Minute),
	})
	if err != nil {
		t.Fatalf("seed turn 2: %v", err)
	}
	_ = seedDone

	// 2. Promoting main forks a dedicated Matter Thread, captures bounded snapshot, and is reverse-indexed.
	matter, matterThread, err := eng.PromoteThreadToMatter(ctx, scope, rMain.Thread.ID, engine.PromoteThreadInput{
		Title:        "Fix Redis memory spike",
		OriginTurnID: seedActive.ID,
	})
	if err != nil {
		t.Fatalf("PromoteThreadToMatter: %v", err)
	}
	if matterThread.ID == rMain.Thread.ID || matter.OriginThreadID != rMain.Thread.ID || matter.ThreadID != matterThread.ID {
		t.Fatalf("expected forked matter thread preserving origin, matter=%+v thread=%+v", matter, matterThread)
	}
	if !strings.Contains(matter.ContextPack.Background, "session:tmp:*") || !strings.Contains(matter.ContextPack.Background, "拉个事项继续跟进清理方案") {
		t.Fatalf("expected fork snapshot to carry completed + active origin turn text, got %q", matter.ContextPack.Background)
	}
	if built := engine.BuildRunPrompt(matter.ContextPack, "给出 SCAN 脚本"); !strings.Contains(built, "Origin Conversation Snapshot:") {
		t.Fatalf("expected BuildRunPrompt to include origin snapshot, got:\n%s", built)
	}
	spawned, err := st.Matters().ListMattersByOriginThread(ctx, scope, rMain.Thread.ID)
	if err != nil || len(spawned) != 1 || spawned[0].ID != matter.ID {
		t.Fatalf("expected ListMattersByOriginThread to return forked matter, got %+v err=%v", spawned, err)
	}
	if err := eng.RecordChannelMessageRef(ctx, scope, domain.ChannelMessageRef{
		Channel:           "feishu:personal",
		ExternalMessageID: "om_matter_card_1",
		ThreadID:          matterThread.ID,
	}); err != nil {
		t.Fatalf("RecordChannelMessageRef: %v", err)
	}

	// 3. Quoting the Matter card routes strictly to the Matter Thread; plain P2P stays on main.
	rQuote, err := eng.ResolveInboundRoute(ctx, scope, engine.RouteInboundChannelInput{
		Channel:         "feishu:personal",
		SessionKey:      "oc_p2p_1",
		ChatID:          "oc_p2p_1",
		ChatType:        "p2p",
		ParentMessageID: "om_matter_card_1",
		SpaceID:         "personal",
	})
	if err != nil || rQuote.Thread.ID != matterThread.ID || rQuote.MatchedBy != "message_ref" {
		t.Fatalf("expected quote to route to matter thread, got %+v err=%v", rQuote, err)
	}
	rPlain, err := eng.ResolveInboundRoute(ctx, scope, engine.RouteInboundChannelInput{
		Channel:    "feishu:personal",
		SessionKey: "oc_p2p_1",
		ChatID:     "oc_p2p_1",
		ChatType:   "p2p",
		SpaceID:    "personal",
	})
	if err != nil || rPlain.Thread.ID != rMain.Thread.ID {
		t.Fatalf("expected plain P2P to stay on main thread, got %+v err=%v", rPlain, err)
	}

	// 4. Default (empty P2PMode) gives each bot its own persistent dedicated Thread titled with bot name.
	rDed, err := eng.ResolveInboundRoute(ctx, scope, engine.RouteInboundChannelInput{
		Channel:      "feishu:bot2",
		SessionKey:   "oc_p2p_2",
		ChatID:       "oc_p2p_2",
		ChatType:     "p2p",
		SpaceID:      "personal",
		DefaultTitle: "Helper Bot",
	})
	if err != nil || rDed.MatchedBy != "dedicated_thread" || rDed.Thread.ID == rMain.Thread.ID || rDed.Thread.Title != "Helper Bot" {
		t.Fatalf("expected dedicated titled thread by default, got %+v err=%v", rDed, err)
	}

	// 5. Kanban MoveMatter to done blocks silent dispatch, and explicit reopen back to active restores it.
	if err := st.Gates().CreateGate(ctx, scope, domain.Gate{
		ID:       "g-open-1",
		SpaceID:  "personal",
		MatterID: matter.ID,
		ThreadID: matterThread.ID,
		Kind:     domain.GateKindHumanQuestion,
		Priority: domain.GatePriorityNormal,
		Title:    "Confirm threshold",
		Summary:  "Proceed?",
	}); err != nil {
		t.Fatalf("CreateGate: %v", err)
	}
	doneMatter, err := eng.MoveMatter(ctx, scope, matter.ID, domain.MatterStateDone, "dragged to done")
	if err != nil || doneMatter.State != domain.MatterStateDone {
		t.Fatalf("MoveMatter to done failed: %+v err=%v", doneMatter, err)
	}
	if g, err := st.Gates().GetGate(ctx, scope, "g-open-1"); err != nil || g.State != domain.GateStateCanceled {
		t.Fatalf("expected open gate canceled when moving matter to done, got %+v err=%v", g, err)
	}
	if _, err := eng.SendThreadTurn(ctx, scope, matterThread.ID, engine.SendThreadTurnInput{
		Prompt:            "should be blocked until reopened",
		HarnessInstanceID: "agy",
	}); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("expected ErrInvalidTransition on closed matter thread, got %v", err)
	}
	if _, _, err := eng.DispatchRun(ctx, scope, matter.ID, engine.DispatchRunInput{
		StepName:          "late_step",
		HarnessInstanceID: "agy",
		Prompt:            "blocked",
	}); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("expected ErrInvalidTransition on closed matter DispatchRun, got %v", err)
	}
	reopened, err := eng.MoveMatter(ctx, scope, matter.ID, domain.MatterStateActive, "reopened on board")
	if err != nil || reopened.State != domain.MatterStateActive {
		t.Fatalf("expected reopen to active, got %+v err=%v", reopened, err)
	}
	if _, err := eng.SendThreadTurn(ctx, scope, matterThread.ID, engine.SendThreadTurnInput{
		Prompt:            "reopened follow-up works",
		HarnessInstanceID: "agy",
	}); err != nil {
		t.Fatalf("expected turn after reopen to succeed, got %v", err)
	}
}

func TestThreadInboxSerialBatchAndInterrupt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, eng := openThreadTestEngine(t)
	scope := domain.DefaultAuthScope()
	var drainedTurns []domain.Turn
	var drainedMergedCounts []int
	eng.SetTurnCreatedHook(func(_ string, turn domain.Turn, _ domain.Run, _ *domain.Matter, mergedCount int) {
		if mergedCount > 0 {
			drainedTurns = append(drainedTurns, turn)
			drainedMergedCounts = append(drainedMergedCounts, mergedCount)
		}
	})

	mainThread, err := eng.EnsureMainThread(ctx, scope, domain.DefaultSpaceID)
	if err != nil {
		t.Fatalf("EnsureMainThread: %v", err)
	}

	// 1. First message dispatches immediately.
	r1, err := eng.SendThreadTurn(ctx, scope, mainThread.ID, engine.SendThreadTurnInput{
		Prompt:            "正在执行的任务",
		HarnessInstanceID: "codex",
	})
	if err != nil || r1.Queued || r1.Run == nil {
		t.Fatalf("first send expected immediate run, got %+v err=%v", r1, err)
	}

	// 2. While run 1 is active, two rapid messages queue in thread_inbox without starting concurrent runs.
	q1, err := eng.SendThreadTurn(ctx, scope, mainThread.ID, engine.SendThreadTurnInput{
		Prompt:            "顺便帮我看一下 A",
		HarnessInstanceID: "codex",
		SourceChannel:     "feishu:personal",
		SourceMessageID:   "om_q1",
		SenderTrust:       domain.SenderTrustOwner,
	})
	if err != nil || !q1.Queued || q1.QueuedCount != 1 {
		t.Fatalf("expected queued=1, got %+v err=%v", q1, err)
	}
	q2, err := eng.SendThreadTurn(ctx, scope, mainThread.ID, engine.SendThreadTurnInput{
		Prompt:            "还有 B 也一起看下",
		HarnessInstanceID: "codex",
		Model:             "gpt-5",
	})
	if err != nil || !q2.Queued || q2.QueuedCount != 2 {
		t.Fatalf("expected queued=2, got %+v err=%v", q2, err)
	}

	// 3. Complete run 1 and invoke OnRunTerminal -> auto-drains & batch-merges q1 + q2 into Turn #2.
	now := time.Now().UTC()
	_ = st.Threads().CompleteTurn(ctx, scope, r1.Turn.ID, domain.TurnStatusSucceeded, "第一轮完成。", now)
	_ = st.Runs().TransitionRunState(ctx, scope, r1.Run.ID, domain.RunStateQueued, domain.RunStateDispatching, domain.RunPatch{UpdatedAt: now})
	_ = st.Runs().TransitionRunState(ctx, scope, r1.Run.ID, domain.RunStateDispatching, domain.RunStateRunning, domain.RunPatch{UpdatedAt: now})
	_ = st.Runs().TransitionRunState(ctx, scope, r1.Run.ID, domain.RunStateRunning, domain.RunStateSucceeded, domain.RunPatch{ParkedSessionID: "sess-codex-1", UpdatedAt: now})
	finished1, _ := st.Runs().GetRun(ctx, scope, r1.Run.ID)
	eng.OnRunTerminal(ctx, scope, finished1, nil)

	if len(drainedTurns) != 1 || drainedMergedCounts[0] != 2 {
		t.Fatalf("expected 1 auto-drained turn merging 2 items, got turns=%d counts=%v", len(drainedTurns), drainedMergedCounts)
	}
	if !strings.Contains(drainedTurns[0].UserText, "顺便帮我看一下 A") || !strings.Contains(drainedTurns[0].UserText, "还有 B 也一起看下") {
		t.Fatalf("merged prompt missing queued contents: %q", drainedTurns[0].UserText)
	}
	remaining, err := st.Threads().ListQueuedThreadInbox(ctx, scope, mainThread.ID, 10)
	if err != nil || len(remaining) != 0 {
		t.Fatalf("expected inbox empty after drain, got %d err=%v", len(remaining), err)
	}

	// 4. Interrupt=true cancels the active queued run 2 and immediately drains the preempting message.
	qInterrupt, err := eng.SendThreadTurn(ctx, scope, mainThread.ID, engine.SendThreadTurnInput{
		Prompt:            "先停下，紧急处理 C",
		HarnessInstanceID: "agy",
		Interrupt:         true,
	})
	if err != nil || !qInterrupt.Queued {
		t.Fatalf("expected interrupt request accepted, got %+v err=%v", qInterrupt, err)
	}
	// Drain the atomically enqueued run.terminal outbox task produced by CancelRun(queued).
	termTasks, err := st.Outbox().LeaseDueOutbox(ctx, time.Now().UTC().Add(time.Second), time.Minute, 20)
	if err != nil {
		t.Fatalf("LeaseDueOutbox interrupt terminal: %v", err)
	}
	for _, task := range termTasks {
		if task.Topic == engine.OutboxTopicRunTerminal {
			if err := eng.HandleRunTerminalOutbox(ctx, task); err != nil {
				t.Fatalf("HandleRunTerminalOutbox: %v", err)
			}
		}
	}
	if len(drainedTurns) != 2 || !strings.Contains(drainedTurns[1].UserText, "紧急处理 C") {
		t.Fatalf("expected interrupt of queued run to drain immediately into turn 3, got %+v", drainedTurns)
	}

	// 5. Awaiting approval must still strictly reject injection even with Interrupt=true.
	runs, _ := st.Runs().ListRunsByThread(ctx, scope, mainThread.ID)
	latestRun := runs[len(runs)-1]
	_ = st.Runs().TransitionRunState(ctx, scope, latestRun.ID, domain.RunStateQueued, domain.RunStateDispatching, domain.RunPatch{UpdatedAt: now.Add(time.Second)})
	_ = st.Runs().TransitionRunState(ctx, scope, latestRun.ID, domain.RunStateDispatching, domain.RunStateRunning, domain.RunPatch{UpdatedAt: now.Add(time.Second)})
	_ = st.Runs().TransitionRunState(ctx, scope, latestRun.ID, domain.RunStateRunning, domain.RunStateAwaitingApproval, domain.RunPatch{UpdatedAt: now.Add(time.Second)})
	if _, err := eng.SendThreadTurn(ctx, scope, mainThread.ID, engine.SendThreadTurnInput{
		Prompt:            "bypass approval",
		HarnessInstanceID: "agy",
		Interrupt:         true,
	}); !errors.Is(err, domain.ErrAwaitingApproval) {
		t.Fatalf("expected ErrAwaitingApproval when run is awaiting_approval, got %v", err)
	}
}

func TestMatterMilestoneFeedbackToOriginThread(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := sqlite.Open(ctx, testdb.Path(t), nil)
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()
	scope := domain.DefaultAuthScope()
	eng := engine.NewService(st, nil)

	var hookPayloads []engine.MatterMilestonePayload
	eng.SetMatterMilestoneHook(func(p engine.MatterMilestonePayload, _ domain.Turn) {
		hookPayloads = append(hookPayloads, p)
	})

	mainThread, err := eng.EnsureMainThread(ctx, scope, domain.DefaultSpaceID)
	if err != nil {
		t.Fatalf("EnsureMainThread: %v", err)
	}
	matter, _, err := eng.PromoteThreadToMatter(ctx, scope, mainThread.ID, engine.PromoteThreadInput{
		Title: "修复登录态过期问题",
		Fork:  true,
	})
	if err != nil {
		t.Fatalf("PromoteThreadToMatter: %v", err)
	}

	// Move forked Matter into done -> enqueues OutboxTopicMatterMilestone.
	if _, err := eng.MoveMatter(ctx, scope, matter.ID, domain.MatterStateDone, "已完成修复并验证通过"); err != nil {
		t.Fatalf("MoveMatter done: %v", err)
	}
	tasks, err := st.Outbox().LeaseDueOutbox(ctx, time.Now().UTC().Add(time.Second), time.Minute, 10)
	if err != nil {
		t.Fatalf("LeaseDueOutbox: %v", err)
	}
	var milestoneTask *domain.OutboxTask
	for i := range tasks {
		if tasks[i].Topic == engine.OutboxTopicMatterMilestone {
			milestoneTask = &tasks[i]
			break
		}
	}
	if milestoneTask == nil {
		t.Fatalf("expected %s outbox task after derived matter moved to done", engine.OutboxTopicMatterMilestone)
	}
	if err := eng.HandleMatterMilestoneOutbox(ctx, *milestoneTask); err != nil {
		t.Fatalf("HandleMatterMilestoneOutbox: %v", err)
	}

	// A worker may lose its lease after committing the receipt but before acking it.
	if err := eng.HandleMatterMilestoneOutbox(ctx, *milestoneTask); err != nil {
		t.Fatalf("replayed milestone: %v", err)
	}

	// Origin thread must contain a zero-token system receipt Turn and cold-start prompt includes it.
	turns, err := st.Threads().ListTurnsByThread(ctx, scope, mainThread.ID, 10)
	if err != nil || len(turns) != 1 {
		t.Fatalf("expected 1 milestone turn in origin thread, got %+v err=%v", turns, err)
	}
	if turns[0].Origin != "system" || !strings.Contains(turns[0].AssistantText, "修复登录态过期问题") || !strings.Contains(turns[0].AssistantText, "已完成") {
		t.Fatalf("unexpected milestone receipt turn: %+v", turns[0])
	}
	if len(hookPayloads) != 1 || hookPayloads[0].ToState != domain.MatterStateDone || hookPayloads[0].OriginThreadID != mainThread.ID {
		t.Fatalf("unexpected milestone hook payloads: %+v", hookPayloads)
	}
	coldPrompt := engine.BuildTurnColdStartPrompt(nil, turns, "现在状态怎么样？", 4000)
	if !strings.Contains(coldPrompt, "[System Milestone]") || !strings.Contains(coldPrompt, "修复登录态过期问题") {
		t.Fatalf("cold-start prompt should carry system milestone context: %q", coldPrompt)
	}
}

func TestReadOnlyThreadTurnsNeverParkOrResumeNativeSession(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	scope := domain.DefaultAuthScope()
	st, eng := openThreadTestEngine(t)

	mainThread, err := eng.EnsureMainThread(ctx, scope, domain.DefaultSpaceID)
	if err != nil {
		t.Fatalf("EnsureMainThread: %v", err)
	}

	res1, err := eng.SendThreadTurn(ctx, scope, mainThread.ID, engine.SendThreadTurnInput{
		Prompt:            "只读巡检一下当前架构",
		HarnessInstanceID: "agy",
		Workdir:           "/tmp/demo",
		ReadOnly:          true,
	})
	if err != nil || res1.Run == nil {
		t.Fatalf("SendThreadTurn 1: %+v err=%v", res1, err)
	}
	now := time.Now().UTC()
	_ = st.Threads().CompleteTurn(ctx, scope, res1.Turn.ID, domain.TurnStatusSucceeded, "架构核查完成，一切正常。", now)
	_ = st.Runs().TransitionRunState(ctx, scope, res1.Run.ID, domain.RunStateQueued, domain.RunStateDispatching, domain.RunPatch{UpdatedAt: now})
	_ = st.Runs().TransitionRunState(ctx, scope, res1.Run.ID, domain.RunStateDispatching, domain.RunStateRunning, domain.RunPatch{UpdatedAt: now})
	_ = st.Runs().TransitionRunState(ctx, scope, res1.Run.ID, domain.RunStateRunning, domain.RunStateSucceeded, domain.RunPatch{
		ParkedSessionID: "ephemeral-ro-sess-1",
		UpdatedAt:       now,
	})
	doneRun1, _ := st.Runs().GetRun(ctx, scope, res1.Run.ID)
	eng.OnRunTerminal(ctx, scope, doneRun1, nil)

	// ReadOnly run must NEVER persist an unpersisted sandbox session ID into thread_sessions.
	if sess, ok, err := st.Threads().GetThreadSession(ctx, scope, mainThread.ID, "", "node-1", "agy", domain.WorkspaceKey("/tmp/demo", "")); err != nil || ok {
		t.Fatalf("ReadOnly run must not park thread_session, got ok=%v sess=%+v err=%v", ok, sess, err)
	}

	// Second ReadOnly turn runs with cold-start history and empty ParkedSessionID.
	res2, err := eng.SendThreadTurn(ctx, scope, mainThread.ID, engine.SendThreadTurnInput{
		Prompt:            "怎么说",
		HarnessInstanceID: "agy",
		Workdir:           "/tmp/demo",
		ReadOnly:          true,
	})
	if err != nil || res2.Run == nil {
		t.Fatalf("SendThreadTurn 2: %+v err=%v", res2, err)
	}
	if res2.Run.ParkedSessionID != "" {
		t.Fatalf("ReadOnly turn 2 must not resume parked session, got %q", res2.Run.ParkedSessionID)
	}
	tasks, err := st.Outbox().LeaseDueOutbox(ctx, now.Add(time.Second), time.Minute, 10)
	if err != nil {
		t.Fatalf("LeaseDueOutbox: %v", err)
	}
	var turn2Payload string
	for _, task := range tasks {
		if strings.Contains(string(task.PayloadJSON), res2.Run.ID) {
			turn2Payload = string(task.PayloadJSON)
		}
	}
	if !strings.Contains(turn2Payload, "架构核查完成，一切正常。") {
		t.Fatalf("ReadOnly turn 2 cold-start prompt missing turn 1 reply: %s", turn2Payload)
	}
}

func TestStaleParkedSessionEvictsAndRetriesColdStartOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	scope := domain.DefaultAuthScope()
	st, eng := openThreadTestEngine(t)

	mainThread, err := eng.EnsureMainThread(ctx, scope, domain.DefaultSpaceID)
	if err != nil {
		t.Fatalf("EnsureMainThread: %v", err)
	}
	now := time.Now().UTC()
	// Seed a completed turn 1 and a stale parked session on (thread, node-1, agy, /tmp/demo).
	if _, err := st.Threads().CreateTurn(ctx, scope, domain.Turn{
		ID:            domain.NewID(),
		ThreadID:      mainThread.ID,
		UserText:      "记住代号 Orion",
		AssistantText: "好的，已记住代号 Orion。",
		Status:        domain.TurnStatusSucceeded,
		CreatedAt:     now.Add(-time.Minute),
	}); err != nil {
		t.Fatalf("seed turn 1: %v", err)
	}
	if err := st.Threads().UpsertThreadSession(ctx, scope, domain.ThreadSession{
		ThreadID:          mainThread.ID,
		NodeID:            "node-1",
		HarnessInstanceID: "agy",
		WorkdirKey:        domain.WorkspaceKey("/tmp/demo", ""),
		NativeSessionID:   "dead-conv-54cc031e",
		UpdatedAt:         now.Add(-time.Minute),
	}); err != nil {
		t.Fatalf("seed stale thread session: %v", err)
	}

	// Turn 2 picks up the stale session.
	res2, err := eng.SendThreadTurn(ctx, scope, mainThread.ID, engine.SendThreadTurnInput{
		Prompt:            "刚才的代号是什么？",
		HarnessInstanceID: "agy",
		Workdir:           "/tmp/demo",
	})
	if err != nil || res2.Run == nil || res2.Run.ParkedSessionID != "dead-conv-54cc031e" {
		t.Fatalf("expected turn 2 to attempt stale parked session, got %+v err=%v", res2, err)
	}

	// Simulate CLI failing immediately with `conversation "..." not found`.
	_ = st.Threads().CompleteTurn(ctx, scope, res2.Turn.ID, domain.TurnStatusFailed, "", now)
	_ = st.Runs().TransitionRunState(ctx, scope, res2.Run.ID, domain.RunStateQueued, domain.RunStateDispatching, domain.RunPatch{UpdatedAt: now})
	_ = st.Runs().TransitionRunState(ctx, scope, res2.Run.ID, domain.RunStateDispatching, domain.RunStateRunning, domain.RunPatch{UpdatedAt: now})
	_ = st.Runs().TransitionRunState(ctx, scope, res2.Run.ID, domain.RunStateRunning, domain.RunStateFailedFatal, domain.RunPatch{
		ErrorCode:    "exec_error",
		ErrorMessage: `conversation "dead-conv-54cc031e" not found`,
		UpdatedAt:    now,
	})
	failedRun, _ := st.Runs().GetRun(ctx, scope, res2.Run.ID)
	eng.OnRunTerminal(ctx, scope, failedRun, nil)

	// Stale session must be evicted.
	if _, ok, err := st.Threads().GetThreadSession(ctx, scope, mainThread.ID, "", "node-1", "agy", domain.WorkspaceKey("/tmp/demo", "")); err != nil || ok {
		t.Fatalf("expected stale thread session evicted, got ok=%v err=%v", ok, err)
	}

	// A single cold-start retry Run must be queued on the same Turn with empty ParkedSessionID.
	runs, err := st.Runs().ListRunsByThread(ctx, scope, mainThread.ID)
	if err != nil || len(runs) != 2 {
		t.Fatalf("expected 2 runs (failed resumed + cold-start retry), got %d err=%v", len(runs), err)
	}
	retryRun := runs[1]
	if !retryRun.ColdRetry || retryRun.ResumeRequested == nil || *retryRun.ResumeRequested || retryRun.UsageBaseID != "" || retryRun.TurnID != res2.Turn.ID || retryRun.ParkedSessionID != "" || retryRun.State != domain.RunStateQueued {
		t.Fatalf("unexpected cold-start retry run: %+v", retryRun)
	}
	turnAfter, err := st.Threads().GetTurn(ctx, scope, res2.Turn.ID)
	if err != nil || turnAfter.Status != domain.TurnStatusRunning || turnAfter.ActiveRunID != retryRun.ID || turnAfter.CompletedAt != nil {
		t.Fatalf("expected turn reset to running on retry run, got %+v err=%v", turnAfter, err)
	}

	// Verify the retry Outbox prompt carries Turn 1's cold-start history.
	tasks, err := st.Outbox().LeaseDueOutbox(ctx, now.Add(time.Second), time.Minute, 10)
	if err != nil {
		t.Fatalf("LeaseDueOutbox: %v", err)
	}
	var retryPayload string
	for _, task := range tasks {
		if strings.Contains(string(task.PayloadJSON), retryRun.ID) {
			retryPayload = string(task.PayloadJSON)
		}
	}
	if !strings.Contains(retryPayload, "记住代号 Orion") || !strings.Contains(retryPayload, "已记住代号 Orion") {
		t.Fatalf("cold-start retry prompt missing turn 1 context: %s", retryPayload)
	}

	// If the cold-start retry also fails, it MUST NOT loop.
	_ = st.Runs().TransitionRunState(ctx, scope, retryRun.ID, domain.RunStateQueued, domain.RunStateDispatching, domain.RunPatch{UpdatedAt: now.Add(time.Second)})
	_ = st.Runs().TransitionRunState(ctx, scope, retryRun.ID, domain.RunStateDispatching, domain.RunStateRunning, domain.RunPatch{UpdatedAt: now.Add(time.Second)})
	_ = st.Runs().TransitionRunState(ctx, scope, retryRun.ID, domain.RunStateRunning, domain.RunStateFailedFatal, domain.RunPatch{
		ErrorMessage: `conversation "anything" not found`,
		UpdatedAt:    now.Add(time.Second),
	})
	failedRetry, _ := st.Runs().GetRun(ctx, scope, retryRun.ID)
	eng.OnRunTerminal(ctx, scope, failedRetry, nil)

	runsFinal, _ := st.Runs().ListRunsByThread(ctx, scope, mainThread.ID)
	if len(runsFinal) != 2 {
		t.Fatalf("cold-start retry failure must not loop, expected 2 total runs, got %d", len(runsFinal))
	}
}

func TestDerivedMatterTurnCompletionEmitsVerifyingMilestoneWithOriginChannel(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	scope := domain.DefaultAuthScope()
	st, eng := openThreadTestEngine(t)

	var payloads []engine.MatterMilestonePayload
	eng.SetMatterMilestoneHook(func(p engine.MatterMilestonePayload, _ domain.Turn) {
		payloads = append(payloads, p)
	})

	// Canonical main thread defaults to "web", while the triggering turn comes from "feishu:personal".
	mainThread, err := eng.EnsureMainThread(ctx, scope, domain.DefaultSpaceID)
	if err != nil {
		t.Fatalf("EnsureMainThread: %v", err)
	}
	now := time.Now().UTC()
	originTurn, err := st.Threads().CreateTurn(ctx, scope, domain.Turn{
		ID:            domain.NewID(),
		TenantID:      scope.TenantID,
		ThreadID:      mainThread.ID,
		SourceChannel: "feishu:personal",
		SourceActor:   "owner",
		Origin:        "channel",
		UserText:      "深度调研架构并给我报告",
		Status:        domain.TurnStatusSucceeded,
		CreatedAt:     now,
		CompletedAt:   &now,
	})
	if err != nil {
		t.Fatalf("CreateTurn origin: %v", err)
	}

	matter, matterThread, err := eng.PromoteThreadToMatter(ctx, scope, mainThread.ID, engine.PromoteThreadInput{
		Title:        "架构深度调研",
		OriginTurnID: originTurn.ID,
		Fork:         true,
	})
	if err != nil {
		t.Fatalf("PromoteThreadToMatter: %v", err)
	}
	if matter.SourceChannel != "feishu:personal" || matterThread.SourceChannel != "feishu:personal" {
		t.Fatalf("expected inherited source channel feishu:personal, got matter=%q thread=%q", matter.SourceChannel, matterThread.SourceChannel)
	}

	// Simulate manual trigger from Web: matter must transition intake -> active automatically.
	sendRes, err := eng.SendThreadTurn(ctx, scope, matterThread.ID, engine.SendThreadTurnInput{
		Prompt:            "开始调研",
		HarnessInstanceID: "codex",
		SourceChannel:     "web",
		Origin:            "web",
	})
	if err != nil {
		t.Fatalf("SendThreadTurn matter: %v", err)
	}
	activeMatter, err := st.Matters().GetMatter(ctx, scope, matter.ID)
	if err != nil || activeMatter.State != domain.MatterStateActive {
		t.Fatalf("expected active matter after first turn dispatch, got %+v err=%v", activeMatter, err)
	}

	// Complete the worker turn -> must enter verifying and enqueue milestone carrying "feishu:personal".
	_ = st.Runs().TransitionRunState(ctx, scope, sendRes.Run.ID, domain.RunStateQueued, domain.RunStateDispatching, domain.RunPatch{UpdatedAt: now.Add(time.Second)})
	_ = st.Runs().TransitionRunState(ctx, scope, sendRes.Run.ID, domain.RunStateDispatching, domain.RunStateRunning, domain.RunPatch{UpdatedAt: now.Add(time.Second)})
	_ = st.Runs().TransitionRunState(ctx, scope, sendRes.Run.ID, domain.RunStateRunning, domain.RunStateSucceeded, domain.RunPatch{
		Summary:   "已完成调研结论摘要",
		UpdatedAt: now.Add(2 * time.Second),
	})
	_ = st.Threads().CompleteTurn(ctx, scope, sendRes.Turn.ID, domain.TurnStatusSucceeded, "已完成调研：发现 2 处核心风险。", now.Add(2*time.Second))
	doneRun, _ := st.Runs().GetRun(ctx, scope, sendRes.Run.ID)
	eng.OnRunTerminal(ctx, scope, doneRun, nil)

	verifyingMatter, err := st.Matters().GetMatter(ctx, scope, matter.ID)
	if err != nil || verifyingMatter.State != domain.MatterStateVerifying {
		t.Fatalf("expected verifying matter after worker completion, got %+v err=%v", verifyingMatter, err)
	}
	tasks, err := st.Outbox().LeaseDueOutbox(ctx, now.Add(5*time.Second), time.Minute, 20)
	if err != nil {
		t.Fatalf("LeaseDueOutbox: %v", err)
	}
	var handled bool
	for _, task := range tasks {
		if task.Topic == engine.OutboxTopicMatterMilestone {
			if err := eng.HandleMatterMilestoneOutbox(ctx, task); err != nil {
				t.Fatalf("HandleMatterMilestoneOutbox: %v", err)
			}
			handled = true
		}
	}
	if !handled || len(payloads) != 1 {
		t.Fatalf("expected 1 delivered milestone payload, handled=%v payloads=%+v", handled, payloads)
	}
	if payloads[0].SourceChannel != "feishu:personal" || !strings.Contains(payloads[0].Summary, "发现 2 处核心风险") {
		t.Fatalf("unexpected milestone payload: %+v", payloads[0])
	}

	// Follow-up round from verifying must re-enter active and emit a second distinct milestone receipt.
	sendRes2, err := eng.SendThreadTurn(ctx, scope, matterThread.ID, engine.SendThreadTurnInput{
		Prompt:            "补充性能数据",
		HarnessInstanceID: "codex",
		SourceChannel:     "feishu:personal",
		Origin:            "channel",
		SenderTrust:       domain.SenderTrustOwner,
	})
	if err != nil {
		t.Fatalf("SendThreadTurn follow-up: %v", err)
	}
	_ = st.Runs().TransitionRunState(ctx, scope, sendRes2.Run.ID, domain.RunStateQueued, domain.RunStateDispatching, domain.RunPatch{UpdatedAt: now.Add(6 * time.Second)})
	_ = st.Runs().TransitionRunState(ctx, scope, sendRes2.Run.ID, domain.RunStateDispatching, domain.RunStateRunning, domain.RunPatch{UpdatedAt: now.Add(6 * time.Second)})
	_ = st.Runs().TransitionRunState(ctx, scope, sendRes2.Run.ID, domain.RunStateRunning, domain.RunStateSucceeded, domain.RunPatch{
		Summary:   "已补充基准数据",
		UpdatedAt: now.Add(7 * time.Second),
	})
	_ = st.Threads().CompleteTurn(ctx, scope, sendRes2.Turn.ID, domain.TurnStatusSucceeded, "已补充基准数据：7us/op。", now.Add(7*time.Second))
	doneRun2, _ := st.Runs().GetRun(ctx, scope, sendRes2.Run.ID)
	eng.OnRunTerminal(ctx, scope, doneRun2, nil)
	tasks2, err := st.Outbox().LeaseDueOutbox(ctx, now.Add(10*time.Second), time.Minute, 20)
	if err != nil {
		t.Fatalf("LeaseDueOutbox round 2: %v", err)
	}
	for _, task := range tasks2 {
		if task.Topic == engine.OutboxTopicMatterMilestone {
			if err := eng.HandleMatterMilestoneOutbox(ctx, task); err != nil {
				t.Fatalf("HandleMatterMilestoneOutbox round 2: %v", err)
			}
		}
	}
	if len(payloads) != 2 || !strings.Contains(payloads[1].Summary, "7us/op") {
		t.Fatalf("expected second milestone payload, got %+v", payloads)
	}
}

func TestLegacyIntakeMatterFallsBackToOriginTurnChannelOnCompletion(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	scope := domain.DefaultAuthScope()
	st, eng := openThreadTestEngine(t)

	var payloads []engine.MatterMilestonePayload
	eng.SetMatterMilestoneHook(func(p engine.MatterMilestonePayload, _ domain.Turn) {
		payloads = append(payloads, p)
	})
	now := time.Now().UTC()
	mainThread, err := eng.EnsureMainThread(ctx, scope, domain.DefaultSpaceID)
	if err != nil {
		t.Fatalf("EnsureMainThread: %v", err)
	}
	originTurn, err := st.Threads().CreateTurn(ctx, scope, domain.Turn{
		ID:            domain.NewID(),
		TenantID:      scope.TenantID,
		ThreadID:      mainThread.ID,
		SourceChannel: "feishu:personal",
		Origin:        "channel",
		UserText:      "旧飞书任务",
		Status:        domain.TurnStatusSucceeded,
		CreatedAt:     now,
		CompletedAt:   &now,
	})
	if err != nil {
		t.Fatalf("CreateTurn origin: %v", err)
	}
	childThread := domain.Thread{
		ID:            domain.NewID(),
		TenantID:      scope.TenantID,
		SpaceID:       domain.DefaultSpaceID,
		OwnerUserID:   scope.UserID,
		Kind:          domain.ThreadKindMatter,
		State:         domain.ThreadStateOpen,
		Title:         "历史空壳事项",
		SourceChannel: "web",
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := st.Threads().CreateThread(ctx, scope, childThread); err != nil {
		t.Fatalf("CreateThread child: %v", err)
	}
	legacyMatter := domain.Matter{
		ID:             domain.NewID(),
		TenantID:       scope.TenantID,
		SpaceID:        domain.DefaultSpaceID,
		ThreadID:       childThread.ID,
		OriginThreadID: mainThread.ID,
		OriginTurnID:   originTurn.ID,
		OwnerUserID:    scope.UserID,
		Kind:           domain.MatterKindGeneral,
		Mode:           domain.MatterModeAuto,
		State:          domain.MatterStateIntake,
		Title:          "历史空壳事项",
		SourceChannel:  "web",
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := st.Matters().CreateMatter(ctx, scope, legacyMatter); err != nil {
		t.Fatalf("CreateMatter legacy: %v", err)
	}
	turnID := domain.NewID()
	runID := domain.NewID()
	if _, err := st.Threads().CreateTurn(ctx, scope, domain.Turn{
		ID:            turnID,
		TenantID:      scope.TenantID,
		ThreadID:      childThread.ID,
		SourceChannel: "web",
		Origin:        "web",
		UserText:      "run",
		AssistantText: "历史任务执行完毕",
		ActiveRunID:   runID,
		Status:        domain.TurnStatusSucceeded,
		CreatedAt:     now,
		CompletedAt:   &now,
	}); err != nil {
		t.Fatalf("CreateTurn child: %v", err)
	}
	run := domain.Run{
		ID:                runID,
		TenantID:          scope.TenantID,
		MatterID:          legacyMatter.ID,
		ThreadID:          childThread.ID,
		TurnID:            turnID,
		NodeID:            "node-1",
		HarnessInstanceID: "mock",
		State:             domain.RunStateSucceeded,
		Summary:           "历史任务执行完毕",
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	if err := st.Runs().CreateRun(ctx, scope, run); err != nil {
		t.Fatalf("CreateRun legacy: %v", err)
	}
	eng.OnRunTerminal(ctx, scope, run, nil)

	updated, err := st.Matters().GetMatter(ctx, scope, legacyMatter.ID)
	if err != nil || updated.State != domain.MatterStateVerifying {
		t.Fatalf("expected legacy intake matter transitioned to verifying, got %+v err=%v", updated, err)
	}
	tasks, err := st.Outbox().LeaseDueOutbox(ctx, now.Add(time.Second), time.Minute, 10)
	if err != nil {
		t.Fatalf("LeaseDueOutbox: %v", err)
	}
	for _, task := range tasks {
		if task.Topic == engine.OutboxTopicMatterMilestone {
			if err := eng.HandleMatterMilestoneOutbox(ctx, task); err != nil {
				t.Fatalf("HandleMatterMilestoneOutbox: %v", err)
			}
		}
	}
	if len(payloads) != 1 || payloads[0].SourceChannel != "feishu:personal" {
		t.Fatalf("expected origin turn fallback channel feishu:personal, got %+v", payloads)
	}
}

func TestSendThreadTurnInheritsRepoDirAndWritableDefaultWorkdir(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, eng := openThreadTestEngine(t)
	scope := domain.DefaultAuthScope()

	// 1. Follow-up turn on a legacy repo_dir thread must inherit RepoDir and BaseRef instead of bare Workdir.
	th, err := eng.CreateThread(ctx, scope, engine.CreateThreadInput{
		SpaceID: domain.DefaultSpaceID,
		Title:   "legacy repo thread",
	})
	if err != nil {
		t.Fatalf("CreateThread: %v", err)
	}
	r1, err := eng.SendThreadTurn(ctx, scope, th.ID, engine.SendThreadTurnInput{
		Prompt:            "first turn in repo",
		HarnessInstanceID: "codex",
		RepoDir:           "/tmp/example-repo",
		BaseRef:           "main",
	})
	if err != nil || r1.Run == nil {
		t.Fatalf("first turn failed: %v", err)
	}
	now := time.Now().UTC()
	_ = st.Threads().CompleteTurn(ctx, scope, r1.Turn.ID, domain.TurnStatusSucceeded, "done", now)
	_ = st.Runs().TransitionRunState(ctx, scope, r1.Run.ID, domain.RunStateQueued, domain.RunStateDispatching, domain.RunPatch{UpdatedAt: now})
	_ = st.Runs().TransitionRunState(ctx, scope, r1.Run.ID, domain.RunStateDispatching, domain.RunStateRunning, domain.RunPatch{UpdatedAt: now})
	_ = st.Runs().TransitionRunState(ctx, scope, r1.Run.ID, domain.RunStateRunning, domain.RunStateSucceeded, domain.RunPatch{UpdatedAt: now})

	r2, err := eng.SendThreadTurn(ctx, scope, th.ID, engine.SendThreadTurnInput{
		Prompt:            "follow-up turn without explicit repo_dir",
		HarnessInstanceID: "codex",
	})
	if err != nil || r2.Run == nil {
		t.Fatalf("second turn failed: %v", err)
	}
	if r2.Run.RepoDir != "/tmp/example-repo" || r2.Run.BaseRef != "main" {
		t.Fatalf("expected follow-up turn to inherit RepoDir=/tmp/example-repo BaseRef=main, got repo_dir=%q base_ref=%q workdir=%q",
			r2.Run.RepoDir, r2.Run.BaseRef, r2.Run.Workdir)
	}

	// 2. Updating ChannelMask AllowedTools must skip stale parked native sessions so the next
	// turn cold-starts with the refreshed MCP tool allowlist.
	if _, err := eng.CreateChannelMask(ctx, scope, engine.CreateChannelMaskInput{
		ID:                  "mask-session-check",
		DisplayName:         "Session Check Mask",
		Visibility:          domain.VisibilityPrivate,
		DefaultCapabilityID: "strict-review",
	}); err != nil {
		t.Fatalf("CreateChannelMask: %v", err)
	}
	th2, err := eng.CreateThread(ctx, scope, engine.CreateThreadInput{
		SpaceID:      domain.DefaultSpaceID,
		Title:        "mask session thread",
		OriginMaskID: "mask-session-check",
	})
	if err != nil {
		t.Fatalf("CreateThread th2: %v", err)
	}
	r3, err := eng.SendThreadTurn(ctx, scope, th2.ID, engine.SendThreadTurnInput{
		Prompt:  "run writable turn with explicit repo dir",
		RepoDir: "/tmp/example-repo",
	})
	if err != nil || r3.Run == nil {
		t.Fatalf("third turn failed: %v", err)
	}
	if r3.Run.RepoDir != "/tmp/example-repo" || r3.Run.Workdir != "" {
		t.Fatalf("expected explicit RepoDir preserved, got repo_dir=%q workdir=%q",
			r3.Run.RepoDir, r3.Run.Workdir)
	}

	staleAt := time.Now().UTC().Add(-2 * time.Minute)
	if err := st.Threads().UpsertThreadSession(ctx, scope, domain.ThreadSession{
		TenantID:          scope.TenantID,
		ThreadID:          th2.ID,
		MaskID:            "mask-session-check",
		NodeID:            r3.Run.NodeID,
		HarnessInstanceID: r3.Run.HarnessInstanceID,
		WorkdirKey:        domain.WorkspaceKey(r3.Run.Workdir, r3.Run.RepoDir),
		NativeSessionID:   "sess-old-before-tools",
		UpdatedAt:         staleAt,
	}); err != nil {
		t.Fatalf("UpsertThreadSession: %v", err)
	}
	doneAt := time.Now().UTC()
	_ = st.Threads().CompleteTurn(ctx, scope, r3.Turn.ID, domain.TurnStatusSucceeded, "done", doneAt)
	_ = st.Runs().TransitionRunState(ctx, scope, r3.Run.ID, domain.RunStateQueued, domain.RunStateDispatching, domain.RunPatch{UpdatedAt: doneAt})
	_ = st.Runs().TransitionRunState(ctx, scope, r3.Run.ID, domain.RunStateDispatching, domain.RunStateRunning, domain.RunPatch{UpdatedAt: doneAt})
	_ = st.Runs().TransitionRunState(ctx, scope, r3.Run.ID, domain.RunStateRunning, domain.RunStateSucceeded, domain.RunPatch{UpdatedAt: doneAt})

	newTools := []string{"alex_context_search", "alex_schedule_wakeup", "alex_cancel_timer"}
	if _, err := eng.UpdateChannelMask(ctx, scope, "mask-session-check", engine.UpdateChannelMaskInput{
		AllowedTools: &newTools,
	}); err != nil {
		t.Fatalf("UpdateChannelMask: %v", err)
	}
	r4, err := eng.SendThreadTurn(ctx, scope, th2.ID, engine.SendThreadTurnInput{
		Prompt: "verify fresh session after tool update",
	})
	if err != nil || r4.Run == nil {
		t.Fatalf("fourth turn failed: %v", err)
	}
	if r4.Run.ParkedSessionID != "" {
		t.Fatalf("expected stale parked session skipped after ChannelMask update, got %q", r4.Run.ParkedSessionID)
	}
}
