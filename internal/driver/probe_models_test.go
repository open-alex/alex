package driver

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestProbeClaudeModelsFromSettings(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	settings := `{
		"model": "vendor/custom-coder-1",
		"env": {
			"ANTHROPIC_DEFAULT_OPUS_MODEL": "claude-opus-x",
			"ANTHROPIC_DEFAULT_SONNET_MODEL": "claude-sonnet-x"
		},
		"modelPicker": {
			"options": [
				{"model": "vendor/custom-coder-1", "label": "Coder"},
				{"model": "vendor/fast-scan-2", "label": "Fast"}
			]
		}
	}`
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(settings), 0o600); err != nil {
		t.Fatalf("write settings.json: %v", err)
	}

	desc := DefaultDescriptorForProfile(context.Background(), InstanceProfile{
		ID:   "claude-code",
		Kind: "claude-code",
		Env:  map[string]string{"CLAUDE_CONFIG_DIR": dir},
	})
	if !desc.ModelsProbed {
		t.Fatalf("expected ModelsProbed=true, got false")
	}
	if desc.ProbeSource != "settings.json" {
		t.Fatalf("expected ProbeSource=settings.json, got %q", desc.ProbeSource)
	}
	if desc.DefaultModel != "vendor/custom-coder-1" {
		t.Fatalf("expected DefaultModel=vendor/custom-coder-1, got %q", desc.DefaultModel)
	}
	for _, want := range []string{"vendor/custom-coder-1", "claude-opus-x", "claude-sonnet-x", "vendor/fast-scan-2"} {
		if !slices.Contains(desc.AvailableModels, want) {
			t.Fatalf("missing model %q in %v", want, desc.AvailableModels)
		}
	}
}

func TestProbeClaudeModelsEmptyDoesNotFabricate(t *testing.T) {
	t.Parallel()
	emptyDir := t.TempDir()
	desc := DefaultDescriptorForProfile(context.Background(), InstanceProfile{
		ID:   "claude-code",
		Kind: "claude-code",
		Env:  map[string]string{"CLAUDE_CONFIG_DIR": emptyDir},
	})
	if desc.ModelsProbed {
		t.Fatalf("expected ModelsProbed=false when settings.json absent, got true (models=%v)", desc.AvailableModels)
	}
	if len(desc.AvailableModels) != 0 {
		t.Fatalf("expected zero fabricated models, got %v", desc.AvailableModels)
	}
}

func TestProbeCodexModelsFromConfigAndCatalog(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	catalogPath := filepath.Join(dir, "custom-models.json")
	catalog := `{
		"models": [
			{"slug": "gpt-test-1", "visibility": "list"},
			{"slug": "gpt-hidden-internal", "visibility": "hide"},
			{"slug": "gpt-test-2", "visibility": "list"}
		]
	}`
	if err := os.WriteFile(catalogPath, []byte(catalog), 0o600); err != nil {
		t.Fatalf("write catalog: %v", err)
	}
	cfg := "model = \"gpt-test-primary\"\nmodel_reasoning_effort = \"high\"\nmodel_catalog_json = \"" + filepath.ToSlash(catalogPath) + "\"\n\n[profiles.fast]\nmodel = \"gpt-test-fast\"\n"
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(cfg), 0o600); err != nil {
		t.Fatalf("write config.toml: %v", err)
	}

	desc := DefaultDescriptorForProfile(context.Background(), InstanceProfile{
		ID:   "codex",
		Kind: "codex",
		Env:  map[string]string{"CODEX_HOME": dir},
	})
	if !desc.ModelsProbed {
		t.Fatalf("expected ModelsProbed=true")
	}
	if desc.DefaultModel != "gpt-test-primary" {
		t.Fatalf("expected DefaultModel=gpt-test-primary, got %q", desc.DefaultModel)
	}
	if desc.DefaultEffort != "high" {
		t.Fatalf("expected DefaultEffort=high, got %q", desc.DefaultEffort)
	}
	for _, want := range []string{"gpt-test-primary", "gpt-test-fast", "gpt-test-1", "gpt-test-2"} {
		if !slices.Contains(desc.AvailableModels, want) {
			t.Fatalf("missing expected model %q in %v", want, desc.AvailableModels)
		}
	}
	if slices.Contains(desc.AvailableModels, "gpt-hidden-internal") {
		t.Fatalf("hidden model should be excluded from %v", desc.AvailableModels)
	}
}

func TestLegacyStubModelsInNodeTomlFallThroughToRealProbe(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"model":"vendor/live-model"}`), 0o600); err != nil {
		t.Fatalf("write settings.json: %v", err)
	}
	desc := DefaultDescriptorForProfile(context.Background(), InstanceProfile{
		ID:              "claude-code",
		Kind:            "claude-code",
		AvailableModels: []string{"sonnet", "opus", "haiku", "claude-opus-4-6", "claude-sonnet-4-6", "claude-haiku-4-5"},
		Env:             map[string]string{"CLAUDE_CONFIG_DIR": dir},
	})
	if !desc.ModelsProbed || desc.ProbeSource != "settings.json" {
		t.Fatalf("expected legacy stub to fall through to settings.json probe, got probed=%v source=%q", desc.ModelsProbed, desc.ProbeSource)
	}
	if !slices.Equal(desc.AvailableModels, []string{"vendor/live-model"}) {
		t.Fatalf("expected [vendor/live-model], got %v", desc.AvailableModels)
	}
}
