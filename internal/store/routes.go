package store

import (
	"context"
	"database/sql"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// Route is one time Alex chose where a sentence goes. It names the message but
// does not repeat it, except in Waiting: that holds the sentence while Alex
// waits for the owner to choose, and is empty again afterwards.
type Route struct {
	ID       string          `json:"id"`
	At       time.Time       `json:"at"`
	Channel  string          `json:"channel"`
	Message  string          `json:"-"`
	By       string          `json:"by"` // the candidate that chose, or "rule"
	Choice   string          `json:"choice"`
	Sure     float64         `json:"sure"`
	MS       int64           `json:"ms"`
	Skipped  string          `json:"skipped,omitempty"` // why earlier candidates did not answer
	ThreadID domain.ThreadID `json:"thread_id,omitempty"`
	Picked   string          `json:"picked,omitempty"`   // what the owner chose when asked
	MovedTo  domain.ThreadID `json:"moved_to,omitempty"` // where the owner moved it afterwards
	Waiting  string          `json:"-"`

	Quoted domain.MessageID `json:"-"` // the message the owner quoted with this one
}

const routeColumns = `id,at,channel,message_key,decided_by,choice,sure,ms,skipped,thread_id,picked,moved_to,waiting,quoted`

func (s *Store) SaveRoute(ctx context.Context, r Route) error {
	_, err := s.writer.ExecContext(ctx, `INSERT OR REPLACE INTO routes(`+routeColumns+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		r.ID, r.At.UTC().Format(time.RFC3339Nano), r.Channel, r.Message, r.By, r.Choice, r.Sure, r.MS, r.Skipped, r.ThreadID, r.Picked, r.MovedTo, r.Waiting, r.Quoted)
	return err
}

// ForgetWaiting drops the sentence kept for a message its author took back.
func (s *Store) ForgetWaiting(ctx context.Context, message string) (bool, error) {
	res, err := s.writer.ExecContext(ctx, `UPDATE routes SET waiting='', picked='dropped' WHERE message_key=? AND message_key<>'' AND waiting<>''`, message)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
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

func oneRoute(list []Route, err error) (Route, error) {
	if err == nil && len(list) == 0 {
		err = sql.ErrNoRows
	}
	if err != nil {
		return Route{}, err
	}
	return list[0], nil
}

// RoutesInThread returns what was chosen for the messages of a conversation, by message.
func (s *Store) RoutesInThread(ctx context.Context, tid domain.ThreadID) (map[domain.MessageID]Route, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT m.id,r.id,r.decided_by,r.choice,r.sure,r.picked,r.moved_to,r.quoted FROM messages m JOIN routes r ON r.message_key=m.external_msg_id
 WHERE m.thread_id=? AND m.external_msg_id<>'' AND m.sender_type='user'`, tid)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[domain.MessageID]Route{}
	for rows.Next() {
		var mid domain.MessageID
		var r Route
		if err = rows.Scan(&mid, &r.ID, &r.By, &r.Choice, &r.Sure, &r.Picked, &r.MovedTo, &r.Quoted); err != nil {
			return nil, err
		}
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
		var at string
		if err = rows.Scan(&r.ID, &at, &r.Channel, &r.Message, &r.By, &r.Choice, &r.Sure, &r.MS, &r.Skipped, &r.ThreadID, &r.Picked, &r.MovedTo, &r.Waiting, &r.Quoted); err != nil {
			return nil, err
		}
		if r.At, err = time.Parse(time.RFC3339Nano, at); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ReopenOutbox gives an answered message its answer row back, because the
// answer was a question and the owner replied to it.
func (s *Store) ReopenOutbox(ctx context.Context, id domain.OutboxID) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE outbox SET status='pending', retry_count=0, payload_json=json_remove(payload_json,'$.text'), updated_at=? WHERE id=? AND status='sent'`, nowRFC3339(), string(id))
	return err
}

// ThreadOfNotice finds the conversation of a card Alex sent by itself. A card
// about several of them names none.
func (s *Store) ThreadOfNotice(ctx context.Context, card string) (id domain.ThreadID, err error) {
	err = s.reader.QueryRowContext(ctx, `WITH told AS (SELECT replace(substr(idempotency_key,8),'void-','') AS about FROM outbox
  WHERE ?1<>'' AND idempotency_key LIKE 'notice-%' AND CASE WHEN json_valid(payload_json) THEN json_extract(payload_json,'$.message_id') END=?1),
 talk AS (SELECT thread_id FROM messages WHERE id IN (SELECT about FROM told) UNION SELECT thread_id FROM approvals WHERE id IN (SELECT about FROM told))
 SELECT max(thread_id) FROM talk HAVING count(*)=1`, card).Scan(&id)
	return id, err
}

func (s *Store) OutboxByKey(ctx context.Context, key string) (domain.OutboxEntry, error) {
	var o domain.OutboxEntry
	err := s.reader.QueryRowContext(ctx, `SELECT id,status,payload_json FROM outbox WHERE idempotency_key=?`, key).Scan(&o.ID, &o.Status, &o.PayloadJSON)
	return o, err
}
