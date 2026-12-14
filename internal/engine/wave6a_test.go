package engine_test

import (
	"context"
	"encoding/json/v2"
	"path/filepath"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/sqlite"
)

func TestWave6AShowProcessSnapshotInboxAndPermissionInheritance(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	scope := domain.DefaultAuthScope()
	now := time.Now().UTC()

	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "w6a-show-process.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	svc := engine.NewService(st, obs.NewMetrics())
	if err := st.Nodes().UpsertNode(ctx, scope, domain.Node{
		ID:               "local-node",
		TenantID:         scope.TenantID,
		Name:             "local-node",
		State:            domain.NodeStateOnline,
		CapacitySlots:    4,
		HarnessInstances: []string{"mock"},
		LastHeartbeatAt:  &now,
	}); err != nil {
		t.Fatalf("UpsertNode: %v", err)
	}

	th := domain.Thread{
		ID:            domain.NewID(),
		TenantID:      scope.TenantID,
		SpaceID:       domain.DefaultSpaceID,
		OwnerUserID:   scope.UserID,
		Kind:          domain.ThreadKindTopic,
		State:         domain.ThreadStateOpen,
		Title:         "Feishu Chat",
		SourceChannel: "feishu:work",
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := st.Threads().CreateThread(ctx, scope, th); err != nil {
		t.Fatalf("CreateThread: %v", err)
	}

	// 1. First turn persisted with show_process=true.
	spTrue := true
	first, err := svc.SendThreadTurn(ctx, scope, th.ID, engine.SendThreadTurnInput{
		Prompt:            "first message",
		HarnessInstanceID: "mock",
		SourceChannel:     "feishu:work",
		Origin:            "channel",
		SenderTrust:       domain.SenderTrustOwner,
		ShowProcess:       &spTrue,
	})
	if err != nil {
		t.Fatalf("SendThreadTurn 1: %v", err)
	}
	if first.Turn.ShowProcess == nil || !*first.Turn.ShowProcess {
		t.Fatalf("expected first turn ShowProcess=true, got %v", first.Turn.ShowProcess)
	}

	// 2. While first turn is running, queue two inbox messages: first with true, second with false.
	// When merged on DrainThreadInbox, latest non-nil snapshot (false) wins.
	spFalse := false
	q1, err := svc.SendThreadTurn(ctx, scope, th.ID, engine.SendThreadTurnInput{
		Prompt:            "queued 1",
		HarnessInstanceID: "mock",
		SourceChannel:     "feishu:work",
		Origin:            "channel",
		SenderTrust:       domain.SenderTrustOwner,
		ShowProcess:       &spTrue,
	})
	if err != nil || !q1.Queued {
		t.Fatalf("expected queued 1: err=%v res=%+v", err, q1)
	}
	q2, err := svc.SendThreadTurn(ctx, scope, th.ID, engine.SendThreadTurnInput{
		Prompt:            "queued 2",
		HarnessInstanceID: "mock",
		SourceChannel:     "feishu:work",
		Origin:            "channel",
		SenderTrust:       domain.SenderTrustOwner,
		ShowProcess:       &spFalse,
	})
	if err != nil || !q2.Queued {
		t.Fatalf("expected queued 2: err=%v res=%+v", err, q2)
	}

	// Complete first run so DrainThreadInbox merges queued messages into a new Turn.
	for _, pair := range [][2]domain.RunState{
		{domain.RunStateQueued, domain.RunStateDispatching},
		{domain.RunStateDispatching, domain.RunStateRunning},
		{domain.RunStateRunning, domain.RunStateSucceeded},
	} {
		if err := st.Runs().TransitionRunState(ctx, scope, first.Run.ID, pair[0], pair[1], domain.RunPatch{UpdatedAt: now.Add(time.Second)}); err != nil {
			t.Fatalf("transition %s->%s: %v", pair[0], pair[1], err)
		}
	}
	if err := st.Threads().CompleteTurn(ctx, scope, first.Turn.ID, domain.TurnStatusSucceeded, "done 1", now.Add(time.Second)); err != nil {
		t.Fatalf("CompleteTurn: %v", err)
	}
	doneRun, err := st.Runs().GetRun(ctx, scope, first.Run.ID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	svc.OnRunTerminal(ctx, scope, doneRun, nil)

	turns, err := st.Threads().ListTurnsByThread(ctx, scope, th.ID, 10)
	if err != nil {
		t.Fatalf("ListTurnsByThread: %v", err)
	}
	if len(turns) != 2 {
		t.Fatalf("expected 2 turns after inbox drain, got %d", len(turns))
	}
	if turns[1].ShowProcess == nil || *turns[1].ShowProcess {
		t.Fatalf("expected merged inbox turn to inherit latest ShowProcess=false snapshot, got %v", turns[1].ShowProcess)
	}

	// 3. Permission Gate opened from first turn (ShowProcess=true) MUST inherit ShowProcess=true on resumed Turn!
	// Complete turn 2 first so permission resume dispatches directly instead of queuing.
	for _, pair := range [][2]domain.RunState{
		{domain.RunStateQueued, domain.RunStateDispatching},
		{domain.RunStateDispatching, domain.RunStateRunning},
		{domain.RunStateRunning, domain.RunStateSucceeded},
	} {
		if err := st.Runs().TransitionRunState(ctx, scope, turns[1].ActiveRunID, pair[0], pair[1], domain.RunPatch{UpdatedAt: now.Add(2 * time.Second)}); err != nil {
			t.Fatalf("transition turn 2 %s->%s: %v", pair[0], pair[1], err)
		}
	}
	if err := st.Threads().CompleteTurn(ctx, scope, turns[1].ID, domain.TurnStatusSucceeded, "done 2", now.Add(2*time.Second)); err != nil {
		t.Fatalf("CompleteTurn 2: %v", err)
	}

	gate := domain.Gate{
		ID:       domain.NewID(),
		TenantID: scope.TenantID,
		ThreadID: th.ID,
		RunID:    first.Run.ID,
		Kind:     domain.GateKindPermissionRequest,
		Priority: domain.GatePriorityUrgent,
		State:    domain.GateStateOpen,
		Title:    "Need Feishu doc scope",
		Options: []domain.GateOption{
			{ID: "authorize_and_continue", Label: "授权并继续"},
			{ID: "fallback_text", Label: "纯文本替代"},
			{ID: "cancel", Label: "取消"},
		},
		EvidenceRefs: []string{"capability:feishu.docx.write", "source_run_id:" + first.Run.ID},
		CreatedAt:    now.Add(3 * time.Second),
		UpdatedAt:    now.Add(3 * time.Second),
	}
	if err := st.Gates().CreateGate(ctx, scope, gate); err != nil {
		t.Fatalf("CreateGate: %v", err)
	}
	if _, err := svc.ResolveGate(ctx, scope, gate.ID, "fallback_text", "just reply text"); err != nil {
		t.Fatalf("ResolveGate: %v", err)
	}
	turnsAfterGate, err := st.Threads().ListTurnsByThread(ctx, scope, th.ID, 10)
	if err != nil {
		t.Fatalf("ListTurnsByThread after gate: %v", err)
	}
	if len(turnsAfterGate) != 3 {
		t.Fatalf("expected 3rd turn resumed by permission gate, got %d", len(turnsAfterGate))
	}
	resumed := turnsAfterGate[2]
	if resumed.SourceChannel != "permission_gate" || resumed.ShowProcess == nil || !*resumed.ShowProcess {
		t.Fatalf("expected permission_gate resumed turn to inherit ShowProcess=true from first turn, got source=%q showProcess=%v", resumed.SourceChannel, resumed.ShowProcess)
	}
}

func TestWave6AOpenGateSuppressesFailureMilestoneAndDAGWaitingHumanGuard(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	scope := domain.DefaultAuthScope()
	now := time.Now().UTC()

	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "w6a-p22-p23.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	svc := engine.NewService(st, obs.NewMetrics())
	if err := st.Nodes().UpsertNode(ctx, scope, domain.Node{
		ID:               "devbox",
		TenantID:         scope.TenantID,
		Name:             "devbox",
		State:            domain.NodeStateOnline,
		CapacitySlots:    4,
		HarnessInstances: []string{"mock"},
		LastHeartbeatAt:  &now,
	}); err != nil {
		t.Fatalf("UpsertNode: %v", err)
	}

	originThread := domain.Thread{
		ID:            domain.NewID(),
		TenantID:      scope.TenantID,
		SpaceID:       domain.DefaultSpaceID,
		OwnerUserID:   scope.UserID,
		Kind:          domain.ThreadKindTopic,
		State:         domain.ThreadStateOpen,
		Title:         "Origin",
		SourceChannel: "feishu:work",
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := st.Threads().CreateThread(ctx, scope, originThread); err != nil {
		t.Fatalf("CreateThread: %v", err)
	}

	// Opus P2-2: Derived matter with an open Gate must NOT emit a duplicate failure milestone or transition away from active.
	m1, th1, err := svc.PromoteThreadToMatter(ctx, scope, originThread.ID, engine.PromoteThreadInput{
		Title:    "Derived With Open Gate",
		ReadOnly: true,
		Fork:     true,
	})
	if err != nil {
		t.Fatalf("PromoteThreadToMatter 1: %v", err)
	}
	sent1, err := svc.SendThreadTurn(ctx, scope, th1.ID, engine.SendThreadTurnInput{
		Prompt:            "do work",
		HarnessInstanceID: "mock",
		SourceChannel:     "feishu:work",
		Origin:            "channel",
		SenderTrust:       domain.SenderTrustOwner,
	})
	if err != nil {
		t.Fatalf("SendThreadTurn 1: %v", err)
	}
	if err := st.Gates().CreateGate(ctx, scope, domain.Gate{
		ID:        domain.NewID(),
		TenantID:  scope.TenantID,
		MatterID:  m1.ID,
		ThreadID:  th1.ID,
		RunID:     sent1.Run.ID,
		Kind:      domain.GateKindPermissionRequest,
		Priority:  domain.GatePriorityUrgent,
		State:     domain.GateStateOpen,
		Title:     "Need permission",
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("CreateGate: %v", err)
	}
	for _, pair := range [][2]domain.RunState{
		{domain.RunStateQueued, domain.RunStateDispatching},
		{domain.RunStateDispatching, domain.RunStateRunning},
		{domain.RunStateRunning, domain.RunStateFailedFatal},
	} {
		if err := st.Runs().TransitionRunState(ctx, scope, sent1.Run.ID, pair[0], pair[1], domain.RunPatch{
			ErrorCode:    "execution_failed",
			ErrorMessage: "failed after gate",
			UpdatedAt:    now.Add(time.Second),
		}); err != nil {
			t.Fatalf("transition: %v", err)
		}
	}
	failedRun, err := st.Runs().GetRun(ctx, scope, sent1.Run.ID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	svc.OnRunTerminal(ctx, scope, failedRun, nil)

	after1, err := st.Matters().GetMatter(ctx, scope, m1.ID)
	if err != nil {
		t.Fatalf("GetMatter 1: %v", err)
	}
	if after1.State != domain.MatterStateActive {
		t.Fatalf("P2-2: matter with open Gate must stay active instead of emitting failure milestone, got %s", after1.State)
	}
	leased, err := st.Outbox().LeaseDueOutbox(ctx, now.Add(time.Minute), 30*time.Second, 50)
	if err != nil {
		t.Fatalf("LeaseDueOutbox: %v", err)
	}
	for _, tk := range leased {
		if tk.Topic != engine.OutboxTopicMatterMilestone {
			continue
		}
		var p engine.MatterMilestonePayload
		if json.Unmarshal(tk.PayloadJSON, &p) == nil && p.MatterID == m1.ID {
			t.Fatalf("P2-2: unexpected failure milestone enqueued while Gate is open: %+v", p)
		}
	}

	// Opus P2-3: waiting_human matter WITH DAG steps must NOT transition back to active on SendThreadTurn.
	mDAG, thDAG, err := svc.PromoteThreadToMatter(ctx, scope, originThread.ID, engine.PromoteThreadInput{
		Title: "DAG Matter",
		Fork:  true,
	})
	if err != nil {
		t.Fatalf("PromoteThreadToMatter DAG: %v", err)
	}
	if err := st.Runs().CreateStep(ctx, scope, domain.Step{
		ID:        domain.NewID(),
		TenantID:  scope.TenantID,
		MatterID:  mDAG.ID,
		Name:      "Step 1",
		State:     domain.StepStateFailed,
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("CreateStep: %v", err)
	}
	if err := st.Matters().TransitionMatterState(ctx, scope, mDAG.ID, domain.MatterStateIntake, domain.MatterStateActive, now); err != nil {
		t.Fatalf("TransitionMatterState active: %v", err)
	}
	if err := st.Matters().TransitionMatterState(ctx, scope, mDAG.ID, domain.MatterStateActive, domain.MatterStateWaitingHuman, now); err != nil {
		t.Fatalf("TransitionMatterState waiting_human: %v", err)
	}
	if _, err := svc.SendThreadTurn(ctx, scope, thDAG.ID, engine.SendThreadTurnInput{
		Prompt:            "试试重试",
		HarnessInstanceID: "mock",
		SourceChannel:     "feishu:work",
		Origin:            "channel",
		SenderTrust:       domain.SenderTrustOwner,
	}); err != nil {
		t.Fatalf("SendThreadTurn on DAG matter: %v", err)
	}
	afterDAG, err := st.Matters().GetMatter(ctx, scope, mDAG.ID)
	if err != nil {
		t.Fatalf("GetMatter DAG: %v", err)
	}
	if afterDAG.State != domain.MatterStateWaitingHuman {
		t.Fatalf("P2-3: waiting_human matter with DAG steps must NOT transition to active on plain chat turn, got %s", afterDAG.State)
	}
}
