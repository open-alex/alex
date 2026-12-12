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

func TestModelCatalogSyncTelemetryAndScenarioTemplateSuggestions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "alex.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	fakeCatalog := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("ETag", `"v3"`)
		_, _ = w.Write([]byte(`{
			"openai": {
				"id": "openai",
				"models": {
					"gpt-5.4-pro": {
						"id": "gpt-5.4-pro",
						"name": "GPT-5.4 Pro",
						"description": "Flagship reasoning model for complex architecture and research",
						"release_date": "2026-06-11",
						"attachment": true,
						"reasoning": true,
						"modalities": {"input": ["text", "image"]},
						"limit": {"context": 1000000, "output": 65536},
						"cost": {"input": 10, "output": 40}
					},
					"gpt-5.4": {
						"id": "gpt-5.4",
						"name": "GPT-5.4",
						"description": "Efficient reasoning model for review and verification",
						"release_date": "2026-05-17",
						"attachment": true,
						"reasoning": true,
						"modalities": {"input": ["text", "image"]},
						"limit": {"context": 1000000, "output": 65536},
						"cost": {"input": 2, "output": 10}
					}
				}
			},
			"anthropic": {
				"id": "anthropic",
				"models": {
					"claude-opus-4-6": {
						"id": "claude-opus-4-6",
						"name": "Claude Opus 4.6",
						"description": "Flagship Claude model for demanding reasoning and long-horizon work",
						"release_date": "2026-05-09",
						"attachment": true,
						"reasoning": true,
						"modalities": {"input": ["text", "image"]},
						"limit": {"context": 1000000, "output": 65536},
						"cost": {"input": 8, "output": 40}
					},
					"claude-sonnet-4-6": {
						"id": "claude-sonnet-4-6",
						"name": "Claude Sonnet 4.6",
						"description": "Workhorse Claude model for daily coding and writing",
						"release_date": "2026-04-22",
						"attachment": true,
						"reasoning": true,
						"modalities": {"input": ["text", "image"]},
						"limit": {"context": 1000000, "output": 32768},
						"cost": {"input": 3, "output": 15}
					}
				}
			},
			"google": {
				"id": "google",
				"models": {
					"gemini-2.5-pro": {
						"id": "gemini-2.5-pro",
						"name": "Gemini 2.5 Pro",
						"description": "Fast frontier multimodal workhorse model",
						"release_date": "2026-05-18",
						"attachment": true,
						"reasoning": true,
						"modalities": {"input": ["text", "image"]},
						"limit": {"context": 1048576, "output": 65536},
						"cost": {"input": 2.5, "output": 12}
					}
				}
			},
			"zhipuai": {
				"id": "zhipuai",
				"models": {
					"glm-4.5": {
						"id": "glm-4.5",
						"name": "GLM-4.5",
						"release_date": "2026-03-14",
						"open_weights": true,
						"reasoning": true,
						"limit": {"context": 1000000},
						"cost": {"input": 1.0, "output": 4.0}
					},
					"glm-4.6": {
						"id": "glm-4.6",
						"name": "GLM-4.6",
						"release_date": "2026-05-23",
						"open_weights": true,
						"reasoning": true,
						"limit": {"context": 1000000},
						"cost": {"input": 1.2, "output": 4.2}
					}
				}
			},
			"moonshotai": {
				"id": "moonshotai",
				"models": {
					"kimi-k2": {
						"id": "kimi-k2",
						"name": "Kimi K2",
						"release_date": "2026-04-23",
						"open_weights": true,
						"reasoning": true,
						"limit": {"context": 1048576},
						"cost": {"input": 1.5, "output": 6.0}
					}
				}
			},
			"deepseek": {
				"id": "deepseek",
				"models": {
					"deepseek-v3.2": {
						"id": "deepseek-v3.2",
						"name": "DeepSeek V3.2",
						"release_date": "2026-04-13",
						"open_weights": true,
						"reasoning": true,
						"limit": {"context": 1048576},
						"cost": {"input": 0.6, "output": 1.8}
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
			ID: "mac-studio", TenantID: scope.TenantID, Name: "Mac Studio", State: domain.NodeStateOnline,
			CapacitySlots: 4, HarnessInstances: []string{"claude-code", "codex", "agy"},
			HarnessDescriptors: []domain.HarnessDescriptor{
				{ID: "claude-code", Kind: "claude-code", DefaultModel: "claude-sonnet-4-6", AvailableModels: []string{"claude-opus-4-6", "claude-sonnet-4-6", "glm-4.6", "kimi-k2"}, ModelsProbed: true, ProbeSource: "settings.json"},
				{ID: "codex", Kind: "codex", DefaultModel: "gpt-5.4", AvailableModels: []string{"gpt-5.4-pro", "gpt-5.4", "auto-mode-classifier"}, ModelsProbed: true, ProbeSource: "config.toml"},
				{ID: "agy", Kind: "agy", AvailableModels: []string{"gemini-2.5-pro-xhigh", "gemini-2.5-pro-medium"}, ModelsProbed: true, ProbeSource: "agy models"},
			},
			UpdatedAt: now,
		},
		{
			ID: "linux-worker-1", TenantID: scope.TenantID, Name: "Linux Worker 1", State: domain.NodeStateOnline,
			CapacitySlots: 4, HarnessInstances: []string{"claude-code", "codex", "agy"},
			HarnessDescriptors: []domain.HarnessDescriptor{
				{ID: "claude-code", Kind: "claude-code", DefaultModel: "vllm/qwen3-coder", AvailableModels: []string{"vllm/qwen3-coder", "claude-opus-4-6", "claude-sonnet-4-6", "glm-4.5", "kimi-k2", "deepseek-v3.2"}, ModelsProbed: true, ProbeSource: "settings.json"},
				{ID: "codex", Kind: "codex", DefaultModel: "gpt-5.4", AvailableModels: []string{"gpt-5.4"}, ModelsProbed: true, ProbeSource: "config.toml"},
				{ID: "agy", Kind: "agy", AvailableModels: []string{"gemini-2.5-pro-xhigh"}, ModelsProbed: true, ProbeSource: "agy models"},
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
	if f := snap.Models["claude-opus-4-6"]; !f.FoundInCatalog || !slices.Contains(f.RecommendedRoles, "frontier") || f.RecommendedEffort != "high" {
		t.Fatalf("unexpected frontier intel for claude-opus-4-6: %+v", f)
	}
	if g := snap.Models["gemini-2.5-pro-xhigh"]; !g.FoundInCatalog || g.MatchedID != "gemini-2.5-pro" || !slices.Contains(g.RecommendedRoles, "workhorse") {
		t.Fatalf("unexpected workhorse intel for gemini-2.5-pro-xhigh: %+v", g)
	}
	if custom := snap.Models["vllm/qwen3-coder"]; custom.FoundInCatalog || !slices.Contains(custom.RecommendedTags, "custom") {
		t.Fatalf("unexpected unlisted custom model intel: %+v", custom)
	}

	// 1. General template (domain-agnostic, 3 concise roles)
	genRecs, err := svc.SuggestStarterCapabilities(ctx, scope, "general")
	if err != nil {
		t.Fatalf("SuggestStarterCapabilities(general): %v", err)
	}
	if len(genRecs) != 3 || !genRecs[0].IsDefault || genRecs[0].Playbook == "" {
		t.Fatalf("expected 3 general roles with default + playbook, got %+v", genRecs)
	}

	// 2. Engineering template (5 roles with ordered candidate chains + follow_capability_id)
	engRecs, err := svc.SuggestStarterCapabilities(ctx, scope, "engineering")
	if err != nil {
		t.Fatalf("SuggestStarterCapabilities(engineering): %v", err)
	}
	if len(engRecs) != 5 {
		t.Fatalf("expected 5 engineering roles, got %d", len(engRecs))
	}
	byID := make(map[string]engine.StarterCapabilityRecommendation, len(engRecs))
	for _, r := range engRecs {
		byID[r.ID] = r
	}
	arch := byID["role-architect"]
	if len(arch.Candidates) < 2 || arch.Candidates[0].Model != "gpt-5.4-pro" || arch.Candidates[1].Model != "claude-opus-4-6" {
		t.Fatalf("expected frontier chain [gpt-5.4-pro, claude-opus-4-6], got %+v", arch.Candidates)
	}
	docs := byID["role-docs"]
	if docs.FollowCapabilityID != "role-coding" {
		t.Fatalf("expected role-docs to follow role-coding, got %+v", docs)
	}
	worker := byID["role-worker"]
	var workerModels []string
	for _, c := range worker.Candidates {
		workerModels = append(workerModels, c.Model)
	}
	for _, want := range []string{"kimi-k2", "glm-4.6", "glm-4.5", "deepseek-v3.2"} {
		if !slices.Contains(workerModels, want) {
			t.Fatalf("expected heterogeneous worker chain to include %s, got %+v", want, workerModels)
		}
	}

	// 3. Research & Minimal templates
	resRecs, err := svc.SuggestStarterCapabilities(ctx, scope, "research")
	if err != nil || len(resRecs) != 4 {
		t.Fatalf("expected 4 research roles, got %d err=%v", len(resRecs), err)
	}
	minRecs, err := svc.SuggestStarterCapabilities(ctx, scope, "minimal")
	if err != nil || len(minRecs) != 1 || !minRecs[0].IsDefault {
		t.Fatalf("expected 1 minimal default role, got %+v err=%v", minRecs, err)
	}
}

func TestModelCatalogSameVersionPrefersHigherTierOverLaterReleaseDate(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "alex.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	// Mirrors real models.dev ordering where opus-4-7 ($20/M) is released a few days earlier than sonnet-4-7 ($10/M).
	fakeCatalog := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"anthropic": {
				"id": "anthropic",
				"models": {
					"claude-opus-4-7": {
						"id": "claude-opus-4-7",
						"name": "Claude Opus 4.7",
						"release_date": "2026-09-22",
						"reasoning": true,
						"limit": {"context": 1000000},
						"cost": {"input": 4, "output": 20}
					},
					"claude-sonnet-4-7": {
						"id": "claude-sonnet-4-7",
						"name": "Claude Sonnet 4.7",
						"release_date": "2026-09-28",
						"reasoning": true,
						"limit": {"context": 1000000},
						"cost": {"input": 2, "output": 10}
					}
				}
			},
			"google": {
				"id": "google",
				"models": {
					"gemini-2.5-pro": {
						"id": "gemini-2.5-pro",
						"name": "Gemini 2.5 Pro",
						"release_date": "2026-09-20",
						"reasoning": true,
						"limit": {"context": 1000000},
						"cost": {"input": 2, "output": 12}
					}
				}
			}
		}`))
	}))
	defer fakeCatalog.Close()

	scope := domain.DefaultAuthScope()
	now := time.Now().UTC()
	if err := st.Nodes().UpsertNode(ctx, scope, domain.Node{
		ID:               "worker-1",
		TenantID:         scope.TenantID,
		Name:             "Worker 1",
		State:            domain.NodeStateOnline,
		CapacitySlots:    4,
		HarnessInstances: []string{"claude-code", "agy"},
		HarnessDescriptors: []domain.HarnessDescriptor{
			{ID: "claude-code", Kind: "claude-code", AvailableModels: []string{"claude-opus-4-7", "claude-sonnet-4-7"}, ModelsProbed: true},
			{ID: "agy", Kind: "agy", AvailableModels: []string{"gemini-2.5-pro-xhigh"}, ModelsProbed: true},
		},
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("UpsertNode: %v", err)
	}

	svc := engine.NewService(st, obs.NewMetrics())
	defer svc.Close()
	svc.SetModelCatalogEndpoint(fakeCatalog.URL)

	recs, err := svc.SuggestStarterCapabilities(ctx, scope, "engineering")
	if err != nil {
		t.Fatalf("SuggestStarterCapabilities: %v", err)
	}
	var coding *engine.StarterCapabilityRecommendation
	for i := range recs {
		if recs[i].ID == "role-coding" {
			coding = &recs[i]
			break
		}
	}
	if coding == nil || len(coding.Candidates) < 2 {
		t.Fatalf("expected role-coding with >= 2 candidates, got %+v", coding)
	}
	if coding.Candidates[1].Model != "claude-opus-4-7" {
		t.Fatalf("expected claude-opus-4-7 to outrank later-dated claude-sonnet-4-7, got %+v", coding.Candidates)
	}
}
