package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

// ReserveTrigger takes a key for a task that is about to begin. If the key is
// taken, a task that asks for it stays in line: it is ready to go off in the same
// transaction as the end of the holder. There is one place, for the latest.
//
// Only one caller at a time may deal with a key, until its turn is queued. So one
// that is no more than reserved was left behind, or will ask again. And a run whose
// end nobody saw does not hold the key for good.
func (s *Store) ReserveTrigger(ctx context.Context, key string, id domain.TriggerID, inLine bool) (bool, error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	var holder, next domain.TriggerID
	var state string
	var live bool
	err = tx.QueryRowContext(ctx, `SELECT trigger_id,trailing,state,EXISTS(SELECT 1 FROM instructions i WHERE i.session_id=r.session_id AND i.coalesce_key=r.key AND i.delivery IN ('queued','sent') AND i.status='in_flight')
 FROM trigger_runs r WHERE key=?`, key).Scan(&holder, &next, &state, &live)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	me := domain.TriggerID("")
	if inLine {
		me = id
	}
	first := false
	switch {
	case err != nil:
		first, next = true, ""
	case state == "active" && live || state == "ready" && holder != id:
		next = cmp.Or(me, next)
	case state == "active" && next != "" && next != id:
		holder, next, state = next, me, "ready"
	case (state == "reserved" || state == "waiting") && holder != id:
		first, next = true, cmp.Or(next, holder)
	default:
		first = true
	}
	if first {
		holder, state = id, "reserved"
	}
	if state != "active" && next == holder {
		next = "" // that is its turn now
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO trigger_runs(key,trigger_id,trailing,state) VALUES(?1,?2,?3,?4)
 ON CONFLICT(key) DO UPDATE SET trigger_id=?2,trailing=?3,state=?4,session_id=CASE WHEN ?4='active' THEN session_id ELSE '' END`, key, holder, next, state)
	if err != nil {
		return false, err
	}
	return first, tx.Commit()
}

// InLine tells whether a task still has its place for a key, or for any if that is
// empty.
func (s *Store) InLine(ctx context.Context, key string, id domain.TriggerID) (in bool, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM trigger_runs WHERE ?1 IN (key,'') AND (trailing=?2 OR trigger_id=?2 AND state<>'active'))`, key, id).Scan(&in)
	return in, err
}

// KeyHolder is the task that has a key now or gets it next, or empty.
func (s *Store) KeyHolder(ctx context.Context, key string) (id domain.TriggerID, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT trigger_id FROM trigger_runs WHERE key=?`, key).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// GetInLine gives a task the place behind the run that has a key now.
func (s *Store) GetInLine(ctx context.Context, key string, id domain.TriggerID) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE trigger_runs SET trailing=? WHERE key=? AND state='active'`, id, key)
	return err
}

