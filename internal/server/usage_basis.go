package server

import (
	"context"
	"errors"
	"slices"

	"github.com/open-alex/alex/api/gen/nodepb"
	"github.com/open-alex/alex/internal/domain"
	"google.golang.org/protobuf/proto"
)

// settleUsage reads only the predecessor selected by the scheduler. Journal frames
// remain raw. Only the copy used for accounting, metrics and live updates is adjusted.
func settleUsage(ctx context.Context, tx domain.Repos, scope domain.AuthScope, run domain.Run, raw *nodepb.RunJournalEvent) (*nodepb.RunJournalEvent, domain.RunPatch, error) {
	var patch domain.RunPatch
	if !raw.Terminal {
		return raw, patch, nil
	}
	patch.ReportedInput = &raw.TokensIn
	patch.ReportedOutput = &raw.TokensOut
	patch.ReportedRead = raw.CacheReadTokens
	patch.ReportedWrite = raw.CacheWriteTokens
	if raw.CostSource == domain.CostSourceReported || raw.CostSource == domain.CostSourceEstimated || (raw.CostSource == "" && raw.CostUsd > 0) {
		costCopy := raw.CostUsd
		patch.ReportedCost = &costCopy
	}
	patch.CostSource = normalizeCostSource(raw)
	patch.UsageBasis = "unknown"

	switch raw.UsageProtocol {
	case "prompt":
		if !allowPromptUsageProtocol(ctx, tx, scope, run) {
			patch.UsageBasis = "legacy-node"
			return raw, patch, nil
		}
		patch.UsageBasis = "prompt"
		return raw, patch, nil
	case domain.ClaudeStreamProtocol:
		patch.UsageBasis = "claude-per-turn"
		if run.ResumeRequested == nil || !*run.ResumeRequested {
			return raw, patch, nil
		}
		// Claude Code's total_cost_usd only restores across --resume for the latest session in the
		// exact same cwd and resets otherwise, making cumulative cost subtraction unreliable.
		// Always compute resumed single-turn cost from the verified per-turn disjoint usage buckets.
		adjusted := proto.CloneOf(raw)
		readCount := int64(0)
		if raw.CacheReadTokens != nil && *raw.CacheReadTokens > 0 {
			readCount = *raw.CacheReadTokens
		}
		writeCount := int64(0)
		if raw.CacheWriteTokens != nil && *raw.CacheWriteTokens > 0 {
			writeCount = *raw.CacheWriteTokens
		}
		uncachedIn := max(0, raw.TokensIn-readCount-writeCount)
		costUSD, priced := domain.TryEstimateTokenCostUSDWithCache("claude-code", run.Model, uncachedIn, readCount, writeCount, raw.TokensOut)
		adjusted.CostUsd = costUSD
		if priced {
			patch.CostSource = domain.CostSourceEstimated
		} else {
			patch.CostSource = domain.CostSourceUnknown
		}
		return adjusted, patch, nil
	case domain.CodexCumulativeProtocol:
		return settleCumulativeUsage(ctx, tx, scope, run, raw, patch, "codex", "codex-cumulative")
	case domain.AGYCumulativeProtocol:
		return settleCumulativeUsage(ctx, tx, scope, run, raw, patch, "agy", "agy-cumulative")
	default:
		return raw, patch, nil
	}
}

