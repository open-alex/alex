package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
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
 CREATE INDEX IF NOT EXISTS idx_instruction_live ON instructions(status) WHERE status='in_flight';
 CREATE INDEX IF NOT EXISTS idx_followup_live ON instructions(status) WHERE source='followup';
 CREATE UNIQUE INDEX IF NOT EXISTS idx_instruction_resume ON instructions(prior_id) WHERE prior_id<>'';
 CREATE TABLE IF NOT EXISTS trigger_runs(
   key TEXT PRIMARY KEY, trigger_id TEXT NOT NULL, session_id TEXT NOT NULL DEFAULT '',
   state TEXT NOT NULL, trailing TEXT NOT NULL DEFAULT ''
 );`)
	if err != nil {
		return fmt.Errorf("create instructions: %w", err)
	}
	for _, col := range []string{"project_id", "files", "times"} { // files: what the turn changed. times: see TurnReady
		var present int
		if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM pragma_table_info('instructions') WHERE name=?", col).Scan(&present); err != nil {
			return err
		}
		if present == 0 {
			if _, err = tx.ExecContext(ctx, "ALTER TABLE instructions ADD COLUMN "+col+" TEXT NOT NULL DEFAULT ''"); err != nil {
				return err
			}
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
	if _, err = tx.ExecContext(ctx, markOldRuns); err != nil {
		return fmt.Errorf("mark the runs of scheduled tasks: %w", err)
	}
	return tx.Commit()
}

// Until turns carried their Firing, a run was told by who had spoken. An executor
// that took over repeated the words, as "handoff".
const markOldRuns = `
UPDATE instructions SET item=json_set(item,'$.firing',json_object('trigger',old.task,'message',old.first)) FROM (
 SELECT i.rowid AS n,substr(c.external_chat_id,9) AS task,(SELECT CASE WHEN p.sender_id='trigger' THEN p.id END FROM messages p
   WHERE p.thread_id=m.thread_id AND p.sender_type='user' AND p.sender_id<>'handoff' AND p.rowid<=m.rowid ORDER BY p.rowid DESC LIMIT 1) AS first
 FROM instructions i JOIN messages m ON m.id=json_extract(i.item,'$.input_message_id') AND m.sender_id IN ('trigger','handoff')
 JOIN threads t ON t.id=m.thread_id JOIN chats c ON c.id=t.chat_id AND c.channel='trigger' AND c.external_chat_id LIKE 'trigger:%') AS old
WHERE instructions.rowid=old.n AND old.first IS NOT NULL AND NOT EXISTS(SELECT 1 FROM system_state WHERE key='task_runs_marked');
UPDATE instructions SET queue_json=json_set(queue_json,'$.firing',json_object('trigger',old.task,'key',json_extract(queue_json,'$.coalesce'))) FROM (
 SELECT t.id AS thread,substr(c.external_chat_id,9) AS task FROM threads t JOIN chats c ON c.id=t.chat_id AND c.channel='trigger' AND c.external_chat_id LIKE 'trigger:%') AS old
WHERE source='followup' AND status IN ('held','sending','unsent') AND json_extract(item,'$.thread_id')=old.thread AND json_extract(queue_json,'$.request.channel')='trigger'
 AND NOT EXISTS(SELECT 1 FROM system_state WHERE key='task_runs_marked');
