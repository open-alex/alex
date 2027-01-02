package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// The inbox of the front desk. Whatever reaches that conversation is written down here
// before a model hears of it, and stays until the model has said what became of it. The
// words themselves go through instructions like any others: this only says what is not
// settled, so that a broken turn, a new session or a restart loses nothing.

type DeskKind string

const (
	DeskDelay  DeskKind = "delay"  // a live assignment has stopped making progress
	DeskSaid   DeskKind = "said"   // the owner's words
	DeskDone   DeskKind = "done"   // work it handed out has come to an end
	DeskFailed DeskKind = "failed" // or did not
	DeskAsks   DeskKind = "asks"   // or waits for him
	DeskDue    DeskKind = "due"    // something else that began a turn there: a time that has come, words of another conversation
	DeskHalted DeskKind = "halted" // he stopped such work himself, which the desk only has to know
	DeskTold   DeskKind = "told"   // Alex reminded him of something, and that is all there was to do
	DeskRouted DeskKind = "routed" // the owner continued work directly from home
	DeskBegan  DeskKind = "began"  // he began a conversation past the desk, which it only has to know
)

type DeskState string

const (
	DeskOpen      DeskState = "open"      // nobody has said yet what becomes of it
	DeskTodo      DeskState = "todo"      // to be gone on with, Note says where it stands
	DeskWaiting   DeskState = "waiting"   // for the owner
	DeskUnhandled DeskState = "unhandled" // the model was asked twice and said nothing, so he is told
	DeskSettled   DeskState = "settled"
	DeskDismissed DeskState = "dismissed" // nothing to do, Note says why
)

const (
	deskAsked = 2 // turns that ended well without a word on an event, before the owner hears of it
	deskBroke = 3 // turns that broke with it
	deskWakes = 2 // times Alex wakes the desk for something put off that then gets no further
)

type DeskEvent struct {
	ID     string           `json:"id"`
	Key    string           `json:"-"` // what it comes from, so that it is written down once
	Kind   DeskKind         `json:"kind"`
	Thread domain.ThreadID  `json:"thread_id,omitempty"` // which work it is about
	Title  string           `json:"title,omitempty"`
	Text   string           `json:"text"`
	Urgent bool             `json:"urgent,omitempty"`
	Picks  string           `json:"-"` // device, model and files that came with the words
	State  DeskState        `json:"state"`
	Note   string           `json:"note,omitempty"`
	Turn   string           `json:"-"` // which is at it, as in instructions.id
	Heard  int              `json:"-"` // turns that ended well without a word on it
	Broke  int              `json:"-"`
	Woken  int              `json:"-"`
	Began  bool             `json:"-"` // it has been in a turn before
	At     time.Time        `json:"at"`
	Input  domain.MessageID `json:"-"` // the owner's words, once they stand in the conversation
}

// Open tells whether somebody still has to do something about it.
func (e DeskEvent) Open() bool { return e.State != DeskSettled && e.State != DeskDismissed }

// Quiet tells whether the desk only has to know of it: nobody is woken for it, and once
// told it is settled.
func (e DeskEvent) Quiet() bool {
	return e.Kind == DeskDelay || e.Kind == DeskRouted || e.Kind == DeskBegan || e.Kind == DeskHalted || e.Kind == DeskTold
}

// DeskTask is a conversation the desk handed work to. Event and Part name the piece of
// work, so that asking for it again finds the one that is there.
type DeskTask struct {
	Event  string
	Part   int
	Thread domain.ThreadID
	Title  string
	Goal   string
	Seen   string // the last turn there whose end is in the inbox
	At     time.Time

	Turn   string           // the latest one there
	Input  domain.MessageID // what began it
	Halted bool             // he told it to stop
}

