package store

import (
	"cmp"
	"context"
	"database/sql"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// DailyFeedback is an on-demand read. Keep references to the original
// messages, not their text, the answers, or a history of report views.
type DailyFeedback struct {
	From     string         `json:"from"`
	Through  string         `json:"through"`
	Recent   []DailyTopic   `json:"recent"`
	Repeated []DailyTopic   `json:"repeated"`
	Failures []DailyTopic   `json:"failures"`
	Inactive []InactiveGoal `json:"inactive"`
}

type DailyTopic struct {
	Title   string        `json:"title"`
	Records []DailyRecord `json:"records"`
	Timed   int           `json:"timed"`
	Millis  int64         `json:"millis"`
}

type DailyRecord struct {
	Thread  domain.ThreadID  `json:"thread"`
	Message domain.MessageID `json:"message"`
	At      string           `json:"at"`
}

type InactiveGoal struct {
	ID    domain.MissionID `json:"id"`
	Title string           `json:"title"`
	Last  string           `json:"last"`
}

// Treat a mixed, revoked or recalled conversation as a whole. A local title
// is not proof of ownership. A private Feishu chat must still belong to the
// same account and have only one private destination.
var dailySources = `WITH private AS MATERIALIZED (
 SELECT t.id, t.title, t.topic_id, t.mission_id FROM threads t
 JOIN agents a ON a.id=t.agent_id AND a.name=?1
 JOIN chats c ON c.id=t.chat_id
 WHERE ` + aMatter + ` AND t.begun_by='owner' AND t.archived_at=''
 AND (c.channel IN ('web','mission') OR (c.channel='feishu' AND ?2<>'' AND (
   SELECT count(DISTINCT json_extract(payload_json,'$.chat_id'))=1 AND
     min(CASE WHEN json_extract(payload_json,'$.chat_type')='p2p'
       AND json_extract(payload_json,'$.chat_id')<>''
       AND json_extract(payload_json,'$.owner_scope')=?2 THEN 1 ELSE 0 END)=1
   FROM outbox WHERE thread_id=t.id AND channel='feishu')))
 AND NOT EXISTS(SELECT 1 FROM sessions WHERE thread_id=t.id AND status='detached_external')
 AND NOT EXISTS(SELECT 1 FROM system_state WHERE key='` + coverageKey("") + `'||t.id)
 AND NOT EXISTS(SELECT 1 FROM messages m LEFT JOIN system_state o ON o.key='owner-word:'||m.id
   WHERE m.thread_id=t.id AND (m.recalled OR (m.sender_type='user' AND
     NOT (coalesce(o.value,'')='web' OR (?2<>'' AND coalesce(o.value,'')='feishu '||?2)))))
)`

// The last delivery of each request decides its outcome. A continuation,
// handoff or extra usage report cannot create another owner request.
var dailyTurns = dailySources + `, attempts AS (
 SELECT m.id AS message,m.created_at,t.id AS thread,coalesce(root.id,t.id) AS topic,coalesce(root.title,t.title) AS title,
 i.status,coalesce(json_extract(i.item,'$.started_at'),'') AS began,
 coalesce(json_extract(i.item,'$.processed_at'),'') AS ended,
 row_number() OVER (PARTITION BY m.id ORDER BY i.rowid DESC) AS attempt
 FROM instructions i JOIN messages m ON m.id=json_extract(i.item,'$.input_message_id')
 JOIN private t ON t.id=m.thread_id LEFT JOIN private root ON root.id=t.topic_id
 JOIN sessions s ON s.id=i.session_id AND s.thread_id=t.id
 WHERE i.source IN ('chat','mission') AND i.delivery NOT IN ('','queued','left')
 AND NOT coalesce(json_extract(i.item,'$.others'),0) AND json_extract(i.item,'$.firing') IS NULL
 AND m.sender_type='user' AND m.sender_id NOT IN ('handoff','trigger')
 AND rtrim(m.created_at,'Z') BETWEEN ?3 AND ?4
 AND NOT EXISTS(SELECT 1 FROM routes WHERE message_key=m.external_msg_id AND m.external_msg_id<>'' AND moved_to<>'')
)
 SELECT message,created_at,thread,topic,title,status,began,ended FROM attempts
 WHERE attempt=1 ORDER BY rtrim(created_at,'Z') DESC,message`

type dailyTopics map[domain.ThreadID]*DailyTopic

func (groups dailyTopics) add(id domain.ThreadID, title string, record DailyRecord) *DailyTopic {
	if groups[id] == nil {
		groups[id] = &DailyTopic{Title: title}
	}
	g := groups[id]
	g.Records = append(g.Records, record)
	return g
}

func (groups dailyTopics) list(minimum int) []DailyTopic {
	out := []DailyTopic{}
	for _, g := range groups {
		if len(g.Records) >= minimum {
			out = append(out, *g)
		}
	}
	slices.SortFunc(out, func(a, b DailyTopic) int {
		return cmp.Or(cmp.Compare(len(b.Records), len(a.Records)), cmp.Compare(a.Title, b.Title), cmp.Compare(a.Records[0].Message, b.Records[0].Message))
	})
	return out
}

func dailyStamp(t time.Time) string { return strings.TrimSuffix(t.UTC().Format(time.RFC3339Nano), "Z") }

// OwnerDaily uses calendar boundaries in the Hub's zone. No fixed 24-hour
// offsets: a local day can last 23 or 25 hours. Both reads share one snapshot.
func (s *Store) OwnerDaily(ctx context.Context, now time.Time, agent, binding string) (DailyFeedback, error) {
	zone := now.Location()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, zone)
	from, week := today.AddDate(0, 0, -1), today.AddDate(0, 0, -6)
	report := DailyFeedback{From: from.Format(time.DateOnly), Through: now.Format("2006-01-02 15:04")}
	tx, err := s.reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return report, err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, dailyTurns, agent, binding, dailyStamp(week), dailyStamp(now))
	if err != nil {
		return report, err
	}
	defer func() { _ = rows.Close() }()
	recent, repeated, failures := dailyTopics{}, dailyTopics{}, dailyTopics{}
	for rows.Next() {
		var r DailyRecord
		var topic domain.ThreadID
		var at, title, status, start, end string
		if err = rows.Scan(&r.Message, &at, &r.Thread, &topic, &title, &status, &start, &end); err != nil {
			return report, err
		}
		when := parseTime(at)
		if when.Before(week) || when.After(now) {
			continue
		}
		r.At = when.In(zone).Format("01-02 15:04")
		repeated.add(topic, title, r)
		if status == "failed" {
			failures.add(topic, title, r)
		}
		if when.Before(from) {
			continue
		}
		g := recent.add(topic, title, r)
		began, ended := parseTime(start), parseTime(end)
		if !began.Before(when) && !ended.Before(began) && !ended.After(now) {
			g.Millis += ended.Sub(began).Milliseconds()
			g.Timed++
		}
	}
	if err = rows.Err(); err != nil {
		return report, err
	}
	report.Recent, report.Repeated, report.Failures = recent.list(1), repeated.list(3), failures.list(2)
	report.Inactive, err = inactiveGoals(ctx, tx, agent, binding, now.AddDate(0, 0, -14))
	return report, err
}

