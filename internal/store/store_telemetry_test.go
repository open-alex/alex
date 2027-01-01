package store

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"path/filepath"
	"slices"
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
	}, ByOwner)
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

	got, err := s.GetThreadUsageSummary(ctx, "thr_leg", "ses_leg")
	if err != nil {
		t.Fatalf("GetThreadUsageSummary legacy: %v", err)
	}
	if got.LatestInputTokens != 0 || got.ContextWindow != 0 {
		t.Fatalf("nobody recorded how full the context was: %+v", got)
	}
	if got.TotalTokens != 523860 {
		t.Fatalf("expected calibrated TotalTokens=523860, got %d", got.TotalTokens)
	}
	if got.InputTokens != 521048 || got.CachedInputTokens != 420000 || got.OutputTokens != 2812 {
		t.Fatalf("unexpected calibrated breakdown: %+v", got)
	}

	// Normal per-call Codex rows (below ContextWindow) remain uncalibrated.
	normal := []domain.UsageEvent{
		{SessionID: "ses_norm", ThreadID: "thr_norm", NodeID: "nod_1", Harness: domain.HarnessCodex, Model: "gpt-5.4", InputTokens: 12000, CachedInputTokens: 6000, OutputTokens: 200, CreatedAt: base},
		{SessionID: "ses_norm", ThreadID: "thr_norm", NodeID: "nod_1", Harness: domain.HarnessCodex, Model: "gpt-5.4", InputTokens: 18000, CachedInputTokens: 12000, OutputTokens: 300, CreatedAt: base.Add(time.Minute)},
		// Requests this large are single ones too, if they say what the window is.
		{SessionID: "ses_big", ThreadID: "thr_big", Harness: domain.HarnessCodex, InputTokens: 270000, OutputTokens: 200, ContextTokens: 270000, ContextWindow: 380000, CreatedAt: base},
		{SessionID: "ses_big", ThreadID: "thr_big", Harness: domain.HarnessCodex, InputTokens: 280000, OutputTokens: 300, ContextTokens: 280000, ContextWindow: 380000, CreatedAt: base.Add(time.Minute)},
	}
	for _, ev := range normal {
		if err := s.RecordUsage(ctx, ev); err != nil {
			t.Fatalf("RecordUsage normal: %v", err)
		}
	}
	gotNorm, err := s.GetThreadUsageSummary(ctx, "thr_norm", "ses_norm")
	if err != nil {
		t.Fatalf("GetThreadUsageSummary normal: %v", err)
	}
	if gotNorm.InputTokens != 30000 || gotNorm.OutputTokens != 500 {
		t.Fatalf("normal per-call Codex rows should not be calibrated: %+v", gotNorm)
	}
	if big, err := s.GetThreadUsageSummary(ctx, "thr_big", "ses_big"); err != nil || big.InputTokens != 550000 || big.LatestInputTokens != 280000 {
		t.Fatalf("large requests were taken for running totals: %+v %v", big, err)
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
	cc, err := s.GetThreadUsageSummary(ctx, "", "old")
	if err != nil || cc.InputTokens != 205 || cc.CacheHitRate != 90.0/205 {
		t.Fatalf("session: %+v %v", cc, err)
	}
	var raw int64
	if err := s.Reader().QueryRowContext(ctx, "SELECT SUM(input_tokens) FROM usage_events WHERE harness='cc'").Scan(&raw); err != nil || raw != 10 {
		t.Fatal("raw rows changed")
	}
}