func (s *Store) migrateDesk(ctx context.Context) error {
	if _, err := s.writer.ExecContext(ctx, `
 CREATE TABLE IF NOT EXISTS desk_remainders(
   id TEXT PRIMARY KEY, thread_id TEXT NOT NULL, input TEXT NOT NULL, turn TEXT NOT NULL,
   kind TEXT NOT NULL, title TEXT NOT NULL, created_at TEXT NOT NULL, closed TEXT NOT NULL DEFAULT ''
 );
 DROP INDEX IF EXISTS idx_remainder_active;
 CREATE INDEX IF NOT EXISTS idx_remainder_title ON desk_remainders(thread_id,title) WHERE closed='';
 CREATE TABLE IF NOT EXISTS desk_groups(
   item TEXT PRIMARY KEY, root TEXT NOT NULL, reviewed INTEGER NOT NULL DEFAULT 0
 );
 CREATE INDEX IF NOT EXISTS idx_desk_group ON desk_groups(root);
 CREATE TABLE IF NOT EXISTS desk_covers(
   wide TEXT NOT NULL, narrow TEXT NOT NULL, wide_version TEXT NOT NULL, narrow_version TEXT NOT NULL,
   verdict TEXT NOT NULL, PRIMARY KEY(wide,narrow)
 );
 CREATE TABLE IF NOT EXISTS desk_refs(
   thread_id TEXT NOT NULL, turn TEXT NOT NULL, ref TEXT NOT NULL, root TEXT NOT NULL,
   PRIMARY KEY(thread_id,turn,ref)
 );
 CREATE TABLE IF NOT EXISTS desk_left(
   item TEXT PRIMARY KEY, answer TEXT NOT NULL, rests INTEGER NOT NULL
 );
 CREATE TABLE IF NOT EXISTS desk_verdicts(
   input TEXT PRIMARY KEY, reply TEXT NOT NULL, choice TEXT NOT NULL
 );
 CREATE INDEX IF NOT EXISTS idx_remainder_input ON desk_remainders(input);
 CREATE INDEX IF NOT EXISTS idx_remainder_open ON desk_remainders(closed);
 CREATE TABLE IF NOT EXISTS desk_events(
   id TEXT PRIMARY KEY, key TEXT NOT NULL UNIQUE, kind TEXT NOT NULL, thread_id TEXT NOT NULL DEFAULT '', title TEXT NOT NULL DEFAULT '',
   text TEXT NOT NULL, urgent INTEGER NOT NULL DEFAULT 0, picks TEXT NOT NULL DEFAULT '', state TEXT NOT NULL DEFAULT 'open', note TEXT NOT NULL DEFAULT '',
   turn TEXT NOT NULL DEFAULT '', began INTEGER NOT NULL DEFAULT 0, heard INTEGER NOT NULL DEFAULT 0, broke INTEGER NOT NULL DEFAULT 0, woken INTEGER NOT NULL DEFAULT 0,
   created_at TEXT NOT NULL, updated_at TEXT NOT NULL
 );
 CREATE INDEX IF NOT EXISTS idx_desk_events_state ON desk_events(state);
 CREATE TABLE IF NOT EXISTS desk_tasks(
   event_id TEXT NOT NULL, part INTEGER NOT NULL, thread_id TEXT NOT NULL DEFAULT '', title TEXT NOT NULL, goal TEXT NOT NULL,
   seen TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL, PRIMARY KEY(event_id,part)
 );
 CREATE INDEX IF NOT EXISTS idx_desk_tasks_thread ON desk_tasks(thread_id);
 UPDATE desk_remainders SET kind='review', title=trim(substr(title,3)) WHERE closed='' AND kind IN ('pending','need_owner') AND title LIKE '! _%';`); err != nil {
		return fmt.Errorf("create the inbox of the desk: %w", err)
	}
	return s.migrateDeskChecks(ctx)
}

const deskColumns = `id,key,kind,thread_id,title,text,urgent,picks,state,note,turn,began,heard,broke,woken,created_at,
 coalesce((SELECT m.id FROM messages m WHERE desk_events.kind='said' AND m.external_msg_id=substr(desk_events.key,6) AND m.external_msg_id<>'' LIMIT 1),'')`

const deskWorkKey = "desk-work:"

