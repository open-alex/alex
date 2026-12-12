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

func TestModelCatalogSyncTelemetryAndTieredHybridStarterSuggestions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "alex.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	fakeCatalog := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("ETag", `"v2"`)
		_, _ = w.Write([]byte(`{
			"openai": {
				"id": "openai",
				"models": {
					"gpt-6.3-astra": {
						"id": "gpt-6.3-astra",
						"name": "GPT-6.3 Astra",
						"description": "Flagship reasoning model for complex architecture and coding",
						"release_date": "2026-12-11",
						"attachment": true,
						"reasoning": true,
						"modalities": {"input": ["text", "image"]},
						"limit": {"context": 1050000, "output": 65536},
						"cost": {"input": 8, "output": 40}
					},
					"gpt-6.2-sol": {
						"id": "gpt-6.2-sol",
						"name": "GPT-6.2 Sol",
						"description": "Efficient reasoning model for everyday coding and strict review",
						"release_date": "2026-11-17",
						"attachment": true,
						"reasoning": true,
						"modalities": {"input": ["text", "image"]},
						"limit": {"context": 1050000, "output": 65536},
						"cost": {"input": 2, "output": 10}
					}
				}
			},
			"anthropic": {
				"id": "anthropic",
				"models": {
					"claude-fable-5-2": {
						"id": "claude-fable-5-2",
						"name": "Claude Fable 5.2",
						"description": "Claude model for demanding reasoning and long-horizon agentic work",
						"release_date": "2026-11-09",
						"attachment": true,
						"reasoning": true,
						"modalities": {"input": ["text", "image"]},
						"limit": {"context": 1000000, "output": 65536},
						"cost": {"input": 8, "output": 40}
					},
					"claude-opus-5-5": {
						"id": "claude-opus-5-5",
						"name": "Claude Opus 5.5",
						"description": "Claude model for long-running agentic coding and knowledge work",
						"release_date": "2026-09-22",
						"attachment": true,
						"reasoning": true,
						"modalities": {"input": ["text", "image"]},
						"limit": {"context": 1000000, "output": 32768},
						"cost": {"input": 4, "output": 20}
					}
				}
			},
			"google": {
				"id": "google",
				"models": {
					"gemini-4-neon": {
						"id": "gemini-4-neon",
						"name": "Gemini 4 Neon",
						"description": "Fast frontier multimodal coding and knowledge model",
						"release_date": "2026-11-18",
						"attachment": true,
						"reasoning": true,
						"modalities": {"input": ["text", "image"]},
						"limit": {"context": 1048576, "output": 65536},
						"cost": {"input": 3, "output": 15}
					}
				}
			},
			"zhipuai": {
				"id": "zhipuai",
				"models": {
					"glm-5.3": {
						"id": "glm-5.3",
						"name": "GLM-5.3",
						"release_date": "2026-08-14",
						"open_weights": true,
						"reasoning": true,
						"limit": {"context": 1000000},
						"cost": {"input": 1.2, "output": 4.2}
					},
					"glm-5.4": {
						"id": "glm-5.4",
						"name": "GLM-5.4",
						"release_date": "2026-11-23",
						"open_weights": false,
						"reasoning": true,
						"limit": {"context": 1000000},
						"cost": {"input": 1.2, "output": 4.2}
					}
				}
			},
			"moonshotai": {
				"id": "moonshotai",
				"models": {
					"kimi-k3": {
						"id": "kimi-k3",
						"name": "Kimi K3",
						"release_date": "2026-07-16",
						"open_weights": true,
						"reasoning": true,
						"limit": {"context": 1048576},
						"cost": {"input": 2, "output": 10}
					},
					"kimi-k3.1-pro": {
						"id": "kimi-k3.1-pro",
						"name": "Kimi K3.1 Pro",
						"release_date": "2026-10-23",
						"open_weights": true,
						"reasoning": true,
						"limit": {"context": 1048576},
						"cost": {"input": 2, "output": 10}
					}
				}
			},
			"deepseek": {
				"id": "deepseek",
				"models": {
					"deepseek-v4-pro": {
						"id": "deepseek-v4-pro",
						"name": "DeepSeek V4 Pro",
						"release_date": "2026-08-13",
						"open_weights": true,
						"reasoning": true,
						"limit": {"context": 1048576},
						"cost": {"input": 0.66, "output": 1.98}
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
				{ID: "claude-code", Kind: "claude-code", DefaultModel: "claude-opus-5-5", AvailableModels: []string{"claude-fable-5-2", "claude-opus-5-5", "passthrough/glm-5.4", "kimi-k3", "kimi-k3.1-pro"}, ModelsProbed: true, ProbeSource: "settings.json"},
				{ID: "codex", Kind: "codex", DefaultModel: "gpt-6.2-sol", AvailableModels: []string{"gpt-6.3-astra", "gpt-6.2-sol", "auto-mode-classifier"}, ModelsProbed: true, ProbeSource: "config.toml"},
				{ID: "agy", Kind: "agy", AvailableModels: []string{"gemini-4-neon-xhigh", "gemini-4-neon-medium", "gemini-pro-orchestrator-neon"}, ModelsProbed: true, ProbeSource: "agy models"},
			},
			UpdatedAt: now,
		},
		{
			ID: "node-linux", TenantID: scope.TenantID, Name: "Linux Box", State: domain.NodeStateOnline,
			CapacitySlots: 4, HarnessInstances: []string{"claude-code", "codex", "agy"},
			HarnessDescriptors: []domain.HarnessDescriptor{
				{ID: "claude-code", Kind: "claude-code", DefaultModel: "gateway/coder-v1", AvailableModels: []string{"gateway/coder-v1", "claude-fable-5-2", "claude-opus-5-5", "glm-5.3", "kimi-k3.1-pro", "deepseek-v4-pro"}, ModelsProbed: true, ProbeSource: "settings.json"},
				{ID: "codex", Kind: "codex", DefaultModel: "gpt-6.2-sol", AvailableModels: []string{"gpt-6.2-sol"}, ModelsProbed: true, ProbeSource: "config.toml"},
				{ID: "agy", Kind: "agy", AvailableModels: []string{"gemini-4-neon-xhigh"}, ModelsProbed: true, ProbeSource: "agy models"},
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
	if f := snap.Models["claude-fable-5-2"]; !f.FoundInCatalog || !slices.Contains(f.RecommendedRoles, "architect") || f.RecommendedEffort != "high" {
		t.Fatalf("unexpected SOTA intel for claude-fable-5-2: %+v", f)
	}
	if neon := snap.Models["gemini-4-neon-xhigh"]; !neon.FoundInCatalog || neon.MatchedID != "gemini-4-neon" || !slices.Contains(neon.RecommendedRoles, "coding") {
		t.Fatalf("unexpected coding/docs intel for gemini-4-neon-xhigh: %+v", neon)
	}
	if priv := snap.Models["gateway/coder-v1"]; priv.FoundInCatalog || !slices.Contains(priv.RecommendedTags, "intranet") {
		t.Fatalf("unexpected unlisted gateway intel: %+v", priv)
	}

	recs, err := svc.SuggestStarterCapabilities(ctx, scope)
	if err != nil {
		t.Fatalf("SuggestStarterCapabilities: %v", err)
	}

	check := func(harness, model, effort, wantTag string) bool {
		for _, r := range recs {
			if r.HarnessInstanceID == harness && r.Model == model && r.ReasoningEffort == effort && slices.Contains(r.Tags, wantTag) {
				return true
			}
		}
		return false
	}
	if !check("codex", "gpt-6.3-astra", "high", "architect") {
		t.Fatalf("missing SOTA codex gpt-6.3-astra high in %+v", recs)
	}
	if !check("claude-code", "claude-fable-5-2", "high", "architect") {
		t.Fatalf("missing SOTA claude-fable-5-2 high in %+v", recs)
	}
	if !check("agy", "gemini-4-neon-xhigh", "xhigh", "coding") {
		t.Fatalf("missing AGY gemini-4-neon-xhigh in %+v", recs)
	}
	if !check("claude-code", "claude-opus-5-5", "xhigh", "coding") {
		t.Fatalf("missing Claude opus-5-5 xhigh in %+v", recs)
	}
	if !check("codex", "gpt-6.2-sol", "xhigh", "review") {
		t.Fatalf("missing Review codex gpt-6.2-sol xhigh in %+v", recs)
	}
	if !check("claude-code", "passthrough/glm-5.4", "xhigh", "worker") {
		t.Fatalf("missing latest GLM worker passthrough/glm-5.4 in %+v", recs)
	}
	if !check("claude-code", "glm-5.3", "xhigh", "worker") {
		t.Fatalf("missing heterogeneous Linux companion GLM worker glm-5.3 in %+v", recs)
	}
	if !check("claude-code", "kimi-k3.1-pro", "xhigh", "worker") {
		t.Fatalf("missing latest Kimi worker kimi-k3.1-pro in %+v", recs)
	}
	if !check("claude-code", "deepseek-v4-pro", "xhigh", "worker") {
		t.Fatalf("missing latest DeepSeek worker deepseek-v4-pro in %+v", recs)
	}
}
