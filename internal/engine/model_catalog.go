package engine

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"math"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
)

const (
	defaultModelsDevURL  = "https://models.dev/api.json"
	modelCatalogTTL      = 24 * time.Hour
	modelCatalogTimeout  = 8 * time.Second
	modelCatalogMaxBytes = 24 << 20 // 24 MiB cap on models.dev catalog payload
)

// ModelIntel summarizes public spec metadata (from models.dev) and deterministic task recommendations
// for a single model identifier.
type ModelIntel struct {
	Model                string   `json:"model"`
	FoundInCatalog       bool     `json:"found_in_catalog"`
	MatchedID            string   `json:"matched_id,omitempty"`
	Source               string   `json:"source"`
	DisplayName          string   `json:"display_name,omitempty"`
	Description          string   `json:"description,omitempty"`
	Family               string   `json:"family,omitempty"`
	ContextLimit         int      `json:"context_limit,omitempty"`
	OutputLimit          int      `json:"output_limit,omitempty"`
	CostInputPerM        float64  `json:"cost_input_per_m,omitempty"`
	CostOutputPerM       float64  `json:"cost_output_per_m,omitempty"`
	SupportsVision       bool     `json:"supports_vision"`
	SupportsReasoning    bool     `json:"supports_reasoning"`
	SupportedEfforts     []string `json:"supported_efforts,omitempty"`
	RecommendedRoles     []string `json:"recommended_roles"`
	RecommendedTags      []string `json:"recommended_tags"`
	RecommendedCostTier  string   `json:"recommended_cost_tier"`
	RecommendedSpeedTier string   `json:"recommended_speed_tier"`
	RecommendedEffort    string   `json:"recommended_effort,omitempty"`
	RecommendedWhenToUse string   `json:"recommended_when_to_use"`
}

// LocalModelStats aggregates real observed runs inside Alex over the last 30 days
// for a specific (node_id, harness_instance_id, model) tuple.
type LocalModelStats struct {
	Key            string  `json:"key"`
	NodeID         string  `json:"node_id"`
	HarnessID      string  `json:"harness_instance_id"`
	Model          string  `json:"model"`
	Runs30d        int     `json:"runs_30d"`
	Succeeded30d   int     `json:"succeeded_30d"`
	SuccessRate    float64 `json:"success_rate"`
	AvgDurationSec float64 `json:"avg_duration_sec"`
	AvgCostUSD     float64 `json:"avg_cost_usd"`
}

// ModelCatalogSnapshot bundles enriched specs for all models currently advertised across nodes
// together with 30-day observed local run telemetry.
type ModelCatalogSnapshot struct {
	SyncedAt         *time.Time                 `json:"synced_at,omitempty"`
	CatalogAvailable bool                       `json:"catalog_available"`
	CatalogSource    string                     `json:"catalog_source"`
	Models           map[string]ModelIntel      `json:"models"`
	LocalStats       map[string]LocalModelStats `json:"local_stats"`
}

// StarterCapabilityRecommendation proposes a ready-to-apply dispatch rule built from
// live online nodes' real probed descriptors and models.dev metadata.
type StarterCapabilityRecommendation struct {
	ID                string   `json:"id"`
	Name              string   `json:"name"`
	NodeID            string   `json:"node_id,omitempty"`
	HarnessInstanceID string   `json:"harness_instance_id"`
	Model             string   `json:"model,omitempty"`
	ReasoningEffort   string   `json:"reasoning_effort,omitempty"`
	Tags              []string `json:"tags"`
	WhenToUse         string   `json:"when_to_use"`
	CostTier          string   `json:"cost_tier"`
	SpeedTier         string   `json:"speed_tier"`
	SupportsVision    bool     `json:"supports_vision"`
	FallbackIDs       []string `json:"fallback_ids"`
	Priority          int      `json:"priority"`
	IsDefault         bool     `json:"is_default"`
	Reason            string   `json:"reason"`
}

type catalogModelSpec struct {
	ID               string
	Name             string
	Description      string
	Family           string
	ContextLimit     int
	OutputLimit      int
	CostInput        float64
	CostOutput       float64
	HasCost          bool
	SupportsVision   bool
	Reasoning        bool
	SupportedEfforts []string
	PriorityRank     int // lower is preferred (canonical provider entry)
}

