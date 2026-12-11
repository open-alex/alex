package engine_test

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/sqlite"
)

func seedOnlineNode(t *testing.T, st domain.Store, scope domain.AuthScope, nodeID string, harnesses []string) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	if err := st.Nodes().UpsertNode(ctx, scope, domain.Node{
		ID:               nodeID,
		Name:             nodeID,
		State:            domain.NodeStateOffline,
		HarnessInstances: harnesses,
		CapacitySlots:    4,
	}); err != nil {
		t.Fatalf("UpsertNode: %v", err)
	}
	for _, pair := range [][2]domain.NodeState{
		{domain.NodeStateOffline, domain.NodeStateHandshaking},
		{domain.NodeStateHandshaking, domain.NodeStateReconciling},
		{domain.NodeStateReconciling, domain.NodeStateOnline},
	} {
		if err := st.Nodes().TransitionNodeState(ctx, scope, nodeID, pair[0], pair[1], now); err != nil {
			t.Fatalf("TransitionNodeState(%s->%s): %v", pair[0], pair[1], err)
		}
	}
}

func TestPlanStepsCycleDetectionAndValidation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "alex.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() {
		if cErr := st.Close(); cErr != nil {
			t.Errorf("close store: %v", cErr)
		}
	}()

	scope := domain.DefaultAuthScope()
	svc := engine.NewService(st, obs.NewMetrics())
	matter, err := svc.CreateMatter(ctx, scope, engine.CreateMatterInput{Title: "Cycle test"})
	if err != nil {
		t.Fatalf("CreateMatter: %v", err)
	}

	cases := []struct {
		name  string
		specs []engine.PlannedStepSpec
	}{
		{
			name:  "empty_plan",
			specs: nil,
		},
		{
			name: "self_dependency",
			specs: []engine.PlannedStepSpec{
				{Name: "a", Prompt: "do a", DependsOn: []string{"a"}},
			},
		},
		{
			name: "three_node_cycle",
			specs: []engine.PlannedStepSpec{
				{Name: "a", Prompt: "do a", DependsOn: []string{"c"}},
				{Name: "b", Prompt: "do b", DependsOn: []string{"a"}},
				{Name: "c", Prompt: "do c", DependsOn: []string{"b"}},
			},
		},
		{
			name: "unknown_dependency",
			specs: []engine.PlannedStepSpec{
				{Name: "a", Prompt: "do a", DependsOn: []string{"nonexistent"}},
			},
		},
		{
			name: "duplicate_step_name",
			specs: []engine.PlannedStepSpec{
				{Name: "dup", Prompt: "first"},
				{Name: "dup", Prompt: "second"},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, planErr := svc.PlanSteps(ctx, scope, matter.ID, tc.specs); !errors.Is(planErr, domain.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput for %s, got %v", tc.name, planErr)
			}
		})
	}
}