INSERT OR IGNORE INTO system_state(key,value) VALUES('task_runs_marked','1');`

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
	Transfer     *FollowupTransfer
	Followups    []string           // the waiting words this turn is made of
	Firing       *Firing            // of the scheduled task that begins it
	From         domain.SessionID   // whose turn it goes on with
	Times        protocol.TurnTimes // so far, see TurnReady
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
	if x := d.Transfer; x != nil && x.ScopeSnapshot != "" {
		now, err := scopeSnapshot(ctx, tx)
		if err != nil || now != x.ScopeSnapshot {
			return cmp.Or(err, ErrStaleControl)
		}
	}
	if d.Source == "chat" {
		if err = belongsTo(ctx, tx, d, &it); err != nil {
			return err
		}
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
	if d.Source == "mission" && d.From != "" {
		if err := relayMission(ctx, tx, d); err != nil {
			return err
		}
	}
	if d.From != "" { // a scheduled task still runs, so the key stays taken
		err = tx.QueryRowContext(ctx, `UPDATE trigger_runs SET session_id=? WHERE session_id=? AND state='active' RETURNING key`, it.SessionID, d.From).Scan(&d.CoalesceKey)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	times, err := json.Marshal(d.Times)
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE instructions SET delivery='queued',times=json_insert(iif(times='','[]',times),'$[#]',json(?)),project_id=?,queue_json=?,exclusive_key=?,reversible=?,prior_id=?,coalesce_key=?,updated_at=?,
  item=CASE WHEN ?<>'' THEN json_set(item,'$.project_scope',?) ELSE item END
  WHERE id=? AND session_id=? AND node_id=? AND source=? AND delivery='' AND status='in_flight'`, string(times), d.ProjectID, d.Payload, d.ExclusiveKey, d.Reversible, d.PriorID, d.CoalesceKey, nowRFC3339(), it.ProjectScope, it.ProjectScope, it.ID, it.SessionID, it.NodeID, d.Source)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return fmt.Errorf("instruction already dispatched or not bound")
	}
	if d.CoalesceKey != "" && d.From == "" {
		if err = bindTrigger(ctx, tx, d.CoalesceKey, it.SessionID); err != nil {
			return err
		}
	}
	// The conversation goes on in this session from here on, also if it is an earlier
	// one, which the owner comes back to after others were answered in theirs.
	if _, err = tx.ExecContext(ctx, `INSERT INTO system_state(key,value) SELECT 'taken-up:'||?1,?2
 WHERE ?1<>(SELECT id FROM sessions WHERE thread_id=?3`+lastBegun+`)
 ON CONFLICT(key) DO UPDATE SET value=excluded.value`, it.SessionID, takenUp(), it.ThreadID); err != nil {
		return err
	}
	if err = d.Firing.save(ctx, tx); err != nil {
		return err
	}
	if x := d.Transfer; x != nil {
		// The old queue and the child delivery change hands together, before
		// either a device or restart recovery can observe the new command.
		res, err := tx.ExecContext(ctx, `UPDATE instructions SET
 item=json_set(item,'$.status','apart','$.moved_to',?,'$.decision',?,'$.turn',?),updated_at=?
 WHERE source='followup' AND id=? AND status=? AND status IN ('held','unsent')
 AND json_extract(item,'$.thread_id')<>?
 AND (?='' OR EXISTS(SELECT 1 FROM instructions parent WHERE parent.id=?
 AND parent.status='in_flight' AND parent.delivery IN ('sent','queued')
 AND json_extract(parent.item,'$.thread_id')=json_extract(instructions.item,'$.thread_id')
 AND json_extract(parent.item,'$.stop_requested_at') IS NULL))`,
			it.ThreadID, x.Reason, it.ID, nowRFC3339(), x.ID, x.From, it.ThreadID, x.Parent, x.Parent)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return cmp.Or(err, ErrStaleControl)
		}
	}
	for _, id := range d.Followups { // with the turn itself, so that they go out once
		res, err := tx.ExecContext(ctx, `UPDATE instructions SET item=json_set(item,'$.status','sent','$.turn',?),updated_at=? WHERE id=? AND source='followup' AND status='held'`, it.ID, nowRFC3339(), id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return fmt.Errorf("the words %s are no longer waiting", id)
		}
	}
	if err = tx.Commit(); err == nil && d.Firing != nil {
		d.Firing.Saved = true
	}
	return err
}

