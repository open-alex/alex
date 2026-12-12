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

// StarterCapabilityRecommendation proposes a ready-to-apply Dispatch Role (with its ordered
// candidate chain) built from live online nodes' real probed descriptors and models.dev metadata.
type StarterCapabilityRecommendation struct {
	ID                 string                       `json:"id"`
	Name               string                       `json:"name"`
	AllowedNodeIDs     []string                     `json:"allowed_node_ids"`
	HarnessInstanceID  string                       `json:"harness_instance_id"`
	Model              string                       `json:"model,omitempty"`
	ReasoningEffort    string                       `json:"reasoning_effort,omitempty"`
	Candidates         []domain.CapabilityCandidate `json:"candidates"`
	FollowCapabilityID string                       `json:"follow_capability_id,omitempty"`
	Tier               string                       `json:"tier,omitempty"`
	Tags               []string                     `json:"tags"`
	WhenToUse          string                       `json:"when_to_use"`
	CostTier           string                       `json:"cost_tier"`
	SpeedTier          string                       `json:"speed_tier"`
	SupportsVision     bool                         `json:"supports_vision"`
	FallbackIDs        []string                     `json:"fallback_ids"`
	Priority           int                          `json:"priority"`
	IsDefault          bool                         `json:"is_default"`
	Reason             string                       `json:"reason"`
	Playbook           string                       `json:"playbook,omitempty"`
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

func swapDigitSeparator(s string, from, to byte) string {
	b := []byte(s)
	changed := false
	for i := 1; i+1 < len(b); i++ {
		if b[i] == from && b[i-1] >= '0' && b[i-1] <= '9' && b[i+1] >= '0' && b[i+1] <= '9' {
			b[i] = to
			changed = true
		}
	}
	if !changed {
		return s
	}
	return string(b)
}

func (c *ModelCatalog) lookup(rawModel string) (catalogModelSpec, string, bool) {
	clean := strings.ToLower(strings.TrimSpace(rawModel))
	if clean == "" {
		return catalogModelSpec{}, "", false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()

	candidates := make([]string, 0, 12)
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
		addCand(swapDigitSeparator(existing, '-', '.'))
		addCand(swapDigitSeparator(existing, '.', '-'))
	}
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

// extractVersionTuple extracts up to 3 numeric version segments (e.g. "gpt-5.4-pro" -> [5,4],
// "claude-opus-4-6" -> [4,6], "kimi-k2.5" -> [2,5]) for deterministic newest-version sorting.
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
		base == "o3" || strings.HasSuffix(base, "-pro") && strings.HasPrefix(base, "gpt-")
	isLightweight := strings.Contains(base, "carbon") || strings.Contains(base, "haiku") ||
		strings.Contains(base, "-mini") || strings.Contains(base, "-nano") ||
		strings.Contains(base, "-flash") || strings.Contains(base, "-lite") || strings.HasSuffix(base, "-low")

	switch {
	case isSOTAFlagship:
		intel.RecommendedCostTier = "high"
		intel.RecommendedSpeedTier = "medium"
		intel.RecommendedEffort = "high"
		intel.RecommendedRoles = []string{"frontier"}
		intel.RecommendedTags = []string{"frontier", "planning"}
		intel.RecommendedWhenToUse = "顶级前沿旗舰模型，适合复杂架构规划、深度分析与顶层任务拆解。"
	case isValueWorker:
		intel.RecommendedCostTier = "low"
		intel.RecommendedSpeedTier = "fast"
		intel.RecommendedEffort = "xhigh"
		intel.RecommendedRoles = []string{"fast_worker"}
		intel.RecommendedTags = []string{"worker", "fast"}
		intel.RecommendedWhenToUse = "高性价比批量执行模型：按明确方案高效落地实现、整理与后台扫描。"
	case isLightweight:
		intel.RecommendedCostTier = "low"
		intel.RecommendedSpeedTier = "fast"
		intel.RecommendedEffort = "low"
		intel.RecommendedRoles = []string{"fast_worker"}
		intel.RecommendedTags = []string{"worker", "profiling", "fast"}
		intel.RecommendedWhenToUse = "低成本高速模型，适合只读检索、知识画像与高频轻量任务。"
	case strings.HasPrefix(base, "gpt-") || strings.Contains(base, "codex"):
		intel.RecommendedCostTier = "medium"
		intel.RecommendedSpeedTier = "fast"
		intel.RecommendedEffort = "xhigh"
		intel.RecommendedRoles = []string{"review", "workhorse"}
		intel.RecommendedTags = []string{"review", "verification"}
		intel.RecommendedWhenToUse = "适合严谨评审、事实与边界核查、自动化验证及命令行执行。"
	case strings.HasPrefix(base, "gemini-") || strings.Contains(base, "opus") || strings.Contains(base, "sonnet"):
		intel.RecommendedCostTier = "medium"
		intel.RecommendedSpeedTier = "fast"
		intel.RecommendedEffort = "xhigh"
		intel.RecommendedRoles = []string{"workhorse"}
		intel.RecommendedTags = []string{"workhorse", "general", "multimodal"}
		intel.RecommendedWhenToUse = "综合主力模型：适合日常开发、方案细化、资料调研、长文写作与多模态理解。"
	case strings.Contains(clean, "/"):
		intel.RecommendedCostTier = "low"
		intel.RecommendedSpeedTier = "fast"
		intel.RecommendedEffort = "medium"
		intel.RecommendedRoles = []string{"fast_worker", "workhorse"}
		intel.RecommendedTags = []string{"worker", "custom"}
		intel.RecommendedWhenToUse = fmt.Sprintf("节点自定义通道模型（%s），适合对应机器上的专项任务与批量执行。", clean)
	default:
		intel.RecommendedCostTier = "medium"
		intel.RecommendedSpeedTier = "medium"
		intel.RecommendedEffort = "medium"
		intel.RecommendedRoles = []string{"workhorse"}
		intel.RecommendedTags = []string{"general"}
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
	// Compare parsed numeric version tuple FIRST (e.g. 6.3 > 6.2 > 6.1, 5.5 > 5.4, 3.1 > 3.0)
	// so a minor mid-tier release a few days later cannot outrank the flagship tier of the same version.
	if c := compareVersionTuples(b.version, a.version); c != 0 {
		return c
	}
	// Within the same version tuple, prefer higher cost/capability tier (e.g. opus-5-5 > sonnet-5-5)
	// before comparing release dates.
	if a.spec.CostOutput != b.spec.CostOutput {
		return cmp.Compare(b.spec.CostOutput, a.spec.CostOutput)
	}
	// Prefer newer release_date from models.dev when version and tier tie.
	if a.spec.ReleaseDate != "" && b.spec.ReleaseDate != "" && a.spec.ReleaseDate != b.spec.ReleaseDate {
		return cmp.Compare(b.spec.ReleaseDate, a.spec.ReleaseDate)
	}
	// Prefer canonical un-suffixed model ID (so explicit reasoning_effort applies cleanly), except AGY -xhigh.
	if a.hasEffortSuffix() != b.hasEffortSuffix() {
		if !a.hasEffortSuffix() {
			return -1
		}
		return 1
	}
	if len(a.nodes) != len(b.nodes) {
		return cmp.Compare(len(b.nodes), len(a.nodes))
	}
	return cmp.Compare(a.model, b.model)
}

// SuggestStarterCapabilities inspects online nodes' real probed descriptors and models.dev metadata
// to synthesize ready-to-apply Dispatch Roles (each carrying its full ordered candidate chain) for the
// selected scenario template: "general" (default) | "engineering" | "research" | "minimal".
func (s *Service) SuggestStarterCapabilities(ctx context.Context, scope domain.AuthScope, templateID string) ([]StarterCapabilityRecommendation, error) {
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
			c.base == "o3" || (strings.HasSuffix(c.base, "-pro") && strings.HasPrefix(c.base, "gpt-"))
	}

	appendUniqueCand := func(list []domain.CapabilityCandidate, h, m, effort string) []domain.CapabilityCandidate {
		for _, existing := range list {
			if existing.HarnessInstanceID == h && existing.Model == m {
				return list
			}
		}
		return append(list, domain.CapabilityCandidate{
			HarnessInstanceID: h,
			Model:             m,
			ReasoningEffort:   effort,
			AllowedNodeIDs:    []string{},
		})
	}

	// Build reusable tier candidate chains from the cluster's real probed models.
	var frontierChain, workhorseChain, reviewChain, workerChain []domain.CapabilityCandidate
	var chosenCodexSOTA, chosenClaudeSOTA string

	if best, ok := pickBest(func(c discoveredModelCandidate) bool {
		return c.harnessID == "codex" && isOpenAIModel(c) && isSOTAPriceBand(c) && !c.hasEffortSuffix()
	}); ok {
		chosenCodexSOTA = best.base
		frontierChain = appendUniqueCand(frontierChain, best.harnessID, best.model, "high")
	}
	if best, ok := pickBest(func(c discoveredModelCandidate) bool {
		return c.harnessID == "claude-code" && isAnthropicModel(c) && isSOTAPriceBand(c) && !c.hasEffortSuffix()
	}); ok {
		chosenClaudeSOTA = best.base
		frontierChain = appendUniqueCand(frontierChain, best.harnessID, best.model, "high")
	}

	if best, ok := pickBest(func(c discoveredModelCandidate) bool {
		return c.harnessID == "agy" && isGoogleModel(c) && !c.isLightVariant() && strings.HasSuffix(c.base, "-xhigh")
	}); ok {
		workhorseChain = appendUniqueCand(workhorseChain, best.harnessID, best.model, "xhigh")
	} else if best, ok := pickBest(func(c discoveredModelCandidate) bool {
		return c.harnessID == "agy" && isGoogleModel(c) && !c.isLightVariant()
	}); ok {
		workhorseChain = appendUniqueCand(workhorseChain, best.harnessID, best.model, "xhigh")
	}
	if best, ok := pickBest(func(c discoveredModelCandidate) bool {
		return c.harnessID == "claude-code" && isAnthropicModel(c) && !c.isLightVariant() && !c.hasEffortSuffix() && c.base != chosenClaudeSOTA && !isSOTAPriceBand(c)
	}); ok {
		workhorseChain = appendUniqueCand(workhorseChain, best.harnessID, best.model, "xhigh")
	} else if best, ok := pickBest(func(c discoveredModelCandidate) bool {
		return c.harnessID == "claude-code" && isAnthropicModel(c) && !c.isLightVariant() && !c.hasEffortSuffix()
	}); ok {
		workhorseChain = appendUniqueCand(workhorseChain, best.harnessID, best.model, "xhigh")
	}

	if best, ok := pickBest(func(c discoveredModelCandidate) bool {
		return c.harnessID == "codex" && isOpenAIModel(c) && !c.isLightVariant() && !c.hasEffortSuffix() && c.base != chosenCodexSOTA && !isSOTAPriceBand(c)
	}); ok {
		reviewChain = appendUniqueCand(reviewChain, best.harnessID, best.model, "xhigh")
	} else if best, ok := pickBest(func(c discoveredModelCandidate) bool {
		return c.harnessID == "codex" && isOpenAIModel(c) && !c.isLightVariant() && !c.hasEffortSuffix()
	}); ok {
		reviewChain = appendUniqueCand(reviewChain, best.harnessID, best.model, "xhigh")
	}
	for _, wc := range workhorseChain {
		reviewChain = appendUniqueCand(reviewChain, wc.HarnessInstanceID, wc.Model, wc.ReasoningEffort)
	}

	// Low-cost execution workers: latest GLM / Kimi / DeepSeek (+ companion versions when heterogeneous nodes differ).
	for _, famKey := range []string{"kimi", "glm", "deepseek"} {
		matchFamily := func(c discoveredModelCandidate) bool {
			if c.harnessID != "claude-code" && c.harnessID != "codex" {
				return false
			}
			fam, ok := isOpenValueWorkerFamily(c.base, c.spec)
			return ok && fam == famKey && !c.hasEffortSuffix()
		}
		pickForNodes := func(subset []domain.Node) (discoveredModelCandidate, bool) {
			allowed := make(map[string]bool, len(subset))
			for _, n := range subset {
				allowed[n.ID] = true
			}
			for _, wantH := range []string{"claude-code", ""} {
				if best, ok := pickBest(func(c discoveredModelCandidate) bool {
					if wantH != "" && c.harnessID != wantH {
						return false
					}
					if !matchFamily(c) {
						return false
					}
					for _, n := range c.nodes {
						if allowed[n.ID] {
							return true
						}
					}
					return false
				}); ok {
					return best, true
				}
			}
			return discoveredModelCandidate{}, false
		}
		best, ok := pickForNodes(onlineNodes)
		if !ok {
			continue
		}
		workerChain = appendUniqueCand(workerChain, best.harnessID, best.model, "xhigh")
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
				workerChain = appendUniqueCand(workerChain, alt.harnessID, alt.model, "xhigh")
			}
		}
	}
	if len(workerChain) == 0 {
		if best, ok := pickBest(func(c discoveredModelCandidate) bool {
			return c.isLightVariant()
		}); ok {
			workerChain = appendUniqueCand(workerChain, best.harnessID, best.model, "low")
		}
	}

	// Ensure every tier falls back gracefully if the cluster only has a subset of providers.
	if len(workhorseChain) == 0 {
		if best, ok := pickBest(func(c discoveredModelCandidate) bool { return !c.isLightVariant() }); ok {
			workhorseChain = appendUniqueCand(workhorseChain, best.harnessID, best.model, "high")
		} else if len(allCands) > 0 {
			workhorseChain = appendUniqueCand(workhorseChain, allCands[0].harnessID, allCands[0].model, "medium")
		}
	}
	if len(frontierChain) == 0 {
		frontierChain = slices.Clone(workhorseChain)
	}
	if len(reviewChain) == 0 {
		reviewChain = slices.Clone(workhorseChain)
	}
	if len(workerChain) == 0 {
		workerChain = slices.Clone(workhorseChain)
	}

	makeRole := func(
		id, name, tier, whenToUse, cost, speed, followID, playbook string,
		tags []string,
		cands []domain.CapabilityCandidate,
		priority int,
		isDefault, vision bool,
	) StarterCapabilityRecommendation {
		var pH, pM, pE string
		var pNodes []string
		if len(cands) > 0 {
			pH = cands[0].HarnessInstanceID
			pM = cands[0].Model
			pE = cands[0].ReasoningEffort
			pNodes = cands[0].AllowedNodeIDs
		}
		if pNodes == nil {
			pNodes = []string{}
		}
		if cands == nil {
			cands = []domain.CapabilityCandidate{}
		}
		reason := fmt.Sprintf("已按当前 %d 台在线机器实测目录生成 %d 个顺位候选", len(onlineNodes), len(cands))
		if followID != "" {
			reason = "默认复用主力分工的模型链，可随时切换为独立配置"
		}
		return StarterCapabilityRecommendation{
			ID:                 id,
			Name:               name,
			AllowedNodeIDs:     pNodes,
			HarnessInstanceID:  pH,
			Model:              pM,
			ReasoningEffort:    pE,
			Candidates:         cands,
			FollowCapabilityID: followID,
			Tier:               tier,
			Tags:               tags,
			WhenToUse:          whenToUse,
			CostTier:           cost,
			SpeedTier:          speed,
			SupportsVision:     vision,
			FallbackIDs:        []string{},
			Priority:           priority,
			IsDefault:          isDefault,
			Reason:             reason,
			Playbook:           playbook,
		}
	}

	switch strings.ToLower(strings.TrimSpace(templateID)) {
	case "engineering":
		playbook := "复杂需求先由「架构规划」输出顶层方案与模块边界；由「日常编码与细化设计」按框架补齐细节接口；边界明确的子任务拆给「低成本实现 Worker」批量落地；交付前交「评审与验收」做跨模型把关。"
		return []StarterCapabilityRecommendation{
			makeRole("role-architect", "架构规划（SOTA）", "frontier",
				"全局架构设计、关键技术选型、疑难根因定位与顶层步骤拆解。",
				"high", "medium", "", playbook, []string{"architect", "planning"}, frontierChain, 10, false, true),
			makeRole("role-coding", "日常编码与细化设计", "workhorse",
				"按架构框架细化模块设计、主力功能开发与复杂排错。",
				"medium", "fast", "", "", []string{"coding", "design", "general"}, workhorseChain, 20, true, true),
			makeRole("role-docs", "世界知识与文档润色", "workhorse",
				"资料调研、技术方案撰写、文字润色与多模态读图。",
				"medium", "fast", "role-coding", "", []string{"docs", "knowledge", "multimodal"}, nil, 30, false, true),
			makeRole("role-review", "评审与验收", "review",
				"独立 Code Review、边界测试补齐与命令行质量验收。",
				"medium", "fast", "", "", []string{"review", "testing", "verification"}, reviewChain, 40, false, false),
			makeRole("role-worker", "低成本实现 Worker", "fast_worker",
				"按已定细化设计批量写代码、补单测与后台知识/代码库画像（节省主力额度）。",
				"low", "fast", "", "", []string{"worker", "implement", "profiling"}, workerChain, 50, false, false),
		}, nil

	case "research":
		playbook := "新主题先由「深度调研与立项」确定研究框架与核心问题；「资料抓取与摘要」并行整理一手材料；「长文写作与润色」完成成稿；输出前交「事实核查与审校」独立校验逻辑与引用。"
		return []StarterCapabilityRecommendation{
			makeRole("role-research-lead", "深度调研与立项", "frontier",
				"确定研究框架、交叉对比复杂论据、提炼核心结论与报告结构。",
				"high", "medium", "", playbook, []string{"research", "planning"}, frontierChain, 10, false, true),
			makeRole("role-writer", "长文写作与润色", "workhorse",
				"撰写报告、文章与方案，优化表达结构，以及多模态图表解读。",
				"medium", "fast", "", "", []string{"writing", "docs", "general"}, workhorseChain, 20, true, true),
			makeRole("role-factcheck", "事实核查与审校", "review",
				"跨模型核验数据引用、逻辑漏洞、结构偏差与表达质量。",
				"medium", "fast", "", "", []string{"review", "verification"}, reviewChain, 30, false, false),
			makeRole("role-digest", "资料抓取与摘要", "fast_worker",
				"批量网页/文档摘录、会议纪要清洗与定时信息流汇总。",
				"low", "fast", "", "", []string{"worker", "fast", "profiling"}, workerChain, 40, false, false),
		}, nil

	case "minimal":
		return []StarterCapabilityRecommendation{
			makeRole("role-default", "默认主力", "workhorse",
				"所有任务的默认执行入口；需要拆分特定场景时再新建自定义分工。",
				"medium", "fast", "", "", []string{"general"}, workhorseChain, 10, true, true),
		}, nil

	default: // "general"
		playbook := "日常对话、信息整理与文档直接交「日常主力」；复杂研究、重大决策或需要多步拆解的任务先交「深度思考与规划」定方案；批量摘要、资料初筛与后台画像交给「轻量快速处理」节省主力额度。"
		return []StarterCapabilityRecommendation{
			makeRole("role-main", "日常主力", "workhorse",
				"绝大多数日常对话、资料整理、文档起草、多模态理解与常规任务。",
				"medium", "fast", "", playbook, []string{"general", "workhorse"}, workhorseChain, 10, true, true),
			makeRole("role-deep", "深度思考与规划", "frontier",
				"复杂问题拆解、跨主题深度分析、长周期方案设计与关键拍板。",
				"high", "medium", "", "", []string{"frontier", "planning"}, frontierChain, 20, false, true),
			makeRole("role-fast", "轻量快速处理", "fast_worker",
				"批量摘要、格式转换、后台知识画像与低成本重复执行任务。",
				"low", "fast", "", "", []string{"worker", "fast", "profiling"}, workerChain, 30, false, false),
		}, nil
	}
}
