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
	Before string
}

// OwnersWords lists in order what he said in some conversations: from one message on,
// and after another, if they are given. What others said there and what was taken back
// is left out.
func (s *Store) OwnersWords(ctx context.Context, owner string, in []domain.ThreadID, from, after domain.MessageID) (words []Saying, err error) {
	threads, _ := json.Marshal(in)
	rows, err := s.reader.QueryContext(ctx, `SELECT m.id,m.content,
  coalesce((SELECT a.content FROM messages a WHERE a.thread_id=m.thread_id AND a.rowid<m.rowid AND a.sender_type='assistant' AND a.recalled=0 ORDER BY a.rowid DESC LIMIT 1),'')
 FROM messages m WHERE m.thread_id IN (SELECT value FROM json_each(?1)) AND m.sender_type='user' AND m.sender_id<>'handoff' AND m.recalled=0
  AND coalesce((SELECT value FROM system_state WHERE key='said-by:'||m.id),?2)=?2
  AND m.rowid>=coalesce((SELECT rowid FROM messages WHERE id=?3),0) AND m.rowid>coalesce((SELECT rowid FROM messages WHERE id=?4),0) ORDER BY m.rowid`,
		string(threads), owner, string(from), string(after))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var w Saying
		if err = rows.Scan(&w.ID, &w.Text, &w.Before); err != nil {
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

// LastSaid is the last message of anybody's in some conversations.
func (s *Store) LastSaid(ctx context.Context, in []domain.ThreadID) (id domain.MessageID, err error) {
	threads, _ := json.Marshal(in)
	err = s.reader.QueryRowContext(ctx, `SELECT coalesce((SELECT id FROM messages WHERE thread_id IN (SELECT value FROM json_each(?)) AND sender_type='user' ORDER BY rowid DESC LIMIT 1),'')`, string(threads)).Scan(&id)
	return id, err
}