func TestPlanStepsAutoAdvanceSkipAndFailureCascade(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "alex.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() {
		if cErr := st.Close(); cErr != nil {
			t.Errorf("close store: %v", cErr)
		}
	}()

	scope := domain.DefaultAuthScope()
	seedOnlineNode(t, st, scope, "dag-node", []string{"mock"})
	svc := engine.NewService(st, obs.NewMetrics())

	matter, err := svc.CreateMatter(ctx, scope, engine.CreateMatterInput{
		Title:  "Multi-step feature",
		Intent: "Build and verify payment parser",
	})
	if err != nil {
		t.Fatalf("CreateMatter: %v", err)
	}

	// Plan diamond DAG: design -> {implement, optional_docs} -> verify.
	res, err := svc.PlanSteps(ctx, scope, matter.ID, []engine.PlannedStepSpec{
		{Name: "design", HarnessInstanceID: "mock", Prompt: "Draft parser interface"},
		{Name: "implement", HarnessInstanceID: "mock", Prompt: "Write parser code", DependsOn: []string{"design"}},
		{Name: "optional_docs", HarnessInstanceID: "mock", Prompt: "Write extra docs", DependsOn: []string{"design"}},
		{Name: "verify", HarnessInstanceID: "mock", Prompt: "Run parser test suite", DependsOn: []string{"implement", "optional_docs"}},
	})
	if err != nil {
		t.Fatalf("PlanSteps: %v", err)
	}
	if len(res.Steps) != 4 {
		t.Fatalf("expected 4 steps, got %d", len(res.Steps))
	}
	if len(res.DispatchedRuns) != 1 {
		t.Fatalf("expected only root step dispatched initially, got %d", len(res.DispatchedRuns))
	}

	// Skip optional_docs while still pending; verify it becomes skipped without dispatching.
	var docsStepID, verifyStepID string
	for _, stp := range res.Steps {
		if stp.Name == "optional_docs" {
			docsStepID = stp.ID
		}
		if stp.Name == "verify" {
			verifyStepID = stp.ID
		}
	}
	skipped, err := svc.SkipStep(ctx, scope, docsStepID)
	if err != nil || skipped.State != domain.StepStateSkipped {
		t.Fatalf("SkipStep failed: step=%+v err=%v", skipped, err)
	}

	// Complete design run with changedFiles -> implement should auto-dispatch (optional_docs already skipped).
	now := time.Now().UTC()
	runDesign := res.DispatchedRuns[0]
	for _, tr := range [][2]domain.RunState{
		{domain.RunStateQueued, domain.RunStateDispatching},
		{domain.RunStateDispatching, domain.RunStateRunning},
		{domain.RunStateRunning, domain.RunStateSucceeded},
	} {
		if err := st.Runs().TransitionRunState(ctx, scope, runDesign.ID, tr[0], tr[1], domain.RunPatch{
			Summary:   "Designed parser API",
			UpdatedAt: now,
		}); err != nil {
			t.Fatalf("transition design run: %v", err)
		}
	}
	if err := st.Runs().TransitionStepState(ctx, scope, runDesign.StepID, domain.StepStateRunning, domain.StepStateSucceeded, now); err != nil {
		t.Fatalf("transition design step: %v", err)
	}
	runDesign, err = st.Runs().GetRun(ctx, scope, runDesign.ID)
	if err != nil {
		t.Fatalf("GetRun design: %v", err)
	}
	svc.OnRunTerminal(ctx, scope, runDesign, []string{"internal/parser/spec.go"})

	// Check ContextPack.Progress got deterministic facts from design step.
	updatedMatter, err := st.Matters().GetMatter(ctx, scope, matter.ID)
	if err != nil {
		t.Fatalf("GetMatter: %v", err)
	}
	if !slices.Contains(updatedMatter.ContextPack.Progress.ChangedFiles, "internal/parser/spec.go") {
		t.Fatalf("expected changed_files recorded, got %+v", updatedMatter.ContextPack.Progress)
	}
	if len(updatedMatter.ContextPack.Progress.Completed) != 1 {
		t.Fatalf("expected 1 completed progress entry, got %+v", updatedMatter.ContextPack.Progress.Completed)
	}

	runs, err := st.Runs().ListRunsByMatter(ctx, scope, matter.ID)
	if err != nil {
		t.Fatalf("ListRunsByMatter: %v", err)
	}
	if len(runs) != 2 {
		t.Fatalf("expected implement auto-dispatched (2 total runs), got %d", len(runs))
	}

	// Complete implement run -> verify should auto-dispatch because optional_docs was skipped!
	runImpl := runs[1]
	for _, tr := range [][2]domain.RunState{
		{domain.RunStateQueued, domain.RunStateDispatching},
		{domain.RunStateDispatching, domain.RunStateRunning},
		{domain.RunStateRunning, domain.RunStateSucceeded},
	} {
		if err := st.Runs().TransitionRunState(ctx, scope, runImpl.ID, tr[0], tr[1], domain.RunPatch{
			Summary:   "Implemented parser",
			UpdatedAt: now,
		}); err != nil {
			t.Fatalf("transition impl run: %v", err)
		}
	}
	if err := st.Runs().TransitionStepState(ctx, scope, runImpl.StepID, domain.StepStateRunning, domain.StepStateSucceeded, now); err != nil {
		t.Fatalf("transition impl step: %v", err)
	}
	runImpl, err = st.Runs().GetRun(ctx, scope, runImpl.ID)
	if err != nil {
		t.Fatalf("GetRun impl: %v", err)
	}
	svc.OnRunTerminal(ctx, scope, runImpl, []string{"internal/parser/parser.go"})

	runs, err = st.Runs().ListRunsByMatter(ctx, scope, matter.ID)
	if err != nil {
		t.Fatalf("ListRunsByMatter after impl: %v", err)
	}
	if len(runs) != 3 || runs[2].StepID != verifyStepID {
		t.Fatalf("expected verify step auto-dispatched as 3rd run, got %+v", runs)
	}

	// Complete verify run -> Matter should automatically move active -> verifying.
	runVerify := runs[2]
	for _, tr := range [][2]domain.RunState{
		{domain.RunStateQueued, domain.RunStateDispatching},
		{domain.RunStateDispatching, domain.RunStateRunning},
		{domain.RunStateRunning, domain.RunStateSucceeded},
	} {
		if err := st.Runs().TransitionRunState(ctx, scope, runVerify.ID, tr[0], tr[1], domain.RunPatch{
			Summary:   "All parser tests passed",
			UpdatedAt: now,
		}); err != nil {
			t.Fatalf("transition verify run: %v", err)
		}
	}
	if err := st.Runs().TransitionStepState(ctx, scope, runVerify.StepID, domain.StepStateRunning, domain.StepStateSucceeded, now); err != nil {
		t.Fatalf("transition verify step: %v", err)
	}
	runVerify, err = st.Runs().GetRun(ctx, scope, runVerify.ID)
	if err != nil {
		t.Fatalf("GetRun verify: %v", err)
	}
	svc.OnRunTerminal(ctx, scope, runVerify, nil)

	finalMatter, err := st.Matters().GetMatter(ctx, scope, matter.ID)
	if err != nil {
		t.Fatalf("GetMatter final: %v", err)
	}
	if finalMatter.State != domain.MatterStateVerifying {
		t.Fatalf("expected matter state=verifying after all DAG steps completed, got %s", finalMatter.State)
	}

	// Also verify upstream failure cascades pending -> canceled on a separate Matter.
	failMatter, err := svc.CreateMatter(ctx, scope, engine.CreateMatterInput{Title: "Failure cascade"})
	if err != nil {
		t.Fatalf("CreateMatter failMatter: %v", err)
	}
	fRes, err := svc.PlanSteps(ctx, scope, failMatter.ID, []engine.PlannedStepSpec{
		{Name: "step1", HarnessInstanceID: "mock", Prompt: "fail me"},
		{Name: "step2", HarnessInstanceID: "mock", Prompt: "downstream", DependsOn: []string{"step1"}},
	})
	if err != nil {
		t.Fatalf("PlanSteps failMatter: %v", err)
	}
	fRun := fRes.DispatchedRuns[0]
	for _, tr := range [][2]domain.RunState{
		{domain.RunStateQueued, domain.RunStateDispatching},
		{domain.RunStateDispatching, domain.RunStateRunning},
		{domain.RunStateRunning, domain.RunStateFailedFatal},
	} {
		if err := st.Runs().TransitionRunState(ctx, scope, fRun.ID, tr[0], tr[1], domain.RunPatch{
			ErrorCode: "boom",
			UpdatedAt: now,
		}); err != nil {
			t.Fatalf("transition failed run: %v", err)
		}
	}
	if err := st.Runs().TransitionStepState(ctx, scope, fRun.StepID, domain.StepStateRunning, domain.StepStateFailed, now); err != nil {
		t.Fatalf("transition step1 failed: %v", err)
	}
	fRun, err = st.Runs().GetRun(ctx, scope, fRun.ID)
	if err != nil {
		t.Fatalf("GetRun fRun: %v", err)
	}
	svc.OnRunTerminal(ctx, scope, fRun, nil)

	fSteps, err := st.Runs().ListStepsByMatter(ctx, scope, failMatter.ID)
	if err != nil {
		t.Fatalf("ListStepsByMatter failMatter: %v", err)
	}
	for _, stp := range fSteps {
		if stp.Name == "step2" && stp.State != domain.StepStateCanceled {
			t.Fatalf("expected downstream step2 canceled after step1 failed, got %s", stp.State)
		}
	}
}

