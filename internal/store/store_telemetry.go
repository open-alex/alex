package store

import (
	"cmp"
	"context"
	"sort"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// usage_events preserves native counters. Claude supplies fresh input, cache
// creation and cache reads separately. Codex reports an inclusive input total.
// Apply once, before grouping, including historical rows from older nodes.
const inclusiveInputSQL = `(input_tokens + CASE WHEN harness='cc' THEN cached_input_tokens+cache_write_tokens ELSE 0 END)`

type CacheSample struct {
	Records int64 `json:"records"`
	Input   int64 `json:"input"`
	Read    int64 `json:"read"`
}

func (c *CacheSample) add(input, read int64) {
	c.Records++
	c.Input += input
	c.Read += read
}

// UsageTotals aggregates key KPI totals across a requested range.
type UsageTotals struct {
	CacheHitRate      float64     `json:"cache_hit_rate"`
	First             CacheSample `json:"first"`
	Subsequent        CacheSample `json:"subsequent"`
	Runs              int64       `json:"runs"`
	SucceededRuns     int64       `json:"succeeded_runs"`
	FailedRuns        int64       `json:"failed_runs"`
	InputTokens       int64       `json:"input_tokens"`
	CachedInputTokens int64       `json:"cached_input_tokens"`
	CacheWriteTokens  int64       `json:"cache_write_tokens"`
	OutputTokens      int64       `json:"output_tokens"`
	TotalCostUSD      float64     `json:"total_cost_usd"`
	PrefixReuseRate   float64     `json:"prefix_reuse_rate"`
}

// UsageDailyPoint holds one day bucket (YYYY-MM-DD) for stacked charts & heatmaps.
type UsageDailyPoint struct {
	Day          string           `json:"day"`
	Runs         int64            `json:"runs"`
	CostUSD      float64          `json:"cost_usd"`
	InputTokens  int64            `json:"input_tokens"`
	CachedTokens int64            `json:"cached_tokens"`
	OutputTokens int64            `json:"output_tokens"`
	ByHarness    map[string]int64 `json:"by_harness"`
}

// UsageBreakdownRow summarizes usage grouped by harness, model, or node.
type UsageBreakdownRow struct {
	Key          string  `json:"key"`
	Label        string  `json:"label"`
	Harness      string  `json:"harness,omitempty"`
	Runs         int64   `json:"runs"`
	InputTokens  int64   `json:"input_tokens"`
	CachedTokens int64   `json:"cached_tokens"`
	OutputTokens int64   `json:"output_tokens"`
	TotalTokens  int64   `json:"total_tokens"`
	CostUSD      float64 `json:"cost_usd"`
}

// TelemetryUsageReport is returned by GET /api/v1/telemetry/usage.
type TelemetryUsageReport struct {
	Range        string              `json:"range"`
	Since        string              `json:"since"`
	Totals       UsageTotals         `json:"totals"`
	Daily        []UsageDailyPoint   `json:"daily"`
	HourlyTokens []int64             `json:"hourly_tokens"`
	ByHarness    []UsageBreakdownRow `json:"by_harness"`
	ByModel      []UsageBreakdownRow `json:"by_model"`
	ByNode       []UsageBreakdownRow `json:"by_node"`
}

// SessionUsageSummary summarizes cumulative token usage and latest context occupancy for a thread/session.
type SessionUsageSummary struct {
	Turns             int64   `json:"turns"`
	InputTokens       int64   `json:"input_tokens"`
	CachedInputTokens int64   `json:"cached_input_tokens"`
	OutputTokens      int64   `json:"output_tokens"`
	TotalTokens       int64   `json:"total_tokens"`
	CostUSD           float64 `json:"cost_usd"`
	CacheHitRate      float64 `json:"cache_hit_rate"`
	LatestInputTokens int64   `json:"latest_input_tokens"`
	ContextWindow     int64   `json:"context_window"`
	ContextRatio      float64 `json:"context_ratio"`
}

func parseUsageRange(raw string, now time.Time) (label string, since time.Time, days int) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "24h", "1d":
		return "24h", now.Add(-24 * time.Hour), 2
	case "30d":
		return "30d", now.Add(-30 * 24 * time.Hour), 30
	case "90d":
		return "90d", now.Add(-90 * 24 * time.Hour), 90
	default:
		return "7d", now.Add(-7 * 24 * time.Hour), 7
	}
}

