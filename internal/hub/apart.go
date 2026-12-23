package hub

import (
	"context"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/store"
)

// A goal that waits for something is in no state to have a change checked. What
// is made in its conversation meanwhile is checked and committed as a thing of
// its own, and the conversation stays with the goal.

// madeApart finds such a change, as long as it is not committed.
func madeApart(ctx context.Context, h *Hub, tid domain.ThreadID, repo string) (domain.MissionID, store.MissionControl, error) {
	all, err := h.store.Controls(ctx)
	for mid, c := range all {
		if c.Apart && c.Thread == tid && c.CWD == repo && c.Job != nil {
			return mid, c, err
		}
	}
	return "", store.MissionControl{}, err
}

// setApart does that with a change that is being checked when the wait begins.
func setApart(ctx context.Context, h *Hub, m domain.Mission, project string, c store.MissionControl, job protocol.ProjectJob) error {
	title := shorten(m.Title, 70)
	own, _, err := h.store.CreateLinkedMission(ctx, domain.Mission{AgentID: m.AgentID, Title: title}, title, nil, nil, alexAuthor, project, "")
	if err != nil {
		return err
	}
	now := h.now()
	job.Step = "check" // the device remembers what it has done of it
	state := store.MissionControl{Revision: own.CurrentRevisionNo, Phase: "checking", Detail: say.T("正在独立检查候选改动"), Thread: c.Thread, Node: c.Node, CWD: job.Change.Repository,
		Harness: c.Harness, Job: &job, Since: now, AskAt: now.Add(stallInterval), Apart: true}
	if _, err = h.store.ChangeControl(ctx, own.ID, store.ControlChange{State: state, Now: now}); err == nil {
		h.publishControl(own.ID)
	}
	return err
}