// What each executor puts into its numbers, checked 2026-12-23:
//   - Claude: total_cost_usd is what the conversation has cost since it began, usage
//     is this turn only. Since 2.1.277 a resumed one goes on from where it was.
//     A stopped turn closes with a report like any other. A killed one has none, and
//     no later total contains its cost. A total may hold a request that the saved
//     conversation lacks: 2.1.346 stopped in the middle of an answer, or any version
//     killed before it saved. The next one then goes on from the total before that.
//     https://code.claude.com/docs/en/agent-sdk/cost-tracking
//   - Antigravity: every counter in a result is the conversation's, and input leaves
//     cache reads out. https://antigravity.google/docs/cli/headless/
//   - Codex: "last" is one request. Pi: one message.
//
// The first three cases are real conversations, recorded with Claude 2.1.354 and
// agy 1.5.30.
func TestEachTurnCountsOnce(t *testing.T) {
	type row struct {
		session              string
		harness              domain.HarnessKind
		in, read, write, out int64
		cost                 float64
	}
	cc, agy, codex := domain.HarnessCC, domain.HarnessAgy, domain.HarnessCodex
	for name, tc := range map[string]struct {
		rows                    []row
		turns, in, read, out    int64
		cost                    float64
		restarts                int64
		lastIn, lastRead, lastO int64
		lastCost                float64
	}{
		"Claude 停掉第二轮再接着聊": {
			rows: []row{
				{"a", cc, 2, 14552, 12108, 12, 0.0636984},
				{"a", cc, 4, 26660, 99, 234, 0.0742214}, // stopped
				{"a", cc, 4, 26759, 380, 157, 0.0846292},
				{"a", cc, 2, 27139, 1081, 4, 0.09555},
				{"a", cc, 8, 85526, 547, 114, 0.1177022}, // three requests
			},
			turns: 5, in: 194871, read: 180636, out: 521, cost: 0.1177022, // as its modelUsage says
			lastIn: 86081, lastRead: 85526, lastO: 114, lastCost: 0.0221522,
		},
		"Claude 第二轮被强杀再接着聊": {
			rows: []row{
				{"a", cc, 2, 14552, 12116, 4, 0.0635784},
				{"a", cc, 4, 26668, 92, 0, 0}, // its one request, there was no closing report
				{"a", cc, 4, 26760, 344, 341, 0.0774864},
				{"a", cc, 2, 27104, 1271, 7, 0.0894102},
			},
			turns: 4, in: 108919, read: 95084, out: 352, cost: 0.0894102,
			lastIn: 28377, lastRead: 27104, lastO: 7, lastCost: 0.0119238,
		},
		"Claude 停在回答中途，下一轮的累计变小": {
			rows:  []row{{"a", cc, 10, 0, 0, 1, 0.225}, {"a", cc, 10, 0, 0, 1, 0.2506}, {"a", cc, 10, 0, 0, 1, 0.25}, {"a", cc, 10, 0, 0, 1, 0.26}},
			turns: 4, in: 40, out: 4, cost: 0.2856, restarts: 1,
			lastIn: 10, lastO: 1, lastCost: 0.01,
		},
		"Antigravity 接着聊": {
			rows:  []row{{"a", agy, 31932, 0, 0, 64, 0}, {"a", agy, 36657, 28313, 0, 112, 0}},
			turns: 2, in: 64970, read: 28313, out: 112,
			lastIn: 33038, lastRead: 28313, lastO: 48,
		},
		"换执行器，两家都在": {
			rows:  []row{{"a", cc, 1000, 0, 0, 10, 0.5}, {"b", agy, 20, 0, 0, 1, 0}},
			turns: 2, in: 1020, out: 11, cost: 0.5,
			lastIn: 20, lastO: 1,
		},
		"换执行器再换回来是一条新会话": {
			rows:  []row{{"a", cc, 10, 0, 0, 1, 0.3}, {"b", codex, 10, 0, 0, 1, 0}, {"c", cc, 10, 0, 0, 1, 0.4}},
			turns: 3, in: 30, out: 3, cost: 0.7,
			lastIn: 10, lastO: 1, lastCost: 0.4,
		},
		"压缩后累计从头算": {
			rows:  []row{{"a", agy, 900, 90, 0, 40, 0}, {"a", agy, 50, 5, 0, 4, 0}, {"a", agy, 70, 25, 0, 6, 0}},
			turns: 3, in: 1085, read: 115, out: 46, restarts: 1,
			lastIn: 40, lastRead: 20, lastO: 2,
		},
		"一轮里报两次": {
			rows:  []row{{"a", cc, 10, 0, 0, 1, 0.1}, {"a", cc, 10, 0, 0, 1, 0.2}, {"a", cc, 5, 0, 0, 1, 0.21}},
			turns: 3, in: 25, out: 3, cost: 0.21,
			lastIn: 5, lastO: 1, lastCost: 0.01,
		},
		"Codex 每次请求各报各的": {
			rows:  []row{{"a", codex, 100, 60, 0, 5, 0}, {"a", codex, 160, 100, 0, 7, 0}},
			turns: 2, in: 260, read: 160, out: 12,
			lastIn: 160, lastRead: 100, lastO: 7,
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, dir := openTestStore(t)
			ctx, now := t.Context(), time.Now().UTC()
			for i, r := range tc.rows {
				if err := s.RecordUsage(ctx, domain.UsageEvent{
					ID: fmt.Sprint("u", i), SessionID: domain.SessionID(r.session), ThreadID: "thr", Harness: r.harness,
					InputTokens: r.in, CachedInputTokens: r.read, CacheWriteTokens: r.write, OutputTokens: r.out, CostUSD: r.cost,
					CreatedAt: now.Add(time.Duration(i-10) * time.Minute),
				}); err != nil {
					t.Fatal(err)
				}
			}
			from := "new"
			same := func(where string, in, read, out int64, cost float64) {
				t.Helper()
				where = from + " database, " + where
				if in != tc.in || read != tc.read || out != tc.out || math.Abs(cost-tc.cost) > 1e-9 {
					t.Errorf("%s: input %d, cached %d, output %d, $%.7f; want %d, %d, %d, $%.7f", where, in, read, out, cost, tc.in, tc.read, tc.out, tc.cost)
				}
			}
			check := func(s *Store) {
				t.Helper()
				sum, err := s.GetThreadUsageSummary(ctx, "thr", domain.SessionID(tc.rows[len(tc.rows)-1].session))
				if err != nil || sum.Turns != tc.turns {
					t.Errorf("%d turns under the conversation, want %d: %v", sum.Turns, tc.turns, err)
				}
				same("under the conversation", sum.InputTokens, sum.CachedInputTokens, sum.OutputTokens, sum.CostUSD)
				rep, err := s.GetTelemetryUsage(ctx, "7d", now)
				if err != nil {
					t.Fatal(err)
				}
				same("usage page", rep.Totals.InputTokens, rep.Totals.CachedInputTokens, rep.Totals.OutputTokens, rep.Totals.TotalCostUSD)
				if n := rep.ByHarness[0].Restarts; n != tc.restarts {
					t.Errorf("%d totals fell back, want %d", n, tc.restarts)
				}
				all, err := s.GetTelemetrySummary(ctx)
				if err != nil {
					t.Fatal(err)
				}
				same("status", all.InputTokens, all.CachedInputTokens, all.OutputTokens, all.TotalCostUSD)
				by, err := s.HarnessUsageSince(ctx, time.Time{})
				if err != nil {
					t.Fatal(err)
				}
				var in, read, out int64
				var cost float64
				for _, u := range by {
					in, read, out, cost = in+u.InputTokens, read+u.CachedTokens, out+u.OutputTokens, cost+u.CostUSD
				}
				same("models page", in, read, out, cost)
				last, err := s.TurnUsage(ctx, fmt.Sprint("u", len(tc.rows)-1))
				if err != nil || last.InputTokens != tc.lastIn || last.CachedInputTokens != tc.lastRead || last.OutputTokens != tc.lastO || math.Abs(last.CostUSD-tc.lastCost) > 1e-9 {
					t.Errorf("last turn %+v, want input %d, cached %d, output %d, $%.7f: %v", last, tc.lastIn, tc.lastRead, tc.lastO, tc.lastCost, err)
				}
			}
			check(s)
			// One that recorded these reports before it knew to compare them.
			if _, err := s.writer.ExecContext(ctx, `DROP TRIGGER usage_events_baseline;
ALTER TABLE usage_events DROP COLUMN cost_reported;
ALTER TABLE usage_events DROP COLUMN restarted;
ALTER TABLE usage_events DROP COLUMN was_input;
ALTER TABLE usage_events DROP COLUMN was_cached;
ALTER TABLE usage_events DROP COLUMN was_output;
ALTER TABLE usage_events DROP COLUMN was_cost`); err != nil {
				t.Fatal(err)
			}
			_ = s.Close()
			old, err := Open(ctx, filepath.Join(dir, "alex.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = old.Close() }()
			from = "old"
			check(old)
		})
	}
}

func TestUsageCostReports(t *testing.T) {
	ctx := t.Context()
	s, _ := openTestStore(t)
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.Local)
	// Several reports in one instruction. An interrupted request has no
	// price. An unchanged total is a reported price with a zero increment.
	for i, r := range []struct {
		total, delta float64
		reported     bool
	}{
		{0.5, 0.5, true}, {0, 0, false}, {0.7, 0.2, true}, {0.7, 0, true},
	} {
		u := domain.UsageEvent{
			ID: fmt.Sprint("u", i), SessionID: "s", ThreadID: "th", CommandID: "same",
			Harness: domain.HarnessCC, Model: "m", NodeID: "node", CostUSD: r.total,
			InputTokens: 10, CreatedAt: now.Add(time.Duration(i-5) * time.Minute),
		}
		if err := s.RecordUsage(ctx, u); err != nil {
			t.Fatal(err)
		}
		if err := s.RecordUsage(ctx, u); !Refused(err) {
			t.Fatalf("replayed event %s: %v", u.ID, err)
		}
		got, err := s.TurnUsage(ctx, u.ID)
		if err != nil || got.CostReported != r.reported || math.Abs(got.CostUSD-r.delta) > 1e-9 {
			t.Fatalf("report %s: %+v, %v", u.ID, got, err)
		}
	}
	check := func(where string, cost float64, reports, records int64) {
		t.Helper()
		if records != 4 || reports != 3 || math.Abs(cost-0.7) > 1e-9 {
			t.Errorf("%s: $%v from %d/%d reports", where, cost, reports, records)
		}
	}
	rep, err := s.GetTelemetryUsage(ctx, "24h", now)
	if err != nil {
		t.Fatal(err)
	}
	check("totals", rep.Totals.TotalCostUSD, rep.Totals.CostReports, rep.Totals.Runs)
	if len(rep.Daily) != 2 || rep.Daily[0].CostReports != 0 || rep.Daily[0].Runs != 0 {
		t.Fatalf("daily: %+v", rep.Daily)
	}
	check("today", rep.Daily[1].CostUSD, rep.Daily[1].CostReports, rep.Daily[1].Runs)
	if len(rep.ByWork) != 1 || rep.ByWork[0].Turns != 1 {
		t.Fatalf("expected one instruction: %+v", rep.ByWork)
	}
	check("work", rep.ByWork[0].CostUSD, rep.ByWork[0].CostReports, rep.ByWork[0].Runs)
	for name, rows := range map[string][]UsageBreakdownRow{"model": rep.ByModel, "node": rep.ByNode, "harness": rep.ByHarness} {
		if len(rows) != 1 || rows[0].Restarts != 0 {
			t.Fatalf("%s: %+v", name, rows)
		}
		check(name, rows[0].CostUSD, rows[0].CostReports, rows[0].Runs)
	}
	sum, err := s.GetThreadUsageSummary(ctx, "th", "s")
	if err != nil {
		t.Fatal(err)
	}
	check("session", sum.CostUSD, sum.CostReports, sum.Turns)
	status, err := s.GetTelemetrySummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	check("status", status.TotalCostUSD, status.CostReports, status.EventCount)
	models, err := s.HarnessUsageSince(ctx, time.Time{})
	if err != nil || len(models) != 1 {
		t.Fatalf("models: %+v, %v", models, err)
	}
	check("models", models[0].CostUSD, models[0].CostReports, models[0].Runs)
	from, until := now.Add(-4*time.Minute), now.Add(-2*time.Minute)
	part, err := s.SpendingBetween(ctx, from, until)
	if err != nil || part.CostRecords != 2 || part.CostReports != 1 || math.Abs(part.CostUSD-0.2) > 1e-9 {
		t.Fatalf("budget window: %+v, %v", part, err)
	}
	if usd, err := s.SpentBetween(ctx, from, until); err != nil || usd != part.CostUSD {
		t.Fatalf("old budget API: %v, %v", usd, err)
	}
	if empty, err := s.SpendingBetween(ctx, now, now.Add(time.Hour)); err != nil || empty != (CostSummary{}) {
		t.Fatalf("empty budget window: %+v, %v", empty, err)
	}
}