func TestIngestEventDedupFoldingAndDesignConfirmPublishHTML(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "alex.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() {
		if cErr := st.Close(); cErr != nil {
			t.Errorf("close store: %v", cErr)
		}
	}()

	scope := domain.DefaultAuthScope()
	svc := engine.NewService(st, obs.NewMetrics())

	var publishedTitle, publishedBody string
	svc.SetHTMLPublisher(func(_ context.Context, title, markdownBody string) (string, error) {
		publishedTitle = title
		publishedBody = markdownBody
		return "/p/design-doc-1", nil
	})

	// 1. Alert storm dedup_key folding.
	ev1, folded1, err := svc.IngestEvent(ctx, scope, domain.Event{
		Source:   "prometheus",
		Kind:     "alert.cpu_high",
		DedupKey: "node-prod-1:cpu",
		Summary:  "CPU > 95% on node-prod-1",
	})
	if err != nil {
		t.Fatalf("IngestEvent 1: %v", err)
	}
	if folded1 || ev1.MatterID == "" {
		t.Fatalf("expected first alert to open incident matter (folded=%v matter=%s)", folded1, ev1.MatterID)
	}
	ev2, folded2, err := svc.IngestEvent(ctx, scope, domain.Event{
		Source:   "prometheus",
		Kind:     "alert.cpu_high",
		DedupKey: "node-prod-1:cpu",
		Summary:  "CPU still > 95% on node-prod-1",
	})
	if err != nil {
		t.Fatalf("IngestEvent 2: %v", err)
	}
	if !folded2 || ev2.MatterID != ev1.MatterID {
		t.Fatalf("expected second alert folded into same matter %s, got folded=%v matter=%s", ev1.MatterID, folded2, ev2.MatterID)
	}
	matters, err := st.Matters().ListMatters(ctx, scope, domain.MatterFilter{Limit: 20})
	if err != nil || len(matters) != 1 {
		t.Fatalf("expected exactly 1 incident matter after dedup folding, got %d err=%v", len(matters), err)
	}

	// 2. Design Confirm gate publish_html real action.
	dm, err := svc.CreateMatter(ctx, scope, engine.CreateMatterInput{
		Title:  "Architecture RFC",
		Kind:   domain.MatterKindDesign,
		Intent: "Design lean DAG orchestrator",
	})
	if err != nil {
		t.Fatalf("CreateMatter design: %v", err)
	}
	gate, err := svc.RequestDesignConfirm(ctx, scope, dm.ID, "DAG RFC v1", "Use dominikbraun/graph on single DB source of truth.")
	if err != nil {
		t.Fatalf("RequestDesignConfirm: %v", err)
	}
	if _, err := svc.ResolveGate(ctx, scope, gate.ID, "publish_html", "Looks good"); err != nil {
		t.Fatalf("ResolveGate publish_html: %v", err)
	}
	if publishedTitle != "Architecture RFC" || !strings.Contains(publishedBody, "dominikbraun/graph") {
		t.Fatalf("unexpected published HTML inputs: title=%q body=%q", publishedTitle, publishedBody)
	}
	dmAfter, err := st.Matters().GetMatter(ctx, scope, dm.ID)
	if err != nil {
		t.Fatalf("GetMatter after publish: %v", err)
	}
	if !slices.Contains(dmAfter.ContextPack.Progress.Artifacts, "/p/design-doc-1") {
		t.Fatalf("expected /p/design-doc-1 in ContextPack.Progress.Artifacts, got %+v", dmAfter.ContextPack.Progress.Artifacts)
	}
}

