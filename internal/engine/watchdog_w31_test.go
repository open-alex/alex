package engine_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
)

func TestWatchdogHardTripCancelsRunBlocksHandoffAndPreservesGate(t *testing.T) {
	t.Parallel()
	st, svc, m, r := closureFixture(t, domain.RunStateRunning)
	ctx, scope := t.Context(), domain.DefaultAuthScope()
	now := time.Now().UTC()
	var err error
	r, err = st.Runs().GetRun(ctx, scope, r.ID)
	if err != nil {
		t.Fatalf("GetRun initial: %v", err)
	}

	// Create a per-run MCP access token to verify revocation on watchdog hard-stop.
	tokID := domain.NewID()
	if err := st.Auth().CreateAccessToken(ctx, domain.AccessTokenRecord{
		ID:            tokID,
		TenantID:      scope.TenantID,
		UserID:        scope.UserID,
		Name:          "run-mcp:" + r.ID,
		TokenHash:     "hash-watchdog-" + r.ID,
		Scopes:        []string{"mcp:invoke"},
		RunCapability: &domain.RunMCPCapability{RunID: r.ID, SpaceID: m.SpaceID},
		CreatedAt:     now,
	}); err != nil {
		t.Fatalf("CreateAccessToken: %v", err)
	}

	// Simulate concurrent run activity advancing UpdatedAt/LastAckedSeq after snapshot read:
	// hard watchdog trips must NOT fail with ErrConflict on busy spinning runs.
	staleSnap := r
	staleSnap.LastAckedSeq = r.LastAckedSeq - 1
	staleSnap.UpdatedAt = r.UpdatedAt.Add(-5 * time.Second)

	g, err := svc.OpenWatchdogGate(ctx, scope, staleSnap, "repeated_tool_loop", "Run repeated Bash 8 times")
	if err != nil {
		t.Fatalf("OpenWatchdogGate: %v", err)
	}
	if !strings.HasPrefix(g.IdempotencyKey, "watchdog:hard:repeated_tool_loop:") {
		t.Fatalf("expected watchdog:hard idempotency key, got %q", g.IdempotencyKey)
	}

	// 1. Run transitions to RunStateCancelling (still active) with watchdog_* error_code so Step/worktree
	// stay locked until Node confirms child process termination.
	gotRun, err := st.Runs().GetRun(ctx, scope, r.ID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if gotRun.State != domain.RunStateCancelling || gotRun.ErrorCode != "watchdog_repeated_tool_loop" {
		t.Fatalf("expected cancelling/watchdog_repeated_tool_loop, got %s/%s", gotRun.State, gotRun.ErrorCode)
	}

	// 2. Step remains running until Node termination arrives; Matter entered waiting_human.
	gotStep, err := st.Runs().GetStep(ctx, scope, r.StepID)
	if err != nil || gotStep.State != domain.StepStateRunning {
		t.Fatalf("expected StepStateRunning while cancelling, got %s err=%v", gotStep.State, err)
	}
	gotMatter, err := st.Matters().GetMatter(ctx, scope, m.ID)
	if err != nil || gotMatter.State != domain.MatterStateWaitingHuman {
		t.Fatalf("expected MatterStateWaitingHuman, got %s err=%v", gotMatter.State, err)
	}

	// 3. Per-run MCP token revoked immediately.
	tokRec, err := st.Auth().GetAccessTokenByHash(ctx, "hash-watchdog-"+r.ID)
	if err == nil && tokRec.RevokedAt == nil {
		t.Fatalf("expected per-run MCP token revoked on watchdog hard-stop")
	}

	// 4. Outbox atomically includes OutboxTopicNodeCancelRun.
	tasks, err := st.Outbox().LeaseDueOutbox(ctx, now.Add(time.Minute), time.Minute, 20)
	if err != nil {
		t.Fatalf("LeaseDueOutbox: %v", err)
	}
	var cancelCount int
	for _, task := range tasks {
		if task.Topic == engine.OutboxTopicNodeCancelRun && strings.Contains(string(task.PayloadJSON), r.ID) {
			cancelCount++
		}
	}
	if cancelCount != 1 {
		t.Fatalf("expected 1 OutboxTopicNodeCancelRun task for %s, got %d", r.ID, cancelCount)
	}

	// Simulate Node confirming cancellation -> Hub preserves failed_fatal + watchdog_* error code.
	fin := now.Add(time.Second)
	if err := st.Runs().TransitionRunState(ctx, scope, r.ID, domain.RunStateCancelling, domain.RunStateFailedFatal, domain.RunPatch{
		ErrorCode:  gotRun.ErrorCode,
		Summary:    gotRun.Summary,
		FinishedAt: &fin,
		UpdatedAt:  fin,
	}); err != nil {
		t.Fatalf("TransitionRunState cancelling->failed_fatal: %v", err)
	}
	if err := st.Runs().TransitionStepState(ctx, scope, r.StepID, domain.StepStateRunning, domain.StepStateFailed, fin); err != nil {
		t.Fatalf("TransitionStepState: %v", err)
	}
	gotRun, _ = st.Runs().GetRun(ctx, scope, r.ID)

	// 5. HandleQuotaHandoff refuses watchdog-tripped runs.
	if _, hErr := svc.HandleQuotaHandoff(ctx, scope, gotRun, []string{"codex"}, time.Minute); !errors.Is(hErr, domain.ErrConflict) {
		t.Fatalf("expected HandleQuotaHandoff ErrConflict on watchdog run, got %v", hErr)
	}

	// 6. OnRunTerminal does NOT auto-dismiss watchdog:hard:* gate.
	svc.OnRunTerminal(ctx, scope, gotRun, nil)
	gotGate, err := st.Gates().GetGate(ctx, scope, g.ID)
	if err != nil || gotGate.State != domain.GateStateOpen {
		t.Fatalf("expected watchdog:hard gate to remain open after OnRunTerminal, got %s err=%v", gotGate.State, err)
	}
}

func TestWatchdogGateAcknowledgeDrainsQueuedThreadInbox(t *testing.T) {
	t.Parallel()
	st, svc, _, _ := closureFixture(t, domain.RunStateRunning)
	ctx, scope := t.Context(), domain.DefaultAuthScope()
	now := time.Now().UTC()

	th := domain.Thread{
		ID:            domain.NewID(),
		TenantID:      scope.TenantID,
		SpaceID:       domain.DefaultSpaceID,
		OwnerUserID:   scope.UserID,
		Kind:          domain.ThreadKindTopic,
		State:         domain.ThreadStateOpen,
		Title:         "Watchdog thread",
		SourceChannel: "web",
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := st.Threads().CreateThread(ctx, scope, th); err != nil {
		t.Fatal(err)
	}
	turn, err := st.Threads().CreateTurn(ctx, scope, domain.Turn{
		ID:        domain.NewID(),
		TenantID:  scope.TenantID,
		ThreadID:  th.ID,
		Origin:    "web",
		UserText:  "initial task",
		Status:    domain.TurnStatusRunning,
		CreatedAt: now,
		UpdatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	run := domain.Run{
		ID:                domain.NewID(),
		TenantID:          scope.TenantID,
		ThreadID:          th.ID,
		TurnID:            turn.ID,
		NodeID:            "node-1",
		HarnessInstanceID: "mock",
		State:             domain.RunStateFailedFatal,
		ErrorCode:         "watchdog_max_tool_steps",
		ErrorMessage:      "stopped by watchdog",
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	if err := st.Runs().CreateRun(ctx, scope, run); err != nil {
		t.Fatal(err)
	}
	if err := st.Threads().CompleteTurn(ctx, scope, turn.ID, domain.TurnStatusFailed, "stopped by watchdog", now); err != nil {
		t.Fatal(err)
	}
	// Enqueue a user follow-up message while the run was active.
	if _, err := st.Threads().EnqueueThreadInbox(ctx, scope, domain.ThreadInboxItem{
		ID:        domain.NewID(),
		TenantID:  scope.TenantID,
		ThreadID:  th.ID,
		Origin:    "web",
		Prompt:    "please continue with smaller scope",
		Status:    domain.ThreadInboxStatusQueued,
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	svc.OnRunTerminal(ctx, scope, run, nil)
	// Queued message must stay queued while urgent watchdog gate is open.
	queued, err := st.Threads().ListQueuedThreadInbox(ctx, scope, th.ID, 10)
	if err != nil || len(queued) != 1 {
		t.Fatalf("expected queued inbox item paused while gate open, got %d err=%v", len(queued), err)
	}
	gates, err := st.Gates().ListGatesByThread(ctx, scope, th.ID)
	if err != nil {
		t.Fatal(err)
	}
	var wdGate domain.Gate
	for _, g := range gates {
		if g.RunID == run.ID && strings.HasPrefix(g.IdempotencyKey, "watchdog:hard:") {
			wdGate = g
			break
		}
	}
	if wdGate.ID == "" {
		t.Fatalf("expected watchdog:hard gate opened for thread run")
	}
	if !strings.Contains(wdGate.Summary, "排队消息") {
		t.Fatalf("expected watchdog gate summary to mention queued messages, got %q", wdGate.Summary)
	}

	// Resolving gate with "acknowledge" must drain the queued inbox message into a new Turn!
	if _, err := svc.ResolveGate(ctx, scope, wdGate.ID, "acknowledge", "ok"); err != nil {
		t.Fatalf("ResolveGate(acknowledge): %v", err)
	}
	remaining, err := st.Threads().ListQueuedThreadInbox(ctx, scope, th.ID, 10)
	if err != nil || len(remaining) != 0 {
		t.Fatalf("expected queued inbox drained after watchdog acknowledge, remaining=%d err=%v", len(remaining), err)
	}
}

func TestOnRunTerminalOpensUrgentGateForNodeTrippedWatchdog(t *testing.T) {
	t.Parallel()
	st, svc, m, r := closureFixture(t, domain.RunStateRunning)
	ctx, scope := t.Context(), domain.DefaultAuthScope()
	now := time.Now().UTC()
	var err error
	r, err = st.Runs().GetRun(ctx, scope, r.ID)
	if err != nil {
		t.Fatalf("GetRun initial: %v", err)
	}

	if err := st.Runs().TransitionRunState(ctx, scope, r.ID, domain.RunStateRunning, domain.RunStateFailedFatal, domain.RunPatch{
		Summary:      "Run exceeded max tool steps limit (120); stopped by Node watchdog",
		ErrorCode:    "watchdog_max_tool_steps",
		ErrorMessage: "Run exceeded max tool steps limit (120); stopped by Node watchdog",
		FinishedAt:   &now,
		UpdatedAt:    now,
	}); err != nil {
		t.Fatalf("TransitionRunState: %v", err)
	}
	termRun, err := st.Runs().GetRun(ctx, scope, r.ID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}

	svc.OnRunTerminal(ctx, scope, termRun, nil)

	gates, err := st.Gates().ListGatesByMatter(ctx, scope, m.ID)
	if err != nil {
		t.Fatalf("ListGatesByMatter: %v", err)
	}
	var found bool
	for _, g := range gates {
		if g.RunID == r.ID && g.State == domain.GateStateOpen && strings.HasPrefix(g.IdempotencyKey, "watchdog:hard:max_tool_steps:") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected urgent watchdog:hard:max_tool_steps gate opened by OnRunTerminal, got %+v", gates)
	}
	gotMatter, err := st.Matters().GetMatter(ctx, scope, m.ID)
	if err != nil || gotMatter.State != domain.MatterStateWaitingHuman {
		t.Fatalf("expected Matter waiting_human after Node watchdog trip, got %s err=%v", gotMatter.State, err)
	}
}
