package engine

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"regexp"
	"strings"

	"github.com/open-alex/alex/internal/domain"
)

const evaluatorStepName = "evaluator_verify"

// EvaluatorVerdict represents the parsed structured outcome of a verification step.
type EvaluatorVerdict string

const (
	// VerdictPass indicates an explicit positive verification verdict.
	VerdictPass EvaluatorVerdict = "pass"
	// VerdictFail indicates an explicit failed verification verdict.
	VerdictFail EvaluatorVerdict = "fail"
	// VerdictMissing indicates the evaluator exited without emitting an explicit structured verdict.
	VerdictMissing EvaluatorVerdict = "missing"
)

var (
	reVerdictLine = regexp.MustCompile(`(?im)^\s*(?:[-*#>\s]|\*\*|__)*verdict\s*[:=]\s*(?:\*\*|__|[\x60"'])*\s*(pass|fail|passed|failed|reject|rejected|approve|approved)\b(.*)$`)
	reJSONVerdict = regexp.MustCompile(`(?s)\{[^{}]*"verdict"\s*:\s*"[^"]+"[^{}]*\}`)
)

// IsEvaluatorStep reports whether name is the Alex auto-attached independent evaluator step.
func IsEvaluatorStep(name string) bool {
	return strings.EqualFold(strings.TrimSpace(name), evaluatorStepName)
}

// IsVerificationStep reports whether name matches a verification/evaluation step naming convention.
func IsVerificationStep(name string) bool {
	return isVerificationStepName(name)
}

// ParseEvaluatorVerdict extracts an explicit structured PASS/FAIL verdict from evaluator output.
// It uses the LAST verdict marker in the text (so instructions quoted near the top never mask
// the final conclusion) and fails closed (VerdictMissing) when no explicit verdict was emitted.
func ParseEvaluatorVerdict(text string) (EvaluatorVerdict, string) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return VerdictMissing, "evaluator produced empty output without explicit VERDICT: PASS"
	}
	if matches := reVerdictLine.FindAllStringSubmatch(trimmed, -1); len(matches) > 0 {
		last := matches[len(matches)-1]
		token := strings.ToLower(strings.TrimSpace(last[1]))
		detail := strings.TrimSpace(strings.Trim(last[2], "*_`—:- "))
		switch token {
		case "pass", "passed", "approve", "approved":
			return VerdictPass, detail
		case "fail", "failed", "reject", "rejected":
			if detail == "" {
				detail = "evaluator reported VERDICT: FAIL"
			}
			return VerdictFail, detail
		}
	}
	if jsonBlocks := reJSONVerdict.FindAllString(trimmed, -1); len(jsonBlocks) > 0 {
		var obj struct {
			Verdict string `json:"verdict"`
			Reason  string `json:"reason"`
			Summary string `json:"summary"`
		}
		if err := json.Unmarshal([]byte(jsonBlocks[len(jsonBlocks)-1]), &obj); err == nil {
			detail := strings.TrimSpace(obj.Reason)
			if detail == "" {
				detail = strings.TrimSpace(obj.Summary)
			}
			switch strings.ToLower(strings.TrimSpace(obj.Verdict)) {
			case "pass", "passed", "approve", "approved":
				return VerdictPass, detail
			case "fail", "failed", "reject", "rejected":
				if detail == "" {
					detail = "evaluator reported JSON verdict=fail"
				}
				return VerdictFail, detail
			}
		}
	}
	return VerdictMissing, "evaluator exited 0 without explicit structured VERDICT: PASS"
}

func isVerificationStepName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	for _, token := range []string{"verify", "eval", "review", "audit", "validate", "check"} {
		if strings.Contains(lower, token) {
			return true
		}
	}
	return false
}

// shouldAttachReadOnlyEvaluator returns true when a Matter represents a high-risk code/incident
// mutation plan that does not already include an explicit verification/evaluation step.
func shouldAttachReadOnlyEvaluator(matter domain.Matter, existing []domain.Step, specs []PlannedStepSpec) bool {
	if len(specs) == 0 || matter.Mode == domain.MatterModeDesign {
		return false
	}
	highRisk := matter.Kind == domain.MatterKindCoding || matter.Kind == domain.MatterKindIncident
	if !highRisk {
		for _, sp := range specs {
			if !sp.ReadOnly && strings.TrimSpace(sp.RepoDir) != "" {
				highRisk = true
				break
			}
		}
	}
	if !highRisk {
		return false
	}
	for _, st := range existing {
		if isVerificationStepName(st.Name) {
			return false
		}
	}
	for _, sp := range specs {
		if isVerificationStepName(sp.Name) {
			return false
		}
	}
	return true
}