func TestUsageCostMigration(t *testing.T) {
	ctx := t.Context()
	s, _ := testStoreUsing(t, Open)
	path := s.Path()
	reopen := func() {
		t.Helper()
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		next, err := Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = next.Close() })
		s = next
	}
	oldWriter := func(id string, cost float64) {
		t.Helper()
		if _, err := s.writer.ExecContext(ctx, `INSERT INTO usage_events(id,session_id,thread_id,node_id,harness,model,cost_usd,created_at)
 VALUES(?,'old','th','node','cc','m',?,?)`, id, cost, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
			t.Fatal(err)
		}
	}
	oldWriter("start", 0.5)
	oldWriter("missing", 0)
	// A recent database already has the per-turn baseline, but no reporting
	// column. Its old trigger must be replaced in the same upgrade.
	if _, err := s.writer.ExecContext(ctx, `DROP TRIGGER usage_events_baseline;
ALTER TABLE usage_events DROP COLUMN cost_reported;
CREATE TRIGGER usage_events_baseline AFTER INSERT ON usage_events BEGIN SELECT RAISE(ABORT,'stale trigger'); END;`); err != nil {
		t.Fatal(err)
	}
	reopen()
	oldWriter("resume", 0.7)
	oldWriter("legacy zero", 0)
	price := func(id string, cost float64) {
		t.Helper()
		if err := s.RecordUsage(ctx, domain.UsageEvent{
			ID: id, SessionID: "old", ThreadID: "th", Harness: domain.HarnessCC,
			Model: "m", CostUSD: cost, CostReported: true,
		}); err != nil {
			t.Fatal(err)
		}
	}
	price("reset", 0)
	reopen()
	price("after reset", 0.7)
	// Even a compatible pre-reset amount (0.5) is no longer the base.
	price("lower", 0.6)
	price("lower again", 0.3)
	reopen()
	for _, want := range []struct {
		id       string
		reported bool
		delta    float64
	}{
		{"start", true, 0.5}, {"missing", false, 0}, {"resume", true, 0.2}, {"legacy zero", false, 0},
		{"reset", true, 0}, {"after reset", true, 0.7}, {"lower", true, 0.6}, {"lower again", true, 0.3},
	} {
		got, err := s.TurnUsage(ctx, want.id)
		if err != nil || got.CostReported != want.reported || math.Abs(got.CostUSD-want.delta) > 1e-9 {
			t.Errorf("%s: %+v, %v", want.id, got, err)
		}
	}
	rep, err := s.GetTelemetryUsage(ctx, "7d", time.Now())
	if err != nil || rep.Totals.Runs != 8 || rep.Totals.CostReports != 6 || math.Abs(rep.Totals.TotalCostUSD-2.3) > 1e-9 ||
		len(rep.ByHarness) != 1 || rep.ByHarness[0].Restarts != 3 {
		t.Fatalf("migrated totals: %+v, %+v, %v", rep.Totals, rep.ByHarness, err)
	}
}

