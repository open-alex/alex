package store

import (
	"context"
	"database/sql"
	"encoding/json"

	"fmt"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

// The old FIFO API is now a view of the same durable instructions used by
// direct chat. The delivery state is independent of the mission decision:
// a queued turn has not crossed the node boundary, a sent one might have.
func (s *Store) migrateInstructions(ctx context.Context) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(ctx, `
 CREATE TABLE IF NOT EXISTS instructions(
   id TEXT PRIMARY KEY, source TEXT NOT NULL, mission_id TEXT NOT NULL DEFAULT '',
   item TEXT NOT NULL CHECK(json_valid(item)),
   session_id TEXT GENERATED ALWAYS AS (coalesce(json_extract(item,'$.session_id'),'')) VIRTUAL,
   node_id TEXT GENERATED ALWAYS AS (coalesce(json_extract(item,'$.node_id'),'')) VIRTUAL,
   status TEXT GENERATED ALWAYS AS (json_extract(item,'$.status')) VIRTUAL,
   delivery TEXT NOT NULL DEFAULT '', queue_json TEXT NOT NULL DEFAULT '',
   exclusive_key TEXT NOT NULL DEFAULT '', reversible INTEGER NOT NULL DEFAULT 0,
   prior_id TEXT NOT NULL DEFAULT '', coalesce_key TEXT NOT NULL DEFAULT '',
   updated_at TEXT NOT NULL
 );
 CREATE INDEX IF NOT EXISTS idx_instruction_mission ON instructions(mission_id,source,status);
 CREATE INDEX IF NOT EXISTS idx_instruction_session ON instructions(session_id,delivery);
 CREATE INDEX IF NOT EXISTS idx_instruction_node ON instructions(node_id,delivery);
 CREATE UNIQUE INDEX IF NOT EXISTS idx_instruction_resume ON instructions(prior_id) WHERE prior_id<>'';
 CREATE TABLE IF NOT EXISTS trigger_runs(
   key TEXT PRIMARY KEY, trigger_id TEXT NOT NULL, session_id TEXT NOT NULL DEFAULT '',
   state TEXT NOT NULL, trailing TEXT NOT NULL DEFAULT ''
 );`)
	if err != nil {
		return fmt.Errorf("create instructions: %w", err)
	}
	var present int
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM pragma_table_info('instructions') WHERE name='project_id'").Scan(&present); err != nil {
		return err
	}
	if present == 0 {
		if _, err = tx.ExecContext(ctx, "ALTER TABLE instructions ADD COLUMN project_id TEXT NOT NULL DEFAULT ''"); err != nil {
			return err
		}
	}
	// Keep the old snapshot available for downgrade. Never read from it
	// again once migrated, including on restart after restore.
	if _, err = tx.ExecContext(ctx, `INSERT INTO instructions(id,source,mission_id,item,updated_at)
   SELECT json_extract(e.value,'$.id'),'mission',m.id,e.value,?
   FROM missions m JOIN system_state s ON s.key='mission_mailbox:'||m.id
   JOIN json_each(s.value) e
   WHERE NOT EXISTS(SELECT 1 FROM system_state WHERE key='instructions_migrated')
   ORDER BY m.id,e.key ON CONFLICT(id) DO NOTHING`, nowRFC3339()); err != nil {
		return fmt.Errorf("import instructions: %w", err)
	}
	if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO system_state(key,value) VALUES('instructions_migrated','1')"); err != nil {
		return err
	}
	return tx.Commit()
}

type instructionReader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func readMailbox(ctx context.Context, r instructionReader, mid domain.MissionID) ([]MissionMailboxItem, error) {
	rows, err := r.QueryContext(ctx, `SELECT item FROM instructions WHERE source='mission' AND mission_id=? ORDER BY rowid`, mid)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	items := []MissionMailboxItem{}
	for rows.Next() {
		var raw string
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		var it MissionMailboxItem
		if err = json.Unmarshal([]byte(raw), &it); err != nil {
			return nil, err
		}
		items = append(items, it)
	}
	return items, rows.Err()
}

