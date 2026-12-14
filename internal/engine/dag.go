package engine

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dominikbraun/graph"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
)

// PlannedStepSpec defines one node in a Matter's Step DAG.
type PlannedStepSpec struct {
	Name              string
	HarnessInstanceID string
	CapabilityID      string
	PreferTags        []string
	PreferredNodeID   string
	Model             string
	ReasoningEffort   string
	Prompt            string
	Workdir           string
	RepoDir           string
	RepoIDs           []string
	RepoAccessMode    domain.RepoAccessMode
	BaseRef           string
	ReadOnly          bool
	DependsOn         []string // References other step names in the same plan or existing Step IDs.
	FallbackHarnesses []string
	Selector          domain.NodeSelector
}

// PlanStepsResult reports the topologically ordered persisted Steps and any root Runs dispatched immediately.
type PlanStepsResult struct {
	Steps          []domain.Step
	DispatchedRuns []domain.Run
}

// PlanSteps validates an acyclic Step DAG using dominikbraun/graph, persists all Steps atomically
// as a single source of truth on the Matter, and immediately advances root Steps whose dependencies are satisfied.
func (s *Service) PlanSteps(ctx context.Context, scope domain.AuthScope, matterID string, specs []PlannedStepSpec) (PlanStepsResult, error) {
	if len(specs) == 0 {
		return PlanStepsResult{}, fmt.Errorf("at least one step required: %w", domain.ErrInvalidInput)
	}
	matter, err := s.store.Matters().GetMatter(ctx, scope, matterID)
	if err != nil {
		return PlanStepsResult{}, fmt.Errorf("engine.plan_steps.get_matter: %w", err)
	}
	if isTopicPlan(matter) {
		return PlanStepsResult{}, domain.ErrAwaitingApproval
	}
	if matter.State == domain.MatterStateDone || matter.State == domain.MatterStateCanceled {
		return PlanStepsResult{}, fmt.Errorf("matter %s is %s; reopen before planning steps: %w", matter.ID, matter.State, domain.ErrInvalidTransition)
	}
	existingSteps, err := s.store.Runs().ListStepsByMatter(ctx, scope, matterID)
	if err != nil {
		return PlanStepsResult{}, fmt.Errorf("engine.plan_steps.list_existing: %w", err)
	}

	// Inherit Matter's companion Thread repositories so agent-proposed Step plans never lose repo mounts.
	var matterRepoIDs []string
	defaultStepHarness := ""
	if matter.ThreadID != "" {
		if mThread, tErr := s.store.Threads().GetThread(ctx, scope, matter.ThreadID); tErr == nil {
			matterRepoIDs = dedupNonEmpty(mThread.RepoIDs)
		}
	}
	if defaultStepHarness == "" {
		for _, fb := range s.defaultFallbacks {
			if fb != "" && fb != "mock" {
				defaultStepHarness = fb
				break
			}
		}
	}
	if defaultStepHarness == "" {
		defaultStepHarness = "mock"
	}

	// Generator-Evaluator guardrail: for high-risk Matters (coding/incident or repo-mutating plans),
	// deterministically append a terminal read-only independent verification Step unless one already exists.
	var autoEvaluatorAttached bool
	if shouldAttachReadOnlyEvaluator(matter, existingSteps, specs) {
		specs = appendReadOnlyEvaluatorStep(matter, specs, s.defaultFallbacks)
		autoEvaluatorAttached = true
	}

	// Build name -> ID map (existing steps + newly planned steps) and validate DAG via dominikbraun/graph.
	existingByID := make(map[string]domain.Step, len(existingSteps))
	existingByName := make(map[string]string, len(existingSteps))
	for _, st := range existingSteps {
		existingByID[st.ID] = st
		existingByName[st.Name] = st.ID
	}

	specByID := make(map[string]PlannedStepSpec, len(specs))
	newIDByName := make(map[string]string, len(specs))
	for _, sp := range specs {
		name := strings.TrimSpace(sp.Name)
		if name == "" || strings.TrimSpace(sp.Prompt) == "" {
			return PlanStepsResult{}, fmt.Errorf("step name and prompt required: %w", domain.ErrInvalidInput)
		}
		if err := domain.ValidateModelName(sp.Model); err != nil {
			return PlanStepsResult{}, fmt.Errorf("step %q invalid model: %w", name, err)
		}
		if err := domain.ValidateReasoningEffort(sp.ReasoningEffort); err != nil {
			return PlanStepsResult{}, fmt.Errorf("step %q invalid reasoning_effort: %w", name, err)
		}
		if _, dup := newIDByName[name]; dup {
			return PlanStepsResult{}, fmt.Errorf("duplicate step name %q in plan: %w", name, domain.ErrInvalidInput)
		}
		id := domain.NewID()
		newIDByName[name] = id
		sp.Name = name
		if sp.HarnessInstanceID == "" && strings.TrimSpace(sp.CapabilityID) == "" && len(sp.PreferTags) == 0 {
			sp.HarnessInstanceID = defaultStepHarness
		}
		if len(sp.RepoIDs) == 0 && len(matterRepoIDs) > 0 {
			sp.RepoIDs = append([]string(nil), matterRepoIDs...)
		}
		specByID[id] = sp
	}

	dag := graph.New(graph.StringHash, graph.Directed(), graph.PreventCycles())
	for id := range existingByID {
		if err := dag.AddVertex(id); err != nil && !errors.Is(err, graph.ErrVertexAlreadyExists) {
			return PlanStepsResult{}, err
		}
	}
	for id := range specByID {
		if err := dag.AddVertex(id); err != nil {
			return PlanStepsResult{}, err
		}
	}
	for id, st := range existingByID {
		for _, dep := range st.DependsOn {
			if err := dag.AddEdge(dep, id); err != nil && !errors.Is(err, graph.ErrEdgeAlreadyExists) {
				return PlanStepsResult{}, fmt.Errorf("engine.plan_steps.existing_edge: %w", err)
			}
		}
	}

	resolvedDeps := make(map[string][]string, len(specs))
	for id, sp := range specByID {
		deps := make([]string, 0, len(sp.DependsOn))
		for _, rawDep := range sp.DependsOn {
			depKey := strings.TrimSpace(rawDep)
			if depKey == "" {
				continue
			}
			var depID string
			switch {
			case newIDByName[depKey] != "":
				depID = newIDByName[depKey]
			case existingByID[depKey].ID != "":
				depID = depKey
			case existingByName[depKey] != "":
				depID = existingByName[depKey]
			default:
				return PlanStepsResult{}, fmt.Errorf("step %q depends on unknown step %q: %w", sp.Name, depKey, domain.ErrInvalidInput)
			}
			if depID == id {
				return PlanStepsResult{}, fmt.Errorf("step %q cannot depend on itself: %w", sp.Name, domain.ErrInvalidInput)
			}
			if err := dag.AddEdge(depID, id); err != nil {
				if errors.Is(err, graph.ErrEdgeCreatesCycle) {
					return PlanStepsResult{}, fmt.Errorf("step DAG contains cycle at %q -> %q: %w", depKey, sp.Name, domain.ErrInvalidInput)
				}
				return PlanStepsResult{}, fmt.Errorf("engine.plan_steps.edge: %w", err)
			}
			if !slices.Contains(deps, depID) {
				deps = append(deps, depID)
			}
		}
		resolvedDeps[id] = deps
	}

	order, err := graph.TopologicalSort(dag)
	if err != nil {
		return PlanStepsResult{}, fmt.Errorf("engine.plan_steps.topo_sort: %w", err)
	}

	now := s.now()
	created := make([]domain.Step, 0, len(specs))
	for _, id := range order {
		sp, isNew := specByID[id]
		if !isNew {
			continue
		}
		fallbacks := sp.FallbackHarnesses
		if fallbacks == nil && sp.HarnessInstanceID != "mock" {
			fallbacks = s.defaultFallbacksExcluding(sp.HarnessInstanceID)
		}
		created = append(created, domain.Step{
			ID:                id,
			TenantID:          scope.TenantID,
			MatterID:          matter.ID,
			Name:              sp.Name,
			State:             domain.StepStatePending,
			CapabilityProfile: sp.HarnessInstanceID,
			CapabilityID:      strings.TrimSpace(sp.CapabilityID),
			PreferTags:        domain.NormalizeCapabilityTags(sp.PreferTags),
			PreferredNodeID:   strings.TrimSpace(sp.PreferredNodeID),
			Model:             sp.Model,
			ReasoningEffort:   sp.ReasoningEffort,
			Prompt:            sp.Prompt,
			Workdir:           sp.Workdir,
			RepoDir:           sp.RepoDir,
			RepoIDs:           dedupNonEmpty(sp.RepoIDs),
			RepoAccessMode:    sp.RepoAccessMode,
			BaseRef:           sp.BaseRef,
			ReadOnly:          sp.ReadOnly,
			FallbackHarnesses: fallbacks,
			NodeSelector:      sp.Selector,
			DependsOn:         resolvedDeps[id],
			MaxHandoffs:       2,
			MaxAutoFixRounds:  2,
			CreatedAt:         now,
			UpdatedAt:         now,
		})
	}

	err = s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		switch matter.State {
		case domain.MatterStateIntake, domain.MatterStateWaitingHuman, domain.MatterStateVerifying:
			if err := tx.Matters().TransitionMatterState(ctx, scope, matter.ID, matter.State, domain.MatterStateActive, now); err != nil {
				return err
			}
		case domain.MatterStateActive, domain.MatterStateWaitingExternal, domain.MatterStateDone, domain.MatterStateCanceled:
		}
		for _, st := range created {
			if err := tx.Runs().CreateStep(ctx, scope, st); err != nil {
				return err
			}
		}
		if autoEvaluatorAttached {
			if err := tx.Events().AppendEvent(ctx, scope, domain.Event{
				SpaceID:    matter.SpaceID,
				Visibility: domain.VisibilityPrivate,
				Source:     "dag",
				Identity:   domain.IdentitySystem,
				Kind:       "decision.dag.evaluator_attached",
				ThreadID:   matter.ThreadID,
				MatterID:   matter.ID,
				TraceID:    obs.GetCorrelation(ctx).TraceID,
				Summary:    "Attached terminal read-only evaluator_verify Step for high-risk Matter",
				OccurredAt: now,
			}); err != nil {
				return err
			}
		}
		return tx.Events().AppendEvent(ctx, scope, domain.Event{
			SpaceID:    matter.SpaceID,
			Visibility: domain.VisibilitySpace,
			Source:     "dag",
			Identity:   domain.IdentityOwner,
			Kind:       "matter.plan_created",
			MatterID:   matter.ID,
			TraceID:    obs.GetCorrelation(ctx).TraceID,
			Summary:    fmt.Sprintf("Planned %d DAG step(s) for matter %q", len(created), matter.Title),
			OccurredAt: now,
		})
	})
	if err != nil {
		return PlanStepsResult{}, fmt.Errorf("engine.plan_steps.tx: %w", err)
	}

	dispatched, advErr := s.AdvanceMatterDAG(ctx, scope, matterID)
	if advErr != nil {
		obs.Logger(ctx).Warn("initial DAG advance partial or deferred", "matter_id", matterID, "err", advErr)
	}
	latestSteps, listErr := s.store.Runs().ListStepsByMatter(ctx, scope, matterID)
	if listErr != nil {
		return PlanStepsResult{Steps: created, DispatchedRuns: dispatched}, nil
	}
	return PlanStepsResult{Steps: latestSteps, DispatchedRuns: dispatched}, nil
}

