package store

import (
	"context"
	"database/sql"

	"github.com/open-alex/alex/internal/domain"
)

// ScopeSnapshot is an optimistic guard across node probes. No lock or SQL
// transaction is held during the RPCs. Include both the queue and deliveries:
// another thread can claim the same workspace without taking our thread lock.
func (s *Store) ScopeSnapshot(ctx context.Context) (string, error) {
	return scopeSnapshot(ctx, s.reader)
}

func scopeSnapshot(ctx context.Context, r interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (string, error) {
	var scopes string
	err := r.QueryRowContext(ctx, `SELECT json_group_array(snapshot) FROM (
 SELECT json_array('run',i.id,i.session_id,i.updated_at,s.node_id,s.cwd,s.worktree_path,s.scope_roots_json,s.status) snapshot
 FROM instructions i JOIN sessions s ON i.session_id=s.id
 WHERE i.status='in_flight' AND i.delivery IN ('queued','sent')
 UNION ALL SELECT json_array('word',id,updated_at) FROM instructions
 WHERE source='followup' AND status IN ('held','sending')
 UNION ALL SELECT json_array('project',id,folders_json,policy_json) FROM projects
 UNION ALL SELECT json_array('link',project_id,repository_id,alias,is_primary) FROM project_repositories
 ORDER BY snapshot)`).Scan(&scopes)
	if err != nil {
		return "", err
	}
	return domain.ComputeHash(scopes), nil
}