// belongsTo notes whose run a turn is part of. One that goes on with another turn
// is part of the same.
func belongsTo(ctx context.Context, tx *sql.Tx, d Delivery, it *MissionMailboxItem) error {
	if d.Firing != nil {
		run := *d.Firing
		run.Message = it.InputID
		it.Firing = &run
	}
	if d.From == "" {
		return nil
	}
	var raw string
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(json_extract(item,'$.firing'),'null'), COALESCE(json_extract(item,'$.auto_apart'),0) FROM instructions WHERE session_id=? ORDER BY rowid DESC LIMIT 1`, d.From).Scan(&raw, &it.AutoApart)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return cmp.Or(err, json.Unmarshal([]byte(raw), &it.Firing))
}

// Claim before send. After this transition the original command must never
// be sent again on the basis of missing acknowledgement alone.
func (s *Store) ClaimDelivery(ctx context.Context, id string) error {
	r, err := s.writer.ExecContext(ctx, `UPDATE instructions SET delivery='sent',queue_json='',updated_at=?1,item=json_set(item,'$.started_at',?1),times=iif(times='','',json_set(times,'$[#-1].`+TurnSent+`',?2-json_extract(times,'$[#-1].`+TurnReady+`')))
 WHERE id=?3 AND delivery='queued' AND status='in_flight'
 AND json_extract(item,'$.unqueued') IS NULL
 AND NOT EXISTS (SELECT 1 FROM sessions s WHERE s.id=session_id AND s.status='detached_external')`, nowRFC3339(), time.Now().UnixMilli(), id)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n != 1 {
		var stopped, taken bool
		if err = s.reader.QueryRowContext(ctx, `SELECT coalesce(json_extract(item,'$.stop_requested_at'),json_extract(item,'$.unqueued')) IS NOT NULL,
 delivery='queued' AND EXISTS (SELECT 1 FROM sessions s WHERE s.id=session_id AND s.status='detached_external') FROM instructions WHERE id=?`, id).Scan(&stopped, &taken); err == nil && stopped {
			return ErrStopped
		}
		if taken {
			return ErrTakenOver
		}
		return fmt.Errorf("delivery %s is no longer queued", id)
	}
	return nil
}

// Unqueue keeps a queued turn from being sent, and reports false if it was not
// queued any more. The caller closes it.
func (s *Store) Unqueue(ctx context.Context, id string) (bool, error) {
	r, err := s.writer.ExecContext(ctx, `UPDATE instructions SET updated_at=?,item=json_set(item,'$.unqueued',json('true')) WHERE id=? AND delivery='queued' AND status='in_flight'`, nowRFC3339(), id)
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n == 1, err
}

// ErrStopped means a queued turn was taken back before its dispatch.
var ErrStopped = say.Errorf("已停止，这一轮没有开始")

// ErrTakenOver means the same of a terminal that has the conversation now.
var ErrTakenOver = fmt.Errorf("%w: taken over", ErrStopped)

// TakeOver gives a session to a terminal and returns its turns that are not over.
// None of them leaves for a device from here on. It returns sql.ErrNoRows if a
// terminal has the session already.
func (s *Store) TakeOver(ctx context.Context, sess domain.Session) ([]Delivery, error) {
	tx, err := s.writer.BeginTx(ctx, nil) // nothing else is written until it is over
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	turns, err := s.LiveTurns(ctx, sess.ThreadID)
	if err != nil {
		return nil, err
	}
	res, err := tx.ExecContext(ctx, `UPDATE sessions SET status='detached_external',updated_at=? WHERE id=? AND status<>'detached_external'`, nowRFC3339(), sess.ID)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil, sql.ErrNoRows
	}
	return slices.DeleteFunc(turns, func(d Delivery) bool { return d.Item.SessionID != sess.ID }), tx.Commit()
}

// RequestStop leaves the owner's stop on a turn until that turn ends, across
// restarts. The same write claims a queued turn, so it can no longer be sent.
// It returns sql.ErrNoRows when the turn has ended already.
func (s *Store) RequestStop(ctx context.Context, id string, at time.Time) (unsent bool, err error) {
	return s.RequestStopIn(ctx, id, "", at)
}

// RequestStopIn does not spend a stop meant for an old session on its successor.
func (s *Store) RequestStopIn(ctx context.Context, id string, sid domain.SessionID, at time.Time) (unsent bool, err error) {
	for _, state := range []string{"queued", "sent"} {
		res, err := s.writer.ExecContext(ctx, `UPDATE instructions SET delivery='sent',queue_json='',updated_at=?,item=json_set(item,'$.stop_requested_at',?)
 WHERE id=? AND delivery=? AND status='in_flight' AND (?5='' OR session_id=?5)`, nowRFC3339(), at.UTC().Format(time.RFC3339Nano), id, state, sid)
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

const turnIsLive = `i.delivery='queued' OR i.delivery='sent' AND (s.status IN ('starting','running','waiting_approval','paused_quota') OR json_extract(i.item,'$.stop_requested_at') IS NOT NULL)`

// LiveTurns lists what a conversation still has queued or running, or every
// conversation if tid is empty. A lost dispatch can stay "sent" for good, so
// its session has the last word. One that hit a limit counts until its delivery
// is settled: another executor may be taking it over.
func (s *Store) LiveTurns(ctx context.Context, tid domain.ThreadID) ([]Delivery, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT i.item,i.source,i.delivery,i.prior_id FROM sessions s JOIN instructions i ON i.session_id=s.id
 WHERE (?1='' OR s.thread_id=?1) AND i.status='in_flight' AND (`+turnIsLive+`)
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
		if err = rows.Scan(&raw, &d.Source, &d.State, &d.PriorID); err != nil {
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
 EXISTS(SELECT 1 FROM instructions WHERE id=? AND delivery IN ('interrupted','left'))`, sid, id).Scan(&requested, &settled)
	return requested, settled, err
}

