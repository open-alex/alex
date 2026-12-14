package engine

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
)

const defaultHandoffMaxChars = 16000

// BuildRunPrompt prepends locked ContextPack constraints (Intent, AcceptanceCriteria, NonGoals,
// Pointers, Pinned Directives, Pitfalls, and deterministic Progress facts) to a user prompt so
// every Harness run inherits anti-drift memory.
func BuildRunPrompt(pack domain.ContextPack, prompt string) string {
	hasPinned := len(pack.Directives) > 0
	hasPitfalls := len(pack.Pitfalls) > 0
	hasIntent := strings.TrimSpace(pack.Intent) != ""
	hasBackground := strings.TrimSpace(pack.Background) != ""
	hasAC := len(pack.AcceptanceCriteria) > 0
	hasNonGoals := len(pack.NonGoals) > 0
	hasPointers := len(pack.Pointers) > 0
	hasProgress := len(pack.Progress.Completed) > 0 || len(pack.Progress.ChangedFiles) > 0 || len(pack.Progress.Artifacts) > 0
	if !hasIntent && !hasBackground && !hasAC && !hasNonGoals && !hasPointers && !hasPinned && !hasPitfalls && !hasProgress {
		return prompt
	}
	var b strings.Builder
	b.WriteString("[Alex ContextPack]\n")
	if hasIntent {
		b.WriteString("Intent: " + strings.TrimSpace(pack.Intent) + "\n")
	}
	if hasBackground {
		b.WriteString("Origin Conversation Snapshot:\n" + strings.TrimSpace(pack.Background) + "\n")
	}
	if hasAC {
		b.WriteString("Acceptance Criteria:\n")
		for _, ac := range pack.AcceptanceCriteria {
			b.WriteString("- " + ac + "\n")
		}
	}
	if hasNonGoals {
		b.WriteString("Non-Goals (Out of Scope):\n")
		for _, ng := range pack.NonGoals {
			b.WriteString("- " + ng + "\n")
		}
	}
	if hasPointers {
		b.WriteString("Reference Pointers:\n")
		for _, p := range pack.Pointers {
			b.WriteString("- " + p + "\n")
		}
	}
	if hasPinned {
		b.WriteString("Pinned Directives:\n")
		for _, d := range pack.Directives {
			b.WriteString("- " + d.Text + "\n")
		}
	}
	if hasPitfalls {
		b.WriteString("Avoid Pitfalls:\n")
		for _, p := range pack.Pitfalls {
			fmt.Fprintf(&b, "- %s (%s)\n", p.Tried, p.FailedBecause)
		}
	}
	if hasProgress {
		b.WriteString("Verified Progress:\n")
		for _, c := range pack.Progress.Completed {
			b.WriteString("- Done: " + c + "\n")
		}
		if len(pack.Progress.ChangedFiles) > 0 {
			b.WriteString("- Changed files: " + strings.Join(pack.Progress.ChangedFiles, ", ") + "\n")
		}
		if len(pack.Progress.Artifacts) > 0 {
			b.WriteString("- Artifacts: " + strings.Join(pack.Progress.Artifacts, ", ") + "\n")
		}
	}
	b.WriteString("\n[Task]\n")
	b.WriteString(prompt)
	return b.String()
}

