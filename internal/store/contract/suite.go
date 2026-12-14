// Package contract provides the shared repository contract test suite that every
// domain.Store implementation (SQLite today, PostgreSQL in the future) must pass.
package contract

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// Factory opens a fresh isolated domain.Store instance for a contract test.
type Factory func(t *testing.T) domain.Store

// RunStoreContractSuite executes the full behavioral contract against any domain.Store backend.
func RunStoreContractSuite(t *testing.T, newStore Factory) {
	t.Run("matter_fsm_and_context_pack", func(t *testing.T) {
		ctx := context.Background()
		st := newStore(t)
		scope := domain.DefaultAuthScope()
		now := time.Now().UTC()

		m := domain.Matter{
			ID:      domain.NewID(),
			SpaceID: domain.DefaultSpaceID,
			Kind:    domain.MatterKindCoding,
			Mode:    domain.MatterModeAuto,
			State:   domain.MatterStateIntake,
			Title:   "implement scheduler",
			ContextPack: domain.ContextPack{
				Version: 1,
				Intent:  "Build K8s-lite scheduler",
				Directives: []domain.Directive{
					{ID: "d1", Text: "Keep deterministic scoring", Pinned: true},
				},
			},
		}
		if err := st.Matters().CreateMatter(ctx, scope, m); err != nil {
			t.Fatalf("CreateMatter: %v", err)
		}

		// Valid transition: intake -> active
		if err := st.Matters().TransitionMatterState(ctx, scope, m.ID, domain.MatterStateIntake, domain.MatterStateActive, now); err != nil {
			t.Fatalf("TransitionMatterState intake->active: %v", err)
		}
		// Invalid transition: active -> intake
		if err := st.Matters().TransitionMatterState(ctx, scope, m.ID, domain.MatterStateActive, domain.MatterStateIntake, now); !errors.Is(err, domain.ErrInvalidTransition) {
			t.Fatalf("expected ErrInvalidTransition, got %v", err)
		}
		// Scope isolation: another tenant cannot read this matter.
		otherScope := domain.AuthScope{TenantID: "other-tenant", UserID: "u2"}
		if _, err := st.Matters().GetMatter(ctx, otherScope, m.ID); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("expected ErrNotFound for cross-tenant read, got %v", err)
		}

		got, err := st.Matters().GetMatter(ctx, scope, m.ID)
		if err != nil {
			t.Fatalf("GetMatter: %v", err)
		}
		if got.State != domain.MatterStateActive || len(got.ContextPack.Directives) != 1 || !got.ContextPack.Directives[0].Pinned {
			t.Fatalf("unexpected matter readback: %+v", got)
		}
	})

	t.Run("step_single_active_run_invariant", func(t *testing.T) {
		ctx := context.Background()
		st := newStore(t)
		scope := domain.DefaultAuthScope()
		now := time.Now().UTC()

		matterID := domain.NewID()
		if err := st.Matters().CreateMatter(ctx, scope, domain.Matter{
			ID:    matterID,
			Kind:  domain.MatterKindCoding,
			Title: "active run invariant",
		}); err != nil {
			t.Fatalf("CreateMatter: %v", err)
		}
		stepID := domain.NewID()
		if err := st.Runs().CreateStep(ctx, scope, domain.Step{
			ID:       stepID,
			MatterID: matterID,
			Name:     "implement",
			State:    domain.StepStateReady,
		}); err != nil {
			t.Fatalf("CreateStep: %v", err)
		}

		run1 := domain.Run{
			ID:       domain.NewID(),
			MatterID: matterID,
			StepID:   stepID,
			NodeID:   "node-a",
			State:    domain.RunStateQueued,
		}
		if err := st.Runs().CreateRun(ctx, scope, run1); err != nil {
			t.Fatalf("CreateRun run1: %v", err)
		}

		// Second active run on same step must be rejected by DB invariant.
		run2 := domain.Run{
			ID:       domain.NewID(),
			MatterID: matterID,
			StepID:   stepID,
			NodeID:   "node-b",
			State:    domain.RunStateQueued,
		}
		if err := st.Runs().CreateRun(ctx, scope, run2); !errors.Is(err, domain.ErrActiveRunExists) {
			t.Fatalf("expected ErrActiveRunExists for concurrent run on same step, got %v", err)
		}

		// Once run1 transitions to terminal failed_quota, run2 becomes allowed.
		if err := st.Runs().TransitionRunState(ctx, scope, run1.ID, domain.RunStateQueued, domain.RunStateDispatching, domain.RunPatch{UpdatedAt: now}); err != nil {
			t.Fatalf("queued->dispatching: %v", err)
		}
		if err := st.Runs().TransitionRunState(ctx, scope, run1.ID, domain.RunStateDispatching, domain.RunStateRunning, domain.RunPatch{UpdatedAt: now}); err != nil {
			t.Fatalf("dispatching->running: %v", err)
		}
		if err := st.Runs().UpdateRunProgress(ctx, scope, run1.ID, domain.RunProgress{
			LastAckedSeq:      2,
			Summary:           "working in worktree",
			ParkedSessionID:   "sess-park-1",
			WorktreePath:      "/tmp/wt/m1",
			LastCheckpointRef: "refs/alex/checkpoints/r1/1",
			TokensIn:          120,
			TokensOut:         40,
			CostUSD:           0.25,
			UpdatedAt:         now,
		}); err != nil {
			t.Fatalf("UpdateRunProgress: %v", err)
		}
		if err := st.Matters().AddMatterSpent(ctx, scope, matterID, 0.25, now); err != nil {
			t.Fatalf("AddMatterSpent: %v", err)
		}
		gotRun, err := st.Runs().GetRun(ctx, scope, run1.ID)
		if err != nil {
			t.Fatalf("GetRun: %v", err)
		}
		if gotRun.ParkedSessionID != "sess-park-1" || gotRun.WorktreePath != "/tmp/wt/m1" || gotRun.LastCheckpointRef != "refs/alex/checkpoints/r1/1" || gotRun.CostUSD != 0.25 {
			t.Fatalf("unexpected run progress readback: %+v", gotRun)
		}
		dailySpent, err := st.Runs().SumSpentSince(ctx, scope, now.Add(-time.Minute))
		if err != nil || dailySpent < 0.25 {
			t.Fatalf("expected daily spent >= 0.25, got %v err=%v", dailySpent, err)
		}
		if err := st.Runs().TransitionRunState(ctx, scope, run1.ID, domain.RunStateRunning, domain.RunStateFailedQuota, domain.RunPatch{ErrorCode: "quota", UpdatedAt: now}); err != nil {
			t.Fatalf("running->failed_quota: %v", err)
		}
		if err := st.Runs().IncrementStepHandoff(ctx, scope, stepID, now); err != nil {
			t.Fatalf("IncrementStepHandoff: %v", err)
		}
		if err := st.Runs().CreateRun(ctx, scope, run2); err != nil {
			t.Fatalf("expected handoff run2 to succeed after run1 terminal, got %v", err)
		}
	})

	t.Run("transactional_outbox_atomicity_and_timers", func(t *testing.T) {
		ctx := context.Background()
		st := newStore(t)
		scope := domain.DefaultAuthScope()
		now := time.Now().UTC()

		matterID := domain.NewID()
		rollbackSentinel := errors.New("force rollback")
		err := st.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
			if err := tx.Matters().CreateMatter(ctx, scope, domain.Matter{
				ID:    matterID,
				Kind:  domain.MatterKindIncident,
				Title: "rolled back incident",
			}); err != nil {
				return err
			}
			if err := tx.Outbox().EnqueueOutbox(ctx, scope, domain.OutboxTask{
				ID:             domain.NewID(),
				Topic:          "node.dispatch",
				IdempotencyKey: "idem-rollback",
				RunAt:          now,
			}); err != nil {
				return err
			}
			return rollbackSentinel
		})
		if !errors.Is(err, rollbackSentinel) {
			t.Fatalf("expected rollbackSentinel, got %v", err)
		}
		if _, err := st.Matters().GetMatter(ctx, scope, matterID); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("expected rolled back matter not found, got %v", err)
		}
		due, err := st.Outbox().LeaseDueOutbox(ctx, now.Add(time.Second), time.Minute, 10)
		if err != nil || len(due) != 0 {
			t.Fatalf("expected 0 outbox tasks after rollback, got %d err=%v", len(due), err)
		}

		// Commit matter + outbox atomically.
		err = st.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
			if err := tx.Matters().CreateMatter(ctx, scope, domain.Matter{
				ID:    matterID,
				Kind:  domain.MatterKindIncident,
				Title: "committed incident",
			}); err != nil {
				return err
			}
			return tx.Outbox().EnqueueOutbox(ctx, scope, domain.OutboxTask{
				ID:             domain.NewID(),
				Topic:          "node.dispatch",
				IdempotencyKey: "idem-commit",
				RunAt:          now,
				MaxAttempts:    2,
			})
		})
		if err != nil {
			t.Fatalf("WithTx commit: %v", err)
		}
		leased, err := st.Outbox().LeaseDueOutbox(ctx, now.Add(time.Second), time.Minute, 10)
		if err != nil || len(leased) != 1 {
			t.Fatalf("expected 1 leased outbox task, got %d err=%v", len(leased), err)
		}
		// Retry once, then second failure moves to dead_letter.
		nextState, err := st.Outbox().RetryOrDeadLetterOutbox(ctx, leased[0].ID, now.Add(2*time.Second), "temp err", now)
		if err != nil || nextState != domain.OutboxStateScheduled {
			t.Fatalf("expected scheduled on first retry, got %q err=%v", nextState, err)
		}
		leased2, err := st.Outbox().LeaseDueOutbox(ctx, now.Add(3*time.Second), time.Minute, 10)
		if err != nil || len(leased2) != 1 {
			t.Fatalf("expected 1 re-leased task, got %d err=%v", len(leased2), err)
		}
		finalState, err := st.Outbox().RetryOrDeadLetterOutbox(ctx, leased2[0].ID, now.Add(4*time.Second), "perm err", now)
		if err != nil || finalState != domain.OutboxStateDeadLetter {
			t.Fatalf("expected dead_letter on max attempts, got %q err=%v", finalState, err)
		}

		// Cancelable persistent timer test.
		if err := st.Outbox().ScheduleTimer(ctx, scope, domain.Timer{
			ID:          domain.NewID(),
			Kind:        "owner_silent_qa",
			Key:         "chat-1:msg-1",
			CancelOnKey: "owner_replied:chat-1",
			FireAt:      now.Add(5 * time.Minute),
		}); err != nil {
			t.Fatalf("ScheduleTimer: %v", err)
		}
		canceled, err := st.Outbox().CancelTimersByKey(ctx, scope, "owner_replied:chat-1", now)
		if err != nil || canceled != 1 {
			t.Fatalf("expected 1 canceled timer, got %d err=%v", canceled, err)
		}
	})

	t.Run("events_fts5_and_visibility_isolation", func(t *testing.T) {
		ctx := context.Background()
		st := newStore(t)
		scope := domain.DefaultAuthScope()
		now := time.Now().UTC()

		if err := st.Events().AppendEvent(ctx, scope, domain.Event{
			SpaceID:    "work",
			Visibility: domain.VisibilityPrivate,
			Source:     "incident",
			Kind:       "rca",
			Summary:    "Secret Redis OOM root cause in payment cluster",
			OccurredAt: now,
		}); err != nil {
			t.Fatalf("AppendEvent private: %v", err)
		}
		if err := st.Events().AppendEvent(ctx, scope, domain.Event{
			SpaceID:    "work",
			Visibility: domain.VisibilityExternalSafe,
			Source:     "docs",
			Kind:       "faq",
			Summary:    "Public Redis connection pool timeout troubleshooting guide",
			OccurredAt: now.Add(time.Second),
		}); err != nil {
			t.Fatalf("AppendEvent external_safe: %v", err)
		}

		allHits, err := st.Events().QueryEvents(ctx, scope, domain.EventQuery{SearchText: "Redis"})
		if err != nil || len(allHits) != 2 {
			t.Fatalf("expected 2 FTS hits for Redis, got %d err=%v", len(allHits), err)
		}
		extHits, err := st.Events().QueryEvents(ctx, scope, domain.EventQuery{
			SearchText: "Redis",
			Visibility: domain.VisibilityExternalSafe,
		})
		if err != nil || len(extHits) != 1 || extHits[0].Visibility != domain.VisibilityExternalSafe {
			t.Fatalf("expected only 1 external_safe hit, got %+v err=%v", extHits, err)
		}

		// LatestFirst returns the tail N events in chronological order (oldest-to-newest within tail).
		runID := domain.NewID()
		for i := range 5 {
			if err := st.Events().AppendEvent(ctx, scope, domain.Event{
				SpaceID:    "work",
				Visibility: domain.VisibilityPrivate,
				Source:     "node",
				Kind:       "run.tool_call",
				RunID:      runID,
				Summary:    fmt.Sprintf("step-%d", i),
				OccurredAt: now.Add(time.Duration(i+10) * time.Second),
			}); err != nil {
				t.Fatalf("AppendEvent step-%d: %v", i, err)
			}
		}
		tail, err := st.Events().QueryEvents(ctx, scope, domain.EventQuery{
			RunID:       runID,
			Limit:       2,
			LatestFirst: true,
		})
		if err != nil || len(tail) != 2 || tail[0].Summary != "step-3" || tail[1].Summary != "step-4" {
			t.Fatalf("expected latest 2 events [step-3, step-4], got %+v err=%v", tail, err)
		}
	})

	t.Run("gate_idempotency_and_auth_tokens", func(t *testing.T) {
		ctx := context.Background()
		st := newStore(t)
		scope := domain.DefaultAuthScope()
		now := time.Now().UTC()

		gateID := domain.NewID()
		if err := st.Gates().CreateGate(ctx, scope, domain.Gate{
			ID:             gateID,
			SpaceID:        domain.DefaultSpaceID,
			Kind:           domain.GateKindMitigation,
			Priority:       domain.GatePriorityUrgent,
			Title:          "Restart OOM pod",
			Summary:        "Pod memory at 99%",
			IdempotencyKey: "gate-idem-1",
		}); err != nil {
			t.Fatalf("CreateGate: %v", err)
		}
		if err := st.Gates().TransitionGateState(ctx, scope, gateID, domain.GateStateOpen, domain.GateStateResolving, "approve", "ok", nil, now); err != nil {
			t.Fatalf("open->resolving: %v", err)
		}
		// Concurrent duplicate click must fail with ErrAlreadyResolved.
		if err := st.Gates().TransitionGateState(ctx, scope, gateID, domain.GateStateOpen, domain.GateStateResolving, "approve", "dup", nil, now); !errors.Is(err, domain.ErrAlreadyResolved) {
			t.Fatalf("expected ErrAlreadyResolved, got %v", err)
		}
		resolvedAt := now.Add(time.Second)
		if err := st.Gates().TransitionGateState(ctx, scope, gateID, domain.GateStateResolving, domain.GateStateResolved, "approve", "ok", &resolvedAt, resolvedAt); err != nil {
			t.Fatalf("resolving->resolved: %v", err)
		}

		// Single-use pairing token consumption.
		if err := st.Auth().CreatePairingToken(ctx, domain.PairingToken{
			TenantID:  scope.TenantID,
			UserID:    scope.UserID,
			TokenHash: "hash-pair-1",
			NodeName:  "devbox-1",
			ExpiresAt: now.Add(5 * time.Minute),
			CreatedAt: now,
		}); err != nil {
			t.Fatalf("CreatePairingToken: %v", err)
		}
		if _, err := st.Auth().ConsumePairingToken(ctx, "hash-pair-1", now); err != nil {
			t.Fatalf("first ConsumePairingToken: %v", err)
		}
		if _, err := st.Auth().ConsumePairingToken(ctx, "hash-pair-1", now); !errors.Is(err, domain.ErrUnauthorized) {
			t.Fatalf("second ConsumePairingToken expected ErrUnauthorized, got %v", err)
		}
	})

	t.Run("node_fsm_harness_health_and_credentials", func(t *testing.T) {
		ctx := context.Background()
		st := newStore(t)
		scope := domain.DefaultAuthScope()
		otherScope := domain.AuthScope{TenantID: "tenant-b", UserID: "u-b"}
		now := time.Now().UTC()

		n := domain.Node{
			ID:               "node-contract-1",
			Name:             "Contract Node",
			State:            domain.NodeStateOffline,
			CapacitySlots:    4,
			Labels:           map[string]string{"os": "linux"},
			HarnessInstances: []string{"claude-code", "codex"},
			LastHeartbeatAt:  &now,
		}
		if err := st.Nodes().UpsertNode(ctx, scope, n); err != nil {
			t.Fatalf("UpsertNode: %v", err)
		}
		// Cross-tenant overwrite must be rejected.
		if err := st.Nodes().UpsertNode(ctx, otherScope, n); !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("expected ErrForbidden on cross-tenant node upsert, got %v", err)
		}
		if err := st.Nodes().TransitionNodeState(ctx, scope, n.ID, domain.NodeStateOffline, domain.NodeStateHandshaking, now); err != nil {
			t.Fatalf("offline->handshaking: %v", err)
		}
		if err := st.Nodes().TransitionNodeState(ctx, scope, n.ID, domain.NodeStateHandshaking, domain.NodeStateReconciling, now); err != nil {
			t.Fatalf("handshaking->reconciling: %v", err)
		}
		if err := st.Nodes().TransitionNodeState(ctx, scope, n.ID, domain.NodeStateReconciling, domain.NodeStateOnline, now); err != nil {
			t.Fatalf("reconciling->online: %v", err)
		}
		if err := st.Nodes().UpdateNodeVitals(ctx, scope, n.ID, 2, 0.45, 4<<30, 50<<30, now); err != nil {
			t.Fatalf("UpdateNodeVitals: %v", err)
		}
		got, err := st.Nodes().GetNode(ctx, scope, n.ID)
		if err != nil || got.State != domain.NodeStateOnline || got.ActiveSlots != 2 {
			t.Fatalf("unexpected node readback: %+v err=%v", got, err)
		}

		// Harness circuit breaker transitions: healthy -> rate_limited -> half_open -> healthy.
		cool := now.Add(time.Minute)
		if err := st.Nodes().UpsertHarnessHealth(ctx, scope, domain.HarnessHealth{
			NodeID:            n.ID,
			HarnessInstanceID: "claude-code",
			State:             domain.CircuitStateRateLimited,
			CooldownUntil:     &cool,
			LastReason:        "429",
			UpdatedAt:         now,
		}); err != nil {
			t.Fatalf("UpsertHarnessHealth rate_limited: %v", err)
		}
		if err := st.Nodes().UpsertHarnessHealth(ctx, scope, domain.HarnessHealth{
			NodeID:            n.ID,
			HarnessInstanceID: "claude-code",
			State:             domain.CircuitStateHalfOpen,
			UpdatedAt:         now.Add(2 * time.Minute),
		}); err != nil {
			t.Fatalf("UpsertHarnessHealth half_open: %v", err)
		}
		if err := st.Nodes().UpsertHarnessHealth(ctx, scope, domain.HarnessHealth{
			NodeID:            n.ID,
			HarnessInstanceID: "claude-code",
			State:             domain.CircuitStateHealthy,
			UpdatedAt:         now.Add(3 * time.Minute),
		}); err != nil {
			t.Fatalf("UpsertHarnessHealth healthy: %v", err)
		}

		// Node credential creation & tenant-scoped revocation.
		if err := st.Auth().SaveNodeCredential(ctx, domain.NodeCredential{
			ID:        domain.NewID(),
			NodeID:    n.ID,
			TenantID:  scope.TenantID,
			TokenHash: "node-cred-hash-1",
			CreatedAt: now,
		}); err != nil {
			t.Fatalf("SaveNodeCredential: %v", err)
		}
		if _, err := st.Auth().GetNodeCredentialByHash(ctx, "node-cred-hash-1"); err != nil {
			t.Fatalf("GetNodeCredentialByHash: %v", err)
		}
		if err := st.Auth().RevokeNodeCredential(ctx, otherScope, n.ID, now); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("expected ErrNotFound revoking from other tenant, got %v", err)
		}
		if err := st.Auth().RevokeNodeCredential(ctx, scope, n.ID, now); err != nil {
			t.Fatalf("RevokeNodeCredential: %v", err)
		}
		revokedCred, err := st.Auth().GetNodeCredentialByHash(ctx, "node-cred-hash-1")
		if err == nil && revokedCred.RevokedAt == nil {
			t.Fatalf("expected revoked node credential to carry RevokedAt or return error, got %+v", revokedCred)
		}
		revokedIDs, err := st.Auth().ListRevokedNodeIDs(ctx, scope)
		if err != nil || !revokedIDs[n.ID] {
			t.Fatalf("expected ListRevokedNodeIDs to include %s, got %v err=%v", n.ID, revokedIDs, err)
		}
		if err := st.Nodes().UpdateNodeCapacitySlots(ctx, scope, n.ID, 12, now); err != nil {
			t.Fatalf("UpdateNodeCapacitySlots: %v", err)
		}
		if got, err := st.Nodes().GetNode(ctx, scope, n.ID); err != nil || got.CapacitySlots != 12 {
			t.Fatalf("expected updated capacity_slots=12, got %d err=%v", got.CapacitySlots, err)
		}
		if err := st.Nodes().UpdateNodeCapacitySlots(ctx, scope, n.ID, 0, now); !errors.Is(err, domain.ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for capacity_slots=0, got %v", err)
		}
		// Online node cannot be deleted; once offline, DeleteNode removes it and its credentials.
		if err := st.Nodes().DeleteNode(ctx, scope, n.ID); !errors.Is(err, domain.ErrConflict) {
			t.Fatalf("expected ErrConflict deleting online node, got %v", err)
		}
		if err := st.Nodes().TransitionNodeState(ctx, scope, n.ID, domain.NodeStateOnline, domain.NodeStateOffline, now); err != nil {
			t.Fatalf("TransitionNodeState online->offline: %v", err)
		}
		if err := st.Nodes().DeleteNode(ctx, otherScope, n.ID); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("expected ErrNotFound deleting node from other tenant, got %v", err)
		}
		if err := st.Nodes().DeleteNode(ctx, scope, n.ID); err != nil {
			t.Fatalf("DeleteNode offline: %v", err)
		}
		if _, err := st.Nodes().GetNode(ctx, scope, n.ID); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("expected ErrNotFound after DeleteNode, got %v", err)
		}
	})

	t.Run("merge_queue_fifo_and_session_logout", func(t *testing.T) {
		ctx := context.Background()
		st := newStore(t)
		scope := domain.DefaultAuthScope()
		now := time.Now().UTC()

		acq1, pos1, _, err := st.MergeQueue().EnqueueOrAcquire(ctx, scope, domain.MergeQueueEntry{
			ID:           domain.NewID(),
			MatterID:     "m-1",
			RepoDir:      "/repo/alex",
			TargetBranch: "main",
			NodeID:       "n-1",
			WorktreePath: "/wt/m-1",
			CreatedAt:    now,
			UpdatedAt:    now,
		})
		if err != nil || !acq1 || pos1 != 0 {
			t.Fatalf("first EnqueueOrAcquire: acq=%v pos=%d err=%v", acq1, pos1, err)
		}
		acq2, pos2, _, err := st.MergeQueue().EnqueueOrAcquire(ctx, scope, domain.MergeQueueEntry{
			ID:           domain.NewID(),
			MatterID:     "m-2",
			RepoDir:      "/repo/alex",
			TargetBranch: "main",
			NodeID:       "n-1",
			WorktreePath: "/wt/m-2",
			CreatedAt:    now.Add(time.Second),
			UpdatedAt:    now.Add(time.Second),
		})
		if err != nil || acq2 || pos2 != 1 {
			t.Fatalf("second EnqueueOrAcquire: acq=%v pos=%d err=%v", acq2, pos2, err)
		}
		active1, found, err := st.MergeQueue().GetActiveByMatter(ctx, scope, "m-1")
		if err != nil || !found || active1.State != domain.MergeQueueStateActive {
			t.Fatalf("GetActiveByMatter m-1: found=%v entry=%+v err=%v", found, active1, err)
		}
		promoted, err := st.MergeQueue().ReleaseAndPromote(ctx, scope, "/repo/alex", "main", "m-1", domain.MergeQueueStateDone, now.Add(2*time.Second))
		if err != nil || promoted == nil || promoted.MatterID != "m-2" {
			t.Fatalf("ReleaseAndPromote expected m-2 promoted, got %+v err=%v", promoted, err)
		}

		// Access token create -> list -> session linked -> atomic cascade revoke.
		tokID := domain.NewID()
		if err := st.Auth().CreateAccessToken(ctx, domain.AccessTokenRecord{
			ID:        tokID,
			TenantID:  scope.TenantID,
			UserID:    scope.UserID,
			Name:      "contract-web",
			TokenHash: "tok-hash-contract-1",
			Scopes:    []string{"api:full"},
			CreatedAt: now,
		}); err != nil {
			t.Fatalf("CreateAccessToken: %v", err)
		}
		toks, err := st.Auth().ListAccessTokens(ctx, scope, true, 100)
		if err != nil || len(toks) == 0 {
			t.Fatalf("ListAccessTokens got %d err=%v", len(toks), err)
		}
		otherScope := domain.AuthScope{TenantID: "other-tenant", UserID: "other-user"}
		if _, err := st.Auth().RevokeAccessToken(ctx, otherScope, tokID, now); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("cross-tenant RevokeAccessToken: expected ErrNotFound, got %v", err)
		}

		// Session create -> lookup -> revoke, plus linked session cascaded on token revoke.
		if err := st.Auth().CreateSession(ctx, domain.SessionRecord{
			ID:            domain.NewID(),
			TenantID:      scope.TenantID,
			UserID:        scope.UserID,
			AccessTokenID: tokID,
			SessionHash:   "sess-hash-linked",
			CSRFToken:     "csrf-linked",
			UserAgent:     "ContractTest/1.0",
			ClientIP:      "198.51.100.10",
			ExpiresAt:     now.Add(time.Hour),
			CreatedAt:     now,
		}); err != nil {
			t.Fatalf("CreateSession linked: %v", err)
		}
		if err := st.Auth().CreateSession(ctx, domain.SessionRecord{
			ID:          domain.NewID(),
			TenantID:    scope.TenantID,
			UserID:      scope.UserID,
			SessionHash: "sess-hash-1",
			CSRFToken:   "csrf-1",
			ExpiresAt:   now.Add(time.Hour),
			CreatedAt:   now,
		}); err != nil {
			t.Fatalf("CreateSession: %v", err)
		}
		cascaded, err := st.Auth().RevokeAccessToken(ctx, scope, tokID, now)
		if err != nil || cascaded != 1 {
			t.Fatalf("RevokeAccessToken cascaded=%d err=%v", cascaded, err)
		}
		if s, err := st.Auth().GetSessionByHash(ctx, "sess-hash-linked"); err != nil || s.RevokedAt == nil {
			t.Fatalf("expected linked session cascaded, got %+v err=%v", s, err)
		}
		if s, err := st.Auth().GetSessionByHash(ctx, "sess-hash-1"); err != nil || s.RevokedAt != nil {
			t.Fatalf("unrelated session must remain active, got %+v err=%v", s, err)
		}
		if err := st.Auth().RevokeSession(ctx, "sess-hash-1", now); err != nil {
			t.Fatalf("RevokeSession: %v", err)
		}
		revokedSess, err := st.Auth().GetSessionByHash(ctx, "sess-hash-1")
		if err == nil && revokedSess.RevokedAt == nil {
			t.Fatalf("expected revoked session to carry RevokedAt or return error, got %+v", revokedSess)
		}
		if n, err := st.Auth().RevokeAllSessions(ctx, scope, "", now); err != nil || n != 0 {
			t.Fatalf("RevokeAllSessions after revoke: n=%d err=%v", n, err)
		}

		// Multi-instance channel plugin CRUD + uniqueness + cross-tenant isolation.
		ch1 := domain.ChannelInstance{
			ID:          domain.NewID(),
			TenantID:    scope.TenantID,
			OwnerUserID: scope.UserID,
			PluginID:    "feishu",
			InstanceKey: "personal",
			DisplayName: "Personal Bot",
			Mode:        domain.ChannelModeManaged,
			Enabled:     true,
			ConfigJSON:  []byte(`{"brand":"feishu","default_harness":"agy"}`),
			Status:      domain.ChannelStatusStopped,
			CreatedAt:   now,
			UpdatedAt:   now,
		}
		if err := st.Channels().CreateChannelInstance(ctx, ch1); err != nil {
			t.Fatalf("CreateChannelInstance ch1: %v", err)
		}
		dup := ch1
		dup.ID = domain.NewID()
		if err := st.Channels().CreateChannelInstance(ctx, dup); !errors.Is(err, domain.ErrConflict) {
			t.Fatalf("duplicate channel instance key expected ErrConflict, got %v", err)
		}
		ch2 := ch1
		ch2.ID = domain.NewID()
		ch2.InstanceKey = "work"
		ch2.DisplayName = "Work Bot"
		ch2.Mode = domain.ChannelModeExternal
		if err := st.Channels().CreateChannelInstance(ctx, ch2); err != nil {
			t.Fatalf("CreateChannelInstance ch2: %v", err)
		}
		chList, err := st.Channels().ListChannelInstances(ctx, scope)
		if err != nil || len(chList) != 2 {
			t.Fatalf("ListChannelInstances got %d err=%v", len(chList), err)
		}
		if _, err := st.Channels().GetChannelInstance(ctx, otherScope, ch1.ID); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("cross-tenant GetChannelInstance expected ErrNotFound, got %v", err)
		}
		hb := now.Add(time.Minute)
		if err := st.Channels().UpdateChannelRuntimeState(ctx, scope, ch1.ID, domain.ChannelStatusConnected, "", &hb); err != nil {
			t.Fatalf("UpdateChannelRuntimeState: %v", err)
		}
		gotCh1, err := st.Channels().GetChannelInstanceByKey(ctx, scope, "feishu", "personal")
		if err != nil || gotCh1.Status != domain.ChannelStatusConnected || gotCh1.LastHeartbeatAt == nil {
			t.Fatalf("GetChannelInstanceByKey got %+v err=%v", gotCh1, err)
		}
		gotCh1.Enabled = false
		gotCh1.DisplayName = "Personal Bot Renamed"
		if err := st.Channels().UpdateChannelInstance(ctx, scope, gotCh1); err != nil {
			t.Fatalf("UpdateChannelInstance: %v", err)
		}
		reloadedCh1, err := st.Channels().GetChannelInstance(ctx, scope, ch1.ID)
		if err != nil || reloadedCh1.Enabled || reloadedCh1.DisplayName != "Personal Bot Renamed" {
			t.Fatalf("expected enabled=false after update, got %+v err=%v", reloadedCh1, err)
		}
		if err := st.Channels().DeleteChannelInstance(ctx, scope, ch2.ID); err != nil {
			t.Fatalf("DeleteChannelInstance: %v", err)
		}
	})

	t.Run("thread_inbox_queue_and_single_active_thread_run", func(t *testing.T) {
		ctx := context.Background()
		st := newStore(t)
		scope := domain.DefaultAuthScope()
		now := time.Now().UTC()

		th := domain.Thread{
			ID:        domain.NewID(),
			SpaceID:   domain.DefaultSpaceID,
			Kind:      domain.ThreadKindTopic,
			State:     domain.ThreadStateOpen,
			Title:     "Inbox Contract Thread",
			CreatedAt: now,
			UpdatedAt: now,
		}
		if err := st.Threads().CreateThread(ctx, scope, th); err != nil {
			t.Fatalf("CreateThread: %v", err)
		}
		turn1, err := st.Threads().CreateTurn(ctx, scope, domain.Turn{
			ID:        domain.NewID(),
			ThreadID:  th.ID,
			UserText:  "first",
			Status:    domain.TurnStatusRunning,
			CreatedAt: now,
		})
		if err != nil {
			t.Fatalf("CreateTurn 1: %v", err)
		}
		turn2, err := st.Threads().CreateTurn(ctx, scope, domain.Turn{
			ID:        domain.NewID(),
			ThreadID:  th.ID,
			UserText:  "second",
			Status:    domain.TurnStatusRunning,
			CreatedAt: now.Add(time.Second),
		})
		if err != nil {
			t.Fatalf("CreateTurn 2: %v", err)
		}
		run1 := domain.Run{
			ID:                domain.NewID(),
			ThreadID:          th.ID,
			TurnID:            turn1.ID,
			HarnessInstanceID: "mock",
			State:             domain.RunStateRunning,
			CreatedAt:         now,
			UpdatedAt:         now,
		}
		if err := st.Runs().CreateRun(ctx, scope, run1); err != nil {
			t.Fatalf("CreateRun 1: %v", err)
		}
		// DB invariant: a second active turn run on the same thread must fail with ErrConflict.
		run2 := domain.Run{
			ID:                domain.NewID(),
			ThreadID:          th.ID,
			TurnID:            turn2.ID,
			HarnessInstanceID: "mock",
			State:             domain.RunStateQueued,
			CreatedAt:         now.Add(time.Second),
			UpdatedAt:         now.Add(time.Second),
		}
		if err := st.Runs().CreateRun(ctx, scope, run2); !errors.Is(err, domain.ErrConflict) {
			t.Fatalf("second active run on same thread expected ErrConflict, got %v", err)
		}

		// Upsert, fetch, and delete thread native session.
		// Also verify atomic SetThreadWorktreeScopeIfEmpty sets once and UpdateThread preserves it.
		if err := st.Threads().SetThreadWorktreeScopeIfEmpty(ctx, scope, th.ID, "wt-scope-1"); err != nil {
			t.Fatalf("SetThreadWorktreeScopeIfEmpty 1: %v", err)
		}
		if err := st.Threads().SetThreadWorktreeScopeIfEmpty(ctx, scope, th.ID, "wt-scope-should-not-overwrite"); err != nil {
			t.Fatalf("SetThreadWorktreeScopeIfEmpty 2: %v", err)
		}
		thScoped, err := st.Threads().GetThread(ctx, scope, th.ID)
		if err != nil || thScoped.WorktreeScope != "wt-scope-1" {
			t.Fatalf("expected worktree_scope=wt-scope-1, got %q err=%v", thScoped.WorktreeScope, err)
		}
		thScoped.Title = "Updated Title Without Clearing WorktreeScope"
		thScoped.WorktreeScope = ""
		if err := st.Threads().UpdateThread(ctx, scope, thScoped); err != nil {
			t.Fatalf("UpdateThread: %v", err)
		}
		thAfterUpdate, err := st.Threads().GetThread(ctx, scope, th.ID)
		if err != nil || thAfterUpdate.WorktreeScope != "wt-scope-1" || thAfterUpdate.Title != "Updated Title Without Clearing WorktreeScope" {
			t.Fatalf("UpdateThread must preserve worktree_scope, got %+v err=%v", thAfterUpdate, err)
		}
		if err := st.Threads().UpsertThreadSession(ctx, scope, domain.ThreadSession{
			ThreadID:          th.ID,
			MaskID:            "mask-a",
			NodeID:            "node-1",
			HarnessInstanceID: "agy",
			WorkdirKey:        "dir:/tmp/work",
			NativeSessionID:   "sess-contract-1",
			UpdatedAt:         now,
		}); err != nil {
			t.Fatalf("UpsertThreadSession: %v", err)
		}
		if sess, ok, err := st.Threads().GetThreadSession(ctx, scope, th.ID, "mask-a", "node-1", "agy", "dir:/tmp/work"); err != nil || !ok || sess.NativeSessionID != "sess-contract-1" {
			t.Fatalf("GetThreadSession expected sess-contract-1, got ok=%v sess=%+v err=%v", ok, sess, err)
		}
		if err := st.Threads().DeleteThreadSession(ctx, scope, th.ID, "mask-a", "node-1", "agy", "dir:/tmp/work"); err != nil {
			t.Fatalf("DeleteThreadSession: %v", err)
		}
		if _, ok, err := st.Threads().GetThreadSession(ctx, scope, th.ID, "mask-a", "node-1", "agy", "dir:/tmp/work"); err != nil || ok {
			t.Fatalf("expected session deleted, got ok=%v err=%v", ok, err)
		}

		// Queue two inbox items in FIFO order, consume one, cancel the remaining.
		i1, err := st.Threads().EnqueueThreadInbox(ctx, scope, domain.ThreadInboxItem{
			ThreadID:          th.ID,
			Prompt:            "msg 1",
			HarnessInstanceID: "codex",
			Model:             "gpt-5",
			CreatedAt:         now.Add(2 * time.Second),
		})
		if err != nil {
			t.Fatalf("EnqueueThreadInbox 1: %v", err)
		}
		i2, err := st.Threads().EnqueueThreadInbox(ctx, scope, domain.ThreadInboxItem{
			ThreadID:          th.ID,
			Prompt:            "msg 2",
			HarnessInstanceID: "claude-code",
			CreatedAt:         now.Add(3 * time.Second),
		})
		if err != nil {
			t.Fatalf("EnqueueThreadInbox 2: %v", err)
		}
		queued, err := st.Threads().ListQueuedThreadInbox(ctx, scope, th.ID, 10)
		if err != nil || len(queued) != 2 || queued[0].ID != i1.ID || queued[1].ID != i2.ID {
			t.Fatalf("ListQueuedThreadInbox expected FIFO [i1, i2], got %+v err=%v", queued, err)
		}
		if err := st.Threads().ConsumeThreadInboxItems(ctx, scope, []string{i1.ID}, turn2.ID, now.Add(4*time.Second)); err != nil {
			t.Fatalf("ConsumeThreadInboxItems: %v", err)
		}
		queued, err = st.Threads().ListQueuedThreadInbox(ctx, scope, th.ID, 10)
		if err != nil || len(queued) != 1 || queued[0].ID != i2.ID {
			t.Fatalf("after consume expected [i2], got %+v err=%v", queued, err)
		}
		canceled, err := st.Threads().CancelThreadInboxItems(ctx, scope, th.ID, nil, now.Add(5*time.Second))
		if err != nil || canceled != 1 {
			t.Fatalf("CancelThreadInboxItems expected 1, got %d err=%v", canceled, err)
		}
		queued, err = st.Threads().ListQueuedThreadInbox(ctx, scope, th.ID, 10)
		if err != nil || len(queued) != 0 {
			t.Fatalf("after cancel expected empty queue, got %+v err=%v", queued, err)
		}
	})

	t.Run("channel_masks_and_timer_listing", func(t *testing.T) {
		ctx := context.Background()
		st := newStore(t)
		scope := domain.DefaultAuthScope()
		now := time.Now().UTC()

		mask := domain.ChannelMask{
			ID:                     "oncall-duty",
			DisplayName:            "Oncall Assistant",
			Description:            "External group triage mask",
			Visibility:             domain.VisibilitySpace,
			ReadOnlyDefault:        true,
			AllowedToolsRestricted: true,
			AllowedTools:           []string{"alex_schedule_wakeup", "alex_open_matter"},
			DefaultSpaceID:         "default",
			DefaultCapabilityID:    "general-multimodal",
			PassRulesToSteps:       true,
			Enabled:                true,
			CreatedAt:              now,
			UpdatedAt:              now,
		}
		if err := st.Masks().CreateChannelMask(ctx, scope, mask); err != nil {
			t.Fatalf("CreateChannelMask: %v", err)
		}
		got, err := st.Masks().GetChannelMask(ctx, scope, "oncall-duty")
		if err != nil || got.Visibility != domain.VisibilitySpace || !got.PassRulesToSteps || len(got.AllowedTools) != 2 || got.AllowedTools[0] != "alex_open_matter" {
			t.Fatalf("GetChannelMask got %+v err=%v", got, err)
		}
		got.DisplayName = "Oncall Updated"
		if err := st.Masks().UpdateChannelMask(ctx, scope, got); err != nil {
			t.Fatalf("UpdateChannelMask: %v", err)
		}
		list, err := st.Masks().ListChannelMasks(ctx, scope)
		if err != nil || len(list) != 1 || list[0].DisplayName != "Oncall Updated" {
			t.Fatalf("ListChannelMasks got %+v err=%v", list, err)
		}

		tmID := domain.NewID()
		if err := st.Outbox().ScheduleTimer(ctx, scope, domain.Timer{
			ID:          tmID,
			Kind:        "thread.wakeup",
			Key:         "th-1:" + tmID,
			CancelOnKey: "thread:th-1",
			FireAt:      now.Add(10 * time.Minute),
		}); err != nil {
			t.Fatalf("ScheduleTimer: %v", err)
		}
		scheduled, err := st.Outbox().ListScheduledTimers(ctx, scope, "thread.wakeup", 20)
		if err != nil || len(scheduled) != 1 || scheduled[0].ID != tmID {
			t.Fatalf("ListScheduledTimers got %+v err=%v", scheduled, err)
		}
		ok, err := st.Outbox().CancelTimerByID(ctx, scope, tmID, now.Add(time.Second))
		if err != nil || !ok {
			t.Fatalf("CancelTimerByID expected true, got %v err=%v", ok, err)
		}
		scheduled, err = st.Outbox().ListScheduledTimers(ctx, scope, "thread.wakeup", 20)
		if err != nil || len(scheduled) != 0 {
			t.Fatalf("expected 0 scheduled timers after cancel, got %+v err=%v", scheduled, err)
		}
		if err := st.Masks().DeleteChannelMask(ctx, scope, "oncall-duty"); err != nil {
			t.Fatalf("DeleteChannelMask: %v", err)
		}
	})

	t.Run("thread_sessions_fingerprint_worktree_scope_and_claim_ref", func(t *testing.T) {
		ctx := context.Background()
		st := newStore(t)
		scope := domain.DefaultAuthScope()
		now := time.Now().UTC()

		th := domain.Thread{
			ID:            domain.NewID(),
			SpaceID:       domain.SeedDefaultSpaceID,
			Kind:          domain.ThreadKindTopic,
			State:         domain.ThreadStateOpen,
			Title:         "session persistence",
			WorktreeScope: "wt-scope-stable",
			CreatedAt:     now,
			UpdatedAt:     now,
		}
		if err := st.Threads().CreateThread(ctx, scope, th); err != nil {
			t.Fatalf("CreateThread: %v", err)
		}
		gotTh, err := st.Threads().GetThread(ctx, scope, th.ID)
		if err != nil || gotTh.WorktreeScope != "wt-scope-stable" {
			t.Fatalf("WorktreeScope roundtrip failed: %+v err=%v", gotTh, err)
		}
		if err := st.Threads().UpsertThreadSession(ctx, scope, domain.ThreadSession{
			ThreadID:          th.ID,
			MaskID:            "mask-a",
			NodeID:            "node-1",
			HarnessInstanceID: "codex",
			WorkdirKey:        "ro:default",
			NativeSessionID:   "native-1",
			MaskFingerprint:   "fp-v1",
			ToolProfile:       domain.ToolProfileStandard,
			UpdatedAt:         now,
		}); err != nil {
			t.Fatalf("UpsertThreadSession: %v", err)
		}
		gotSess, ok, err := st.Threads().GetThreadSession(ctx, scope, th.ID, "mask-a", "node-1", "codex", "ro:default")
		if err != nil || !ok || gotSess.MaskFingerprint != "fp-v1" || gotSess.ToolProfile != domain.ToolProfileStandard {
			t.Fatalf("GetThreadSession mismatch: ok=%v sess=%+v err=%v", ok, gotSess, err)
		}
		list, err := st.Threads().ListThreadSessions(ctx, scope, th.ID)
		if err != nil || len(list) != 1 || list[0].NativeSessionID != "native-1" {
			t.Fatalf("ListThreadSessions mismatch: %+v err=%v", list, err)
		}
		// ClaimChannelMessageRef must enforce first-writer-wins atomically.
		first, claimed1, err := st.Routing().ClaimChannelMessageRef(ctx, scope, domain.ChannelMessageRef{
			Channel: "feishu:bot1", ExternalMessageID: "om_dup_1", ThreadID: th.ID, TurnID: "turn-first", CreatedAt: now,
		})
		if err != nil || !claimed1 || first.TurnID != "turn-first" {
			t.Fatalf("first claim failed: claimed=%v ref=%+v err=%v", claimed1, first, err)
		}
		second, claimed2, err := st.Routing().ClaimChannelMessageRef(ctx, scope, domain.ChannelMessageRef{
			Channel: "feishu:bot1", ExternalMessageID: "om_dup_1", ThreadID: th.ID, TurnID: "turn-second", CreatedAt: now,
		})
		if err != nil || claimed2 || second.TurnID != "turn-first" {
			t.Fatalf("second claim must not overwrite first: claimed=%v ref=%+v err=%v", claimed2, second, err)
		}
	})

	t.Run("Wave4DurabilityAndBatchContracts", func(t *testing.T) {
		ctx := context.Background()
		scope := domain.DefaultAuthScope()
		st := newStore(t)
		now := time.Now().UTC().Truncate(time.Second)

		// 1. Timer retry, transient defer, lease ownership & dead-letter contract.
		tm := domain.Timer{ID: domain.NewID(), Kind: "thread.wakeup", Key: "c-tm", FireAt: now.Add(-time.Second), MaxAttempts: 2}
		if err := st.Outbox().ScheduleTimer(ctx, scope, tm); err != nil {
			t.Fatalf("ScheduleTimer: %v", err)
		}
		leased1, err := st.Outbox().LeaseDueTimers(ctx, now, 30*time.Second, 10)
		if err != nil || len(leased1) != 1 {
			t.Fatalf("LeaseDueTimers #1: %+v err=%v", leased1, err)
		}
		// Defer without burning attempt keeps attempts at 0.
		if stDef, err := st.Outbox().DeferTimerWithoutAttempt(ctx, tm.ID, leased1[0].LeasedUntil, now.Add(time.Second), 24*time.Hour, "no node online", now); err != nil || stDef != domain.TimerStateScheduled {
			t.Fatalf("DeferTimerWithoutAttempt: state=%s err=%v", stDef, err)
		}
		leased2, err := st.Outbox().LeaseDueTimers(ctx, now.Add(2*time.Second), 30*time.Second, 10)
		if err != nil || len(leased2) != 1 || leased2[0].Attempts != 1 {
			t.Fatalf("LeaseDueTimers after defer: %+v err=%v", leased2, err)
		}
		if st1, err := st.Outbox().RetryOrDeadLetterTimer(ctx, tm.ID, leased2[0].LeasedUntil, now.Add(3*time.Second), "err1", now.Add(2*time.Second)); err != nil || st1 != domain.TimerStateScheduled {
			t.Fatalf("RetryOrDeadLetterTimer #1: state=%s err=%v", st1, err)
		}
		leased3, err := st.Outbox().LeaseDueTimers(ctx, now.Add(4*time.Second), 30*time.Second, 10)
		if err != nil || len(leased3) != 1 {
			t.Fatalf("LeaseDueTimers #2: %+v err=%v", leased3, err)
		}
		if st2, err := st.Outbox().RetryOrDeadLetterTimer(ctx, tm.ID, leased3[0].LeasedUntil, now.Add(8*time.Second), "err2", now.Add(4*time.Second)); err != nil || st2 != domain.TimerStateDeadLetter {
			t.Fatalf("RetryOrDeadLetterTimer #2: state=%s err=%v", st2, err)
		}
		if dl, err := st.Outbox().CountDeadLetterTimers(ctx, scope); err != nil || dl != 1 {
			t.Fatalf("CountDeadLetterTimers got %d err=%v", dl, err)
		}

		// 2. ExternalMCPServer contract.
		ext := domain.ExternalMCPServer{
			ID: domain.NewID(), TenantID: scope.TenantID, OwnerUserID: scope.UserID,
			Name: "contract-ext", PolicyKey: "mcp:contract-1", URL: "https://mcp.example.test",
			BearerSecretRef: domain.MCPSecretName("contract-ext"), ToolsSHA256: "abc123", CreatedAt: now, UpdatedAt: now,
		}
		if err := st.ExternalMCP().UpsertExternalMCPServer(ctx, scope, ext); err != nil {
			t.Fatalf("UpsertExternalMCPServer: %v", err)
		}
		if got, err := st.ExternalMCP().GetExternalMCPServer(ctx, scope, "contract-ext"); err != nil || got.PolicyKey != "mcp:contract-1" || got.ToolsSHA256 != "abc123" {
			t.Fatalf("GetExternalMCPServer: %+v err=%v", got, err)
		}
		if all, err := st.ExternalMCP().ListAllExternalMCPServers(ctx); err != nil || len(all) != 1 {
			t.Fatalf("ListAllExternalMCPServers: %+v err=%v", all, err)
		}
		if err := st.ExternalMCP().DeleteExternalMCPServer(ctx, scope, "contract-ext"); err != nil {
			t.Fatalf("DeleteExternalMCPServer: %v", err)
		}

		// 3. ApprovedSecretGrant atomic reserve / release / consume contract.
		mID := domain.NewID()
		if err := st.Matters().CreateMatter(ctx, scope, domain.Matter{
			ID: mID, SpaceID: domain.SeedDefaultSpaceID, State: domain.MatterStateActive, Title: "secret-contract",
		}); err != nil {
			t.Fatalf("CreateMatter: %v", err)
		}
		grant := domain.ApprovedSecretGrant{
			ID: domain.NewID(), TenantID: scope.TenantID, ActorUserID: scope.UserID, MatterID: mID, SpaceID: domain.SeedDefaultSpaceID,
			SecretName: "API_TOKEN", GrantedByGateID: "gate-contract-1", CreatedAt: now,
		}
		if err := st.Gates().CreateApprovedSecretGrant(ctx, scope, grant); err != nil {
			t.Fatalf("CreateApprovedSecretGrant: %v", err)
		}
		reserved1, err := st.Gates().ReservePendingSecretGrants(ctx, scope, mID, "run-c-1")
		if err != nil || len(reserved1) != 1 || reserved1[0].ID != grant.ID || reserved1[0].ActorUserID != scope.UserID {
			t.Fatalf("ReservePendingSecretGrants #1: %+v err=%v", reserved1, err)
		}
		// Second concurrent run must NOT see or steal the reserved grant!
		if reserved2, err := st.Gates().ReservePendingSecretGrants(ctx, scope, mID, "run-c-2"); err != nil || len(reserved2) != 0 {
			t.Fatalf("ReservePendingSecretGrants #2 must return 0, got %+v err=%v", reserved2, err)
		}
		// Releasing restores availability.
		if rel, err := st.Gates().ReleaseReservedSecretGrants(ctx, scope, "run-c-1", nil); err != nil || rel != 1 {
			t.Fatalf("ReleaseReservedSecretGrants: rel=%d err=%v", rel, err)
		}
		if reserved3, err := st.Gates().ReservePendingSecretGrants(ctx, scope, mID, "run-c-2"); err != nil || len(reserved3) != 1 {
			t.Fatalf("ReservePendingSecretGrants after release: %+v err=%v", reserved3, err)
		}
		if n, err := st.Gates().ConsumeReservedSecretGrants(ctx, scope, "run-c-2", now); err != nil || n != 1 {
			t.Fatalf("ConsumeReservedSecretGrants: n=%d err=%v", n, err)
		}
		if pendingAfter, err := st.Gates().ListPendingSecretGrants(ctx, scope, mID); err != nil || len(pendingAfter) != 0 {
			t.Fatalf("ListPendingSecretGrants after consume: %+v err=%v", pendingAfter, err)
		}

		// 4. GetAccessTokenByID & PurgeExpiredEphemeralAccessTokens contract.
		revAt := now.Add(-48 * time.Hour)
		ephID := domain.NewID()
		if err := st.Auth().CreateAccessToken(ctx, domain.AccessTokenRecord{
			ID: ephID, TenantID: scope.TenantID, UserID: scope.UserID, Name: "run-mcp:contract-old",
			TokenHash: "hash-contract-eph", Scopes: []string{"mcp:private"}, RevokedAt: &revAt, CreatedAt: revAt,
		}); err != nil {
			t.Fatalf("CreateAccessToken(eph): %v", err)
		}
		if got, err := st.Auth().GetAccessTokenByID(ctx, scope, ephID); err != nil || got.ID != ephID {
			t.Fatalf("GetAccessTokenByID: %+v err=%v", got, err)
		}
		if purged, err := st.Auth().PurgeExpiredEphemeralAccessTokens(ctx, scope, now.Add(-24*time.Hour), 50); err != nil || purged != 1 {
			t.Fatalf("PurgeExpiredEphemeralAccessTokens: purged=%d err=%v", purged, err)
		}

		// 5. Wave 6.A ChannelLiveCard persistence, upsert deduplication, update, settle, and prune contract.
		spTrue := true
		spFalse := false
		cardThreadID := domain.NewID()
		if err := st.Threads().CreateThread(ctx, scope, domain.Thread{
			ID: cardThreadID, SpaceID: domain.SeedDefaultSpaceID, OwnerUserID: scope.UserID,
			Kind: domain.ThreadKindTopic, State: domain.ThreadStateOpen, Title: "live-card-contract",
		}); err != nil {
			t.Fatalf("CreateThread(card): %v", err)
		}
		turnWithSP, err := st.Threads().CreateTurn(ctx, scope, domain.Turn{
			ID: domain.NewID(), ThreadID: cardThreadID, UserText: "hello", ShowProcess: &spTrue,
		})
		if err != nil || turnWithSP.ShowProcess == nil || !*turnWithSP.ShowProcess {
			t.Fatalf("CreateTurn(ShowProcess=true): %+v err=%v", turnWithSP, err)
		}
		inboxWithSP, err := st.Threads().EnqueueThreadInbox(ctx, scope, domain.ThreadInboxItem{
			ThreadID: cardThreadID, Prompt: "queued", ShowProcess: &spFalse,
		})
		if err != nil || inboxWithSP.ShowProcess == nil || *inboxWithSP.ShowProcess {
			t.Fatalf("EnqueueThreadInbox(ShowProcess=false): %+v err=%v", inboxWithSP, err)
		}
		card1, err := st.Routing().UpsertChannelLiveCard(ctx, scope, domain.ChannelLiveCard{
			Channel: "feishu:work", SessionKey: "oc_1", ChatID: "oc_1", ChatType: "p2p",
			SubjectKind: domain.LiveCardSubjectTurn, ThreadID: cardThreadID, TurnID: turnWithSP.ID,
			CurrentRunID: "run-1", ShowProcess: true, RenderStateJSON: `{"mode":"cardkit","card_id":"c1","seq_high_water":256}`,
			StartedAt: now, UpdatedAt: now,
		})
		if err != nil || card1.ID == "" {
			t.Fatalf("UpsertChannelLiveCard #1: %+v err=%v", card1, err)
		}
		// Upserting the same active subject updates in place without creating a duplicate active row.
		card1Dup, err := st.Routing().UpsertChannelLiveCard(ctx, scope, domain.ChannelLiveCard{
			Channel: "feishu:work", SessionKey: "oc_1", ChatID: "oc_1", ChatType: "p2p",
			SubjectKind: domain.LiveCardSubjectTurn, ThreadID: cardThreadID, TurnID: turnWithSP.ID,
			CurrentRunID: "run-2", ShowProcess: true, RenderStateJSON: `{"mode":"cardkit","card_id":"c1","seq_high_water":512}`,
			StartedAt: now, UpdatedAt: now.Add(time.Second),
		})
		if err != nil || card1Dup.ID != card1.ID || card1Dup.CurrentRunID != "run-2" {
			t.Fatalf("UpsertChannelLiveCard dedup: got %+v want id=%s err=%v", card1Dup, card1.ID, err)
		}
		activeCards, err := st.Routing().ListActiveChannelLiveCards(ctx, scope, "feishu:work")
		if err != nil || len(activeCards) != 1 || activeCards[0].ID != card1.ID {
			t.Fatalf("ListActiveChannelLiveCards: %+v err=%v", activeCards, err)
		}
		newState := `{"mode":"cardkit","card_id":"c1","seq_high_water":768}`
		newVer := int64(5)
		settledAt := now.Add(-48 * time.Hour)
		updatedCard, err := st.Routing().UpdateChannelLiveCard(ctx, scope, card1.ID, domain.ChannelLiveCardPatch{
			RenderStateJSON:     &newState,
			LastRenderedVersion: &newVer,
			SettledAt:           &settledAt,
		}, now)
		if err != nil || updatedCard.LastRenderedVersion != 5 || updatedCard.SettledAt == nil {
			t.Fatalf("UpdateChannelLiveCard settle: %+v err=%v", updatedCard, err)
		}
		if activeAfter, err := st.Routing().ListActiveChannelLiveCards(ctx, scope, "feishu:work"); err != nil || len(activeAfter) != 0 {
			t.Fatalf("expected 0 active live cards after settle, got %+v err=%v", activeAfter, err)
		}
		if pruned, err := st.Routing().PruneSettledChannelLiveCards(ctx, now.Add(-24*time.Hour)); err != nil || pruned != 1 {
			t.Fatalf("PruneSettledChannelLiveCards: pruned=%d err=%v", pruned, err)
		}

		// 6. Wave 6.B1 ChannelBindingThread membership, role preservation, and 24h single-turn idle candidate query.
		oldAt := now.Add(-30 * time.Hour)
		defThID := domain.NewID()
		candIdleID := domain.NewID()
		candMultiID := domain.NewID()
		for _, th := range []domain.Thread{
			{ID: defThID, SpaceID: domain.SeedDefaultSpaceID, OwnerUserID: scope.UserID, Kind: domain.ThreadKindTopic, State: domain.ThreadStateOpen, Title: "default", CreatedAt: oldAt, UpdatedAt: oldAt},
			{ID: candIdleID, SpaceID: domain.SeedDefaultSpaceID, OwnerUserID: scope.UserID, Kind: domain.ThreadKindTopic, State: domain.ThreadStateOpen, Title: "idle-1turn", CreatedAt: oldAt, UpdatedAt: oldAt},
			{ID: candMultiID, SpaceID: domain.SeedDefaultSpaceID, OwnerUserID: scope.UserID, Kind: domain.ThreadKindTopic, State: domain.ThreadStateOpen, Title: "multi-2turns", CreatedAt: oldAt, UpdatedAt: oldAt},
		} {
			if err := st.Threads().CreateThread(ctx, scope, th); err != nil {
				t.Fatalf("CreateThread(%s): %v", th.Title, err)
			}
		}
		if _, err := st.Threads().CreateTurn(ctx, scope, domain.Turn{ID: domain.NewID(), ThreadID: candIdleID, Origin: "channel", UserText: "one", CreatedAt: oldAt, UpdatedAt: oldAt}); err != nil {
			t.Fatalf("CreateTurn(idle): %v", err)
		}
		for i := range 2 {
			if _, err := st.Threads().CreateTurn(ctx, scope, domain.Turn{ID: domain.NewID(), ThreadID: candMultiID, Origin: "channel", UserText: fmt.Sprintf("turn-%d", i), CreatedAt: oldAt, UpdatedAt: oldAt}); err != nil {
				t.Fatalf("CreateTurn(multi %d): %v", i, err)
			}
		}
		if err := st.Routing().UpsertChannelBindingThread(ctx, scope, domain.ChannelBindingThread{
			Channel: "feishu:b1", SessionKey: "oc_b1", ThreadID: defThID, Role: domain.ChannelBindingThreadDefault, LastRoutedAt: oldAt, CreatedAt: oldAt,
		}); err != nil {
			t.Fatalf("UpsertChannelBindingThread(default): %v", err)
		}
		// Upserting the same default thread as candidate must NOT downgrade its default role.
		if err := st.Routing().UpsertChannelBindingThread(ctx, scope, domain.ChannelBindingThread{
			Channel: "feishu:b1", SessionKey: "oc_b1", ThreadID: defThID, Role: domain.ChannelBindingThreadCandidate, LastRoutedAt: oldAt.Add(time.Minute),
		}); err != nil {
			t.Fatalf("UpsertChannelBindingThread(preserve default): %v", err)
		}
		for _, id := range []string{candIdleID, candMultiID} {
			if err := st.Routing().UpsertChannelBindingThread(ctx, scope, domain.ChannelBindingThread{
				Channel: "feishu:b1", SessionKey: "oc_b1", ThreadID: id, Role: domain.ChannelBindingThreadCandidate, AutoCreated: true, LastRoutedAt: oldAt, CreatedAt: oldAt,
			}); err != nil {
				t.Fatalf("UpsertChannelBindingThread(cand): %v", err)
			}
		}
		// Manual /new candidate (AutoCreated=false) must NOT be returned for 24h auto-archive.
		manualID := domain.NewID()
		if err := st.Threads().CreateThread(ctx, scope, domain.Thread{
			ID: manualID, SpaceID: domain.SeedDefaultSpaceID, OwnerUserID: scope.UserID, Kind: domain.ThreadKindTopic, State: domain.ThreadStateOpen, Title: "manual-new", CreatedAt: oldAt, UpdatedAt: oldAt,
		}); err != nil {
			t.Fatalf("CreateThread(manual-new): %v", err)
		}
		if err := st.Routing().UpsertChannelBindingThread(ctx, scope, domain.ChannelBindingThread{
			Channel: "feishu:b1", SessionKey: "oc_b1", ThreadID: manualID, Role: domain.ChannelBindingThreadCandidate, AutoCreated: false, LastRoutedAt: oldAt, CreatedAt: oldAt,
		}); err != nil {
			t.Fatalf("UpsertChannelBindingThread(manual): %v", err)
		}
		members, err := st.Routing().ListChannelBindingThreads(ctx, scope, "feishu:b1", "oc_b1", 10)
		if err != nil || len(members) != 4 {
			t.Fatalf("ListChannelBindingThreads: got %+v err=%v", members, err)
		}
		if members[0].ThreadID != defThID || members[0].Role != domain.ChannelBindingThreadDefault {
			t.Fatalf("expected default thread first with preserved default role, got %+v", members[0])
		}
		idleIDs, err := st.Routing().ListSingleTurnIdleChannelCandidates(ctx, scope, now.Add(-24*time.Hour), 10)
		if err != nil || len(idleIDs) != 1 || idleIDs[0] != candIdleID {
			t.Fatalf("ListSingleTurnIdleChannelCandidates: got %+v want [%s] err=%v", idleIDs, candIdleID, err)
		}

		// 7. A10 ChannelInstance owner_external_id / access_policy / hub_token_id lookup & Turn/Inbox/Matter trust+audience contracts.
		instID := domain.NewID()
		hubTokID := domain.NewID()
		inst := domain.ChannelInstance{
			ID:                instID,
			TenantID:          scope.TenantID,
			OwnerUserID:       scope.UserID,
			PluginID:          "feishu",
			InstanceKey:       "sec-contract",
			DisplayName:       "Assistant Bot",
			Mode:              domain.ChannelModeManaged,
			Enabled:           true,
			OwnerExternalID:   "ou_owner_contract_1",
			AccessPolicy:      domain.ChannelAccessWhitelistAssistant,
			NonOwnerReplyText: "This assistant currently only accepts authorized requests.",
			HubTokenID:        hubTokID,
			Status:            domain.ChannelStatusConnected,
			CreatedAt:         now,
			UpdatedAt:         now,
		}
		if err := st.Channels().CreateChannelInstance(ctx, inst); err != nil {
			t.Fatalf("CreateChannelInstance: %v", err)
		}
		gotByTok, err := st.Channels().GetChannelInstanceByHubTokenID(ctx, scope, hubTokID)
		if err != nil {
			t.Fatalf("GetChannelInstanceByHubTokenID: %v", err)
		}
		if gotByTok.ID != instID || gotByTok.OwnerExternalID != "ou_owner_contract_1" ||
			gotByTok.AccessPolicy != domain.ChannelAccessWhitelistAssistant ||
			gotByTok.NonOwnerReplyText != inst.NonOwnerReplyText {
			t.Fatalf("GetChannelInstanceByHubTokenID mismatch: %+v", gotByTok)
		}
		gotByTok.AccessPolicy = domain.ChannelAccessOwnerOnly
		gotByTok.OwnerExternalID = "ou_owner_contract_2"
		gotByTok.NonOwnerReplyText = ""
		gotByTok.UpdatedAt = now.Add(time.Second)
		if err := st.Channels().UpdateChannelInstance(ctx, scope, gotByTok); err != nil {
			t.Fatalf("UpdateChannelInstance: %v", err)
		}
		gotUpdated, err := st.Channels().GetChannelInstance(ctx, scope, instID)
		if err != nil || gotUpdated.OwnerExternalID != "ou_owner_contract_2" || gotUpdated.AccessPolicy != domain.ChannelAccessOwnerOnly {
			t.Fatalf("GetChannelInstance after update mismatch: %+v err=%v", gotUpdated, err)
		}

		// A11: Single-choice System Default Notification Bot exclusivity & unpaired rejection.
		inst2 := domain.ChannelInstance{
			ID:                     domain.NewID(),
			TenantID:               scope.TenantID,
			OwnerUserID:            scope.UserID,
			PluginID:               "feishu",
			InstanceKey:            "sec-contract-2",
			DisplayName:            "Second Bot",
			Mode:                   domain.ChannelModeExternal,
			Enabled:                true,
			OwnerExternalID:        "ou_owner_contract_2",
			AccessPolicy:           domain.ChannelAccessWhitelistAssistant,
			AssistantMaskID:        "assistant-mask",
			AssistantExecMode:      domain.AssistantExecModeLocalReadOnly,
			AssistantRiskAccepted:  true,
			AssistantWhitelistJSON: []byte(`{"brain_paths":["public.md"],"jev_context_turns":6}`),
			CreatedAt:              now,
			UpdatedAt:              now,
		}
		if err := st.Channels().CreateChannelInstance(ctx, inst2); err != nil {
			t.Fatalf("CreateChannelInstance inst2: %v", err)
		}
		unpairedInst := domain.ChannelInstance{
			ID:          domain.NewID(),
			TenantID:    scope.TenantID,
			OwnerUserID: scope.UserID,
			PluginID:    "feishu",
			InstanceKey: "sec-contract-unpaired",
			DisplayName: "Unpaired Bot",
			Mode:        domain.ChannelModeExternal,
			Enabled:     true,
			CreatedAt:   now,
			UpdatedAt:   now,
		}
		if err := st.Channels().CreateChannelInstance(ctx, unpairedInst); err != nil {
			t.Fatalf("CreateChannelInstance unpaired: %v", err)
		}
		if err := st.Channels().SetSystemDefaultChannelInstance(ctx, scope, unpairedInst.ID, now); !errors.Is(err, domain.ErrInvalidInput) {
			t.Fatalf("unpaired instance must be rejected as system default, got %v", err)
		}
		if err := st.Channels().SetSystemDefaultChannelInstance(ctx, scope, instID, now); err != nil {
			t.Fatalf("SetSystemDefaultChannelInstance inst1: %v", err)
		}
		def1, okDef1, err := st.Channels().GetSystemDefaultChannelInstance(ctx, scope)
		if err != nil || !okDef1 || def1.ID != instID || !def1.IsSystemDefault {
			t.Fatalf("GetSystemDefaultChannelInstance inst1 mismatch: %+v ok=%v err=%v", def1, okDef1, err)
		}
		if err := st.Channels().SetSystemDefaultChannelInstance(ctx, scope, inst2.ID, now.Add(time.Second)); err != nil {
			t.Fatalf("SetSystemDefaultChannelInstance inst2: %v", err)
		}
		def2, okDef2, err := st.Channels().GetSystemDefaultChannelInstance(ctx, scope)
		if err != nil || !okDef2 || def2.ID != inst2.ID || !def2.IsSystemDefault || def2.AssistantExecMode != domain.AssistantExecModeLocalReadOnly {
			t.Fatalf("GetSystemDefaultChannelInstance inst2 mismatch: %+v ok=%v err=%v", def2, okDef2, err)
		}
		prevDef1, err := st.Channels().GetChannelInstance(ctx, scope, instID)
		if err != nil || prevDef1.IsSystemDefault {
			t.Fatalf("previous system default must be cleared atomically, got %+v err=%v", prevDef1, err)
		}
		if err := st.Channels().SetSystemDefaultChannelInstance(ctx, scope, "", now.Add(2*time.Second)); err != nil {
			t.Fatalf("SetSystemDefaultChannelInstance clear: %v", err)
		}
		if _, okDefNone, err := st.Channels().GetSystemDefaultChannelInstance(ctx, scope); err != nil || okDefNone {
			t.Fatalf("expected no system default after clear, ok=%v err=%v", okDefNone, err)
		}

		// A11: Isolated external colleague audit trail & chronological multi-turn context ordering.
		a1 := domain.ChannelExternalAudit{
			ID:               domain.NewID(),
			InstanceID:       inst2.ID,
			SourceChannel:    "feishu:sec-contract-2",
			ChatType:         "p2p",
			ChatID:           "oc_colleague_1",
			SenderExternalID: "ou_colleague_1",
			SenderDisplay:    "Colleague One",
			ContextTurns:     0,
			UserText:         "turn 1 question",
			FinalReply:       "turn 1 answer",
			Verdict:          domain.ExternalAuditPassed,
			CreatedAt:        now,
		}
		a2 := domain.ChannelExternalAudit{
			ID:               domain.NewID(),
			InstanceID:       inst2.ID,
			SourceChannel:    "feishu:sec-contract-2",
			ChatType:         "p2p",
			ChatID:           "oc_colleague_1",
			SenderExternalID: "ou_colleague_1",
			SenderDisplay:    "Colleague One",
			ContextTurns:     1,
			UserText:         "turn 2 probe",
			FinalReply:       "polite fallback",
			Verdict:          domain.ExternalAuditBlockedInput,
			InputReason:      "prompt_extraction",
			CreatedAt:        now.Add(time.Second),
		}
		if err := st.Channels().CreateExternalAudit(ctx, scope, a1); err != nil {
			t.Fatalf("CreateExternalAudit a1: %v", err)
		}
		if err := st.Channels().CreateExternalAudit(ctx, scope, a2); err != nil {
			t.Fatalf("CreateExternalAudit a2: %v", err)
		}
		listedAudits, err := st.Channels().ListExternalAudits(ctx, scope, inst2.ID, 10)
		if err != nil || len(listedAudits) != 2 || listedAudits[0].ID != a2.ID {
			t.Fatalf("ListExternalAudits newest-first mismatch: %+v err=%v", listedAudits, err)
		}
		ctxAudits, err := st.Channels().ListRecentExternalContext(ctx, scope, "feishu:sec-contract-2", "oc_colleague_1", "ou_colleague_1", 6)
		if err != nil || len(ctxAudits) != 2 || ctxAudits[0].ID != a1.ID || ctxAudits[1].ID != a2.ID {
			t.Fatalf("ListRecentExternalContext chronological order mismatch: %+v err=%v", ctxAudits, err)
		}

		secTurn, err := st.Threads().CreateTurn(ctx, scope, domain.Turn{
			ID:          domain.NewID(),
			ThreadID:    cardThreadID,
			Origin:      "channel",
			SenderTrust: domain.SenderTrustOwner,
			Audience:    domain.AudienceSharedGroup,
			UserText:    "group ping",
			CreatedAt:   now,
		})
		if err != nil || secTurn.SenderTrust != domain.SenderTrustOwner || secTurn.Audience != domain.AudienceSharedGroup {
			t.Fatalf("CreateTurn(trust+audience): %+v err=%v", secTurn, err)
		}
		secTurnRead, err := st.Threads().GetTurn(ctx, scope, secTurn.ID)
		if err != nil || secTurnRead.SenderTrust != domain.SenderTrustOwner || secTurnRead.Audience != domain.AudienceSharedGroup {
			t.Fatalf("GetTurn(trust+audience): %+v err=%v", secTurnRead, err)
		}
		secInbox, err := st.Threads().EnqueueThreadInbox(ctx, scope, domain.ThreadInboxItem{
			ThreadID:    cardThreadID,
			Origin:      "channel",
			SenderTrust: domain.SenderTrustOwner,
			Audience:    domain.AudienceSharedGroup,
			Prompt:      "queued group ping",
		})
		if err != nil || secInbox.SenderTrust != domain.SenderTrustOwner || secInbox.Audience != domain.AudienceSharedGroup {
			t.Fatalf("EnqueueThreadInbox(trust+audience): %+v err=%v", secInbox, err)
		}
		secMatterID := domain.NewID()
		if err := st.Matters().CreateMatter(ctx, scope, domain.Matter{
			ID:       secMatterID,
			SpaceID:  domain.SeedDefaultSpaceID,
			State:    domain.MatterStateActive,
			Title:    "group-derived-matter",
			Audience: domain.AudienceSharedGroup,
		}); err != nil {
			t.Fatalf("CreateMatter(audience): %v", err)
		}
		gotSecMatter, err := st.Matters().GetMatter(ctx, scope, secMatterID)
		if err != nil || gotSecMatter.Audience != domain.AudienceSharedGroup {
			t.Fatalf("GetMatter(audience): %+v err=%v", gotSecMatter, err)
		}
	})
}
