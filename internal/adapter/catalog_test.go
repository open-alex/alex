package adapter

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/testprog"
)

func TestProbeFakeCatalog(t *testing.T) {
	cat := ProbeFakeCatalog()
	if cat.DefaultModel != "fake-default" || len(cat.Models) < 3 {
		t.Fatalf("unexpected fake catalog: %+v", cat)
	}
	caps := CatalogToCapabilities(cat)
	if _, ok := caps["catalog"]; !ok {
		t.Fatalf("missing catalog key in capabilities")
	}
}

func TestProbeClaudeCatalogFromFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "settings.json")
	raw := `{
		"model": "claude-opus-5-5",
		"modelSettings": {
			"claude-opus-5-5": {"effortLevel": "xhigh"}
		},
		"modelPicker": {
			"options": [
				{"model": "claude-sonnet-5-5", "label": "Sonnet 5.5", "description": "fast"},
				{"model": "claude-opus-5-5", "label": "Opus 5.5", "description": "strong"}
			]
		},
		"env": {"ANTHROPIC_API_KEY": "should-never-appear"}
	}`
	if err := os.WriteFile(p, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	cat := ProbeClaudeCatalogFromFile(p)
	if cat.DefaultModel != "claude-opus-5-5" || cat.DefaultEffort != "xhigh" {
		t.Fatalf("unexpected defaults: %+v", cat)
	}
	if len(cat.Models) != 2 {
		t.Fatalf("expected 2 models, got %d", len(cat.Models))
	}
	if !cat.Models[1].IsDefault || cat.Models[1].DefaultEffort != "xhigh" {
		t.Fatalf("expected opus default with xhigh effort: %+v", cat.Models[1])
	}
}

func TestNormalizeClaudeEffort(t *testing.T) {
	cases := map[string]string{
		"":           "",
		"default":    "",
		"low":        "low",
		"HIGH":       "high",
		"xhigh":      "xhigh",
		"ultra":      "max",
		"persistent": "max",
	}
	for in, want := range cases {
		if got := NormalizeClaudeEffort(in); got != want {
			t.Errorf("NormalizeClaudeEffort(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseCodexConfigDefaults(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.toml")
	raw := `model = "gpt-6.3-astra"
model_reasoning_effort = "high"

[other_section]
model = "should-ignore"
`
	if err := os.WriteFile(p, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	m, eff := parseCodexConfigDefaults(p)
	if m != "gpt-6.3-astra" || eff != "high" {
		t.Fatalf("got model=%q effort=%q", m, eff)
	}
}

func TestProbeHarnessCatalogFake(t *testing.T) {
	cat := ProbeHarnessCatalog(t.Context(), domain.HarnessFake, "")
	if len(cat.Models) == 0 || cat.UpdatedAt == "" {
		t.Fatalf("unexpected catalog: %+v", cat)
	}
}

func TestParseAgyModelsOutputAndEffort(t *testing.T) {
	raw := "Fetching available models...\ngemini-4-neon-high\tGemini Neon (High)\ngemini-4-neon-low\tGemini Neon (Low)\nclaude-opus-5-5-low\tClaude Opus 5.5 (Low)\n"
	cat := ParseAgyModelsOutput(raw)
	if cat.Source != "agy_models" || cat.DefaultModel != "gemini-4-neon-high" || len(cat.Models) != 3 {
		t.Fatalf("unexpected agy catalog: %+v", cat)
	}
	if !cat.Models[0].IsDefault || cat.Models[1].Label != "Gemini Neon (Low)" {
		t.Fatalf("unexpected agy models: %+v", cat.Models)
	}
	if efforts := cat.Models[1].SupportedEfforts; efforts == nil || len(efforts) != 0 {
		t.Fatalf("its models leave no choice of effort, got %v", efforts)
	}
	if got := NormalizeAgyEffort("ultra"); got != "max" {
		t.Fatalf("want max for ultra, got %q", got)
	}
	if got := NormalizeAgyEffort("none"); got != "none" {
		t.Fatalf("want none, got %q", got)
	}
}

func TestProbeAgyCatalogNeedsAuthDetection(t *testing.T) {
	dir := t.TempDir()
	authScript := filepath.Join(dir, "agy-auth.sh")
	if err := testprog.WriteFile(authScript, []byte("#!/bin/sh\necho 'Error: Please sign in to view available models.' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cat := probeAgyCatalog(t.Context(), authScript)
	if cat.Source != "agy_needs_auth" || len(cat.Models) != 0 {
		t.Fatalf("expected agy_needs_auth with 0 models, got %+v", cat)
	}

	loginScript := filepath.Join(dir, "agy-login.sh")
	if err := testprog.WriteFile(loginScript, []byte("#!/bin/sh\necho 'please login first'\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	catLogin := probeAgyCatalog(t.Context(), loginScript)
	if catLogin.Source != "agy_needs_auth" {
		t.Fatalf("expected agy_needs_auth for login error, got %+v", catLogin)
	}

	failScript := filepath.Join(dir, "agy-fail.sh")
	if err := testprog.WriteFile(failScript, []byte("#!/bin/sh\necho 'network timeout' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	catFail := probeAgyCatalog(t.Context(), failScript)
	if catFail.Source != "agy_fallback" {
		t.Fatalf("expected agy_fallback for generic error, got %+v", catFail)
	}
}

// On a busy machine "agy models" takes 2.5 to 4.4 seconds.
func TestAgyMayTakeItsTimeToListItsModels(t *testing.T) {
	t.Parallel()
	slow := filepath.Join(t.TempDir(), "agy.sh")
	if err := testprog.WriteFile(slow, []byte("#!/bin/sh\nsleep 4.6\nprintf 'gemini-3-pro\\tGemini 3 Pro\\n'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if cat := probeAgyCatalog(t.Context(), slow); len(cat.Models) != 1 {
		t.Fatalf("gave up on it: %+v", cat)
	}
}

func TestProbePiCatalog(t *testing.T) {
	cat := ProbeHarnessCatalog(t.Context(), HarnessPi, "")
	if len(cat.Models) == 0 || cat.Source != "pi_provider_fallback" {
		t.Fatalf("unexpected pi catalog: %+v", cat)
	}
}
