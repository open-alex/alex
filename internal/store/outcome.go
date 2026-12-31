package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// Outcome is what came of a goal, or of a conversation that belongs to none.
type Outcome struct {
	Text    string    // the last answer
	At      time.Time // when that answer was written
	Changed time.Time // when a turn last changed files, zero if none did
}

// OutcomeOf prefers what was answered for the goal itself: its conversation may have
// gone on with something else. Of that conversation only what came up to a time counts,
// unless it is zero.
func (s *Store) OutcomeOf(ctx context.Context, goal domain.MissionID, in domain.ThreadID, until time.Time) (out Outcome, err error) {
	last := ""
	if !until.IsZero() {
		last = strings.TrimSuffix(until.UTC().Format(time.RFC3339Nano), "Z")
	}
	const forGoal = `FROM instructions i WHERE i.mission_id=?1`
	const inThread = `FROM sessions s JOIN instructions i ON i.session_id=s.id WHERE s.thread_id=?1`
	for _, at := range []struct{ from, id, until string }{{forGoal, string(goal), ""}, {inThread, string(in), last}} {
		if at.id == "" || out.Text != "" {
			continue
		}
		var whole, created string
		var letters int // of its last answer, see LinkChatReply
		var cut bool
		err = s.reader.QueryRowContext(ctx, `SELECT m.content,m.truncated,i.n,m.created_at FROM (SELECT i.rowid AS at,json_extract(i.item,'$.reply_message_id') AS reply,coalesce(json_extract(i.item,'$.last_answer'),0) AS n `+at.from+`
 AND coalesce(json_extract(i.item,'$.others'),0)=0) i JOIN messages m ON m.id=i.reply WHERE m.recalled=0 AND (?2='' OR rtrim(m.created_at,'Z')<=?2) ORDER BY i.at DESC LIMIT 1`, at.id, at.until).Scan(&whole, &cut, &letters, &created)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		} else if err != nil {
			return out, err
		}
		out.At = parseTime(created)
		if out.Text = strings.TrimSpace(whole); !cut && letters > 0 && letters < len(out.Text) {
			out.Text = strings.ToValidUTF8(out.Text[len(out.Text)-letters:], "")
		}
	}
	for _, at := range []struct{ from, id, until string }{{inThread, string(in), last}, {forGoal, string(goal), ""}} {
		if at.id == "" || !out.Changed.IsZero() {
			continue
		}
		var when string
		err = s.reader.QueryRowContext(ctx, `SELECT i.updated_at `+at.from+` AND i.files<>'' AND (?2='' OR rtrim(i.updated_at,'Z')<=?2) ORDER BY i.rowid DESC LIMIT 1`, at.id, at.until).Scan(&when)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		} else if err != nil {
			return out, err
		}
		out.Changed = parseTime(when)
	}
	return out, nil
}