// ResumeMatterPlan resets all interrupted (failed or canceled) Steps on matterID back to pending
// in a single atomic transaction while preserving already succeeded/skipped Steps, then invokes
// AdvanceMatterDAG so root or unblocked Steps dispatch immediately.
func (s *Service) ResumeMatterPlan(ctx context.Context, scope domain.AuthScope, matterID string) (PlanStepsResult, error) {
	matter, err := s.store.Matters().GetMatter(ctx, scope, matterID)
	if err != nil {
		return PlanStepsResult{}, fmt.Errorf("engine.resume_plan.get_matter: %w", err)
	}
	if matter.State == domain.MatterStateDone || matter.State == domain.MatterStateCanceled {
		return PlanStepsResult{}, fmt.Errorf("matter %s is %s; reopen before resuming plan: %w", matter.ID, matter.State, domain.ErrInvalidTransition)
	}
	if isTopicPlan(matter) {
		return PlanStepsResult{}, domain.ErrAwaitingApproval
	}
	steps, err := s.store.Runs().ListStepsByMatter(ctx, scope, matterID)
	if err != nil {
		return PlanStepsResult{}, fmt.Errorf("engine.resume_plan.list_steps: %w", err)
	}
	if len(steps) == 0 {
		return PlanStepsResult{}, fmt.Errorf("matter %s has no planned steps to resume: %w", matter.ID, domain.ErrInvalidInput)
	}
	runs, err := s.store.Runs().ListRunsByMatter(ctx, scope, matterID)
	if err != nil {
		return PlanStepsResult{}, fmt.Errorf("engine.resume_plan.list_runs: %w", err)
	}
	activeStepIDs := make(map[string]bool)
	for _, r := range runs {
		if r.State == domain.RunStateOutcomeUnknown {
			return PlanStepsResult{}, fmt.Errorf("matter %s has run %s in outcome_unknown pending node journal reconciliation: %w", matter.ID, r.ID, domain.ErrConflict)
		}
		if r.StepID != "" && domain.IsActiveRunState(r.State) {
			activeStepIDs[r.StepID] = true
		}
	}

	toReset := make([]domain.Step, 0, len(steps))
	for _, st := range steps {
		if st.State != domain.StepStateFailed && st.State != domain.StepStateCanceled {
			continue
		}
		if activeStepIDs[st.ID] {
			return PlanStepsResult{}, fmt.Errorf("step %s (%s) still has an active run: %w", st.ID, st.Name, domain.ErrConflict)
		}
		toReset = append(toReset, st)
	}
	if len(toReset) == 0 {
		return PlanStepsResult{}, fmt.Errorf("matter %s has no failed or canceled steps to resume: %w", matter.ID, domain.ErrInvalidInput)
	}

	now := s.now()
	err = s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		switch matter.State {
		case domain.MatterStateIntake, domain.MatterStateWaitingHuman, domain.MatterStateWaitingExternal, domain.MatterStateVerifying:
			if tErr := tx.Matters().TransitionMatterState(ctx, scope, matter.ID, matter.State, domain.MatterStateActive, now); tErr != nil {
				return tErr
			}
		case domain.MatterStateActive, domain.MatterStateDone, domain.MatterStateCanceled:
		}
		for _, st := range toReset {
			if tErr := tx.Runs().TransitionStepState(ctx, scope, st.ID, st.State, domain.StepStatePending, now); tErr != nil {
				return tErr
			}
		}
		if matter.ThreadID != "" {
			if uErr := tx.Threads().UpdateThreadStatusLine(ctx, scope, matter.ThreadID, "已恢复推进计划，正在重新调度…", now); uErr != nil {
				return uErr
			}
		}
		return tx.Events().AppendEvent(ctx, scope, domain.Event{
			SpaceID:    matter.SpaceID,
			Visibility: domain.VisibilitySpace,
			Source:     "dag",
			Identity:   domain.IdentityOwner,
			Kind:       "matter.plan_resumed",
			ThreadID:   matter.ThreadID,
			MatterID:   matter.ID,
			TraceID:    obs.GetCorrelation(ctx).TraceID,
			Summary:    fmt.Sprintf("Resumed %d interrupted DAG step(s) for matter %q", len(toReset), matter.Title),
			OccurredAt: now,
		})
	})
	if err != nil {
		return PlanStepsResult{}, fmt.Errorf("engine.resume_plan.tx: %w", err)
	}

	dispatched, advErr := s.AdvanceMatterDAG(ctx, scope, matterID)
	if advErr != nil {
		obs.Logger(ctx).Warn("resume DAG advance partial or deferred", "matter_id", matterID, "err", advErr)
	}
	latestSteps, listErr := s.store.Runs().ListStepsByMatter(ctx, scope, matterID)
	if listErr != nil {
		return PlanStepsResult{Steps: steps, DispatchedRuns: dispatched}, nil
	}
	return PlanStepsResult{Steps: latestSteps, DispatchedRuns: dispatched}, nil
}

