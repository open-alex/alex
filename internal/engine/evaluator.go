package engine

import (
	"fmt"
	"strings"

	"github.com/open-alex/alex/internal/domain"
)

const evaluatorStepName = "evaluator_verify"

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
			"Independent read-only verification for Matter %q (intent: %s). Inspect the diff, test results, and acceptance criteria strictly without editing files; report concrete defects or confirm readiness for human review.",
			matter.Title,
			strings.TrimSpace(matter.ContextPack.Intent),
		),
	}
	out := make([]PlannedStepSpec, 0, len(specs)+1)
	out = append(out, specs...)
	out = append(out, evalSpec)
	return out
}
