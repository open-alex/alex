package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// A session in which somebody else was answered is set aside: it notes which one
// the owner goes on in. Once he does, that one is taken up again.
func asideKey(id domain.SessionID) string { return "aside:" + string(id) }

func (s *Store) SetAside(ctx context.Context, id, his domain.SessionID) error {
	return s.SetSystemState(ctx, asideKey(id), string(his))
}

// AsideFrom is the session the owner goes on in after this one, or empty.
func (s *Store) AsideFrom(ctx context.Context, id domain.SessionID) (domain.SessionID, error) {
	his, err := s.GetSystemState(ctx, asideKey(id))
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return domain.SessionID(his), err
}

// TakeUp has a conversation go on in one of its earlier sessions.
func (s *Store) TakeUp(ctx context.Context, id domain.SessionID) error {
	return s.SetSystemState(ctx, "taken-up:"+string(id), takenUp())
}

// takenUp is now, written the way lastBegun compares it.
func takenUp() string {
	return strings.TrimSuffix(time.Now().UTC().Format(time.RFC3339Nano), "Z")
}

// AsideSince lists the sessions set aside in the conversation of this one, which the
// owner goes on in, where something was asked or answered that it was not told yet.
// They may have been set aside for a session of his before it. It was told all that
// came before what heard names, the last sentence its program did something about, or
// else its first. One that waited in line until it was stopped, or that a busy device
// sent back, told it nothing.
func (s *Store) AsideSince(ctx context.Context, id domain.SessionID) (list []domain.SessionID, heard domain.MessageID, err error) {
	var at int64
	err = s.reader.QueryRowContext(ctx, `SELECT id,at FROM (SELECT m.id AS id,m.rowid AS at,i.delivery='done'
  OR EXISTS(SELECT 1 FROM messages a WHERE a.thread_id=m.thread_id AND a.session_id=?1 AND a.sender_type='assistant' AND a.rowid>m.rowid)
  OR EXISTS(SELECT 1 FROM tool_runs r WHERE r.session_id=?1 AND rtrim(r.started_at,'Z')>=rtrim(m.created_at,'Z')) AS did
 FROM instructions i JOIN messages m ON m.id=json_extract(i.item,'$.input_message_id') WHERE i.session_id=?1)
 ORDER BY did DESC, iif(did,-at,at) LIMIT 1`, string(id)).Scan(&heard, &at)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, "", err
	}
	rows, err := s.reader.QueryContext(ctx, `SELECT s.id FROM sessions s JOIN system_state a ON a.key='aside:'||s.id
 WHERE s.thread_id=(SELECT thread_id FROM sessions WHERE id=?1) AND NOT EXISTS(SELECT 1 FROM system_state WHERE key='aside:'||?1) AND EXISTS(SELECT 1 FROM messages m WHERE m.thread_id=s.thread_id AND m.rowid>?2 AND m.sender_type<>'system'
  AND (m.session_id=s.id OR m.id IN (SELECT json_extract(item,'$.input_message_id') FROM instructions WHERE session_id=s.id)))`, string(id), at)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var sid domain.SessionID
		if err := rows.Scan(&sid); err != nil {
			return nil, "", err
		}
		list = append(list, sid)
	}
	return list, heard, rows.Err()
}
