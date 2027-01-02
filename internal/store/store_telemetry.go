package store

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// usage_events keeps what the executors reported, and turnUsage reads it as what
// each report added. Everything that shows or limits usage has to read it here.
//
// Claude's cost and all of Antigravity's counters are totals since the conversation
// began, so the total they went on from comes off, see usageBaseline; Codex and Pi
// report every request by itself. input_tokens includes cache reads and writes, which
// Claude and Antigravity report apart. Sources and versions: TestEachTurnCountsOnce.
const turnUsage = `(SELECT rowid AS n,id,session_id,thread_id,mission_id,node_id,harness,model,prefix_reused,created_at,context_tokens,context_window,restarted,command_id,
  input_tokens-was_input+IIF(harness IN ('cc','agy'),cached_input_tokens,0)-was_cached+IIF(harness='cc',cache_write_tokens,0) AS input_tokens,
  cached_input_tokens-was_cached AS cached_input_tokens,cache_write_tokens,
  output_tokens-was_output AS output_tokens,
  IIF(cost_reported AND cost_usd>=0, cost_usd-was_cost, 0) AS cost_usd,cost_reported
FROM usage_events)`

// askedAlone are the questions Alex puts to a model outside of any conversation, kept
// under what they were for. They cost what they cost, but none goes on from another, so
// they say nothing about how well conversations use the cache.
const askedAlone = `('classifier','thread-title','knowledge-learning','feishu-archive','feishu-watch')`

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
	Sessions          int64       `json:"sessions"`
	InterruptedRuns   int64       `json:"interrupted_runs"`
	QuotaRuns         int64       `json:"quota_runs"`
	UnknownRuns       int64       `json:"unknown_runs"`
	SucceededRuns     int64       `json:"succeeded_runs"`
	FailedRuns        int64       `json:"failed_runs"`
	InputTokens       int64       `json:"input_tokens"`
	CachedInputTokens int64       `json:"cached_input_tokens"`
	CacheWriteTokens  int64       `json:"cache_write_tokens"`
	OutputTokens      int64       `json:"output_tokens"`
	TotalCostUSD      float64     `json:"total_cost_usd"`
	CostReports       int64       `json:"cost_reports"`
	PrefixReuseRate   float64     `json:"prefix_reuse_rate"`
}

// UsageDailyPoint holds one day bucket (YYYY-MM-DD) for stacked charts & heatmaps.
type UsageDailyPoint struct {
	Day          string           `json:"day"`
	Runs         int64            `json:"runs"`
	CostUSD      float64          `json:"cost_usd"`
	CostReports  int64            `json:"cost_reports"`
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
	CostReports  int64   `json:"cost_reports"`
	// How often a total was smaller than the one before it. Now and then a
	// conversation loses its last request or begins again. Often means the
	// executor counts differently now.
	Restarts int64 `json:"restarts,omitempty"`
}

func (r *UsageBreakdownRow) add(in, cached, out int64, cost float64, reported int64) {
	r.Runs++
	r.InputTokens += in
	r.CachedTokens += cached
	r.OutputTokens += out
	r.TotalTokens += in + out
	r.CostUSD += cost
	r.CostReports += reported
}

// TelemetryUsageReport is returned by GET /api/v1/telemetry/usage.
type TelemetryUsageReport struct {
	ByWork       []UsageWork         `json:"by_work,omitempty"`
	Range        string              `json:"range"`
	Since        string              `json:"since"`
	Totals       UsageTotals         `json:"totals"`
	Daily        []UsageDailyPoint   `json:"daily"`
	HourlyTokens []int64             `json:"hourly_tokens"`
	ByHarness    []UsageBreakdownRow `json:"by_harness"`
	ByModel      []UsageBreakdownRow `json:"by_model"`
	ByNode       []UsageBreakdownRow `json:"by_node"`
}

// SessionUsageSummary is what a whole conversation used, whoever executed it, and
// how full the context of its latest session is. The latter is 0 if not known.
type SessionUsageSummary struct {
	Turns             int64   `json:"turns"`
	InputTokens       int64   `json:"input_tokens"`
	CachedInputTokens int64   `json:"cached_input_tokens"`
	OutputTokens      int64   `json:"output_tokens"`
	TotalTokens       int64   `json:"total_tokens"`
	CostUSD           float64 `json:"cost_usd"`
	CostReports       int64   `json:"cost_reports"`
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
	return s.UsageByOrigin(ctx, rangeStr, now, "")
}