// GetTelemetryUsage aggregates usage_events, sessions, and nodes for Alex-grade observability.
func (s *Store) GetTelemetryUsage(ctx context.Context, rangeStr string, now time.Time) (TelemetryUsageReport, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	nowUTC := now.UTC()
	rng, since, numDays := parseUsageRange(rangeStr, nowUTC)
	sinceStr := since.UTC().Format(time.RFC3339Nano)
	totalDur := nowUTC.Sub(since.UTC())

	rep := TelemetryUsageReport{
		Range:        rng,
		Since:        since.UTC().Format(time.RFC3339),
		Daily:        []UsageDailyPoint{},
		HourlyTokens: make([]int64, 5),
		ByHarness:    []UsageBreakdownRow{},
		ByModel:      []UsageBreakdownRow{},
		ByNode:       []UsageBreakdownRow{},
	}

	// Build node ID -> display name map.
	nodeNames := make(map[string]string)
	if nRows, err := s.reader.QueryContext(ctx, `SELECT id, name FROM nodes`); err == nil {
		for nRows.Next() {
			var id, name string
			if nRows.Scan(&id, &name) == nil {
				nodeNames[id] = name
			}
		}
		_ = nRows.Close()
	}

	// Compute succeeded/failed run counts from sessions within window.
	if sRows, err := s.reader.QueryContext(ctx,
		`SELECT status, COUNT(*) FROM sessions WHERE updated_at >= ? GROUP BY status`,
		sinceStr,
	); err == nil {
		for sRows.Next() {
			var st string
			var cnt int64
			if sRows.Scan(&st, &cnt) == nil {
				switch st {
				case "completed":
					rep.Totals.SucceededRuns += cnt
				case "failed", "outcome_unknown":
					rep.Totals.FailedRuns += cnt
				}
			}
		}
		_ = sRows.Close()
	}

	// Pre-populate daily buckets so charts & heatmaps have contiguous dates.
	dailyMap := make(map[string]*UsageDailyPoint, numDays)
	startDay := now.UTC().Truncate(24*time.Hour).AddDate(0, 0, -(numDays - 1))
	for i := 0; i < numDays; i++ {
		d := startDay.AddDate(0, 0, i).Format("2006-01-02")
		dailyMap[d] = &UsageDailyPoint{Day: d, ByHarness: make(map[string]int64)}
	}

	byHarness := make(map[string]*UsageBreakdownRow)
	byModel := make(map[string]*UsageBreakdownRow)
	byNode := make(map[string]*UsageBreakdownRow)
	var prefixHits int64

	rows, err := s.reader.QueryContext(ctx,
		`SELECT node_id,harness,model,`+inclusiveInputSQL+`,cached_input_tokens,cache_write_tokens,output_tokens,cost_usd,prefix_reused,created_at,
     e.session_id<>'' AND e.rowid=(SELECT prev.rowid FROM usage_events prev
       WHERE prev.session_id=e.session_id ORDER BY prev.created_at,prev.rowid LIMIT 1),e.session_id<>''
     FROM usage_events e WHERE created_at>=? ORDER BY created_at,e.rowid`,
		sinceStr,
	)
	if err != nil {
		return rep, err
	}
	defer func() { _ = rows.Close() }()

	addRow := func(m map[string]*UsageBreakdownRow, key, label, harness string, inTok, cached, outTok int64, cost float64) {
		r := m[key]
		if r == nil {
			r = &UsageBreakdownRow{Key: key, Label: label, Harness: harness}
			m[key] = r
		}
		r.Runs++
		r.InputTokens += inTok
		r.CachedTokens += cached
		r.OutputTokens += outTok
		r.TotalTokens += inTok + outTok
		r.CostUSD += cost
	}

	for rows.Next() {
		var nodeID, harness, model, createdAt string
		var inTok, cached, cacheWrite, outTok int64
		var cost float64
		var reused int
		var first, identified bool
		if err := rows.Scan(&nodeID, &harness, &model, &inTok, &cached, &cacheWrite, &outTok, &cost, &reused, &createdAt, &first, &identified); err != nil {
			return rep, err
		}
		if first {
			rep.Totals.First.add(inTok, cached)
		} else if identified {
			rep.Totals.Subsequent.add(inTok, cached)
		}
		rep.Totals.Runs++
		rep.Totals.InputTokens += inTok
		rep.Totals.CachedInputTokens += cached
		rep.Totals.CacheWriteTokens += cacheWrite
		rep.Totals.OutputTokens += outTok
		rep.Totals.TotalCostUSD += cost
		if reused != 0 {
			prefixHits++
		}

		evTime := nowUTC
		if t := parseTime(createdAt); !t.IsZero() {
			evTime = t.UTC()
		}
		day := evTime.Format("2006-01-02")
		bucket := 4
		if totalDur > 0 {
			idx := int(float64(evTime.Sub(since.UTC())) / float64(totalDur) * 5)
			if idx < 0 {
				idx = 0
			} else if idx >= 5 {
				idx = 4
			}
			bucket = idx
		}
		rep.HourlyTokens[bucket] += inTok + outTok
		dp := dailyMap[day]
		if dp == nil {
			dp = &UsageDailyPoint{Day: day, ByHarness: make(map[string]int64)}
			dailyMap[day] = dp
		}
		dp.Runs++
		dp.CostUSD += cost
		dp.InputTokens += inTok
		dp.CachedTokens += cached
		dp.OutputTokens += outTok
		if harness == "" {
			harness = "unknown"
		}
		dp.ByHarness[harness] += inTok + outTok
		addRow(byHarness, harness, harness, harness, inTok, cached, outTok, cost)

		mKey := model
		if strings.TrimSpace(mKey) == "" {
			mKey = harness + ":default"
		}
		addRow(byModel, mKey, mKey, harness, inTok, cached, outTok, cost)

		nLabel := nodeNames[nodeID]
		if nLabel == "" {
			nLabel = nodeID
		}
		if nLabel == "" {
			nLabel = "unknown"
		}
		addRow(byNode, nodeID, nLabel, "", inTok, cached, outTok, cost)
	}
	if err := rows.Err(); err != nil {
		return rep, err
	}

	if rep.Totals.InputTokens > 0 {
		rep.Totals.CacheHitRate = clamp01(float64(rep.Totals.CachedInputTokens) / float64(rep.Totals.InputTokens))
	}
	if rep.Totals.Runs > 0 {
		rep.Totals.PrefixReuseRate = float64(prefixHits) / float64(rep.Totals.Runs)
	}

	daysList := make([]UsageDailyPoint, 0, len(dailyMap))
	for _, dp := range dailyMap {
		daysList = append(daysList, *dp)
	}
	sort.Slice(daysList, func(i, j int) bool { return daysList[i].Day < daysList[j].Day })
	rep.Daily = daysList

	rep.ByHarness = sortedBreakdown(byHarness)
	rep.ByModel = sortedBreakdown(byModel)
	rep.ByNode = sortedBreakdown(byNode)
	return rep, nil
}

