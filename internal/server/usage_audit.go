package server

import (
	"cmp"
	"slices"
	"strings"

	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
)

type usageBucket struct {
	openapi.UsageAuditRow
	durations []int64
}

func knownRunCost(r domain.Run) bool {
	if uncertainUsage(r.UsageBasis) {
		return false
	}
	switch r.CostSource {
	case domain.CostSourceReported, domain.CostSourceEstimated:
		return true
	case domain.CostSourceUnknown:
		return false
	default:
		return r.ReportedCost != nil || r.CostUSD > 0
	}
}

func (b *usageBucket) add(r domain.Run, tools int) {
	b.Runs++
	if !knownRunCost(r) {
		b.CostMissing++
	}
	b.Tools += tools
	if uncertainUsage(r.UsageBasis) {
		b.UncertainRuns++
	} else {
		b.TokensIn += r.TokensIn
		b.TokensOut += r.TokensOut
		b.CostUsd += r.CostUSD
		b.EstimatedUsd += r.CostUSD
		addCacheSample(r, &b.CacheReadTokens, &b.CacheWriteTokens, &b.CacheSampleInput, &b.CacheReadSamples, &b.CacheWriteSamples)
	}
	if r.ColdRetry {
		b.ColdRetries++
	}
	if r.ResumeRequested != nil {
		if *r.ResumeRequested {
			b.ResumeRequests++
		} else {
			b.Cold++
		}
	}
	if r.StartedAt != nil && r.FinishedAt != nil && !r.FinishedAt.Before(*r.StartedAt) {
		d := r.FinishedAt.Sub(*r.StartedAt).Milliseconds()
		b.RunMs += d
		b.durations = append(b.durations, d)
	}
	switch r.State {
	case domain.RunStateSucceeded:
		b.Succeeded++
	case domain.RunStateCanceled:
		b.Canceled++
	case domain.RunStateFailedQuota:
		b.QuotaFailures++
		b.Failed++
	case domain.RunStateFailedFatal, domain.RunStateFailedTransient:
		b.Failed++
	case domain.RunStateOutcomeUnknown:
		b.Unknown++
	case domain.RunStateQueued, domain.RunStateDispatching, domain.RunStateRunning, domain.RunStateAwaitingApproval, domain.RunStateCancelling:
		b.Pending++
	}
}

func (b *usageBucket) finish() openapi.UsageAuditRow {
	n := len(b.durations)
	if n > 0 {
		slices.Sort(b.durations)
		b.MeasuredRuns = n
		b.P50Ms = b.durations[(50*n-1)/100]
		b.P85Ms = b.durations[(85*n-1)/100]
	}
	return b.UsageAuditRow
}

// usageAudit counts each run once within each independent dimension.
// Lifecycle wall time and summed execution time are intentionally distinct.
func usageAudit(runs []domain.Run, records []domain.RunAudit) ([]domain.Run, []openapi.UsageAuditRow) {
	byID := make(map[string]domain.RunAudit, len(records))
	for _, a := range records {
		byID[a.RunID] = a
	}
	type key struct{ dim, id string }
	buckets := make(map[key]*usageBucket)
	visible := make([]domain.Run, 0, len(runs))
	for _, r := range runs {
		a, ok := byID[r.ID]
		if !ok {
			continue
		}
		visible = append(visible, r)
		add := func(dim, id, label string) {
			k := key{dim, id}
			if buckets[k] == nil {
				buckets[k] = &usageBucket{Id: id, Dimension: dim, Label: label}
			}
			buckets[k].add(r, a.Tools)
		}
		add("total", "total", "全部")
		add("source", a.Source, a.Source)
		add("project", a.ProjectID, cmp.Or(a.Project, "未关联项目"))
		add(a.SubjectKind, a.SubjectID, a.Subject)
		add("model", r.HarnessInstanceID+":"+r.Model, r.HarnessInstanceID+" / "+cmp.Or(r.Model, "默认模型"))
		add("node", r.NodeID, cmp.Or(r.NodeID, "未分配"))
		if strings.HasPrefix(string(r.State), "failed_") {
			add("error", cmp.Or(r.ErrorCode, string(r.State)), cmp.Or(r.ErrorCode, string(r.State)))
		}
	}
	rows := make([]openapi.UsageAuditRow, 0, len(buckets))
	for _, b := range buckets {
		rows = append(rows, b.finish())
	}
	slices.SortFunc(rows, func(a, b openapi.UsageAuditRow) int {
		return cmp.Or(cmp.Compare(a.Dimension, b.Dimension), cmp.Compare(b.CostUsd, a.CostUsd), cmp.Compare(a.Id, b.Id))
	})
	return visible, rows
}

// usageEntries intentionally omits prompts, paths, tool parameters and raw output.
func usageEntries(runs []domain.Run, audit []domain.RunAudit) []openapi.UsageEntry {
	const recentLimit = 100
	byID := make(map[string]domain.RunAudit, len(audit))
	for _, item := range audit {
		byID[item.RunID] = item
	}
	out := make([]openapi.UsageEntry, 0, min(len(runs), recentLimit))
	for _, r := range runs[:min(len(runs), recentLimit)] {
		a := byID[r.ID]
		usageKnown := domain.UsageBasisKnown(r.UsageBasis)
		costSource := r.CostSource
		if costSource == "" {
			if knownRunCost(r) {
				costSource = domain.CostSourceEstimated
			} else {
				costSource = domain.CostSourceUnknown
			}
		}
		out = append(out, openapi.UsageEntry{Id: r.ID, CostKnown: knownRunCost(r), UsageKnown: &usageKnown, CostSource: &costSource, CreatedAt: r.CreatedAt, ThreadId: a.ThreadID, MatterId: r.MatterID, Title: a.Subject, Model: r.Model, Harness: r.HarnessInstanceID, Node: r.NodeID, State: string(r.State), UsageBasis: r.UsageBasis, TokensIn: r.TokensIn, TokensOut: r.TokensOut, CacheReadTokens: r.CacheReadTokens, CacheWriteTokens: r.CacheWriteTokens, ResumeRequested: r.ResumeRequested, ColdRetry: r.ColdRetry, CostUsd: r.CostUSD, Tools: a.Tools})
	}
	return out
}
