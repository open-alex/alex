package store

import (
	"context"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// ProgressMissions lists every open mission, however old, and the ones that were
// closed since.
func (s *Store) ProgressMissions(ctx context.Context, since time.Time) ([]domain.Mission, error) {
	return s.queryMissions(ctx, `WHERE status NOT IN ('archived','completed')
		OR status='completed' AND rtrim(updated_at,'Z')>=?
		ORDER BY updated_at DESC,id DESC`, strings.TrimSuffix(since.UTC().Format(time.RFC3339Nano), "Z"))
}

// ProgressThreads lists the conversations that are not over. An uncertain end is
// no longer open once the mission it belonged to is closed.
func (s *Store) ProgressThreads(ctx context.Context) ([]domain.Thread, error) {
	return s.queryThreads(ctx, `SELECT `+threadColumns+` FROM threads
		WHERE status IN ('running','starting','queued')
		OR status IN ('waiting_approval','outcome_unknown') AND NOT EXISTS(SELECT 1 FROM missions m WHERE m.id=mission_id
			AND m.status IN ('completed','archived') AND rtrim(m.updated_at,'Z')>=rtrim(threads.updated_at,'Z'))
		OR id IN (SELECT thread_id FROM approvals WHERE status='pending')
		ORDER BY rtrim(updated_at,'Z') DESC,rowid DESC`)
}

// EndedSince counts the finished conversations ProgressThreads lists the last of.
func (s *Store) EndedSince(ctx context.Context, since time.Time) (n int, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT COUNT(*) FROM threads t WHERE mission_id='' AND status IN ('completed','failed','interrupted')
		AND (status<>'completed' OR EXISTS(SELECT 1 FROM sessions WHERE thread_id=t.id))
		AND id NOT IN (SELECT thread_id FROM approvals WHERE status='pending') AND rtrim(updated_at,'Z')>=?`,
		strings.TrimSuffix(since.UTC().Format(time.RFC3339Nano), "Z")).Scan(&n)
	return n, err
}
