package store

import (
	"context"
	"database/sql"

	"github.com/open-alex/alex/internal/domain"
)

const namedAfter = "named-after:" // and the message

// NameThread gives a conversation a title made of a message in it, in place of
// the one it had. Nothing happens if that has changed since, if the conversation
// joined a mission or if the message was taken back. It keeps its place in the list.
func (s *Store) NameThread(ctx context.Context, m domain.Message, from, to string) (bool, error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `UPDATE threads SET title=? WHERE id=? AND title=? AND mission_id=''
		AND EXISTS(SELECT 1 FROM messages WHERE id=? AND recalled=0)`, to, string(m.ThreadID), from, string(m.ID))
	if err != nil {
		return false, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return false, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT OR REPLACE INTO system_state(key,value) VALUES(?,json_object('from',?,'to',?))`, namedAfter+string(m.ID), from, to); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// unnameThread undoes that for a message that is taken back.
func unnameThread(ctx context.Context, tx *sql.Tx, m domain.Message) error {
	key := namedAfter + string(m.ID)
	if _, err := tx.ExecContext(ctx, `UPDATE threads SET title=json_extract(x.value,'$.from') FROM system_state x
		WHERE x.key=? AND threads.id=? AND threads.title=json_extract(x.value,'$.to')`, key, string(m.ThreadID)); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM system_state WHERE key=?`, key)
	return err
}
