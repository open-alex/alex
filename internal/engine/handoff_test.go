package engine_test

import (
	"context"
	"encoding/json"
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

func TestTurnQuotaHandoffUsesConfiguredRoleCandidatesAndFailsClosed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "alex.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	scope := domain.DefaultAuthScope()
	now := time.Now().UTC()

	// Seed an online worker hosting agy, claude-code (with an unconfigured local default model), and codex.
	if err := st.Nodes().UpsertNode(ctx, scope, domain.Node{
		ID:               "worker-1",
		Name:             "Worker 1",
		State:            domain.NodeStateOnline,
		CapacitySlots:    4,
		HarnessInstances: []string{"agy", "claude-code", "codex"},
		HarnessDescriptors: []domain.HarnessDescriptor{
			{ID: "agy", Kind: "agy", AvailableModels: []string{"gemini-2.5-pro-xhigh"}, ModelsProbed: true},
			{ID: "claude-code", Kind: "claude-code", DefaultModel: "local/unconfigured-default", AvailableModels: []string{"local/unconfigured-default", "claude-opus-4-6"}, ModelsProbed: true},
			{ID: "codex", Kind: "codex", DefaultModel: "gpt-5.4", AvailableModels: []string{"gpt-5.4"}, ModelsProbed: true},
		},
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("UpsertNode: %v", err)
	}
	// Replace migration stubs with one concrete Dispatch Role (agy -> claude-opus-4-6, excluding codex).
	for _, oldID := range []string{"general-multimodal", "deep-coding", "strict-review"} {
		_ = st.Capabilities().DeleteCapabilityProfile(ctx, scope, oldID)
	}
	if err := st.Capabilities().CreateCapabilityProfile(ctx, scope, domain.CapabilityProfile{
		ID:                "role-coding",
		Name:              "Daily Coding",
		HarnessInstanceID: "agy",
		Model:             "gemini-2.5-pro-xhigh",
		Tier:              "workhorse",
		CostTier:          "medium",
		SpeedTier:         "medium",
		IsDefault:         true,
		Enabled:           true,
		Priority:          10,
		Candidates: []domain.CapabilityCandidate{
			{HarnessInstanceID: "agy", Model: "gemini-2.5-pro-xhigh"},
			{HarnessInstanceID: "claude-code", Model: "claude-opus-4-6", ReasoningEffort: "xhigh"},
		},
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("CreateCapabilityProfile: %v", err)
	}

	svc := engine.NewService(st, obs.NewMetrics())
	defer svc.Close()

	th, err := svc.CreateThread(ctx, scope, engine.CreateThreadInput{
		SpaceID: domain.DefaultSpaceID,
		Title:   "Test quota handoff",
	})
	if err != nil {
		t.Fatalf("CreateThread: %v", err)
	}
	sendRes, err := svc.SendThreadTurn(ctx, scope, th.ID, engine.SendThreadTurnInput{
		Prompt: "Implement feature",
	})
	if err != nil || sendRes.Run == nil {
		t.Fatalf("SendThreadTurn: res=%+v err=%v", sendRes, err)
	}
	run1 := *sendRes.Run
	if run1.HarnessInstanceID != "agy" || run1.Model != "gemini-2.5-pro-xhigh" {
		t.Fatalf("expected Run #1 on agy/gemini-2.5-pro-xhigh, got %s/%s", run1.HarnessInstanceID, run1.Model)
	}

	// Simulate Run #1 failing with quota exhaustion.
	_ = st.Runs().TransitionRunState(ctx, scope, run1.ID, domain.RunStateQueued, domain.RunStateDispatching, domain.RunPatch{UpdatedAt: now})
	_ = st.Runs().TransitionRunState(ctx, scope, run1.ID, domain.RunStateDispatching, domain.RunStateRunning, domain.RunPatch{UpdatedAt: now})
	if err := st.Runs().TransitionRunState(ctx, scope, run1.ID, domain.RunStateRunning, domain.RunStateFailedQuota, domain.RunPatch{
		ErrorCode:    "quota_exhausted",
		ErrorMessage: "agy quota exhausted",
		UpdatedAt:    now.Add(time.Second),
	}); err != nil {
		t.Fatalf("TransitionRunState(run1): %v", err)
	}
	run1, _ = st.Runs().GetRun(ctx, scope, run1.ID)
	svc.OnRunTerminal(ctx, scope, run1, nil)

	runs, err := st.Runs().ListRunsByThread(ctx, scope, th.ID)
	if err != nil || len(runs) != 2 {
		t.Fatalf("expected 2 runs after quota handoff, got %d (err=%v)", len(runs), err)
	}
	run2 := runs[1]
	if run2.HarnessInstanceID != "claude-code" || run2.Model != "claude-opus-4-6" || run2.ReasoningEffort != "xhigh" {
		t.Fatalf("expected Run #2 to hand off to claude-code/claude-opus-4-6 (xhigh), got %s/%s (%s)",
			run2.HarnessInstanceID, run2.Model, run2.ReasoningEffort)
	}
	// Verify Outbox DispatchStartRunPayload also carries Model + ReasoningEffort (never empty/node default).
	tasks, err := st.Outbox().LeaseDueOutbox(ctx, now.Add(time.Minute), time.Minute, 10)
	if err != nil {
		t.Fatalf("LeaseDueOutbox: %v", err)
	}
	foundRun2Payload := false
	for _, tk := range tasks {
		if tk.IdempotencyKey != "start_run:"+run2.ID {
			continue
		}
		var p engine.DispatchStartRunPayload
		if uErr := json.Unmarshal(tk.PayloadJSON, &p); uErr != nil {
			t.Fatalf("unmarshal payload: %v", uErr)
		}
		if p.Model != "claude-opus-4-6" || p.ReasoningEffort != "xhigh" {
			t.Fatalf("expected outbox payload model=claude-opus-4-6 effort=xhigh, got model=%q effort=%q", p.Model, p.ReasoningEffort)
		}
		foundRun2Payload = true
	}
	if !foundRun2Payload {
		t.Fatalf("did not find outbox task for run2 %s", run2.ID)
	}

	// Simulate Run #2 also failing with quota exhaustion: MUST fail closed (no Run #3 on unconfigured codex).
	_ = st.Runs().TransitionRunState(ctx, scope, run2.ID, domain.RunStateQueued, domain.RunStateDispatching, domain.RunPatch{UpdatedAt: now})
	_ = st.Runs().TransitionRunState(ctx, scope, run2.ID, domain.RunStateDispatching, domain.RunStateRunning, domain.RunPatch{UpdatedAt: now})
	if err := st.Runs().TransitionRunState(ctx, scope, run2.ID, domain.RunStateRunning, domain.RunStateFailedQuota, domain.RunPatch{
		ErrorCode:    "quota_exhausted",
		ErrorMessage: "claude quota exhausted",
		UpdatedAt:    now.Add(2 * time.Second),
	}); err != nil {
		t.Fatalf("TransitionRunState(run2): %v", err)
	}
	run2, _ = st.Runs().GetRun(ctx, scope, run2.ID)
	svc.OnRunTerminal(ctx, scope, run2, nil)
	runsAfter, err := st.Runs().ListRunsByThread(ctx, scope, th.ID)
	if err != nil || len(runsAfter) != 2 {
		t.Fatalf("expected fail-closed (still 2 runs, never unconfigured codex), got %d runs: %+v", len(runsAfter), runsAfter)
	}
}

func TestStickyThreadBreaksWhenPreviousModelRemovedFromRoles(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "alex.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	scope := domain.DefaultAuthScope()
	now := time.Now().UTC()
	if err := st.Nodes().UpsertNode(ctx, scope, domain.Node{
		ID:               "worker-1",
		Name:             "Worker 1",
		State:            domain.NodeStateOnline,
		CapacitySlots:    4,
		HarnessInstances: []string{"claude-code"},
		HarnessDescriptors: []domain.HarnessDescriptor{
			{ID: "claude-code", Kind: "claude-code", DefaultModel: "local/unconfigured-default", AvailableModels: []string{"local/unconfigured-default", "claude-opus-4-6"}, ModelsProbed: true},
		},
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("UpsertNode: %v", err)
	}
	for _, oldID := range []string{"general-multimodal", "deep-coding", "strict-review"} {
		_ = st.Capabilities().DeleteCapabilityProfile(ctx, scope, oldID)
	}
	if err := st.Capabilities().CreateCapabilityProfile(ctx, scope, domain.CapabilityProfile{
		ID:                "role-coding",
		Name:              "Daily Coding",
		HarnessInstanceID: "claude-code",
		Model:             "claude-opus-4-6",
		ReasoningEffort:   "xhigh",
		Tier:              "workhorse",
		CostTier:          "medium",
		SpeedTier:         "medium",
		IsDefault:         true,
		Enabled:           true,
		Priority:          10,
		Candidates: []domain.CapabilityCandidate{
			{HarnessInstanceID: "claude-code", Model: "claude-opus-4-6", ReasoningEffort: "xhigh"},
		},
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("CreateCapabilityProfile: %v", err)
	}

	svc := engine.NewService(st, obs.NewMetrics())
	defer svc.Close()

	th, err := svc.CreateThread(ctx, scope, engine.CreateThreadInput{
		SpaceID: domain.DefaultSpaceID,
		Title:   "Sticky break test",
	})
	if err != nil {
		t.Fatalf("CreateThread: %v", err)
	}
	// Seed an older succeeded turn that ran an unconfigured/legacy model on this thread.
	oldTurnID := domain.NewID()
	oldRunID := domain.NewID()
	if _, err := st.Threads().CreateTurn(ctx, scope, domain.Turn{
		ID:          oldTurnID,
		TenantID:    scope.TenantID,
		ThreadID:    th.ID,
		UserText:    "old prompt",
		ActiveRunID: oldRunID,
		Status:      domain.TurnStatusSucceeded,
		CreatedAt:   now.Add(-time.Minute),
		UpdatedAt:   now.Add(-time.Minute),
	}); err != nil {
		t.Fatalf("CreateTurn: %v", err)
	}
	if err := st.Runs().CreateRun(ctx, scope, domain.Run{
		ID:                oldRunID,
		TenantID:          scope.TenantID,
		ThreadID:          th.ID,
		TurnID:            oldTurnID,
		NodeID:            "worker-1",
		HarnessInstanceID: "claude-code",
		Model:             "local/unconfigured-default",
		State:             domain.RunStateSucceeded,
		Prompt:            "old prompt",
		CreatedAt:         now.Add(-time.Minute),
		UpdatedAt:         now.Add(-time.Minute),
	}); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	// Follow-up turn without override must drop the removed model and pick claude-opus-4-6 from role-coding.
	res, err := svc.SendThreadTurn(ctx, scope, th.ID, engine.SendThreadTurnInput{Prompt: "follow-up"})
	if err != nil || res.Run == nil {
		t.Fatalf("SendThreadTurn: res=%+v err=%v", res, err)
	}
	if res.Run.Model != "claude-opus-4-6" || res.Run.ReasoningEffort != "xhigh" {
		t.Fatalf("expected sticky override to break and pick claude-opus-4-6 (xhigh), got %q (%q)", res.Run.Model, res.Run.ReasoningEffort)
	}
}

func TestStepQuotaHandoffUsesScheduleJointAndPropagatesModel(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "alex.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	scope := domain.DefaultAuthScope()
	now := time.Now().UTC()
	if err := st.Nodes().UpsertNode(ctx, scope, domain.Node{
		ID:               "worker-1",
		Name:             "Worker 1",
		State:            domain.NodeStateOnline,
		CapacitySlots:    4,
		HarnessInstances: []string{"agy", "claude-code"},
		HarnessDescriptors: []domain.HarnessDescriptor{
			{ID: "agy", Kind: "agy", AvailableModels: []string{"gemini-2.5-pro-xhigh"}, ModelsProbed: true},
			{ID: "claude-code", Kind: "claude-code", DefaultModel: "local/unconfigured-default", AvailableModels: []string{"local/unconfigured-default", "claude-opus-4-6"}, ModelsProbed: true},
		},
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("UpsertNode: %v", err)
	}
	for _, oldID := range []string{"general-multimodal", "deep-coding", "strict-review"} {
		_ = st.Capabilities().DeleteCapabilityProfile(ctx, scope, oldID)
	}
	if err := st.Capabilities().CreateCapabilityProfile(ctx, scope, domain.CapabilityProfile{
		ID:                "role-coding",
		Name:              "Daily Coding",
		HarnessInstanceID: "agy",
		Model:             "gemini-2.5-pro-xhigh",
		Tier:              "workhorse",
		CostTier:          "medium",
		SpeedTier:         "medium",
		IsDefault:         true,
		Enabled:           true,
		Priority:          10,
		Candidates: []domain.CapabilityCandidate{
			{HarnessInstanceID: "agy", Model: "gemini-2.5-pro-xhigh"},
			{HarnessInstanceID: "claude-code", Model: "claude-opus-4-6", ReasoningEffort: "xhigh"},
		},
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("CreateCapabilityProfile: %v", err)
	}

	svc := engine.NewService(st, obs.NewMetrics())
	defer svc.Close()

	matter, err := svc.CreateMatter(ctx, scope, engine.CreateMatterInput{
		Title:  "DAG quota handoff",
		Kind:   domain.MatterKindCoding,
		Intent: "Ship fix safely",
	})
	if err != nil {
		t.Fatalf("CreateMatter: %v", err)
	}
	planRes, err := svc.PlanSteps(ctx, scope, matter.ID, []engine.PlannedStepSpec{{
		Name:         "implement",
		CapabilityID: "role-coding",
		Prompt:       "implement patch",
	}})
	if err != nil || len(planRes.DispatchedRuns) != 1 {
		t.Fatalf("PlanSteps: res=%+v err=%v", planRes, err)
	}
	run1 := planRes.DispatchedRuns[0]
	if run1.HarnessInstanceID != "agy" || run1.Model != "gemini-2.5-pro-xhigh" {
		t.Fatalf("expected step run1 on agy/gemini-2.5-pro-xhigh, got %s/%s", run1.HarnessInstanceID, run1.Model)
	}
	_ = st.Runs().TransitionRunState(ctx, scope, run1.ID, domain.RunStateQueued, domain.RunStateDispatching, domain.RunPatch{UpdatedAt: now})
	_ = st.Runs().TransitionRunState(ctx, scope, run1.ID, domain.RunStateDispatching, domain.RunStateRunning, domain.RunPatch{UpdatedAt: now})
	_ = st.Runs().TransitionRunState(ctx, scope, run1.ID, domain.RunStateRunning, domain.RunStateFailedQuota, domain.RunPatch{
		ErrorCode:    "quota_exhausted",
		ErrorMessage: "agy quota exhausted",
		UpdatedAt:    now,
	})
	run1, _ = st.Runs().GetRun(ctx, scope, run1.ID)

	res, err := svc.HandleQuotaHandoff(ctx, scope, run1, []string{"claude-code"}, 10*time.Minute)
	if err != nil || res.ReplacementRun == nil {
		t.Fatalf("HandleQuotaHandoff: res=%+v err=%v", res, err)
	}
	if res.ReplacementRun.HarnessInstanceID != "claude-code" || res.ReplacementRun.Model != "claude-opus-4-6" || res.ReplacementRun.ReasoningEffort != "xhigh" {
		t.Fatalf("expected step handoff to claude-code/claude-opus-4-6 (xhigh), got %s/%s (%s)",
			res.ReplacementRun.HarnessInstanceID, res.ReplacementRun.Model, res.ReplacementRun.ReasoningEffort)
	}
}

func TestOnRunTerminalAutoDismissesStaleWatchdogGateAndResumesMatter(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "alex.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	scope := domain.DefaultAuthScope()
	now := time.Now().UTC()
	if err := st.Nodes().UpsertNode(ctx, scope, domain.Node{
		ID:               "worker-1",
		Name:             "Worker 1",
		State:            domain.NodeStateOnline,
		CapacitySlots:    4,
		HarnessInstances: []string{"mock"},
		UpdatedAt:        now,
	}); err != nil {
		t.Fatalf("UpsertNode: %v", err)
	}

	svc := engine.NewService(st, obs.NewMetrics())
	defer svc.Close()

	matter, err := svc.CreateMatter(ctx, scope, engine.CreateMatterInput{
		Title:  "Deep profile",
		Kind:   domain.MatterKindCoding,
		Intent: "Profile repository",
	})
	if err != nil {
		t.Fatalf("CreateMatter: %v", err)
	}
	planRes, err := svc.PlanSteps(ctx, scope, matter.ID, []engine.PlannedStepSpec{{
		Name:              "profile",
		HarnessInstanceID: "mock",
		Prompt:            "inspect repo",
	}})
	if err != nil || len(planRes.DispatchedRuns) != 1 {
		t.Fatalf("PlanSteps: res=%+v err=%v", planRes, err)
	}
	run := planRes.DispatchedRuns[0]
	staleAt := now.Add(-20 * time.Minute)
	_ = st.Runs().TransitionRunState(ctx, scope, run.ID, domain.RunStateQueued, domain.RunStateDispatching, domain.RunPatch{UpdatedAt: staleAt})
	_ = st.Runs().TransitionRunState(ctx, scope, run.ID, domain.RunStateDispatching, domain.RunStateRunning, domain.RunPatch{UpdatedAt: staleAt})
	run, _ = st.Runs().GetRun(ctx, scope, run.ID)

	// Open a soft stall Watchdog gate while the run is active; Matter moves to waiting_human.
	gate, err := svc.OpenStallGate(ctx, scope, run, 20*time.Minute, 15*time.Minute)
	if err != nil {
		t.Fatalf("OpenStallGate: %v", err)
	}
	mMid, _ := st.Matters().GetMatter(ctx, scope, matter.ID)
	if mMid.State != domain.MatterStateWaitingHuman {
		t.Fatalf("expected waiting_human after watchdog gate, got %s", mMid.State)
	}

	// Run succeeds and OnRunTerminal fires: stale Watchdog gate must auto-cancel and Matter advance out of waiting_human.
	_ = st.Runs().TransitionRunState(ctx, scope, run.ID, domain.RunStateRunning, domain.RunStateSucceeded, domain.RunPatch{UpdatedAt: now.Add(time.Second)})
	_ = st.Runs().TransitionStepState(ctx, scope, run.StepID, domain.StepStateRunning, domain.StepStateSucceeded, now.Add(time.Second))
	run, _ = st.Runs().GetRun(ctx, scope, run.ID)
	svc.OnRunTerminal(ctx, scope, run, nil)

	gotGate, err := st.Gates().GetGate(ctx, scope, gate.ID)
	if err != nil || gotGate.State != domain.GateStateCanceled {
		t.Fatalf("expected watchdog gate auto-canceled on terminal run, got %+v err=%v", gotGate, err)
	}
	mAfter, _ := st.Matters().GetMatter(ctx, scope, matter.ID)
	if mAfter.State == domain.MatterStateWaitingHuman {
		t.Fatalf("expected Matter to advance out of waiting_human once watchdog gate dismissed, still waiting_human")
	}
}