// StoppedLast reports whether the owner stopped what a session last got to do, however
// that ended.
func (s *Store) StoppedLast(ctx context.Context, sid domain.SessionID) (his bool, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT COALESCE((SELECT json_extract(item,'$.stop_requested_at') IS NOT NULL FROM instructions
 WHERE session_id=? AND delivery NOT IN ('','queued') ORDER BY rowid DESC LIMIT 1),0)`, sid).Scan(&his)
	return his, err
}

// LeftTurn is what a session last got to do, if another device does that by now.
// sql.ErrNoRows means that it is not so.
func (s *Store) LeftTurn(ctx context.Context, sid domain.SessionID) (it MissionMailboxItem, err error) {
	var raw string
	err = s.reader.QueryRowContext(ctx, `SELECT item FROM instructions i WHERE session_id=? AND `+isLeft, sid).Scan(&raw)
	if err == nil {
		err = json.Unmarshal([]byte(raw), &it)
	}
	return it, err
}

const isLeft = `delivery='left' AND rowid=(SELECT MAX(rowid) FROM instructions WHERE session_id=i.session_id AND delivery NOT IN ('','queued'))`

// LeftTurns lists those of a device whose end nobody has seen yet.
func (s *Store) LeftTurns(ctx context.Context, node domain.NodeID) (list []MissionMailboxItem, err error) {
	var raw string
	err = s.reader.QueryRowContext(ctx, `SELECT json_group_array(json(item)) FROM instructions i WHERE node_id=? AND `+isLeft+`
 AND (SELECT status FROM sessions WHERE id=i.session_id)='outcome_unknown'`, node).Scan(&raw)
	if err == nil {
		err = json.Unmarshal([]byte(raw), &list)
	}
	return list, err
}

func (s *Store) SettleDelivery(ctx context.Context, id string, sid domain.SessionID, status string) error {
	return s.SettleTurn(ctx, id, sid, status, false, nil)
}

// SettleTurn can also mark an ordinary answer when it really finished.
// A stopped process can have completed already, and a handoff can leave
// intermediate text. Neither is a new result for the owner.
func (s *Store) SettleTurn(ctx context.Context, id string, sid domain.SessionID, status string, answered bool, took protocol.TurnTimes) error {
	if id == "" {
		return nil
	}
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := settleTurnTx(ctx, tx, id, sid, status, answered, took); err != nil {
		return err
	}
	return tx.Commit()
}

func settleTurnTx(ctx context.Context, tx *sql.Tx, id string, sid domain.SessionID, status string, answered bool, took protocol.TurnTimes) error {
	times, err := json.Marshal(took)
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE instructions SET delivery=?1,queue_json='',updated_at=?2,
	item=CASE WHEN source='chat' THEN json_set(item,'$.status',?1,'$.processed_at',?2) ELSE item END,
	times=CASE WHEN id=?4 AND ?5<>'null' THEN json_set(iif(times='','[{}]',times),'$[#-1]',json_patch(iif(times='','{}',json_extract(times,'$[#-1]')),?5)) ELSE times END
	WHERE session_id=?3 AND delivery IN ('queued','sent','needs_review') AND (id=?4 OR json_extract(item,'$.stop_requested_at') IS NOT NULL)`, status, nowRFC3339(), sid, id, string(times))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 && status != "needs_review" {
		if answered && status == "done" {
			if err = markReply(ctx, tx, id, sid); err != nil {
				return err
			}
		}
		if err = releaseTriggerTx(ctx, tx, "", sid); err != nil {
			return err
		}
	}
	return nil
}

// LinkChatReply keeps which message answers a turn. last is how much of it, from its end,
// is the last of several answers, see LinkMissionReply.
func (s *Store) LinkChatReply(ctx context.Context, id string, sid domain.SessionID, mid domain.MessageID, last int) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE instructions SET item=json_set(item,'$.reply_message_id',?,'$.last_answer',?),updated_at=? WHERE id=? AND session_id=? AND source='chat' AND delivery='sent'`, mid, last, nowRFC3339(), id, sid)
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
// receipt or an older protocol peer is not evidence that retrying is safe. free says
// that nothing on the device restricts the turn, so there are no files to go by.
func (s *Store) EnableContinuation(ctx context.Context, id string, sid domain.SessionID, free bool) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE instructions SET reversible=1,item=json_remove(json_set(item,'$.free',json(?)),'$.again.from')
 WHERE id=? AND session_id=? AND delivery='sent'`, strconv.FormatBool(free), id, sid)
	return err
}

