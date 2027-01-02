package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// Alex wakes the desk by itself, and often enough there is nothing new to tell. What a turn
// there was told of is kept with what the model then put down about each, so that it can be
// decided once, when the turn has ended, whether the owner's page shows its answer or only the
// time. The words of the answer are never looked at, and whatever is not on record is shown.

const deskReportsKey = "desk-reports-since"

func (s *Store) migrateDeskChecks(ctx context.Context) error {
	if _, err := s.writer.ExecContext(ctx, `
 CREATE TABLE IF NOT EXISTS desk_checks(
   turn TEXT NOT NULL, event_id TEXT NOT NULL, was TEXT NOT NULL, began TEXT NOT NULL,
   unchanged INTEGER NOT NULL DEFAULT 0, quiet TEXT NOT NULL DEFAULT '', PRIMARY KEY(turn,event_id)
 );
 CREATE INDEX IF NOT EXISTS idx_desk_checks_event ON desk_checks(event_id);
 CREATE INDEX IF NOT EXISTS idx_desk_checks_quiet ON desk_checks(quiet) WHERE quiet<>'';`); err != nil {
		return err
	}
	_, err := s.writer.ExecContext(ctx, `INSERT OR IGNORE INTO system_state(key,value) VALUES(?,?)`, deskReportsKey, nowRFC3339())
	return err
}

// DeskReportsSince is from when on the page shows what the desk answers when Alex wakes it.
// Before that nobody put down whether there was anything new.
func (s *Store) DeskReportsSince(ctx context.Context) (time.Time, error) {
	at, err := s.GetSystemState(ctx, deskReportsKey)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, nil
	}
	return parseTime(at), err
}

// quietKinds is DeskEvent.Quiet in SQL: nothing has to be said about these.
const quietKinds = `('delay','routed','began','halted','told')`

// PutUnchanged keeps whether the turn found anything new about something it was told of.
// known is false if it was not told of it.
func (s *Store) PutUnchanged(ctx context.Context, turn, event string, unchanged bool) (known bool, err error) {
	res, err := s.writer.ExecContext(ctx, `UPDATE desk_checks SET unchanged=? WHERE turn=? AND event_id=?`, unchanged, turn, event)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// allUnchanged holds for a turn that said so of everything it was told of, where that can be:
// something that was put off before, a time that has come, or what Alex has shown him already.
// Work that came to an end, or a condition that was met, is news by itself.
const allUnchanged = `EXISTS(SELECT 1 FROM desk_checks WHERE turn=?1) AND NOT EXISTS(
 SELECT 1 FROM desk_checks c LEFT JOIN desk_events d ON d.id=c.event_id WHERE c.turn=?1 AND NOT coalesce(c.unchanged AND (c.was='todo' OR d.kind='due' AND (d.key GLOB 'news:*'
  OR EXISTS(SELECT 1 FROM instructions w JOIN triggers t ON t.id=json_extract(w.item,'$.wait_id') WHERE json_extract(w.item,'$.input_message_id')=substr(d.key,6) AND ` + waitKind + `='time'))),0))`

// SaysUnchanged tells whether a turn that goes on has put down so far that nothing is new.
func (s *Store) SaysUnchanged(ctx context.Context, turn string) (yes bool, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT `+allUnchanged, turn).Scan(&yes)
	return yes, err
}

// FoundNothing decides whether a turn of the desk that has ended well had nothing to tell him,
// and keeps that. What it put down about that has to agree with all else that is on record:
// one new failure, release or question to him, and its answer is shown.
func (s *Store) FoundNothing(ctx context.Context, turn string, desk domain.ThreadID) (bool, error) {
	var quiet bool
	// Alex began it, nobody else had it before, and he said nothing meanwhile. It asked him
	// nothing, handed nothing out, changed no file, and nothing is about to be left to him.
	err := s.reader.QueryRowContext(ctx, `SELECT `+allUnchanged+`
 AND NOT EXISTS(SELECT 1 FROM desk_checks c JOIN desk_events d ON d.id=c.event_id WHERE c.turn=?1 AND (d.state NOT IN ('todo','settled','dismissed') OR d.state='todo' AND d.woken>=?2))
 AND EXISTS(SELECT 1 FROM instructions i JOIN messages m ON m.id=json_extract(i.item,'$.input_message_id') WHERE i.id=?1 AND i.prior_id='' AND coalesce(i.files,'') IN ('','[]','null')
  AND m.sender_type='system' AND m.sender_id='hub-control')
 AND NOT EXISTS(SELECT 1 FROM instructions f WHERE f.source='followup' AND f.status='sent' AND json_extract(f.item,'$.turn')=?1)
 AND NOT EXISTS(SELECT 1 FROM owner_choices WHERE turn=?1)
 AND NOT EXISTS(SELECT 1 FROM desk_remainders r WHERE r.turn=?1 AND r.closed='' AND (r.kind='missing'
  OR r.kind='need_owner' AND NOT EXISTS(SELECT 1 FROM desk_remainders o WHERE o.thread_id=r.thread_id AND o.kind=r.kind AND o.title=r.title AND o.rowid<r.rowid)))
 AND NOT EXISTS(SELECT 1 FROM desk_checks c JOIN desk_tasks t ON t.event_id=c.event_id WHERE c.turn=?1 AND rtrim(t.created_at,'Z')>=rtrim(c.began,'Z'))`, turn, deskWakes).Scan(&quiet)
	if err != nil || !quiet {
		return false, err
	}
	rows, err := s.reader.QueryContext(ctx, `SELECT event_id FROM desk_checks WHERE turn=?`, turn)
	if err != nil {
		return false, err
	}
	events, err := readStrings(rows)
	if err != nil {
		return false, err
	}
	for _, event := range events {
		if news, err := s.newsAbout(ctx, turn, event, desk); err != nil || news {
			return false, err
		}
	}
	_, err = s.writer.ExecContext(ctx, `UPDATE desk_checks SET quiet=? WHERE turn=?`, nowRFC3339(), turn)
	return err == nil, err
}

// WasQuiet tells whether a turn has ended and found nothing new.
func (s *Store) WasQuiet(ctx context.Context, turn string) (yes bool, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM desk_checks WHERE turn=? AND quiet<>'')`, turn).Scan(&yes)
	return yes, err
}

