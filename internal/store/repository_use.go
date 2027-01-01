package store

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/open-alex/alex/internal/domain"
)

// WorkAt tells whether a turn is at work in a directory of a device, above it or
// below it, and how many conversations the owner has not archived were held there.
func (s *Store) WorkAt(ctx context.Context, node domain.NodeID, dir string) (busy bool, talks int, err error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT exclusive_key FROM instructions
 WHERE status='in_flight' AND delivery IN ('queued','sent') AND exclusive_key<>''`)
	if err != nil {
		return false, 0, err
	}
	defer func() { _ = rows.Close() }()
	within := func(root, path string) bool {
		rel, err := filepath.Rel(root, path)
		return err == nil && filepath.IsLocal(rel)
	}
	for rows.Next() {
		var key string
		if err = rows.Scan(&key); err != nil {
			return false, 0, err
		}
		on, root, _ := strings.Cut(key, "|") // see hub.WorkdirLockKey
		busy = busy || on == string(node) && (within(root, dir) || within(dir, root))
	}
	if err = rows.Err(); err != nil {
		return false, 0, err
	}
	err = s.reader.QueryRowContext(ctx, `SELECT COUNT(DISTINCT s.thread_id) FROM sessions s JOIN threads t ON t.id=s.thread_id
 WHERE s.node_id=?1 AND t.archived_at='' AND (s.cwd=?2 OR substr(s.cwd,1,length(?2)+1)=?2||'/')`, string(node), dir).Scan(&talks)
	return busy, talks, err
}