// SkipStep transitions a non-terminal Step to skipped and immediately advances any unblocked downstream Steps.
func (s *Service) SkipStep(ctx context.Context, scope domain.AuthScope, stepID string) (domain.Step, error) {
	st, err := s.store.Runs().GetStep(ctx, scope, stepID)
	if err != nil {
		return domain.Step{}, fmt.Errorf("engine.skip_step(%s): %w", stepID, err)
	}
	now := s.now()
	if err := s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		if err := tx.Runs().TransitionStepState(ctx, scope, st.ID, st.State, domain.StepStateSkipped, now); err != nil {
			return err
		}
		return tx.Events().AppendEvent(ctx, scope, domain.Event{
			SpaceID:    domain.DefaultSpaceID,
			Visibility: domain.VisibilityPrivate,
			Source:     "dag",
			Identity:   domain.IdentityOwner,
			Kind:       "step.skipped",
			MatterID:   st.MatterID,
			StepID:     st.ID,
			TraceID:    obs.GetCorrelation(ctx).TraceID,
			Summary:    fmt.Sprintf("Skipped step %q", st.Name),
			OccurredAt: now,
		})
	}); err != nil {
		return domain.Step{}, fmt.Errorf("engine.skip_step.tx(%s): %w", stepID, err)
	}
	if _, advErr := s.AdvanceMatterDAG(ctx, scope, st.MatterID); advErr != nil {
		obs.Logger(ctx).Warn("advance DAG after skip failed", "matter_id", st.MatterID, "err", advErr)
	}
	return s.store.Runs().GetStep(ctx, scope, stepID)
}

