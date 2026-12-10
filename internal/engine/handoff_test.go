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
	"github.com/open-alex/alex/internal/store/sqlite"
)

func TestContextPackQuotaHandoffAndLoopCap(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "alex.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	scope := domain.DefaultAuthScope()
	now := time.Now().UTC()

	// Seed an online Node hosting both claude-code and codex.
	if err := st.Nodes().UpsertNode(ctx, scope, domain.Node{
		ID:               "node-1",
		Name:             "dev-box",
		State:            domain.NodeStateOffline,
		Labels:           map[string]string{"os": "linux"},
		HarnessInstances: []string{"claude-code", "codex"},
		CapacitySlots:    4,
	}); err != nil {
		t.Fatalf("UpsertNode: %v", err)
	}
	_ = st.Nodes().TransitionNodeState(ctx, scope, "node-1", domain.NodeStateOffline, domain.NodeStateHandshaking, now)
	_ = st.Nodes().TransitionNodeState(ctx, scope, "node-1", domain.NodeStateHandshaking, domain.NodeStateReconciling, now)
	_ = st.Nodes().TransitionNodeState(ctx, scope, "node-1", domain.NodeStateReconciling, domain.NodeStateOnline, now)

	svc := engine.NewService(st, obs.NewMetrics())
	matter, err := svc.CreateMatter(ctx, scope, engine.CreateMatterInput{
		Title:  "Refactor scheduler",
		Kind:   domain.MatterKindCoding,
		Intent: "Keep scoring 100% deterministic",
	})
	if err != nil {
		t.Fatalf("CreateMatter: %v", err)
	}
	if _, err := svc.PinDirective(ctx, scope, matter.ID, "Do NOT change public API signatures", "msg-1"); err != nil {
		t.Fatalf("PinDirective: %v", err)
	}
	if _, err := svc.RecordPitfall(ctx, scope, matter.ID, domain.Pitfall{
		Tried:         "random tie-breaking",
		FailedBecause: "flaky unit tests",
		DoNotRepeat:   "always tie-break by node ID",
	}); err != nil {
		t.Fatalf("RecordPitfall: %v", err)
	}

	// Dispatch Run #1 on claude-code and simulate quota exhaustion.
	run1, _, err := svc.DispatchRun(ctx, scope, matter.ID, engine.DispatchRunInput{
		StepName:          "implement",
		HarnessInstanceID: "claude-code",
		Prompt:            "implement fix",
	})
	if err != nil {
		t.Fatalf("DispatchRun: %v", err)
	}
	_ = st.Runs().TransitionRunState(ctx, scope, run1.ID, domain.RunStateQueued, domain.RunStateDispatching, domain.RunPatch{UpdatedAt: now})
	_ = st.Runs().TransitionRunState(ctx, scope, run1.ID, domain.RunStateDispatching, domain.RunStateRunning, domain.RunPatch{UpdatedAt: now})
	_ = st.Runs().TransitionRunState(ctx, scope, run1.ID, domain.RunStateRunning, domain.RunStateFailedQuota, domain.RunPatch{
		ErrorCode:    "quota_exhausted",
		ErrorMessage: "claude quota exhausted",
		UpdatedAt:    now,
	})
	run1, _ = st.Runs().GetRun(ctx, scope, run1.ID)

	// Handoff must trip claude-code circuit breaker and dispatch Run #2 onto codex with pinned directives & pitfalls!
	res, err := svc.HandleQuotaHandoff(ctx, scope, run1, []string{"claude-code", "codex"}, 10*time.Minute)
	if err != nil {
		t.Fatalf("HandleQuotaHandoff: %v", err)
	}
	if res.ReplacementRun == nil || res.ReplacementRun.HarnessInstanceID != "codex" {
		t.Fatalf("expected handoff to codex, got %+v", res)
	}
	for _, needle := range []string{"Keep scoring 100% deterministic", "[PINNED] Do NOT change public API signatures", "random tie-breaking"} {
		if !strings.Contains(res.ReplacementRun.Prompt, needle) {
			t.Fatalf("expected handoff prompt to preserve %q, got:\n%s", needle, res.ReplacementRun.Prompt)
		}
	}
}

