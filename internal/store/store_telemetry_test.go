package store

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

func TestGetTelemetryUsageRangesAndBreakdowns(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)

	nodeA := domain.Node{
		ID:     "nod_alpha",
		Name:   "Alpha MBP",
		Status: domain.NodeOnline,
	}
	if err := s.UpsertNode(ctx, nodeA); err != nil {
		t.Fatalf("UpsertNode A: %v", err)
	}
	nodeB := domain.Node{
		ID:     "nod_beta",
		Name:   "Beta Mini",
		Status: domain.NodeOnline,
	}
	if err := s.UpsertNode(ctx, nodeB); err != nil {
		t.Fatalf("UpsertNode B: %v", err)
	}

	// Create minimal chat/thread/sessions for succeeded & failed counts.
	chat, err := s.UpsertChat(ctx, domain.Chat{
		Channel:        "web",
		ExternalChatID: "c1",
		AgentID:        "agt_1",
		PersonaID:      "per_1",
	})
	if err != nil {
		t.Fatalf("UpsertChat: %v", err)
	}
	th, err := s.CreateThread(ctx, domain.Thread{
		ChatID:       chat.ID,
		AgentID:      "agt_1",
		PersonaID:    "per_1",
		TargetNodeID: nodeA.ID,
		Title:        "Telemetry thread",
		Status:       "open",
		SlotState:    domain.SlotIdle,
	})
	if err != nil {
		t.Fatalf("CreateThread: %v", err)
	}
	sessOK, err := s.CreateSession(ctx, domain.Session{
		ThreadID: th.ID,
		NodeID:   nodeA.ID,
		Harness:  domain.HarnessCodex,
		Status:   domain.SessionCompleted,
	})
	if err != nil {
		t.Fatalf("CreateSession ok: %v", err)
	}
	sessFail, err := s.CreateSession(ctx, domain.Session{
		ThreadID: th.ID,
		NodeID:   nodeB.ID,
		Harness:  domain.HarnessCC,
		Status:   domain.SessionFailed,
	})
	if err != nil {
		t.Fatalf("CreateSession fail: %v", err)
	}
	// Pin session updated_at into the query window.
	for _, sid := range []domain.SessionID{sessOK.ID, sessFail.ID} {
		if _, err := s.writer.ExecContext(ctx, `UPDATE sessions SET updated_at=? WHERE id=?`, now.Add(-2*time.Hour).Format(time.RFC3339Nano), string(sid)); err != nil {
			t.Fatalf("update session timestamp: %v", err)
		}
	}

	events := []domain.UsageEvent{
		{
			SessionID:         sessOK.ID,
			ThreadID:          th.ID,
			NodeID:            nodeA.ID,
			Harness:           domain.HarnessCodex,
			Model:             "gpt-5.4",
			InputTokens:       1000,
			CachedInputTokens: 400,
			CacheWriteTokens:  100,
			OutputTokens:      250,
			CostUSD:           0.12,
			PrefixReused:      true,
			CreatedAt:         now.Add(-3 * time.Hour),
		},
		{
			SessionID:         sessFail.ID,
			ThreadID:          th.ID,
			NodeID:            nodeB.ID,
			Harness:           domain.HarnessCC,
			Model:             "claude-sonnet-4",
			InputTokens:       2000,
			CachedInputTokens: 0,
			CacheWriteTokens:  500,
			OutputTokens:      500,
			CostUSD:           0.38,
			PrefixReused:      false,
			CreatedAt:         now.Add(-48 * time.Hour),
		},
		{
			SessionID:         sessOK.ID,
			ThreadID:          th.ID,
			NodeID:            nodeA.ID,
			Harness:           "",
			Model:             "",
			InputTokens:       100,
			CachedInputTokens: 0,
			OutputTokens:      50,
			CostUSD:           0.01,
			PrefixReused:      true,
			CreatedAt:         now.Add(-15 * 24 * time.Hour),
		},
	}
	for _, ev := range events {
		if err := s.RecordUsage(ctx, ev); err != nil {
			t.Fatalf("RecordUsage: %v", err)
		}
	}

	// 24h range: only first event.
	r24, err := s.GetTelemetryUsage(ctx, "24h", now)
	if err != nil {
		t.Fatalf("GetTelemetryUsage(24h): %v", err)
	}
	if r24.Range != "24h" || len(r24.Daily) != 2 {
		t.Fatalf("unexpected 24h range/daily: range=%q len=%d", r24.Range, len(r24.Daily))
	}
	if r24.Totals.Runs != 1 || r24.Totals.SucceededRuns != 1 || r24.Totals.FailedRuns != 1 {
		t.Fatalf("unexpected 24h totals: %+v", r24.Totals)
	}

	// 7d range: first 2 events.
	r7, err := s.GetTelemetryUsage(ctx, "7d", now)
	if err != nil {
		t.Fatalf("GetTelemetryUsage(7d): %v", err)
	}
	if len(r7.Daily) != 7 {
		t.Fatalf("expected 7 contiguous daily buckets, got %d", len(r7.Daily))
	}
	if r7.Totals.Runs != 2 || r7.Totals.InputTokens != 3500 || r7.Totals.OutputTokens != 750 || r7.Totals.CachedInputTokens != 400 || r7.Totals.CacheWriteTokens != 600 {
		t.Fatalf("unexpected 7d totals: %+v", r7.Totals)
	}
	if math.Abs(r7.Totals.TotalCostUSD-0.50) > 1e-6 {
		t.Fatalf("unexpected 7d cost: %f", r7.Totals.TotalCostUSD)
	}
	if math.Abs(r7.Totals.PrefixReuseRate-0.5) > 1e-6 {
		t.Fatalf("unexpected 7d prefix reuse rate: %f", r7.Totals.PrefixReuseRate)
	}
	if len(r7.ByHarness) != 2 || r7.ByHarness[0].Key != string(domain.HarnessCC) || r7.ByHarness[1].Key != string(domain.HarnessCodex) {
		t.Fatalf("unexpected 7d by_harness sort/content: %+v", r7.ByHarness)
	}
	if len(r7.ByModel) != 2 || r7.ByModel[0].Key != "claude-sonnet-4" {
		t.Fatalf("unexpected 7d by_model: %+v", r7.ByModel)
	}
	if len(r7.ByNode) != 2 || r7.ByNode[0].Label != "Beta Mini" || r7.ByNode[1].Label != "Alpha MBP" {
		t.Fatalf("unexpected 7d by_node labels/sort: %+v", r7.ByNode)
	}

	// 30d range: all 3 events including empty harness -> "unknown".
	r30, err := s.GetTelemetryUsage(ctx, "30d", now)
	if err != nil {
		t.Fatalf("GetTelemetryUsage(30d): %v", err)
	}
	if len(r30.Daily) != 30 || r30.Totals.Runs != 3 {
		t.Fatalf("unexpected 30d len=%d runs=%d", len(r30.Daily), r30.Totals.Runs)
	}
	var sawUnknownBucket bool
	for _, d := range r30.Daily {
		if d.ByHarness["unknown"] == 150 {
			sawUnknownBucket = true
		}
		if _, hasEmpty := d.ByHarness[""]; hasEmpty {
			t.Fatalf("empty harness key leaked into daily bucket %+v", d)
		}
	}
	if !sawUnknownBucket {
		t.Fatalf("expected empty harness to be bucketed under 'unknown' in daily points")
	}

	// 90d range: sanity check contiguous length.
	r90, err := s.GetTelemetryUsage(ctx, "90d", now)
	if err != nil {
		t.Fatalf("GetTelemetryUsage(90d): %v", err)
	}
	if r90.Range != "90d" || len(r90.Daily) != 90 || r90.Totals.Runs != 3 {
		t.Fatalf("unexpected 90d report: range=%q daily=%d runs=%d", r90.Range, len(r90.Daily), r90.Totals.Runs)
	}
}

