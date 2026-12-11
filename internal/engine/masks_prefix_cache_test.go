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
	maskCtx := &engine.ChannelMaskWithDocs{
		Mask: domain.ChannelMask{
			ID:                     "oncall-duty",
			DisplayName:            "Oncall Helper",
			Visibility:             domain.VisibilitySpace,
			AllowedToolsRestricted: true,
			AllowedTools:           []string{"alex_list_nodes", "alex_list_capabilities"},
			PassRulesToSteps:       true,
			Enabled:                true,
		},
		AgentsMarkdown: "Always include impact radius and rollback command before closing.",
		SoulMarkdown:   "Respond in a calm, incident-commander tone.",
	}

	baseOnly := engine.BuildL0StaticContext(owner, nil, false)
	stepL0 := engine.BuildL0StaticContext(owner, maskCtx, false)
	turnL0 := engine.BuildL0StaticContext(owner, maskCtx, true)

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
	maskNoPass := *maskCtx
	maskNoPass.Mask.PassRulesToSteps = false
	stepNoPass := engine.BuildL0StaticContext(owner, &maskNoPass, false)
	if stepNoPass != baseOnly {
		t.Fatalf("expected stepL0 == baseOnly when PassRulesToSteps=false")
	}
	if err := domain.ValidateMaskID("default"); err == nil {
		t.Fatalf("expected reserved mask id 'default' to be rejected")
	}
}
