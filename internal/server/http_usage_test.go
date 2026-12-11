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
		{ID: "r1", NodeID: "node-a", HarnessInstanceID: "agy", Model: "gemini-4-carbon-low", State: domain.RunStateSucceeded, TokensIn: 1000, TokensOut: 200, CostUSD: 0.05, CreatedAt: now.Add(-2 * time.Hour)},
		{ID: "r2", NodeID: "node-a", HarnessInstanceID: "codex", Model: "", State: domain.RunStateFailedQuota, TokensIn: 500, TokensOut: 0, CostUSD: 0.01, CreatedAt: now.Add(-26 * time.Hour)},
	}
	totals, daily, byHarness, byModel, byNode := aggregateRunUsage(runs, nodes, now, 7)
	if totals.TotalRuns != 2 || totals.SucceededRuns != 1 || totals.QuotaFailedRuns != 1 || totals.TotalTokens != 1700 {
		t.Fatalf("unexpected totals: %+v", totals)
	}
	if len(daily) != 7 {
		t.Fatalf("expected 7 daily points, got %d", len(daily))
	}
	if len(byHarness) != 2 || byHarness[0].Key != "agy" || len(byModel) != 2 || len(byNode) != 1 {
		t.Fatalf("unexpected breakdowns: h=%+v m=%+v n=%+v", byHarness, byModel, byNode)
	}
}