func TestGetThreadUsageSummaryLegacyCodexCalibration(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	base := time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC)

	// Legacy cumulative Codex snapshots (333891 -> 489468 -> 521048, out=2812).
	legacy := []domain.UsageEvent{
		{SessionID: "ses_leg", ThreadID: "thr_leg", NodeID: "nod_1", Harness: domain.HarnessCodex, Model: "gpt-5.4", InputTokens: 333891, CachedInputTokens: 200000, OutputTokens: 1200, CreatedAt: base},
		{SessionID: "ses_leg", ThreadID: "thr_leg", NodeID: "nod_1", Harness: domain.HarnessCodex, Model: "gpt-5.4", InputTokens: 489468, CachedInputTokens: 380000, OutputTokens: 2100, CreatedAt: base.Add(time.Minute)},
		{SessionID: "ses_leg", ThreadID: "thr_leg", NodeID: "nod_1", Harness: domain.HarnessCodex, Model: "gpt-5.4", InputTokens: 521048, CachedInputTokens: 420000, OutputTokens: 2812, CreatedAt: base.Add(2 * time.Minute)},
	}
	for _, ev := range legacy {
		if err := s.RecordUsage(ctx, ev); err != nil {
			t.Fatalf("RecordUsage legacy: %v", err)
		}
	}

	got, err := s.GetThreadUsageSummary(ctx, "thr_leg", "ses_leg", "gpt-5.4")
	if err != nil {
		t.Fatalf("GetThreadUsageSummary legacy: %v", err)
	}
	if got.LatestInputTokens != 31580 {
		t.Fatalf("expected calibrated LatestInputTokens=31580, got %d", got.LatestInputTokens)
	}
	if got.TotalTokens != 523860 {
		t.Fatalf("expected calibrated TotalTokens=523860, got %d", got.TotalTokens)
	}
	if math.Abs(got.ContextRatio-(31580.0/256000.0)) > 1e-6 {
		t.Fatalf("expected calibrated ContextRatio≈0.12336, got %f", got.ContextRatio)
	}
	if got.InputTokens != 521048 || got.CachedInputTokens != 420000 || got.OutputTokens != 2812 {
		t.Fatalf("unexpected calibrated breakdown: %+v", got)
	}

	// Normal per-call Codex rows (below ContextWindow) remain uncalibrated.
	normal := []domain.UsageEvent{
		{SessionID: "ses_norm", ThreadID: "thr_norm", NodeID: "nod_1", Harness: domain.HarnessCodex, Model: "gpt-5.4", InputTokens: 12000, CachedInputTokens: 6000, OutputTokens: 200, CreatedAt: base},
		{SessionID: "ses_norm", ThreadID: "thr_norm", NodeID: "nod_1", Harness: domain.HarnessCodex, Model: "gpt-5.4", InputTokens: 18000, CachedInputTokens: 12000, OutputTokens: 300, CreatedAt: base.Add(time.Minute)},
	}
	for _, ev := range normal {
		if err := s.RecordUsage(ctx, ev); err != nil {
			t.Fatalf("RecordUsage normal: %v", err)
		}
	}
	gotNorm, err := s.GetThreadUsageSummary(ctx, "thr_norm", "ses_norm", "gpt-5.4")
	if err != nil {
		t.Fatalf("GetThreadUsageSummary normal: %v", err)
	}
	if gotNorm.InputTokens != 30000 || gotNorm.OutputTokens != 500 || gotNorm.LatestInputTokens != 18000 {
		t.Fatalf("normal per-call Codex rows should not be calibrated: %+v", gotNorm)
	}
}