// AssembleHandoffPrompt deterministically builds a harness-agnostic handoff brief
// without relying on lossy LLM summarization. Intent, pinned directives, and pitfalls
// are always preserved in full.
func AssembleHandoffPrompt(pack domain.ContextPack, recentEvents []domain.Event, maxChars int) string {
	if maxChars <= 0 {
		maxChars = defaultHandoffMaxChars
	}
	var b strings.Builder
	b.WriteString("# Alex Handoff ContextPack (v")
	fmt.Fprintf(&b, "%d)\n\n", max(pack.Version, 1))

	b.WriteString("## 1. Locked Intent & Acceptance Criteria (DO NOT ALTER)\n")
	if pack.Intent != "" {
		b.WriteString(pack.Intent + "\n")
	}
	for _, ac := range pack.AcceptanceCriteria {
		b.WriteString("- [AC] " + ac + "\n")
	}
	for _, ng := range pack.NonGoals {
		b.WriteString("- [Non-Goal] " + ng + "\n")
	}

	if len(pack.Directives) > 0 {
		b.WriteString("\n## 2. User Directives & Constraints (PINNED)\n")
		for _, d := range pack.Directives {
			pin := ""
			if d.Pinned {
				pin = "[PINNED] "
			}
			b.WriteString("- " + pin + d.Text + "\n")
		}
	}

	if len(pack.Pitfalls) > 0 {
		b.WriteString("\n## 3. Pitfalls & Dead Ends (DO NOT REPEAT)\n")
		for _, p := range pack.Pitfalls {
			fmt.Fprintf(&b, "- Tried: %s | Failed because: %s | Rule: %s\n", p.Tried, p.FailedBecause, p.DoNotRepeat)
		}
	}

	b.WriteString("\n## 4. Verified Progress & Remaining Work\n")
	for _, c := range pack.Progress.Completed {
		b.WriteString("- [Done] " + c + "\n")
	}
	for _, rem := range pack.Progress.Remaining {
		b.WriteString("- [Todo] " + rem + "\n")
	}
	if len(pack.Progress.ChangedFiles) > 0 {
		b.WriteString("- Changed files: " + strings.Join(pack.Progress.ChangedFiles, ", ") + "\n")
	}
	if pack.Progress.TestStatus != "" {
		b.WriteString("- Test status: " + pack.Progress.TestStatus + "\n")
	}
	if len(pack.Progress.Artifacts) > 0 {
		b.WriteString("- Artifacts: " + strings.Join(pack.Progress.Artifacts, ", ") + "\n")
	}

	if len(pack.Pointers) > 0 {
		b.WriteString("\n## 5. Deep Lookup Pointers (via /mcp)\n")
		for _, ptr := range pack.Pointers {
			b.WriteString("- " + ptr + "\n")
		}
	}

	// Fill remaining budget with newest-first chronological events.
	if len(recentEvents) > 0 && b.Len() < maxChars {
		b.WriteString("\n## Recent Execution Trail\n")
		remaining := maxChars - b.Len()
		lines := make([]string, 0, len(recentEvents))
		for i := len(recentEvents) - 1; i >= 0 && remaining > 0; i-- {
			ev := recentEvents[i]
			line := fmt.Sprintf("- [%s] %s\n", ev.Kind, ev.Summary)
			if len(line) > remaining {
				break
			}
			remaining -= len(line)
			lines = append(lines, line)
		}
		for _, line := range slices.Backward(lines) {
			b.WriteString(line)
		}
	}
	return b.String()
}

// PinDirective appends a pinned user constraint to a Matter's ContextPack.
func (s *Service) PinDirective(ctx context.Context, scope domain.AuthScope, matterID, text, sourceRef string) (domain.ContextPack, error) {
	if strings.TrimSpace(text) == "" {
		return domain.ContextPack{}, fmt.Errorf("directive text required: %w", domain.ErrInvalidInput)
	}
	m, err := s.store.Matters().GetMatter(ctx, scope, matterID)
	if err != nil {
		return domain.ContextPack{}, err
	}
	pack := m.ContextPack
	pack.Version++
	pack.Directives = append(pack.Directives, domain.Directive{
		ID:        domain.NewID(),
		Text:      strings.TrimSpace(text),
		SourceRef: sourceRef,
		Pinned:    true,
	})
	now := s.now()
	if err := s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		if err := tx.Matters().UpdateContextPack(ctx, scope, matterID, pack, now); err != nil {
			return err
		}
		return tx.Events().AppendEvent(ctx, scope, domain.Event{
			SpaceID:    m.SpaceID,
			Visibility: domain.VisibilityPrivate,
			Source:     "context_pack",
			Identity:   domain.IdentityOwner,
			Kind:       "context_pack.directive_pinned",
			MatterID:   matterID,
			TraceID:    obs.GetCorrelation(ctx).TraceID,
			Summary:    "Pinned directive: " + strings.TrimSpace(text),
			OccurredAt: now,
		})
	}); err != nil {
		return domain.ContextPack{}, err
	}
	return pack, nil
}

