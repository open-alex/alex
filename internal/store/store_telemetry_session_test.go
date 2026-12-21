package store

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

func TestGetThreadUsageSummaryMultiTurnAndWindows(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	base := time.Date(2026, 12, 20, 1, 0, 0, 0, time.UTC)

	// Empty session returns zeroed totals with inferred context window.
	empty, err := s.GetThreadUsageSummary(ctx, "thr_empty", "ses_empty", "gemini-2.5-pro")
	if err != nil {
		t.Fatalf("empty GetThreadUsageSummary: %v", err)
	}
	if empty.Turns != 0 || empty.TotalTokens != 0 || empty.ContextWindow != 1_000_000 || empty.ContextRatio != 0 || empty.CacheHitRate != 0 {
		t.Fatalf("unexpected empty summary: %+v", empty)
	}

	// Both empty IDs return immediately without querying.
	blank, err := s.GetThreadUsageSummary(ctx, "", "", "gpt-5.4")
	if err != nil {
		t.Fatalf("blank GetThreadUsageSummary: %v", err)
	}
	if blank.Turns != 0 || blank.ContextWindow != 256_000 {
		t.Fatalf("unexpected blank summary: %+v", blank)
	}

	events := []domain.UsageEvent{
		{
			SessionID:         "ses_a",
			ThreadID:          "thr_a",
			NodeID:            "nod_1",
			Harness:           domain.HarnessCodex,
			Model:             "gpt-5.4",
			InputTokens:       20_000,
			CachedInputTokens: 10_000,
			OutputTokens:      4_000,
			CostUSD:           0.15,
			CreatedAt:         base,
		},
		{
			SessionID:         "ses_a",
			ThreadID:          "thr_a",
			NodeID:            "nod_1",
			Harness:           domain.HarnessCodex,
			Model:             "gpt-5.4",
			InputTokens:       64_000,
			CachedInputTokens: 53_000,
			OutputTokens:      8_000,
			CostUSD:           0.35,
			CreatedAt:         base.Add(5 * time.Minute),
		},
		{
			// Different session in same thread; included only on thread fallback.
			SessionID:         "ses_b",
			ThreadID:          "thr_a",
			NodeID:            "nod_1",
			Harness:           domain.HarnessCC,
			Model:             "claude-sonnet-4",
			InputTokens:       300_000,
			CachedInputTokens: 350_000, // Claude reads are independent of fresh input
			OutputTokens:      1_000,
			CostUSD:           0.50,
			CreatedAt:         base.Add(10 * time.Minute),
		},
	}
	for _, ev := range events {
		if err := s.RecordUsage(ctx, ev); err != nil {
			t.Fatalf("RecordUsage: %v", err)
		}
	}

	got, err := s.GetThreadUsageSummary(ctx, "thr_a", "ses_a", "gpt-5.4")
	if err != nil {
		t.Fatalf("GetThreadUsageSummary ses_a: %v", err)
	}
	if got.Turns != 2 || got.InputTokens != 84_000 || got.CachedInputTokens != 63_000 || got.OutputTokens != 12_000 || got.TotalTokens != 96_000 {
		t.Fatalf("unexpected cumulative totals: %+v", got)
	}
	if got.LatestInputTokens != 64_000 || got.ContextWindow != 256_000 {
		t.Fatalf("unexpected latest context fields: %+v", got)
	}
	if math.Abs(got.ContextRatio-0.25) > 1e-9 {
		t.Fatalf("expected context_ratio=0.25, got %v", got.ContextRatio)
	}
	if math.Abs(got.CacheHitRate-0.75) > 1e-9 {
		t.Fatalf("expected cache_hit_rate=0.75, got %v", got.CacheHitRate)
	}
	if math.Abs(got.CostUSD-0.50) > 1e-9 {
		t.Fatalf("expected cost_usd=0.50, got %v", got.CostUSD)
	}

	// Thread fallback + ratio/cache clamping + claude window.
	fb, err := s.GetThreadUsageSummary(ctx, "thr_a", "", "claude-sonnet-4")
	if err != nil {
		t.Fatalf("GetThreadUsageSummary fallback: %v", err)
	}
	if fb.Turns != 3 || fb.LatestInputTokens != 650_000 || fb.ContextWindow != 200_000 {
		t.Fatalf("unexpected fallback summary: %+v", fb)
	}
	if fb.ContextRatio != 1 {
		t.Fatalf("expected clamped context_ratio=1, got %v", fb.ContextRatio)
	}
	if math.Abs(fb.CacheHitRate-413000.0/734000.0) > 1e-9 {
		t.Fatalf("expected read tokens / inclusive input, got %v", fb.CacheHitRate)
	}

	// Verify remaining window inference branches.
	for model, want := range map[string]int64{
		"gemini-2.5-flash": 1_000_000,
		"gpt-6-preview":    256_000,
		"o3-mini":          256_000,
		"codex-mini":       256_000,
		"claude-opus-4":    200_000,
		"unknown-model":    200_000,
		"":                 200_000,
	} {
		if win := inferContextWindow(model); win != want {
			t.Errorf("inferContextWindow(%q) = %d, want %d", model, win, want)
		}
	}
}

func TestGetTelemetryUsageHourlyTokensBuckets(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	now := time.Date(2026, 12, 20, 2, 0, 0, 0, time.UTC)

	// Empty store still returns exactly 5 zero buckets.
	empty, err := s.GetTelemetryUsage(ctx, "24h", now)
	if err != nil {
		t.Fatalf("empty GetTelemetryUsage: %v", err)
	}
	if len(empty.HourlyTokens) != 5 {
		t.Fatalf("expected 5 hourly buckets, got %d", len(empty.HourlyTokens))
	}

	// Place one event per bucket across [now-24h, now].
	since := now.Add(-24 * time.Hour)
	step := (24 * time.Hour) / 5
	samples := []struct {
		offset time.Duration
		inTok  int64
		outTok int64
	}{
		{0, 100, 10},                  // bucket 0 (exact since edge)
		{step + time.Minute, 200, 20}, // bucket 1
		{2*step + time.Minute, 300, 30},
		{3*step + time.Minute, 400, 40},
		{24 * time.Hour, 500, 50}, // bucket 4 (exact now edge)
	}
	for _, sp := range samples {
		if err := s.RecordUsage(ctx, domain.UsageEvent{
			SessionID:    "ses_h",
			ThreadID:     "thr_h",
			NodeID:       "nod_1",
			Harness:      domain.HarnessCodex,
			Model:        "gpt-5.4",
			InputTokens:  sp.inTok,
			OutputTokens: sp.outTok,
			CreatedAt:    since.Add(sp.offset),
		}); err != nil {
			t.Fatalf("RecordUsage: %v", err)
		}
	}

	rep, err := s.GetTelemetryUsage(ctx, "24h", now)
	if err != nil {
		t.Fatalf("GetTelemetryUsage: %v", err)
	}
	want := []int64{110, 220, 330, 440, 550}
	if len(rep.HourlyTokens) != len(want) {
		t.Fatalf("expected %d hourly buckets, got %d (%v)", len(want), len(rep.HourlyTokens), rep.HourlyTokens)
	}
	for i := range want {
		if rep.HourlyTokens[i] != want[i] {
			t.Fatalf("HourlyTokens[%d] = %d, want %d (full=%v)", i, rep.HourlyTokens[i], want[i], rep.HourlyTokens)
		}
	}
}
