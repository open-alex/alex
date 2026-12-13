package server

import (
	"context"
	"errors"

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
	patch.ReportedCost = &raw.CostUsd
	patch.UsageBasis = "unknown"
	if raw.UsageProtocol == "prompt" {
		patch.UsageBasis = "prompt"
		return raw, patch, nil
	}
	if raw.UsageProtocol != domain.CodexCumulativeProtocol || run.ResumeRequested == nil {
		return raw, patch, nil
	}
	if !*run.ResumeRequested {
		patch.UsageBasis = "codex-0.174.0-initial"
		return raw, patch, nil
	}
	patch.UsageBasis = "codex-unbased"
	if run.UsageBaseID == "" || run.ThreadID == "" || raw.SessionId == "" || raw.SessionId != run.ParkedSessionID {
		return raw, patch, nil
	}
	prior, err := tx.Runs().GetRun(ctx, scope, run.UsageBaseID)
	if errors.Is(err, domain.ErrNotFound) {
		return raw, patch, nil
	}
	if err != nil {
		return nil, patch, err
	}
	if prior.ID == run.ID || prior.State != domain.RunStateSucceeded || prior.TenantID != scope.TenantID || prior.ThreadID != run.ThreadID || prior.NodeID != run.NodeID || prior.HarnessInstanceID != run.HarnessInstanceID || prior.NativeWorkspaceKey() != run.NativeWorkspaceKey() || prior.ParkedSessionID != raw.SessionId || prior.ReadOnly || run.ReadOnly {
		return raw, patch, nil
	}
	switch prior.UsageBasis {
	case "codex-0.174.0-initial", "codex-0.174.0-delta", "codex-unbased", "codex-reset":
	default:
		return raw, patch, nil
	}
	if prior.ReportedInput == nil || prior.ReportedOutput == nil {
		return raw, patch, nil
	}
	in, out := raw.TokensIn-*prior.ReportedInput, raw.TokensOut-*prior.ReportedOutput
	read, okRead := usageDifference(raw.CacheReadTokens, prior.ReportedRead)
	write, okWrite := usageDifference(raw.CacheWriteTokens, prior.ReportedWrite)
	if in < 0 || out < 0 || !okRead || !okWrite || read > in || write > in-read {
		patch.UsageBasis = "codex-reset"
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
	adjusted.CostUsd = domain.EstimateTokenCostUSDWithCache("codex", run.Model, in-read-write, read, write, out)
	patch.UsageBasis = "codex-0.174.0-delta"
	return adjusted, patch, nil
}

func usageDifference(current, prior *int64) (int64, bool) {
	if current == nil || prior == nil {
		return 0, current == nil && prior == nil
	}
	return *current - *prior, *current >= *prior && *prior >= 0
}