func loadMailboxTx(ctx context.Context, tx *sql.Tx, mid domain.MissionID) ([]MissionMailboxItem, error) {
	return readMailbox(ctx, tx, mid)
}

func saveMailboxTx(ctx context.Context, tx *sql.Tx, mid domain.MissionID, items []MissionMailboxItem) error {
	for _, it := range items {
		if it.ID == "" || it.MissionID != mid {
			return fmt.Errorf("invalid instruction identity")
		}
		raw, err := json.Marshal(it)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO instructions(id,source,mission_id,item,updated_at) VALUES(?,'mission',?,?,?)
    ON CONFLICT(id) DO UPDATE SET item=excluded.item,updated_at=excluded.updated_at
    WHERE instructions.source='mission' AND instructions.mission_id=excluded.mission_id AND instructions.item<>excluded.item`, it.ID, mid, string(raw), nowRFC3339())
		if err != nil {
			return err
		}
	}
	return nil
}

// Delivery contains only the references required to reconcile a turn.
// Payload, when present, is an unsent queue entry. It is cleared before I/O.
type Delivery struct {
	ProjectID    string
	Item         MissionMailboxItem
	Source       string
	State        string
	Payload      string
	ExclusiveKey string
	Reversible   bool
	PriorID      string
	CoalesceKey  string
}

func (s *Store) QueueDelivery(ctx context.Context, d Delivery) error {
	it := d.Item
	if it.ID == "" || it.SessionID == "" || it.NodeID == "" || it.ThreadID == "" || it.InputID == "" {
		return fmt.Errorf("delivery missing identity")
	}
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if d.Source == "chat" {
		it.Status = "in_flight"
		it.EnqueuedAt = time.Now().UTC()
		raw, err := json.Marshal(it)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO instructions(id,source,mission_id,item,updated_at) VALUES(?,'chat',?,?,?)`, it.ID, it.MissionID, string(raw), nowRFC3339()); err != nil {
			return err
		}
	}
	res, err := tx.ExecContext(ctx, `UPDATE instructions SET delivery='queued',project_id=?,queue_json=?,exclusive_key=?,reversible=?,prior_id=?,coalesce_key=?,updated_at=?,
  item=CASE WHEN ?<>'' THEN json_set(item,'$.project_scope',?) ELSE item END
  WHERE id=? AND session_id=? AND node_id=? AND source=? AND delivery='' AND status='in_flight'`, d.ProjectID, d.Payload, d.ExclusiveKey, d.Reversible, d.PriorID, d.CoalesceKey, nowRFC3339(), it.ProjectScope, it.ProjectScope, it.ID, it.SessionID, it.NodeID, d.Source)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return fmt.Errorf("instruction already dispatched or not bound")
	}
	if d.CoalesceKey != "" {
		if err = bindTrigger(ctx, tx, d.CoalesceKey, it.SessionID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Claim before send. After this transition the original command must never
// be sent again on the basis of missing acknowledgement alone.
func (s *Store) ClaimDelivery(ctx context.Context, id string) error {
	r, err := s.writer.ExecContext(ctx, `UPDATE instructions SET delivery='sent',queue_json='',updated_at=? WHERE id=? AND delivery='queued' AND status='in_flight'`, nowRFC3339(), id)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n != 1 {
		var stopped bool
		if err = s.reader.QueryRowContext(ctx, `SELECT json_extract(item,'$.stop_requested_at') IS NOT NULL FROM instructions WHERE id=?`, id).Scan(&stopped); err == nil && stopped {
			return ErrStopped
		}
		return fmt.Errorf("delivery %s is no longer queued", id)
	}
	return nil
}

// ErrStopped means the owner's stop reached a queued turn before its dispatch.
var ErrStopped = say.Errorf("已停止，这一轮没有开始")

// RequestStop leaves the owner's stop on a turn until that turn ends, across
// restarts. The same write claims a queued turn, so it can no longer be sent.
// It returns sql.ErrNoRows when the turn has ended already.
func (s *Store) RequestStop(ctx context.Context, id string, at time.Time) (unsent bool, err error) {
	for _, state := range []string{"queued", "sent"} {
		res, err := s.writer.ExecContext(ctx, `UPDATE instructions SET delivery='sent',queue_json='',updated_at=?,item=json_set(item,'$.stop_requested_at',?)
 WHERE id=? AND delivery=? AND status='in_flight'`, nowRFC3339(), at.UTC().Format(time.RFC3339Nano), id, state)
		if err != nil {
			return false, err
		}
		if n, _ := res.RowsAffected(); n == 1 {
			return state == "queued", nil
		}
	}
	return false, sql.ErrNoRows
}

func (s *Store) ClearStop(ctx context.Context, id string) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE instructions SET item=json_remove(item,'$.stop_requested_at'),updated_at=? WHERE id=? AND status='in_flight'`, nowRFC3339(), id)
	return err
}

// LiveTurns lists what a conversation still has queued or running, or every
// conversation if tid is empty. A lost dispatch can stay "sent" for good, so
// its session has the last word. One that hit a limit counts until its delivery
// is settled: another executor may be taking it over.
func (s *Store) LiveTurns(ctx context.Context, tid domain.ThreadID) ([]Delivery, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT i.item,i.source,i.delivery FROM sessions s JOIN instructions i ON i.session_id=s.id
 WHERE (?1='' OR s.thread_id=?1) AND i.delivery IN ('queued','sent') AND i.status='in_flight'
 AND (i.delivery='queued' OR s.status IN ('starting','running','waiting_approval','paused_quota') OR json_extract(i.item,'$.stop_requested_at') IS NOT NULL)
 AND NOT EXISTS (SELECT 1 FROM instructions n WHERE n.session_id=s.id AND n.delivery='sent' AND n.status='in_flight' AND n.rowid>i.rowid)
 ORDER BY i.rowid`, tid)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var list []Delivery
	for rows.Next() {
		var raw string
		var d Delivery
		if err = rows.Scan(&raw, &d.Source, &d.State); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(raw), &d.Item); err != nil {
			return nil, err
		}
		list = append(list, d)
	}
	return list, rows.Err()
}

