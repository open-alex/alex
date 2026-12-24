package store

import (
	"context"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// Limit history, never pending work. An old wait must remain visible even
// after hundreds of short completed conversations.
func (s *Store) ProgressMissions(ctx context.Context) ([]domain.Mission, error) {
	return s.queryMissions(ctx, `WHERE status NOT IN ('archived','completed')
		OR id IN (SELECT id FROM missions WHERE status='completed' ORDER BY updated_at DESC,id DESC LIMIT 25)
		ORDER BY updated_at DESC,id DESC`)
}

// ProgressThreads leaves out finished threads that never ran anything. Those
// hold questions Alex answered itself, not work. What was put away stays away.
func (s *Store) ProgressThreads(ctx context.Context) ([]domain.Thread, error) {
	return s.queryThreads(ctx, `SELECT `+threadColumns+` FROM threads
		WHERE archived_at='' AND (status IN ('running','starting','queued','waiting_approval','outcome_unknown','paused_quota')
		OR id IN (SELECT thread_id FROM approvals WHERE status='pending')
		OR id IN (SELECT id FROM threads t WHERE archived_at='' AND mission_id='' AND status IN ('completed','failed','interrupted')
			AND (status<>'completed' OR EXISTS(SELECT 1 FROM sessions WHERE thread_id=t.id))
			ORDER BY rtrim(updated_at,'Z') DESC,rowid DESC LIMIT 15))
		ORDER BY rtrim(updated_at,'Z') DESC,rowid DESC`)
}

// EndedSince counts the finished conversations ProgressThreads lists the last of.
func (s *Store) EndedSince(ctx context.Context, since time.Time) (n int, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT COUNT(*) FROM threads t WHERE archived_at='' AND mission_id='' AND status IN ('completed','failed','interrupted')
		AND (status<>'completed' OR EXISTS(SELECT 1 FROM sessions WHERE thread_id=t.id))
		AND id NOT IN (SELECT thread_id FROM approvals WHERE status='pending') AND rtrim(updated_at,'Z')>=?`,
		strings.TrimSuffix(since.UTC().Format(time.RFC3339Nano), "Z")).Scan(&n)
	return n, err
}