// GotOn tells whether a session has finished a step after a mark, see LastStep.
func (s *Store) GotOn(ctx context.Context, sid domain.SessionID, mark int64) (did bool, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM tool_runs WHERE session_id=? AND rowid>? AND kind<>'thinking' AND status IN ('ok','error'))`, sid, mark).Scan(&did)
	return did, err
}

// newerWords is true if somebody has said something in a conversation since a turn began
// which its session has not heard. Words that went into the turn are part of it.
const newerWords = `EXISTS (SELECT 1 FROM messages m WHERE m.thread_id=? AND m.recalled=0
  AND (m.sender_type='user' OR m.sender_type='system' AND m.sender_id='hub-control')
  AND m.rowid>(SELECT rowid FROM messages WHERE id=?)
  AND NOT EXISTS (SELECT 1 FROM instructions f WHERE f.source='followup' AND f.status='sent' AND json_extract(f.item,'$.message')=m.id
   AND json_extract(f.item,'$.turn') IN (SELECT id FROM instructions WHERE session_id=?)))`

// goesOn holds for a turn that may go on in its session after its device was restarted.
const goesOn = `id=? AND session_id=? AND delivery='sent' AND reversible=1 AND status='in_flight'
 AND COALESCE(json_extract(item,'$.reply_message_id'),'')='' AND json_extract(item,'$.stop_requested_at') IS NULL
 AND (json_extract(item,'$.free') OR NOT EXISTS (SELECT 1 FROM approvals WHERE session_id=?)
  AND NOT EXISTS (SELECT 1 FROM tool_runs WHERE session_id=? AND message_id='' AND NOT ` + onlyLooks + `))
 AND EXISTS (SELECT 1 FROM sessions WHERE id=? AND status IN ('running','waiting_approval') AND cli_session_ref<>'')
 AND EXISTS (SELECT 1 FROM messages WHERE id=? AND thread_id=? AND recalled=0)
 AND NOT ` + newerWords

func goesOnArgs(it MissionMailboxItem) []any {
	return []any{it.ID, it.SessionID, it.SessionID, it.SessionID, it.SessionID, it.InputID, it.ThreadID, it.ThreadID, it.InputID, it.SessionID}
}

type rowReader interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// goalStands is part of the same question: the goal of a turn is still the one it was begun for.
func goalStands(ctx context.Context, db rowReader, it MissionMailboxItem) error {
	if it.MissionID == "" {
		return nil
	}
	var status string
	var rev int
	if err := db.QueryRowContext(ctx, "SELECT status,current_revision_no FROM missions WHERE id=?", it.MissionID).Scan(&status, &rev); err != nil {
		return err
	}
	if status != string(domain.MissionActive) || it.Advance != nil && (it.Advance.State == "paused" || it.Advance.Revision != rev) {
		return fmt.Errorf("mission has changed")
	}
	return nil
}

// WouldContinue tells whether ContinueDelivery would take a turn as things are now. spoken
// says that newer words are in the way.
func (s *Store) WouldContinue(ctx context.Context, d Delivery) (would, spoken bool, err error) {
	it := d.Item
	if err = s.reader.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM instructions WHERE `+goesOn+`),`+newerWords,
		append(goesOnArgs(it), it.ThreadID, it.InputID, it.SessionID)...).Scan(&would, &spoken); err != nil {
		return false, false, err
	}
	return would && goalStands(ctx, s.reader, it) == nil, spoken, nil
}

// ContinueDelivery consumes one checkpoint atomically. It hands the turn on to a new ID,
// and only while neither a reply, a stop nor a newer input has appeared. Where the
// device keeps a turn to its files, human approval and a step that may have changed
// something rule that out as well. Restored backups are deliberately excluded.
func (s *Store) ContinueDelivery(ctx context.Context, d Delivery, nextID string, again Again) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	old := d.Item
	now := time.Now().UTC()
	result, err := tx.ExecContext(ctx, `UPDATE instructions SET delivery='interrupted',updated_at=?,
 item=json_set(item,'$.status','interrupted','$.processed_at',?)
 WHERE `+goesOn, append([]any{nowRFC3339(), now.Format(time.RFC3339Nano)}, goesOnArgs(old)...)...)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return fmt.Errorf("continuation is not safe")
	}
	if err = goalStands(ctx, tx, old); err != nil {
		return err
	}
	next := old
	next.ID = nextID
	next.CommandID = nextID
	// The prior attempt keeps its device command. Only the new ID may
	// supply a result for this continuation in the same native session.
	next.QuotaCommand = ""
	next.Again = &again
	next.RequestID = ""
	next.RequestHash = ""
	next.EnqueuedAt = now
	next.StartedAt = &now
	b, err := json.Marshal(next)
	if err != nil {
		return err
	}
	// It can go on once more even if the device is gone again before it has begun.
	if _, err = tx.ExecContext(ctx, `INSERT INTO instructions(id,source,mission_id,item,delivery,exclusive_key,reversible,prior_id,coalesce_key,updated_at,project_id)
 VALUES(?,?,?,?,'sent',?,1,?,?,?,?)`, nextID, d.Source, next.MissionID, string(b), d.ExclusiveKey, old.ID, d.CoalesceKey, nowRFC3339(), d.ProjectID); err != nil {
		return err
	}
	// What was said into it goes with it, also what the device has not confirmed yet.
	if _, err = tx.ExecContext(ctx, `UPDATE instructions SET item=json_set(item,'$.turn',?),updated_at=? WHERE source='followup' AND status IN ('sent','sending') AND json_extract(item,'$.turn')=?`, nextID, nowRFC3339(), old.ID); err != nil {
		return err
	}
	return tx.Commit()
}

