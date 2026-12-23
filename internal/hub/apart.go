package hub

import (
	"context"

	"github.com/open-alex/alex/internal/domain"

	"github.com/open-alex/alex/internal/store"
)

// A goal that waits for something is in no state to have a change checked. What
// is made in its conversation meanwhile is checked and committed as a thing of
// its own, and the conversation stays with the goal.

// madeApart finds such a change, as long as it is not committed.
func madeApart(ctx context.Context, h *Hub, tid domain.ThreadID, node domain.NodeID, repo string) (domain.MissionID, store.MissionControl, error) {
	all, err := h.store.Controls(ctx)
	for mid, c := range all {
		if c.Apart && c.Thread == tid && c.Uncommitted.Open() && c.Uncommitted.At(node, repo) {
			return mid, c, err
		}
	}
	return "", store.MissionControl{}, err
}

// setApart does that with a change that is not committed when the wait begins.
func setApart(ctx context.Context, h *Hub, m domain.Mission, project string, was store.MissionControl) error {
	title := shorten(m.Title, 70)
	own, _, err := h.store.CreateLinkedMission(ctx, domain.Mission{AgentID: m.AgentID, Title: title}, title, nil, nil, alexAuthor, project, "")
	if err != nil {
		return err
	}
	now, u := h.now(), *was.Uncommitted
	u.Revision = own.CurrentRevisionNo
	state := store.MissionControl{Revision: own.CurrentRevisionNo, Thread: was.Thread, Harness: was.Harness, Uncommitted: &u,
		Job: was.Job, Evidence: was.Evidence, Attempt: was.Attempt, Unseen: was.Unseen, Loose: was.Loose, Apart: true}
	state.Rest(now, now.Add(stallInterval))
	if _, err = h.store.ChangeControl(ctx, own.ID, store.ControlChange{State: state, Now: now}); err == nil {
		h.publishControl(own.ID)
	}
	return err
}
