package driver

import (
	"context"
	"github.com/open-alex/alex/internal/domain"
	"os/exec"
	"strings"
)

// PermissionMode defines the workspace execution permission tier.
// Read-only / plan modes can never be relaxed regardless of workspace tier.
type PermissionMode string

// PermissionMode values map to native harness permission modes.
const (
	PermissionAsk        PermissionMode = "ask"
	PermissionAuto       PermissionMode = "auto"
	PermissionFullAccess PermissionMode = "full_access"
	PermissionReadOnly   PermissionMode = "readonly"
)

// InstanceProfile binds a logical harness_instance_id (e.g. "claude-native", "claude-custom",
// "codex-main", "agy-main") to a concrete driver kind, binary, env overrides, and optional quota_pool.
type InstanceProfile struct {
	ID               string            `toml:"id" json:"id"`
	Kind             string            `toml:"kind" json:"kind"` // claude-code | codex | agy | acp | mock
	Binary           string            `toml:"binary" json:"binary"`
	Args             []string          `toml:"args" json:"args"`
	Env              map[string]string `toml:"env" json:"env"`
	QuotaPool        string            `toml:"quota_pool" json:"quota_pool,omitempty"`
	PermissionMode   PermissionMode    `toml:"permission_mode" json:"permission_mode,omitempty"`
	DefaultModel     string            `toml:"default_model" json:"default_model,omitempty"`
	AvailableModels  []string          `toml:"available_models" json:"available_models,omitempty"`
	SupportedEfforts []string          `toml:"supported_efforts" json:"supported_efforts,omitempty"`
	DefaultEffort    string            `toml:"default_effort" json:"default_effort,omitempty"`
}

// ExecWrapper wraps a prepared *exec.Cmd inside an OS confinement sandbox (Seatbelt / bwrap)
// and injects isolated toolchain cache environment variables.
type ExecWrapper func(ctx context.Context, cmd *exec.Cmd, spec RunSpec, readonly bool) (*exec.Cmd, error)

// ClassifyFailure inspects a harness error message to distinguish quota/rate-limit
// circuit-breaker triggers from transient or fatal failures.
func ClassifyFailure(msg string) (string, bool, bool) {
	lower := strings.ToLower(msg)
	for _, kw := range []string{
		"quota",
		"insufficient_quota",
		"usage limit",
		"credit balance",
		"billing",
		"plan limit",
		"hit your limit",
	} {
		if strings.Contains(lower, kw) {
			return "quota_exhausted", true, false
		}
	}
	for _, kw := range []string{
		"429",
		"rate limit",
		"rate_limit",
		"too many requests",
		"overloaded",
		"529",
		"503",
		"temporarily unavailable",
	} {
		if strings.Contains(lower, kw) {
			return "rate_limited", false, true
		}
	}
	return "execution_failed", false, false
}

// ResumeCommand returns the human-usable local CLI command to attach to a parked native session.
func ResumeCommand(kind, sessionID string) string {
	if sessionID == "" {
		return ""
	}
	switch kind {
	case "claude-code":
		return "claude --resume " + sessionID
	case "codex":
		return "codex exec resume " + sessionID
	case "agy":
		return "agy --resume " + sessionID
	default:
		return ""
	}
}

// EstimateTokenCostUSD provides a conservative USD fallback estimate when a CLI harness reports
// token counts without an authoritative total_cost_usd field.
func EstimateTokenCostUSD(kind, model string, tokensIn, tokensOut int64) float64 {
	return EstimateTokenCostUSDWithCache(kind, model, tokensIn, 0, 0, tokensOut)
}

// EstimateTokenCostUSDWithCache estimates USD cost accounting for prompt cache discounts
// (cached input reads priced at 10% of uncached input; cache creation at 125% of uncached input).
func EstimateTokenCostUSDWithCache(kind, model string, uncachedIn, cachedIn, cacheWriteIn, tokensOut int64) float64 {
	return domain.EstimateTokenCostUSDWithCache(kind, model, uncachedIn, cachedIn, cacheWriteIn, tokensOut)
}

// Keep absent readings distinct from an explicit zero, including across journal replay.
func validCacheParts(total int64, read, write *int64) (*int64, *int64) {
	if total < 0 || read != nil && *read < 0 || write != nil && *write < 0 || cacheCount(read) > total-cacheCount(write) {
		return nil, nil
	}
	return read, write
}

func cacheCount(v *int64) int64 {
	if v == nil {
		return 0
	}
	return max(0, *v)
}