// FollowupTransfer is an internal claim, never read from the client.
// Automatic transfers are valid only while the observed parent is live.
type FollowupTransfer struct {
	ScopeSnapshot            string // nonempty only for independently verified repository work
	ID, From, Parent, Reason string
}

// Followup is what was said in a conversation while a turn was still going on.
// It lies among the turns, but has no session and none of their states, so
// nothing that counts, stops or recovers turns takes it for one.
type Followup struct {
	AutoApart    bool `json:"auto_apart,omitempty"`    // requeued read-only child
	OwnerStopped bool `json:"owner_stopped,omitempty"` // left unsent at the owner's request

	Withdrawn bool                  `json:"withdrawn,omitempty"`
	MovedTo   domain.ThreadID       `json:"moved_to,omitempty"`
	Decision  string                `json:"decision,omitempty"`
	Ceiling   domain.PermissionMode `json:"ceiling,omitempty"`
	ID        string                `json:"id"`
	ThreadID  domain.ThreadID       `json:"thread_id"`
	Key       string                `json:"request_id,omitempty"` // what its sender calls it
	Text      string                `json:"instruction"`
	Status    string                `json:"status"`
	Why       string                `json:"error,omitempty"` // why it was not sent
	At        time.Time             `json:"enqueued_at"`
	Message   domain.MessageID      `json:"message"`            // what it is called once it stands in the conversation
	Turn      string                `json:"turn,omitempty"`     // the instruction it became part of
	Past      string                `json:"past,omitempty"`     // the turn whose bad end does not hold it back
	Narrower  bool                  `json:"narrower,omitempty"` // Past is being stopped because this takes rights away
	Again     string                `json:"again,omitempty"`    // the turn that has these very words already, only with more rights
	Instead   bool                  `json:"instead,omitempty"`  // of a step that waits for approval, which is given up for this
	Now       bool                  `json:"now,omitempty"`      // the owner did not want it to wait, and Past is being stopped to hear it
	Request   string                `json:"-"`                  // all it takes to send it
}

const (
	FollowupHeld    = "held"    // goes out when the turn is over
	FollowupSending = "sending" // handed to the device, which has not answered yet
	FollowupUnsent  = "unsent"  // the turn ended badly, so only its author sends it
	FollowupSent    = "sent"
	FollowupDropped = "dropped"
	FollowupApart   = "apart"
)

func (s *Store) AddFollowup(ctx context.Context, f Followup) error {
	raw, err := json.Marshal(f)
	if err == nil {
		_, err = s.writer.ExecContext(ctx, `INSERT INTO instructions(id,source,item,queue_json,updated_at) VALUES(?,'followup',?,?,?)`, f.ID, string(raw), f.Request, nowRFC3339())
	}
	return err
}

// MoveFollowup saves f if it is still in one of the states given. Words that wait
// again do not stand in the conversation meanwhile.
func (s *Store) MoveFollowup(ctx context.Context, f Followup, from ...string) (bool, error) {
	raw, err := json.Marshal(f)
	if err != nil {
		return false, err
	}
	states, _ := json.Marshal(from)
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `UPDATE instructions SET item=?,queue_json=?,updated_at=? WHERE id=? AND source='followup' AND status IN (SELECT value FROM json_each(?))`, string(raw), f.Request, nowRFC3339(), f.ID, string(states))
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return false, nil
	}
	if f.Status != FollowupSent {
		if _, err = tx.ExecContext(ctx, `DELETE FROM messages WHERE id=?`, f.Message); err != nil {
			return false, err
		}
	}
	return true, tx.Commit()
}

