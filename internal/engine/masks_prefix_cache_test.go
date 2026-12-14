package engine_test

import (
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
)

func TestBuildL0StaticContextStrictThreeBlockPrefixCache(t *testing.T) {
	t.Parallel()
	owner := domain.OwnerProfile{
		Name:        "Owner",
		Location:    "Remote",
		Timezone:    "UTC",
		Preferences: "Be concise and verify assumptions.",
	}
	privateMask := &engine.ChannelMaskWithDocs{
		Mask: domain.ChannelMask{
			ID:                     "oncall-duty",
			DisplayName:            "Oncall Helper",
			Visibility:             domain.VisibilityPrivate,
			AllowedToolsRestricted: true,
			AllowedTools:           []string{"alex_list_nodes", "alex_list_capabilities"},
			PassRulesToSteps:       true,
			Enabled:                true,
		},
		AgentsMarkdown: "Always include impact radius and rollback command before closing.",
		SoulMarkdown:   "Respond in a calm, incident-commander tone.",
	}

	baseOnly := engine.BuildL0StaticContext(owner, nil, false, domain.AudienceOwnerPrivate)
	stepL0 := engine.BuildL0StaticContext(owner, privateMask, false, domain.AudienceOwnerPrivate)
	turnL0 := engine.BuildL0StaticContext(owner, privateMask, true, domain.AudienceOwnerPrivate)

	if !strings.HasPrefix(stepL0, baseOnly) {
		t.Fatalf("Block 1 mismatch: stepL0 does not share byte-identical prefix with baseOnly")
	}
	if !strings.HasPrefix(turnL0, baseOnly) {
		t.Fatalf("Block 1 mismatch: turnL0 does not share byte-identical prefix with baseOnly")
	}
	if !strings.HasPrefix(turnL0, stepL0) {
		t.Fatalf("Blocks 1+2 mismatch: turnL0 must share byte-identical prefix with stepL0 for Prefix Cache hits")
	}
	if !strings.Contains(stepL0, "Always include impact radius") {
		t.Fatalf("expected Block 2 channel rules inside stepL0 when PassRulesToSteps=true")
	}
	if strings.Contains(stepL0, "incident-commander tone") {
		t.Fatalf("Block 3 soul.md must be omitted from background child stepL0")
	}
	rulesIdx := strings.Index(turnL0, "## Channel Operating Rules")
	soulIdx := strings.Index(turnL0, "## Channel Persona Mask: Oncall Helper")
	if rulesIdx < 0 || soulIdx < 0 || soulIdx <= rulesIdx {
		t.Fatalf("expected Block 3 soul.md strictly after Block 2 rules (rules=%d soul=%d)", rulesIdx, soulIdx)
	}
	// Tool allowlist must be deterministically sorted regardless of input slice order.
	wantSorted := "alex_list_capabilities, alex_list_nodes"
	if !strings.Contains(stepL0, wantSorted) {
		t.Fatalf("expected sorted tool allowlist %q in Block 2, got %q", wantSorted, stepL0)
	}

	// Disabling PassRulesToSteps collapses child stepL0 back to byte-identical Block 1.
	maskNoPass := *privateMask
	maskNoPass.Mask.PassRulesToSteps = false
	stepNoPass := engine.BuildL0StaticContext(owner, &maskNoPass, false, domain.AudienceOwnerPrivate)
	if stepNoPass != baseOnly {
		t.Fatalf("expected stepL0 == baseOnly when PassRulesToSteps=false")
	}

	// Non-private (space / external_safe) masks physically strip private OwnerProfile fields and private policy
	// while still maintaining byte-identical Blocks 1+2 between stepL0 and turnL0.
	scopedMask := *privateMask
	scopedMask.Mask.Visibility = domain.VisibilityExternalSafe
	scopedStepL0 := engine.BuildL0StaticContext(owner, &scopedMask, false, domain.AudienceExternalPerson)
	scopedTurnL0 := engine.BuildL0StaticContext(owner, &scopedMask, true, domain.AudienceExternalPerson)
	if !strings.HasPrefix(scopedTurnL0, scopedStepL0) {
		t.Fatalf("scoped turnL0 must share byte-identical Blocks 1+2 with scopedStepL0")
	}
	for _, forbidden := range []string{"Owner Name:", "Base Location:", "Be concise and verify assumptions", "alex_open_matter", "alex_list_capabilities"} {
		if strings.Contains(scopedStepL0, forbidden) && forbidden != "alex_list_capabilities" {
			t.Fatalf("external_safe L0 must strip private field/policy %q", forbidden)
		}
	}
	if strings.Contains(scopedStepL0, "Owner Kernel") || strings.Contains(scopedStepL0, "Alex Core Operating Policy") {
		t.Fatalf("external_safe L0 must not include private Owner Kernel or Core Policy:\n%s", scopedStepL0)
	}
	if !strings.Contains(scopedStepL0, "- Timezone: UTC") {
		t.Fatalf("external_safe L0 should preserve neutral timezone:\n%s", scopedStepL0)
	}
	if err := domain.ValidateMaskID("default"); err == nil {
		t.Fatalf("expected reserved mask id 'default' to be rejected")
	}
}