// AdvanceMatterDAG evaluates all Steps on matterID using dominikbraun/graph, cancels Steps
// whose upstream failed/canceled, and dispatches every pending Step whose dependencies are
// satisfied (succeeded or skipped). When all Steps complete cleanly, Matter transitions to verifying.
func (s *Service) AdvanceMatterDAG(ctx context.Context, scope domain.AuthScope, matterID string) ([]domain.Run, error) {
	matter, err := s.store.Matters().GetMatter(ctx, scope, matterID)
	if err != nil {
		return nil, err
	}
	if matter.State == domain.MatterStateDone || matter.State == domain.MatterStateCanceled {
		return nil, nil
	}
	if isTopicPlan(matter) {
		return nil, domain.ErrAwaitingApproval
	}
	steps, err := s.store.Runs().ListStepsByMatter(ctx, scope, matterID)
	if err != nil || len(steps) == 0 {
		return nil, err
	}

	byID := make(map[string]domain.Step, len(steps))
	dag := graph.New(graph.StringHash, graph.Directed(), graph.PreventCycles())
	for _, st := range steps {
		byID[st.ID] = st
		if addErr := dag.AddVertex(st.ID); addErr != nil && !errors.Is(addErr, graph.ErrVertexAlreadyExists) {
			return nil, addErr
		}
	}
	for _, st := range steps {
		for _, depID := range st.DependsOn {
			if _, ok := byID[depID]; ok {
				if edgeErr := dag.AddEdge(depID, st.ID); edgeErr != nil && !errors.Is(edgeErr, graph.ErrEdgeAlreadyExists) {
					return nil, edgeErr
				}
			}
		}
	}

	preds, err := dag.PredecessorMap()
	if err != nil {
		return nil, err
	}
	order, err := graph.TopologicalSort(dag)
	if err != nil {
		return nil, err
	}

	now := s.now()
	var (
		dispatched      []domain.Run
		dispatchedNames []string
		firstErr        error
	)
	for _, id := range order {
		st := byID[id]
		if st.State != domain.StepStatePending && st.State != domain.StepStateReady {
			continue
		}
		if st.State == domain.StepStatePending {
			deps := preds[id]
			allDone := true
			anyFailed := false
			for depID := range deps {
				depState := byID[depID].State
				switch depState {
				case domain.StepStateSucceeded, domain.StepStateSkipped:
					// satisfied
				case domain.StepStateFailed, domain.StepStateCanceled:
					anyFailed = true
					allDone = false
				case domain.StepStatePending, domain.StepStateReady, domain.StepStateRunning, domain.StepStateBlocked:
					allDone = false
				}
			}
			if anyFailed {
				if cErr := s.store.Runs().TransitionStepState(ctx, scope, st.ID, domain.StepStatePending, domain.StepStateCanceled, now); cErr == nil {
					st.State = domain.StepStateCanceled
					byID[id] = st
				}
				continue
			}
			if !allDone {
				continue
			}
		}
		run, dispErr := s.dispatchExistingStep(ctx, scope, matter, st, nil)
		if dispErr != nil {
			if firstErr == nil {
				firstErr = dispErr
			}
			obs.Logger(ctx).Warn("DAG dispatch ready step failed", "matter_id", matterID, "step_id", st.ID, "step_name", st.Name, "err", dispErr)
			continue
		}
		st.State = domain.StepStateRunning
		byID[id] = st
		dispatched = append(dispatched, run)
		dispatchedNames = append(dispatchedNames, st.Name)
	}

	// A profile scheduler rejection must not strand an active card forever.
	if firstErr != nil && len(dispatched) == 0 && matter.SourceChannel == domain.RepoProfilerSourceChannel {
		if err := s.holdUndispatchedProfile(ctx, scope, matter.ID); err != nil {
			return dispatched, errors.Join(firstErr, err)
		}
	}
	// Tally step outcomes so thread status_line and Matter completion stay accurate.
	var (
		doneCount             int
		activeOrPendingCount  int
		failedCount           int
		failedOrCanceledCount int
		failedNames           []string
	)
	for _, st := range byID {
		switch st.State {
		case domain.StepStateSucceeded, domain.StepStateSkipped:
			doneCount++
		case domain.StepStatePending, domain.StepStateReady, domain.StepStateRunning, domain.StepStateBlocked:
			activeOrPendingCount++
		case domain.StepStateFailed:
			failedCount++
			failedOrCanceledCount++
			if n := strings.TrimSpace(st.Name); n != "" {
				failedNames = append(failedNames, n)
			}
		case domain.StepStateCanceled:
			failedOrCanceledCount++
		}
	}
	allComplete := len(byID) > 0 && doneCount == len(byID)
	if allComplete && matter.State == domain.MatterStateActive {
		summary := fmt.Sprintf("All %d DAG step(s) completed; matter moved to verifying", len(byID))
		if tErr := s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
			if err := tx.Matters().TransitionMatterState(ctx, scope, matter.ID, domain.MatterStateActive, domain.MatterStateVerifying, now); err != nil {
				return err
			}
			if err := enqueueMatterMilestoneTx(ctx, tx, scope, matter, domain.MatterStateActive, domain.MatterStateVerifying, summary, now); err != nil {
				return err
			}
			return tx.Events().AppendEvent(ctx, scope, domain.Event{
				SpaceID:    matter.SpaceID,
				Visibility: domain.VisibilitySpace,
				Source:     "dag",
				Identity:   domain.IdentitySystem,
				Kind:       "matter.all_steps_succeeded",
				MatterID:   matter.ID,
				TraceID:    obs.GetCorrelation(ctx).TraceID,
				Summary:    summary,
				OccurredAt: now,
			})
		}); tErr != nil && !errors.Is(tErr, domain.ErrConflict) {
			obs.Logger(ctx).Warn("transition matter to verifying failed", "matter_id", matter.ID, "err", tErr)
		} else if tErr == nil && matter.SourceChannel == domain.RepoProfilerSourceChannel {
			s.finalizeDeepRepoProfileSuccess(ctx, scope, matter)
		}
	} else if activeOrPendingCount == 0 && failedCount > 0 && matter.State == domain.MatterStateActive && matter.OriginThreadID != "" && matter.OriginThreadID != matter.ThreadID {
		slices.Sort(failedNames)
		failSummary := fmt.Sprintf("子任务推进计划执行失败（%d/%d 已完成，失败步骤：%s）", doneCount, len(byID), fallbackTitleStr(strings.Join(failedNames, "、"), "未知步骤"))
		if tErr := s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
			cur, gErr := tx.Matters().GetMatter(ctx, scope, matter.ID)
			if gErr != nil || cur.State != domain.MatterStateActive {
				return gErr
			}
			openGate, gCheckErr := hasOpenGateTx(ctx, tx, scope, cur.ID, cur.ThreadID)
			if gCheckErr != nil || openGate {
				return gCheckErr
			}
			if err := tx.Matters().TransitionMatterState(ctx, scope, cur.ID, domain.MatterStateActive, domain.MatterStateWaitingHuman, now); err != nil {
				return err
			}
			if err := enqueueMatterMilestoneTxWithMeta(ctx, tx, scope, cur, domain.MatterStateActive, domain.MatterStateWaitingHuman, failSummary, matterMilestoneOpts{
				outcome:   "failed",
				errorCode: "dag_failed",
			}, now); err != nil {
				return err
			}
			return tx.Events().AppendEvent(ctx, scope, domain.Event{
				SpaceID:    cur.SpaceID,
				Visibility: domain.VisibilitySpace,
				Source:     "dag",
				Identity:   domain.IdentitySystem,
				Kind:       "matter.dag_failed",
				ThreadID:   cur.ThreadID,
				MatterID:   cur.ID,
				TraceID:    obs.GetCorrelation(ctx).TraceID,
				Summary:    failSummary,
				OccurredAt: now,
			})
		}); tErr != nil && !errors.Is(tErr, domain.ErrConflict) {
			obs.Logger(ctx).Warn("transition failed DAG matter to waiting_human failed", "matter_id", matter.ID, "err", tErr)
		}
	}
	if matter.ThreadID != "" {
		var statusLine string
		switch {
		case len(dispatchedNames) > 0:
			statusLine = truncateRunes("推进计划：正在执行「"+strings.Join(dispatchedNames, "、")+"」…", 64)
		case allComplete:
			statusLine = "推进计划已完成，待验收"
		case activeOrPendingCount == 0 && failedOrCanceledCount > 0:
			statusLine = fmt.Sprintf("推进计划已中断（%d/%d 已完成，可点击恢复）", doneCount, len(byID))
		}
		if statusLine != "" {
			s.setThreadStatusLineBestEffort(ctx, scope, matter.ThreadID, statusLine, now)
		}
	}
	return dispatched, firstErr
}

