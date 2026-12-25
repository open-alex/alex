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
	Who      string // see SaidBy
	Text     string
	Half     bool   // an answer that broke off
	Choice   string // for a user: what it was taken for, see Route
	Moved    bool   // the owner took it to another conversation
	Recalled bool   // the owner withdrew it
	MidTurn  bool   // see SaidMidTurn
	At       time.Time
}

// SaidMidTurn returns the sentences, of all conversations or of one, that a turn
// begun by another sentence took in. What came after them is the end of that turn.
func (s *Store) SaidMidTurn(ctx context.Context, in domain.ThreadID) (map[domain.MessageID]bool, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT json_extract(f.item,'$.message') FROM instructions f JOIN instructions i ON i.id=json_extract(f.item,'$.turn')
 WHERE f.source='followup' AND f.status='sent' AND (?1='' OR json_extract(f.item,'$.thread_id')=?1)
 AND coalesce(json_extract(i.item,'$.input_message_id'),'')<>json_extract(f.item,'$.message')`, in)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	mid := map[domain.MessageID]bool{}
	for rows.Next() {
		var id domain.MessageID
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		mid[id] = true
	}
	return mid, rows.Err()
}

// SaidBetween returns what was said from one moment up to another, the earliest
// first: in all conversations or in one. What an executor was only told again
// when it took over is not said twice, and that it summed up explains nothing.
func (s *Store) SaidBetween(ctx context.Context, from, to time.Time, in domain.ThreadID) ([]SaidLine, error) {
	mid, err := s.SaidMidTurn(ctx, in)
	if err != nil {
		return nil, err
	}
	at := func(t time.Time) string { return strings.TrimSuffix(t.UTC().Format(time.RFC3339Nano), "Z") }
	rows, err := s.reader.QueryContext(ctx, `SELECT id,thread_id,sender_type,sender_id,
  CASE WHEN length(content)>1600 THEN substr(content,1,1000)||char(10)||'…'||char(10)||substr(content,-600) ELSE content END,unfinished,
  CASE WHEN sender_type='user' AND external_msg_id<>'' THEN coalesce((SELECT CASE WHEN r.picked<>'' THEN r.picked ELSE r.choice END FROM routes r WHERE r.message_key=external_msg_id LIMIT 1),'') ELSE '' END,
  sender_type='user' AND external_msg_id<>'' AND EXISTS(SELECT 1 FROM routes r WHERE r.message_key=external_msg_id AND r.moved_to<>''),recalled,
  coalesce((SELECT value FROM system_state WHERE key='said-by:'||id),''),rtrim(created_at,'Z') AS at
 FROM messages WHERE at>=@from AND at<@to AND (@in='' OR thread_id=@in) AND sender_type IN ('user','assistant','system') AND sender_id NOT IN ('handoff','hub-compacted')
 ORDER BY at,rowid`, sql.Named("from", at(from)), sql.Named("to", at(to)), sql.Named("in", in))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []SaidLine
	for rows.Next() {
		var l SaidLine
		var id domain.MessageID
		var when string
		if err = rows.Scan(&id, &l.ThreadID, &l.Kind, &l.By, &l.Text, &l.Half, &l.Choice, &l.Moved, &l.Recalled, &l.Who, &when); err != nil {
			return nil, err
		}
		if l.Kind == "user" && l.By == "feishu" {
			l.Text = publicMessageText(l.Text)
		}
		l.At, l.MidTurn = parseTime(when+"Z"), mid[id]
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
// Who said something before that was written down counts as him.
func (s *Store) OwnerSpokeSince(ctx context.Context, at time.Time, owner string) (spoke bool, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM messages WHERE rtrim(created_at,'Z')>? AND sender_type='user' AND sender_id IN ('web','feishu','cli')
 AND coalesce((SELECT value FROM system_state WHERE key='said-by:'||messages.id),?2)=?2)`,
		strings.TrimSuffix(at.UTC().Format(time.RFC3339Nano), "Z"), owner).Scan(&spoke)
	return spoke, err
}
