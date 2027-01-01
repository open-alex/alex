package store

import (
	"context"
	"database/sql"

	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

var ErrMissionReview = say.Errorf("事项有未核对的执行记录，请先核对结果")

// The mailbox ID is the stable wire command ID. Bind it before the command
// can reach a node, including turns waiting in the in-memory slot queue.
func (s *Store) BindMissionRun(ctx context.Context, mid domain.MissionID, id string, th domain.ThreadID, sid domain.SessionID, node domain.NodeID, input domain.MessageID) error {
	return s.editRun(ctx, mid, id, func(it *MissionMailboxItem) error {
		if it.Status != "in_flight" || it.CommandID != "" {
			return say.Errorf("指令已派发或不在执行中")
		}
		it.CommandID = id
		it.ThreadID = th
		it.SessionID = sid
		it.NodeID = node
		it.InputID = input
		return nil
	})
}

func (s *Store) editRun(ctx context.Context, mid domain.MissionID, id string, edit func(*MissionMailboxItem) error) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := editRunTx(ctx, tx, mid, id, edit); err != nil {
		return err
	}
	return tx.Commit()
}

func editRunTx(ctx context.Context, tx *sql.Tx, mid domain.MissionID, id string, edit func(*MissionMailboxItem) error) error {
	items, err := loadMailboxTx(ctx, tx, mid)
	if err != nil {
		return err
	}
	for i := range items {
		if items[i].ID != id {
			continue
		}
		if err := edit(&items[i]); err != nil {
			return err
		}
		if items[i].Status == "needs_review" || items[i].Status == "reviewed" {
			if err := blockAdvanceTask(ctx, tx, items[i], items[i].Error); err != nil {
				return err
			}
		}
		if err := saveMailboxTx(ctx, tx, mid, items); err != nil {
			return err
		}
		return nil
	}
	return sql.ErrNoRows
}

// A completed CLI session can have many turns. Do not infer the reply from
// timestamps or from the last message on a thread. last is what the executor said
// last: the message also has what came before it.
func (s *Store) LinkMissionReply(ctx context.Context, mid domain.MissionID, id string, sid domain.SessionID, msg domain.MessageID, last string) error {
	return s.editRun(ctx, mid, id, func(it *MissionMailboxItem) error {
		if it.SessionID != sid || it.CommandID != id {
			return say.Errorf("执行记录与会话不匹配")
		}
		it.ReplyID, it.LastAnswer = msg, len(last)
		return nil
	})
}

func (s *Store) MissionReply(ctx context.Context, it MissionMailboxItem) string {
	text, _ := s.MissionReplyPreview(ctx, it)
	return text
}

// MissionReplyPreview reads the original completeness flags with the exact
// receipt. Even a short, syntactically valid table can end in a missing row.
func (s *Store) MissionReplyPreview(ctx context.Context, it MissionMailboxItem) (string, bool) {
	if it.ReplyID == "" {
		return "", false
	}
	var content string
	var incomplete bool
	if err := s.reader.QueryRowContext(ctx, `SELECT content, truncated OR unfinished FROM messages
 WHERE id=? AND session_id=? AND thread_id=? AND recalled=0 AND sender_type='assistant'`, it.ReplyID, it.SessionID, it.ThreadID).Scan(&content, &incomplete); err != nil {
		return "", false
	}
	return RedactAndBoundPreview(content, 1200), incomplete
}