// GetThreadUsageSummary aggregates usage_events for a session (falling back to thread_id if sessionID is empty)
// and computes context occupancy against an inferred model context window.
func (s *Store) GetThreadUsageSummary(ctx context.Context, threadID domain.ThreadID, sessionID domain.SessionID, model string) (SessionUsageSummary, error) {
	sum := SessionUsageSummary{
		ContextWindow: inferContextWindow(model),
	}
	var (
		query string
		arg   string
	)
	if sessionID != "" {
		query = `SELECT harness, ` + inclusiveInputSQL + `, cached_input_tokens, output_tokens, cost_usd, context_tokens FROM usage_events WHERE session_id = ? ORDER BY created_at ASC`
		arg = string(sessionID)
	} else if threadID != "" {
		query = `SELECT harness, ` + inclusiveInputSQL + `, cached_input_tokens, output_tokens, cost_usd, context_tokens FROM usage_events WHERE thread_id = ? ORDER BY created_at ASC`
		arg = string(threadID)
	} else {
		return sum, nil
	}

	rows, err := s.reader.QueryContext(ctx, query, arg)
	if err != nil {
		return sum, err
	}
	defer func() { _ = rows.Close() }()

	allCodex := true
	monotonic := true
	var prevIn, lastIn, lastCached, lastOut, given int64

	for rows.Next() {
		var harness string
		var inTok, cached, outTok int64
		var cost float64
		if err := rows.Scan(&harness, &inTok, &cached, &outTok, &cost, &given); err != nil {
			return sum, err
		}
		if harness != string(domain.HarnessCodex) {
			allCodex = false
		}
		if sum.Turns > 0 {
			if inTok < lastIn || outTok < lastOut {
				monotonic = false
			}
			prevIn = lastIn
		}
		lastIn = inTok
		lastCached = cached
		lastOut = outTok

		sum.Turns++
		sum.InputTokens += inTok
		sum.CachedInputTokens += cached
		sum.OutputTokens += outTok
		sum.TotalTokens += inTok + outTok
		sum.CostUSD += cost
		// A turn that used tools called the model several times, and its tokens are
		// the sum. How full the context is shows in the last call alone.
		sum.LatestInputTokens = cmp.Or(given, inTok)
	}
	if err := rows.Err(); err != nil {
		return sum, err
	}

	// Read-side calibration for legacy Codex rows recorded as cumulative thread totals.
	if given == 0 && allCodex && sum.Turns >= 2 && monotonic && lastIn > sum.ContextWindow && prevIn > 0 && lastIn > prevIn {
		sum.InputTokens = lastIn
		sum.CachedInputTokens = lastCached
		sum.OutputTokens = lastOut
		sum.TotalTokens = lastIn + lastOut
		sum.LatestInputTokens = lastIn - prevIn
	}

	if sum.InputTokens > 0 {
		sum.CacheHitRate = clamp01(float64(sum.CachedInputTokens) / float64(sum.InputTokens))
	}
	if sum.ContextWindow > 0 {
		sum.ContextRatio = clamp01(float64(sum.LatestInputTokens) / float64(sum.ContextWindow))
	}
	return sum, nil
}

