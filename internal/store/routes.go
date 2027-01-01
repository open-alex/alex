package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// Classification records the desk consultation separately from the action taken.
// Older routes have no consultation record.
type Classification struct {
	Asked  bool    `json:"asked"`
	Reason string  `json:"reason"`
	Model  string  `json:"model,omitempty"`
	Choice string  `json:"choice,omitempty"`
	Sure   float64 `json:"sure"`
}

func classification(raw string) *Classification {
	var c *Classification
	if raw == "" || json.Unmarshal([]byte(raw), &c) != nil {
		return nil
	}
	return c
}

// Route is one time Alex chose where a sentence goes. It names the message but
// does not repeat it, except in Waiting: that holds the sentence while Alex
// waits for the owner to choose, and is empty again afterwards.
type Route struct {
	Classification *Classification `json:"classification,omitempty"`
	ID             string          `json:"id"`
	At             time.Time       `json:"at"`
	Channel        string          `json:"channel"`
	Message        string          `json:"-"`
	By             string          `json:"by"` // the candidate that chose, or "rule"
	Choice         string          `json:"choice"`
	Sure           float64         `json:"sure"`
	MS             int64           `json:"ms"`
	Skipped        string          `json:"skipped,omitempty"` // why earlier candidates did not answer
	ThreadID       domain.ThreadID `json:"thread_id,omitempty"`
	Picked         string          `json:"picked,omitempty"`   // what the owner chose when asked
	MovedTo        domain.ThreadID `json:"moved_to,omitempty"` // where the owner moved it afterwards
	Waiting        string          `json:"-"`

	Quoted     domain.MessageID      `json:"-"` // the message the owner quoted with this one
	Permission domain.PermissionMode `json:"-"` // picked for this one, empty if it goes by where it ends up
}

const routeColumns = `id,at,channel,message_key,decided_by,choice,sure,ms,skipped,thread_id,picked,moved_to,waiting,quoted,permission,classification`

func (s *Store) SaveRoute(ctx context.Context, r Route) error {
	raw, err := json.Marshal(r.Classification)
	if err != nil {
		return err
	}
	_, err = s.writer.ExecContext(ctx, `INSERT OR REPLACE INTO routes(`+routeColumns+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		r.ID, r.At.UTC().Format(time.RFC3339Nano), r.Channel, r.Message, r.By, r.Choice, r.Sure, r.MS, r.Skipped, r.ThreadID, r.Picked, r.MovedTo, r.Waiting, r.Quoted, r.Permission, string(raw))
	return err
}

// ForgetWaiting drops the sentence kept for a message its author took back.
func (s *Store) ForgetWaiting(ctx context.Context, message string) (forgot bool, err error) {
	for _, sql := range []string{
		`UPDATE routes SET waiting='', picked='dropped' WHERE message_key=? AND message_key<>'' AND waiting<>''`,
		`UPDATE instructions SET item=json_set(item,'$.status','dropped') WHERE source='followup' AND status IN ('held','unsent') AND json_extract(item,'$.request_id')=?`,
	} {
		res, err := s.writer.ExecContext(ctx, sql, message)
		if err != nil {
			return false, err
		}
		n, _ := res.RowsAffected()
		forgot = forgot || n > 0
	}
	return forgot, nil
}

func (s *Store) RecentRoutes(ctx context.Context, limit int) ([]Route, error) {
	return scanRoutes(s.reader.QueryContext(ctx, `SELECT `+routeColumns+` FROM routes ORDER BY rowid DESC LIMIT ?`, limit))
}

// WaitingRoutes are the sentences Alex could not place, latest first.
func (s *Store) WaitingRoutes(ctx context.Context) ([]Route, error) {
	return scanRoutes(s.reader.QueryContext(ctx, `SELECT `+routeColumns+` FROM routes WHERE waiting<>'' ORDER BY rowid DESC`))
}

func (s *Store) RouteByID(ctx context.Context, id string) (Route, error) {
	return oneRoute(scanRoutes(s.reader.QueryContext(ctx, `SELECT `+routeColumns+` FROM routes WHERE id=?`, id)))
}

// ActivePartRoute resolves the one current copy of a split message. An
// explicit move can refer back to the original, but a withdrawn original
// or withdrawal of that current copy must never revive an older version.
func (s *Store) ActivePartRoute(ctx context.Context, part string) (Route, error) {
	suffix := ".from." + part
	list, err := scanRoutes(s.reader.QueryContext(ctx, `SELECT `+routeColumns+` FROM routes
 WHERE moved_to='' AND channel='web' AND id=message_key AND (id=?1 OR substr(id,-length(?2))=?2)
 AND EXISTS (SELECT 1 FROM messages WHERE external_msg_id=?1 AND sender_type='user' AND recalled=0)
 LIMIT 2`, part, suffix))
	if err == nil && len(list) != 1 {
		return Route{}, sql.ErrNoRows
	}
	return oneRoute(list, err)
}

// RouteFor finds the latest record of a sentence by its own number.
func (s *Store) RouteFor(ctx context.Context, message string) (Route, error) {
	return oneRoute(scanRoutes(s.reader.QueryContext(ctx, `SELECT `+routeColumns+` FROM routes WHERE message_key=? AND message_key<>'' ORDER BY rowid DESC LIMIT 1`, message)))
}