// RecordPitfall appends a failed attempt into a Matter's ContextPack so subsequent harnesses avoid repeating it.
func (s *Service) RecordPitfall(ctx context.Context, scope domain.AuthScope, matterID string, p domain.Pitfall) (domain.ContextPack, error) {
	if strings.TrimSpace(p.Tried) == "" {
		return domain.ContextPack{}, fmt.Errorf("pitfall tried field required: %w", domain.ErrInvalidInput)
	}
	m, err := s.store.Matters().GetMatter(ctx, scope, matterID)
	if err != nil {
		return domain.ContextPack{}, err
	}
	pack := m.ContextPack
	pack.Version++
	pack.Pitfalls = append(pack.Pitfalls, p)
	now := s.now()
	if err := s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		if err := tx.Matters().UpdateContextPack(ctx, scope, matterID, pack, now); err != nil {
			return err
		}
		return tx.Events().AppendEvent(ctx, scope, domain.Event{
			SpaceID:    m.SpaceID,
			Visibility: domain.VisibilityPrivate,
			Source:     "context_pack",
			Identity:   domain.IdentitySystem,
			Kind:       "context_pack.pitfall_recorded",
			MatterID:   matterID,
			TraceID:    obs.GetCorrelation(ctx).TraceID,
			Summary:    fmt.Sprintf("Recorded pitfall: %s (%s)", p.Tried, p.FailedBecause),
			OccurredAt: now,
		})
	}); err != nil {
		return domain.ContextPack{}, err
	}
	return pack, nil
}

// HandoffResult reports whether quota handoff dispatched a replacement Run or escalated to a Gate.
type HandoffResult struct {
	ReplacementRun *domain.Run
	EscalatedGate  *domain.Gate
}