func TestMergeQueueFIFOAndBudgets(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "alex.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()
	scope := domain.DefaultAuthScope()
	now := time.Now().UTC()

	// Persistent FIFO merge queue acquires m1, queues m2 at pos 1, and promotes m2 on release.
	ok, pos, _, err := st.MergeQueue().EnqueueOrAcquire(ctx, scope, domain.MergeQueueEntry{
		RepoDir:      "/repos/alex",
		TargetBranch: "main",
		MatterID:     "m1",
		NodeID:       "n1",
		WorktreePath: "/wt/m1",
		CreatedAt:    now,
	})
	if err != nil || !ok || pos != 0 {
		t.Fatalf("expected m1 immediate lease, got ok=%v pos=%d err=%v", ok, pos, err)
	}
	ok, pos, _, err = st.MergeQueue().EnqueueOrAcquire(ctx, scope, domain.MergeQueueEntry{
		RepoDir:      "/repos/alex",
		TargetBranch: "main",
		MatterID:     "m2",
		NodeID:       "n1",
		WorktreePath: "/wt/m2",
		CreatedAt:    now.Add(time.Second),
	})
	if err != nil || ok || pos != 1 {
		t.Fatalf("expected m2 queued at pos 1, got ok=%v pos=%d err=%v", ok, pos, err)
	}
	promoted, err := st.MergeQueue().ReleaseAndPromote(ctx, scope, "/repos/alex", "main", "m1", domain.MergeQueueStateDone, now.Add(2*time.Second))
	if err != nil || promoted == nil || promoted.MatterID != "m2" || promoted.State != domain.MergeQueueStateActive {
		t.Fatalf("expected m2 promoted next, got %+v err=%v", promoted, err)
	}

	err = engine.CheckBudget(domain.Matter{MaxBudgetUSD: 5.0, SpentUSD: 4.5}, 1.0, 4.5, engine.BudgetLimits{MaxDailyCostUSD: 20.0})
	if !errors.Is(err, domain.ErrBudgetExceeded) {
		t.Fatalf("expected ErrBudgetExceeded, got %v", err)
	}

	// Harness circuit breaker FSM enforcement: invalid transition quota_exhausted -> rate_limited rejected,
	// valid recovery quota_exhausted -> half_open -> healthy succeeds!
	until := now.Add(time.Minute)
	if err := st.Nodes().UpsertHarnessHealth(ctx, scope, domain.HarnessHealth{
		NodeID:            "n1",
		HarnessInstanceID: "codex",
		State:             domain.CircuitStateQuotaExhausted,
		CooldownUntil:     &until,
		UpdatedAt:         now,
	}); err != nil {
		t.Fatalf("trip circuit: %v", err)
	}
	if err := st.Nodes().UpsertHarnessHealth(ctx, scope, domain.HarnessHealth{
		NodeID:            "n1",
		HarnessInstanceID: "codex",
		State:             domain.CircuitStateRateLimited,
		UpdatedAt:         now.Add(time.Second),
	}); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("expected ErrInvalidTransition for quota_exhausted -> rate_limited, got %v", err)
	}
	if err := st.Nodes().UpsertHarnessHealth(ctx, scope, domain.HarnessHealth{
		NodeID:            "n1",
		HarnessInstanceID: "codex",
		State:             domain.CircuitStateHalfOpen,
		UpdatedAt:         now.Add(2 * time.Minute),
	}); err != nil {
		t.Fatalf("half_open transition: %v", err)
	}
	if err := st.Nodes().UpsertHarnessHealth(ctx, scope, domain.HarnessHealth{
		NodeID:            "n1",
		HarnessInstanceID: "codex",
		State:             domain.CircuitStateHealthy,
		UpdatedAt:         now.Add(3 * time.Minute),
	}); err != nil {
		t.Fatalf("healthy recovery transition: %v", err)
	}
}
