package domain

import "strings"

// CodexCumulativeProtocol is the semantic protocol name for Codex CLI versions
// verified against real recorded multi-turn `codex exec --json` + `resume` streams
// where `turn.completed.usage` is cumulative across turns in the same thread.
const CodexCumulativeProtocol = "codex-exec-cumulative-v1"

// AGYCumulativeProtocol marks AGY CLI streams where result.usage accumulates across
// `--resume` turns and `input_tokens` is disjoint from `cache_read_tokens`.
const AGYCumulativeProtocol = "agy-cumulative-v1"

// ClaudeStreamProtocol marks Claude Code stream-json results where `usage` is per-turn
// while `total_cost_usd` may accumulate across `--resume` turns.
const ClaudeStreamProtocol = "claude-stream-v1"

// CostSource classifies how a Run's CostUSD was obtained.
const (
	CostSourceReported  = "reported"
	CostSourceEstimated = "estimated"
	CostSourceUnknown   = "unknown"
)

// UsageBasisKnown reports whether a stored Run.UsageBasis represents a verified,
// comparable per-run token measurement suitable for totals and cache hit-rate ratios.
func UsageBasisKnown(basis string) bool {
	switch basis {
	case "prompt",
		"claude-per-turn",
		"codex-cumulative-initial",
		"codex-cumulative-delta",
		"codex-0.174.0-initial",
		"codex-0.174.0-delta",
		"agy-cumulative-initial",
		"agy-cumulative-delta":
		return true
	default:
		return false
	}
}

// TryEstimateTokenCostUSDWithCache prices disjoint input categories and output once.
// Returns (0, false) for unrecognized or unpriced models instead of fabricating a default quote.
func TryEstimateTokenCostUSDWithCache(kind, model string, uncachedIn, cachedIn, cacheWriteIn, tokensOut int64) (float64, bool) {
	if uncachedIn <= 0 && cachedIn <= 0 && cacheWriteIn <= 0 && tokensOut <= 0 {
		return 0, true
	}
	inPerM, outPerM, ok := modelUnitPricing(kind, model)
	if !ok {
		return 0, false
	}
	cachedPerM := inPerM * 0.10
	cacheWritePerM := inPerM * 1.25
	total := float64(max(0, uncachedIn))*inPerM +
		float64(max(0, cachedIn))*cachedPerM +
		float64(max(0, cacheWriteIn))*cacheWritePerM +
		float64(max(0, tokensOut))*outPerM
	return total / 1_000_000.0, true
}

// EstimateTokenCostUSDWithCache prices known models and returns 0 when unpriced.
func EstimateTokenCostUSDWithCache(kind, model string, uncachedIn, cachedIn, cacheWriteIn, tokensOut int64) float64 {
	cost, _ := TryEstimateTokenCostUSDWithCache(kind, model, uncachedIn, cachedIn, cacheWriteIn, tokensOut)
	return cost
}

func modelUnitPricing(kind, model string) (inPerM, outPerM float64, ok bool) {
	lower := strings.ToLower(strings.TrimSpace(model))
	switch {
	case strings.Contains(lower, "opus") || strings.Contains(lower, "fable"):
		return 15.0, 75.0, true
	case strings.Contains(lower, "haiku") || strings.Contains(lower, "mini") || strings.Contains(lower, "flash") || strings.Contains(lower, "carbon"):
		return 0.5, 2.0, true
	case strings.Contains(lower, "sonnet"):
		return 3.0, 15.0, true
	case strings.Contains(lower, "gemini") || strings.Contains(lower, "neon"):
		return 2.0, 8.0, true
	case strings.Contains(lower, "gpt-") || strings.Contains(lower, "codex") || strings.Contains(lower, "o1") || strings.Contains(lower, "o3") || strings.Contains(lower, "o4"):
		return 2.5, 10.0, true
	case lower == "" && kind == "claude-code":
		return 3.0, 15.0, true
	case lower == "" && kind == "codex":
		return 2.5, 10.0, true
	case lower == "" && kind == "agy":
		return 2.0, 8.0, true
	default:
		// Unrecognized custom/local/proxy model: explicitly unpriced rather than fabricated.
		return 0, 0, false
	}
}