func inferContextWindow(model string) int64 {
	m := strings.ToLower(strings.TrimSpace(model))
	switch {
	case strings.Contains(m, "gemini"):
		return 1_000_000
	case strings.Contains(m, "gpt-5"), strings.Contains(m, "gpt-6"), strings.Contains(m, "o3"), strings.Contains(m, "codex"):
		return 256_000
	case strings.Contains(m, "claude"):
		return 200_000
	default:
		return 200_000
	}
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func sortedBreakdown(m map[string]*UsageBreakdownRow) []UsageBreakdownRow {
	out := make([]UsageBreakdownRow, 0, len(m))
	for _, r := range m {
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].TotalTokens != out[j].TotalTokens {
			return out[i].TotalTokens > out[j].TotalTokens
		}
		return out[i].Key < out[j].Key
	})
	return out
}

func (s *Store) RecordUsage(ctx context.Context, u domain.UsageEvent) error {
	if u.ID == "" {
		u.ID = domain.NewID("usg")
	}
	if u.CreatedAt.IsZero() {
		u.CreatedAt = time.Now().UTC()
	}
	pr := 0
	if u.PrefixReused {
		pr = 1
	}
	_, err := s.writer.ExecContext(ctx,
		`INSERT INTO usage_events(id, session_id, thread_id, mission_id, node_id, harness, model, input_tokens, cached_input_tokens, cache_write_tokens, output_tokens, cost_usd, prefix_reused, created_at, context_tokens)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		u.ID, string(u.SessionID), string(u.ThreadID), string(u.MissionID), string(u.NodeID),
		string(u.Harness), u.Model, u.InputTokens, u.CachedInputTokens, u.CacheWriteTokens, u.OutputTokens, u.CostUSD, pr,
		u.CreatedAt.UTC().Format(time.RFC3339Nano), u.ContextTokens,
	)
	return err
}

type TelemetrySummary struct {
	EventCount        int64   `json:"event_count"`
	InputTokens       int64   `json:"input_tokens"`
	CachedInputTokens int64   `json:"cached_input_tokens"`
	CacheWriteTokens  int64   `json:"cache_write_tokens"`
	OutputTokens      int64   `json:"output_tokens"`
	TotalCostUSD      float64 `json:"total_cost_usd"`
	PrefixReusedCount int64   `json:"prefix_reused_count"`
	PrefixReuseRate   float64 `json:"prefix_reuse_rate"`
}

func (s *Store) GetTelemetrySummary(ctx context.Context) (TelemetrySummary, error) {
	var sum TelemetrySummary
	err := s.reader.QueryRowContext(ctx,
		`SELECT COUNT(*), COALESCE(SUM(`+inclusiveInputSQL+`),0), COALESCE(SUM(cached_input_tokens),0),
		        COALESCE(SUM(cache_write_tokens),0), COALESCE(SUM(output_tokens),0),
		        COALESCE(SUM(cost_usd),0), COALESCE(SUM(prefix_reused),0)
		 FROM usage_events`,
	).Scan(&sum.EventCount, &sum.InputTokens, &sum.CachedInputTokens, &sum.CacheWriteTokens, &sum.OutputTokens, &sum.TotalCostUSD, &sum.PrefixReusedCount)
	if err != nil {
		return sum, err
	}
	if sum.EventCount > 0 {
		sum.PrefixReuseRate = float64(sum.PrefixReusedCount) / float64(sum.EventCount)
	}
	return sum, nil
}

func (s *Store) GetHarnessUsageSummary(ctx context.Context) ([]domain.HarnessUsage, error) {
	rows, err := s.reader.QueryContext(ctx,
		`SELECT harness, COUNT(*), COALESCE(SUM(`+inclusiveInputSQL+`),0), COALESCE(SUM(cached_input_tokens),0),
		        COALESCE(SUM(output_tokens),0), COALESCE(SUM(cost_usd),0)
		 FROM usage_events GROUP BY harness ORDER BY harness ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]domain.HarnessUsage, 0)
	for rows.Next() {
		var u domain.HarnessUsage
		var hk string
		if err := rows.Scan(&hk, &u.Runs, &u.InputTokens, &u.CachedTokens, &u.OutputTokens, &u.CostUSD); err != nil {
			return nil, err
		}
		u.Harness = domain.HarnessKind(hk)
		out = append(out, u)
	}
	return out, rows.Err()
}
