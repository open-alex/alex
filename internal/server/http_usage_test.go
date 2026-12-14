package server

import (
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

func TestAggregateRunUsageAndSubscriptions(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 11, 18, 0, 0, 0, time.UTC)
	nodes := []domain.Node{
		{
			ID:               "node-a",
			Name:             "Workstation",
			State:            domain.NodeStateOnline,
			HarnessInstances: []string{"agy", "codex", "mock"},
			HarnessDescriptors: []domain.HarnessDescriptor{
				{ID: "agy", Kind: "agy"},
				{ID: "codex", Kind: "codex"},
			},
		},
	}
	cd := now.Add(2 * time.Hour)
	health := []domain.HarnessHealth{
		{NodeID: "node-a", HarnessInstanceID: "agy", State: domain.CircuitStateQuotaExhausted, CooldownUntil: &cd},
	}
	live := map[string][]domain.HarnessQuotaSnapshot{
		"node-a": {
			{
				HarnessInstanceID: "agy",
				Kind:              "agy",
				Status:            "ok",
				FetchedAt:         now,
				Groups: []domain.QuotaGroup{
					{
						Name: "Gemini Models",
						Buckets: []domain.QuotaBucket{
							{ID: "gemini-weekly", Name: "Weekly", Window: "weekly", RemainingFraction: 0.49, UsedPercent: 51},
						},
					},
				},
			},
		},
	}
	subs := buildNodeSubscriptionQuotas(nodes, nil, health, live)
	if len(subs) != 2 {
		t.Fatalf("expected 2 non-mock subscriptions, got %d: %+v", len(subs), subs)
	}
	if subs[0].Kind != "agy" || subs[0].Status != "ok" || subs[0].HealthState != string(domain.CircuitStateQuotaExhausted) {
		t.Fatalf("unexpected agy subscription: %+v", subs[0])
	}

	runs := []domain.Run{
		{ID: "r1", NodeID: "node-a", HarnessInstanceID: "agy", Model: "gemini-4-carbon-low", State: domain.RunStateSucceeded, UsageBasis: "agy-cumulative-initial", CostSource: domain.CostSourceEstimated, TokensIn: 1000, TokensOut: 200, CostUSD: 0.05, CreatedAt: now.Add(-2 * time.Hour)},
		{ID: "r2", NodeID: "node-a", HarnessInstanceID: "codex", Model: "", State: domain.RunStateFailedQuota, UsageBasis: "codex-cumulative-initial", CostSource: domain.CostSourceEstimated, TokensIn: 500, TokensOut: 0, CostUSD: 0.01, CreatedAt: now.Add(-26 * time.Hour)},
	}
	totals, daily, byHarness, byModel, byNode := aggregateRunUsage(runs, nodes, now, 7)
	if totals.TotalRuns != 2 || totals.SucceededRuns != 1 || totals.QuotaFailedRuns != 1 || totals.TotalTokens != 1700 || totals.UncertainRuns != 0 {
		t.Fatalf("unexpected totals: %+v", totals)
	}
	if len(daily) != 7 {
		t.Fatalf("expected 7 daily points, got %d", len(daily))
	}
	if len(byHarness) != 2 || byHarness[0].Key != "agy" || len(byModel) != 2 || len(byNode) != 1 {
		t.Fatalf("unexpected breakdowns: h=%+v m=%+v n=%+v", byHarness, byModel, byNode)
	}
}

func TestCacheWeightedCoverage(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC()
	rows := []domain.Run{
		{UsageBasis: "prompt", TokensIn: 100, CacheReadTokens: new(int64(90)), CacheWriteTokens: new(int64(5)), CreatedAt: now},
		{UsageBasis: "prompt", TokensIn: 900, CacheReadTokens: new(int64(0)), CreatedAt: now},
		{TokensIn: 4000, CreatedAt: now}, // uncertain usage basis must be excluded from totals and counted only in UncertainRuns.
	}
	totals, daily, h, m, n := aggregateRunUsage(rows, nil, now, 1)
	if totals.TokensIn != 1000 || totals.UncertainRuns != 1 || totals.CacheSampleInput != 1000 || totals.CacheReadTokens != 90 || totals.CacheReadSamples != 2 || totals.CacheWriteTokens != 5 || totals.CacheWriteSamples != 1 || daily[0].CacheReadTokens != 90 || daily[0].UncertainRuns != 1 || h[0].CacheSampleInput != 1000 || m[0].CacheReadSamples != 2 || n[0].CacheWriteTokens != 5 {
		t.Fatal(totals, daily, h, m, n)
	}
}

func TestUsageAuditIgnoresMissingOwnerAndUnknownUsage(t *testing.T) {
	t.Parallel()
	now := time.Now()
	end := now.Add(2 * time.Second)
	runs := []domain.Run{
		{ID: "one", TokensIn: 100, TokensOut: 20, CacheReadTokens: new(int64(30)), UsageBasis: "prompt", State: domain.RunStateSucceeded, StartedAt: &now, FinishedAt: &end, CostUSD: 0.5, ResumeRequested: new(true)},
		{ID: "two", TokensIn: 400, CostUSD: 2, State: domain.RunStateFailedQuota, ColdRetry: true},
		{ID: "other", TokensIn: 10000, CostUSD: 10, State: domain.RunStateRunning},
	}
	var a []domain.RunAudit
	for _, id := range []string{"one", "two"} {
		a = append(a, domain.RunAudit{RunID: id, Project: "demo", ProjectID: "p", Subject: "test", SubjectID: "m", SubjectKind: "matter", Source: "web", Tools: 2})
	}
	visible, rows := usageAudit(runs, a)
	if len(visible) != 2 {
		t.Fatal(len(visible))
	}
	found := false
	for _, r := range rows {
		if r.Dimension == "total" {
			found = true
			if r.TokensIn != 100 || r.Tools != 4 || r.CacheSampleInput != 100 || r.EstimatedUsd != 0.5 || r.CostUsd != 0.5 || r.P85Ms != 2000 || r.QuotaFailures != 1 || r.UncertainRuns != 1 || r.CostMissing != 1 || r.ResumeRequests != 1 || r.ColdRetries != 1 {
				t.Fatal(r)
			}
		}
	}
	if !found {
		t.Fatal("missing totals")
	}
}

func TestRollingWindowDoesNotLoseYesterday(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 13, 2, 0, 0, 0, time.UTC)
	totals, daily, _, _, _ := aggregateRunUsage([]domain.Run{
		{UsageBasis: "prompt", CreatedAt: now.Add(-4 * time.Hour), TokensIn: 27},
		{UsageBasis: "prompt", CreatedAt: now, TokensIn: 3},
	}, nil, now, 1)
	if len(daily) != 2 || daily[0].TokensIn != 27 || daily[1].TokensIn != 3 || totals.TokensIn != 30 {
		t.Fatal(daily)
	}
}
