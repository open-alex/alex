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
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
)

const (
	defaultModelsDevURL  = "https://models.dev/api.json"
	modelCatalogTTL      = 24 * time.Hour
	modelCatalogTimeout  = 20 * time.Second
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
	ProviderID       string
	Name             string
	Description      string
	Family           string
	ModelType        string
	ReleaseDate      string
	OpenWeights      bool
	ContextLimit     int
	OutputLimit      int
	CostInput        float64
	CostOutput       float64
	HasCost          bool
	SupportsVision   bool
	Reasoning        bool
	SupportedEfforts []string
	PriorityRank     int // lower is preferred (canonical first-party provider entry)
}

// ModelCatalog caches parsed models.dev/api.json metadata in memory with ETag conditional refreshes.
type ModelCatalog struct {
	mu        sync.RWMutex // guards endpoint, client, entries, etag, syncedAt, lastTried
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
	Type             string `json:"type"`
	ReleaseDate      string `json:"release_date"`
	OpenWeights      bool   `json:"open_weights"`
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
	case "anthropic", "openai", "google", "deepseek", "zhipuai", "moonshotai":
		return 0
	case "openrouter", "github-copilot", "xai", "alibaba", "alibaba-cn":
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
				ProviderID:       strings.ToLower(strings.TrimSpace(provID)),
				Name:             strings.TrimSpace(m.Name),
				Description:      strings.TrimSpace(m.Description),
				Family:           strings.TrimSpace(m.Family),
				ModelType:        strings.ToLower(strings.TrimSpace(m.Type)),
				ReleaseDate:      strings.TrimSpace(m.ReleaseDate),
				OpenWeights:      m.OpenWeights,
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
	if (next.ReleaseDate != "") != (cur.ReleaseDate != "") {
		return next.ReleaseDate != ""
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
	for _, suf := range []string{"-xhigh", "-medium", "-high", "-low", "-max", "-minimal", "-highspeed"} {
		if strings.HasSuffix(lower, suf) && len(lower) > len(suf) {
			return lower[:len(lower)-len(suf)]
		}
	}
	return lower
}

func normalizeUnderscoreSlug(s string) string {
	if !strings.Contains(s, "_") {
		return s
	}
	// Convert e.g. deepseek_v4_1_flash -> deepseek-v4.1-flash and glm_5_3_flash -> glm-5.3-flash.
	parts := strings.Split(s, "_")
	var b strings.Builder
	for i, p := range parts {
		if i == 0 {
			b.WriteString(p)
			continue
		}
		prev := parts[i-1]
		prevEndsDigit := len(prev) > 0 && prev[len(prev)-1] >= '0' && prev[len(prev)-1] <= '9'
		curStartsDigit := len(p) > 0 && p[0] >= '0' && p[0] <= '9'
		if prevEndsDigit && curStartsDigit {
			b.WriteByte('.')
		} else {
			b.WriteByte('-')
		}
		b.WriteString(p)
	}
	return b.String()
}

func (c *ModelCatalog) lookup(rawModel string) (catalogModelSpec, string, bool) {
	clean := strings.ToLower(strings.TrimSpace(rawModel))
	if clean == "" {
		return catalogModelSpec{}, "", false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()

	candidates := make([]string, 0, 8)
	addCand := func(v string) {
		if v != "" && !slices.Contains(candidates, v) {
			candidates = append(candidates, v)
		}
	}
	addCand(clean)
	if idx := strings.LastIndexByte(clean, '/'); idx >= 0 && idx+1 < len(clean) {
		base := clean[idx+1:]
		addCand(base)
		addCand(normalizeUnderscoreSlug(base))
	}
	addCand(normalizeUnderscoreSlug(clean))
	for _, existing := range slices.Clone(candidates) {
		if stripped := stripTrailingEffortSuffix(existing); stripped != existing {
			addCand(stripped)
		}
	}
	for _, cand := range slices.Clone(candidates) {
		if len(cand) > 9 && cand[len(cand)-9] == '-' && isAllDigits(cand[len(cand)-8:]) {
			addCand(cand[:len(cand)-9])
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

func modelBaseSlug(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if idx := strings.LastIndexByte(s, '/'); idx >= 0 && idx+1 < len(s) {
		s = s[idx+1:]
	}
	return normalizeUnderscoreSlug(s)
}

func isOpenValueWorkerFamily(base string, spec catalogModelSpec) (string, bool) {
	switch {
	case strings.HasPrefix(base, "glm-") || spec.ProviderID == "zhipuai":
		return "glm", true
	case strings.HasPrefix(base, "kimi-") || spec.ProviderID == "moonshotai":
		return "kimi", true
	case strings.HasPrefix(base, "deepseek-") || spec.ProviderID == "deepseek":
		return "deepseek", true
	default:
		return "", false
	}
}

func isUtilityOrNonAgentModel(raw string, spec catalogModelSpec) bool {
	if spec.ModelType != "" && spec.ModelType != "chat" && spec.ModelType != "text" {
		return true
	}
	low := strings.ToLower(strings.TrimSpace(raw))
	for _, bad := range []string{
		"classifier", "embed", "whisper", "tts", "image", "video",
		"audio", "legal", "uncensored", "nano-banana", "auto_model",
		"orchestrator", "trae-",
	} {
		if strings.Contains(low, bad) {
			return true
		}
	}
	return false
}

// extractVersionTuple extracts up to 3 numeric version segments (e.g. "gpt-6.3-astra" -> [6,3],
// "claude-fable-5-2" -> [5,2], "kimi-k3.1-pro" -> [3,1]) for deterministic newest-version sorting.
func extractVersionTuple(raw string) []int {
	base := stripTrailingEffortSuffix(modelBaseSlug(raw))
	// Strip known token-count markers like 256k, 60b so they don't confuse version numbers.
	var nums []int
	i := 0
	for i < len(base) && len(nums) < 3 {
		if base[i] < '0' || base[i] > '9' {
			i++
			continue
		}
		start := i
		for i < len(base) && base[i] >= '0' && base[i] <= '9' {
			i++
		}
		if i < len(base) && (base[i] == 'k' || base[i] == 'b' || base[i] == 'm') {
			// Skip parameter/context size suffixes like 60b, 256k, 1m.
			continue
		}
		seg := base[start:i]
		if len(seg) >= 4 {
			// Skip date stamps like 20261017 or 0614.
			continue
		}
		if v, err := strconv.Atoi(seg); err == nil {
			nums = append(nums, v)
		}
	}
	return nums
}

func compareVersionTuples(a, b []int) int {
	n := max(len(a), len(b))
	for i := range n {
		av, bv := 0, 0
		if i < len(a) {
			av = a[i]
		}
		if i < len(b) {
			bv = b[i]
		}
		if c := cmp.Compare(av, bv); c != 0 {
			return c
		}
	}
	return 0
}

func buildModelIntel(rawModel string, spec catalogModelSpec, matchedID string, found bool) ModelIntel {
	clean := strings.TrimSpace(rawModel)
	base := modelBaseSlug(clean)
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

	_, isValueWorker := isOpenValueWorkerFamily(base, spec)
	isSOTAFlagship := (found && !spec.OpenWeights && (spec.CostInput >= 6.0 || spec.CostOutput >= 30.0)) ||
		strings.Contains(base, "fable") || strings.Contains(base, "astra") || base == "o3"
	isLightweight := strings.Contains(base, "carbon") || strings.Contains(base, "haiku") ||
		strings.Contains(base, "-mini") || strings.Contains(base, "-nano") ||
		strings.Contains(base, "-flash") || strings.Contains(base, "-lite") || strings.HasSuffix(base, "-low")

	switch {
	case isSOTAFlagship:
		intel.RecommendedCostTier = "high"
		intel.RecommendedSpeedTier = "medium"
		intel.RecommendedEffort = "high"
		intel.RecommendedRoles = []string{"architect"}
		intel.RecommendedTags = []string{"architect", "sota", "planning"}
		intel.RecommendedWhenToUse = "顶级前沿 SOTA 模型，负责全局架构规划、复杂方案权衡与顶层任务拆解。"
	case isValueWorker:
		intel.RecommendedCostTier = "low"
		intel.RecommendedSpeedTier = "fast"
		intel.RecommendedEffort = "xhigh"
		intel.RecommendedRoles = []string{"worker"}
		intel.RecommendedTags = []string{"worker", "implement", "profiling", "fast"}
		intel.RecommendedWhenToUse = "高性价比实现 Worker：不负责高层架构拍板，专注按已细化设计高质量落地代码与批量任务。"
	case isLightweight:
		intel.RecommendedCostTier = "low"
		intel.RecommendedSpeedTier = "fast"
		intel.RecommendedEffort = "low"
		intel.RecommendedRoles = []string{"worker"}
		intel.RecommendedTags = []string{"worker", "profiling", "research", "fast"}
		intel.RecommendedWhenToUse = "低成本高速模型，适合只读仓库扫描、代码画像与高频轻量任务。"
	case strings.HasPrefix(base, "gpt-") || strings.Contains(base, "codex"):
		intel.RecommendedCostTier = "medium"
		intel.RecommendedSpeedTier = "fast"
		intel.RecommendedEffort = "xhigh"
		intel.RecommendedRoles = []string{"review", "coding"}
		intel.RecommendedTags = []string{"review", "testing", "verification", "cli", "coding"}
		intel.RecommendedWhenToUse = "适合严格 Code Review、边界测试补齐、质量验收与精准终端验证。"
	case strings.HasPrefix(base, "gemini-") || strings.Contains(base, "opus"):
		intel.RecommendedCostTier = "medium"
		intel.RecommendedSpeedTier = "fast"
		intel.RecommendedEffort = "xhigh"
		intel.RecommendedRoles = []string{"coding", "docs"}
		intel.RecommendedTags = []string{"coding", "design", "docs", "general", "knowledge", "multimodal"}
		intel.RecommendedWhenToUse = "主力编码与世界知识模型：负责根据架构框架填充细节设计、主力开发、文档编写与润色。"
	case strings.Contains(clean, "/"):
		intel.RecommendedCostTier = "low"
		intel.RecommendedSpeedTier = "fast"
		intel.RecommendedEffort = "medium"
		intel.RecommendedRoles = []string{"worker", "coding"}
		intel.RecommendedTags = []string{"worker", "coding", "intranet"}
		intel.RecommendedWhenToUse = fmt.Sprintf("节点私有/内部网关模型（%s），适合对应机器上的内网开发与代码实现。", clean)
	default:
		intel.RecommendedCostTier = "medium"
		intel.RecommendedSpeedTier = "medium"
		intel.RecommendedEffort = "medium"
		intel.RecommendedRoles = []string{"coding", "docs"}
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

type discoveredModelCandidate struct {
	harnessID string
	model     string
	base      string
	nodes     []domain.Node
	spec      catalogModelSpec
	found     bool
	version   []int
}

func (c discoveredModelCandidate) hasEffortSuffix() bool {
	return stripTrailingEffortSuffix(c.base) != c.base
}

func (c discoveredModelCandidate) isLightVariant() bool {
	return strings.Contains(c.base, "-flash") || strings.Contains(c.base, "-air") ||
		strings.Contains(c.base, "-mini") || strings.Contains(c.base, "-nano") ||
		strings.Contains(c.base, "-lite") || strings.Contains(c.base, "-turbo") ||
		strings.Contains(c.base, "carbon") || strings.Contains(c.base, "haiku") ||
		strings.HasSuffix(c.base, "-highspeed")
}

func compareCandidatesNewestFirst(a, b discoveredModelCandidate) int {
	// Prefer non-light flagship variant within the same major version.
	if a.isLightVariant() != b.isLightVariant() {
		if !a.isLightVariant() {
			return -1
		}
		return 1
	}
	// Prefer newer release_date from models.dev when both exist.
	if a.spec.ReleaseDate != "" && b.spec.ReleaseDate != "" && a.spec.ReleaseDate != b.spec.ReleaseDate {
		return cmp.Compare(b.spec.ReleaseDate, a.spec.ReleaseDate)
	}
	// Compare parsed numeric version tuple (e.g. 6.3 > 6.2 > 6.1, 5.4 > 5.3, 3.1 > 3.0).
	if c := compareVersionTuples(b.version, a.version); c != 0 {
		return c
	}
	// Prefer canonical un-suffixed model ID (so explicit reasoning_effort applies cleanly), except AGY -xhigh.
	if a.hasEffortSuffix() != b.hasEffortSuffix() {
		if !a.hasEffortSuffix() {
			return -1
		}
		return 1
	}
	// Prefer higher cost/capability tier and broader node coverage on tie.
	if a.spec.CostOutput != b.spec.CostOutput {
		return cmp.Compare(b.spec.CostOutput, a.spec.CostOutput)
	}
	if len(a.nodes) != len(b.nodes) {
		return cmp.Compare(len(b.nodes), len(a.nodes))
	}
	return cmp.Compare(a.model, b.model)
}

// SuggestStarterCapabilities inspects online nodes' real probed descriptors and models.dev metadata
// to propose a 4-tier hybrid architecture:
//
//	Tier 1 (architect): SOTA flagship reasoning for top-level architecture & planning (high)
//	Tier 2 (coding + docs): Workhorse frontier coding/detail-design & world knowledge/docs (xhigh)
//	Tier 3 (review): Independent strict code review & verification (xhigh)
//	Tier 4 (worker): Latest low-cost high-efficiency execution workers (GLM / Kimi / DeepSeek, xhigh)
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

	// Build candidate inventory keyed by (harness_id, exact_model_id) across online nodes.
	candByKey := make(map[string]*discoveredModelCandidate)
	for _, n := range onlineNodes {
		for _, d := range n.HarnessDescriptors {
			if d.ID == "mock" || d.Kind == "mock" {
				continue
			}
			seenOnNode := make(map[string]struct{})
			for _, rawM := range append([]string{d.DefaultModel}, d.AvailableModels...) {
				m := strings.TrimSpace(rawM)
				if m == "" {
					continue
				}
				if _, dup := seenOnNode[m]; dup {
					continue
				}
				seenOnNode[m] = struct{}{}
				spec, _, found := s.modelCatalog.lookup(m)
				if isUtilityOrNonAgentModel(m, spec) {
					continue
				}
				key := d.ID + "|" + m
				cand, ok := candByKey[key]
				if !ok {
					cand = &discoveredModelCandidate{
						harnessID: d.ID,
						model:     m,
						base:      modelBaseSlug(m),
						spec:      spec,
						found:     found,
						version:   extractVersionTuple(m),
					}
					candByKey[key] = cand
				}
				cand.nodes = append(cand.nodes, n)
			}
		}
	}

	allCands := make([]discoveredModelCandidate, 0, len(candByKey))
	for _, c := range candByKey {
		allCands = append(allCands, *c)
	}

	pickBest := func(filter func(discoveredModelCandidate) bool) (discoveredModelCandidate, bool) {
		var filtered []discoveredModelCandidate
		for _, c := range allCands {
			if filter(c) {
				filtered = append(filtered, c)
			}
		}
		if len(filtered) == 0 {
			return discoveredModelCandidate{}, false
		}
		slices.SortFunc(filtered, compareCandidatesNewestFirst)
		return filtered[0], true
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
	scopeFor := func(c discoveredModelCandidate) (string, string) {
		if len(c.nodes) == 1 {
			return c.nodes[0].ID, fmt.Sprintf("仅 %s 实测支持 %s", c.nodes[0].Name, c.model)
		}
		names := make([]string, 0, len(c.nodes))
		for _, n := range c.nodes {
			names = append(names, n.Name)
		}
		return "", fmt.Sprintf("%d/%d 台在线机器实测支持（%s）", len(c.nodes), len(onlineNodes), strings.Join(names, "、"))
	}

	isOpenAIModel := func(c discoveredModelCandidate) bool {
		return c.spec.ProviderID == "openai" || strings.HasPrefix(c.base, "gpt-") || c.base == "o3"
	}
	isAnthropicModel := func(c discoveredModelCandidate) bool {
		return c.spec.ProviderID == "anthropic" || strings.HasPrefix(c.base, "claude-")
	}
	isGoogleModel := func(c discoveredModelCandidate) bool {
		return c.spec.ProviderID == "google" || strings.HasPrefix(c.base, "gemini-")
	}
	isSOTAPriceBand := func(c discoveredModelCandidate) bool {
		return (c.found && !c.spec.OpenWeights && (c.spec.CostInput >= 6.0 || c.spec.CostOutput >= 30.0)) ||
			strings.Contains(c.base, "fable") || strings.Contains(c.base, "astra")
	}

	// ---------------- TIER 1: SOTA Architecture Planning (high) ----------------
	var sotaIDs []string
	var chosenCodexSOTA, chosenClaudeSOTA string

	if best, ok := pickBest(func(c discoveredModelCandidate) bool {
		return c.harnessID == "codex" && isOpenAIModel(c) && isSOTAPriceBand(c) && !c.hasEffortSuffix()
	}); ok {
		chosenCodexSOTA = best.base
		nodeID, covTxt := scopeFor(best)
		id := uniqueID("sota-architect-codex")
		sotaIDs = append(sotaIDs, id)
		recs = append(recs, StarterCapabilityRecommendation{
			ID:                id,
			Name:              "SOTA 架构规划 · " + shortModelLabel(best.model),
			NodeID:            nodeID,
			HarnessInstanceID: best.harnessID,
			Model:             best.model,
			ReasoningEffort:   "high",
			Tags:              []string{"architect", "sota", "planning"},
			WhenToUse:         "顶级前沿 SOTA 模型，负责全局架构规划、关键技术选型与顶层任务拆解。",
			CostTier:          "high",
			SpeedTier:         "medium",
			SupportsVision:    best.spec.SupportsVision,
			Priority:          10,
			Reason:            "架构规划首选（Codex 旗舰）：" + covTxt,
		})
	}

	if best, ok := pickBest(func(c discoveredModelCandidate) bool {
		return c.harnessID == "claude-code" && isAnthropicModel(c) && isSOTAPriceBand(c) && !c.hasEffortSuffix()
	}); ok {
		chosenClaudeSOTA = best.base
		nodeID, covTxt := scopeFor(best)
		id := uniqueID("sota-architect-claude")
		sotaIDs = append(sotaIDs, id)
		recs = append(recs, StarterCapabilityRecommendation{
			ID:                id,
			Name:              "SOTA 架构规划 · " + shortModelLabel(best.model),
			NodeID:            nodeID,
			HarnessInstanceID: best.harnessID,
			Model:             best.model,
			ReasoningEffort:   "high",
			Tags:              []string{"architect", "sota", "planning"},
			WhenToUse:         "顶级前沿 SOTA 模型，负责长程架构规划与深度技术拆解，与 Codex 旗舰互为备援。",
			CostTier:          "high",
			SpeedTier:         "medium",
			SupportsVision:    best.spec.SupportsVision,
			Priority:          15,
			Reason:            "架构规划备援（Claude Code 旗舰）：" + covTxt,
		})
	}

	// ---------------- TIER 2: Everyday Coding / Detail Design & World Knowledge / Docs (xhigh) ----------------
	var codingIDs []string

	// Prefer AGY frontier -xhigh variant (e.g. gemini-4-neon-xhigh) for Coding + Knowledge/Docs.
	if best, ok := pickBest(func(c discoveredModelCandidate) bool {
		return c.harnessID == "agy" && isGoogleModel(c) && !c.isLightVariant() && strings.HasSuffix(c.base, "-xhigh")
	}); ok {
		nodeID, covTxt := scopeFor(best)
		id := uniqueID("coding-docs-agy")
		codingIDs = append(codingIDs, id)
		recs = append(recs, StarterCapabilityRecommendation{
			ID:                id,
			Name:              "主力编码与文档 · " + shortModelLabel(best.model),
			NodeID:            nodeID,
			HarnessInstanceID: best.harnessID,
			Model:             best.model,
			ReasoningEffort:   "xhigh",
			Tags:              []string{"coding", "design", "docs", "general", "knowledge", "multimodal"},
			WhenToUse:         "主力编码与世界知识模型：根据 SOTA 架构填充细节设计、日常编码、文档编写与润色、多模态读图。",
			CostTier:          "medium",
			SpeedTier:         "fast",
			SupportsVision:    true,
			Priority:          20,
			IsDefault:         true,
			Reason:            "日常编码 + 知识文档主力（AGY xhigh）：" + covTxt,
		})
	} else if best, ok := pickBest(func(c discoveredModelCandidate) bool {
		return c.harnessID == "agy" && isGoogleModel(c) && !c.isLightVariant()
	}); ok {
		nodeID, covTxt := scopeFor(best)
		id := uniqueID("coding-docs-agy")
		codingIDs = append(codingIDs, id)
		recs = append(recs, StarterCapabilityRecommendation{
			ID:                id,
			Name:              "主力编码与文档 · " + shortModelLabel(best.model),
			NodeID:            nodeID,
			HarnessInstanceID: best.harnessID,
			Model:             best.model,
			ReasoningEffort:   "xhigh",
			Tags:              []string{"coding", "design", "docs", "general", "knowledge", "multimodal"},
			WhenToUse:         "主力编码与世界知识模型：根据 SOTA 架构填充细节设计、日常编码、文档编写与润色。",
			CostTier:          "medium",
			SpeedTier:         "fast",
			SupportsVision:    true,
			Priority:          20,
			IsDefault:         true,
			Reason:            "日常编码 + 知识文档主力（AGY）：" + covTxt,
		})
	}

	// Anthropic workhorse coding + docs model on claude-code (distinct from SOTA flagship, e.g. claude-opus-5-5).
	if best, ok := pickBest(func(c discoveredModelCandidate) bool {
		return c.harnessID == "claude-code" && isAnthropicModel(c) && !c.isLightVariant() && !c.hasEffortSuffix() && c.base != chosenClaudeSOTA
	}); ok {
		nodeID, covTxt := scopeFor(best)
		id := uniqueID("coding-docs-claude")
		codingIDs = append(codingIDs, id)
		recs = append(recs, StarterCapabilityRecommendation{
			ID:                id,
			Name:              "主力编码与文档 · " + shortModelLabel(best.model),
			NodeID:            nodeID,
			HarnessInstanceID: best.harnessID,
			Model:             best.model,
			ReasoningEffort:   "xhigh",
			Tags:              []string{"coding", "design", "docs", "refactor", "knowledge"},
			WhenToUse:         "主力编码与细化设计模型：填充架构细节、跨文件开发与文档润色，与 AGY 主力互为备援。",
			CostTier:          "medium",
			SpeedTier:         "medium",
			SupportsVision:    best.spec.SupportsVision,
			Priority:          25,
			IsDefault:         len(codingIDs) == 1,
			Reason:            "日常编码 + 知识文档主力（Claude Code xhigh）：" + covTxt,
		})
	}

	// ---------------- TIER 3: Independent Code Review & Verification (xhigh) ----------------
	var reviewID string
	if best, ok := pickBest(func(c discoveredModelCandidate) bool {
		return c.harnessID == "codex" && isOpenAIModel(c) && !c.isLightVariant() && !c.hasEffortSuffix() && c.base != chosenCodexSOTA && !isSOTAPriceBand(c)
	}); ok {
		nodeID, covTxt := scopeFor(best)
		reviewID = uniqueID("review-codex")
		recs = append(recs, StarterCapabilityRecommendation{
			ID:                reviewID,
			Name:              "严格评审与验收 · " + shortModelLabel(best.model),
			NodeID:            nodeID,
			HarnessInstanceID: best.harnessID,
			Model:             best.model,
			ReasoningEffort:   "xhigh",
			Tags:              []string{"review", "testing", "verification", "cli"},
			WhenToUse:         "独立评审与质量把关：严格 Code Review、边界测试补齐与终端回归验收。",
			CostTier:          "medium",
			SpeedTier:         "fast",
			SupportsVision:    best.spec.SupportsVision,
			Priority:          30,
			Reason:            "独立评审首选（Codex xhigh）：" + covTxt,
		})
	}

	// ---------------- TIER 4: Low-Cost Execution Workers (GLM / Kimi / DeepSeek latest, xhigh) ----------------
	var workerIDs []string
	workerFamilies := []struct {
		key   string
		label string
	}{
		{"glm", "GLM"},
		{"kimi", "Kimi"},
		{"deepseek", "DeepSeek"},
	}
	for idx, wf := range workerFamilies {
		matchFamily := func(c discoveredModelCandidate) bool {
			if c.harnessID != "claude-code" && c.harnessID != "codex" {
				return false
			}
			fam, ok := isOpenValueWorkerFamily(c.base, c.spec)
			return ok && fam == wf.key && !c.hasEffortSuffix()
		}
		// Prefer claude-code if available, else codex.
		pickForNodes := func(subset []domain.Node) (discoveredModelCandidate, bool) {
			allowed := make(map[string]bool, len(subset))
			for _, n := range subset {
				allowed[n.ID] = true
			}
			best, ok := pickBest(func(c discoveredModelCandidate) bool {
				if c.harnessID != "claude-code" || !matchFamily(c) {
					return false
				}
				for _, n := range c.nodes {
					if allowed[n.ID] {
						return true
					}
				}
				return false
			})
			if ok {
				return best, true
			}
			return pickBest(func(c discoveredModelCandidate) bool {
				if !matchFamily(c) {
					return false
				}
				for _, n := range c.nodes {
					if allowed[n.ID] {
						return true
					}
				}
				return false
			})
		}

		best, ok := pickForNodes(onlineNodes)
		if !ok {
			continue
		}
		nodeID, covTxt := scopeFor(best)
		id := uniqueID("worker-" + wf.key)
		workerIDs = append(workerIDs, id)
		recs = append(recs, StarterCapabilityRecommendation{
			ID:                id,
			Name:              fmt.Sprintf("低成本实现 · %s (%s)", wf.label, shortModelLabel(best.model)),
			NodeID:            nodeID,
			HarnessInstanceID: best.harnessID,
			Model:             best.model,
			ReasoningEffort:   "xhigh",
			Tags:              []string{"worker", "implement", "profiling", "fast"},
			WhenToUse:         fmt.Sprintf("低成本代码实现 Worker（%s 最新款）：不负责高层架构拍板，专注按细化设计快速写代码、补单测与批量扫描。", wf.label),
			CostTier:          "low",
			SpeedTier:         "fast",
			SupportsVision:    best.spec.SupportsVision,
			Priority:          40 + idx*5,
			Reason:            fmt.Sprintf("低成本实现 Worker（%s 最新）：%s", wf.label, covTxt),
		})

		// If the newest model of this family only exists on a subset of online nodes (e.g. passthrough/glm-5.4
		// on Mac vs glm-5.3 on Linux), also add a companion worker for the remaining nodes when they have an older version.
		if len(best.nodes) < len(onlineNodes) {
			covered := make(map[string]bool, len(best.nodes))
			for _, n := range best.nodes {
				covered[n.ID] = true
			}
			var uncovered []domain.Node
			for _, n := range onlineNodes {
				if !covered[n.ID] {
					uncovered = append(uncovered, n)
				}
			}
			if alt, altOK := pickForNodes(uncovered); altOK && alt.model != best.model {
				altNodeID, altCovTxt := scopeFor(alt)
				altID := uniqueID("worker-" + wf.key + "-alt")
				workerIDs = append(workerIDs, altID)
				recs = append(recs, StarterCapabilityRecommendation{
					ID:                altID,
					Name:              fmt.Sprintf("低成本实现 · %s (%s)", wf.label, shortModelLabel(alt.model)),
					NodeID:            altNodeID,
					HarnessInstanceID: alt.harnessID,
					Model:             alt.model,
					ReasoningEffort:   "xhigh",
					Tags:              []string{"worker", "implement", "profiling", "fast"},
					WhenToUse:         fmt.Sprintf("低成本代码实现 Worker（%s 跨节点备援）：承接未部署 %s 节点上的代码实现与批量扫描。", wf.label, shortModelLabel(best.model)),
					CostTier:          "low",
					SpeedTier:         "fast",
					SupportsVision:    alt.spec.SupportsVision,
					Priority:          42 + idx*5,
					Reason:            fmt.Sprintf("异构节点覆盖补充（%s）：%s", wf.label, altCovTxt),
				})
			}
		}
	}

	// Wire clean tier-aware fallback chains:
	// - SOTA falls back to peer SOTA -> coding workhorse
	// - Coding falls back to peer coding -> review
	// - Review falls back to coding workhorses (AGY neon4 -> Claude opus55)
	// - Low-cost workers fall back across peer low-cost workers -> coding workhorse
	for i := range recs {
		cur := recs[i]
		var fbs []string
		addFB := func(id string) {
			if id != "" && id != cur.ID && !slices.Contains(fbs, id) && len(fbs) < 3 {
				fbs = append(fbs, id)
			}
		}
		switch {
		case slices.Contains(cur.Tags, "architect"):
			for _, id := range sotaIDs {
				addFB(id)
			}
			for _, id := range codingIDs {
				addFB(id)
			}
		case cur.ID == reviewID:
			for _, id := range codingIDs {
				addFB(id)
			}
		case slices.Contains(cur.Tags, "worker"):
			for _, id := range workerIDs {
				addFB(id)
			}
			for _, id := range codingIDs {
				addFB(id)
			}
		default:
			for _, id := range codingIDs {
				addFB(id)
			}
			addFB(reviewID)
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
