package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// Sign is the last thing heard of a turn, and what it was at if it said so. A
// model that does not answer looks just like one that thinks, so the page tells
// how long nothing has come.
type Sign struct {
	At   time.Time `json:"at"`
	Kind string    `json:"kind,omitempty"`
	Text string    `json:"text,omitempty"`
}

const signKey = "sign:"

// NoteSign is for what leaves no other trace. The end of the turn removes it.
func (s *Store) NoteSign(ctx context.Context, sess domain.SessionID, sign Sign) error {
	raw, _ := json.Marshal(sign)
	return s.SetSystemState(ctx, signKey+string(sess), string(raw))
}

// LastSign goes by words and steps too. Whatever came after a note has ended it.
func (s *Store) LastSign(ctx context.Context, th domain.ThreadID, sess domain.SessionID) (sign Sign, err error) {
	raw, err := s.GetSystemState(ctx, signKey+string(sess))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return sign, err
	}
	_ = json.Unmarshal([]byte(raw), &sign)
	var at string
	err = s.reader.QueryRowContext(ctx, `SELECT coalesce(max(at),'') FROM (
 SELECT max(rtrim(created_at,'Z')) AS at FROM drafts WHERE thread_id=?1 AND session_id=?2
 UNION ALL SELECT max(rtrim(started_at,'Z')) FROM tool_runs WHERE session_id=?2
 UNION ALL SELECT max(rtrim(completed_at,'Z')) FROM tool_runs WHERE session_id=?2)`, th, sess).Scan(&at)
	if last := parseTime(at + "Z"); at != "" && last.After(sign.At) {
		sign = Sign{At: last}
	}
	return sign, err
}

// TurnActivity reads only this execution, even when the native session is
// reused. Keep previews inside the Hub; only equality matters to the caller.
func (s *Store) TurnActivity(ctx context.Context, it MissionMailboxItem) ([]domain.ToolRun, time.Time, error) {
	start := it.EnqueuedAt
	if it.StartedAt != nil {
		start = *it.StartedAt
	}
	var words string
	err := s.reader.QueryRowContext(ctx, `SELECT coalesce(max(at),'') FROM (
 SELECT max(rtrim(created_at,'Z')) AS at FROM drafts WHERE thread_id=?1 AND session_id=?2
 UNION ALL SELECT max(rtrim(created_at,'Z')) FROM messages WHERE thread_id=?1 AND session_id=?2 AND sender_type='assistant' AND content<>'')`, it.ThreadID, it.SessionID).Scan(&words)
	if err != nil {
		return nil, time.Time{}, err
	}
	rows, err := s.reader.QueryContext(ctx, `SELECT id,session_id,thread_id,message_id,kind,tool,target,input_preview,output_preview,status,duration_ms,started_at,completed_at,
 CASE WHEN coalesce(progress_before,'')<>'' THEN '1' ELSE '' END,0,pictures,scope
 FROM tool_runs WHERE session_id=? AND kind<>'thinking' AND rtrim(started_at,'Z')>=rtrim(?,'Z') ORDER BY rtrim(started_at,'Z'),rowid`, it.SessionID, start.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return nil, time.Time{}, err
	}
	defer func() { _ = rows.Close() }()
	runs, err := scanToolRuns(rows)
	return runs, parseTime(words + "Z"), err
}
