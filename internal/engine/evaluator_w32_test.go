package engine_test

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/sqlite"
)

func TestParseEvaluatorVerdict(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		text string
		want engine.EvaluatorVerdict
	}{
		{"explicit_pass", "Checked tests.\nVERDICT: PASS", engine.VerdictPass},
		{"markdown_bold_fail", "Found panic in handler.\n**VERDICT: FAIL** - nil pointer deref", engine.VerdictFail},
		{"last_verdict_wins", "Prompt asked for VERDICT: PASS or VERDICT: FAIL.\n\nFindings:\n- missing index\nVERDICT: FAIL - missing index", engine.VerdictFail},
		{"json_pass", `All good. {"verdict":"pass","reason":"tests green"}`, engine.VerdictPass},
		{"json_fail", `{"verdict":"fail","reason":"race detected"}`, engine.VerdictFail},
		{"missing_verdict_fails_closed", "Looks mostly okay, I checked some files.", engine.VerdictMissing},
		{"empty_output_fails_closed", "", engine.VerdictMissing},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, _ := engine.ParseEvaluatorVerdict(tc.text)
			if got != tc.want {
				t.Fatalf("ParseEvaluatorVerdict(%q) = %q, want %q", tc.text, got, tc.want)
			}
		})
	}
}

func TestEvaluatorStructuredVerdictBlocksUnverifiedPass(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "alex.db"), obs.NewMetrics())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	scope := domain.DefaultAuthScope()
	now := time.Now().UTC()
	if err := st.Nodes().UpsertNode(ctx, scope, domain.Node{
		ID: "n1", Name: "N1", State: domain.NodeStateOnline, CapacitySlots: 4,
		HarnessInstances: []string{"mock"}, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	svc := engine.NewService(st, obs.NewMetrics())
	defer svc.Close()

	runCase := func(t *testing.T, terminalState domain.RunState, errCode, summary string, wantState domain.MatterState, wantGate bool) {
		t.Helper()
		m, err := svc.CreateMatter(ctx, scope, engine.CreateMatterInput{
			Title:  "Eval case",
			Kind:   domain.MatterKindCoding,
			Intent: "Fix bug",
		})
		if err != nil {
			t.Fatal(err)
		}
		planRes, err := svc.PlanSteps(ctx, scope, m.ID, []engine.PlannedStepSpec{{
			Name: "implement", HarnessInstanceID: "mock", Prompt: "code",
		}})
		if err != nil || len(planRes.Steps) != 2 {
			t.Fatalf("PlanSteps: steps=%d err=%v", len(planRes.Steps), err)
		}
		// Finish implement step cleanly so evaluator_verify dispatches.
		r1 := planRes.DispatchedRuns[0]
		_ = st.Runs().TransitionRunState(ctx, scope, r1.ID, domain.RunStateQueued, domain.RunStateDispatching, domain.RunPatch{UpdatedAt: now})
		_ = st.Runs().TransitionRunState(ctx, scope, r1.ID, domain.RunStateDispatching, domain.RunStateRunning, domain.RunPatch{UpdatedAt: now})
		_ = st.Runs().TransitionRunState(ctx, scope, r1.ID, domain.RunStateRunning, domain.RunStateSucceeded, domain.RunPatch{Summary: "implemented", UpdatedAt: now})
		_ = st.Runs().TransitionStepState(ctx, scope, r1.StepID, domain.StepStateRunning, domain.StepStateSucceeded, now)
		r1, _ = st.Runs().GetRun(ctx, scope, r1.ID)
		svc.OnRunTerminal(ctx, scope, r1, []string{"main.go"})

		runs, err := st.Runs().ListRunsByMatter(ctx, scope, m.ID)
		if err != nil || len(runs) != 2 {
			t.Fatalf("expected evaluator run dispatched, got %d err=%v", len(runs), err)
		}
		evalRun := runs[1]
		_ = st.Runs().TransitionRunState(ctx, scope, evalRun.ID, domain.RunStateQueued, domain.RunStateDispatching, domain.RunPatch{UpdatedAt: now})
		_ = st.Runs().TransitionRunState(ctx, scope, evalRun.ID, domain.RunStateDispatching, domain.RunStateRunning, domain.RunPatch{UpdatedAt: now})
		_ = st.Runs().TransitionRunState(ctx, scope, evalRun.ID, domain.RunStateRunning, terminalState, domain.RunPatch{
			Summary:      summary,
			ErrorCode:    errCode,
			ErrorMessage: summary,
			UpdatedAt:    now,
		})
		stepTarget := domain.StepStateSucceeded
		if terminalState != domain.RunStateSucceeded {
			stepTarget = domain.StepStateFailed
		}
		_ = st.Runs().TransitionStepState(ctx, scope, evalRun.StepID, domain.StepStateRunning, stepTarget, now)
		evalRun, _ = st.Runs().GetRun(ctx, scope, evalRun.ID)
		svc.OnRunTerminal(ctx, scope, evalRun, nil)

		gotM, err := st.Matters().GetMatter(ctx, scope, m.ID)
		if err != nil {
			t.Fatal(err)
		}
		if gotM.State != wantState {
			t.Fatalf("summary=%q: matter state=%s, want %s", summary, gotM.State, wantState)
		}
		gates, _ := st.Gates().ListGatesByMatter(ctx, scope, m.ID)
		var evalGate domain.Gate
		for _, g := range gates {
			if strings.HasPrefix(g.IdempotencyKey, "evaluator:failed:") && g.State == domain.GateStateOpen {
				evalGate = g
			}
		}
		if (evalGate.ID != "") != wantGate {
			t.Fatalf("summary=%q: hasEvalGate=%v, want %v", summary, evalGate.ID != "", wantGate)
		}
		if wantGate {
			// Resolving evaluator gate with "retry" MUST reset failed Step -> ready and dispatch a fresh run!
			if _, err := svc.ResolveGate(ctx, scope, evalGate.ID, "retry", "rerun verify"); err != nil {
				t.Fatalf("ResolveGate(retry): %v", err)
			}
			runsAfter, err := st.Runs().ListRunsByMatter(ctx, scope, m.ID)
			if err != nil || len(runsAfter) != 3 {
				t.Fatalf("expected retry to dispatch 3rd run (new evaluator attempt), got %d err=%v", len(runsAfter), err)
			}
			gotStep, err := st.Runs().GetStep(ctx, scope, evalRun.StepID)
			if err != nil || gotStep.State != domain.StepStateRunning {
				t.Fatalf("expected evaluator step re-dispatched (running), got %s err=%v", gotStep.State, err)
			}
		}
	}

	t.Run("verdict_rejected_opens_gate_and_retry_redispatches", func(t *testing.T) {
		runCase(t, domain.RunStateFailedFatal, "evaluator_verdict_failed", "Tests broke.\nVERDICT: FAIL - race in worker", domain.MatterStateWaitingHuman, true)
	})
	t.Run("explicit_pass_advances_to_verifying", func(t *testing.T) {
		runCase(t, domain.RunStateSucceeded, "", "All checks green.\nVERDICT: PASS", domain.MatterStateVerifying, false)
	})
}

func TestFrontDeskContinuationPathsAutoAnchor(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "alex.db"), obs.NewMetrics())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	scope := domain.DefaultAuthScope()
	now := time.Now().UTC()
	if err := st.Nodes().UpsertNode(ctx, scope, domain.Node{
		ID: "n1", Name: "N1", State: domain.NodeStateOnline, CapacitySlots: 4,
		HarnessInstances: []string{"mock"}, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	svc := engine.NewService(st, obs.NewMetrics())
	defer svc.Close()

	_, _ = svc.CreateSpace(ctx, scope, engine.CreateSpaceInput{ID: domain.DefaultSpaceID, Name: "Default"})
	projRes, err := svc.CreateProject(ctx, scope, engine.CreateProjectInput{
		SpaceID: domain.DefaultSpaceID, Slug: "alex", Title: "Alex",
	})
	if err != nil {
		t.Fatal(err)
	}
	repoRes, err := svc.CreateRepository(ctx, scope, engine.CreateRepositoryInput{
		SpaceID:   domain.DefaultSpaceID,
		Name:      "open-alex/alex",
		Slug:      "alex",
		VCSType:   "git",
		RemoteURL: "https://github.com/open-alex/alex.git",
		ProjectID: projRes.Project.Project.ID,
		InitialBindings: []engine.RepoBindingSpec{{
			NodeID: "n1", MountMode: domain.RepoMountAttached, LocalPath: "/tmp/alex-anchor-test", AllowPending: true,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	b := repoRes.Repository.Bindings[0]
	b.VerifyStatus = domain.RepoVerifyOKRW
	if err := st.Repositories().UpsertRepoNodeBinding(ctx, scope, b); err != nil {
		t.Fatal(err)
	}

	mainTh, err := svc.EnsureMainThread(ctx, scope, domain.DefaultSpaceID)
	if err != nil {
		t.Fatal(err)
	}
	disambig := domain.FrontDeskDisambiguation{
		ID:             domain.NewID(),
		TenantID:       scope.TenantID,
		MainThreadID:   mainTh.ID,
		OriginalPrompt: "请在 open-alex/alex 仓库修复调度器问题",
		Options:        []domain.TriageDisambiguationOption{{ThreadID: "__new__", Label: "新开一个话题"}},
		Status:         domain.DisambiguationStatusOpen,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := st.Threads().CreateDisambiguation(ctx, scope, disambig); err != nil {
		t.Fatal(err)
	}
	res, err := svc.ResolveFrontDeskDisambiguation(ctx, scope, disambig.ID, "__new__")
	if err != nil || res.RoutedStream == nil {
		t.Fatalf("ResolveFrontDeskDisambiguation(__new__): res=%+v err=%v", res, err)
	}
	created, err := st.Threads().GetThread(ctx, scope, res.RoutedStream.ThreadID)
	if err != nil {
		t.Fatal(err)
	}
	if created.ProjectID != projRes.Project.Project.ID || len(created.RepoIDs) != 1 || created.RepoIDs[0] != repoRes.Repository.Repository.ID {
		t.Fatalf("expected auto-anchored project & repo on disambiguation __new__, got project=%q repos=%v", created.ProjectID, created.RepoIDs)
	}
}