func (s *Store) UsageByOrigin(ctx context.Context, rangeStr string, now time.Time, source string) (TelemetryUsageReport, error) {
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

	// A session can have many usage reports or none. Count its last
	// outcome once, without treating an interruption as an execution error.
	if err := s.usageOutcomes(ctx, &rep.Totals, sinceStr, source); err != nil {
		return rep, err
	}

	// Pre-populate daily buckets so charts & heatmaps have contiguous dates.
	dailyMap := make(map[string]*UsageDailyPoint, numDays)
	y, m, d := now.Local().Date()
	startDay := time.Date(y, m, d-(numDays-1), 0, 0, 0, 0, time.Local)
	for i := 0; i < numDays; i++ {
		d := startDay.AddDate(0, 0, i).Format("2006-01-02")
		dailyMap[d] = &UsageDailyPoint{Day: d, ByHarness: make(map[string]int64)}
	}

	byHarness := make(map[string]*UsageBreakdownRow)
	byModel := make(map[string]*UsageBreakdownRow)
	byNode := make(map[string]*UsageBreakdownRow)
	var prefixHits int64
	byWork := make(map[string]*UsageWork)
	seen := make(map[usageTurn]bool)
	// A goal registered during a turn adopts the entire instruction. Earlier
	// reports may still name the previous, closed goal. Only use that snapshot
	// when this exact command in this session has no recorded mission.
	rows, err := s.reader.QueryContext(ctx,
		`SELECT e.node_id,e.harness,e.model,e.input_tokens,e.cached_input_tokens,e.cache_write_tokens,e.output_tokens,e.cost_usd,e.cost_reported,e.prefix_reused,e.created_at,e.restarted,
     e.session_id<>'' AND e.session_id NOT IN `+askedAlone+` AND e.n=(SELECT prev.rowid FROM usage_events prev
       WHERE prev.session_id=e.session_id ORDER BY prev.rowid LIMIT 1),e.session_id<>'' AND e.session_id NOT IN `+askedAlone+`,
     e.session_id,e.command_id,e.id,coalesce(t.id,''),coalesce(t.title,''),coalesce(m.id,''),coalesce(m.title,'')
     FROM `+turnUsage+` e LEFT JOIN threads t ON t.id=e.thread_id
     LEFT JOIN instructions i ON i.id=e.command_id AND i.session_id=e.session_id
     LEFT JOIN missions m ON m.id=coalesce(nullif(i.mission_id,''),e.mission_id)
     WHERE e.created_at>=?1 AND (?2='' OR CASE WHEN e.session_id IN ('classifier','thread-title') THEN 'alex' ELSE `+usageOrigin+` END=?2)
     ORDER BY e.created_at,e.n`,
		sinceStr, source,
	)
	if err != nil {
		return rep, err
	}
	defer func() { _ = rows.Close() }()

	addRow := func(m map[string]*UsageBreakdownRow, key, label, harness string, inTok, cached, outTok, restarts int64, cost float64, reported int64) {
		r := m[key]
		if r == nil {
			r = &UsageBreakdownRow{Key: key, Label: label, Harness: harness}
			m[key] = r
		}
		r.add(inTok, cached, outTok, cost, reported)
		r.Restarts += restarts
	}

	for rows.Next() {
		var nodeID, harness, model, createdAt string
		var inTok, cached, cacheWrite, outTok, restarted, reported int64
		var cost float64
		var reused int
		var first, identified bool
		var who usageAt
		if err := rows.Scan(&nodeID, &harness, &model, &inTok, &cached, &cacheWrite, &outTok, &cost, &reported, &reused, &createdAt, &restarted, &first, &identified, &who.session, &who.command, &who.event, &who.thread, &who.title, &who.mission, &who.goal); err != nil {
			return rep, err
		}
		if first {
			rep.Totals.First.add(inTok, cached)
		} else if identified {
			rep.Totals.Subsequent.add(inTok, cached)
		}
		who.add(byWork, seen, inTok, cached, outTok, cost, reported)
		rep.Totals.Runs++
		rep.Totals.InputTokens += inTok
		rep.Totals.CachedInputTokens += cached
		rep.Totals.CacheWriteTokens += cacheWrite
		rep.Totals.OutputTokens += outTok
		rep.Totals.TotalCostUSD += cost
		rep.Totals.CostReports += reported
		if reused != 0 {
			prefixHits++
		}

		evTime := nowUTC
		if t := parseTime(createdAt); !t.IsZero() {
			evTime = t.UTC()
		}
		day := evTime.Local().Format("2006-01-02")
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
		dp.CostReports += reported
		dp.InputTokens += inTok
		dp.CachedTokens += cached
		dp.OutputTokens += outTok
		if harness == "" {
			harness = "unknown"
		}
		dp.ByHarness[harness] += inTok + outTok
		addRow(byHarness, harness, harness, harness, inTok, cached, outTok, restarted, cost, reported)

		mKey := model
		if strings.TrimSpace(mKey) == "" {
			mKey = harness + ":default"
		}
		addRow(byModel, mKey, mKey, harness, inTok, cached, outTok, restarted, cost, reported)

		nLabel := nodeNames[nodeID]
		if nLabel == "" {
			nLabel = nodeID
		}
		if nLabel == "" {
			nLabel = "unknown"
		}
		addRow(byNode, nodeID, nLabel, "", inTok, cached, outTok, restarted, cost, reported)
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
	for _, row := range byWork {
		rep.ByWork = append(rep.ByWork, *row)
	}
	sort.Slice(rep.ByWork, func(i, j int) bool {
		a, b := rep.ByWork[i], rep.ByWork[j]
		if a.TotalTokens != b.TotalTokens {
			return a.TotalTokens > b.TotalTokens
		}
		return a.Key < b.Key
	})
	return rep, nil
}

// GetThreadUsageSummary adds up a conversation, and says how full the context of
// session is. Without a conversation it covers that session alone.
func (s *Store) GetThreadUsageSummary(ctx context.Context, threadID domain.ThreadID, session domain.SessionID) (SessionUsageSummary, error) {
	var sum SessionUsageSummary
	by, of := "thread_id", string(threadID)
	if of == "" {
		by, of = "session_id", string(session)
	}
	if of == "" {
		return sum, nil
	}
	rows, err := s.reader.QueryContext(ctx, `SELECT session_id,harness,input_tokens,cached_input_tokens,output_tokens,cost_usd,cost_reported,context_tokens+context_window
    FROM `+turnUsage+` WHERE `+by+`=? ORDER BY session_id,n`, of)
	if err != nil {
		return sum, err
	}
	defer func() { _ = rows.Close() }()
	var old oldCodex
	for rows.Next() {
		var sid, harness string
		var u tokenCount
		var cost float64
		var context, reported int64
		if err := rows.Scan(&sid, &harness, &u.in, &u.cached, &u.out, &cost, &reported, &context); err != nil {
			return sum, err
		}
		if sid != old.session {
			old.settle(&sum)
			old = oldCodex{session: sid}
		}
		old.note(u, harness == string(domain.HarnessCodex) && context == 0)
		sum.Turns++
		sum.CostUSD += cost
		sum.CostReports += reported
	}
	if err := rows.Err(); err != nil {
		return sum, err
	}
	old.settle(&sum)
	sum.TotalTokens = sum.InputTokens + sum.OutputTokens
	if sum.InputTokens > 0 {
		sum.CacheHitRate = clamp01(float64(sum.CachedInputTokens) / float64(sum.InputTokens))
	}
	err = s.reader.QueryRowContext(ctx, `SELECT context_tokens,COALESCE((SELECT w.context_window FROM usage_events w
      WHERE w.session_id=e.session_id AND w.model=e.model AND w.context_window>0 ORDER BY w.rowid DESC LIMIT 1),0)
    FROM usage_events e WHERE session_id=? AND context_tokens>0 ORDER BY rowid DESC LIMIT 1`, string(session)).Scan(&sum.LatestInputTokens, &sum.ContextWindow)
	if errors.Is(err, sql.ErrNoRows) {
		return sum, nil
	}
	if sum.ContextWindow == 0 {
		sum.LatestInputTokens = 0
	} else {
		sum.ContextRatio = clamp01(float64(sum.LatestInputTokens) / float64(sum.ContextWindow))
	}
	return sum, err
}

type tokenCount struct{ in, cached, out int64 }

// oldCodex adds up one session. Early versions recorded Codex's running totals. A
// session like that only ever rises, beyond what a request could hold, and its last
// row is the sum. Rows that say how full the context was are single requests.
type oldCodex struct {
	session        string
	rows           int
	last, sum      tokenCount
	other, dropped bool
}

func (o *oldCodex) note(u tokenCount, old bool) {
	o.other = o.other || !old
	o.dropped = o.dropped || u.in < o.last.in || u.out < o.last.out
	o.rows++
	o.last = u
	o.sum.in, o.sum.cached, o.sum.out = o.sum.in+u.in, o.sum.cached+u.cached, o.sum.out+u.out
}

func (o *oldCodex) settle(sum *SessionUsageSummary) {
	if !o.other && !o.dropped && o.rows > 1 && o.last.in > 256_000 {
		o.sum = o.last
	}
	sum.InputTokens += o.sum.in
	sum.CachedInputTokens += o.sum.cached
	sum.OutputTokens += o.sum.out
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
	// Invalid prices must not cancel valid charges or count as free use.
	if u.CostUSD < 0 || math.IsInf(u.CostUSD, 0) || math.IsNaN(u.CostUSD) {
		u.CostUSD, u.CostReported = 0, false
	}
	pr := 0
	if u.PrefixReused {
		pr = 1
	}
	_, err := s.writer.ExecContext(ctx,
		`INSERT INTO usage_events(id, session_id, thread_id, mission_id, node_id, harness, model, input_tokens, cached_input_tokens, cache_write_tokens, output_tokens, cost_usd, cost_reported, cost_scope, prefix_reused, context_tokens, context_window, created_at, command_id)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		u.ID, string(u.SessionID), string(u.ThreadID), string(u.MissionID), string(u.NodeID),
		string(u.Harness), u.Model, u.InputTokens, u.CachedInputTokens, u.CacheWriteTokens, u.OutputTokens, u.CostUSD, u.CostReported || u.CostUSD > 0, u.CostScope, pr, u.ContextTokens, u.ContextWindow,
		u.CreatedAt.UTC().Format(time.RFC3339Nano), u.CommandID,
	)
	return err
}

// TurnUsage reads back what one report added to its conversation.
func (s *Store) TurnUsage(ctx context.Context, id string) (domain.UsageEvent, error) {
	u := domain.UsageEvent{ID: id}
	err := s.reader.QueryRowContext(ctx, `SELECT input_tokens,cached_input_tokens,cache_write_tokens,output_tokens,cost_usd,cost_reported FROM `+turnUsage+` WHERE id=?`, id).
		Scan(&u.InputTokens, &u.CachedInputTokens, &u.CacheWriteTokens, &u.OutputTokens, &u.CostUSD, &u.CostReported)
	return u, err
}

// UsageOf is all that one turn of a conversation used, and which model it was.
func (s *Store) UsageOf(ctx context.Context, tid domain.ThreadID, turn string) (u domain.UsageEvent, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT coalesce(sum(input_tokens),0),coalesce(sum(cached_input_tokens),0),coalesce(sum(output_tokens),0),coalesce(max(model),'')
 FROM `+turnUsage+` WHERE thread_id=? AND command_id=? AND command_id<>''`, tid, turn).Scan(&u.InputTokens, &u.CachedInputTokens, &u.OutputTokens, &u.Model)
	return u, err
}

type TelemetrySummary struct {
	EventCount        int64   `json:"event_count"`
	InputTokens       int64   `json:"input_tokens"`
	CachedInputTokens int64   `json:"cached_input_tokens"`
	CacheWriteTokens  int64   `json:"cache_write_tokens"`
	OutputTokens      int64   `json:"output_tokens"`
	TotalCostUSD      float64 `json:"total_cost_usd"`
	CostReports       int64   `json:"cost_reports"`
	PrefixReusedCount int64   `json:"prefix_reused_count"`
	PrefixReuseRate   float64 `json:"prefix_reuse_rate"`
}

func (s *Store) GetTelemetrySummary(ctx context.Context) (TelemetrySummary, error) {
	var sum TelemetrySummary
	err := s.reader.QueryRowContext(ctx,
		`SELECT COUNT(*), COALESCE(SUM(input_tokens),0), COALESCE(SUM(cached_input_tokens),0),
		        COALESCE(SUM(cache_write_tokens),0), COALESCE(SUM(output_tokens),0),
		        COALESCE(SUM(cost_usd),0), COALESCE(SUM(cost_reported),0), COALESCE(SUM(prefix_reused),0)
		 FROM `+turnUsage,
	).Scan(&sum.EventCount, &sum.InputTokens, &sum.CachedInputTokens, &sum.CacheWriteTokens, &sum.OutputTokens, &sum.TotalCostUSD, &sum.CostReports, &sum.PrefixReusedCount)
	if err != nil {
		return sum, err
	}
	if sum.EventCount > 0 {
		sum.PrefixReuseRate = float64(sum.PrefixReusedCount) / float64(sum.EventCount)
	}
	return sum, nil
}

// SpentBetween adds up what the reports from one moment until before another cost.
func (s *Store) SpentBetween(ctx context.Context, from, until time.Time) (float64, error) {
	sum, err := s.SpendingBetween(ctx, from, until)
	return sum.CostUSD, err
}

type CostSummary struct {
	CostUSD     float64 `json:"cost_usd"`
	CostReports int64   `json:"cost_reports"`
	CostRecords int64   `json:"cost_records"`
}

// SpendingBetween reads the budget amount and its coverage from one snapshot.
func (s *Store) SpendingBetween(ctx context.Context, from, until time.Time) (sum CostSummary, err error) {
	// Without the zone it sorts before every time in the same second.
	const at = "2006-01-02T15:04:05"
	err = s.reader.QueryRowContext(ctx, `SELECT COALESCE(SUM(cost_usd),0),COALESCE(SUM(cost_reported),0),COUNT(*)
 FROM `+turnUsage+` WHERE created_at>=? AND created_at<?`, from.UTC().Format(at), until.UTC().Format(at)).Scan(&sum.CostUSD, &sum.CostReports, &sum.CostRecords)
	return sum, err
}

// PrefixReuse is how many reports there are, and how many of them read from a cache.
type PrefixReuse struct {
	EventCount      int64   `json:"event_count"`
	PrefixReuseRate float64 `json:"prefix_reuse_rate"`
}

// GetPrefixReuse is for the status, which is asked for all the time.
func (s *Store) GetPrefixReuse(ctx context.Context) (p PrefixReuse, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(AVG(prefix_reused),0) FROM usage_events`).Scan(&p.EventCount, &p.PrefixReuseRate)
	return p, err
}

// TurnPrefixReuse is the same for the turns of conversations alone.
func (s *Store) TurnPrefixReuse(ctx context.Context) (p PrefixReuse, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(AVG(prefix_reused),0) FROM usage_events WHERE session_id NOT IN `+askedAlone).Scan(&p.EventCount, &p.PrefixReuseRate)
	return p, err
}

// HarnessUsageSince is what each executor used since then, or ever if it is no time.
func (s *Store) HarnessUsageSince(ctx context.Context, since time.Time) ([]domain.HarnessUsage, error) {
	when, args := "", []any{}
	if !since.IsZero() {
		when, args = ` WHERE created_at>=?`, append(args, since.UTC().Format(time.RFC3339Nano))
	}
	rows, err := s.reader.QueryContext(ctx,
		`SELECT harness, COUNT(*), COALESCE(SUM(input_tokens),0), COALESCE(SUM(cached_input_tokens),0),
		        COALESCE(SUM(output_tokens),0), COALESCE(SUM(cost_usd),0), COALESCE(SUM(cost_reported),0)
		 FROM `+turnUsage+when+` GROUP BY harness ORDER BY harness ASC`, args...,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]domain.HarnessUsage, 0)
	for rows.Next() {
		var u domain.HarnessUsage
		var hk string
		if err := rows.Scan(&hk, &u.Runs, &u.InputTokens, &u.CachedTokens, &u.OutputTokens, &u.CostUSD, &u.CostReports); err != nil {
			return nil, err
		}
		u.Harness = domain.HarnessKind(hk)
		out = append(out, u)
	}
	return out, rows.Err()
}