// Settlement and the three-failure guard share a commit. A duplicate
// terminal event cannot increment the counter twice.
func (s *Store) SettleMissionRun(ctx context.Context, mid domain.MissionID, id, status, reason string, limit int) (int, bool, error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return 0, false, err
	}
	defer func() { _ = tx.Rollback() }()
	items, err := loadMailboxTx(ctx, tx, mid)
	if err != nil {
		return 0, false, err
	}
	for i := range items {
		it := &items[i]
		if it.ID != id {
			continue
		}
		if it.Status != "in_flight" && it.Status != "needs_review" {
			return 0, false, say.Errorf("指令已结算")
		}
		now := time.Now().UTC()
		uncertain := it.Status == "needs_review"
		it.ProcessedAt = &now
		it.Status = status
		if status == "interrupted" {
			// The owner's own stop says nothing about the goal or the executor.
			if it.Advance != nil {
				it.Advance.State, it.Advance.Summary = "paused", say.T("你停止了这一步")
				if err = blockAdvanceTask(ctx, tx, *it, it.Advance.Summary); err != nil {
					return 0, false, err
				}
			}
			if err = saveMailboxTx(ctx, tx, mid, items); err != nil {
				return 0, false, err
			}
			return 0, false, tx.Commit()
		}
		it.Error = reason
		if it.Advance != nil {
			items, err = settleAdvance(ctx, tx, items, i, uncertain)
			if err != nil {
				return 0, false, err
			}
		}
		if err = saveMailboxTx(ctx, tx, mid, items); err != nil {
			return 0, false, err
		}
		if it.Others {
			if err = tx.Commit(); err != nil {
				return 0, false, err
			}
			n, err := s.GetMissionFailureCount(ctx, mid)
			return n, false, err
		}
		n, paused, err := recordMissionOutcomeTx(ctx, tx, mid, status == "failed", limit)
		if err != nil {
			return 0, false, err
		}
		return n, paused, tx.Commit()
	}
	return 0, false, sql.ErrNoRows
}

func (s *Store) MarkMissionUnknown(ctx context.Context, mid domain.MissionID, id string) error {
	return s.editRun(ctx, mid, id, markUnknown)
}

func markUnknown(it *MissionMailboxItem) error {
	if it.Status != "in_flight" {
		return say.Errorf("指令状态已变更")
	}
	if it.Advance != nil {
		it.Advance.State = "needs_review"
	}
	it.Status = "needs_review"
	it.Error = say.T("设备执行结果未确认，已阻止自动重发")
	return nil
}

// Reviewing acknowledges the uncertainty, it never retries the old action.
func (s *Store) ReviewMissionRun(ctx context.Context, mid domain.MissionID, id string) error {
	return s.EndMissionReview(ctx, mid, id, say.T("已人工核对，未自动重发"))
}

// EndMissionReview is for whoever else has found out. note says what.
func (s *Store) EndMissionReview(ctx context.Context, mid domain.MissionID, id, note string) error {
	return s.editRun(ctx, mid, id, func(it *MissionMailboxItem) error {
		if it.Status != "needs_review" {
			return say.Errorf("该指令已处理或仍在执行")
		}
		now := time.Now().UTC()
		it.ProcessedAt = &now
		if it.Advance != nil {
			it.Advance.State = "paused"
			it.Advance.Summary = say.T("已核对，待本人决定是否继续")
		}
		it.Status = "reviewed"
		it.Error = note
		return nil
	})
}

// GiveUpRun ends a step that never got out or whose outcome nobody knows. Only
// for one that cannot have changed anything.
func (s *Store) GiveUpRun(ctx context.Context, mid domain.MissionID, id string) error {
	return s.editRun(ctx, mid, id, func(it *MissionMailboxItem) error {
		if it.Status != "pending" && it.Status != "needs_review" {
			return say.Errorf("指令状态已变更")
		}
		now := time.Now().UTC()
		it.ProcessedAt, it.Status = &now, "failed"
		return nil
	})
}

// ReturnRun puts a step back that never left for a device. What it takes to send
// it is worked out again then.
func (s *Store) ReturnRun(ctx context.Context, id string) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err = tx.ExecContext(ctx, `DELETE FROM messages WHERE id=(SELECT json_extract(item,'$.input_message_id') FROM instructions WHERE id=? AND source='mission' AND delivery='queued')`, id); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE instructions SET delivery='',queue_json='',exclusive_key='',updated_at=?,
  item=json_remove(json_set(item,'$.status','pending'),'$.command_id','$.session_id','$.node_id','$.input_message_id','$.started_at')
  WHERE id=? AND source='mission' AND delivery='queued'`, nowRFC3339(), id); err != nil {
		return err
	}
	return tx.Commit()
}

// MissionBusy tells whether anything is being done for a mission. What others
// asked in its conversation is not.
func (s *Store) MissionBusy(ctx context.Context, mid domain.MissionID) (busy bool, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM instructions WHERE mission_id=?1 AND json_extract(item,'$.others') IS NULL AND (status='in_flight' OR delivery IN ('queued','sent')))
 OR EXISTS(SELECT 1 FROM threads t WHERE t.mission_id=?1 AND t.status IN ('starting','running','queued','waiting_approval') AND NOT `+TheirTurn+`)`, string(mid)).Scan(&busy)
	return busy, err
}

