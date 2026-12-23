package store

import (
	"context"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// MailboxProgress separates current work from prior commands that still
// occupy the single-flight slot or require acknowledgement.
type MailboxProgress struct {
	Review          *MissionMailboxItem
	PreviousReview  bool
	PreviousRunning *MissionMailboxItem
	Running         *MissionMailboxItem
	Queued          *MissionMailboxItem
	Latest          *MissionMailboxItem
}

func (s *Store) MissionMailboxProgress(ctx context.Context, m domain.Mission) (MailboxProgress, error) {
	items, err := s.ListMissionMailbox(ctx, m.ID)
	if err != nil || len(items) == 0 {
		return MailboxProgress{}, err
	}
	start := m.CreatedAt
	if m.CurrentRevisionNo > 1 {
		var raw string
		if err := s.reader.QueryRowContext(ctx, "SELECT created_at FROM mission_revisions WHERE id=?", m.CurrentRevisionID).Scan(&raw); err != nil {
			return MailboxProgress{}, err
		}
		start = parseTime(raw)
	}
	return SummarizeMailbox(items, m.CurrentRevisionNo, start), nil
}

// An ordinary manual command runs against the goal at dispatch, even when
// queued before a revision. Older records may only have an enqueue time.
func (it *MissionMailboxItem) currentFor(revision int, start time.Time) bool {
	if it.Advance != nil {
		return it.Advance.Revision == revision
	}
	if it.ControlRevision > 0 {
		return it.ControlRevision == revision
	}
	if it.Status == "pending" {
		return true
	}
	at := it.EnqueuedAt
	if it.StartedAt != nil {
		at = *it.StartedAt
	}
	return at.IsZero() || !at.Before(start)
}

// The mailbox is FIFO. Keep the earliest queued command and let later
// outcomes supersede earlier ones only within the current revision. What others
// asked is no work on the goal.
func SummarizeMailbox(items []MissionMailboxItem, revision int, start time.Time) MailboxProgress {
	var p MailboxProgress
	for i := range items {
		it := &items[i]
		if it.Others {
			continue
		}
		a := it.Advance
		current := it.currentFor(revision, start)
		if it.Status == "needs_review" || (a != nil && a.State == "needs_review") {
			p.Review, p.PreviousReview = it, !current
			return p
		}
		running := it.Status == "in_flight" || (a != nil && a.State == "running")
		if !current {
			if running {
				p.PreviousRunning = it
			}
			continue
		}
		if a != nil || it.Status == "done" || it.Status == "failed" || it.Status == "interrupted" || it.Status == "reviewed" {
			p.Latest = it
		}
		if a != nil && a.State == "paused" {
			continue
		}
		switch {
		case running:
			p.Running = it
		case p.Queued == nil && (it.Status == "pending" || (a != nil && a.State == "queued")):
			p.Queued = it
		}
	}
	return p
}