// workFor lists the conversations that something at the desk is done in: what it is about, what
// was handed out for it, and what was handed out again after that.
const workFor = `work(id) AS (SELECT thread_id FROM desk_events WHERE id=?2 AND thread_id<>''
 UNION SELECT thread_id FROM desk_tasks WHERE event_id=?2 AND thread_id<>''
 UNION SELECT t.thread_id FROM work w JOIN desk_events d ON d.thread_id=w.id JOIN desk_tasks t ON t.event_id=d.id WHERE t.thread_id<>'')`

// newsAbout looks for what was put on record since the desk last looked at a matter: a release or
// what stopped one, a turn that broke, or something that waits for him.
func (s *Store) newsAbout(ctx context.Context, turn, event string, desk domain.ThreadID) (news bool, err error) {
	err = s.reader.QueryRowContext(ctx, `WITH RECURSIVE `+workFor+`, own(id) AS (SELECT id FROM work UNION SELECT ?3),
 looked(at) AS (SELECT rtrim(coalesce(
  (SELECT max(c.began) FROM desk_checks c JOIN desk_events d ON d.id=c.event_id WHERE c.turn<>?1 AND (c.event_id=?2 OR d.thread_id IN (SELECT id FROM work))),
  (SELECT max(began) FROM desk_checks WHERE turn<>?1 AND (SELECT kind FROM desk_events WHERE id=?2)='due'),
  (SELECT created_at FROM desk_events WHERE id=?2),''),'Z'))
 SELECT EXISTS(SELECT 1 FROM products WHERE thread_id IN (SELECT id FROM own) AND state IN ('live','in_effect','failed','held') AND rtrim(changed_at,'Z')>(SELECT at FROM looked))
 OR EXISTS(SELECT 1 FROM owner_choices WHERE thread_id IN (SELECT id FROM own) AND state='open' AND rtrim(created_at,'Z')>(SELECT at FROM looked))
 OR EXISTS(SELECT 1 FROM desk_remainders WHERE thread_id IN (SELECT id FROM work) AND kind='need_owner' AND closed='' AND rtrim(created_at,'Z')>(SELECT at FROM looked))
 OR EXISTS(SELECT 1 FROM desk_events WHERE thread_id IN (SELECT id FROM work) AND kind IN ('failed','asks') AND rtrim(created_at,'Z')>(SELECT at FROM looked))
 OR EXISTS(SELECT 1 FROM work w JOIN instructions i ON i.rowid=(SELECT max(n.rowid) FROM sessions s JOIN instructions n ON n.session_id=s.id WHERE s.thread_id=w.id)
  WHERE i.status='failed' AND rtrim(i.updated_at,'Z')>(SELECT at FROM looked))`, turn, event, desk).Scan(&news)
	return news, err
}

