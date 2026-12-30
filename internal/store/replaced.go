package store

import (
	"context"
	"database/sql"

	"github.com/open-alex/alex/internal/domain"
)

// ReplaceFrom puts a sentence aside that the owner has written anew, together
// with everything that came after it in the conversation. It stays on record, but
// nothing reads it any more: it counts as recalled, and no list has it. The steps
// of a turn that never got to answer go along with the sentence itself.
//
// by is what the new sentence is called.
func (s *Store) ReplaceFrom(ctx context.Context, tid domain.ThreadID, from, by domain.MessageID) error {
	return s.inOneGo(ctx, func(tx *sql.Tx) error {
		var row int64
		var at string
		if err := tx.QueryRowContext(ctx, `SELECT rowid,created_at FROM messages WHERE id=? AND thread_id=? AND sender_type='user' AND recalled=0`, from, tid).Scan(&row, &at); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE tool_runs SET message_id=?1 WHERE thread_id=?2 AND message_id='' AND rtrim(started_at,'Z')>=rtrim(?3,'Z')`, from, tid, at); err != nil {
			return err
		}
		// One that was recalled before keeps that, see RestoreReplaced.
		_, err := tx.ExecContext(ctx, `UPDATE messages SET replaced_by=?1||iif(recalled,'/recalled',''),recalled=1 WHERE thread_id=?2 AND rowid>=?3 AND replaced_by=''`, by, tid, row)
		return err
	})
}

// RestoreReplaced takes that back, for a new sentence that did not get out.
func (s *Store) RestoreReplaced(ctx context.Context, tid domain.ThreadID, from, by domain.MessageID) error {
	return s.inOneGo(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE tool_runs SET message_id='' WHERE thread_id=? AND message_id=?`, tid, from); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE messages SET recalled=(replaced_by<>?1),replaced_by='' WHERE thread_id=?2 AND replaced_by IN (?1,?1||'/recalled')`, by, tid)
		return err
	})
}