// MarkDeskWork checks the original input, not a later follow-up or an
// inbox item carried by a wake. A timer must still point to the unanswered
// turn it was started for. Only file changes can arrive with the final reply.
func (s *Store) MarkDeskWork(ctx context.Context, sid domain.SessionID, command string, editing bool) (bool, error) {
	res, err := s.writer.ExecContext(ctx, `INSERT OR REPLACE INTO system_state(key,value)
 SELECT '`+deskWorkKey+`'||i.id,'1' FROM instructions i
 JOIN messages m ON m.id=`+cameOf("json_extract(i.item,'$.input_message_id')")+`
 JOIN desk_events e ON e.key='said:'||m.external_msg_id
 WHERE i.session_id=?1 AND i.delivery='sent' AND i.status='in_flight' AND (i.id=?2 OR ?2='')
 AND (?3 OR coalesce(json_extract(i.item,'$.reply_message_id'),'')='')
 AND json_extract(i.item,'$.stop_requested_at') IS NULL AND m.sender_type='user' AND m.recalled=0
 AND EXISTS(SELECT 1 FROM system_state WHERE key='owner-word:'||m.id)
 AND NOT EXISTS(SELECT 1 FROM system_state WHERE key='`+repeatedKey+`'||m.id)
 AND NOT EXISTS(SELECT 1 FROM desk_tasks WHERE event_id=e.id AND thread_id<>'')
 ORDER BY i.rowid DESC LIMIT 1`, sid, command, editing)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// DeskSaidKey is the key of the owner's words, by the number their sender gave them.
func DeskSaidKey(number string) string { return "said:" + number }

// AddDeskEvent writes something down, once. fresh is false if it was there already, and
// what is returned is how it stands.
func (s *Store) AddDeskEvent(ctx context.Context, e DeskEvent) (_ DeskEvent, fresh bool, err error) {
	if e.Key == "" || e.Kind == "" {
		return e, false, errors.New("a desk event needs a key and a kind")
	}
	if e.ID == "" {
		e.ID = domain.NewID("evt")
	}
	if e.At.IsZero() {
		e.At = time.Now()
	}
	at := e.At.UTC().Format(time.RFC3339Nano)
	res, err := s.writer.ExecContext(ctx, `INSERT INTO desk_events(id,key,kind,thread_id,title,text,urgent,picks,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?) ON CONFLICT(key) DO NOTHING`,
		e.ID, e.Key, e.Kind, e.Thread, e.Title, e.Text, e.Urgent, e.Picks, at, at)
	if err != nil {
		return e, false, err
	}
	n, _ := res.RowsAffected()
	list, err := s.deskEvents(ctx, `key=?`, e.Key)
	if err == nil && len(list) == 0 {
		err = sql.ErrNoRows
	}
	if err != nil {
		return e, false, err
	}
	return list[0], n == 1, nil
}

// ForgetDeskEvent takes back what never got to the desk, because whoever said it was told so.
func (s *Store) ForgetDeskEvent(ctx context.Context, id string) error {
	_, err := s.writer.ExecContext(ctx, `DELETE FROM desk_events WHERE id=? AND state='open' AND began=0`, id)
	return err
}

func (s *Store) DeskEventBy(ctx context.Context, id string) (DeskEvent, error) {
	list, err := s.deskEvents(ctx, `id=?`, id)
	if err == nil && len(list) == 0 {
		err = sql.ErrNoRows
	}
	if err != nil {
		return DeskEvent{}, err
	}
	return list[0], nil
}

// DeskEvents lists what is in these states: first what he does not want to wait, then in
// the order it came.
func (s *Store) DeskEvents(ctx context.Context, states ...DeskState) ([]DeskEvent, error) {
	in, _ := json.Marshal(states)
	return s.deskEvents(ctx, `state IN (SELECT value FROM json_each(?)) ORDER BY urgent DESC, rowid`, string(in))
}

func (s *Store) deskEvents(ctx context.Context, where string, args ...any) ([]DeskEvent, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT `+deskColumns+` FROM desk_events WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []DeskEvent
	for rows.Next() {
		var e DeskEvent
		var at string
		if err = rows.Scan(&e.ID, &e.Key, &e.Kind, &e.Thread, &e.Title, &e.Text, &e.Urgent, &e.Picks, &e.State, &e.Note, &e.Turn, &e.Began, &e.Heard, &e.Broke, &e.Woken, &at, &e.Input); err != nil {
			return nil, err
		}
		e.At = parseTime(at)
		out = append(out, e)
	}
	return out, rows.Err()
}

// KeepDeskEvents leaves a turn what the one before it was told and did not settle, where
// both are about the same sentence: it went on at another device or with somebody else.
func (s *Store) KeepDeskEvents(ctx context.Context, turn string) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE desk_events SET turn=?1 WHERE state IN ('open','todo') AND turn IN (
 SELECT b.id FROM instructions i JOIN sessions s ON s.id=i.session_id JOIN sessions o ON o.thread_id=s.thread_id JOIN instructions b ON b.session_id=o.id AND b.rowid<i.rowid
 WHERE i.id=?1 AND `+cameOf("json_extract(b.item,'$.input_message_id')")+`=`+cameOf("json_extract(i.item,'$.input_message_id')")+`)`, turn)
	return err
}

// CarryDeskEvents notes which turn hears of these, and how they stood. woken counts for what was
// put off and is brought up again by Alex.
func (s *Store) CarryDeskEvents(ctx context.Context, turn string, ids []string, woken bool) error {
	in, now := jsonList(ids), nowRFC3339()
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO desk_checks(turn,event_id,was,began) SELECT ?,id,state,? FROM desk_events
 WHERE id IN (SELECT value FROM json_each(?)) AND state IN ('open','todo') AND kind NOT IN `+quietKinds, turn, now, in); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE desk_events SET turn=?1,began=1,woken=woken+?2,updated_at=?3 WHERE id IN (SELECT value FROM json_each(?4)) AND state IN ('open','todo')`, turn, woken, now, in); err != nil {
		return err
	}
	return tx.Commit()
}

// SettleDeskEvent keeps what became of one. What the owner heard was left lying can still
// be settled. moved is false if that had been done before.
func (s *Store) SettleDeskEvent(ctx context.Context, id string, to DeskState, note string) (moved bool, err error) {
	// One that Alex keeps waking the desk for does not begin anew because it is put off again.
	res, err := s.writer.ExecContext(ctx, `UPDATE desk_events SET state=?1,note=?2,turn=CASE WHEN ?1='todo' THEN turn ELSE '' END,updated_at=?3
 WHERE id=?4 AND state NOT IN ('settled','dismissed')`, to, note, nowRFC3339(), id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// DeskGotOn is for something that was put off and has got further since.
func (s *Store) DeskGotOn(ctx context.Context, id string) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE desk_events SET woken=0,updated_at=? WHERE id=?`, nowRFC3339(), id)
	return err
}