// A clock that was set back changes nothing: reports follow each other as they came.
func TestReportsFollowEachOtherAsTheyCame(t *testing.T) {
	s, _ := openTestStore(t)
	now := time.Now().UTC()
	for i, minutes := range []int{0, -60, -30} {
		if err := s.RecordUsage(t.Context(), domain.UsageEvent{
			ID: fmt.Sprint("u", i), SessionID: "a", ThreadID: "thr", Harness: domain.HarnessCC, Model: "m",
			InputTokens: int64(100 * (i + 1)), CostUSD: 0.1 * float64(i+1), ContextTokens: int64(100 * (i + 1)), ContextWindow: 1000,
			CreatedAt: now.Add(time.Duration(minutes) * time.Minute),
		}); err != nil {
			t.Fatal(err)
		}
	}
	sum, err := s.GetThreadUsageSummary(t.Context(), "thr", "a")
	if err != nil || math.Abs(sum.CostUSD-0.3) > 1e-9 || sum.LatestInputTokens != 300 {
		t.Errorf("%+v %v, want $0.30 and a context of 300", sum, err)
	}
	rep, err := s.GetTelemetryUsage(t.Context(), "24h", now)
	if err != nil || math.Abs(rep.Totals.TotalCostUSD-0.3) > 1e-9 || rep.ByHarness[0].Restarts != 0 || rep.Totals.First.Input != 100 {
		t.Errorf("%+v %+v %v", rep.Totals, rep.ByHarness, err)
	}
}