// LetPass keeps the place of a task that cannot begin yet although it is its turn.
// Others with the same key go first meanwhile.
func (s *Store) LetPass(ctx context.Context, key string, id domain.TriggerID) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE trigger_runs SET state=CASE trailing WHEN '' THEN 'waiting' ELSE 'ready' END,
 trigger_id=CASE trailing WHEN '' THEN trigger_id ELSE trailing END,trailing=CASE trailing WHEN '' THEN '' ELSE trigger_id END WHERE key=? AND trigger_id=? AND state<>'active'`, key, id)
	return err
}

// LeaveLine gives up the place of a task, whatever key that is for. A run of it
// that has begun goes on.
func (s *Store) LeaveLine(ctx context.Context, id domain.TriggerID) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, q := range []string{
		`UPDATE trigger_runs SET trailing='' WHERE trailing=?`,
		`DELETE FROM trigger_runs WHERE trigger_id=? AND state<>'active' AND trailing=''`,
		`UPDATE trigger_runs SET trigger_id=trailing,trailing='',state='ready' WHERE trigger_id=? AND state<>'active'`,
	} {
		if _, err := tx.ExecContext(ctx, q, id); err != nil {
			return err
		}
	}
	return tx.Commit()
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

// ReleaseUnsentTrigger gives a key back that was reserved for a run that does not begin.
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
// run. One the owner took over in a terminal is no longer the task's, and one
// from before it was given another project is about something else.
func (s *Store) TriggerThread(ctx context.Context, tr domain.Trigger) (domain.ThreadID, error) {
	var thread domain.ThreadID
	err := s.reader.QueryRowContext(ctx, `SELECT t.id FROM `+triggerThreads+`?1
 AND EXISTS(SELECT 1 FROM sessions s JOIN instructions i ON i.session_id=s.id WHERE s.thread_id=t.id AND json_extract(i.item,'$.firing.trigger')=?1)
 AND COALESCE((SELECT status FROM sessions WHERE thread_id=t.id`+lastBegun+`),'')<>?2
 AND (?3=0 OR (SELECT MIN(rowid) FROM messages WHERE thread_id=t.id)>?3)
 ORDER BY rtrim(t.updated_at,'Z') DESC, t.rowid DESC LIMIT 1`, tr.ID, domain.SessionDetachedExternal, tr.State.Anew).Scan(&thread)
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

// TriggerPlace is a task that goes off once more when its turn comes.
type TriggerPlace struct {
	Key     string
	Trigger domain.TriggerID
}

// TriggersInLine lists those whose turn has come.
func (s *Store) TriggersInLine(ctx context.Context) (out []TriggerPlace, err error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT key,trigger_id FROM trigger_runs WHERE state IN ('ready','waiting') ORDER BY rowid`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var p TriggerPlace
		if err := rows.Scan(&p.Key, &p.Trigger); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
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

const triggerColumns = `id, agent_id, mission_id, name, kind, schedule_expr, event_topic, prompt, tier, target_node, mode, coalesce_key, project_id, report, state_json, enabled, paused_by_restore, last_error, run_count, coalesced_count, next_run_at, action, news_only, asked_in`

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
	_, err := s.writer.ExecContext(ctx, `INSERT INTO triggers(`+triggerColumns+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		tr.ID, tr.AgentID, tr.MissionID, tr.Name, tr.Kind, tr.ScheduleExpr, tr.EventTopic, tr.Prompt, tr.Tier, tr.TargetNode, tr.Mode, tr.CoalesceKey,
		tr.ProjectID, tr.Report, packState(tr.State), tr.Enabled, tr.PausedByRestore, tr.LastError, tr.RunCount, tr.CoalescedCount, dueTime(tr.NextRunAt), tr.Action, tr.NewsOnly, tr.AskedIn)
	return tr, err
}

func packState(st domain.TriggerState) string {
	if st == (domain.TriggerState{}) {
		return ""
	}
	raw, _ := json.Marshal(st)
	return string(raw)
}

func dueTime(at time.Time) string { return at.UTC().Format(time.RFC3339Nano) }