// DeskTurnsOver lists the turns that events are with and that have ended, and how: well,
// stopped by the owner, at a limit that is waited for, or broken. A turn another one goes on with has not ended, and
// what was in it goes over to that one.
func (s *Store) DeskTurnsOver(ctx context.Context) (over map[string]string, err error) {
	if _, err = s.writer.ExecContext(ctx, `UPDATE desk_events SET turn=(SELECT n.id FROM instructions n WHERE n.prior_id=desk_events.turn)
 WHERE turn<>'' AND EXISTS(SELECT 1 FROM instructions n WHERE n.prior_id=desk_events.turn)`); err != nil {
		return nil, err
	}
	rows, err := s.reader.QueryContext(ctx, `SELECT DISTINCT e.turn, CASE WHEN i.id IS NULL THEN 'gone' WHEN i.status='done' THEN 'done' WHEN s.status='paused_quota' THEN 'limited'
  WHEN json_extract(i.item,'$.stop_requested_at') IS NOT NULL OR i.status='interrupted' THEN 'stopped' ELSE 'broke' END
 FROM desk_events e LEFT JOIN instructions i ON i.id=e.turn LEFT JOIN sessions s ON s.id=i.session_id
 WHERE e.turn<>'' AND (i.id IS NULL OR i.status<>'in_flight' OR i.delivery='needs_review' OR s.status IN ('failed','outcome_unknown') AND i.delivery='sent')`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	over = map[string]string{}
	for rows.Next() {
		var turn, how string
		if err = rows.Scan(&turn, &how); err != nil {
			return nil, err
		}
		over[turn] = how
	}
	return over, rows.Err()
}

// EndDeskTurn lets go of what a turn was told and did not settle. It returns what nobody
// will bring up again by itself: the owner is to hear of it.
func (s *Store) EndDeskTurn(ctx context.Context, turn, how string) (left []DeskEvent, err error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	for _, step := range []string{
		`UPDATE desk_events SET state='settled',turn='' WHERE turn=?1 AND state='open' AND (kind='delay' OR ?2='done' AND kind IN ('began','halted','told','routed'))`,
		// A result card already answers this order. Don't ask the next
		// reception to do it again, or settle unrelated inbox items.
		`UPDATE desk_events SET state='settled',turn='' WHERE turn=?1 AND ?2='done' AND state='open' AND kind='said'
 AND EXISTS(SELECT 1 FROM system_state WHERE key='` + deskWorkKey + `'||?1)
 AND key=(SELECT 'said:'||m.external_msg_id FROM instructions i JOIN messages m ON m.id=` + cameOf("json_extract(i.item,'$.input_message_id')") + `
 JOIN messages reply ON reply.id=json_extract(i.item,'$.reply_message_id') WHERE i.id=?1 AND reply.unfinished=0 AND reply.recalled=0)`,
		`UPDATE desk_events SET heard=heard+(?2='done'),broke=broke+(?2='broke') WHERE turn=?1 AND state='open'`,
		`UPDATE desk_events SET woken=woken-1 WHERE turn=?1 AND ?2 NOT IN ('done','broke') AND state='todo' AND woken>0`, // it was not given the time
	} {
		if _, err = tx.ExecContext(ctx, step, turn, how); err != nil {
			return nil, err
		}
	}
	rows, err := tx.QueryContext(ctx, `UPDATE desk_events SET state=CASE state WHEN 'open' THEN 'unhandled' ELSE 'waiting' END,turn='',updated_at=?
 WHERE turn=? AND (state='open' AND (heard>=? OR broke>=?) OR state='todo' AND woken>=?) RETURNING id`, nowRFC3339(), turn, deskAsked, deskBroke, deskWakes)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			_ = rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	if err = errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE desk_events SET turn='' WHERE turn=?`, turn); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil || len(ids) == 0 {
		return nil, err
	}
	in, _ := json.Marshal(ids)
	return s.deskEvents(ctx, `id IN (SELECT value FROM json_each(?)) ORDER BY rowid`, string(in))
}

// ClaimDeskTask keeps which work is about to be handed out. fresh is false if it was
// asked for before, and Thread tells whether that got anywhere.
func (s *Store) ClaimDeskTask(ctx context.Context, t DeskTask) (_ DeskTask, fresh bool, err error) {
	res, err := s.writer.ExecContext(ctx, `INSERT INTO desk_tasks(event_id,part,title,goal,created_at) VALUES(?,?,?,?,?) ON CONFLICT(event_id,part) DO NOTHING`,
		t.Event, t.Part, t.Title, t.Goal, nowRFC3339())
	if err != nil {
		return t, false, err
	}
	n, _ := res.RowsAffected()
	list, err := s.deskTasks(ctx, `t.event_id=? AND t.part=?`, t.Event, t.Part)
	if err == nil && len(list) == 0 {
		err = sql.ErrNoRows
	}
	if err != nil {
		return t, false, err
	}
	return list[0], n == 1, nil
}

// PlaceDeskTask keeps where it is being done. Without a conversation it is given up.
func (s *Store) PlaceDeskTask(ctx context.Context, t DeskTask) error {
	if t.Thread == "" {
		_, err := s.writer.ExecContext(ctx, `DELETE FROM desk_tasks WHERE event_id=? AND part=? AND thread_id=''`, t.Event, t.Part)
		return err
	}
	_, err := s.writer.ExecContext(ctx, `UPDATE desk_tasks SET thread_id=? WHERE event_id=? AND part=?`, t.Thread, t.Event, t.Part)
	return err
}

// SeeDeskTask keeps that the end of a turn there needs no more looking at.
func (s *Store) SeeDeskTask(ctx context.Context, tid domain.ThreadID, turn string) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE desk_tasks SET seen=? WHERE thread_id=?`, turn, tid)
	return err
}