// HandleQuotaHandoff trips the failed harness circuit breaker, enforces unattended loop caps,
// and deterministically hands off the Step to the next available fallback harness using ContextPack.
func (s *Service) HandleQuotaHandoff(
	ctx context.Context,
	scope domain.AuthScope,
	failedRun domain.Run,
	fallbackHarnesses []string,
	cooldown time.Duration,
) (HandoffResult, error) {
	if strings.HasPrefix(failedRun.ErrorCode, "watchdog_") {
		return HandoffResult{}, fmt.Errorf("watchdog-tripped run %s must not auto-handoff: %w", failedRun.ID, domain.ErrConflict)
	}
	if cooldown <= 0 {
		cooldown = 15 * time.Minute
	}
	now := s.now()
	until := now.Add(cooldown)

	// 1. Trip circuit breaker for (failedRun.NodeID, failedRun.HarnessInstanceID), preserving declared QuotaPool.
	circuitState := domain.CircuitStateQuotaExhausted
	if failedRun.ErrorCode == "rate_limited" {
		circuitState = domain.CircuitStateRateLimited
	}
	if err := s.tripHarnessCircuit(ctx, scope, failedRun.NodeID, failedRun.HarnessInstanceID, circuitState, &until, failedRun.ErrorMessage, now); err != nil {
		return HandoffResult{}, fmt.Errorf("engine.handoff.trip_circuit: %w", err)
	}

	matter, err := s.store.Matters().GetMatter(ctx, scope, failedRun.MatterID)
	if err != nil {
		return HandoffResult{}, err
	}
	step, err := s.store.Runs().GetStep(ctx, scope, failedRun.StepID)
	if err != nil {
		return HandoffResult{}, err
	}
	runs, err := s.store.Runs().ListRunsByMatter(ctx, scope, failedRun.MatterID)
	if err != nil {
		return HandoffResult{}, err
	}
	stepAttempts := 0
	for _, r := range runs {
		if r.StepID == step.ID {
			stepAttempts++
		}
	}

	// Enforce unattended loop cap: stop and open an urgent Gate when max handoffs reached.
	maxHandoffs := step.MaxHandoffs
	if maxHandoffs <= 0 {
		maxHandoffs = 2
	}
	if stepAttempts > maxHandoffs {
		s.metrics.LoopCapHits.WithLabelValues("quota_handoff").Inc()
		g, gateErr := s.escalateGate(ctx, scope, matter, step, failedRun, domain.GateKindBudgetCap,
			"Handoff cap reached after quota exhaustion",
			fmt.Sprintf("Step %q exhausted %d attempts (last harness: %s).", step.Name, stepAttempts, failedRun.HarnessInstanceID))
		if gateErr != nil {
			return HandoffResult{}, gateErr
		}
		return HandoffResult{EscalatedGate: &g}, domain.ErrLoopCapReached
	}

	// 2. Find next eligible fallback via ScheduleJoint (when Dispatch Roles are configured) or legacy fallback list.
	nodes, err := s.store.Nodes().ListNodes(ctx, scope)
	if err != nil {
		return HandoffResult{}, err
	}
	health, err := s.store.Nodes().ListHarnessHealth(ctx, scope)
	if err != nil {
		return HandoffResult{}, err
	}
	profiles, _ := s.store.Capabilities().ListCapabilityProfiles(ctx, scope) //nolint:errcheck // falls back to legacy fallback list when unavailable
	useJointHandoff := failedRun.HarnessInstanceID != "mock" &&
		hasEnabledCapabilityProfiles(profiles) &&
		(strings.TrimSpace(step.CapabilityID) != "" || len(step.PreferTags) > 0 || strings.TrimSpace(failedRun.Model) != "" || hasConfiguredRoleModels(profiles))

	var (
		chosenHarness  string
		resolvedModel  string
		resolvedEffort string
		chosenRes      ScheduleResult
		chosenPlan     topologySchedulePlan
	)
	if useJointHandoff {
		topoPlan, tErr := s.prepareTopologySchedule(ctx, scope, nodes, topologyScheduleInput{
			SpaceID:          matter.SpaceID,
			ProjectID:        matter.ProjectID,
			RepoIDs:          step.RepoIDs,
			RepoAccessMode:   step.RepoAccessMode,
			ReadOnly:         step.ReadOnly || failedRun.ReadOnly,
			HasLegacyRepoDir: failedRun.RepoDir != "",
			Selector:         step.NodeSelector,
			PreferredNodeID:  failedRun.NodeID,
			Now:              now,
		})
		if tErr == nil {
			capID := strings.TrimSpace(step.CapabilityID)
			if capID == "" && len(step.PreferTags) == 0 {
				capID = matchProfileIDForFailedRun(profiles, failedRun, "")
			}
			jRes, jErr := ScheduleJoint(nodes, health, profiles, topoPlan.req, JointScheduleIntent{
				CapabilityID: capID,
				PreferTags:   step.PreferTags,
			})
			if jErr == nil && jRes.ChosenNode != nil {
				chosenHarness = jRes.ResolvedHarness
				resolvedModel = strings.TrimSpace(jRes.ResolvedModel)
				resolvedEffort = strings.TrimSpace(jRes.ResolvedEffort)
				if domain.ModelHasEffortSuffix(resolvedModel) {
					resolvedEffort = ""
				}
				chosenRes = ScheduleResult{Chosen: jRes.ChosenNode, ChosenID: jRes.ChosenNode.ID}
				chosenPlan = topoPlan
				s.markCircuitHalfOpenIfExpired(ctx, scope, health, jRes.ChosenNode.ID, chosenHarness, now)
			}
		}
	} else {
		for _, candidate := range fallbackHarnesses {
			if candidate == "" {
				continue
			}
			topoPlan, tErr := s.prepareTopologySchedule(ctx, scope, nodes, topologyScheduleInput{
				SpaceID:           matter.SpaceID,
				ProjectID:         matter.ProjectID,
				RepoIDs:           step.RepoIDs,
				RepoAccessMode:    step.RepoAccessMode,
				ReadOnly:          step.ReadOnly || failedRun.ReadOnly,
				HasLegacyRepoDir:  failedRun.RepoDir != "",
				HarnessInstanceID: candidate,
				Selector:          step.NodeSelector,
				PreferredNodeID:   failedRun.NodeID,
				Now:               now,
			})
			if tErr != nil {
				continue
			}
			res, pickErr := PickNode(nodes, health, topoPlan.req)
			if pickErr == nil && res.Chosen != nil {
				chosenHarness = candidate
				chosenRes = res
				chosenPlan = topoPlan
				resolvedModel, resolvedEffort = s.resolveHandoffModelEffort(ctx, scope, step, chosenHarness)
				break
			}
		}
	}
	if chosenHarness == "" || chosenRes.Chosen == nil {
		g, gateErr := s.escalateGate(ctx, scope, matter, step, failedRun, domain.GateKindBudgetCap,
			"No fallback harness available",
			fmt.Sprintf("Harness %q hit quota limit and no configured fallback candidate has an online healthy node.", failedRun.HarnessInstanceID))
		if gateErr != nil {
			return HandoffResult{}, gateErr
		}
		return HandoffResult{EscalatedGate: &g}, domain.ErrNodeNotOnline
	}

	// 3. Build deterministic ContextPack handoff prompt and dispatch replacement Run atomically.
	priorEvents, queryErr := s.store.Events().QueryEvents(ctx, scope, domain.EventQuery{RunID: failedRun.ID, Limit: 50, LatestFirst: true})
	if queryErr != nil {
		obs.Logger(ctx).Warn("handoff prior events query failed", "run_id", failedRun.ID, "err", queryErr)
	}
	handoffPrompt := AssembleHandoffPrompt(matter.ContextPack, priorEvents, defaultHandoffMaxChars)
	if strings.TrimSpace(step.Prompt) != "" {
		handoffPrompt = strings.TrimSpace(step.Prompt) + "\n\n---\n\n" + handoffPrompt
	}
	packJSON, err := json.Marshal(matter.ContextPack)
	if err != nil {
		return HandoffResult{}, err
	}

	effectiveWorkdir := failedRun.Workdir
	if failedRun.WorktreePath != "" {
		effectiveWorkdir = failedRun.WorktreePath
	}

	var handoffMaskID string
	if matter.ThreadID != "" {
		if th, tErr := s.store.Threads().GetThread(ctx, scope, matter.ThreadID); tErr == nil {
			handoffMaskID = strings.TrimSpace(th.OriginMaskID)
		}
	}
	nextRun := domain.Run{
		ID:                domain.NewID(),
		TenantID:          scope.TenantID,
		MatterID:          matter.ID,
		StepID:            step.ID,
		NodeID:            chosenRes.Chosen.ID,
		HarnessInstanceID: chosenHarness,
		Model:             resolvedModel,
		ReasoningEffort:   resolvedEffort,
		State:             domain.RunStateQueued,
		ResumeRequested:   new(false),
		WorktreeScope:     failedRun.WorktreeScope,
		ToolProfile:       cmp.Or(failedRun.ToolProfile, domain.ToolProfileStandard),
		Workdir:           effectiveWorkdir,
		RepoDir:           failedRun.RepoDir,
		BaseRef:           failedRun.BaseRef,
		WorktreePath:      failedRun.WorktreePath,
		ReadOnly:          failedRun.ReadOnly,
		FallbackHarnesses: fallbackHarnesses,
		TraceID:           failedRun.TraceID,
		Prompt:            handoffPrompt,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	staticL0, dispatchPrompt := s.prepareMatterL0L3(ctx, scope, matter, nextRun.HarnessInstanceID, nextRun.NodeID, nextRun.Prompt, now)
	repoMounts, remoteRepos := chosenPlan.resolveRunMounts(nextRun.NodeID, nextRun.BaseRef)
	outboxPayload, err := json.Marshal(DispatchStartRunPayload{
		TenantID:              scope.TenantID,
		UserID:                scope.UserID,
		MatterID:              matter.ID,
		StepID:                step.ID,
		ThreadID:              matter.ThreadID,
		RunID:                 nextRun.ID,
		NodeID:                nextRun.NodeID,
		HarnessInstanceID:     nextRun.HarnessInstanceID,
		Model:                 nextRun.Model,
		ReasoningEffort:       nextRun.ReasoningEffort,
		Prompt:                dispatchPrompt,
		ContextPackJSON:       packJSON,
		Workdir:               nextRun.Workdir,
		RepoDir:               nextRun.RepoDir,
		SpaceSlug:             chosenPlan.spaceSlug,
		ProjectSlug:           chosenPlan.projectSlug,
		RepoMounts:            repoMounts,
		RemoteRepos:           remoteRepos,
		RepoAccessMode:        chosenPlan.repoAccessMode,
		BaseRef:               nextRun.BaseRef,
		WorktreeScope:         nextRun.WorktreeScope,
		MaskID:                handoffMaskID,
		ReadOnly:              nextRun.ReadOnly,
		StaticContextMarkdown: staticL0,
		Traceparent:           obs.InjectTraceparent(ctx),
	})
	if err != nil {
		return HandoffResult{}, err
	}

	if err := s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		if err := tx.Runs().IncrementStepHandoff(ctx, scope, step.ID, now); err != nil {
			return err
		}
		if err := tx.Runs().CreateRun(ctx, scope, nextRun); err != nil {
			return err
		}
		if err := tx.Events().AppendEvent(ctx, scope, domain.Event{
			SpaceID:    matter.SpaceID,
			Visibility: domain.VisibilityPrivate,
			Source:     "handoff",
			Identity:   domain.IdentitySystem,
			Kind:       "decision.handoff.dispatched",
			MatterID:   matter.ID,
			StepID:     step.ID,
			RunID:      nextRun.ID,
			NodeID:     nextRun.NodeID,
			TraceID:    failedRun.TraceID,
			Summary:    fmt.Sprintf("Handed off from %s to %s on node %s (parked_session=%s)", failedRun.HarnessInstanceID, chosenHarness, nextRun.NodeID, failedRun.ParkedSessionID),
			OccurredAt: now,
		}); err != nil {
			return err
		}
		return tx.Outbox().EnqueueOutbox(ctx, scope, domain.OutboxTask{
			ID:             domain.NewID(),
			Topic:          OutboxTopicNodeStartRun,
			PayloadJSON:    outboxPayload,
			IdempotencyKey: "start_run:" + nextRun.ID,
			TraceID:        failedRun.TraceID,
			RunAt:          now,
			MaxAttempts:    5,
		})
	}); err != nil {
		return HandoffResult{}, fmt.Errorf("engine.handoff.tx: %w", err)
	}

	s.metrics.HarnessHandoffs.WithLabelValues(failedRun.HarnessInstanceID, chosenHarness, "quota").Inc()
	return HandoffResult{ReplacementRun: &nextRun}, nil
}