func (s *Store) triggers(ctx context.Context, where string, args ...any) ([]domain.Trigger, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT `+triggerColumns+`, last_run_at,
 COALESCE((SELECT content FROM messages WHERE id=asked_in AND recalled=0),''), COALESCE((SELECT thread_id FROM messages WHERE id=asked_in),'') FROM triggers `+where, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]domain.Trigger, 0)
	for rows.Next() {
		var tr domain.Trigger
		var state, next string
		var last sql.NullString
		if err := rows.Scan(&tr.ID, &tr.AgentID, &tr.MissionID, &tr.Name, &tr.Kind, &tr.ScheduleExpr, &tr.EventTopic, &tr.Prompt, &tr.Tier, &tr.TargetNode, &tr.Mode, &tr.CoalesceKey,
			&tr.ProjectID, &tr.Report, &state, &tr.Enabled, &tr.PausedByRestore, &tr.LastError, &tr.RunCount, &tr.CoalescedCount, &next, &tr.Action, &tr.NewsOnly, &tr.AskedIn, &last, &tr.Said, &tr.Thread); err != nil {
			return nil, err
		}
		if state != "" {
			if err := json.Unmarshal([]byte(state), &tr.State); err != nil {
				return nil, err
			}
		}
		tr.NextRunAt = parseTime(next)
		if last.String != "" {
			at := parseTime(last.String)
			tr.LastRunAt = &at
		}
		out = append(out, tr)
	}
	return out, rows.Err()
}

func (s *Store) ListTriggers(ctx context.Context) ([]domain.Trigger, error) {
	return s.triggers(ctx, `ORDER BY id`)
}

// ListSchedules leaves out what work waits for, see OpenWaits. That fires nothing of its
// own, and only grows in number.
func (s *Store) ListSchedules(ctx context.Context) ([]domain.Trigger, error) {
	return s.triggers(ctx, `WHERE kind<>'condition' ORDER BY id`)
}

func (s *Store) GetTrigger(ctx context.Context, id domain.TriggerID) (domain.Trigger, error) {
	list, err := s.triggers(ctx, `WHERE id=?`, id)
	if err == nil && len(list) == 0 {
		err = sql.ErrNoRows
	}
	if err != nil {
		return domain.Trigger{}, err
	}
	return list[0], nil
}

// UpdateTrigger saves all but its runs, see Firing. The caller has kept others from
// changing it since it was read.
func (s *Store) UpdateTrigger(ctx context.Context, tr domain.Trigger) error {
	if tr.Mode == "" {
		tr.Mode = "new_session"
	}
	_, err := s.writer.ExecContext(ctx,
		`UPDATE triggers SET name=?, kind=?, schedule_expr=?, event_topic=?, prompt=?, tier=?, target_node=?, mode=?, coalesce_key=?, project_id=?, report=?, state_json=?, enabled=?, paused_by_restore=?, last_error=?, coalesced_count=?, next_run_at=? WHERE id=?`,
		tr.Name, tr.Kind, tr.ScheduleExpr, tr.EventTopic, tr.Prompt, tr.Tier, tr.TargetNode, tr.Mode, tr.CoalesceKey, tr.ProjectID, tr.Report, packState(tr.State), tr.Enabled, tr.PausedByRestore, tr.LastError, tr.CoalescedCount, dueTime(tr.NextRunAt), tr.ID)
	return err
}

func (s *Store) DeleteTrigger(ctx context.Context, id domain.TriggerID) error {
	_, err := s.writer.ExecContext(ctx, `DELETE FROM triggers WHERE id=?`, string(id))
	return err
}

// PutAway takes out of a conversation what a run of a task left there without getting
// on record, by its own numbers, and forgets about it.
func (s *Store) PutAway(ctx context.Context, id domain.TriggerID, left domain.TriggerTraces) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	const lost = ` AND NOT EXISTS(SELECT 1 FROM instructions WHERE session_id=?2 OR json_extract(item,'$.firing.message')=?3)`
	for _, q := range []string{
		`DELETE FROM messages WHERE thread_id=?1 AND (id=?3 OR session_id=?2)` + lost,
		`DELETE FROM sessions WHERE thread_id=?1 AND id=?2` + lost,
		`DELETE FROM threads WHERE id=?1 AND ?4 AND NOT EXISTS(SELECT 1 FROM messages WHERE thread_id=?1) AND NOT EXISTS(SELECT 1 FROM sessions WHERE thread_id=?1)`,
	} {
		if _, err = tx.ExecContext(ctx, q, left.Thread, left.Session, left.Message, left.New); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, `UPDATE triggers SET state_json=json_remove(state_json,'$.left') WHERE id=? AND state_json<>''`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// Firing is a scheduled task going off once. It is saved together with the turn
// it begins: what the task was due for is used up then, not before and not after,
// whenever the Hub goes away in between. Every turn of that run carries it, and
// nothing else tells a run from words that came some other way.
type Firing struct {
	Trigger domain.TriggerID `json:"trigger"`
	Message domain.MessageID `json:"message,omitempty"` // what the task said
	Key     string           `json:"key,omitempty"`     // no two tasks with the same one run at a time
	Trial   bool             `json:"trial,omitempty"`   // the owner just tries it out
	Late    string           `json:"late,omitempty"`    // why it begins later than it should have, in words

	Traces domain.TriggerTraces `json:"-"` // what it is called until it is on record

	At    time.Time `json:"-"` // now
	Due   time.Time `json:"-"` // the time that is used up, unless it is a trial
	Next  time.Time `json:"-"` // when it is due after that
	Last  bool      `json:"-"` // or never again
	Saved bool      `json:"-"` // that is on record
}

func (f *Firing) Holds() string {
	if f == nil {
		return ""
	}
	return f.Key
}

// NewThread is what the conversation is called that a turn begins, or empty for any name.
func (f *Firing) NewThread() domain.ThreadID {
	if f == nil {
		return ""
	}
	return f.Traces.Thread
}

// NewSession does the same for the session, which always needs one.
func (f *Firing) NewSession() domain.SessionID {
	if f == nil {
		return domain.SessionID(domain.NewID("ses"))
	}
	return cmp.Or(f.Traces.Session, domain.SessionID(domain.NewID("ses")))
}

func (f *Firing) save(ctx context.Context, tx *sql.Tx) error {
	if f == nil || f.Saved {
		return nil
	}
	const off = `json_extract(NULLIF(state_json,''),'$.fault.kind') IN ('stopped','closed')` // and still is, for the same reason
	res, err := tx.ExecContext(ctx, `UPDATE triggers SET run_count=run_count+1,last_run_at=?1,last_error=CASE WHEN `+off+` THEN last_error ELSE '' END,
 state_json=COALESCE(json_remove(NULLIF(state_json,''),'$.waits','$.skipped','$.held','$.left',CASE WHEN `+off+` THEN '$.waits' ELSE '$.fault' END),''),
 next_run_at=CASE WHEN ?2='' OR ?4 THEN next_run_at ELSE ?3 END,enabled=CASE WHEN ?2<>'' AND ?4 THEN 0 ELSE enabled END
 WHERE id=?5 AND (?2='' OR next_run_at=?2 AND enabled=1 AND paused_by_restore=0)`, dueTime(f.At), f.due(), dueTime(f.Next), f.Last, f.Trigger)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrNotDue
	}
	return nil
}

func (f *Firing) due() string {
	if f.Due.IsZero() {
		return ""
	}
	return dueTime(f.Due)
}

// ErrNotDue means that a task ran for this time already, or was changed since.
var ErrNotDue = say.Errorf("这个任务刚刚改过或者已经跑过了，看一眼再试")

// TriggerRun is one run of a scheduled task, whoever carried it out in the end.
type TriggerRun struct {
	Message domain.MessageID // what the task said to begin it
	Row     int64            // of that message, see TriggerState
	Thread  domain.ThreadID
	Status  string // of its instruction: in_flight, done, failed, interrupted, needs_review, or left with a device that is away
	Live    bool
	Queued  bool // it has not left for its device yet
	Node    domain.NodeID
	Said    string // the words that began it, while it is live
	Key     string // it holds
	Trial   bool   // begun by hand, ahead of its time
	Reply   domain.MessageID
	Failure string // what the executor said when it broke off
	At      time.Time
	Begun   time.Time
	Late    string // see Firing
}

const triggerThreads = `chats c JOIN threads t ON t.chat_id=c.id WHERE c.channel='trigger' AND c.external_chat_id='trigger:'||`

// TriggerRuns lists the latest runs of a task, the last one first. Of a run that
// another executor took over, what that one made of it counts.
func (s *Store) TriggerRuns(ctx context.Context, id domain.TriggerID) ([]TriggerRun, error) {
	return readRuns(ctx, s.reader, id)
}

func readRuns(ctx context.Context, r instructionReader, id domain.TriggerID) ([]TriggerRun, error) {
	rows, err := r.QueryContext(ctx, `WITH talk AS (SELECT t.id FROM `+triggerThreads+`?1 ORDER BY t.rowid DESC LIMIT 50),
latest AS (SELECT i.rowid AS n FROM talk JOIN sessions s ON s.thread_id=talk.id JOIN instructions i ON i.session_id=s.id WHERE json_extract(i.item,'$.firing.trigger')=?1 ORDER BY i.rowid DESC LIMIT 100)
SELECT m.id,m.rowid,talk.id,i.status,i.status='in_flight' AND (`+turnIsLive+`),i.status='in_flight' AND i.delivery='queued',i.node_id,CASE WHEN i.status='in_flight' THEN m.content ELSE '' END,i.coalesce_key,COALESCE(json_extract(i.item,'$.firing.trial'),0),COALESCE(json_extract(i.item,'$.reply_message_id'),''),
 CASE WHEN i.status='failed' THEN COALESCE((SELECT e.content FROM messages e WHERE e.thread_id=talk.id AND e.session_id=s.id AND e.rowid>m.rowid AND e.sender_type='system' AND e.content LIKE '[error%' ORDER BY e.rowid LIMIT 1),'') ELSE '' END,
 COALESCE(json_extract(i.item,'$.processed_at'),json_extract(i.item,'$.enqueued_at'),m.created_at),m.created_at,COALESCE(json_extract(i.item,'$.firing.late'),'')
FROM latest JOIN instructions i ON i.rowid=latest.n JOIN sessions s ON s.id=i.session_id JOIN talk ON talk.id=s.thread_id
JOIN messages m ON m.id=json_extract(i.item,'$.firing.message')
ORDER BY i.rowid DESC`, id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []TriggerRun
	seen := map[domain.MessageID]bool{}
	for rows.Next() {
		var r TriggerRun
		var at, begun string
		if err := rows.Scan(&r.Message, &r.Row, &r.Thread, &r.Status, &r.Live, &r.Queued, &r.Node, &r.Said, &r.Key, &r.Trial, &r.Reply, &r.Failure, &at, &begun, &r.Late); err != nil {
			return nil, err
		}
		r.Begun = parseTime(begun)
		if r.At = parseTime(at); !seen[r.Message] {
			out = append(out, r)
		}
		seen[r.Message] = true
	}
	return out, rows.Err()
}

// SaidSince tells whether anything was said in the conversation of a run after it
// began, whoever said it and whatever came of it, or waits to be said. Another executor
// that takes the run over only repeats its words. A conversation that goes on in a
// terminal is not Alex's to say.
func (s *Store) SaidSince(ctx context.Context, r TriggerRun) (said bool, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM messages WHERE thread_id=?1 AND rowid>?2 AND sender_type='user' AND sender_id<>'handoff')
 OR EXISTS(SELECT 1 FROM instructions WHERE source='followup' AND status IN ('held','sending','unsent') AND json_extract(item,'$.thread_id')=?1 AND json_extract(item,'$.message')<>?3
  AND rowid>(SELECT MIN(rowid) FROM instructions WHERE json_extract(item,'$.firing.message')=?3))
 OR EXISTS(SELECT 1 FROM threads WHERE id=?1 AND status=?4)`, r.Thread, r.Row, r.Message, domain.SessionDetachedExternal).Scan(&said)
	return said, err
}

