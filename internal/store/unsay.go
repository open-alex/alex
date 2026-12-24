package store

import (
	"context"
	"encoding/json"

	"github.com/open-alex/alex/internal/domain"
)

// Unsay takes a sentence out of what is kept about a conversation besides its
// messages: its title, unless that was changed in the meantime, and the goal
// that every later turn is told.
func (s *Store) Unsay(ctx context.Context, id domain.ThreadID, words, title, next string) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, c := range []struct {
		sql  string
		args []any
	}{
		{`UPDATE threads SET title=? WHERE id=? AND title=?`, []any{next, string(id), title}},
		{`UPDATE sessions SET ledger_json=json_set(ledger_json,'$.objective',?) WHERE thread_id=? AND json_extract(ledger_json,'$.objective') IN (?,?)`, []any{next, string(id), title, words}},
		{`UPDATE sessions SET ledger_json=json_remove(ledger_json,'$.active_task') WHERE thread_id=? AND json_extract(ledger_json,'$.active_task')=?`, []any{string(id), words}},
	} {
		if _, err = tx.ExecContext(ctx, c.sql, c.args...); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SetAttachments leaves only these files on a message.
func (s *Store) SetAttachments(ctx context.Context, id domain.MessageID, files []domain.MessageAttachment) error {
	raw, err := json.Marshal(files)
	if err == nil {
		_, err = s.writer.ExecContext(ctx, `UPDATE messages SET attachments_json=? WHERE id=?`, string(raw), id)
	}
	return err
}
