package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/open-alex/alex/internal/domain"
)

// Saying is something the owner said, and what he had been told before it.
type Saying struct {
	ID     domain.MessageID
	Text   string
	Before string // the end of the last answer, and the question if this answers one
	Picked bool   // it is one of the ways a model offered him, in the model's words
}

// OwnersWords lists in order what he said in some conversations, in each of them after
// a message, or from its start. Left out is what others said there, what was taken back
// and every order that Alex has carried out by itself.
func (s *Store) OwnersWords(ctx context.Context, owner string, after map[domain.ThreadID]domain.MessageID) (words []Saying, err error) {
	in, _ := json.Marshal(after)
	rows, err := s.reader.QueryContext(ctx, `SELECT m.id,m.content,
  coalesce((SELECT a.content FROM messages a WHERE a.thread_id=m.thread_id AND a.rowid<m.rowid AND a.sender_type='assistant' AND a.recalled=0 ORDER BY a.rowid DESC LIMIT 1),'')
  ||coalesce(' '||(SELECT value FROM system_state WHERE key='answers:'||m.id),''), m.external_msg_id LIKE 'pick\_%' ESCAPE '\'
 FROM json_each(?1) t JOIN messages m ON m.thread_id=t.key AND m.rowid>coalesce((SELECT rowid FROM messages WHERE id=t.value),0)
 WHERE m.sender_type='user' AND m.sender_id<>'handoff' AND m.recalled=0
  AND coalesce((SELECT value FROM system_state WHERE key='said-by:'||m.id),?2)=?2
  AND NOT EXISTS(SELECT 1 FROM system_state WHERE key='order:'||m.id) ORDER BY m.rowid`, string(in), owner)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var w Saying
		if err = rows.Scan(&w.ID, &w.Text, &w.Before, &w.Picked); err != nil {
			return nil, err
		}
		words = append(words, w)
	}
	return words, rows.Err()
}

// BegunWith is the message that a turn carries out: that of the command, or else the
// last one in the session.
func (s *Store) BegunWith(ctx context.Context, command string, sid domain.SessionID) (id domain.MessageID, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT coalesce(json_extract(item,'$.input_message_id'),'') FROM instructions
 WHERE id=?1 OR ?1='' AND session_id=?2 ORDER BY rowid DESC LIMIT 1`, command, string(sid)).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return id, err
}

// LastSaid is the last message of anybody's in each of some conversations.
func (s *Store) LastSaid(ctx context.Context, in []domain.ThreadID) (map[domain.ThreadID]domain.MessageID, error) {
	threads, _ := json.Marshal(in)
	rows, err := s.reader.QueryContext(ctx, `SELECT thread_id,id,max(rowid) FROM messages WHERE thread_id IN (SELECT value FROM json_each(?)) AND sender_type='user' GROUP BY thread_id`, string(threads))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	last := map[domain.ThreadID]domain.MessageID{}
	for rows.Next() {
		var tid domain.ThreadID
		var id domain.MessageID
		var at int64
		if err = rows.Scan(&tid, &id, &at); err != nil {
			return nil, err
		}
		last[tid] = id
	}
	return last, rows.Err()
}

// MarkAnswer keeps with a message which question of a model's it answers. The question
// is not among the messages.
func (s *Store) MarkAnswer(ctx context.Context, id domain.MessageID, question string) error {
	if question == "" {
		return nil
	}
	return s.SetSystemState(ctx, "answers:"+string(id), question)
}

// MarkOrder puts on record that Alex has carried out a message by itself. It was about
// one change only, and says nothing of any other.
func (s *Store) MarkOrder(ctx context.Context, id domain.MessageID) error {
	return s.SetSystemState(ctx, "order:"+string(id), "1")
}

func committedKey(tid domain.ThreadID) string { return "committed-up-to:" + string(tid) }

// Committed puts on record that a change from some conversations is in a commit, with
// all that he has said in each of them up to a message.
func (s *Store) Committed(ctx context.Context, upTo map[domain.ThreadID]domain.MessageID) (err error) {
	for tid, id := range upTo {
		if id != "" {
			err = errors.Join(err, s.SetSystemState(ctx, committedKey(tid), string(id)))
		}
	}
	return err
}

// Before is the message after which begins what he said about a change that a turn has
// just made in a conversation. He may have said it long before that turn: before Alex
// asked back, say. So it is all since the last change from there was committed, and
// what the turn carries out at any rate. Of a long conversation it is the last most
// sentences.
func (s *Store) Before(ctx context.Context, owner string, tid domain.ThreadID, turn domain.MessageID, most int) (domain.MessageID, error) {
	last, err := s.GetSystemState(ctx, committedKey(tid))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	var from domain.MessageID
	if err = s.reader.QueryRowContext(ctx, `SELECT coalesce((SELECT id FROM messages WHERE thread_id=?1 AND rowid<=coalesce((SELECT rowid FROM messages WHERE id=?2),0)
  AND rowid<coalesce((SELECT rowid FROM messages WHERE id=?3),9e18) ORDER BY rowid DESC LIMIT 1),'')`, string(tid), last, string(turn)).Scan(&from); err != nil {
		return "", err
	}
	words, err := s.OwnersWords(ctx, owner, map[domain.ThreadID]domain.MessageID{tid: from})
	if n := len(words) - most; n > 0 {
		from = words[n-1].ID
	}
	return from, err
}