// DeskTasksAtWork lists those whose latest turn is not known to have ended.
func (s *Store) DeskTasksAtWork(ctx context.Context) ([]DeskTask, error) {
	return s.deskTasks(ctx, `t.thread_id<>'' AND i.id<>t.seen AND EXISTS(SELECT 1 FROM threads WHERE id=t.thread_id) ORDER BY t.rowid`)
}

// DeskTasks lists all that was ever handed out to a conversation that is still there.
func (s *Store) DeskTasks(ctx context.Context) ([]DeskTask, error) {
	return s.deskTasks(ctx, `t.thread_id<>'' AND EXISTS(SELECT 1 FROM threads WHERE id=t.thread_id) ORDER BY t.rowid`)
}

func (s *Store) DeskTaskIn(ctx context.Context, tid domain.ThreadID) (DeskTask, error) {
	list, err := s.deskTasks(ctx, `t.thread_id=?`, tid)
	if err == nil && len(list) == 0 {
		err = sql.ErrNoRows
	}
	if err != nil {
		return DeskTask{}, err
	}
	return list[0], nil
}

func (s *Store) deskTasks(ctx context.Context, where string, args ...any) ([]DeskTask, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT t.event_id,t.part,t.thread_id,t.title,t.goal,t.seen,t.created_at,coalesce(i.id,''),coalesce(json_extract(i.item,'$.input_message_id'),''),json_extract(i.item,'$.stop_requested_at') IS NOT NULL
 FROM desk_tasks t LEFT JOIN instructions i ON i.rowid=(SELECT MAX(n.rowid) FROM sessions s JOIN instructions n ON n.session_id=s.id WHERE s.thread_id=t.thread_id AND n.delivery NOT IN ('','undelivered'))
 WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []DeskTask
	for rows.Next() {
		var t DeskTask
		var at string
		if err = rows.Scan(&t.Event, &t.Part, &t.Thread, &t.Title, &t.Goal, &t.Seen, &at, &t.Turn, &t.Input, &t.Halted); err != nil {
			return nil, err
		}
		t.At = parseTime(at)
		out = append(out, t)
	}
	return out, rows.Err()
}