func (s *Service) escalateGate(
	ctx context.Context,
	scope domain.AuthScope,
	matter domain.Matter,
	step domain.Step,
	run domain.Run,
	kind domain.GateKind,
	title, summary string,
) (domain.Gate, error) {
	now := s.now()
	g := domain.Gate{
		ID:             domain.NewID(),
		TenantID:       scope.TenantID,
		SpaceID:        matter.SpaceID,
		MatterID:       matter.ID,
		StepID:         step.ID,
		RunID:          run.ID,
		OwnerUserID:    scope.UserID,
		Kind:           kind,
		Priority:       domain.GatePriorityUrgent,
		State:          domain.GateStateOpen,
		Title:          title,
		Summary:        summary,
		IdempotencyKey: "escalate:" + run.ID + ":" + string(kind),
		Options: []domain.GateOption{
			{ID: "retry", Label: "Retry"},
			{ID: "abort", Label: "Cancel Matter", Style: "danger"},
		},
		CreatedAt: now,
		UpdatedAt: now,
	}
	err := s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		if err := tx.Gates().CreateGate(ctx, scope, g); err != nil {
			return err
		}
		if step.State == domain.StepStateRunning {
			if err := tx.Runs().TransitionStepState(ctx, scope, step.ID, domain.StepStateRunning, domain.StepStateBlocked, now); err != nil {
				return err
			}
		}
		if matter.State == domain.MatterStateActive {
			if err := tx.Matters().TransitionMatterState(ctx, scope, matter.ID, domain.MatterStateActive, domain.MatterStateWaitingHuman, now); err != nil {
				return err
			}
			if err := enqueueMatterMilestoneTx(ctx, tx, scope, matter, domain.MatterStateActive, domain.MatterStateWaitingHuman, title+": "+summary, now); err != nil {
				return err
			}
		}
		return tx.Events().AppendEvent(ctx, scope, domain.Event{
			SpaceID:    matter.SpaceID,
			Visibility: domain.VisibilityPrivate,
			Source:     "engine",
			Identity:   domain.IdentitySystem,
			Kind:       "gate.opened",
			MatterID:   matter.ID,
			StepID:     step.ID,
			RunID:      run.ID,
			GateID:     g.ID,
			TraceID:    run.TraceID,
			Summary:    title + ": " + summary,
			OccurredAt: now,
		})
	})
	return g, err
}