func TestCacheCountersAcrossAdaptersAndRange(t *testing.T) {
	s, _ := openTestStore(t)
	ctx := t.Context()
	now := time.Now().UTC()
	for _, e := range []domain.UsageEvent{
		{SessionID: "old", Harness: domain.HarnessCC, InputTokens: 5, CacheWriteTokens: 100, CreatedAt: now.Add(-36 * time.Hour)},
		{SessionID: "old", Harness: domain.HarnessCC, InputTokens: 5, CacheWriteTokens: 5, CachedInputTokens: 90, PrefixReused: true, CreatedAt: now.Add(-time.Hour)},
		{SessionID: "new", Harness: domain.HarnessCodex, InputTokens: 900, CachedInputTokens: 10, PrefixReused: true, CreatedAt: now.Add(-time.Minute)},
	} {
		if err := s.RecordUsage(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	rep, err := s.GetTelemetryUsage(ctx, "24h", now)
	if err != nil {
		t.Fatal(err)
	}
	total := rep.Totals
	if total.CacheHitRate != 0.1 || total.PrefixReuseRate != 1 || total.InputTokens != 1000 || total.First.Input != 900 || total.Subsequent.Read != 90 || total.Subsequent.Input != 100 {
		t.Fatalf("wrong denominator or range: %+v", total)
	}
	global, err := s.GetTelemetrySummary(ctx)
	if err != nil || global.InputTokens != 1105 {
		t.Fatalf("global: %+v %v", global, err)
	}
	cc, err := s.GetThreadUsageSummary(ctx, "", "old", "claude")
	if err != nil || cc.InputTokens != 205 || cc.LatestInputTokens != 100 || cc.CacheHitRate != 90.0/205 {
		t.Fatalf("session: %+v %v", cc, err)
	}
	var raw int64
	if err := s.Reader().QueryRowContext(ctx, "SELECT SUM(input_tokens) FROM usage_events WHERE harness='cc'").Scan(&raw); err != nil || raw != 10 {
		t.Fatal("raw rows changed")
	}
}

// Before eight in the morning in Beijing it is still yesterday in Greenwich.
// The budget goes by the owner's day, and so does what was used.
func TestUsageIsCountedByTheOwnersDay(t *testing.T) {
	was := time.Local
	time.Local = time.FixedZone("CST", 8*3600)
	defer func() { time.Local = was }()
	s, _ := openTestStore(t)
	now := time.Date(2026, 12, 23, 20, 30, 0, 0, time.UTC) // 04:30 on the 24th
	if err := s.RecordUsage(t.Context(), domain.UsageEvent{SessionID: "ses_a", Harness: domain.HarnessCC, InputTokens: 10, CreatedAt: now.Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	rep, err := s.GetTelemetryUsage(t.Context(), "7d", now)
	if err != nil {
		t.Fatal(err)
	}
	if last := rep.Daily[len(rep.Daily)-1]; len(rep.Daily) != 7 || last.Day != "2026-12-24" || last.Runs != 1 {
		t.Fatalf("%+v", rep.Daily)
	}
}

// What agy read from its cache comes on top of the input it reports: a real turn
// of 1.6.3 had 2,332 and 20,512. Without it the share came to 112.8 %.
func TestAgyReportsItsCacheBesideItsInput(t *testing.T) {
	s, _ := openTestStore(t)
	now := time.Now().UTC()
	if err := s.RecordUsage(t.Context(), domain.UsageEvent{SessionID: "ses_a", Harness: domain.HarnessAgy, InputTokens: 2332, CachedInputTokens: 20512, OutputTokens: 40, CreatedAt: now.Add(-time.Minute)}); err != nil {
		t.Fatal(err)
	}
	rep, err := s.GetTelemetryUsage(t.Context(), "7d", now)
	if err != nil {
		t.Fatal(err)
	}
	if row := rep.ByHarness[0]; row.InputTokens != 22844 || row.CachedTokens != 20512 {
		t.Fatalf("%+v", row)
	}
}
