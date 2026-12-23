package store

import (
	"context"

	"github.com/open-alex/alex/internal/domain"
)

// NativeOrigin is the session in which the executor's own conversation of this
// one began.
func (s *Store) NativeOrigin(ctx context.Context, id domain.SessionID) (first domain.SessionID, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT f.id FROM sessions s JOIN sessions f
 ON f.thread_id=s.thread_id AND f.node_id=s.node_id AND f.cli_session_ref=s.cli_session_ref
 WHERE s.id=? ORDER BY f.rowid LIMIT 1`, string(id)).Scan(&first)
	return first, err
}