func oneRoute(list []Route, err error) (Route, error) {
	if err == nil && len(list) == 0 {
		err = sql.ErrNoRows
	}
	if err != nil {
		return Route{}, err
	}
	return list[0], nil
}

// beganWith is how the first sentence of each conversation was sorted. SQLite takes the
// other columns from the row min() found.
const beganWith = `SELECT thread_id, CASE WHEN picked<>'' THEN picked ELSE choice END AS choice, min(at) FROM routes WHERE thread_id<>'' GROUP BY thread_id`

// ThreadsBegunBy returns the conversations whose first sentence was sorted by
// that choice, or by the owner himself when asked.
func (s *Store) ThreadsBegunBy(ctx context.Context, choice string) (map[domain.ThreadID]bool, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT thread_id FROM (`+beganWith+`) WHERE choice=?`, choice)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[domain.ThreadID]bool{}
	for rows.Next() {
		var id domain.ThreadID
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// RoutesInThread returns what was chosen for the messages of a conversation, by message.
func (s *Store) RoutesInThread(ctx context.Context, tid domain.ThreadID) (map[domain.MessageID]Route, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT m.id,r.id,r.decided_by,r.choice,r.sure,r.picked,r.moved_to,r.quoted,r.ms,r.classification FROM messages m JOIN routes r ON r.message_key=m.external_msg_id
 WHERE m.thread_id=? AND m.external_msg_id<>'' AND m.sender_type='user'`, tid)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[domain.MessageID]Route{}
	for rows.Next() {
		var mid domain.MessageID
		var r Route
		var raw string
		if err = rows.Scan(&mid, &r.ID, &r.By, &r.Choice, &r.Sure, &r.Picked, &r.MovedTo, &r.Quoted, &r.MS, &raw); err != nil {
			return nil, err
		}
		r.Classification = classification(raw)
		out[mid] = r
	}
	return out, rows.Err()
}

func scanRoutes(rows *sql.Rows, err error) ([]Route, error) {
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Route
	for rows.Next() {
		var r Route
		var raw string
		var at string
		if err = rows.Scan(&r.ID, &at, &r.Channel, &r.Message, &r.By, &r.Choice, &r.Sure, &r.MS, &r.Skipped, &r.ThreadID, &r.Picked, &r.MovedTo, &r.Waiting, &r.Quoted, &r.Permission, &raw); err != nil {
			return nil, err
		}
		if r.At, err = time.Parse(time.RFC3339Nano, at); err != nil {
			return nil, err
		}
		r.Classification = classification(raw)
		out = append(out, r)
	}
	return out, rows.Err()
}

// ReopenOutbox gives an answered message its answer row back, because the
// answer was a question and the owner replied to it, or because it is sent after
// all once it was said that it is not. It counts how often, since Feishu shows
// nothing that comes under a number it has seen.
func (s *Store) ReopenOutbox(ctx context.Context, id domain.OutboxID) (again int, err error) {
	err = s.writer.QueryRowContext(ctx, `UPDATE outbox SET status='pending', retry_count=0, updated_at=?,
 payload_json=json_set(json_remove(payload_json,'$.text','$.shown.state','$.outage'),'$.shown.again',coalesce(json_extract(payload_json,'$.shown.again'),0)+1) WHERE id=?
 RETURNING json_extract(payload_json,'$.shown.again')`, nowRFC3339(), string(id)).Scan(&again)
	return again, err
}

// CloseOutbox settles a row with what one of its answers came to, unless it was
// opened again since for another one.
func (s *Store) CloseOutbox(ctx context.Context, id domain.OutboxID, status string, again int) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE outbox SET status=?, retry_count=0, updated_at=?
 WHERE id=? AND status='pending' AND coalesce(json_extract(payload_json,'$.shown.again'),0)=?`, status, nowRFC3339(), string(id), again)
	return err
}

// ThreadOfNotice finds the conversation of a card Alex sent by itself. A card
// about several events names none, even if only one event has a conversation.
func (s *Store) ThreadOfNotice(ctx context.Context, card string) (id domain.ThreadID, err error) {
	err = s.reader.QueryRowContext(ctx, `WITH told AS (SELECT replace(replace(substr(idempotency_key,8),'void-',''),'job-','') AS about,
    json_extract(payload_json,'$.notice_thread') AS topic FROM outbox
  WHERE ?1<>'' AND idempotency_key LIKE 'notice-%' AND CASE WHEN json_valid(payload_json) THEN json_extract(payload_json,'$.message_id') END=?1),
 talk AS (SELECT thread_id FROM messages WHERE id IN (SELECT about FROM told) UNION SELECT thread_id FROM approvals WHERE id IN (SELECT about FROM told)
  UNION SELECT thread_id FROM owner_choices WHERE id IN (SELECT about FROM told)
  UNION SELECT id FROM threads WHERE archived_at='' AND id IN (SELECT topic FROM told))
 SELECT max(thread_id) FROM talk HAVING count(*)=1 AND (SELECT count(*) FROM told)=1`, card).Scan(&id)
	return id, err
}

func (s *Store) OutboxByKey(ctx context.Context, key string) (domain.OutboxEntry, error) {
	var o domain.OutboxEntry
	err := s.reader.QueryRowContext(ctx, `SELECT id,status,payload_json FROM outbox WHERE idempotency_key=?`, key).Scan(&o.ID, &o.Status, &o.PayloadJSON)
	return o, err
}
