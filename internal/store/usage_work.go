package store

import (
	"context"

	"github.com/open-alex/alex/internal/domain"
)

// Old conversations did not record an origin. Do not infer it from a title
// or from whoever happened to write last.
const usageOrigin = `CASE WHEN t.begun_by IN ('owner','alex','schedule','other') THEN t.begun_by ELSE 'unknown' END`

func (s *Store) usageOutcomes(ctx context.Context, out *UsageTotals, since, source string) error {
	rows, err := s.reader.QueryContext(ctx, `SELECT s.status,count(*) FROM sessions s LEFT JOIN threads t ON t.id=s.thread_id
        WHERE s.updated_at>=?1 AND (?2='' OR `+usageOrigin+`=?2) GROUP BY s.status`, since, source)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var status domain.SessionStatus
		var n int64
		if err := rows.Scan(&status, &n); err != nil {
			return err
		}
		switch status {
		case domain.SessionCompleted:
			out.SucceededRuns += n
		case domain.SessionFailed:
			out.FailedRuns += n
		case domain.SessionInterrupted:
			out.InterruptedRuns += n
		case domain.SessionPausedQuota:
			out.QuotaRuns += n
		case domain.SessionOutcomeUnknown:
			out.UnknownRuns += n
		default:
			continue
		}
		out.Sessions += n
	}
	return rows.Err()
}

// UsageWork groups the increments already used in the totals. Records without
// command IDs still count toward token and cost totals, not invented turns.
type UsageWork struct {
	UsageBreakdownRow
	Kind         string `json:"kind"`
	Turns        int    `json:"turns"`
	UnknownTurns bool   `json:"unknown_turns,omitempty"`
}

type usageAt struct{ session, command, event, thread, title, mission, goal string }
type usageTurn struct{ work, session, command string }

func (u usageAt) add(all map[string]*UsageWork, seen map[usageTurn]bool, in, cached, out int64, cost float64) {
	kind, id, label := "unknown", "unknown", ""
	switch {
	case u.mission != "":
		kind, id, label = "mission", u.mission, u.goal
	case u.thread != "":
		kind, id, label = "thread", u.thread, u.title
	case u.session == "classifier" || u.session == "thread-title":
		kind, id, u.command = "internal", u.session, u.event // one question per report
	}
	key := kind + ":" + id
	row := all[key]
	if row == nil {
		row = &UsageWork{Kind: kind, UsageBreakdownRow: UsageBreakdownRow{Key: id, Label: label}}
		all[key] = row
	}
	row.Runs++
	row.InputTokens += in
	row.CachedTokens += cached
	row.OutputTokens += out
	row.TotalTokens += in + out
	row.CostUSD += cost
	turn := usageTurn{key, u.session, u.command}
	if u.command == "" {
		row.UnknownTurns = true
	} else if !seen[turn] {
		seen[turn] = true
		row.Turns++
	}
}