// A "later" receipt points to a goal of its own, sometimes with no
// conversation yet. Check its originating message even in that case.
func inactiveGoals(ctx context.Context, tx *sql.Tx, agent, binding string, cutoff time.Time) ([]InactiveGoal, error) {
	rows, err := tx.QueryContext(ctx, dailySources+`, noted AS (
 SELECT json_extract(CASE WHEN json_valid(r.value) THEN r.value END,'$.mission_id') AS goal, p.id AS allowed
 FROM system_state r LEFT JOIN messages m ON m.id=substr(r.key,15,instr(substr(r.key,15),':')-1) AND m.sender_type='user' AND NOT m.recalled
 LEFT JOIN private p ON p.id=m.thread_id
 WHERE r.key GLOB 'owner-request:*:later:*'
), active AS (
 SELECT m.id,m.title,max(rtrim(m.updated_at,'Z'),
 coalesce((SELECT max(rtrim(t.updated_at,'Z')) FROM threads t WHERE t.mission_id=m.id),''),
 coalesce((SELECT max(rtrim(i.updated_at,'Z')) FROM instructions i WHERE i.mission_id=m.id),'')) AS last
 FROM missions m JOIN agents a ON a.id=m.agent_id AND a.name=?1
 JOIN mission_revisions r ON r.id=m.current_revision_id AND r.author_id='owner'
 WHERE m.status IN ('active','blocked','paused','draft')
 AND NOT EXISTS(SELECT 1 FROM noted n WHERE n.goal=m.id AND n.allowed IS NULL)
 AND NOT EXISTS(SELECT 1 FROM threads t LEFT JOIN private p ON p.id=t.id WHERE t.mission_id=m.id AND p.id IS NULL)
 AND NOT EXISTS(SELECT 1 FROM instructions i WHERE i.mission_id=m.id AND i.status IN ('pending','in_flight'))
)
 SELECT id,title,last FROM active WHERE last<=?3 ORDER BY last,id`, agent, binding, dailyStamp(cutoff))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []InactiveGoal{}
	for rows.Next() {
		var goal InactiveGoal
		var last string
		if err := rows.Scan(&goal.ID, &goal.Title, &last); err != nil {
			return nil, err
		}
		if at := parseTime(last + "Z"); !at.IsZero() && !at.After(cutoff) {
			goal.Last = at.In(cutoff.Location()).Format(time.DateOnly)
			out = append(out, goal)
		}
	}
	return out, rows.Err()
}