// DeskLeftPrefix begins the number of what Alex says about the inbox itself, which is no
// news to it.
const DeskLeftPrefix = "desk-left-"

// DeskNewsIn lists what Alex told the owner in the conversation of the desk when a time had
// come, and the inbox does not have yet.
func (s *Store) DeskNewsIn(ctx context.Context, tid domain.ThreadID) (out []domain.Message, err error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT id,content FROM messages m WHERE thread_id=? AND sender_type='system' AND sender_id=? AND recalled=0 AND id NOT GLOB ?||'*'
 AND NOT EXISTS(SELECT 1 FROM desk_events WHERE key='news:'||m.id) ORDER BY rowid`, tid, NewsSender, DeskLeftPrefix)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var m domain.Message
		if err = rows.Scan(&m.ID, &m.Content); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// DeskSentFrom tells for each piece of work that was handed out which conversations handed it
// out: the one where he asked for it, and the one that was told of it last.
func (s *Store) DeskSentFrom(ctx context.Context) (map[domain.ThreadID][]domain.ThreadID, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT t.thread_id,m.thread_id FROM desk_tasks t JOIN desk_events e ON e.id=t.event_id
 JOIN messages m ON m.external_msg_id=substr(e.key,6) AND m.external_msg_id<>'' WHERE e.kind='said' AND t.thread_id<>''
 UNION SELECT t.thread_id,s.thread_id FROM desk_tasks t JOIN desk_events e ON e.id=t.event_id
 JOIN instructions i ON i.id=e.turn JOIN sessions s ON s.id=i.session_id WHERE t.thread_id<>''`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	from := map[domain.ThreadID][]domain.ThreadID{}
	for rows.Next() {
		var work, asker domain.ThreadID
		if err = rows.Scan(&work, &asker); err != nil {
			return nil, err
		}
		from[work] = append(from[work], asker)
	}
	return from, rows.Err()
}

// DeskOrigins links a retry to the task that caused it. A request split into
// several parts creates separate tasks, even if they have identical titles.
// For the seats, keep the owner's own work, skipping words passed elsewhere
// and requests represented by their dispatched parts.
func (s *Store) DeskOrigins(ctx context.Context, seats []domain.ThreadID) (map[domain.ThreadID]domain.ThreadID, map[domain.ThreadID]string, error) {
	parents := map[domain.ThreadID]domain.ThreadID{}
	rows, err := s.reader.QueryContext(ctx, `SELECT t.thread_id,e.thread_id FROM desk_tasks t JOIN desk_events e ON e.id=t.event_id
 WHERE e.kind IN ('failed','done','asks') AND e.thread_id<>'' AND t.thread_id<>''
 AND NOT EXISTS(SELECT 1 FROM desk_tasks other WHERE other.event_id=t.event_id AND other.part<>t.part AND other.thread_id<>'')`)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var child, parent domain.ThreadID
		if err := rows.Scan(&child, &parent); err != nil {
			return nil, nil, err
		}
		parents[child] = parent
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	raw, err := json.Marshal(seats)
	if err != nil {
		return nil, nil, err
	}
	words := map[domain.ThreadID]string{}
	said, err := s.reader.QueryContext(ctx, `SELECT value,coalesce((SELECT substr(m.content,1,160) FROM messages m
 JOIN desk_events e ON e.key='said:'||m.external_msg_id
 WHERE m.thread_id=seat.value AND m.sender_type='user' AND m.recalled=0
 AND NOT EXISTS(SELECT 1 FROM system_state WHERE key='`+repeatedKey+`'||m.id)
 AND NOT EXISTS(SELECT 1 FROM desk_tasks d WHERE d.event_id=e.id AND d.thread_id<>'')
 ORDER BY m.rowid DESC LIMIT 1),'') FROM json_each(?) seat`, string(raw))
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = said.Close() }()
	for said.Next() {
		var id domain.ThreadID
		var text string
		if err := said.Scan(&id, &text); err != nil {
			return nil, nil, err
		}
		words[id] = publicMessageText(text)
	}
	return parents, words, said.Err()
}