// A period that begins in the middle of a conversation holds what was used in it,
// not all the conversation had used before.
func TestPeriodStartsInTheMiddleOfAConversation(t *testing.T) {
	s, _ := openTestStore(t)
	now := time.Now().UTC()
	for i, e := range []domain.UsageEvent{
		{Harness: domain.HarnessCC, SessionID: "a", InputTokens: 10, CostUSD: 5, CreatedAt: now.Add(-8 * 24 * time.Hour)},
		{Harness: domain.HarnessCC, SessionID: "a", InputTokens: 10, CostUSD: 5.2, CreatedAt: now.Add(-time.Hour)},
		{Harness: domain.HarnessAgy, SessionID: "b", InputTokens: 9000, CreatedAt: now.Add(-8 * 24 * time.Hour)},
		{Harness: domain.HarnessAgy, SessionID: "b", InputTokens: 9100, CachedInputTokens: 8000, CreatedAt: now.Add(-time.Hour)},
	} {
		e.ID = fmt.Sprint("u", i)
		if err := s.RecordUsage(t.Context(), e); err != nil {
			t.Fatal(err)
		}
	}
	rep, err := s.GetTelemetryUsage(t.Context(), "7d", now)
	if err != nil || math.Abs(rep.Totals.TotalCostUSD-0.2) > 1e-9 || rep.Totals.InputTokens != 10+8100 || rep.Totals.CachedInputTokens != 8000 {
		t.Fatalf("%+v %v", rep.Totals, err)
	}
}

