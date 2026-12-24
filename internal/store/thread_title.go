package store

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/open-alex/alex/internal/domain"
)

const (
	namedAfter = "named-after:" // and the conversation
	titleAsked = "title-asked:" // and the conversation
	titleTries = 3
)

// AskForTitle reports whether a conversation is worth one more question for its
// title, and counts it. There are three, and none is asked twice after the same
// last message.
func (s *Store) AskForTitle(ctx context.Context, id domain.ThreadID, last domain.MessageID) (bool, error) {
	res, err := s.writer.ExecContext(ctx, `INSERT INTO system_state(key,value) VALUES(?,json_object('times',1,'upto',?))
		ON CONFLICT(key) DO UPDATE SET value=json_object('times',json_extract(value,'$.times')+1,'upto',json_extract(excluded.value,'$.upto'))
		WHERE json_extract(value,'$.times')<? AND json_extract(value,'$.upto')<>json_extract(excluded.value,'$.upto')`, titleAsked+string(id), string(last), titleTries)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// NameThread gives a conversation a title made of messages in it, in place of
// the one it had. Nothing happens if that has changed since, if the conversation
// joined a mission or if one of the messages was taken back. It keeps its place in
// the list.
func (s *Store) NameThread(ctx context.Context, id domain.ThreadID, of []domain.MessageID, from, to string) (bool, error) {
	made, err := json.Marshal(of)
	if err != nil {
		return false, err
	}
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `UPDATE threads SET title=? WHERE id=? AND title=? AND mission_id=''
		AND NOT EXISTS(SELECT 1 FROM messages WHERE recalled=1 AND id IN (SELECT value FROM json_each(?)))`, to, string(id), from, string(made))
	if err != nil {
		return false, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return false, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT OR REPLACE INTO system_state(key,value) VALUES(?,json_object('from',?,'to',?,'of',json(?)))`, namedAfter+string(id), from, to, string(made)); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// unnameThread undoes that when one of the messages is taken back.
func unnameThread(ctx context.Context, tx *sql.Tx, m domain.Message) error {
	const made = `key=? AND EXISTS(SELECT 1 FROM json_each(system_state.value,'$.of') AS o WHERE o.value=?)`
	key, id := namedAfter+string(m.ThreadID), string(m.ID)
	if _, err := tx.ExecContext(ctx, `UPDATE threads SET title=json_extract(x.value,'$.from') FROM (SELECT value FROM system_state WHERE `+made+`) x
		WHERE threads.id=? AND threads.title=json_extract(x.value,'$.to')`, key, id, string(m.ThreadID)); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM system_state WHERE `+made, key, id)
	return err
}