// DeskResults reads only delivery fields, without fetching message bodies,
// diffs or file lists on every progress refresh. Select whole results before
// joining their products so that a missing receipt can never be cut off.
func (s *Store) DeskResults(ctx context.Context, tips map[string]string) ([]Result, error) {
	live, err := json.Marshal(tips)
	if err != nil {
		return nil, err
	}
	rows, err := s.reader.QueryContext(ctx, `WITH recent AS (
 SELECT r.id,r.title,r.summary,r.thread_id,r.mission_id,r.created_at,r.changed_at,r.guessed,r.rowid AS n
 FROM results r LEFT JOIN threads t ON t.id=r.thread_id
 WHERE r.closed='' AND (r.thread_id='' OR t.archived_at='' AND `+hisOwn+`)
 AND NOT EXISTS(SELECT 1 FROM missions m WHERE m.id=r.mission_id AND `+missionState+` IN ('archived','completed'))
 AND EXISTS(SELECT 1 FROM products WHERE result_id=r.id AND state NOT IN ('dropped','replaced'))
 ORDER BY r.changed_at DESC,r.rowid DESC)
 SELECT r.id,r.title,r.summary,r.thread_id,r.mission_id,r.created_at,r.changed_at,r.guessed,
 p.created_at,p.changed_at,p.thread_id,p.mission_id,p.message_id,p.kind,p.commit_id,p.state,p.known,p.reason,p.asset_id,p.unchecked,
 p.commit_id<>'' AND p.repository<>'' AND NOT EXISTS(SELECT 1 FROM product_release_misses WHERE repository=p.repository)
 AND NOT EXISTS(SELECT 1 FROM products x WHERE x.repository=p.repository AND x.known=1 AND x.state IN ('queued','checking','staging','held','failed','live')),
 p.state='committed' AND EXISTS(SELECT 1 FROM product_release_misses m JOIN json_each(?) t ON t.key=m.board AND t.value=m.tip
 WHERE m.patch_checked=1 AND m.product_id=p.id AND m.commit_id=p.commit_id AND m.node_id=p.node_id AND m.repository=p.repository)
 FROM recent r JOIN products p ON p.result_id=r.id WHERE p.state NOT IN ('replaced','dropped')
 ORDER BY r.changed_at DESC,r.n DESC,p.rowid DESC`, string(live))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var list []Result
	for rows.Next() {
		var r Result
		var p Product
		var created, changed, made, updated string
		if err := rows.Scan(&r.ID, &r.Title, &r.Summary, &r.Thread, &r.Mission, &created, &changed, &r.Guessed, &made, &updated, &p.Thread, &p.Mission, &p.Message, &p.Kind, &p.Commit, &p.State, &p.Known, &p.Reason, &p.Asset, &p.Unchecked, &p.Untracked, &p.Excluded); err != nil {
			return nil, err
		}
		if len(list) == 0 || list[len(list)-1].ID != r.ID {
			r.At, r.Changed = parseTime(created), parseTime(changed)
			list = append(list, r)
		}
		p.At, p.Changed = parseTime(made), parseTime(updated)
		last := &list[len(list)-1]
		last.Products = append(last.Products, p)
	}
	return list, rows.Err()
}

// OpenDeskDelays are withdrawn when work moves, even if the desk never sat.
func (s *Store) OpenDeskDelays(ctx context.Context) ([]DeskEvent, error) {
	return s.deskEvents(ctx, `kind='delay' AND state IN ('open','todo','waiting','unhandled')`)
}

// DeskDelayAt survives delivery and restarts. Reading a notice never resets
// the grace period for the original assignment.
func (s *Store) DeskDelayAt(ctx context.Context, key string) (time.Time, error) {
	var at string
	err := s.reader.QueryRowContext(ctx, `SELECT created_at FROM desk_events WHERE key=? AND kind='delay' AND state<>'dismissed'`, key).Scan(&at)
	return parseTime(at), err
}
