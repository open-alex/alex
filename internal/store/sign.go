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