// appendReadOnlyEvaluatorStep appends a terminal read-only independent Evaluator step depending
// on all leaf steps of specs, preferring a cross-harness reviewer when non-mock harnesses are used.
func appendReadOnlyEvaluatorStep(matter domain.Matter, specs []PlannedStepSpec, defaultFallbacks []string) []PlannedStepSpec {
	depended := make(map[string]bool, len(specs))
	for _, sp := range specs {
		for _, d := range sp.DependsOn {
			depended[strings.TrimSpace(d)] = true
		}
	}
	leaves := make([]string, 0, len(specs))
	var primaryHarness, repoDir, workdir, baseRef string
	for _, sp := range specs {
		name := strings.TrimSpace(sp.Name)
		if !depended[name] {
			leaves = append(leaves, name)
		}
		if primaryHarness == "" && sp.HarnessInstanceID != "" {
			primaryHarness = sp.HarnessInstanceID
		}
		if repoDir == "" && sp.RepoDir != "" {
			repoDir = sp.RepoDir
		}
		if workdir == "" && sp.Workdir != "" {
			workdir = sp.Workdir
		}
		if baseRef == "" && sp.BaseRef != "" {
			baseRef = sp.BaseRef
		}
	}
	evalHarness := primaryHarness
	if evalHarness == "" {
		evalHarness = "mock"
	}
	if evalHarness != "mock" {
		for _, candidate := range defaultFallbacks {
			if candidate != "" && candidate != evalHarness {
				evalHarness = candidate
				break
			}
		}
	}
	evalSpec := PlannedStepSpec{
		Name:              evaluatorStepName,
		HarnessInstanceID: evalHarness,
		Workdir:           workdir,
		RepoDir:           repoDir,
		BaseRef:           baseRef,
		ReadOnly:          true,
		DependsOn:         leaves,
		Prompt: fmt.Sprintf(
			"Independent read-only verification for Matter %q (intent: %s). Inspect the diff, test results, and acceptance criteria strictly without editing files; report concrete defects or confirm readiness for human review.\n\nYou MUST conclude with an explicit final line in exact format:\nVERDICT: PASS\nor:\nVERDICT: FAIL - <concise blocking defects>",
			matter.Title,
			strings.TrimSpace(matter.ContextPack.Intent),
		),
	}
	out := make([]PlannedStepSpec, 0, len(specs)+1)
	out = append(out, specs...)
	out = append(out, evalSpec)
	return out
}

func (s *Service) openEvaluatorFailedGate(ctx context.Context, scope domain.AuthScope, run domain.Run, reason string) {
	if run.MatterID == "" {
		return
	}
	matter, err := s.store.Matters().GetMatter(ctx, scope, run.MatterID)
	if err != nil {
		return
	}
	now := s.now()
	if strings.TrimSpace(reason) == "" {
		reason = "独立验收未给出明确 VERDICT: PASS，需要人工复核。"
	}
	g := domain.Gate{
		ID:             domain.NewID(),
		TenantID:       scope.TenantID,
		SpaceID:        matter.SpaceID,
		ThreadID:       matter.ThreadID,
		MatterID:       matter.ID,
		StepID:         run.StepID,
		RunID:          run.ID,
		OwnerUserID:    scope.UserID,
		Kind:           domain.GateKindHumanQuestion,
		Priority:       domain.GatePriorityUrgent,
		State:          domain.GateStateOpen,
		Title:          fmt.Sprintf("验收未通过：%s", matter.Title),
		Summary:        reason,
		IdempotencyKey: "evaluator:failed:" + run.ID,
		Options: []domain.GateOption{
			{ID: "retry", Label: "重新验收"},
			{ID: "abort", Label: "取消事项", Style: "danger"},
		},
		CreatedAt: now,
		UpdatedAt: now,
	}
	txErr := s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		if err := tx.Gates().CreateGate(ctx, scope, g); err != nil {
			return err
		}
		if cur, mErr := tx.Matters().GetMatter(ctx, scope, matter.ID); mErr == nil && cur.State == domain.MatterStateActive {
			if err := tx.Matters().TransitionMatterState(ctx, scope, cur.ID, domain.MatterStateActive, domain.MatterStateWaitingHuman, now); err != nil {
				return err
			}
			if err := enqueueMatterMilestoneTx(ctx, tx, scope, cur, domain.MatterStateActive, domain.MatterStateWaitingHuman, reason, now); err != nil {
				return err
			}
		}
		return tx.Events().AppendEvent(ctx, scope, domain.Event{
			SpaceID:    matter.SpaceID,
			Visibility: domain.VisibilitySpace,
			Source:     "evaluator",
			Identity:   domain.IdentitySystem,
			Kind:       "decision.evaluator.rejected",
			ThreadID:   matter.ThreadID,
			MatterID:   matter.ID,
			StepID:     run.StepID,
			RunID:      run.ID,
			GateID:     g.ID,
			TraceID:    run.TraceID,
			Summary:    reason,
			OccurredAt: now,
		})
	})
	if txErr == nil && s.onGateOpened != nil {
		s.onGateOpened(g)
	}
}