// DeskCheck is a turn that found nothing new about a matter.
type DeskCheck struct {
	Turn, Event string
	Reply       domain.MessageID // what it answered, which the page leaves out
	Thread      domain.ThreadID  // where that stands
	About       []domain.ThreadID
	At          time.Time
}

// DeskChecks lists those of a stretch of time, the earliest first. The zero time is no limit.
func (s *Store) DeskChecks(ctx context.Context, from, to time.Time) ([]DeskCheck, error) {
	until := "~"
	if !to.IsZero() {
		until = to.UTC().Format(time.RFC3339Nano)
	}
	rows, err := s.reader.QueryContext(ctx, `SELECT c.turn,c.event_id,m.id,m.thread_id,c.quiet FROM desk_checks c
 JOIN desk_events d ON d.id=c.event_id JOIN instructions i ON i.id=c.turn JOIN messages m ON m.id=json_extract(i.item,'$.reply_message_id') AND m.recalled=0
 WHERE c.quiet<>'' AND rtrim(c.quiet,'Z')>=rtrim(?,'Z') AND rtrim(c.quiet,'Z')<rtrim(?,'Z') ORDER BY c.quiet,c.rowid`, from.UTC().Format(time.RFC3339Nano), until)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []DeskCheck
	for rows.Next() {
		var c DeskCheck
		var at string
		if err = rows.Scan(&c.Turn, &c.Event, &c.Reply, &c.Thread, &at); err != nil {
			return nil, err
		}
		c.At = parseTime(at)
		out = append(out, c)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if out[i].About, err = s.workFor(ctx, out[i].Event); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Store) workFor(ctx context.Context, event string) (out []domain.ThreadID, err error) {
	rows, err := s.reader.QueryContext(ctx, `WITH RECURSIVE `+workFor+` SELECT id FROM work WHERE ?1=?1`, "", event)
	if err != nil {
		return nil, err
	}
	ids, err := readStrings(rows)
	for _, id := range ids {
		out = append(out, domain.ThreadID(id))
	}
	return out, err
}

// DeskHeard is what a turn of the desk was told of, and how that was left.
type DeskHeard struct {
	Event  string
	His    bool // only he can take it further
	Failed bool // work did not come to its end, and was not handed out again
}

func (s *Store) DeskHeard(ctx context.Context, turns []string) (map[string][]DeskHeard, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT c.turn,c.event_id,d.state='waiting' AND NOT EXISTS(SELECT 1 FROM desk_checks n WHERE n.event_id=c.event_id AND n.began>c.began),
 d.kind='failed' AND NOT EXISTS(SELECT 1 FROM desk_tasks WHERE event_id=d.id)
 FROM desk_checks c JOIN desk_events d ON d.id=c.event_id WHERE c.turn IN (SELECT value FROM json_each(?)) ORDER BY c.rowid`, jsonList(turns))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string][]DeskHeard{}
	for rows.Next() {
		var turn string
		var t DeskHeard
		if err = rows.Scan(&turn, &t.Event, &t.His, &t.Failed); err != nil {
			return nil, err
		}
		out[turn] = append(out[turn], t)
	}
	return out, rows.Err()
}

// DeskEventAsks is what was to be done once a time had come, if that is what reached the desk.
func (s *Store) DeskEventAsks(ctx context.Context, id string) (what string, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT coalesce((SELECT substr(t.prompt,1,160) FROM desk_events d
 JOIN instructions w ON json_extract(w.item,'$.input_message_id')=substr(d.key,6) JOIN triggers t ON t.id=json_extract(w.item,'$.wait_id')
 WHERE d.id=? AND d.kind='due'),'')`, id).Scan(&what)
	return what, err
}

// DeskOnlyTask is the piece of work that was handed out for something at the desk, if it was one.
func (s *Store) DeskOnlyTask(ctx context.Context, event string) (id domain.ThreadID, title string, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT coalesce(min(thread_id),''),coalesce(min(title),'') FROM desk_tasks WHERE event_id=? AND thread_id<>'' HAVING count(*)=1`, event).Scan(&id, &title)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return id, title, err
}

func readStrings(rows *sql.Rows) (out []string, err error) {
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var one string
		if err = rows.Scan(&one); err != nil {
			return nil, err
		}
		out = append(out, one)
	}
	return out, rows.Err()
}