func (s *Service) dispatchExistingStep(ctx context.Context, scope domain.AuthScope, matter domain.Matter, step domain.Step, goal *goalDispatch) (domain.Run, error) {
	now := s.now()
	limits, dailySpent, err := s.budgetSnapshot(ctx, scope, now)
	if err != nil {
		return domain.Run{}, err
	}
	if budgetErr := CheckBudget(matter, 0, dailySpent, limits); budgetErr != nil {
		s.metrics.LoopCapHits.WithLabelValues("budget_precheck").Inc()
		if _, gErr := s.openBudgetGate(ctx, scope, matter, step, domain.Run{}, budgetErr.Error()); gErr != nil {
			obs.Logger(ctx).Warn("open DAG budget gate failed", "step_id", step.ID, "err", gErr)
		}
		return domain.Run{}, budgetErr
	}

	nodes, err := s.store.Nodes().ListNodes(ctx, scope)
	if err != nil {
		return domain.Run{}, err
	}
	health, err := s.store.Nodes().ListHarnessHealth(ctx, scope)
	if err != nil {
		return domain.Run{}, err
	}
	harness := strings.TrimSpace(step.CapabilityProfile)
	resolvedModel := strings.TrimSpace(step.Model)
	resolvedEffort := strings.TrimSpace(step.ReasoningEffort)
	upstream := s.resolveUpstreamDAGHandoff(ctx, scope, matter.ID, step)
	preferredNodeID := strings.TrimSpace(step.PreferredNodeID)
	if preferredNodeID == "" && upstream.CheckpointNodeID != "" {
		preferredNodeID = upstream.CheckpointNodeID
	}
	effectiveReadOnly := step.ReadOnly || matter.ReadOnlyLocked
	step.ReadOnly = effectiveReadOnly
	topoPlan, topoErr := s.prepareTopologySchedule(ctx, scope, nodes, topologyScheduleInput{
		SpaceID:           matter.SpaceID,
		ProjectID:         matter.ProjectID,
		RepoIDs:           step.RepoIDs,
		RepoAccessMode:    step.RepoAccessMode,
		ReadOnly:          step.ReadOnly,
		HasLegacyRepoDir:  step.RepoDir != "",
		HarnessInstanceID: harness,
		Selector:          step.NodeSelector,
		PreferredNodeID:   preferredNodeID,
		Now:               now,
	})
	if topoErr != nil {
		return domain.Run{}, topoErr
	}
	var (
		chosenNode   *domain.Node
		auditPayload []byte
		schedErr     error
	)
	useJoint := isTopicPlan(matter) || strings.TrimSpace(step.CapabilityID) != "" || len(step.PreferTags) > 0
	if useJoint {
		profiles, pErr := s.store.Capabilities().ListCapabilityProfiles(ctx, scope)
		if pErr != nil {
			return domain.Run{}, pErr
		}
		jRes, jErr := ScheduleJoint(nodes, health, profiles, topoPlan.req, JointScheduleIntent{
			CapabilityID:    step.CapabilityID,
			PreferTags:      step.PreferTags,
			HarnessOverride: harness,
			ModelOverride:   resolvedModel,
			EffortOverride:  resolvedEffort,
		})
		auditPayload, err = json.Marshal(jRes)
		if err != nil {
			return domain.Run{}, err
		}
		chosenNode = jRes.ChosenNode
		schedErr = jErr
		if jErr == nil {
			harness = jRes.ResolvedHarness
			if jRes.ResolvedModel != "" {
				resolvedModel = jRes.ResolvedModel
			}
			if jRes.ResolvedEffort != "" {
				resolvedEffort = jRes.ResolvedEffort
			}
			if aErr := s.store.Events().AppendEvent(ctx, scope, domain.Event{
				SpaceID:     matter.SpaceID,
				Visibility:  domain.VisibilityPrivate,
				Source:      "scheduler",
				Identity:    domain.IdentitySystem,
				Kind:        "decision.schedule.resolved",
				ThreadID:    matter.ThreadID,
				MatterID:    matter.ID,
				StepID:      step.ID,
				NodeID:      jRes.ChosenNodeID,
				TraceID:     obs.GetCorrelation(ctx).TraceID,
				Summary:     fmt.Sprintf("DAG step %s scheduled on %s with %s (%s)", step.Name, jRes.ChosenNodeID, jRes.CapabilityID, jRes.ResolvedHarness),
				PayloadJSON: auditPayload,
				OccurredAt:  now,
			}); aErr != nil {
				obs.Logger(ctx).Warn("append DAG joint schedule audit failed", "step_id", step.ID, "err", aErr)
			}
		}
	} else {
		if harness == "" {
			harness = "mock"
			topoPlan.req.HarnessInstanceID = harness
		}
		schedRes, pErr := PickNode(nodes, health, topoPlan.req)
		auditPayload, err = json.Marshal(schedRes)
		if err != nil {
			return domain.Run{}, err
		}
		chosenNode = schedRes.Chosen
		schedErr = pErr
	}
	if isTopicPlan(matter) && schedErr == nil && (harness == "" || harness == "mock") {
		return domain.Run{}, domain.ErrNodeCapabilityUnsupported
	}
	if schedErr != nil || chosenNode == nil {
		if len(auditPayload) > 0 {
			if aErr := s.store.Events().AppendEvent(ctx, scope, domain.Event{
				SpaceID:     matter.SpaceID,
				Visibility:  domain.VisibilityPrivate,
				Source:      "scheduler",
				Identity:    domain.IdentitySystem,
				Kind:        "decision.scheduler.rejected",
				ThreadID:    matter.ThreadID,
				MatterID:    matter.ID,
				StepID:      step.ID,
				TraceID:     obs.GetCorrelation(ctx).TraceID,
				Summary:     "DAG scheduler found no eligible node: " + schedErr.Error(),
				PayloadJSON: auditPayload,
				OccurredAt:  now,
			}); aErr != nil {
				obs.Logger(ctx).Warn("append DAG scheduler rejected audit failed", "step_id", step.ID, "err", aErr)
			}
		}
		return domain.Run{}, schedErr
	}
	schedRes := ScheduleResult{Chosen: chosenNode, ChosenID: chosenNode.ID}
	s.markCircuitHalfOpenIfExpired(ctx, scope, health, schedRes.Chosen.ID, harness, now)
	packJSON, err := json.Marshal(matter.ContextPack)
	if err != nil {
		return domain.Run{}, err
	}

	effectiveBaseRef := strings.TrimSpace(step.BaseRef)
	chainedCheckpoint := false
	crossNodeCheckpointMismatch := false
	if effectiveBaseRef == "" && upstream.CheckpointRef != "" {
		if schedRes.Chosen.ID == upstream.CheckpointNodeID {
			effectiveBaseRef = upstream.CheckpointRef
			chainedCheckpoint = true
		} else {
			crossNodeCheckpointMismatch = true
		}
	}
	stepPrompt := step.Prompt
	if handoffBlock := upstream.formatPromptBlock(chainedCheckpoint, crossNodeCheckpointMismatch); handoffBlock != "" {
		stepPrompt = handoffBlock + "\n\n" + stepPrompt
	}
	effectivePrompt := BuildRunPrompt(matter.ContextPack, stepPrompt)
	corr := obs.GetCorrelation(ctx)

	var stepWorktreeScope, stepMaskID string
	if matter.ThreadID != "" {
		if th, tErr := s.store.Threads().GetThread(ctx, scope, matter.ThreadID); tErr == nil {
			stepWorktreeScope = strings.TrimSpace(th.WorktreeScope)
			stepMaskID = strings.TrimSpace(th.OriginMaskID)
		}
	}
	repoMounts, remoteRepos := topoPlan.resolveRunMounts(schedRes.Chosen.ID, effectiveBaseRef)
	if stepWorktreeScope == "" && (len(repoMounts) > 0 || step.RepoDir != "") {
		stepWorktreeScope = matter.ID
	}
	run := domain.Run{
		ID:                domain.NewID(),
		TenantID:          scope.TenantID,
		MatterID:          matter.ID,
		StepID:            step.ID,
		NodeID:            schedRes.Chosen.ID,
		HarnessInstanceID: harness,
		Model:             resolvedModel,
		ReasoningEffort:   resolvedEffort,
		State:             domain.RunStateQueued,
		ResumeRequested:   new(false),
		WorktreeScope:     stepWorktreeScope,
		ToolProfile:       domain.ToolProfileStandard,
		Workdir:           step.Workdir,
		RepoDir:           step.RepoDir,
		BaseRef:           effectiveBaseRef,
		ReadOnly:          step.ReadOnly,
		FallbackHarnesses: step.FallbackHarnesses,
		TraceID:           corr.TraceID,
		Prompt:            stepPrompt,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	staticL0, dispatchPrompt := s.prepareMatterL0L3(ctx, scope, matter, run.HarnessInstanceID, run.NodeID, effectivePrompt, now)
	if chainedCheckpoint {
		obs.Logger(ctx).Info(
			"DAG step inherited upstream checkpoint ref",
			"matter_id", matter.ID,
			"step_id", step.ID,
			"upstream_step_id", upstream.CheckpointStepID,
			"node_id", run.NodeID,
			"base_ref", effectiveBaseRef,
		)
	}
	var goalGateID string
	if goal != nil && goal.automatic {
		goalGateID = goal.grant.ID
	}
	outboxPayload, err := json.Marshal(DispatchStartRunPayload{
		GoalGateID:            goalGateID,
		TenantID:              scope.TenantID,
		UserID:                scope.UserID,
		MatterID:              matter.ID,
		StepID:                step.ID,
		ThreadID:              matter.ThreadID,
		RunID:                 run.ID,
		NodeID:                run.NodeID,
		HarnessInstanceID:     run.HarnessInstanceID,
		Model:                 run.Model,
		ReasoningEffort:       run.ReasoningEffort,
		Prompt:                dispatchPrompt,
		ContextPackJSON:       packJSON,
		Workdir:               run.Workdir,
		RepoDir:               run.RepoDir,
		SpaceSlug:             topoPlan.spaceSlug,
		ProjectSlug:           topoPlan.projectSlug,
		RepoMounts:            repoMounts,
		RemoteRepos:           remoteRepos,
		RepoAccessMode:        topoPlan.repoAccessMode,
		BaseRef:               run.BaseRef,
		WorktreeScope:         run.WorktreeScope,
		MaskID:                stepMaskID,
		ReadOnly:              run.ReadOnly,
		StaticContextMarkdown: staticL0,
		Traceparent:           obs.InjectTraceparent(ctx),
	})
	if err != nil {
		return domain.Run{}, err
	}

	err = s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		if goal != nil {
			node, err := tx.Nodes().GetNode(ctx, scope, run.NodeID)
			if err != nil {
				return err
			}
			if node.State != domain.NodeStateOnline {
				return domain.ErrNodeNotOnline
			}
			if err := goal.admit(ctx, tx, scope, run, s.now()); err != nil {
				return err
			}
		} else {
			gates, err := tx.Gates().ListGatesByMatter(ctx, scope, matter.ID)
			if err != nil {
				return err
			}
			for _, g := range gates {
				if strings.HasPrefix(g.IdempotencyKey, goalGatePrefix) && (g.StepID == step.ID || slices.Contains(step.DependsOn, g.StepID)) {
					return domain.ErrAwaitingApproval
				}
			}
		}
		if step.State == domain.StepStatePending {
			if err := tx.Runs().TransitionStepState(ctx, scope, step.ID, domain.StepStatePending, domain.StepStateReady, now); err != nil {
				return err
			}
		}
		if err := tx.Runs().TransitionStepState(ctx, scope, step.ID, domain.StepStateReady, domain.StepStateRunning, now); err != nil {
			return err
		}
		if err := tx.Runs().CreateRun(ctx, scope, run); err != nil {
			return err
		}
		if err := tx.Events().AppendEvent(ctx, scope, domain.Event{
			SpaceID:     matter.SpaceID,
			Visibility:  domain.VisibilityPrivate,
			Source:      "dag",
			Identity:    domain.IdentitySystem,
			Kind:        "decision.scheduler.picked",
			MatterID:    matter.ID,
			StepID:      step.ID,
			RunID:       run.ID,
			NodeID:      run.NodeID,
			TraceID:     corr.TraceID,
			Summary:     fmt.Sprintf("DAG auto-dispatched step %q onto node %s (%s)", step.Name, schedRes.Chosen.ID, schedRes.Chosen.Name),
			PayloadJSON: auditPayload,
			OccurredAt:  now,
		}); err != nil {
			return err
		}
		return tx.Outbox().EnqueueOutbox(ctx, scope, domain.OutboxTask{
			ID:             domain.NewID(),
			Topic:          OutboxTopicNodeStartRun,
			PayloadJSON:    outboxPayload,
			IdempotencyKey: "start_run:" + run.ID,
			TraceID:        corr.TraceID,
			RunAt:          now,
			MaxAttempts:    5,
		})
	})
	if err != nil {
		return domain.Run{}, err
	}
	return run, nil
}