// resolveHandoffModelEffort looks up the matching fallback CapabilityProfile in step.CapabilityID's
// FallbackIDs chain for chosenHarness so quota handoff carries the intended small/fallback model.
func (s *Service) resolveHandoffModelEffort(ctx context.Context, scope domain.AuthScope, step domain.Step, chosenHarness string) (string, string) {
	capID := strings.TrimSpace(step.CapabilityID)
	if capID == "" || s.store == nil {
		return "", ""
	}
	profiles, err := s.store.Capabilities().ListCapabilityProfiles(ctx, scope)
	if err != nil {
		return "", ""
	}
	byID := make(map[string]domain.CapabilityProfile, len(profiles))
	for _, p := range profiles {
		if p.Enabled {
			byID[p.ID] = p
		}
	}
	primary, ok := byID[capID]
	if !ok {
		return "", ""
	}
	// First check ordered Candidates inside the role (including FollowCapabilityID resolution).
	for _, cand := range resolveRoleCandidates(primary, byID) {
		if cand.HarnessInstanceID == chosenHarness {
			return strings.TrimSpace(cand.Model), strings.TrimSpace(cand.ReasoningEffort)
		}
	}
	queue := append([]string(nil), primary.FallbackIDs...)
	seen := map[string]bool{primary.ID: true}
	for len(queue) > 0 {
		fid := strings.TrimSpace(queue[0])
		queue = queue[1:]
		if fid == "" || seen[fid] {
			continue
		}
		seen[fid] = true
		fb, exists := byID[fid]
		if !exists {
			continue
		}
		for _, cand := range resolveRoleCandidates(fb, byID) {
			if cand.HarnessInstanceID == chosenHarness {
				return strings.TrimSpace(cand.Model), strings.TrimSpace(cand.ReasoningEffort)
			}
		}
		queue = append(queue, fb.FallbackIDs...)
	}
	return "", ""
}
