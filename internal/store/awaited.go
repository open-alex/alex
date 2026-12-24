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
	Status  string           // see TriggerRun
	Reply   domain.MessageID
	Failure string
	Ended   time.Time
	Ahead   bool      // something else that came of them has not run yet
	Later   time.Time // when the last of what else came of them ended
	Closed  bool      // a turn for something else has come since
	Told    bool      // for other words of his that led to the same answer

	row  int64
	open bool
}

// awaitedStep is a turn in a conversation or a step of its mission.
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
// What came of his words is the turn they began, up to the next one he began, or in a
// mission, whose work goes on whatever else he says, up to the next words he awaits.
// If he stopped the turn himself, what he says next is the same thing in other words.
// What he had put off comes of the words he said then.
func (s *Store) AwaitedTurns(ctx context.Context, action string) (out []Awaited, err error) {
	rows, err := s.reader.QueryContext(ctx, `WITH asked AS (SELECT m.id, m.rowid AS n, m.content, t.id AS thread, t.mission_id, o.id IS NULL AS open
  FROM system_state r JOIN messages m ON m.id=substr(r.key,15,length(r.key)-15-length(?1)) JOIN threads t ON t.id=m.thread_id
  LEFT JOIN outbox o ON o.idempotency_key='notice-job-'||m.id
  WHERE r.key GLOB 'owner-request:*:'||?1 AND r.value<>'')
SELECT * FROM asked WHERE thread IN (SELECT thread FROM asked WHERE open) ORDER BY n`, action)
	if err != nil {
		return nil, err
	}
	var all []Awaited
	for rows.Next() {
		var a Awaited
		if err = rows.Scan(&a.Message, &a.row, &a.Text, &a.Thread, &a.Mission, &a.open); err != nil {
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
		if !a.open || !a.follow(steps[a.Thread], all) {
			continue
		}
		if err = s.howItEnded(ctx, &a, steps[a.Thread]); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, nil
}

// askedFor is the row of the words with which the owner had something put off, or 0 if
// he did so on the page.
const askedFor = `COALESCE((SELECT m.rowid FROM system_state r JOIN messages m ON m.id=substr(r.key,15,instr(substr(r.key,15),':')-1)
 WHERE r.key GLOB 'owner-request:*' AND r.value<>'' AND json_extract(r.value,'$.wait_id')=`

// stepsOf lists the turns of a conversation and the steps of its mission as they were
// put down. What is waited for is the last of them. A mission that is paused or closed
// takes no more.
func (s *Store) stepsOf(ctx context.Context, a Awaited) (out []awaitedStep, err error) {
	rows, err := s.reader.QueryContext(ctx, `WITH m AS (SELECT id FROM missions WHERE id=?2 AND status='active')
SELECT i.rowid,i.id,i.status,i.source='mission',COALESCE(s.thread_id,json_extract(i.item,'$.thread_id'),''),COALESCE(k.id,''),COALESCE(k.rowid,0),COALESCE(k.content,''),
  COALESCE(k.sender_type='user' AND k.sender_id NOT IN ('handoff','mission'),0),COALESCE(json_extract(i.item,'$.reply_message_id'),''),i.updated_at,
  CASE WHEN json_extract(i.item,'$.wait_id')<>'' THEN `+askedFor+`json_extract(i.item,'$.wait_id')),0) ELSE 0 END
 FROM instructions i LEFT JOIN sessions s ON s.id=i.session_id LEFT JOIN messages k ON k.id=json_extract(i.item,'$.input_message_id')
 WHERE i.session_id IN (SELECT id FROM sessions WHERE thread_id=?1) OR i.source='mission' AND i.mission_id=?2 AND (i.status<>'pending' OR EXISTS(SELECT 1 FROM m))
UNION ALL SELECT ?3,t.id,'pending',1,'','',0,'',0,'','',`+askedFor+`t.id),0)
 FROM m JOIN mission_workspace w ON w.mission_id=m.id AND w.control_json<>'' JOIN triggers t ON t.id=json_extract(w.control_json,'$.wait_id') AND t.enabled=1 AND t.paused_by_restore=0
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

// follow finds the last turn that came of his words, and what else did. It reports
// false if there is none or it goes on.
func (a *Awaited) follow(steps []awaitedStep, all []Awaited) bool {
	turns := slices.DeleteFunc(slices.Clone(steps), func(t awaitedStep) bool {
		return t.thread != a.Thread || t.input == ""
	})
	begun := turnFor(turns, a.row)
	if begun < 0 {
		return false
	}
	next := int64(math.MaxInt64)
	for _, o := range all {
		if i := turnFor(turns, o.row); o.Thread == a.Thread && i > begun {
			next = min(next, turns[i].row)
		}
	}
	for i := begun + 1; i < len(turns) && a.Mission == ""; i++ {
		if t := turns[i]; t.spoken && t.input != a.Message && turns[i-1].status != "interrupted" {
			next = min(next, t.row)
			break
		}
	}
	a.Closed = next < math.MaxInt64
	last := turns[begun]
	came := func(t awaitedStep) bool {
		at := t.row
		if i := turnFor(turns, t.asked); t.asked > 0 && i >= 0 {
			at = turns[i].row
		}
		return t.row == turns[begun].row || at >= turns[begun].row && (at < next || !a.Closed)
	}
	for i, t := range turns {
		if came(t) {
			last = t
			if a.Input = t.input; t.spoken && i > begun && turns[i-1].status == "interrupted" {
				a.Text = t.text
			}
		}
	}
	for _, t := range steps {
		switch {
		case !t.step || t.id == last.id || !came(t):
		case t.status == "pending" || t.status == "in_flight":
			a.Ahead = true
		case t.at.After(a.Later):
			a.Later = t.at
		}
	}
	a.Turn, a.Input, a.Step, a.Status, a.Reply, a.Ended = last.id, last.input, last.step, last.status, last.reply, last.at
	return last.status != "in_flight"
}

// howItEnded adds what a conversation has of its last turn.
func (s *Store) howItEnded(ctx context.Context, a *Awaited, steps []awaitedStep) error {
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
