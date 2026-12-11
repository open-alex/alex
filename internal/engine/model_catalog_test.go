package engine_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/sqlite"
)

func TestModelCatalogSyncTelemetryAndStarterSuggestions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "alex.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	fakeCatalog := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("ETag", `"v1"`)
		_, _ = w.Write([]byte(`{
			"anthropic": {
				"id": "anthropic",
				"models": {
					"claude-opus-5-5": {
						"id": "claude-opus-5-5",
						"name": "Claude Opus 5.5",
						"description": "Claude model for long-running agentic coding and knowledge work",
						"family": "claude-opus",
						"attachment": true,
						"reasoning": true,
						"modalities": {"input": ["text", "image"]},
						"limit": {"context": 1000000, "output": 32768},
						"cost": {"input": 15, "output": 75},
						"reasoning_options": [{"type": "effort", "values": ["low", "medium", "high"]}]
					}
				}
			},
			"google": {
				"id": "google",
				"models": {
					"gemini-4-neon": {
						"id": "gemini-4-neon",
						"name": "Gemini 4 Neon",
						"description": "Fast frontier multimodal model",
						"attachment": true,
						"reasoning": true,
						"modalities": {"input": ["text", "image"]},
						"limit": {"context": 1048576, "output": 65536},
						"cost": {"input": 1.5, "output": 6}
					},
					"gemini-4-carbon": {
						"id": "gemini-4-carbon",
						"name": "Gemini 4 Carbon",
						"description": "Low-cost high-throughput scanner",
						"attachment": true,
						"reasoning": true,
						"limit": {"context": 1048576, "output": 32768},
						"cost": {"input": 0.35, "output": 1.5}
					}
				}
			}
		}`))
	}))
	defer fakeCatalog.Close()

	scope := domain.DefaultAuthScope()
	now := time.Now().UTC()
	for _, n := range []domain.Node{
		{
			ID: "node-mac", TenantID: scope.TenantID, Name: "Mac", State: domain.NodeStateOnline,
			CapacitySlots: 4, HarnessInstances: []string{"claude-code", "codex", "agy"},
			HarnessDescriptors: []domain.HarnessDescriptor{
				{ID: "claude-code", Kind: "claude-code", DefaultModel: "claude-opus-5-5", AvailableModels: []string{"claude-opus-5-5"}, ModelsProbed: true, ProbeSource: "settings.json"},
				{ID: "codex", Kind: "codex", DefaultModel: "gpt-5.4", AvailableModels: []string{"gpt-5.4"}, ModelsProbed: true, ProbeSource: "config.toml"},
				{ID: "agy", Kind: "agy", DefaultModel: "gemini-4-neon-medium", AvailableModels: []string{"gemini-4-neon-medium", "gemini-4-carbon-low"}, ModelsProbed: true, ProbeSource: "agy models"},
			},
			UpdatedAt: now,
		},
		{
			ID: "node-linux", TenantID: scope.TenantID, Name: "Linux Box", State: domain.NodeStateOnline,
			CapacitySlots: 4, HarnessInstances: []string{"claude-code", "agy"},
			HarnessDescriptors: []domain.HarnessDescriptor{
				{ID: "claude-code", Kind: "claude-code", DefaultModel: "gateway/coder-v1", AvailableModels: []string{"gateway/coder-v1"}, ModelsProbed: true, ProbeSource: "settings.json"},
				{ID: "agy", Kind: "agy", DefaultModel: "gemini-4-neon-medium", AvailableModels: []string{"gemini-4-neon-medium", "gemini-4-carbon-low"}, ModelsProbed: true, ProbeSource: "agy models"},
			},
			UpdatedAt: now,
		},
	} {
		if err := st.Nodes().UpsertNode(ctx, scope, n); err != nil {
			t.Fatalf("UpsertNode(%s): %v", n.ID, err)
		}
	}

	svc := engine.NewService(st, obs.NewMetrics())
	defer svc.Close()
	svc.SetModelCatalogEndpoint(fakeCatalog.URL)

	snap, err := svc.GetModelCatalogSnapshot(ctx, scope, nil, true)
	if err != nil {
		t.Fatalf("GetModelCatalogSnapshot: %v", err)
	}
	if !snap.CatalogAvailable {
		t.Fatalf("expected CatalogAvailable=true")
	}
	opus, ok := snap.Models["claude-opus-5-5"]
	if !ok || !opus.FoundInCatalog || !opus.SupportsVision || opus.RecommendedCostTier != "high" {
		t.Fatalf("unexpected opus intel: %+v", opus)
	}
	// Effort suffix stripping matches gemini-4-neon-medium -> gemini-4-neon.
	neon, ok := snap.Models["gemini-4-neon-medium"]
	if !ok || !neon.FoundInCatalog || neon.MatchedID != "gemini-4-neon" {
		t.Fatalf("expected effort-stripped match for gemini-4-neon-medium, got %+v", neon)
	}
	// Private gateway model must honestly report FoundInCatalog=false.
	priv, ok := snap.Models["gateway/coder-v1"]
	if !ok || priv.FoundInCatalog || !slices.Contains(priv.RecommendedTags, "intranet") {
		t.Fatalf("unexpected unlisted gateway intel: %+v", priv)
	}

	// Starter recommendations should distinguish node-mac (claude-opus-5-5) vs node-linux (gateway/coder-v1)
	// while keeping shared AGY models portable (node_id == "").
	recs, err := svc.SuggestStarterCapabilities(ctx, scope)
	if err != nil {
		t.Fatalf("SuggestStarterCapabilities: %v", err)
	}
	var sawMacCoding, sawLinuxCoding, sawPortableGeneral bool
	for _, r := range recs {
		if r.NodeID == "node-mac" && r.Model == "claude-opus-5-5" {
			sawMacCoding = true
		}
		if r.NodeID == "node-linux" && r.Model == "gateway/coder-v1" {
			sawLinuxCoding = true
		}
		if r.NodeID == "" && r.IsDefault && r.Model == "gemini-4-neon-medium" {
			sawPortableGeneral = true
		}
	}
	if !sawMacCoding || !sawLinuxCoding || !sawPortableGeneral {
		t.Fatalf("expected distinct node-scoped coding + portable general recs, got %+v", recs)
	}
}
