package store

import (
	"context"

	"github.com/open-alex/alex/internal/domain"
)

// SidebarThreads keeps long-running work and pending decisions reachable
// even when the recent conversation window is full of finished chats.
func (s *Store) SidebarThreads(ctx context.Context) ([]domain.Thread, error) {
	return s.queryThreads(ctx, `SELECT `+threadColumns+` FROM threads
		WHERE id IN (SELECT id FROM threads ORDER BY rtrim(updated_at,'Z') DESC,rowid DESC LIMIT 50)
		OR status IN ('running','starting','queued','waiting_approval','outcome_unknown','paused_quota')
		OR unread=1 OR id IN (SELECT thread_id FROM approvals WHERE status='pending')
		OR id IN (SELECT json_extract(w.control_json,'$.thread_id')
			FROM mission_workspace w JOIN missions m ON m.id=w.mission_id
			WHERE w.control_json<>'' AND m.status NOT IN ('completed','archived')
			AND json_extract(w.control_json,'$.revision')=m.current_revision_no
			AND (json_extract(w.control_json,'$.wait_id') IS NOT NULL
				OR json_extract(w.control_json,'$.asked')=1
				OR json_extract(w.control_json,'$.phase') IN ('working','checking','repairing','closing','queued')))
		ORDER BY rtrim(updated_at,'Z') DESC,rowid DESC`)
}