// RunMended tells whether what was said in the conversation of a run after it broke off
// came to a good end.
func (s *Store) RunMended(ctx context.Context, r TriggerRun) (mended bool, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT COALESCE((SELECT i.status='done' FROM sessions s JOIN instructions i ON i.session_id=s.id
 JOIN messages m ON m.id=json_extract(i.item,'$.input_message_id') WHERE s.thread_id=? AND m.rowid>? ORDER BY i.rowid DESC LIMIT 1),0)`, r.Thread, r.Row).Scan(&mended)
	return mended, err
}

// KeptRuns lists what a task has said that lies in one of its conversations and goes out
// by itself.
func (s *Store) KeptRuns(ctx context.Context, id domain.TriggerID) ([]Followup, error) {
	return readKept(ctx, s.reader, id)
}

func readKept(ctx context.Context, r instructionReader, id domain.TriggerID) ([]Followup, error) {
	return readFollowups(ctx, r, `status IN ('held','sending') AND json_extract(queue_json,'$.firing.trigger')=? ORDER BY rowid`, id)
}

// TriggerPast is what a task has done, and what it has said that has not begun.
type TriggerPast struct {
	Runs []TriggerRun
	Kept []Followup
}

// TriggerPast reads both as they are at one moment. A run goes from one to the other
// and back, and who asks for them one by one may see it in neither.
func (s *Store) TriggerPast(ctx context.Context, id domain.TriggerID) (p TriggerPast, err error) {
	tx, err := s.reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return p, err
	}
	defer func() { _ = tx.Rollback() }()
	if p.Runs, err = readRuns(ctx, tx, id); err != nil {
		return p, err
	}
	p.Kept, err = readKept(ctx, tx, id)
	return p, err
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