func (s *Store) MailboxMissions(ctx context.Context) ([]domain.MissionID, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT DISTINCT mission_id FROM instructions WHERE source='mission' AND status IN ('in_flight','pending','needs_review')`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var ids []domain.MissionID
	for rows.Next() {
		var id domain.MissionID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// A restored snapshot may predate a real dispatch, even for "pending" rows.
// Never resume these instructions automatically on the replacement Hub.
func quarantineRestoredRuns(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, `UPDATE instructions SET delivery='needs_review',queue_json='',
		item=CASE WHEN source='chat' THEN json_set(item,'$.status','needs_review','$.restored',json('true')) ELSE item END
		WHERE delivery IN ('queued','sent'); DELETE FROM trigger_runs`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE instructions SET item=json_set(item,'$.status','unsent','$.error',?) WHERE source='followup' AND status IN ('held','sending')`, say.Later("这是从备份恢复的，可能已经发过")); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE system_state SET value=json_set(value,'$.run.why',?) WHERE key>=? AND key<?
		AND json_type(value,'$.run')='object' AND json_extract(value,'$.run.ended') IS NULL AND json_extract(value,'$.run.why') IS NULL`, say.T("这是从备份恢复的，不再接着做"), coverageKey(""), coverageKey("~")); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id FROM missions`)
	if err != nil {
		return err
	}
	var ids []domain.MissionID
	for rows.Next() {
		var id domain.MissionID
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, mid := range ids {
		items, err := loadMailboxTx(ctx, tx, mid)
		if err != nil {
			return err
		}
		changed := false
		for i := range items {
			if items[i].Status == "pending" || items[i].Status == "in_flight" || items[i].Status == "needs_review" {
				items[i].Status = "needs_review"
				items[i].Error = say.T("由备份恢复，执行结果需人工核对")
				items[i].Restored = true
				if items[i].Advance != nil {
					items[i].Advance.State = "needs_review"
					if err := blockAdvanceTask(ctx, tx, items[i], items[i].Error); err != nil {
						return err
					}
				}
				changed = true
			}
		}
		if changed {
			if err := saveMailboxTx(ctx, tx, mid, items); err != nil {
				return err
			}
		}
	}
	return nil
}

// relayMission moves one owner instruction between sessions in the queue
// transaction. Its FIFO position, request ID and decision remain unchanged.
// A stop, a stale terminal event or a second claimant cannot move it again.
func relayMission(ctx context.Context, tx *sql.Tx, d Delivery) error {
	it := d.Item
	if d.ProjectID != "" {
		return ErrStaleControl
	}
	res, err := tx.ExecContext(ctx, `UPDATE instructions SET delivery='',item=json_remove(json_set(item,
 '$.session_id',?1,'$.quota_command',?2),'$.reply_message_id','$.last_answer','$.started_at')
 WHERE id=?3 AND source='mission' AND mission_id=?4 AND session_id=?5 AND node_id=?6
 AND status='in_flight' AND delivery='sent' AND files='' AND project_id=''
 AND json_extract(item,'$.input_message_id')=?7 AND json_extract(item,'$.thread_id')=?8
 AND json_extract(item,'$.stop_requested_at') IS NULL AND json_extract(item,'$.owner_entry')<>''
 AND EXISTS(SELECT 1 FROM sessions WHERE id=?5 AND status IN ('paused_quota','failed'))
 AND EXISTS(SELECT 1 FROM missions WHERE id=?4 AND status=?9)`,
		it.SessionID, domain.NewID("mbx"), it.ID, it.MissionID, d.From, it.NodeID, it.InputID, it.ThreadID, domain.MissionActive)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrStaleControl
	}
	return nil
}
