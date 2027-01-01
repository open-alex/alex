package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// MendHalf leaves of half an answer what stays of it, once that can be told. A
// message that is left with nothing goes, unless there are steps in it. key is where
// the wait for that is kept.
func (s *Store) MendHalf(ctx context.Context, key string, id domain.MessageID, stays func(half string) (string, bool)) (bool, error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	var content string
	var holds bool
	err = tx.QueryRowContext(ctx, `SELECT content,EXISTS(SELECT 1 FROM tool_runs WHERE message_id=m.id) OR COALESCE(attachments_json,'[]')<>'[]'
 FROM messages m WHERE id=? AND unfinished=1 AND recalled=0`, id).Scan(&content, &holds)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil // it is not kept yet
	}
	if err != nil {
		return false, err
	}
	content, ok := stays(content)
	if !ok {
		return false, nil
	}
	if content == "" && !holds {
		_, err = tx.ExecContext(ctx, `DELETE FROM messages WHERE id=?`, id)
	} else if _, err = tx.ExecContext(ctx, `UPDATE messages SET content=?,unfinished=0,token_estimate=? WHERE id=?`, content, domain.EstimateTokens(content), id); err == nil {
		if _, err = tx.ExecContext(ctx, `UPDATE messages_fts SET content=? WHERE message_id=?`, content, id); err == nil {
			err = placeHalf(ctx, tx, id, content)
		}
	}
	if err != nil {
		return false, err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM system_state WHERE key=?`, key); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// placeHalf puts what stays back above the words that cut it, if nothing that came after them is left.
func placeHalf(ctx context.Context, tx *sql.Tx, id domain.MessageID, content string) error {
	first, last, err := cutAround(ctx, tx, string(id), content)
	if err != nil || first.IsZero() {
		return err
	}
	at := first.Add(-time.Microsecond)
	if !last.IsZero() {
		at = last.Add(time.Microsecond)
	}
	_, err = tx.ExecContext(ctx, `UPDATE messages SET created_at=? WHERE id=?`, at.UTC().Format(time.RFC3339Nano), id)
	return err
}
