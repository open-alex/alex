package store

import (
	"context"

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
// hold questions Alex answered itself, not work. An uncertain end is no longer
// open once the mission it belonged to is closed.
func (s *Store) ProgressThreads(ctx context.Context) ([]domain.Thread, error) {
	return s.queryThreads(ctx, `SELECT `+threadColumns+` FROM threads
		WHERE status IN ('running','starting','queued')
		OR status IN ('waiting_approval','outcome_unknown') AND NOT EXISTS(SELECT 1 FROM missions m WHERE m.id=mission_id
			AND m.status IN ('completed','archived') AND rtrim(m.updated_at,'Z')>=rtrim(threads.updated_at,'Z'))
		OR id IN (SELECT thread_id FROM approvals WHERE status='pending')
		OR id IN (SELECT id FROM threads t WHERE mission_id='' AND status='completed'
			AND EXISTS(SELECT 1 FROM sessions WHERE thread_id=t.id)
			ORDER BY rtrim(updated_at,'Z') DESC,rowid DESC LIMIT 15)
		ORDER BY rtrim(updated_at,'Z') DESC,rowid DESC`)
}