func TestResumeMatterPlanRecoversCanceledAndFailedSteps(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "alex.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() {
		if cErr := st.Close(); cErr != nil {
			t.Errorf("close store: %v", cErr)
		}
	}()

	scope := domain.DefaultAuthScope()
	now := time.Now().UTC()
	seedOnlineNode(t, st, scope, "node-resume", []string{"mock"})

	svc := engine.NewService(st, obs.NewMetrics())
	matter, err := svc.CreateMatter(ctx, scope, engine.CreateMatterInput{Title: "Resume Interrupted Plan"})
	if err != nil {
		t.Fatalf("CreateMatter: %v", err)
	}

	planRes, err := svc.PlanSteps(ctx, scope, matter.ID, []engine.PlannedStepSpec{
		{Name: "scan", HarnessInstanceID: "mock", Prompt: "step 1"},
		{Name: "probe", HarnessInstanceID: "mock", Prompt: "step 2", DependsOn: []string{"scan"}},
		{Name: "verify", HarnessInstanceID: "mock", Prompt: "step 3", DependsOn: []string{"probe"}},
	})
	if err != nil {
		t.Fatalf("PlanSteps: %v", err)
	}
	if len(planRes.DispatchedRuns) != 1 {
		t.Fatalf("expected 1 dispatched run, got %d", len(planRes.DispatchedRuns))
	}

	// Complete step 1 cleanly -> auto-dispatches step 2.
	run1 := planRes.DispatchedRuns[0]
	for _, tr := range [][2]domain.RunState{
		{domain.RunStateQueued, domain.RunStateDispatching},
		{domain.RunStateDispatching, domain.RunStateRunning},
		{domain.RunStateRunning, domain.RunStateSucceeded},
	} {
		if err := st.Runs().TransitionRunState(ctx, scope, run1.ID, tr[0], tr[1], domain.RunPatch{
			Summary:   "scan done",
			UpdatedAt: now,
		}); err != nil {
			t.Fatalf("transition run1: %v", err)
		}
	}
	if err := st.Runs().TransitionStepState(ctx, scope, run1.StepID, domain.StepStateRunning, domain.StepStateSucceeded, now); err != nil {
		t.Fatalf("transition step1 succeeded: %v", err)
	}
	run1, err = st.Runs().GetRun(ctx, scope, run1.ID)
	if err != nil {
		t.Fatalf("GetRun run1: %v", err)
	}
	svc.OnRunTerminal(ctx, scope, run1, nil)

	runsAfter1, err := st.Runs().ListRunsByMatter(ctx, scope, matter.ID)
	if err != nil || len(runsAfter1) != 2 {
		t.Fatalf("expected 2 runs after step1 succeeded, got %d err=%v", len(runsAfter1), err)
	}
	run2 := runsAfter1[1]

	// Cancel step 2 (simulating node restart) -> cascades cancel to step 3 and updates thread status_line.
	for _, tr := range [][2]domain.RunState{
		{domain.RunStateQueued, domain.RunStateDispatching},
		{domain.RunStateDispatching, domain.RunStateRunning},
		{domain.RunStateRunning, domain.RunStateCancelling},
		{domain.RunStateCancelling, domain.RunStateCanceled},
	} {
		if err := st.Runs().TransitionRunState(ctx, scope, run2.ID, tr[0], tr[1], domain.RunPatch{
			Summary:   "harness canceled",
			UpdatedAt: now,
		}); err != nil {
			t.Fatalf("transition run2 canceled: %v", err)
		}
	}
	if err := st.Runs().TransitionStepState(ctx, scope, run2.StepID, domain.StepStateRunning, domain.StepStateCanceled, now); err != nil {
		t.Fatalf("transition step2 canceled: %v", err)
	}
	run2, err = st.Runs().GetRun(ctx, scope, run2.ID)
	if err != nil {
		t.Fatalf("GetRun run2: %v", err)
	}
	svc.OnRunTerminal(ctx, scope, run2, nil)

	stepsAfterCancel, err := st.Runs().ListStepsByMatter(ctx, scope, matter.ID)
	if err != nil {
		t.Fatalf("ListStepsByMatter: %v", err)
	}
	stateByName := make(map[string]domain.StepState, len(stepsAfterCancel))
	for _, s := range stepsAfterCancel {
		stateByName[s.Name] = s.State
	}
	if stateByName["scan"] != domain.StepStateSucceeded || stateByName["probe"] != domain.StepStateCanceled || stateByName["verify"] != domain.StepStateCanceled {
		t.Fatalf("unexpected step states after cancel: %+v", stateByName)
	}
	if matter.ThreadID != "" {
		th, tErr := st.Threads().GetThread(ctx, scope, matter.ThreadID)
		if tErr != nil {
			t.Fatalf("GetThread after cancel: %v", tErr)
		}
		if !strings.Contains(th.StatusLine, "已中断") {
			t.Fatalf("expected thread status_line to reflect halted plan, got %q", th.StatusLine)
		}
	}

	// ResumeMatterPlan must preserve scan=succeeded, reset probe+verify, and immediately dispatch probe.
	resumed, err := svc.ResumeMatterPlan(ctx, scope, matter.ID)
	if err != nil {
		t.Fatalf("ResumeMatterPlan: %v", err)
	}
	if len(resumed.DispatchedRuns) != 1 {
		t.Fatalf("expected 1 dispatched run on resume (probe), got %d", len(resumed.DispatchedRuns))
	}
	resumedByName := make(map[string]domain.StepState, len(resumed.Steps))
	for _, s := range resumed.Steps {
		resumedByName[s.Name] = s.State
	}
	if resumedByName["scan"] != domain.StepStateSucceeded || resumedByName["probe"] != domain.StepStateRunning || resumedByName["verify"] != domain.StepStatePending {
		t.Fatalf("unexpected step states after resume: %+v", resumedByName)
	}

	// Hard invariant: outcome_unknown run blocks ResumeMatterPlan with ErrConflict.
	run3 := resumed.DispatchedRuns[0]
	for _, tr := range [][2]domain.RunState{
		{domain.RunStateQueued, domain.RunStateDispatching},
		{domain.RunStateDispatching, domain.RunStateRunning},
		{domain.RunStateRunning, domain.RunStateOutcomeUnknown},
	} {
		if err := st.Runs().TransitionRunState(ctx, scope, run3.ID, tr[0], tr[1], domain.RunPatch{UpdatedAt: now}); err != nil {
			t.Fatalf("transition run3 outcome_unknown: %v", err)
		}
	}
	if _, err := svc.ResumeMatterPlan(ctx, scope, matter.ID); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected ErrConflict when matter has outcome_unknown run, got %v", err)
	}
}
