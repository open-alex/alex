package engine_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/fsroot"
	"github.com/open-alex/alex/internal/store/sqlite"
)

func TestAgentProfileAffinitySoulInjectionAndSessionIsolation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	scope := domain.DefaultAuthScope()

	home, err := fsroot.ResolveHome(t.TempDir())
	if err != nil {
		t.Fatalf("ResolveHome: %v", err)
	}
	hubRoot, err := home.OpenHub("default", true)
	if err != nil {
		t.Fatalf("OpenHub: %v", err)
	}
	t.Cleanup(func() { _ = hubRoot.Close() })
	brain := fsroot.NewBrainStore(hubRoot)

	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "alex.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	now := time.Now().UTC()
	for _, n := range []domain.Node{
		{
			ID:               "local-workstation",
			Name:             "Mac",
			State:            domain.NodeStateOnline,
			HarnessInstances: []string{"agy", "codex"},
			CapacitySlots:    4,
			LastHeartbeatAt:  &now,
		},
		{
			ID:               "linux-devbox",
			Name:             "Linux",
			State:            domain.NodeStateOnline,
			HarnessInstances: []string{"agy", "codex"},
			CapacitySlots:    8,
			LastHeartbeatAt:  &now,
		},
	} {
		if err := st.Nodes().UpsertNode(ctx, scope, n); err != nil {
			t.Fatalf("UpsertNode %s: %v", n.ID, err)
		}
	}

	eng := engine.NewService(st, obs.NewMetrics())
	eng.SetBrainStore(brain)

	routerProfile, err := eng.CreateAgentProfile(ctx, scope, engine.CreateAgentProfileInput{
		ID:             "personal-alex",
		SpaceID:        "personal",
		Name:           "Alex 主助理",
		Role:           domain.AgentRoleRouter,
		DefaultHarness: "agy",
		DefaultNodeID:  "local-workstation",
		DefaultWorkdir: "/work/Alex",
		AllowedTools:   []string{"alex_open_matter", "alex_schedule_wakeup"},
		SoulMarkdown:   "你是理性、直接的个人中枢助理，禁止废话。",
		MemoryMarkdown: "- 主源码位于 local-workstation:/work/Alex",
	})
	if err != nil {
		t.Fatalf("CreateAgentProfile: %v", err)
	}
	if routerProfile.SoulMarkdown == "" || routerProfile.MemoryMarkdown == "" {
		t.Fatalf("expected Brain docs persisted and loaded, got %+v", routerProfile)
	}

	// Route inbound P2P chat bound to personal-alex AgentProfile -> auto-binds AgentID onto Thread.
	route, err := eng.ResolveInboundRoute(ctx, scope, engine.RouteInboundChannelInput{
		Channel:      "feishu:personal",
		SessionKey:   "p2p:oc_1",
		ChatID:       "oc_1",
		ChatType:     "p2p",
		SpaceID:      "personal",
		P2PMode:      "dedicated",
		AgentID:      "personal-alex",
		DefaultTitle: "个人飞书 · Alex",
	})
	if err != nil || route.Thread.AgentID != "personal-alex" {
		t.Fatalf("expected routed thread bound to personal-alex, got %+v err=%v", route, err)
	}

	// Sending a turn without specifying harness/node/workdir inherits profile defaults + router readonly + soul/memory preamble.
	res, err := eng.SendThreadTurn(ctx, scope, route.Thread.ID, engine.SendThreadTurnInput{
		Prompt: "检查下现状",
	})
	if err != nil || res.Queued || res.Run == nil {
		t.Fatalf("SendThreadTurn: %+v err=%v", res, err)
	}
	if res.Run.NodeID != "local-workstation" || res.Run.HarnessInstanceID != "agy" || res.Run.Workdir != "/work/Alex" || !res.Run.ReadOnly {
		t.Fatalf("expected agent affinity/defaults applied (local-workstation/agy//work/Alex/readonly), got %+v", res.Run)
	}
	tasks, err := st.Outbox().LeaseDueOutbox(ctx, now.Add(time.Second), time.Minute, 10)
	if err != nil || len(tasks) == 0 {
		t.Fatalf("LeaseDueOutbox: %v", err)
	}
	payload := string(tasks[0].PayloadJSON)
	if !strings.Contains(payload, "[Agent Soul: Alex 主助理]") ||
		!strings.Contains(payload, "[Agent Memory Index]") ||
		!strings.Contains(payload, "[Router Role Policy]") {
		t.Fatalf("expected soul, memory, and router policy injected on cold start, got: %s", payload)
	}

	// Park native session under personal-alex, then verify switching Thread.AgentID isolates ThreadSession.
	_ = st.Threads().CompleteTurn(ctx, scope, res.Turn.ID, domain.TurnStatusSucceeded, "ok", now)
	_ = st.Runs().TransitionRunState(ctx, scope, res.Run.ID, domain.RunStateQueued, domain.RunStateDispatching, domain.RunPatch{UpdatedAt: now})
	_ = st.Runs().TransitionRunState(ctx, scope, res.Run.ID, domain.RunStateDispatching, domain.RunStateRunning, domain.RunPatch{UpdatedAt: now})
	_ = st.Runs().TransitionRunState(ctx, scope, res.Run.ID, domain.RunStateRunning, domain.RunStateSucceeded, domain.RunPatch{ParkedSessionID: "sess-personal-1", UpdatedAt: now})
	finRun, _ := st.Runs().GetRun(ctx, scope, res.Run.ID)
	eng.OnRunTerminal(ctx, scope, finRun, nil)

	if _, err := eng.CreateAgentProfile(ctx, scope, engine.CreateAgentProfileInput{
		ID:             "work-coder",
		SpaceID:        "personal",
		Name:           "研发助手",
		Role:           domain.AgentRoleWorker,
		DefaultHarness: "agy",
		DefaultNodeID:  "local-workstation",
		DefaultWorkdir: "/work/Alex",
	}); err != nil {
		t.Fatalf("CreateAgentProfile work-coder: %v", err)
	}
	nextAgent := "work-coder"
	if _, err := eng.UpdateThread(ctx, scope, route.Thread.ID, engine.UpdateThreadInput{AgentID: &nextAgent}); err != nil {
		t.Fatalf("UpdateThread agent_id: %v", err)
	}
	res2, err := eng.SendThreadTurn(ctx, scope, route.Thread.ID, engine.SendThreadTurnInput{
		Prompt: "换人格继续",
	})
	if err != nil || res2.Run == nil {
		t.Fatalf("SendThreadTurn 2: %+v err=%v", res2, err)
	}
	if res2.Run.ParkedSessionID != "" {
		t.Fatalf("expected isolated fresh session after switching agent_id, got %q", res2.Run.ParkedSessionID)
	}
}

