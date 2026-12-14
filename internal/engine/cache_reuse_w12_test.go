package engine_test

import (
	"context"
	"encoding/json/v2"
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

func TestW12ReadOnlyResumeInterveningDeltaFingerprintAffinityWorktreeAndTimer(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "w12.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	home, err := fsroot.ResolveHome(t.TempDir())
	if err != nil {
		t.Fatalf("resolve home: %v", err)
	}
	hubRoot, err := home.OpenHub("default", false)
	if err != nil {
		t.Fatalf("open hub: %v", err)
	}
	t.Cleanup(func() { _ = hubRoot.Close() })

	eng := engine.NewService(st, obs.NewMetrics())
	eng.SetBrainStore(fsroot.NewBrainStore(hubRoot))
	t.Cleanup(eng.Close)
	scope := domain.DefaultAuthScope()
	now := time.Now().UTC()

	for _, n := range []domain.Node{
		{
			ID:               "node-a",
			TenantID:         scope.TenantID,
			Name:             "Node A",
			State:            domain.NodeStateOnline,
			CapacitySlots:    4,
			HarnessInstances: []string{"agy", "claude-code", "codex"},
			Capabilities:     []string{domain.NodeCapPrincipalIsolation, domain.NodeCapWorktreeScope, domain.NodeCapUsageAccounting},
			LastHeartbeatAt:  &now,
		},
		{
			ID:               "node-b",
			TenantID:         scope.TenantID,
			Name:             "Node B",
			State:            domain.NodeStateOnline,
			CapacitySlots:    4,
			HarnessInstances: []string{"agy", "claude-code", "codex"},
			Capabilities:     []string{domain.NodeCapPrincipalIsolation, domain.NodeCapWorktreeScope, domain.NodeCapUsageAccounting},
			LastHeartbeatAt:  &now,
		},
	} {
		if err := st.Nodes().UpsertNode(ctx, scope, n); err != nil {
			t.Fatalf("upsert node %s: %v", n.ID, err)
		}
	}
	for _, cp := range []domain.CapabilityProfile{
		{ID: "cap-agy", TenantID: scope.TenantID, Name: "AGY", HarnessInstanceID: "agy", CostTier: "medium", SpeedTier: "fast", Priority: 10, IsDefault: true, Enabled: true, CreatedAt: now, UpdatedAt: now},
		{ID: "cap-claude", TenantID: scope.TenantID, Name: "Claude", HarnessInstanceID: "claude-code", CostTier: "medium", SpeedTier: "medium", Priority: 20, Enabled: true, CreatedAt: now, UpdatedAt: now},
		{ID: "cap-codex-only", TenantID: scope.TenantID, Name: "Codex Only", HarnessInstanceID: "codex", CostTier: "medium", SpeedTier: "medium", Priority: 30, Enabled: true, CreatedAt: now, UpdatedAt: now},
	} {
		if err := st.Capabilities().CreateCapabilityProfile(ctx, scope, cp); err != nil {
			t.Fatalf("create cap %s: %v", cp.ID, err)
		}
	}

	completeRun := func(r domain.Run, sessID, reply string) {
		t.Helper()
		ts := time.Now().UTC()
		if err := st.Threads().CompleteTurn(ctx, scope, r.TurnID, domain.TurnStatusSucceeded, reply, ts); err != nil {
			t.Fatalf("CompleteTurn: %v", err)
		}
		for _, pair := range [][2]domain.RunState{
			{domain.RunStateQueued, domain.RunStateDispatching},
			{domain.RunStateDispatching, domain.RunStateRunning},
			{domain.RunStateRunning, domain.RunStateSucceeded},
		} {
			if err := st.Runs().TransitionRunState(ctx, scope, r.ID, pair[0], pair[1], domain.RunPatch{ParkedSessionID: sessID, UpdatedAt: ts}); err != nil {
				t.Fatalf("transition %s->%s: %v", pair[0], pair[1], err)
			}
		}
		done, err := st.Runs().GetRun(ctx, scope, r.ID)
		if err != nil {
			t.Fatal(err)
		}
		eng.OnRunTerminal(ctx, scope, done, nil)
	}

	latestDispatchPayload := func() engine.DispatchStartRunPayload {
		t.Helper()
		tasks, err := st.Outbox().LeaseDueOutbox(ctx, time.Now().Add(time.Minute), time.Hour, 100)
		if err != nil {
			t.Fatal(err)
		}
		var payload engine.DispatchStartRunPayload
		for _, task := range tasks {
			if task.Topic == engine.OutboxTopicNodeStartRun {
				if err := json.Unmarshal(task.PayloadJSON, &payload); err != nil {
					t.Fatal(err)
				}
			}
		}
		return payload
	}

	// 1. Main Thread (ReadOnly) parks and resumes via isolated ro: session + warm affinity + Admin tool profile!
	mainTh, err := eng.EnsureMainThread(ctx, scope, domain.SeedDefaultSpaceID)
	if err != nil {
		t.Fatal(err)
	}
	m1, err := eng.SendThreadTurn(ctx, scope, mainTh.ID, engine.SendThreadTurnInput{
		Prompt:            "查看系统状态",
		ReadOnly:          true,
		ExplicitNodeID:    "node-b",
		HarnessInstanceID: "claude-code",
	})
	if err != nil || m1.Run == nil {
		t.Fatalf("main T1: %v", err)
	}
	if m1.Run.ToolProfile != domain.ToolProfileAdmin || !strings.HasPrefix(m1.Run.SessionWorkspace, "ro:") {
		t.Fatalf("expected main T1 admin profile and ro: workspace, got profile=%q ws=%q", m1.Run.ToolProfile, m1.Run.SessionWorkspace)
	}
	_ = latestDispatchPayload()
	completeRun(*m1.Run, "main-ro-sess-1", "一切正常")

	// Main T2 without explicit node/harness must stay on warm (node-b, claude-code) and resume main-ro-sess-1!
	m2, err := eng.SendThreadTurn(ctx, scope, mainTh.ID, engine.SendThreadTurnInput{
		Prompt:   "继续看磁盘",
		ReadOnly: true,
	})
	if err != nil || m2.Run == nil {
		t.Fatalf("main T2: %v", err)
	}
	if m2.Run.NodeID != "node-b" || m2.Run.HarnessInstanceID != "claude-code" || m2.Run.ParkedSessionID != "main-ro-sess-1" {
		t.Fatalf("expected main ReadOnly warm resume on node-b/claude-code/main-ro-sess-1, got %s/%s/%q", m2.Run.NodeID, m2.Run.HarnessInstanceID, m2.Run.ParkedSessionID)
	}
	_ = latestDispatchPayload()
	completeRun(*m2.Run, "main-ro-sess-1", "磁盘充足")

	// 2. Writable topic thread: ReadOnly intervening turn does NOT poison rw session AND appends [Intervening Turns] delta!
	topicTh, err := eng.CreateThread(ctx, scope, engine.CreateThreadInput{
		SpaceID:       domain.SeedDefaultSpaceID,
		Title:         "W1.2 Cache Topic",
		SourceChannel: "feishu:bot1",
		SourceActor:   "Alice",
	})
	if err != nil {
		t.Fatal(err)
	}
	t1, err := eng.SendThreadTurn(ctx, scope, topicTh.ID, engine.SendThreadTurnInput{
		Prompt:            "修改配置文件",
		ExplicitNodeID:    "node-a",
		HarnessInstanceID: "codex",
		RepoDir:           "/repos/demo",
		SourceChannel:     "feishu:bot1",
		SourceActor:       "Alice",
		SourceActorID:     "ou_alice_001",
		SenderTrust:       domain.SenderTrustOwner,
	})
	if err != nil || t1.Run == nil {
		t.Fatalf("topic T1: %v", err)
	}
	if t1.Run.ToolProfile != domain.ToolProfileStandard || t1.Run.WorktreeScope != topicTh.ID {
		t.Fatalf("expected standard tool profile and worktree_scope=%s, got profile=%q scope=%q", topicTh.ID, t1.Run.ToolProfile, t1.Run.WorktreeScope)
	}
	// P0 #2: Atomic SetThreadWorktreeScopeIfEmpty must NOT clobber last_turn_at set by CreateTurn!
	reloadedTopic, err := st.Threads().GetThread(ctx, scope, topicTh.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloadedTopic.LastTurnAt == nil || reloadedTopic.WorktreeScope != topicTh.ID {
		t.Fatalf("expected SetThreadWorktreeScopeIfEmpty to preserve last_turn_at and set worktree_scope=%s, got last_turn_at=%v scope=%q", topicTh.ID, reloadedTopic.LastTurnAt, reloadedTopic.WorktreeScope)
	}
	pT1 := latestDispatchPayload()
	if pT1.PrincipalActor == "" || pT1.PrincipalActor == "owner" {
		t.Fatalf("expected channel turn to carry isolated PrincipalActor (not owner), got %q", pT1.PrincipalActor)
	}
	completeRun(*t1.Run, "rw-codex-1", "已准备修改方案")

	// Intervening ReadOnly turn on the same thread (separate ro: session).
	roMid, err := eng.SendThreadTurn(ctx, scope, topicTh.ID, engine.SendThreadTurnInput{
		Prompt:            "顺便查一下当前分支",
		ReadOnly:          true,
		ExplicitNodeID:    "node-a",
		HarnessInstanceID: "codex",
		RepoDir:           "/repos/demo",
		SourceChannel:     "feishu:bot1",
		SourceActor:       "Alice",
		SourceActorID:     "ou_alice_001",
		SenderTrust:       domain.SenderTrustOwner,
	})
	if err != nil || roMid.Run == nil {
		t.Fatalf("topic RO mid: %v", err)
	}
	if roMid.Run.ParkedSessionID != "" {
		t.Fatalf("ReadOnly run must NOT inherit writable rw-codex-1 session, got %q", roMid.Run.ParkedSessionID)
	}
	_ = latestDispatchPayload()
	completeRun(*roMid.Run, "ro-codex-1", "当前在 main 分支")

	// Next writable turn MUST STILL resume rw-codex-1 (not poisoned by roMid!) AND carry [Intervening Turns] delta!
	t2, err := eng.SendThreadTurn(ctx, scope, topicTh.ID, engine.SendThreadTurnInput{
		Prompt:            "开始改吧",
		ExplicitNodeID:    "node-a",
		HarnessInstanceID: "codex",
		RepoDir:           "/repos/demo",
		SourceChannel:     "feishu:bot1",
		SourceActor:       "Alice",
		SourceActorID:     "ou_alice_001",
		SenderTrust:       domain.SenderTrustOwner,
	})
	if err != nil || t2.Run == nil {
		t.Fatalf("topic T2: %v", err)
	}
	pT2 := latestDispatchPayload()
	if t2.Run.ParkedSessionID != "rw-codex-1" || t2.Run.UsageBaseID != t1.Run.ID {
		t.Fatalf("expected writable resume rw-codex-1 based on %s after ReadOnly turn, got sid=%q base=%q", t1.Run.ID, t2.Run.ParkedSessionID, t2.Run.UsageBaseID)
	}
	if !strings.Contains(pT2.Prompt, "[Intervening Turns]") || !strings.Contains(pT2.Prompt, "当前在 main 分支") {
		t.Fatalf("expected resumed prompt to include compact intervening ReadOnly turn delta, got:\n%s", pT2.Prompt)
	}
	completeRun(*t2.Run, "rw-codex-1", "修改完成")

	// 3. In-place PromoteThreadToMatter MUST preserve thread's WorktreeScope (no cwd mutation!).
	promotedMatter, promotedTh, err := eng.PromoteThreadToMatter(ctx, scope, topicTh.ID, engine.PromoteThreadInput{
		Title: "Promoted Matter",
		Fork:  false,
	})
	if err != nil {
		t.Fatalf("PromoteThreadToMatter: %v", err)
	}
	if promotedTh.WorktreeScope != topicTh.ID || promotedMatter.ID == topicTh.ID {
		t.Fatalf("expected in-place promotion to preserve worktree_scope=%s, got %q", topicTh.ID, promotedTh.WorktreeScope)
	}

	// 4. Timer wakeup reuses verified creator actor/channel (via CreatedByRunID) so ActorWorkspaceKey matches and resumes rw-codex-1!
	tm, err := eng.ScheduleThreadWakeup(ctx, scope, engine.ScheduleWakeupInput{
		ThreadID:          topicTh.ID,
		Prompt:            "复核测试结果",
		DelaySeconds:      60,
		HarnessInstanceID: "codex",
		CreatedByRunID:    t2.Run.ID,
	})
	if err != nil {
		t.Fatalf("ScheduleThreadWakeup: %v", err)
	}
	if err := eng.HandleThreadWakeupTimer(ctx, tm); err != nil {
		t.Fatalf("HandleThreadWakeupTimer: %v", err)
	}
	pTimer := latestDispatchPayload()
	if pTimer.ParkedSessionID != "rw-codex-1" || pTimer.WorktreeScope != topicTh.ID {
		t.Fatalf("expected timer wakeup to reuse creator actor key (resume rw-codex-1) and worktree_scope=%s, got sid=%q scope=%q", topicTh.ID, pTimer.ParkedSessionID, pTimer.WorktreeScope)
	}
	// Complete timer run so thread is idle for next sub-test.
	timerRun, err := st.Runs().GetRun(ctx, scope, pTimer.RunID)
	if err != nil {
		t.Fatal(err)
	}
	completeRun(timerRun, "rw-codex-1", "复核通过")
	// Replaying the same timer frame must be idempotently ignored!
	if err := eng.HandleThreadWakeupTimer(ctx, tm); err != nil {
		t.Fatalf("replay HandleThreadWakeupTimer: %v", err)
	}

	// 4b. P0 #5: Timer scheduled WITHOUT CreatedByRunID must NOT impersonate owner or Alice's session; it runs as isolated "timer".
	tmNoCreator, err := eng.ScheduleThreadWakeup(ctx, scope, engine.ScheduleWakeupInput{
		ThreadID:          topicTh.ID,
		Prompt:            "匿名定时提醒",
		DelaySeconds:      60,
		HarnessInstanceID: "codex",
	})
	if err != nil {
		t.Fatalf("ScheduleThreadWakeup(no creator): %v", err)
	}
	if err := eng.HandleThreadWakeupTimer(ctx, tmNoCreator); err != nil {
		t.Fatalf("HandleThreadWakeupTimer(no creator): %v", err)
	}
	pTimerAnon := latestDispatchPayload()
	if pTimerAnon.ParkedSessionID != "" || pTimerAnon.PrincipalActor == "owner" || pTimerAnon.PrincipalActor == pT1.PrincipalActor {
		t.Fatalf("unattributed timer must NOT resume Alice's session or impersonate owner, got sid=%q actor=%q", pTimerAnon.ParkedSessionID, pTimerAnon.PrincipalActor)
	}
	anonRun, err := st.Runs().GetRun(ctx, scope, pTimerAnon.RunID)
	if err != nil {
		t.Fatal(err)
	}
	completeRun(anonRun, "timer-only-sess", "提醒已发")

	// 4c. P1 #3: Intervening turns overflow (>6000 chars) must force cold-start rather than silently truncating newest turns!
	hugeReply := strings.Repeat("日志内容-", 1600)
	if _, err := st.Threads().CreateTurn(ctx, scope, domain.Turn{
		ThreadID:      topicTh.ID,
		Origin:        "system",
		Status:        domain.TurnStatusSucceeded,
		UserText:      "大段系统回执",
		AssistantText: hugeReply,
		CreatedAt:     time.Now().UTC(),
		CompletedAt:   new(time.Now().UTC()),
	}); err != nil {
		t.Fatal(err)
	}
	tOverflow, err := eng.SendThreadTurn(ctx, scope, topicTh.ID, engine.SendThreadTurnInput{
		Prompt:            "基于最新回执继续",
		ExplicitNodeID:    "node-a",
		HarnessInstanceID: "codex",
		RepoDir:           "/repos/demo",
		SourceChannel:     "feishu:bot1",
		SourceActor:       "Alice",
		SourceActorID:     "ou_alice_001",
		SenderTrust:       domain.SenderTrustOwner,
	})
	if err != nil || tOverflow.Run == nil {
		t.Fatalf("topic overflow turn: %v", err)
	}
	if tOverflow.Run.ParkedSessionID != "" {
		t.Fatalf("expected >6000-char intervening delta overflow to force cold-start, got sid=%q", tOverflow.Run.ParkedSessionID)
	}
	_ = latestDispatchPayload()
	completeRun(*tOverflow.Run, "rw-codex-fresh", "已冷启处理")

	// 4d. P1 #9: Unmasked owner thread MUST NOT cold-start merely because staticL0/profile changes!
	if _, err := eng.SaveOwnerProfile(ctx, scope, domain.OwnerProfile{
		Name:           "Owner Updated",
		Preferences:    "- Updated preference line that changes staticL0",
		ActiveProjects: "- Alex",
	}); err != nil {
		t.Fatal(err)
	}
	m3, err := eng.SendThreadTurn(ctx, scope, mainTh.ID, engine.SendThreadTurnInput{
		Prompt:   "编辑资料后继续聊天",
		ReadOnly: true,
	})
	if err != nil || m3.Run == nil || m3.Run.ParkedSessionID != "main-ro-sess-1" {
		t.Fatalf("expected unmasked owner thread to keep warm session across owner-profile edit, got run=%+v err=%v", m3.Run, err)
	}
	_ = latestDispatchPayload()
	completeRun(*m3.Run, "main-ro-sess-1", "依然命中缓存")

	// 4e. P1 #1: Existing in-flight Matter with prior repo runs preserves matter.ID as worktree_scope on upgrade!
	legacyMatter, err := eng.CreateMatter(ctx, scope, engine.CreateMatterInput{
		SpaceID: domain.SeedDefaultSpaceID,
		Title:   "Legacy Matter",
	})
	if err != nil {
		t.Fatal(err)
	}
	legacyTurn, err := st.Threads().CreateTurn(ctx, scope, domain.Turn{
		ThreadID:      legacyMatter.ThreadID,
		Origin:        "web",
		SourceChannel: "web",
		Status:        domain.TurnStatusSucceeded,
		UserText:      "pre-upgrade run",
		CreatedAt:     now.Add(-time.Hour),
		CompletedAt:   new(now.Add(-time.Hour)),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Runs().CreateRun(ctx, scope, domain.Run{
		ID:                domain.NewID(),
		TenantID:          scope.TenantID,
		MatterID:          legacyMatter.ID,
		ThreadID:          legacyMatter.ThreadID,
		TurnID:            legacyTurn.ID,
		NodeID:            "node-a",
		HarnessInstanceID: "codex",
		RepoDir:           "/repos/legacy",
		State:             domain.RunStateSucceeded,
		CreatedAt:         now.Add(-time.Hour),
		UpdatedAt:         now.Add(-time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	legacyNext, err := eng.SendThreadTurn(ctx, scope, legacyMatter.ThreadID, engine.SendThreadTurnInput{
		Prompt:            "继续修改",
		ExplicitNodeID:    "node-a",
		HarnessInstanceID: "codex",
		RepoDir:           "/repos/legacy",
	})
	if err != nil || legacyNext.Run == nil {
		t.Fatalf("legacy matter turn: %v", err)
	}
	if legacyNext.Run.WorktreeScope != legacyMatter.ID {
		t.Fatalf("expected existing in-flight Matter to preserve matter.ID=%s worktree_scope, got %q", legacyMatter.ID, legacyNext.Run.WorktreeScope)
	}
	_ = latestDispatchPayload()
	completeRun(*legacyNext.Run, "legacy-sess", "ok")

	// 5. Mask fingerprint: editing DisplayName does NOT break resume; editing AllowedTools DOES force cold start,
	// and DefaultCapabilityID (cap-codex-only) is NEVER bypassed by warm affinity!
	mask := domain.ChannelMask{
		ID:                  "mask-fp-test",
		DisplayName:         "External Helper",
		Visibility:          domain.VisibilityExternalSafe,
		ReadOnlyDefault:     true,
		DefaultSpaceID:      domain.SeedDefaultSpaceID,
		DefaultCapabilityID: "cap-codex-only",
		Enabled:             true,
		CreatedAt:           now,
		UpdatedAt:           now,
	}
	if err := st.Masks().CreateChannelMask(ctx, scope, mask); err != nil {
		t.Fatalf("CreateChannelMask: %v", err)
	}
	maskTh, err := eng.CreateThread(ctx, scope, engine.CreateThreadInput{
		SpaceID:       domain.SeedDefaultSpaceID,
		Title:         "Masked Dialogue",
		OriginMaskID:  mask.ID,
		SourceChannel: "feishu:ext",
	})
	if err != nil {
		t.Fatal(err)
	}
	mk1, err := eng.SendThreadTurn(ctx, scope, maskTh.ID, engine.SendThreadTurnInput{Prompt: "你好"})
	if err != nil || mk1.Run == nil {
		t.Fatalf("mask T1: %v", err)
	}
	if mk1.Run.HarnessInstanceID != "codex" || !mk1.Run.ReadOnly {
		t.Fatalf("expected mask T1 to follow cap-codex-only and ReadOnlyDefault, got %s ro=%v", mk1.Run.HarnessInstanceID, mk1.Run.ReadOnly)
	}
	_ = latestDispatchPayload()
	completeRun(*mk1.Run, "mask-sess-1", "您好")

	// Update non-L0 metadata (Description + UpdatedAt only; security & L0 bytes unchanged!) -> MUST STILL resume mask-sess-1!
	mask.Description = "Updated admin note only"
	mask.UpdatedAt = time.Now().UTC().Add(time.Minute)
	if err := st.Masks().UpdateChannelMask(ctx, scope, mask); err != nil {
		t.Fatal(err)
	}
	mk2, err := eng.SendThreadTurn(ctx, scope, maskTh.ID, engine.SendThreadTurnInput{Prompt: "再问一个问题"})
	if err != nil || mk2.Run == nil || mk2.Run.ParkedSessionID != "mask-sess-1" {
		t.Fatalf("expected mask non-L0 metadata edit to preserve resume mask-sess-1, got %+v err=%v", mk2.Run, err)
	}
	_ = latestDispatchPayload()
	completeRun(*mk2.Run, "mask-sess-1", "好的")

	// Update AllowedToolsRestricted / AllowedTools (security boundary changed!) -> MUST cold-start!
	mask.AllowedToolsRestricted = true
	mask.AllowedTools = []string{"alex_context_search"}
	mask.UpdatedAt = time.Now().UTC().Add(2 * time.Minute)
	if err := st.Masks().UpdateChannelMask(ctx, scope, mask); err != nil {
		t.Fatal(err)
	}
	mk3, err := eng.SendThreadTurn(ctx, scope, maskTh.ID, engine.SendThreadTurnInput{Prompt: "第三个问题"})
	if err != nil || mk3.Run == nil || mk3.Run.ParkedSessionID != "" {
		t.Fatalf("expected mask security edit to invalidate parked session and cold-start, got sid=%q err=%v", mk3.Run.ParkedSessionID, err)
	}
	// Verify mask capability cannot be overridden even if a warm claude-code session row is manually inserted!
	if err := st.Threads().UpsertThreadSession(ctx, scope, domain.ThreadSession{
		ThreadID:          maskTh.ID,
		MaskID:            mask.ID,
		NodeID:            "node-b",
		HarnessInstanceID: "claude-code",
		WorkdirKey:        mk3.Run.SessionWorkspace,
		NativeSessionID:   "rogue-claude-sess",
		MaskFingerprint:   mk3.Run.MaskFingerprint,
		ToolProfile:       mk3.Run.ToolProfile,
		UpdatedAt:         time.Now().UTC().Add(3 * time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	_ = latestDispatchPayload()
	completeRun(*mk3.Run, "mask-sess-2", "收到")
	mk4, err := eng.SendThreadTurn(ctx, scope, maskTh.ID, engine.SendThreadTurnInput{Prompt: "第四个问题"})
	if err != nil || mk4.Run == nil {
		t.Fatalf("mask T4: %v", err)
	}
	if mk4.Run.HarnessInstanceID != "codex" {
		t.Fatalf("warm session on disallowed harness must NEVER bypass mask DefaultCapabilityID cap-codex-only, got %s", mk4.Run.HarnessInstanceID)
	}
}