// ModelCatalog caches parsed models.dev/api.json metadata in memory with ETag conditional refreshes.
type ModelCatalog struct {
	mu        sync.RWMutex // guards endpoint, client, entries, etag, syncedAt, lastAttempt
	endpoint  string
	client    *http.Client
	entries   map[string]catalogModelSpec
	etag      string
	syncedAt  time.Time
	lastTried time.Time
}

// NewModelCatalog initializes an empty catalog pointing at models.dev/api.json.
func NewModelCatalog() *ModelCatalog {
	return &ModelCatalog{
		endpoint: defaultModelsDevURL,
		client:   &http.Client{Timeout: modelCatalogTimeout},
		entries:  make(map[string]catalogModelSpec),
	}
}

// SetEndpoint overrides the models.dev endpoint (used by tests or air-gapped mirrors).
func (c *ModelCatalog) SetEndpoint(url string) {
	c.mu.Lock()
	c.endpoint = strings.TrimSpace(url)
	c.entries = make(map[string]catalogModelSpec)
	c.etag = ""
	c.syncedAt = time.Time{}
	c.lastTried = time.Time{}
	c.mu.Unlock()
}

// SetModelCatalogEndpoint overrides the Engine's models.dev URL (e.g. for tests or internal mirrors).
func (s *Service) SetModelCatalogEndpoint(url string) {
	if s.modelCatalog != nil {
		s.modelCatalog.SetEndpoint(url)
	}
}

func (c *ModelCatalog) ensureFresh(ctx context.Context, force bool, now time.Time) (bool, *time.Time) {
	c.mu.RLock()
	endpoint := c.endpoint
	client := c.client
	etag := c.etag
	syncedAt := c.syncedAt
	lastTried := c.lastTried
	hasEntries := len(c.entries) > 0
	c.mu.RUnlock()

	if endpoint == "" {
		return hasEntries, nonZeroTimePtr(syncedAt)
	}
	if !force {
		if hasEntries && now.Sub(syncedAt) < modelCatalogTTL {
			return true, nonZeroTimePtr(syncedAt)
		}
		// Back off failed fetches for 10 minutes so offline Hubs stay instant.
		if !hasEntries && !lastTried.IsZero() && now.Sub(lastTried) < 10*time.Minute {
			return false, nil
		}
	}

	reqCtx, cancel := context.WithTimeout(ctx, modelCatalogTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return hasEntries, nonZeroTimePtr(syncedAt)
	}
	req.Header.Set("Accept", "application/json")
	if etag != "" && !force {
		req.Header.Set("If-None-Match", etag)
	}
	resp, err := client.Do(req)
	if err != nil {
		c.mu.Lock()
		c.lastTried = now
		c.mu.Unlock()
		obs.Logger(ctx).Debug("models.dev catalog fetch failed; continuing gracefully", "err", err)
		return hasEntries, nonZeroTimePtr(syncedAt)
	}
	defer func() {
		if cErr := resp.Body.Close(); cErr != nil {
			obs.Logger(ctx).Debug("close models.dev response body failed", "err", cErr)
		}
	}()

	if resp.StatusCode == http.StatusNotModified {
		c.mu.Lock()
		c.syncedAt = now
		c.lastTried = now
		c.mu.Unlock()
		return hasEntries, nonZeroTimePtr(now)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		c.mu.Lock()
		c.lastTried = now
		c.mu.Unlock()
		return hasEntries, nonZeroTimePtr(syncedAt)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, modelCatalogMaxBytes))
	if err != nil {
		c.mu.Lock()
		c.lastTried = now
		c.mu.Unlock()
		return hasEntries, nonZeroTimePtr(syncedAt)
	}
	parsed, err := parseModelsDevPayload(body)
	if err != nil || len(parsed) == 0 {
		c.mu.Lock()
		c.lastTried = now
		c.mu.Unlock()
		obs.Logger(ctx).Debug("models.dev catalog parse failed", "err", err)
		return hasEntries, nonZeroTimePtr(syncedAt)
	}

	nextETag := strings.TrimSpace(resp.Header.Get("ETag"))
	c.mu.Lock()
	c.entries = parsed
	c.etag = nextETag
	c.syncedAt = now
	c.lastTried = now
	c.mu.Unlock()
	return true, nonZeroTimePtr(now)
}

