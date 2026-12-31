package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

const UndeliveredSender = "hub-undelivered"

// Notification is present only when a sender explicitly requested an informational turn.
// The prior state is captured when that turn starts, not when the sentence queues.
type Notification struct {
	From    domain.ThreadID      `json:"from"`
	Status  string               `json:"status,omitempty"`
	Session domain.SessionStatus `json:"session,omitempty"`
	Slot    domain.SlotState     `json:"slot,omitempty"`
	At      time.Time            `json:"at,omitempty"`
}

func (s *Store) NotificationTurn(ctx context.Context, sid domain.SessionID, id string) (it MissionMailboxItem, err error) {
	var raw string
	err = s.reader.QueryRowContext(ctx, `SELECT item FROM instructions WHERE session_id=?1 AND source='chat'
 AND id=coalesce(nullif(?2,''),(SELECT id FROM instructions WHERE session_id=?1 AND delivery='sent' ORDER BY rowid DESC LIMIT 1))
 AND json_extract(item,'$.notification') IS NOT NULL`, sid, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return it, nil
	}
	if err == nil {
		err = json.Unmarshal([]byte(raw), &it)
	}
	return it, err
}

// MissNotification keeps the failed delivery for diagnostics, outside the work list.
// The two receipts and the state of the prior work must become visible together.
func (s *Store) MissNotification(ctx context.Context, it MissionMailboxItem, text string) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	n := it.Notification
	th, err := readThread(ctx, tx, it.ThreadID)
	if err != nil {
		return err
	}
	if it.ID != "" {
		res, err := tx.ExecContext(ctx, `UPDATE instructions SET delivery='undelivered',queue_json='',item=json_set(item,'$.status','failed','$.processed_at',?),updated_at=?
 WHERE id=? AND session_id=? AND delivery IN ('sent','queued','needs_review')`, nowRFC3339(), nowRFC3339(), it.ID, it.SessionID)
		if err != nil {
			return err
		}
		if count, _ := res.RowsAffected(); count == 0 {
			return nil
		}
		// A late device event cannot move a newer turn back to the old state.
		res, err = tx.ExecContext(ctx, `UPDATE sessions SET status=? WHERE id=? AND status<>'detached_external'
 AND NOT EXISTS(SELECT 1 FROM instructions WHERE session_id=? AND rowid>(SELECT rowid FROM instructions WHERE id=?))`, n.Session, it.SessionID, it.SessionID, it.ID)
		if err != nil {
			return err
		}
		if count, _ := res.RowsAffected(); count != 0 {
			if _, err = tx.ExecContext(ctx, setThreadState, n.Slot, n.Status, n.At.UTC().Format(time.RFC3339Nano), it.SessionID); err != nil {
				return err
			}
		}
	}
	if _, err = tx.ExecContext(ctx, `UPDATE instructions SET item=json_set(item,'$.status','dropped'),queue_json='',updated_at=?
 WHERE source='followup' AND json_extract(item,'$.message')=? AND status IN ('held','sending','sent')`, nowRFC3339(), it.InputID); err != nil {
		return err
	}
	var by, content string
	err = tx.QueryRowContext(ctx, `SELECT sender_id,content FROM messages WHERE id=? AND thread_id=?`, it.InputID, it.ThreadID).Scan(&by, &content)
	prefix := say.T("通知没送到")
	switch {
	case errors.Is(err, sql.ErrNoRows):
		content = text
		_, err = appendMessage(ctx, tx, domain.Message{ID: it.InputID, ThreadID: th.ID, ChatID: th.ChatID, SenderType: "system", SenderID: UndeliveredSender, Direction: "internal", Content: prefix + " · " + text})
	case err != nil:
		return err
	case by == UndeliveredSender:
		return tx.Commit()
	default:
		_, err = tx.ExecContext(ctx, `UPDATE messages SET sender_type='system',sender_id=?,direction='internal',content=? WHERE id=?`, UndeliveredSender, prefix+" · "+content, it.InputID)
	}
	if err != nil {
		return err
	}
	if n.From != it.ThreadID {
		from, err := readThread(ctx, tx, n.From)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil {
			_, words, ok := strings.Cut(content, "\n\n")
			if !ok {
				words = content
			}
			_, err = appendMessage(ctx, tx, domain.Message{ThreadID: from.ID, ChatID: from.ChatID, SenderType: "system", SenderID: UndeliveredSender, Direction: "internal", Content: say.T("给《%s》的通知没送到", th.Title) + "\n\n" + words})
			if err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}
