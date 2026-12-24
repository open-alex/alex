package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// SaidLine is something said in a conversation: who said it, and the beginning
// and the end of what is long.
type SaidLine struct {
	ThreadID domain.ThreadID
	Kind     string // user, assistant or system
	By       string // for a user: the entry it came through
	Text     string
	Half     bool   // an answer that broke off
	Choice   string // for a user: what it was taken for, see Route
	Moved    bool   // the owner took it to another conversation
	Recalled bool   // the owner withdrew it
	At       time.Time
}

// SaidBetween returns what was said from one moment up to another, the earliest
// first: in all conversations or in one. What an executor was only told again
// when it took over is not said twice.
func (s *Store) SaidBetween(ctx context.Context, from, to time.Time, in domain.ThreadID) ([]SaidLine, error) {
	at := func(t time.Time) string { return strings.TrimSuffix(t.UTC().Format(time.RFC3339Nano), "Z") }
	rows, err := s.reader.QueryContext(ctx, `SELECT thread_id,sender_type,sender_id,
  CASE WHEN length(content)>1600 THEN substr(content,1,1000)||char(10)||'…'||char(10)||substr(content,-600) ELSE content END,unfinished,
  CASE WHEN sender_type='user' AND external_msg_id<>'' THEN coalesce((SELECT CASE WHEN r.picked<>'' THEN r.picked ELSE r.choice END FROM routes r WHERE r.message_key=external_msg_id LIMIT 1),'') ELSE '' END,
  sender_type='user' AND external_msg_id<>'' AND EXISTS(SELECT 1 FROM routes r WHERE r.message_key=external_msg_id AND r.moved_to<>''),recalled,rtrim(created_at,'Z') AS at
 FROM messages WHERE at>=@from AND at<@to AND (@in='' OR thread_id=@in) AND sender_type IN ('user','assistant','system') AND sender_id<>'handoff'
 ORDER BY at,rowid`, sql.Named("from", at(from)), sql.Named("to", at(to)), sql.Named("in", in))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []SaidLine
	for rows.Next() {
		var l SaidLine
		var when string
		if err = rows.Scan(&l.ThreadID, &l.Kind, &l.By, &l.Text, &l.Half, &l.Choice, &l.Moved, &l.Recalled, &when); err != nil {
			return nil, err
		}
		if l.Kind == "user" && l.By == "feishu" {
			l.Text = publicMessageText(l.Text)
		}
		l.At = parseTime(when + "Z")
		out = append(out, l)
	}
	return out, rows.Err()
}

// ThreadsWithWork returns those of some conversations that anybody worked in. The
// others hold questions Alex answered itself.
func (s *Store) ThreadsWithWork(ctx context.Context, ids []domain.ThreadID) (map[domain.ThreadID]domain.Thread, error) {
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	list, err := s.queryThreads(ctx, `SELECT `+threadColumns+` FROM threads WHERE id IN (SELECT value FROM json_each(?))
		AND (status<>'completed' OR EXISTS(SELECT 1 FROM sessions WHERE thread_id=threads.id))`, string(raw))
	out := make(map[domain.ThreadID]domain.Thread, len(list))
	for _, th := range list {
		out[th.ID] = th
	}
	return out, err
}

// OwnerSpokeSince tells whether the owner said anything after a moment, wherever.
func (s *Store) OwnerSpokeSince(ctx context.Context, at time.Time) (spoke bool, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM messages WHERE rtrim(created_at,'Z')>? AND sender_type='user' AND sender_id IN ('web','feishu','cli'))`,
		strings.TrimSuffix(at.UTC().Format(time.RFC3339Nano), "Z")).Scan(&spoke)
	return spoke, err
}