type rawModelsDevProvider struct {
	ID     string                       `json:"id"`
	Models map[string]rawModelsDevModel `json:"models"`
}

type rawModelsDevModel struct {
	ID               string `json:"id"`
	CanonicalModelID string `json:"canonical_model_id"`
	Name             string `json:"name"`
	Description      string `json:"description"`
	Family           string `json:"family"`
	Attachment       bool   `json:"attachment"`
	Reasoning        bool   `json:"reasoning"`
	Modalities       struct {
		Input []string `json:"input"`
	} `json:"modalities"`
	Limit struct {
		Context int `json:"context"`
		Output  int `json:"output"`
	} `json:"limit"`
	Cost *struct {
		Input  float64 `json:"input"`
		Output float64 `json:"output"`
	} `json:"cost"`
	ReasoningOptions []struct {
		Type   string   `json:"type"`
		Values []string `json:"values"`
	} `json:"reasoning_options"`
}

func providerRank(providerID string) int {
	switch strings.ToLower(strings.TrimSpace(providerID)) {
	case "anthropic", "openai", "google":
		return 0
	case "openrouter", "github-copilot", "deepseek", "xai", "alibaba", "zhipuai":
		return 1
	default:
		return 2
	}
}

func parseModelsDevPayload(raw []byte) (map[string]catalogModelSpec, error) {
	var providers map[string]rawModelsDevProvider
	if err := json.Unmarshal(raw, &providers); err != nil {
		return nil, err
	}
	out := make(map[string]catalogModelSpec, 512)
	for provID, prov := range providers {
		rank := providerRank(provID)
		for mapKey, m := range prov.Models {
			id := strings.TrimSpace(m.ID)
			if id == "" {
				id = strings.TrimSpace(mapKey)
			}
			if id == "" {
				continue
			}
			vision := m.Attachment
			for _, mod := range m.Modalities.Input {
				if strings.EqualFold(strings.TrimSpace(mod), "image") {
					vision = true
					break
				}
			}
			var efforts []string
			for _, ro := range m.ReasoningOptions {
				if strings.EqualFold(ro.Type, "effort") {
					for _, v := range ro.Values {
						norm := strings.ToLower(strings.TrimSpace(v))
						if norm != "" && domain.ValidateReasoningEffort(norm) == nil && !slices.Contains(efforts, norm) {
							efforts = append(efforts, norm)
						}
					}
				}
			}
			spec := catalogModelSpec{
				ID:               id,
				Name:             strings.TrimSpace(m.Name),
				Description:      strings.TrimSpace(m.Description),
				Family:           strings.TrimSpace(m.Family),
				ContextLimit:     m.Limit.Context,
				OutputLimit:      m.Limit.Output,
				SupportsVision:   vision,
				Reasoning:        m.Reasoning,
				SupportedEfforts: efforts,
				PriorityRank:     rank,
			}
			if m.Cost != nil && (m.Cost.Input > 0 || m.Cost.Output > 0) {
				spec.CostInput = m.Cost.Input
				spec.CostOutput = m.Cost.Output
				spec.HasCost = true
			}

			keys := []string{strings.ToLower(id)}
			if idx := strings.LastIndexByte(id, '/'); idx >= 0 && idx+1 < len(id) {
				keys = append(keys, strings.ToLower(id[idx+1:]))
			}
			if canon := strings.ToLower(strings.TrimSpace(m.CanonicalModelID)); canon != "" {
				keys = append(keys, canon)
			}
			for _, k := range keys {
				existing, ok := out[k]
				if !ok || preferCatalogSpec(spec, existing) {
					out[k] = spec
				}
			}
		}
	}
	return out, nil
}

func preferCatalogSpec(next, cur catalogModelSpec) bool {
	if next.PriorityRank != cur.PriorityRank {
		return next.PriorityRank < cur.PriorityRank
	}
	if (next.Description != "") != (cur.Description != "") {
		return next.Description != ""
	}
	if next.HasCost != cur.HasCost {
		return next.HasCost
	}
	return next.ContextLimit > cur.ContextLimit
}