func TestThreadWakeupTimerLifecycleCapAndWaitingExternal(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	scope := domain.DefaultAuthScope()
	st, eng := openThreadTestEngine(t)

	mainThread, err := eng.EnsureMainThread(ctx, scope, domain.DefaultSpaceID)
	if err != nil {
		t.Fatalf("EnsureMainThread: %v", err)
	}
	matter, matterThread, err := eng.PromoteThreadToMatter(ctx, scope, mainThread.ID, engine.PromoteThreadInput{
		Title: "等待外部 CI 回调",
		Fork:  true,
	})
	if err != nil {
		t.Fatalf("PromoteThreadToMatter: %v", err)
	}
	// Move matter intake -> active so MarkWaitingExternal can transition active -> waiting_external.
	if _, err := eng.MoveMatter(ctx, scope, matter.ID, domain.MatterStateActive, "started"); err != nil {
		t.Fatalf("MoveMatter active: %v", err)
	}

	// Reject sub-minimum delay (<10s).
	if _, err := eng.ScheduleThreadWakeup(ctx, scope, engine.ScheduleWakeupInput{
		ThreadID:     matterThread.ID,
		Prompt:       "too fast",
		DelaySeconds: 3,
	}); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for <10s delay, got %v", err)
	}

	// Schedule first wakeup with MarkWaitingExternal=true.
	tm1, err := eng.ScheduleThreadWakeup(ctx, scope, engine.ScheduleWakeupInput{
		ThreadID:            matterThread.ID,
		Prompt:              "复查 CI 状态并汇报",
		Reason:              "CI 流水线检查",
		DelaySeconds:        600,
		CancelOnKey:         "ci:pr-42",
		MarkWaitingExternal: true,
		HarnessInstanceID:   "agy",
	})
	if err != nil {
		t.Fatalf("ScheduleThreadWakeup 1: %v", err)
	}
	gotM, err := st.Matters().GetMatter(ctx, scope, matter.ID)
	if err != nil || gotM.State != domain.MatterStateWaitingExternal {
		t.Fatalf("expected matter transitioned to waiting_external, got %+v err=%v", gotM, err)
	}

	// Schedule 7 more timers to hit the hard per-thread cap of 8; the 9th must fail with ErrConflict.
	for i := 2; i <= 8; i++ {
		if _, err := eng.ScheduleThreadWakeup(ctx, scope, engine.ScheduleWakeupInput{
			ThreadID:     matterThread.ID,
			Prompt:       "extra check",
			DelaySeconds: int64(600 + i*10),
			CancelOnKey:  "batch-cancel",
		}); err != nil {
			t.Fatalf("ScheduleThreadWakeup %d: %v", i, err)
		}
	}
	if _, err := eng.ScheduleThreadWakeup(ctx, scope, engine.ScheduleWakeupInput{
		ThreadID:     matterThread.ID,
		Prompt:       "overflow check",
		DelaySeconds: 900,
	}); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected ErrConflict on 9th timer per thread, got %v", err)
	}

	// Cancel the 7 extra timers by cancel_on_key.
	canceled, err := eng.CancelThreadTimers(ctx, scope, "", "batch-cancel")
	if err != nil || canceled != 7 {
		t.Fatalf("expected 7 canceled timers, got %d err=%v", canceled, err)
	}
	listed, err := eng.ListThreadTimers(ctx, scope, matterThread.ID)
	if err != nil || len(listed) != 1 || listed[0].Timer.ID != tm1.ID {
		t.Fatalf("expected only tm1 remaining, got %+v err=%v", listed, err)
	}

	// Fire tm1 via HandleThreadWakeupTimer -> transitions matter waiting_external -> active and dispatches wakeup turn!
	if err := eng.HandleThreadWakeupTimer(ctx, tm1); err != nil {
		t.Fatalf("HandleThreadWakeupTimer: %v", err)
	}
	gotM, err = st.Matters().GetMatter(ctx, scope, matter.ID)
	if err != nil || gotM.State != domain.MatterStateActive {
		t.Fatalf("expected matter woken back to active, got %+v err=%v", gotM, err)
	}
	turns, err := st.Threads().ListTurnsByThread(ctx, scope, matterThread.ID, 10)
	if err != nil || len(turns) != 1 || turns[0].Origin != "timer" || !strings.Contains(turns[0].UserText, "复查 CI 状态并汇报") {
		t.Fatalf("expected timer wakeup turn created, got %+v err=%v", turns, err)
	}
}
