package store

import (
	"context"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// DeskRemainder belongs to a turn, never to the current topic or goal.
type DeskRemainder struct {
	ID, Kind, Title string
	Thread          domain.ThreadID
	Input           domain.MessageID
	At              time.Time
}

const wrapKey = "desk-wrap:"

// RecordWrap is additive. An empty report accounts for this turn only. A
// replay cannot reopen an item the owner has already put away.
func (s *Store) RecordWrap(ctx context.Context, tid domain.ThreadID, turn SpokenTurn, items []DeskRemainder) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO system_state(key,value) VALUES(?,'1')", wrapKey+turn.Command); err != nil {
		return err
	}
	for _, item := range items {
		id := "rem_" + domain.ComputeHash(turn.Command, item.Title)[:26]
		if _, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO desk_remainders(id,thread_id,input,turn,kind,title,created_at)
    VALUES(?,?,?,?,?,?,?)`, id, tid, turn.Message, turn.Command, item.Kind, item.Title, nowRFC3339()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// MissingWrap is only called at a live turn boundary. No scan of earlier
// replies, and no second row when a choice or a real wake holds the work.
func (s *Store) MissingWrap(ctx context.Context, tid domain.ThreadID, turn SpokenTurn, title string) error {
	_, err := s.writer.ExecContext(ctx, `INSERT OR IGNORE INTO desk_remainders(id,thread_id,input,turn,kind,title,created_at)
 SELECT ?,?,?,?,'missing',?,? WHERE NOT EXISTS (SELECT 1 FROM system_state WHERE key=?)
 AND NOT EXISTS (SELECT 1 FROM owner_choices WHERE turn=?)`,
		"rem_"+domain.ComputeHash(turn.Command)[:26], tid, turn.Message, turn.Command, title, nowRFC3339(), wrapKey+turn.Command, turn.Command)
	return err
}

func (s *Store) DeskRemainders(ctx context.Context) ([]DeskRemainder, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT d.id,d.thread_id,d.input,d.kind,d.title,d.created_at
 FROM desk_remainders d JOIN threads t ON d.thread_id=t.id
 WHERE d.closed='' AND t.archived_at='' AND `+hisOwn)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var items []DeskRemainder
	for rows.Next() {
		var d DeskRemainder
		var at string
		if err = rows.Scan(&d.ID, &d.Thread, &d.Input, &d.Kind, &d.Title, &at); err != nil {
			return nil, err
		}
		d.At = parseTime(at)
		items = append(items, d)
	}
	return items, rows.Err()
}

func (s *Store) SettleRemainder(ctx context.Context, tid domain.ThreadID, id, action string) error {
	if action != "complete" && action != "shelve" {
		return ErrStaleControl
	}
	res, err := s.writer.ExecContext(ctx, `UPDATE desk_remainders SET closed=? WHERE id=? AND thread_id=? AND closed=''
 AND EXISTS(SELECT 1 FROM threads t WHERE t.id=desk_remainders.thread_id AND t.archived_at='' AND `+hisOwn+`)`, action, id, tid)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrStaleControl
	}
	return nil
}
