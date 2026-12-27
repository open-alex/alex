package store

import (
	"context"
	"encoding/json"

	"github.com/open-alex/alex/internal/domain"
)

// Unsay takes a sentence out of what is kept about a conversation besides its
// messages: its title, unless that was changed in the meantime, what is known
// about how it got that title, and the goal that every later turn is told.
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
		{`DELETE FROM system_state WHERE key=? AND json_extract(value,'$.to') NOT IN (SELECT title FROM threads WHERE id=?)`, []any{namedAfter + string(id), string(id)}},
		{`UPDATE sessions SET ledger_json=json_set(ledger_json,'$.objective',?) WHERE thread_id=? AND json_extract(ledger_json,'$.objective') IN (?,?)`, []any{next, string(id), title, words}},
		{`UPDATE sessions SET ledger_json=json_remove(ledger_json,'$.active_task') WHERE thread_id=? AND json_extract(ledger_json,'$.active_task')=?`, []any{string(id), words}},
	} {
		if _, err = tx.ExecContext(ctx, c.sql, c.args...); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// UnsayWaitTitle clears only the automatic title of a mission created by
// this wait. Never overwrite a renamed mission, its action, or its goal.
func (s *Store) UnsayWaitTitle(ctx context.Context, message domain.MessageID, title, replacement string) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE missions SET title=?1 WHERE title=?2 AND id=(
 SELECT w.mission_id FROM system_state r
 JOIN mission_workspace w ON w.mission_id=json_extract(nullif(r.value,''),'$.mission_id')
 WHERE r.key=?3 AND json_extract(nullif(w.control_json,''),'$.put_off')=1)`,
		replacement, title, ownerRequestKey(message, "wait"))
	return err
}

// SetAttachments leaves only these files on a message.
func (s *Store) SetAttachments(ctx context.Context, id domain.MessageID, files []domain.MessageAttachment) error {
	raw, err := json.Marshal(files)
	if err == nil {
		_, err = s.writer.ExecContext(ctx, `UPDATE messages SET attachments_json=? WHERE id=?`, string(raw), id)
	}
	return err
}