// StopState reports whether the owner stopped the turn a session is ending,
// and whether that ending was settled before.
func (s *Store) StopState(ctx context.Context, sid domain.SessionID, id string) (requested, settled bool, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM instructions WHERE session_id=? AND delivery='sent' AND json_extract(item,'$.stop_requested_at') IS NOT NULL),
 EXISTS(SELECT 1 FROM instructions WHERE id=? AND delivery='interrupted')`, sid, id).Scan(&requested, &settled)
	return requested, settled, err
}

func (s *Store) SettleDelivery(ctx context.Context, id string, sid domain.SessionID, status string) error {
	if id == "" {
		return nil
	}
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `UPDATE instructions SET delivery=?,queue_json='',updated_at=?,
	item=CASE WHEN source='chat' THEN json_set(item,'$.status',?,'$.processed_at',?) ELSE item END
	WHERE session_id=? AND delivery IN ('queued','sent','needs_review') AND (id=? OR json_extract(item,'$.stop_requested_at') IS NOT NULL)`, status, nowRFC3339(), status, nowRFC3339(), sid, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 && status != "needs_review" {
		if err = releaseTriggerTx(ctx, tx, "", sid); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) LinkChatReply(ctx context.Context, id string, sid domain.SessionID, mid domain.MessageID) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE instructions SET item=json_set(item,'$.reply_message_id',?),updated_at=? WHERE id=? AND session_id=? AND source='chat' AND delivery='sent'`, mid, nowRFC3339(), id, sid)
	return err
}

