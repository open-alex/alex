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
	return s.SetSystemState(ctx, "taken-up:"+string(id), strings.TrimSuffix(time.Now().UTC().Format(time.RFC3339Nano), "Z"))
}

// AsideSince lists the sessions that were set aside for this one since its last
// turn, oldest first.
func (s *Store) AsideSince(ctx context.Context, id domain.SessionID) ([]domain.SessionID, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT i.session_id FROM instructions i JOIN system_state a ON a.key='aside:'||i.session_id AND a.value=?1
 WHERE i.rowid>COALESCE((SELECT MAX(rowid) FROM instructions WHERE session_id=?1),0) GROUP BY i.session_id ORDER BY MIN(i.rowid)`, string(id))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []domain.SessionID
	for rows.Next() {
		var sid domain.SessionID
		if err := rows.Scan(&sid); err != nil {
			return nil, err
		}
		out = append(out, sid)
	}
	return out, rows.Err()
}