type upstreamStepOutcome struct {
	StepID        string
	StepName      string
	NodeID        string
	Harness       string
	ReadOnly      bool
	CheckpointRef string
	Summary       string
	CompletedAt   time.Time
}

type upstreamDAGHandoff struct {
	Outcomes         []upstreamStepOutcome
	CheckpointStepID string
	CheckpointNodeID string
	CheckpointRef    string
}

func (u upstreamDAGHandoff) formatPromptBlock(chainedCheckpoint, crossNodeMismatch bool) string {
	if len(u.Outcomes) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("[Upstream Completed Steps]\n")
	for _, out := range u.Outcomes {
		fmt.Fprintf(&b, "- Step %q (node=%s, harness=%s", out.StepName, out.NodeID, out.Harness)
		if out.CheckpointRef != "" {
			fmt.Fprintf(&b, ", checkpoint=%s", out.CheckpointRef)
		}
		b.WriteString(")")
		if s := strings.TrimSpace(out.Summary); s != "" {
			fmt.Fprintf(&b, ": %s", truncateRunes(s, 400))
		}
		b.WriteByte('\n')
	}
	if chainedCheckpoint && u.CheckpointRef != "" {
		fmt.Fprintf(&b, "Workspace base_ref has been automatically chained to upstream checkpoint `%s` on node `%s`.\n", u.CheckpointRef, u.CheckpointNodeID)
	} else if crossNodeMismatch && u.CheckpointRef != "" {
		fmt.Fprintf(&b, "Note: upstream git checkpoint `%s` was recorded locally on node `%s`; if you need uncommitted files across nodes, pull the pushed branch or fetch shared artifacts via `alex_artifact_get`.\n", u.CheckpointRef, u.CheckpointNodeID)
	}
	return strings.TrimSpace(b.String())
}