// How full the context is comes from the executor, or is not known. A turn's
// tokens say nothing about it: twelve requests of 60K are 720K, not a full window.
func TestContextIsWhatTheExecutorReported(t *testing.T) {
	s, _ := openTestStore(t)
	at := time.Now().UTC().Add(-time.Hour)
	tell := func(e domain.UsageEvent) SessionUsageSummary {
		t.Helper()
		at = at.Add(time.Minute)
		e.ThreadID, e.CreatedAt = "thr", at
		if err := s.RecordUsage(t.Context(), e); err != nil {
			t.Fatal(err)
		}
		sum, err := s.GetThreadUsageSummary(t.Context(), "thr", e.SessionID)
		if err != nil {
			t.Fatal(err)
		}
		return sum
	}
	want := func(got SessionUsageSummary, used, window int64) {
		t.Helper()
		ratio := 0.0
		if window > 0 {
			ratio = float64(used) / float64(window)
		}
		if got.LatestInputTokens != used || got.ContextWindow != window || got.ContextRatio != ratio {
			t.Fatalf("%d of %d (%.2f), want %d of %d", got.LatestInputTokens, got.ContextWindow, got.ContextRatio, used, window)
		}
	}
	claude := domain.UsageEvent{SessionID: "a", Harness: domain.HarnessCC, Model: "claude-opus-5", InputTokens: 720_000}
	want(tell(claude), 0, 0)
	claude.ContextTokens, claude.ContextWindow = 61_000, 1_000_000
	want(tell(claude), 61_000, 1_000_000)
	// A killed turn has no closing report, and only that one names the window.
	claude.ContextTokens, claude.ContextWindow = 64_000, 0
	want(tell(claude), 64_000, 1_000_000)
	claude.Model = "claude-haiku-5"
	want(tell(claude), 0, 0)
	want(tell(domain.UsageEvent{SessionID: "b", Harness: domain.HarnessAgy, InputTokens: 9000}), 0, 0)
	codex := domain.UsageEvent{SessionID: "c", Harness: domain.HarnessCodex, InputTokens: 9000, ContextTokens: 9000, ContextWindow: 272_000}
	want(tell(codex), 9000, 272_000)
	codex.ContextTokens, codex.ContextWindow = 0, 0 // a helper's
	want(tell(codex), 9000, 272_000)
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

func TestBadPriceCannotReduceSpending(t *testing.T) {
	s, _ := openTestStore(t)
	ctx := t.Context()
	for i, price := range []float64{0.5, -0.1, math.NaN(), math.Inf(1)} {
		if err := s.RecordUsage(ctx, domain.UsageEvent{ID: fmt.Sprint(i), Harness: domain.HarnessPi, CostReported: true, CostUSD: price}); err != nil {
			t.Fatal(err)
		}
	}
	// The numeric ledger of a previous program may already contain a negative
	// amount. Preserve that raw value, but never use it as a refund.
	execFixture(t, ctx, s.writer, `INSERT INTO usage_events(id,session_id,thread_id,node_id,harness,model,cost_usd,created_at) VALUES('legacy-negative','old','th','node','pi','m',-0.2,?)`, time.Now().UTC().Format(time.RFC3339Nano))
	sum, err := s.GetTelemetrySummary(ctx)
	if err != nil || sum.TotalCostUSD != 0.5 || sum.EventCount != 5 || sum.CostReports != 1 {
		t.Fatalf("got %+v %v", sum, err)
	}
}

// The sidebar shows the sums of the usage page, without its details.
func TestUsageByExecutorAddsUpToTheReport(t *testing.T) {
	s, _ := openTestStore(t)
	now := time.Date(2026, 12, 24, 4, 0, 0, 0, time.UTC)
	for i, u := range []domain.UsageEvent{
		{SessionID: "old", Harness: "codex", InputTokens: 7_000, OutputTokens: 7, CreatedAt: now.Add(-25 * time.Hour)},
		{SessionID: "a", Harness: "codex", InputTokens: 900, CachedInputTokens: 400, OutputTokens: 30, CreatedAt: now.Add(-23 * time.Hour)},
		{SessionID: "b", Harness: "cc", CostScope: "b", InputTokens: 10, CachedInputTokens: 500, OutputTokens: 40, CostUSD: 0.25, CreatedAt: now.Add(-2 * time.Hour)},
		{SessionID: "b", Harness: "cc", CostScope: "b", InputTokens: 20, CachedInputTokens: 800, OutputTokens: 60, CostUSD: 0.5, CreatedAt: now.Add(-time.Hour)},
		{SessionID: "c", InputTokens: 5, OutputTokens: 1, CreatedAt: now.Add(-time.Minute)},
	} {
		u.ID = fmt.Sprint("usg_", i)
		if err := s.RecordUsage(t.Context(), u); err != nil {
			t.Fatal(err)
		}
	}
	rep, err := s.GetTelemetryUsage(t.Context(), "24h", now)
	if err != nil {
		t.Fatal(err)
	}
	used, err := s.HarnessUsageSince(t.Context(), now.Add(-24*time.Hour))
	if err != nil || len(used) != 3 || len(rep.ByHarness) != 3 {
		t.Fatal(used, rep.ByHarness, err)
	}
	for _, u := range used {
		k := slices.IndexFunc(rep.ByHarness, func(r UsageBreakdownRow) bool { return r.Key == cmp.Or(string(u.Harness), "unknown") })
		if k < 0 {
			t.Fatalf("no %q", u.Harness)
		}
		r := rep.ByHarness[k]
		if got := (domain.HarnessUsage{Harness: u.Harness, Runs: r.Runs, InputTokens: r.InputTokens, CachedTokens: r.CachedTokens, OutputTokens: r.OutputTokens, CostUSD: r.CostUSD, CostReports: r.CostReports}); got != u {
			t.Errorf("%+v, and the report says %+v", u, got)
		}
	}
}
