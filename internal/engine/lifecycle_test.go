package engine_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/sqlite"
)

func TestMatterCompletionCancelContextPackAndCircuitRecovery(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "alex.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	scope := domain.DefaultAuthScope()
	now := time.Now().UTC()

	// Seed an online node with codex harness.
	if err := st.Nodes().UpsertNode(ctx, scope, domain.Node{
		ID:               "n1",
		Name:             "Workstation",
		State:            domain.NodeStateOffline,
		HarnessInstances: []string{"codex"},
		CapacitySlots:    4,
	}); err != nil {
		t.Fatalf("UpsertNode: %v", err)
	}
	for _, pair := range [][2]domain.NodeState{
		{domain.NodeStateOffline, domain.NodeStateHandshaking},
		{domain.NodeStateHandshaking, domain.NodeStateReconciling},
		{domain.NodeStateReconciling, domain.NodeStateOnline},
	} {
		if err := st.Nodes().TransitionNodeState(ctx, scope, "n1", pair[0], pair[1], now); err != nil {
			t.Fatalf("node %s->%s: %v", pair[0], pair[1], err)
		}
	}

	eng := engine.NewService(st, obs.NewMetrics())

	// 1. Create Matter, update full ContextPack, verify BuildRunPrompt includes AC & NonGoals.
	m, err := eng.CreateMatter(ctx, scope, engine.CreateMatterInput{
		Title: "Ship auth scopes",
		Kind:  domain.MatterKindCoding,
		Mode:  domain.MatterModeAuto,
	})
	if err != nil {
		t.Fatalf("CreateMatter: %v", err)
	}
	intent := "Enforce strict bearer token scopes across all APIs"
	ac := []string{"mcp:external_safe returns 403 on /api/v1/*", "logout revokes cookie server-side"}
	ng := []string{"Do not change proto wire format"}
	pack, err := eng.UpdateMatterContextPack(ctx, scope, m.ID, engine.ContextPackPatch{
		Intent:             &intent,
		AcceptanceCriteria: &ac,
		NonGoals:           &ng,
	})
	if err != nil {
		t.Fatalf("UpdateMatterContextPack: %v", err)
	}
	built := engine.BuildRunPrompt(pack, "Implement middleware")
	for _, needle := range []string{intent, ac[0], ng[0]} {
		if !strings.Contains(built, needle) {
			t.Fatalf("expected BuildRunPrompt to include %q, got:\n%s", needle, built)
		}
	}

	// 2. Harness circuit recovery: quota_exhausted (cooldown elapsed) -> DispatchRun moves to half_open ->
	// OnRunTerminal(Succeeded) recovers to healthy!
	past := now.Add(-time.Minute)
	if err := st.Nodes().UpsertHarnessHealth(ctx, scope, domain.HarnessHealth{
		NodeID:            "n1",
		HarnessInstanceID: "codex",
		State:             domain.CircuitStateQuotaExhausted,
		CooldownUntil:     &past,
		LastReason:        "429 quota exhausted",
		UpdatedAt:         now.Add(-2 * time.Minute),
	}); err != nil {
		t.Fatalf("seed expired circuit: %v", err)
	}
	run, _, err := eng.DispatchRun(ctx, scope, m.ID, engine.DispatchRunInput{
		StepName:          "implement",
		HarnessInstanceID: "codex",
		Prompt:            "Implement middleware",
	})
	if err != nil {
		t.Fatalf("DispatchRun probe: %v", err)
	}
	hh, err := st.Nodes().ListHarnessHealth(ctx, scope)
	if err != nil || len(hh) != 1 || hh[0].State != domain.CircuitStateHalfOpen {
		t.Fatalf("expected circuit state=half_open during probe, got %+v err=%v", hh, err)
	}

	// Simulate run succeeding -> circuit recovers to healthy AND matter enters verifying.
	for _, pair := range [][2]domain.RunState{
		{domain.RunStateQueued, domain.RunStateDispatching},
		{domain.RunStateDispatching, domain.RunStateRunning},
		{domain.RunStateRunning, domain.RunStateSucceeded},
	} {
		if err := st.Runs().TransitionRunState(ctx, scope, run.ID, pair[0], pair[1], domain.RunPatch{UpdatedAt: time.Now().UTC()}); err != nil {
			t.Fatalf("run %s->%s: %v", pair[0], pair[1], err)
		}
	}
	if err := st.Runs().TransitionStepState(ctx, scope, run.StepID, domain.StepStateRunning, domain.StepStateSucceeded, time.Now().UTC()); err != nil {
		t.Fatalf("step succeeded: %v", err)
	}
	gotRun, _ := st.Runs().GetRun(ctx, scope, run.ID)
	eng.OnRunTerminal(ctx, scope, gotRun, []string{"internal/server/http.go"})

	hh, err = st.Nodes().ListHarnessHealth(ctx, scope)
	if err != nil || len(hh) != 1 || hh[0].State != domain.CircuitStateHealthy {
		t.Fatalf("expected circuit recovered to healthy after probe success, got %+v err=%v", hh, err)
	}

	// 3. CompleteMatter transitions verifying -> done!
	doneMatter, err := eng.CompleteMatter(ctx, scope, m.ID, "All tests green and reviewed")
	if err != nil {
		t.Fatalf("CompleteMatter: %v", err)
	}
	if doneMatter.State != domain.MatterStateDone {
		t.Fatalf("expected matter state=done, got %s", doneMatter.State)
	}

	// 4. CancelMatter transitions active matter + open gates + pending steps -> canceled!
	m2, err := eng.CreateMatter(ctx, scope, engine.CreateMatterInput{
		Title: "Cancelable task",
		Kind:  domain.MatterKindDesign,
		Mode:  domain.MatterModeDesign,
	})
	if err != nil {
		t.Fatalf("CreateMatter m2: %v", err)
	}
	g, err := eng.RequestDesignConfirm(ctx, scope, m2.ID, "Draft RFC", "Summary")
	if err != nil {
		t.Fatalf("RequestDesignConfirm: %v", err)
	}
	canceled, err := eng.CancelMatter(ctx, scope, m2.ID, "no longer needed")
	if err != nil {
		t.Fatalf("CancelMatter: %v", err)
	}
	if canceled.State != domain.MatterStateCanceled {
		t.Fatalf("expected canceled matter, got %s", canceled.State)
	}
	gotGate, err := st.Gates().GetGate(ctx, scope, g.ID)
	if err != nil || gotGate.State != domain.GateStateCanceled {
		t.Fatalf("expected open gate canceled with matter, got %+v err=%v", gotGate, err)
	}
}
