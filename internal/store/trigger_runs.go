package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/open-alex/alex/internal/domain"
)

// An occupied key retains the latest overlapping trigger. Its trailing slot
// becomes dispatchable in the same transaction as completion of the holder.
func (s *Store) ReserveTrigger(ctx context.Context, key string, id domain.TriggerID) (bool, error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO trigger_runs(key,trigger_id,state) VALUES(?,?,'reserved')`, key, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		if _, err = tx.ExecContext(ctx, `UPDATE trigger_runs SET trailing=? WHERE key=?`, id, key); err != nil {
			return false, err
		}
	}
	return n == 1, tx.Commit()
}

func releaseTriggerTx(ctx context.Context, tx *sql.Tx, key string, sid domain.SessionID) error {
	if key == "" && sid == "" {
		return nil
	}
	where := "session_id=? AND state='active'"
	match := string(sid)
	if sid == "" {
		where = "key=? AND state='reserved'"
		match = key
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM trigger_runs WHERE "+where+" AND trailing=''", match); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "UPDATE trigger_runs SET trigger_id=trailing,trailing='',session_id='',state='ready' WHERE "+where, match)
	return err
}
func (s *Store) ReleaseUnsentTrigger(ctx context.Context, key string) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err = releaseTriggerTx(ctx, tx, key, ""); err != nil {
		return err
	}
	return tx.Commit()
}

// A process that died before QueueDelivery committed never sent anything.
func (s *Store) RecoverTriggerSlots(ctx context.Context) error {
	_, err := s.writer.ExecContext(ctx, "UPDATE trigger_runs SET state='ready' WHERE state='reserved'")
	return err
}

func (s *Store) TakeReadyTrigger(ctx context.Context) (string, domain.TriggerID, error) {
	var key, id string
	err := s.writer.QueryRowContext(ctx, `UPDATE trigger_runs SET state='reserved' WHERE key=(
  SELECT key FROM trigger_runs WHERE state='ready' ORDER BY rowid LIMIT 1) RETURNING key,trigger_id`).Scan(&key, &id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil
	}
	return key, domain.TriggerID(id), err
}

func bindTrigger(ctx context.Context, tx *sql.Tx, key string, sid domain.SessionID) error {
	result, err := tx.ExecContext(ctx, `UPDATE trigger_runs SET state='active',session_id=? WHERE key=? AND state='reserved'`, sid, key)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return fmt.Errorf("trigger key no longer reserved")
	}
	return nil
}