// KeepInstead forgets a turn that has not left for its device and has the words it was
// made of wait in its place. It does nothing if the turn is on its way.
func (s *Store) KeepInstead(ctx context.Context, turn string, f Followup) (bool, error) {
	raw, err := json.Marshal(f)
	if err != nil {
		return false, err
	}
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	var sid domain.SessionID
	err = tx.QueryRowContext(ctx, `DELETE FROM instructions WHERE id=? AND delivery='queued' AND status='in_flight' RETURNING session_id`, turn).Scan(&sid)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err == nil {
		err = releaseTriggerTx(ctx, tx, "", sid)
	}
	if err == nil {
		_, err = tx.ExecContext(ctx, `INSERT INTO instructions(id,source,item,queue_json,updated_at) VALUES(?1,'followup',?2,?3,?4)
 ON CONFLICT(id) DO UPDATE SET item=?2,queue_json=?3,updated_at=?4`, f.ID, string(raw), f.Request, nowRFC3339())
	}
	if err == nil {
		_, err = tx.ExecContext(ctx, `DELETE FROM messages WHERE id=?`, f.Message)
	}
	if err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// Followups lists what a conversation still has to say, in the order it was said.
func (s *Store) Followups(ctx context.Context, tid domain.ThreadID) ([]Followup, error) {
	list, err := s.followups(ctx, `json_extract(item,'$.thread_id')=? AND status IN ('held','sending','unsent') ORDER BY rowid`, tid)
	slices.SortStableFunc(list, func(a, b Followup) int { return a.At.Compare(b.At) }) // one that comes back keeps its place
	return list, err
}

// UnsentFollowups is a read-only list, independent of the scheduler and of
// how recently the conversation had a turn. Old records without a stop
// marker still need a decision.
func (s *Store) UnsentFollowups(ctx context.Context) ([]Followup, error) {
	return s.followups(ctx, `mission_id='' AND status='unsent' AND coalesce(json_extract(item,'$.owner_stopped'),0)=0 ORDER BY rowid`)
}

// Only automatic transfers leave a link in the original conversation. The
// child instruction records that choice even for transfers made before restart.
func (s *Store) VisibleFollowups(ctx context.Context, tid domain.ThreadID) ([]Followup, error) {
	list, err := s.followups(ctx, `json_extract(item,'$.thread_id')=? AND (
 status IN ('held','sending','unsent') OR status='apart' AND EXISTS (
 SELECT 1 FROM instructions child WHERE child.id=json_extract(instructions.item,'$.turn')
 AND json_extract(child.item,'$.thread_id')=json_extract(instructions.item,'$.moved_to')
 AND json_extract(child.item,'$.auto_apart')=1 AND NOT coalesce(json_extract(child.item,'$.others'),0)
 )) ORDER BY rowid`, tid)
	slices.SortStableFunc(list, func(a, b Followup) int { return a.At.Compare(b.At) })
	return list, err
}

// FollowupBy finds one by its own number, or the latest by its sender's.
func (s *Store) FollowupBy(ctx context.Context, id, key string) (Followup, error) {
	list, err := s.followups(ctx, `(id=?1 OR ?1='' AND json_extract(item,'$.request_id')=?2) ORDER BY rowid DESC LIMIT 1`, id, key)
	if err == nil && len(list) == 0 {
		err = sql.ErrNoRows
	}
	if err != nil {
		return Followup{}, err
	}
	return list[0], nil
}

// FollowupsOf lists what a turn was made of.
func (s *Store) FollowupsOf(ctx context.Context, turn string) ([]Followup, error) {
	return s.followups(ctx, `status='sent' AND json_extract(item,'$.turn')=? ORDER BY rowid`, turn)
}

// SaidWith lists what went into the turns a message began. Whoever takes one over
// begins with the same message, and the rest stays with the first.
func (s *Store) SaidWith(ctx context.Context, msg domain.MessageID) ([]Followup, error) {
	return s.followups(ctx, `status='sent' AND json_extract(item,'$.turn') IN (SELECT id FROM instructions WHERE json_extract(item,'$.input_message_id')=? AND delivery<>'') ORDER BY rowid`, msg)
}

func (s *Store) followups(ctx context.Context, where string, args ...any) ([]Followup, error) {
	return readFollowups(ctx, s.reader, where, args...)
}

func readFollowups(ctx context.Context, r instructionReader, where string, args ...any) ([]Followup, error) {
	rows, err := r.QueryContext(ctx, `SELECT item,queue_json FROM instructions WHERE source='followup' AND `+where, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var list []Followup
	for rows.Next() {
		var raw string
		var f Followup
		if err = rows.Scan(&raw, &f.Request); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(raw), &f); err != nil {
			return nil, err
		}
		list = append(list, f)
	}
	return list, rows.Err()
}

// WaitingThreads lists the conversations with words that go out by themselves.
func (s *Store) WaitingThreads(ctx context.Context, also ...string) ([]domain.ThreadID, error) {
	states, _ := json.Marshal(append(also, FollowupHeld, FollowupSending))
	rows, err := s.reader.QueryContext(ctx, `SELECT DISTINCT json_extract(item,'$.thread_id') FROM instructions WHERE mission_id='' AND source='followup' AND status IN (SELECT value FROM json_each(?))`, string(states))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var list []domain.ThreadID
	for rows.Next() {
		var tid domain.ThreadID
		if err = rows.Scan(&tid); err != nil {
			return nil, err
		}
		list = append(list, tid)
	}
	return list, rows.Err()
}

// ReturnFollowups takes back the turns made of such words that never left for a
// device before the Hub went away. What they need to go out is with the words.
func (s *Store) ReturnFollowups(ctx context.Context) (sessions []domain.SessionID, err error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, `DELETE FROM instructions WHERE delivery='queued' AND source='chat'
 AND id IN (SELECT json_extract(item,'$.turn') FROM instructions WHERE source='followup' AND status='sent') RETURNING session_id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var sid domain.SessionID
		if err = rows.Scan(&sid); err != nil {
			_ = rows.Close()
			return nil, err
		}
		sessions = append(sessions, sid)
	}
	if err = errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE instructions SET item=json_remove(json_set(item,'$.status','held'),'$.turn'),updated_at=?
 WHERE source='followup' AND status='sent' AND json_extract(item,'$.turn') NOT IN (SELECT id FROM instructions)`, nowRFC3339()); err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM messages WHERE id IN (SELECT json_extract(item,'$.message') FROM instructions WHERE source='followup' AND status='held' AND json_extract(item,'$.again') IS NULL)`); err != nil {
		return nil, err
	}
	return sessions, tx.Commit()
}

// LastTurn is the latest turn of a conversation and how it stands. sql.ErrNoRows
// means there was none.
func (s *Store) LastTurn(ctx context.Context, tid domain.ThreadID) (d Delivery, session string, err error) {
	var raw string
	err = s.reader.QueryRowContext(ctx, `SELECT i.item,i.source,i.delivery,s.status FROM sessions s JOIN instructions i ON i.session_id=s.id
 WHERE s.thread_id=? AND i.delivery<>'' AND i.delivery<>'undelivered' ORDER BY i.rowid DESC LIMIT 1`, tid).Scan(&raw, &d.Source, &d.State, &session)
	if err == nil {
		err = json.Unmarshal([]byte(raw), &d.Item)
	}
	return d, session, err
}

// TurnFor is the latest turn a message began, and how its session stands.
func (s *Store) TurnFor(ctx context.Context, msg domain.MessageID) (d Delivery, session string, err error) {
	var raw string
	err = s.reader.QueryRowContext(ctx, `SELECT i.item,i.source,i.delivery,s.status FROM instructions i JOIN sessions s ON s.id=i.session_id
 WHERE json_extract(i.item,'$.input_message_id')=? AND i.delivery<>'' ORDER BY i.rowid DESC LIMIT 1`, msg).Scan(&raw, &d.Source, &d.State, &session)
	if err == nil {
		err = json.Unmarshal([]byte(raw), &d.Item)
	}
	return d, session, err
}

// SayMessage stores a sentence as it is handed over. One that an earlier attempt
// stored already moves to the end, where its answer will be.
func (s *Store) SayMessage(ctx context.Context, m domain.Message) (domain.Message, error) {
	if m.CreatedAt.IsZero() {
		m.CreatedAt = time.Now().UTC()
	}
	if m.ID != "" {
		res, err := s.writer.ExecContext(ctx, `UPDATE messages SET rowid=(SELECT MAX(rowid)+1 FROM messages),created_at=? WHERE id=? AND thread_id=? AND recalled=0`, m.CreatedAt.Format(time.RFC3339Nano), m.ID, m.ThreadID)
		if err != nil {
			return m, err
		}
		if n, _ := res.RowsAffected(); n == 1 {
			return m, nil
		}
	}
	return appendMessage(ctx, s.writer, m)
}
