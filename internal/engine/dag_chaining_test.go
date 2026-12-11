package engine_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/sqlite"
)

func TestDAGStepGitCheckpointAndLocalityChaining(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := sqlite.Open(ctx, t.TempDir()+"/alex.db", obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	svc := engine.NewService(st, obs.NewMetrics())
	scope := domain.DefaultAuthScope()
	now := time.Now().UTC()

	// Register two identical online nodes; node-b has more free slots so without locality affinity
	// PickNode would prefer node-b, proving locality pinning works deterministically.
	for _, n := range []domain.Node{
		{
			ID: "node-a", TenantID: scope.TenantID, Name: "Node A", State: domain.NodeStateOnline,
			Labels: map[string]string{"tier": "coder"}, CapacitySlots: 4, ActiveSlots: 1, HarnessInstances: []string{"mock"}, CreatedAt: now, UpdatedAt: now,
		},
		{
			ID: "node-b", TenantID: scope.TenantID, Name: "Node B", State: domain.NodeStateOnline,
			CapacitySlots: 16, ActiveSlots: 0, HarnessInstances: []string{"mock"}, CreatedAt: now, UpdatedAt: now,
		},
	} {
		if err := st.Nodes().UpsertNode(ctx, scope, n); err != nil {
			t.Fatalf("UpsertNode(%s): %v", n.ID, err)
		}
	}

	matter, err := svc.CreateMatter(ctx, scope, engine.CreateMatterInput{
		Title: "3-step chained feature",
		Kind:  domain.MatterKindCoding,
	})
	if err != nil {
		t.Fatalf("CreateMatter: %v", err)
	}

	plan, err := svc.PlanSteps(ctx, scope, matter.ID, []engine.PlannedStepSpec{
		{
			Name:              "code",
			HarnessInstanceID: "mock",
			Prompt:            "implement feature",
			Selector:          domain.NodeSelector{Requires: map[string]string{"tier": "coder"}},
		},
		{
			Name:              "verify",
			HarnessInstanceID: "mock",
			Prompt:            "run tests and review diff",
			ReadOnly:          true,
			DependsOn:         []string{"code"},
		},
	})
	if err != nil {
		t.Fatalf("PlanSteps: %v", err)
	}
	if len(plan.DispatchedRuns) != 1 || plan.DispatchedRuns[0].NodeID != "node-a" {
		t.Fatalf("expected code step dispatched on node-a, got %+v", plan.DispatchedRuns)
	}

	codeRun := plan.DispatchedRuns[0]
	cpRef := "refs/alex/checkpoints/" + codeRun.ID + "/final"
	for _, tr := range [][2]domain.RunState{
		{domain.RunStateQueued, domain.RunStateDispatching},
		{domain.RunStateDispatching, domain.RunStateRunning},
		{domain.RunStateRunning, domain.RunStateSucceeded},
	} {
		if err := st.Runs().TransitionRunState(ctx, scope, codeRun.ID, tr[0], tr[1], domain.RunPatch{
			LastCheckpointRef: cpRef,
			Summary:           "Implemented feature X and added unit tests",
			UpdatedAt:         now.Add(time.Second),
		}); err != nil {
			t.Fatalf("TransitionRunState(%s->%s): %v", tr[0], tr[1], err)
		}
	}
	if err := st.Runs().TransitionStepState(ctx, scope, codeRun.StepID, domain.StepStateRunning, domain.StepStateSucceeded, now.Add(time.Second)); err != nil {
		t.Fatalf("TransitionStepState: %v", err)
	}
	codeRun, err = st.Runs().GetRun(ctx, scope, codeRun.ID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}

	svc.OnRunTerminal(ctx, scope, codeRun, []string{"internal/feature.go"})

	runs, err := st.Runs().ListRunsByMatter(ctx, scope, matter.ID)
	if err != nil {
		t.Fatalf("ListRunsByMatter: %v", err)
	}
	if len(runs) != 2 {
		t.Fatalf("expected 2 runs (code + auto-dispatched verify), got %d", len(runs))
	}
	verifyRun := runs[1]
	if verifyRun.NodeID != "node-a" {
		t.Fatalf("expected verify run pinned via locality to node-a, got %q", verifyRun.NodeID)
	}
	if verifyRun.BaseRef != cpRef {
		t.Fatalf("expected verify run BaseRef chained to %q, got %q", cpRef, verifyRun.BaseRef)
	}
	if !strings.Contains(verifyRun.Prompt, "Implemented feature X") || !strings.Contains(verifyRun.Prompt, cpRef) {
		t.Fatalf("expected upstream outcome summary and checkpoint ref injected into downstream prompt, got:\n%s", verifyRun.Prompt)
	}
}