// resolveUpstreamDAGHandoff gathers outcomes and latest writable git checkpoint ref/node from
// direct upstream Dependencies so downstream Steps inherit both code state and concise context.
func (s *Service) resolveUpstreamDAGHandoff(ctx context.Context, scope domain.AuthScope, matterID string, step domain.Step) upstreamDAGHandoff {
	if len(step.DependsOn) == 0 {
		return upstreamDAGHandoff{}
	}
	steps, err := s.store.Runs().ListStepsByMatter(ctx, scope, matterID)
	if err != nil {
		return upstreamDAGHandoff{}
	}
	runs, err := s.store.Runs().ListRunsByMatter(ctx, scope, matterID)
	if err != nil {
		return upstreamDAGHandoff{}
	}
	stepByID := make(map[string]domain.Step, len(steps))
	for _, st := range steps {
		stepByID[st.ID] = st
	}
	latestByStep := make(map[string]domain.Run, len(step.DependsOn))
	for _, r := range runs {
		if r.StepID == "" || r.State != domain.RunStateSucceeded {
			continue
		}
		prev, ok := latestByStep[r.StepID]
		if !ok || r.UpdatedAt.After(prev.UpdatedAt) {
			latestByStep[r.StepID] = r
		}
	}

	var handoff upstreamDAGHandoff
	var chosenCPTime time.Time
	var chosenCPWritable bool
	for _, depID := range step.DependsOn {
		r, ok := latestByStep[depID]
		if !ok {
			continue
		}
		name := depID
		if st, exists := stepByID[depID]; exists && strings.TrimSpace(st.Name) != "" {
			name = st.Name
		}
		cp := strings.TrimSpace(r.LastCheckpointRef)
		out := upstreamStepOutcome{
			StepID:        depID,
			StepName:      name,
			NodeID:        r.NodeID,
			Harness:       r.HarnessInstanceID,
			ReadOnly:      r.ReadOnly,
			CheckpointRef: cp,
			Summary:       strings.TrimSpace(r.Summary),
			CompletedAt:   r.UpdatedAt,
		}
		handoff.Outcomes = append(handoff.Outcomes, out)
		if cp == "" || r.NodeID == "" {
			continue
		}
		isWritable := !r.ReadOnly
		prefer := handoff.CheckpointRef == "" ||
			(isWritable && !chosenCPWritable) ||
			(isWritable == chosenCPWritable && r.UpdatedAt.After(chosenCPTime))
		if prefer {
			handoff.CheckpointStepID = depID
			handoff.CheckpointNodeID = r.NodeID
			handoff.CheckpointRef = cp
			chosenCPTime = r.UpdatedAt
			chosenCPWritable = isWritable
		}
	}
	return handoff
}
