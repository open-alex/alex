package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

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

// TriggerThread is the conversation a task last ran in, or empty before its first
// run. One the owner took over in a terminal is no longer the task's.
func (s *Store) TriggerThread(ctx context.Context, id domain.TriggerID) (domain.ThreadID, error) {
	var thread domain.ThreadID
	err := s.reader.QueryRowContext(ctx, `SELECT t.id FROM threads t JOIN chats c ON c.id=t.chat_id
 WHERE c.channel='trigger' AND c.external_chat_id='trigger:'||?
 AND COALESCE((SELECT status FROM sessions WHERE thread_id=t.id`+lastBegun+`),'')<>?
 ORDER BY rtrim(t.updated_at,'Z') DESC, t.rowid DESC LIMIT 1`, id, domain.SessionDetachedExternal).Scan(&thread)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return thread, err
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

func (s *Store) CreateTrigger(ctx context.Context, tr domain.Trigger) (domain.Trigger, error) {
	if tr.ID == "" {
		tr.ID = domain.TriggerID(domain.NewID("trg"))
	}
	if tr.NextRunAt.IsZero() {
		tr.NextRunAt = time.Now().UTC()
	}
	if tr.Mode == "" {
		tr.Mode = "new_session"
	}
	if tr.Name == "" {
		tr.Name = tr.Kind
	}
	en, pr := 0, 0
	if tr.Enabled {
		en = 1
	}
	if tr.PausedByRestore {
		pr = 1
	}
	_, err := s.writer.ExecContext(ctx,
		`INSERT INTO triggers(id, agent_id, mission_id, name, kind, schedule_expr, event_topic, prompt, tier, target_node, mode, coalesce_key, enabled, paused_by_restore, last_error, run_count, coalesced_count, next_run_at)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		string(tr.ID), string(tr.AgentID), string(tr.MissionID), tr.Name, tr.Kind, tr.ScheduleExpr, tr.EventTopic, tr.Prompt, tr.Tier, tr.TargetNode, tr.Mode, tr.CoalesceKey, en, pr, tr.LastError, tr.RunCount, tr.CoalescedCount,
		tr.NextRunAt.UTC().Format(time.RFC3339Nano),
	)
	return tr, err
}

func (s *Store) GetTrigger(ctx context.Context, id domain.TriggerID) (domain.Trigger, error) {
	var tr domain.Trigger
	var tid, aid, mid, nextRun string
	var lastRun sql.NullString
	var en, pbr int
	err := s.reader.QueryRowContext(ctx,
		`SELECT id, agent_id, mission_id, name, kind, schedule_expr, event_topic, prompt, tier, target_node, mode, coalesce_key, enabled, paused_by_restore, last_error, run_count, coalesced_count, next_run_at, last_run_at
		 FROM triggers WHERE id=?`,
		string(id),
	).Scan(&tid, &aid, &mid, &tr.Name, &tr.Kind, &tr.ScheduleExpr, &tr.EventTopic, &tr.Prompt, &tr.Tier, &tr.TargetNode, &tr.Mode, &tr.CoalesceKey, &en, &pbr, &tr.LastError, &tr.RunCount, &tr.CoalescedCount, &nextRun, &lastRun)
	if err != nil {
		return tr, err
	}
	tr.ID = domain.TriggerID(tid)
	tr.AgentID = domain.AgentID(aid)
	tr.MissionID = domain.MissionID(mid)
	tr.Enabled = en != 0
	tr.PausedByRestore = pbr != 0
	tr.NextRunAt = parseTime(nextRun)
	if lastRun.Valid && lastRun.String != "" {
		t := parseTime(lastRun.String)
		tr.LastRunAt = &t
	}
	return tr, nil
}

func (s *Store) UpdateTrigger(ctx context.Context, tr domain.Trigger) error {
	en, pr := 0, 0
	if tr.Enabled {
		en = 1
	}
	if tr.PausedByRestore {
		pr = 1
	}
	if tr.Mode == "" {
		tr.Mode = "new_session"
	}
	_, err := s.writer.ExecContext(ctx,
		`UPDATE triggers SET name=?, kind=?, schedule_expr=?, event_topic=?, prompt=?, tier=?, target_node=?, mode=?, coalesce_key=?, enabled=?, paused_by_restore=?, next_run_at=? WHERE id=?`,
		tr.Name, tr.Kind, tr.ScheduleExpr, tr.EventTopic, tr.Prompt, tr.Tier, tr.TargetNode, tr.Mode, tr.CoalesceKey, en, pr,
		tr.NextRunAt.UTC().Format(time.RFC3339Nano), string(tr.ID),
	)
	return err
}

func (s *Store) DeleteTrigger(ctx context.Context, id domain.TriggerID) error {
	_, err := s.writer.ExecContext(ctx, `DELETE FROM triggers WHERE id=?`, string(id))
	return err
}

func (s *Store) RecordTriggerExecution(ctx context.Context, id domain.TriggerID, nextRunAt time.Time, lastErr string, incRun, incCoalesced int) error {
	if incRun > 0 {
		_, err := s.writer.ExecContext(ctx,
			`UPDATE triggers SET run_count=run_count+?, coalesced_count=coalesced_count+?, last_error=?, last_run_at=?, next_run_at=? WHERE id=?`,
			incRun, incCoalesced, lastErr, nowRFC3339(), nextRunAt.UTC().Format(time.RFC3339Nano), string(id),
		)
		return err
	}
	_, err := s.writer.ExecContext(ctx,
		`UPDATE triggers SET coalesced_count=coalesced_count+?, last_error=?, next_run_at=? WHERE id=?`,
		incCoalesced, lastErr, nextRunAt.UTC().Format(time.RFC3339Nano), string(id),
	)
	return err
}

// UncountTriggerRun takes back a run whose only turn waited in line and was never
// sent. input is what it was to be sent with. Another turn with the same input is
// the one that had begun, and this one was to go on with it. The chat named after a
// task holds only what the task says, not what the owner says in its conversations.
func (s *Store) UncountTriggerRun(ctx context.Context, turn string, input domain.MessageID) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE triggers SET run_count=max(run_count-1,0) WHERE 'trigger:'||id=(
 SELECT c.external_chat_id FROM messages m JOIN chats c ON c.id=m.chat_id WHERE m.id=?1)
 AND NOT EXISTS (SELECT 1 FROM instructions WHERE json_extract(item,'$.input_message_id')=?1 AND id<>?2)`, input, turn)
	return err
}

func (s *Store) ListTriggers(ctx context.Context) ([]domain.Trigger, error) {
	rows, err := s.reader.QueryContext(ctx,
		`SELECT id, agent_id, mission_id, name, kind, schedule_expr, event_topic, prompt, tier, target_node, mode, coalesce_key, enabled, paused_by_restore, last_error, run_count, coalesced_count, next_run_at, last_run_at FROM triggers ORDER BY id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]domain.Trigger, 0)
	for rows.Next() {
		var tr domain.Trigger
		var id, aid, mid, nextRun string
		var lastRun sql.NullString
		var en, pbr int
		if err := rows.Scan(&id, &aid, &mid, &tr.Name, &tr.Kind, &tr.ScheduleExpr, &tr.EventTopic, &tr.Prompt, &tr.Tier, &tr.TargetNode, &tr.Mode, &tr.CoalesceKey, &en, &pbr, &tr.LastError, &tr.RunCount, &tr.CoalescedCount, &nextRun, &lastRun); err != nil {
			return nil, err
		}
		tr.ID = domain.TriggerID(id)
		tr.AgentID = domain.AgentID(aid)
		tr.MissionID = domain.MissionID(mid)
		tr.Enabled = en != 0
		tr.PausedByRestore = pbr != 0
		tr.NextRunAt = parseTime(nextRun)
		if lastRun.Valid && lastRun.String != "" {
			t := parseTime(lastRun.String)
			tr.LastRunAt = &t
		}
		out = append(out, tr)
	}
	return out, rows.Err()
}
