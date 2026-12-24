package store

import (
	"cmp"
	"context"
	"math"
	"slices"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// Awaited is something the owner said and wanted to hear of once it is over.
type Awaited struct {
	Message domain.MessageID // his words
	Text    string           // or what he said instead once he had stopped that
	Thread  domain.ThreadID
	Mission domain.MissionID
	Turn    string           // the last one that came of them
	Input   domain.MessageID // what began it
	Step    bool             // it did not begin with words in this conversation
	Status  string           // see TriggerRun, "interrupted" also if he did away with it before it ran
	Reply   domain.MessageID
	Failure string
	Ended   time.Time
	Later   time.Time // when the last of what else came of them ended
	Closed  bool      // a turn for something else has come since
	Told    bool      // for other words of his that led to the same answer

	row int64
}

// awaitedStep is a turn in a conversation, a step of its mission or something put off.
type awaitedStep struct {
	row    int64
	id     string
	status string
	step   bool
	thread domain.ThreadID
	input  domain.MessageID // what began it
	said   int64            // the row of that
	text   string
	spoken bool
	reply  domain.MessageID
	at     time.Time
	asked  int64 // the row of what he said when he had this put off
}

// AwaitedTurns lists what has come to an end and nobody was told of yet. action is the
// request that asked for it.
//
// What came of his words is the turn they began, with the steps up to the next words and
// whatever was put off in it. If he stopped the turn himself, what he says next is the
// same thing in other words. Nothing else he says there belongs to it or holds it up.
func (s *Store) AwaitedTurns(ctx context.Context, action string) (out []Awaited, err error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT m.id, m.rowid, m.content, t.id, t.mission_id
 FROM system_state r JOIN messages m ON m.id=substr(r.key,15,length(r.key)-15-length(?1)) JOIN threads t ON t.id=m.thread_id
 WHERE r.key GLOB 'owner-request:*:'||?1 AND r.value<>'' AND NOT EXISTS(SELECT 1 FROM outbox WHERE idempotency_key='notice-job-'||m.id)
 ORDER BY m.rowid`, action)
	if err != nil {
		return nil, err
	}
	var all []Awaited
	for rows.Next() {
		var a Awaited
		if err = rows.Scan(&a.Message, &a.row, &a.Text, &a.Thread, &a.Mission); err != nil {
			break
		}
		all = append(all, a)
	}
	if err = cmp.Or(err, rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	steps := map[domain.ThreadID][]awaitedStep{}
	for _, a := range all {
		if _, ok := steps[a.Thread]; !ok {
			if steps[a.Thread], err = s.stepsOf(ctx, a); err != nil {
				return nil, err
			}
		}
		if !a.follow(steps[a.Thread]) {
			continue
		}
		if err = s.howItEnded(ctx, &a, steps[a.Thread]); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, nil
}

// stepsOf lists the turns of a conversation and the steps of its mission as they were
// put down. After them comes what his words had put off without a turn yet: a wait goes
// on, or he has done away with it, and a schedule tells by itself what comes of it. A
// wait that is extended, or set anew on the page, is still that of the words before.
func (s *Store) stepsOf(ctx context.Context, a Awaited) (out []awaitedStep, err error) {
	rows, err := s.reader.QueryContext(ctx, `WITH said AS MATERIALIZED (SELECT k.rowid AS n, substr(r.key,16+length(k.id)) AS what, r.value
  FROM messages k JOIN system_state r ON r.key>'owner-request:'||k.id||':' AND r.key<'owner-request:'||k.id||';' WHERE k.thread_id=?1 AND r.value<>''),
waits AS (SELECT t.id, t.mission_id, t.enabled, t.last_run_at, t.rowid AS n, (SELECT said.n FROM triggers o JOIN said ON json_extract(said.value,'$.wait_id')=o.id
   WHERE o.mission_id=t.mission_id AND o.rowid<=t.rowid AND said.what<>'extend_wait' ORDER BY o.rowid DESC LIMIT 1) AS asked
  FROM triggers t WHERE t.kind='condition' AND t.mission_id IN (SELECT o.mission_id FROM said JOIN triggers o ON o.id=json_extract(said.value,'$.wait_id')))
SELECT i.rowid,i.id,i.status,i.source='mission',COALESCE(s.thread_id,json_extract(i.item,'$.thread_id'),''),COALESCE(k.id,''),COALESCE(k.rowid,0),COALESCE(k.content,''),
  COALESCE(k.sender_type='user' AND k.sender_id NOT IN ('handoff','mission'),0),COALESCE(json_extract(i.item,'$.reply_message_id'),''),i.updated_at,
  COALESCE((SELECT asked FROM waits WHERE id=json_extract(i.item,'$.wait_id')),0)
 FROM instructions i LEFT JOIN sessions s ON s.id=i.session_id LEFT JOIN messages k ON k.id=json_extract(i.item,'$.input_message_id')
 WHERE i.session_id IN (SELECT id FROM sessions WHERE thread_id=?1) OR i.source='mission' AND i.mission_id=?2
UNION ALL SELECT ?3,id,iif(enabled,'pending','interrupted'),1,?1,'',0,'',0,'',COALESCE(last_run_at,''),asked
 FROM (SELECT *,MAX(n) FROM waits WHERE asked>0 GROUP BY asked) w
 WHERE NOT EXISTS(SELECT 1 FROM instructions WHERE mission_id=w.mission_id AND json_extract(item,'$.wait_id')=w.id)
UNION ALL SELECT ?3,what,'interrupted',1,?1,'',0,'',0,'','',n FROM said WHERE what GLOB 'schedule:*'
ORDER BY 1`, a.Thread, a.Mission, int64(math.MaxInt64))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var t awaitedStep
		var at string
		if err = rows.Scan(&t.row, &t.id, &t.status, &t.step, &t.thread, &t.input, &t.said, &t.text, &t.spoken, &t.reply, &at, &t.asked); err != nil {
			return nil, err
		}
		t.at = parseTime(at)
		out = append(out, t)
	}
	return out, rows.Err()
}

// turnFor is the turn that words led to: the one they began or, if they were said
// while one was running, that one.
func turnFor(turns []awaitedStep, words int64) (at int) {
	at = -1
	for i, t := range turns {
		if t.said == words {
			return i
		}
		if t.said > 0 && t.said < words {
			at = i
		}
	}
	return at
}

// follow finds the last thing that came of his words, and what else did. It reports
// false if there is none or some of it goes on.
func (a *Awaited) follow(steps []awaitedStep) bool {
	turns := slices.DeleteFunc(slices.Clone(steps), func(t awaitedStep) bool {
		return t.thread != a.Thread || t.input == ""
	})
	begun, next := turnFor(turns, a.row), int64(math.MaxInt64)
	if begun < 0 {
		return false
	}
	own := func(t awaitedStep) bool {
		at := t.row
		if i := turnFor(turns, t.asked); t.asked > 0 && i >= 0 {
			at = turns[i].row
		}
		return at >= turns[begun].row && at < next
	}
	said := turns[begun].said
	for i, t := range turns[begun+1:] {
		if !t.spoken || t.said == said { // or another executor went on with it
			continue
		}
		if before := turns[begun+i]; before.status != "interrupted" || !own(before) {
			next = t.row
			break
		}
		a.Text, a.row, said = t.text, t.said, t.said
	}
	a.Closed = next < math.MaxInt64
	last := turns[begun]
	for _, t := range steps {
		switch gone := t.input == "" && t.status == "interrupted"; {
		case !own(t) || gone && t.asked != a.row:
		case t.status == "pending" || t.status == "in_flight":
			return false
		case gone || t.input != "" && t.thread == a.Thread:
			last = t
		case t.at.After(a.Later):
			a.Later = t.at
		}
	}
	a.Turn, a.Input, a.Step, a.Status, a.Reply, a.Ended = last.id, last.input, last.step, last.status, last.reply, last.at
	return true
}

// howItEnded adds what a conversation has of its last turn.
func (s *Store) howItEnded(ctx context.Context, a *Awaited, steps []awaitedStep) error {
	if a.Input == "" {
		return nil
	}
	i := slices.IndexFunc(steps, func(t awaitedStep) bool { return t.id == a.Turn })
	end := int64(math.MaxInt64)
	for _, t := range steps[i+1:] {
		if t.thread == a.Thread && t.said > 0 {
			end = min(end, t.said)
		}
	}
	if !a.Step { // only a turn that words began keeps its answer
		end = 0
	}
	return s.reader.QueryRowContext(ctx, `WITH r AS (SELECT COALESCE(NULLIF(?1,''),(SELECT id FROM messages WHERE thread_id=?2 AND sender_type='assistant' AND recalled=0 AND rowid>?3 AND rowid<?4 ORDER BY rowid DESC LIMIT 1),'') AS id)
SELECT r.id,COALESCE((SELECT content FROM messages WHERE thread_id=?2 AND rowid>?3 AND sender_type='system' AND content LIKE '[error%' ORDER BY rowid LIMIT 1),''),
 EXISTS(SELECT 1 FROM outbox WHERE idempotency_key GLOB 'notice-job-*' AND status<>'canceled' AND json_extract(payload_json,'$.say') IN (r.id,?5)) FROM r`,
		a.Reply, a.Thread, steps[i].said, end, a.Input).Scan(&a.Reply, &a.Failure, &a.Told)
}