func (s *Store) OpenDeliveries(ctx context.Context) ([]Delivery, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT item,source,delivery,queue_json,exclusive_key,reversible,prior_id,coalesce_key,project_id FROM instructions
 WHERE delivery IN ('queued','sent') AND status='in_flight' ORDER BY rowid`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var list []Delivery
	for rows.Next() {
		var raw string
		var d Delivery
		if err = rows.Scan(&raw, &d.Source, &d.State, &d.Payload, &d.ExclusiveKey, &d.Reversible, &d.PriorID, &d.CoalesceKey, &d.ProjectID); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(raw), &d.Item); err != nil {
			return nil, err
		}
		list = append(list, d)
	}
	return list, rows.Err()
}

// Bind only an actual CLI reference acknowledged by the node. Absence of a
// receipt or an older protocol peer is not evidence that retrying is safe.
func (s *Store) EnableContinuation(ctx context.Context, id string, sid domain.SessionID) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE instructions SET reversible=1 WHERE id=? AND session_id=? AND prior_id='' AND delivery='sent'`, id, sid)
	return err
}

// ContinueDelivery consumes one checkpoint atomically. A new ID is allowed
// once, and only while neither a reply, a stop, human approval nor a newer input
// has appeared. Restored backups are deliberately excluded.
func (s *Store) ContinueDelivery(ctx context.Context, d Delivery, nextID string) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	old := d.Item
	now := time.Now().UTC()
	result, err := tx.ExecContext(ctx, `UPDATE instructions SET delivery='interrupted',updated_at=?,
 item=json_set(item,'$.status','interrupted','$.processed_at',?)
 WHERE id=? AND session_id=? AND delivery='sent' AND reversible=1 AND prior_id='' AND status='in_flight'
 AND COALESCE(json_extract(item,'$.reply_message_id'),'')='' AND json_extract(item,'$.stop_requested_at') IS NULL
 AND NOT EXISTS (SELECT 1 FROM approvals WHERE session_id=?)
 AND NOT EXISTS (SELECT 1 FROM tool_runs WHERE session_id=? AND message_id='' AND kind NOT IN ('thinking','search')
   AND NOT (kind='file' AND tool IN ('Read','Glob')))
 AND EXISTS (SELECT 1 FROM sessions WHERE id=? AND status='running' AND cli_session_ref<>'')
 AND ?=(SELECT id FROM messages WHERE thread_id=? AND (sender_type='user' OR (sender_type='system' AND sender_id='hub-control')) AND recalled=0 ORDER BY rowid DESC LIMIT 1)`, nowRFC3339(), now.Format(time.RFC3339Nano), old.ID, old.SessionID, old.SessionID, old.SessionID, old.SessionID, old.InputID, old.ThreadID)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return fmt.Errorf("continuation is not safe")
	}
	if old.MissionID != "" {
		var status string
		var rev int
		if err = tx.QueryRowContext(ctx, "SELECT status,current_revision_no FROM missions WHERE id=?", old.MissionID).Scan(&status, &rev); err != nil {
			return err
		}
		if status != string(domain.MissionActive) || old.Advance != nil && (old.Advance.State == "paused" || old.Advance.Revision != rev) {
			return fmt.Errorf("mission has changed")
		}
	}
	next := old
	next.ID = nextID
	next.CommandID = nextID
	next.RequestID = ""
	next.RequestHash = ""
	next.EnqueuedAt = now
	next.StartedAt = &now
	b, err := json.Marshal(next)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO instructions(id,source,mission_id,item,delivery,exclusive_key,prior_id,coalesce_key,updated_at,project_id)
 VALUES(?,?,?,?,'sent',?,?,?,?,?)`, nextID, d.Source, next.MissionID, string(b), d.ExclusiveKey, old.ID, d.CoalesceKey, nowRFC3339(), d.ProjectID); err != nil {
		return err
	}
	return tx.Commit()
}