func settleCumulativeUsage(
	ctx context.Context,
	tx domain.Repos,
	scope domain.AuthScope,
	run domain.Run,
	raw *nodepb.RunJournalEvent,
	patch domain.RunPatch,
	driverKind, basisPrefix string,
) (*nodepb.RunJournalEvent, domain.RunPatch, error) {
	if run.ResumeRequested == nil {
		return raw, patch, nil
	}
	if !*run.ResumeRequested {
		patch.UsageBasis = basisPrefix + "-initial"
		return raw, patch, nil
	}
	patch.UsageBasis = driverKind + "-unbased"
	prior, ok, err := loadVerifiedPriorRun(ctx, tx, scope, run, raw.SessionId)
	if err != nil {
		return nil, patch, err
	}
	if !ok || !compatibleCumulativePrior(driverKind, prior.UsageBasis) {
		return raw, patch, nil
	}
	if prior.ReportedInput == nil || prior.ReportedOutput == nil {
		return raw, patch, nil
	}
	in, out := raw.TokensIn-*prior.ReportedInput, raw.TokensOut-*prior.ReportedOutput
	read, okRead := usageDifference(raw.CacheReadTokens, prior.ReportedRead)
	write, okWrite := usageDifference(raw.CacheWriteTokens, prior.ReportedWrite)
	if in < 0 || out < 0 || !okRead || !okWrite || read > in || write > in-read {
		patch.UsageBasis = driverKind + "-reset"
		return raw, patch, nil
	}
	adjusted := proto.CloneOf(raw)
	adjusted.TokensIn, adjusted.TokensOut = in, out
	if raw.CacheReadTokens != nil {
		adjusted.CacheReadTokens = &read
	}
	if raw.CacheWriteTokens != nil {
		adjusted.CacheWriteTokens = &write
	}
	costUSD, priced := domain.TryEstimateTokenCostUSDWithCache(driverKind, run.Model, in-read-write, read, write, out)
	adjusted.CostUsd = costUSD
	if priced {
		patch.CostSource = domain.CostSourceEstimated
	} else {
		patch.CostSource = domain.CostSourceUnknown
	}
	patch.UsageBasis = basisPrefix + "-delta"
	return adjusted, patch, nil
}

func loadVerifiedPriorRun(ctx context.Context, tx domain.Repos, scope domain.AuthScope, run domain.Run, sessionID string) (domain.Run, bool, error) {
	if run.UsageBaseID == "" || run.ThreadID == "" || sessionID == "" || sessionID != run.ParkedSessionID {
		return domain.Run{}, false, nil
	}
	prior, err := tx.Runs().GetRun(ctx, scope, run.UsageBaseID)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.Run{}, false, nil
	}
	if err != nil {
		return domain.Run{}, false, err
	}
	if prior.ID == run.ID ||
		prior.State != domain.RunStateSucceeded ||
		prior.TenantID != scope.TenantID ||
		prior.ThreadID != run.ThreadID ||
		prior.NodeID != run.NodeID ||
		prior.HarnessInstanceID != run.HarnessInstanceID ||
		prior.NativeWorkspaceKey() != run.NativeWorkspaceKey() ||
		prior.ParkedSessionID != sessionID ||
		prior.ReadOnly != run.ReadOnly {
		return domain.Run{}, false, nil
	}
	return prior, true, nil
}

func compatibleCumulativePrior(driverKind, basis string) bool {
	switch driverKind {
	case "codex":
		switch basis {
		case "codex-cumulative-initial", "codex-cumulative-delta",
			"codex-0.174.0-initial", "codex-0.174.0-delta",
			"codex-unbased", "codex-reset":
			return true
		}
	case "agy":
		switch basis {
		case "agy-cumulative-initial", "agy-cumulative-delta",
			"agy-unbased", "agy-reset":
			return true
		}
	}
	return false
}

func normalizeCostSource(raw *nodepb.RunJournalEvent) string {
	switch raw.CostSource {
	case domain.CostSourceReported, domain.CostSourceEstimated, domain.CostSourceUnknown:
		return raw.CostSource
	default:
		if raw.CostUsd > 0 {
			return domain.CostSourceEstimated
		}
		return domain.CostSourceUnknown
	}
}

func allowPromptUsageProtocol(ctx context.Context, tx domain.Repos, scope domain.AuthScope, run domain.Run) bool {
	if run.HarnessInstanceID == "mock" {
		return true
	}
	// Upgraded claude-code / codex / agy drivers never emit "prompt"; seeing "prompt"
	// from them indicates an un-upgraded remote node with legacy accounting semantics.
	switch run.HarnessInstanceID {
	case "claude-code", "codex", "agy":
		return false
	}
	if run.NodeID == "" {
		return true
	}
	n, err := tx.Nodes().GetNode(ctx, scope, run.NodeID)
	if err != nil {
		return true
	}
	for _, desc := range n.HarnessDescriptors {
		if desc.ID == run.HarnessInstanceID {
			switch desc.Kind {
			case "claude-code", "codex", "agy":
				return false
			}
		}
	}
	if len(n.Capabilities) > 0 && !slices.Contains(n.Capabilities, domain.NodeCapUsageAccounting) {
		return false
	}
	return true
}

func usageDifference(current, prior *int64) (int64, bool) {
	if current == nil || prior == nil {
		return 0, current == nil && prior == nil
	}
	return *current - *prior, *current >= *prior && *prior >= 0
}