func stripTrailingEffortSuffix(model string) string {
	lower := strings.ToLower(strings.TrimSpace(model))
	for _, suf := range []string{"-xhigh", "-medium", "-high", "-low", "-max", "-minimal"} {
		if strings.HasSuffix(lower, suf) && len(lower) > len(suf) {
			return lower[:len(lower)-len(suf)]
		}
	}
	return lower
}

func (c *ModelCatalog) lookup(rawModel string) (catalogModelSpec, string, bool) {
	clean := strings.ToLower(strings.TrimSpace(rawModel))
	if clean == "" {
		return catalogModelSpec{}, "", false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()

	candidates := []string{clean}
	if idx := strings.LastIndexByte(clean, '/'); idx >= 0 && idx+1 < len(clean) {
		candidates = append(candidates, clean[idx+1:])
	}
	if stripped := stripTrailingEffortSuffix(clean); stripped != clean {
		candidates = append(candidates, stripped)
		if idx := strings.LastIndexByte(stripped, '/'); idx >= 0 && idx+1 < len(stripped) {
			candidates = append(candidates, stripped[idx+1:])
		}
	}
	// Strip date snapshot suffix like -20251101 if present.
	for _, cand := range slices.Clone(candidates) {
		if len(cand) > 9 && cand[len(cand)-9] == '-' && isAllDigits(cand[len(cand)-8:]) {
			candidates = append(candidates, cand[:len(cand)-9])
		}
	}
	for _, k := range candidates {
		if sp, ok := c.entries[k]; ok {
			return sp, sp.ID, true
		}
	}
	return catalogModelSpec{}, "", false
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func nonZeroTimePtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	cp := t.UTC()
	return &cp
}

func buildModelIntel(rawModel string, spec catalogModelSpec, matchedID string, found bool) ModelIntel {
	clean := strings.TrimSpace(rawModel)
	lower := strings.ToLower(clean)
	intel := ModelIntel{
		Model:          clean,
		FoundInCatalog: found,
		MatchedID:      matchedID,
	}

	if found {
		intel.Source = "models.dev"
		intel.DisplayName = spec.Name
		intel.Description = spec.Description
		intel.Family = spec.Family
		intel.ContextLimit = spec.ContextLimit
		intel.OutputLimit = spec.OutputLimit
		intel.CostInputPerM = spec.CostInput
		intel.CostOutputPerM = spec.CostOutput
		intel.SupportsVision = spec.SupportsVision
		intel.SupportsReasoning = spec.Reasoning
		intel.SupportedEfforts = slices.Clone(spec.SupportedEfforts)
	} else {
		intel.Source = "unlisted"
	}

	// Deterministic cost tier inference from models.dev pricing or conservative naming hints.
	switch {
	case found && spec.HasCost:
		blended := spec.CostInput + spec.CostOutput
		switch {
		case blended <= 4.0:
			intel.RecommendedCostTier = "low"
		case blended >= 25.0:
			intel.RecommendedCostTier = "high"
		default:
			intel.RecommendedCostTier = "medium"
		}
	case strings.Contains(lower, "carbon") || strings.Contains(lower, "haiku") ||
		strings.Contains(lower, "mini") || strings.Contains(lower, "nano") ||
		strings.Contains(lower, "flash") || strings.Contains(lower, "lite") ||
		strings.HasSuffix(lower, "-low") || strings.Contains(clean, "/"):
		intel.RecommendedCostTier = "low"
	case strings.Contains(lower, "opus") || strings.Contains(lower, "pro") || lower == "o3":
		intel.RecommendedCostTier = "high"
	default:
		intel.RecommendedCostTier = "medium"
	}

	// Deterministic speed tier & role/tag recommendations.
	descLower := strings.ToLower(spec.Description)
	switch {
	case intel.RecommendedCostTier == "low" || strings.Contains(lower, "fast") || strings.Contains(lower, "flash") ||
		strings.Contains(lower, "carbon") || strings.Contains(lower, "haiku") || strings.Contains(lower, "mini") ||
		strings.Contains(lower, "nano") || strings.HasSuffix(lower, "-low"):
		intel.RecommendedSpeedTier = "fast"
		intel.RecommendedEffort = "low"
	case strings.Contains(lower, "opus") || lower == "o3" || strings.Contains(descLower, "demanding"):
		intel.RecommendedSpeedTier = "medium"
		intel.RecommendedEffort = "high"
	default:
		intel.RecommendedSpeedTier = "fast"
		intel.RecommendedEffort = "medium"
	}

	switch {
	case intel.RecommendedCostTier == "low" && (strings.Contains(lower, "carbon") || strings.Contains(lower, "haiku") ||
		strings.Contains(lower, "mini") || strings.Contains(lower, "nano") || strings.Contains(lower, "flash") || strings.HasSuffix(lower, "-low")):
		intel.RecommendedRoles = []string{"profiling"}
		intel.RecommendedTags = []string{"profiling", "research", "fast"}
		intel.RecommendedWhenToUse = "低成本高速模型，适合大仓库只读勘探、代码画像与高频轻量后台任务。"
	case strings.Contains(lower, "codex") || strings.HasPrefix(lower, "gpt-") || lower == "o3":
		intel.RecommendedRoles = []string{"review", "coding"}
		intel.RecommendedTags = []string{"review", "testing", "cli", "coding"}
		intel.RecommendedWhenToUse = "适合严格代码评审、边界测试补齐与精准终端工作流验证。"
	case strings.Contains(lower, "gemini") && !strings.Contains(lower, "carbon"):
		intel.RecommendedRoles = []string{"general"}
		intel.RecommendedTags = []string{"general", "architecture", "docs", "multimodal"}
		intel.RecommendedWhenToUse = "适合方案设计、文档润色、多模态读图与日常综合问答。"
	case strings.Contains(lower, "opus") || strings.Contains(descLower, "agentic coding"):
		intel.RecommendedRoles = []string{"coding"}
		intel.RecommendedTags = []string{"coding", "refactor", "debug"}
		intel.RecommendedWhenToUse = "适合跨文件复杂重构、长程编码与深度架构排错。"
	case strings.Contains(clean, "/"):
		intel.RecommendedRoles = []string{"coding"}
		intel.RecommendedTags = []string{"coding", "intranet"}
		intel.RecommendedWhenToUse = fmt.Sprintf("节点私有/内部网关模型（%s），适合对应机器上的专属项目开发与联调。", clean)
	default:
		intel.RecommendedRoles = []string{"coding", "general"}
		intel.RecommendedTags = []string{"coding", "general"}
		if spec.Description != "" {
			intel.RecommendedWhenToUse = spec.Description
		} else {
			intel.RecommendedWhenToUse = fmt.Sprintf("通用执行模型（%s），可按实测表现调整适用场景。", clean)
		}
	}
	return intel
}

// GetModelCatalogSnapshot returns models.dev specs for all advertised node models (plus extraModels)
// combined with 30-day observed local run statistics grouped by (node, harness, model).
func (s *Service) GetModelCatalogSnapshot(ctx context.Context, scope domain.AuthScope, extraModels []string, forceRefresh bool) (ModelCatalogSnapshot, error) {
	now := s.now()
	available, syncedAt := s.modelCatalog.ensureFresh(ctx, forceRefresh, now)

	nodes, err := s.store.Nodes().ListNodes(ctx, scope)
	if err != nil {
		return ModelCatalogSnapshot{}, err
	}
	modelSet := make(map[string]struct{})
	for _, m := range extraModels {
		if cm := strings.TrimSpace(m); cm != "" {
			modelSet[cm] = struct{}{}
		}
	}
	for _, n := range nodes {
		for _, desc := range n.HarnessDescriptors {
			if dm := strings.TrimSpace(desc.DefaultModel); dm != "" {
				modelSet[dm] = struct{}{}
			}
			for _, am := range desc.AvailableModels {
				if cm := strings.TrimSpace(am); cm != "" {
					modelSet[cm] = struct{}{}
				}
			}
		}
	}

	// Aggregate 30-day real observed runs per (node, harness, model).
	localStats := make(map[string]LocalModelStats)
	type agg struct {
		nodeID    string
		harnessID string
		model     string
		runs      int
		succeeded int
		durSumSec float64
		durCount  int
		costSum   float64
	}
	aggMap := make(map[string]*agg)
	since := now.Add(-30 * 24 * time.Hour)
	if runs, rErr := s.store.Runs().ListRunsSince(ctx, scope, since, 5000); rErr == nil {
		for _, r := range runs {
			m := strings.TrimSpace(r.Model)
			if m == "" || r.NodeID == "" || r.HarnessInstanceID == "" {
				continue
			}
			modelSet[m] = struct{}{}
			key := r.NodeID + "|" + r.HarnessInstanceID + "|" + m
			a, ok := aggMap[key]
			if !ok {
				a = &agg{nodeID: r.NodeID, harnessID: r.HarnessInstanceID, model: m}
				aggMap[key] = a
			}
			a.runs++
			if r.State == domain.RunStateSucceeded {
				a.succeeded++
			}
			a.costSum += r.CostUSD
			if r.StartedAt != nil && r.FinishedAt != nil && r.FinishedAt.After(*r.StartedAt) {
				a.durSumSec += r.FinishedAt.Sub(*r.StartedAt).Seconds()
				a.durCount++
			}
		}
	}
	for key, a := range aggMap {
		avgDur := 0.0
		if a.durCount > 0 {
			avgDur = math.Round((a.durSumSec/float64(a.durCount))*10) / 10
		}
		rate := 0.0
		if a.runs > 0 {
			rate = math.Round((float64(a.succeeded)/float64(a.runs))*1000) / 1000
		}
		localStats[key] = LocalModelStats{
			Key:            key,
			NodeID:         a.nodeID,
			HarnessID:      a.harnessID,
			Model:          a.model,
			Runs30d:        a.runs,
			Succeeded30d:   a.succeeded,
			SuccessRate:    rate,
			AvgDurationSec: avgDur,
			AvgCostUSD:     math.Round((a.costSum/float64(max(a.runs, 1)))*10000) / 10000,
		}
	}

	modelsOut := make(map[string]ModelIntel, len(modelSet))
	for m := range modelSet {
		spec, matched, found := s.modelCatalog.lookup(m)
		modelsOut[m] = buildModelIntel(m, spec, matched, found)
	}

	return ModelCatalogSnapshot{
		SyncedAt:         syncedAt,
		CatalogAvailable: available,
		CatalogSource:    "models.dev",
		Models:           modelsOut,
		LocalStats:       localStats,
	}, nil
}

// SuggestStarterCapabilities inspects online nodes' real probed descriptors and models.dev metadata
// to propose a clean, heterogeneous-aware starter set of dispatch rules.
func (s *Service) SuggestStarterCapabilities(ctx context.Context, scope domain.AuthScope) ([]StarterCapabilityRecommendation, error) {
	now := s.now()
	s.modelCatalog.ensureFresh(ctx, false, now)

	nodes, err := s.store.Nodes().ListNodes(ctx, scope)
	if err != nil {
		return nil, err
	}
	var onlineNodes []domain.Node
	for _, n := range nodes {
		if domain.CanScheduleOnNode(n.State) {
			onlineNodes = append(onlineNodes, n)
		}
	}
	slices.SortFunc(onlineNodes, func(a, b domain.Node) int {
		return cmp.Compare(a.ID, b.ID)
	})
	if len(onlineNodes) == 0 {
		return []StarterCapabilityRecommendation{}, nil
	}

	type modelCoverage struct {
		model string
		nodes []domain.Node
	}
	collectCoverage := func(harnessKind string) []modelCoverage {
		byModel := make(map[string][]domain.Node)
		for _, n := range onlineNodes {
			for _, d := range n.HarnessDescriptors {
				if d.Kind != harnessKind && d.ID != harnessKind {
					continue
				}
				seenOnNode := make(map[string]struct{})
				for _, m := range append([]string{d.DefaultModel}, d.AvailableModels...) {
					cm := strings.TrimSpace(m)
					if cm == "" {
						continue
					}
					if _, dup := seenOnNode[cm]; dup {
						continue
					}
					seenOnNode[cm] = struct{}{}
					byModel[cm] = append(byModel[cm], n)
				}
			}
		}
		out := make([]modelCoverage, 0, len(byModel))
		for m, ns := range byModel {
			out = append(out, modelCoverage{model: m, nodes: ns})
		}
		slices.SortFunc(out, func(a, b modelCoverage) int {
			if c := cmp.Compare(len(b.nodes), len(a.nodes)); c != 0 {
				return c
			}
			return cmp.Compare(a.model, b.model)
		})
		return out
	}

	var recs []StarterCapabilityRecommendation
	usedIDs := make(map[string]bool)
	uniqueID := func(base string) string {
		clean := sanitizeCapabilitySlug(base)
		if !usedIDs[clean] {
			usedIDs[clean] = true
			return clean
		}
		for i := 2; i <= 20; i++ {
			cand := fmt.Sprintf("%s-%d", clean, i)
			if !usedIDs[cand] {
				usedIDs[cand] = true
				return cand
			}
		}
		return clean
	}

	// 1. General Q&A / Docs / Multimodal (prefer AGY balanced model, portable if >=2 nodes share it).
	agyCov := collectCoverage("agy")
	for _, preferred := range []string{"gemini-4-neon-medium", "gemini-4-neon-high", "gemini-4-carbon-medium"} {
		found := false
		for _, cov := range agyCov {
			if cov.model == preferred {
				nodeID := ""
				reason := fmt.Sprintf("%d 台在线机器均实测支持 %s，适合跨机器通用调度", len(cov.nodes), cov.model)
				if len(cov.nodes) == 1 {
					nodeID = cov.nodes[0].ID
					reason = fmt.Sprintf("当前仅 %s 实测支持 %s", cov.nodes[0].Name, cov.model)
				}
				recs = append(recs, StarterCapabilityRecommendation{
					ID:                uniqueID("general-multimodal"),
					Name:              "日常问答与方案",
					NodeID:            nodeID,
					HarnessInstanceID: "agy",
					Model:             cov.model,
					ReasoningEffort:   "medium",
					Tags:              []string{"general", "architecture", "docs", "multimodal"},
					WhenToUse:         "适合方案设计、文档整理、多模态看图与日常综合问答。",
					CostTier:          "medium",
					SpeedTier:         "fast",
					SupportsVision:    true,
					Priority:          10,
					IsDefault:         true,
					Reason:            reason,
				})
				found = true
				break
			}
		}
		if found {
			break
		}
	}

	// 2. Coding rules per distinct Claude Code default model across online nodes (preserves heterogeneity!).
	type claudeGroup struct {
		model string
		nodes []domain.Node
	}
	claudeGroups := make(map[string]*claudeGroup)
	var claudeGroupOrder []string
	for _, n := range onlineNodes {
		for _, d := range n.HarnessDescriptors {
			if d.ID != "claude-code" && d.Kind != "claude-code" {
				continue
			}
			m := strings.TrimSpace(d.DefaultModel)
			if m == "" && len(d.AvailableModels) > 0 {
				m = d.AvailableModels[0]
			}
			key := m
			if key == "" {
				key = "_default_" + n.ID
			}
			g, ok := claudeGroups[key]
			if !ok {
				g = &claudeGroup{model: m}
				claudeGroups[key] = g
				claudeGroupOrder = append(claudeGroupOrder, key)
			}
			g.nodes = append(g.nodes, n)
		}
	}
	for idx, key := range claudeGroupOrder {
		g := claudeGroups[key]
		spec, matched, found := s.modelCatalog.lookup(g.model)
		intel := buildModelIntel(g.model, spec, matched, found)
		nodeID := ""
		title := "深度编码 · Claude"
		reason := fmt.Sprintf("%d 台机器均配置了 %s", len(g.nodes), g.model)
		if len(g.nodes) == 1 {
			nodeID = g.nodes[0].ID
			title = fmt.Sprintf("%s 编码", g.nodes[0].Name)
			if g.model != "" {
				title += " · " + shortModelLabel(g.model)
			}
			reason = fmt.Sprintf("%s 专属配置了 %s，独立成规则避免跨机错派", g.nodes[0].Name, g.model)
		} else if g.model != "" {
			title = "深度编码 · " + shortModelLabel(g.model)
		}
		recs = append(recs, StarterCapabilityRecommendation{
			ID:                uniqueID("coding-" + shortModelLabel(g.model)),
			Name:              title,
			NodeID:            nodeID,
			HarnessInstanceID: "claude-code",
			Model:             g.model,
			ReasoningEffort:   intel.RecommendedEffort,
			Tags:              intel.RecommendedTags,
			WhenToUse:         intel.RecommendedWhenToUse,
			CostTier:          intel.RecommendedCostTier,
			SpeedTier:         intel.RecommendedSpeedTier,
			SupportsVision:    intel.SupportsVision,
			Priority:          15 + idx*5,
			IsDefault:         len(recs) == 0,
			Reason:            reason,
		})
	}

	// 3. Review & Testing (prefer Codex on online nodes).
	codexCov := collectCoverage("codex")
	if len(codexCov) > 0 {
		chosen := codexCov[0]
		nodeID := ""
		reason := fmt.Sprintf("%d 台机器实测支持 Codex (%s)", len(chosen.nodes), chosen.model)
		if len(chosen.nodes) == 1 {
			nodeID = chosen.nodes[0].ID
			reason = fmt.Sprintf("当前仅 %s 实测支持 Codex (%s)", chosen.nodes[0].Name, chosen.model)
		}
		spec, matched, found := s.modelCatalog.lookup(chosen.model)
		intel := buildModelIntel(chosen.model, spec, matched, found)
		recs = append(recs, StarterCapabilityRecommendation{
			ID:                uniqueID("strict-review"),
			Name:              "严格评审与测试",
			NodeID:            nodeID,
			HarnessInstanceID: "codex",
			Model:             chosen.model,
			ReasoningEffort:   "medium",
			Tags:              []string{"review", "testing", "cli", "coding"},
			WhenToUse:         "适合严格代码评审、边界测试补齐与精准命令行验证。",
			CostTier:          intel.RecommendedCostTier,
			SpeedTier:         intel.RecommendedSpeedTier,
			SupportsVision:    intel.SupportsVision,
			Priority:          25,
			Reason:            reason,
		})
	}

	// 4. Lightweight background profiling (prefer low-cost AGY carbon-low).
	for _, cov := range agyCov {
		if strings.Contains(strings.ToLower(cov.model), "carbon-low") || strings.Contains(strings.ToLower(cov.model), "flash") {
			nodeID := ""
			reason := fmt.Sprintf("低成本高速模型，%d 台机器可用，不消耗主力 Claude 订阅额度", len(cov.nodes))
			if len(cov.nodes) == 1 {
				nodeID = cov.nodes[0].ID
			}
			recs = append(recs, StarterCapabilityRecommendation{
				ID:                uniqueID("fast-profiler"),
				Name:              "后台轻量代码画像",
				NodeID:            nodeID,
				HarnessInstanceID: "agy",
				Model:             cov.model,
				ReasoningEffort:   "low",
				Tags:              []string{"profiling", "research", "fast"},
				WhenToUse:         "用于大仓库只读勘探与自动生成架构画像，极低成本。",
				CostTier:          "low",
				SpeedTier:         "fast",
				SupportsVision:    true,
				Priority:          10,
				Reason:            reason,
			})
			break
		}
	}

	// Wire clean fallback chains between generated recommendations.
	var reviewID, generalID string
	for _, r := range recs {
		if slices.Contains(r.Tags, "review") && reviewID == "" {
			reviewID = r.ID
		}
		if r.IsDefault && generalID == "" {
			generalID = r.ID
		}
	}
	for i := range recs {
		fbs := make([]string, 0, 2)
		if reviewID != "" && reviewID != recs[i].ID {
			fbs = append(fbs, reviewID)
		}
		if generalID != "" && generalID != recs[i].ID && !slices.Contains(fbs, generalID) {
			fbs = append(fbs, generalID)
		}
		recs[i].FallbackIDs = fbs
	}
	return recs, nil
}

func shortModelLabel(model string) string {
	m := strings.TrimSpace(model)
	if m == "" {
		return "default"
	}
	if idx := strings.LastIndexByte(m, '/'); idx >= 0 && idx+1 < len(m) {
		m = m[idx+1:]
	}
	return m
}

func sanitizeCapabilitySlug(raw string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		isOK := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		if isOK {
			b.WriteRune(r)
			prevDash = false
		} else if b.Len() > 0 && !prevDash {
			b.WriteByte('-')
			prevDash = true
		}
		if b.Len() >= 48 {
			break
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "rule"
	}
	return out
}
