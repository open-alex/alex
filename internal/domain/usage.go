package domain

import "strings"

// CodexCumulativeProtocol is verified against the CLI JSONL resume stream.
const CodexCumulativeProtocol = "codex-0.174.0"

// EstimateTokenCostUSDWithCache prices disjoint input categories and output once.
func EstimateTokenCostUSDWithCache(kind, model string, uncachedIn, cachedIn, cacheWriteIn, tokensOut int64) float64 {
	if uncachedIn <= 0 && cachedIn <= 0 && cacheWriteIn <= 0 && tokensOut <= 0 {
		return 0
	}
	inPerM, outPerM := 2.0, 8.0
	lower := strings.ToLower(model)
	switch {
	case strings.Contains(lower, "opus"):
		inPerM, outPerM = 15.0, 75.0
	case strings.Contains(lower, "haiku") || strings.Contains(lower, "mini") || strings.Contains(lower, "flash"):
		inPerM, outPerM = 0.5, 2.0
	case strings.Contains(lower, "sonnet") || kind == "claude-code":
		inPerM, outPerM = 3.0, 15.0
	case kind == "codex":
		inPerM, outPerM = 2.5, 10.0
	case kind == "agy" || kind == "acp":
		inPerM, outPerM = 2.0, 8.0
	}
	cachedPerM := inPerM * 0.10
	cacheWritePerM := inPerM * 1.25
	total := float64(max(0, uncachedIn))*inPerM +
		float64(max(0, cachedIn))*cachedPerM +
		float64(max(0, cacheWriteIn))*cacheWritePerM +
		float64(max(0, tokensOut))*outPerM
	return total / 1_000_000.0
}
