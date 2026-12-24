package hub

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// closedGoalOf gives the title of the goal a task works for if that is closed. The task
// itself belongs to it, or the conversation it goes on in does.
func closedGoalOf(ctx context.Context, h *Hub, tr domain.Trigger, runs []store.TriggerRun) (title string, err error) {
	var in domain.ThreadID
	switch {
	case tr.MissionID != "":
		return closedTitle(ctx, h, tr.MissionID)
	case isTriedAgain(tr):
		in = runs[0].Thread
	case tr.Mode == "enqueue":
		in, err = h.store.TriggerThread(ctx, tr)
	}
	if err != nil || in == "" {
		return "", err
	}
	return closedGoalIn(ctx, h, in)
}

func closedGoalIn(ctx context.Context, h *Hub, tid domain.ThreadID) (title string, err error) {
	th, err := h.store.GetThread(ctx, tid)
	if err != nil || th.MissionID == "" {
		return "", err
	}
	return closedTitle(ctx, h, th.MissionID)
}

func closedTitle(ctx context.Context, h *Hub, id domain.MissionID) (string, error) {
	m, _, err := h.store.GetMission(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil || m.Status != domain.MissionCompleted && m.Status != domain.MissionArchived {
		return "", err
	}
	return cmp.Or(m.Title, string(id)), nil
}

// endWithGoal turns a task off that has come due for a goal that is closed, and says so
// this once. It stays off if the goal is opened again: the owner turns it on himself.
func endWithGoal(ctx context.Context, h *Hub, tr domain.Trigger, goal string, now time.Time) {
	off := tr
	off.Enabled = false
	off, err := startOver(ctx, h, tr, off, true)
	if err != nil {
		return // at the next look
	}
	why := say.T("「%s」已经结束", goal)
	off.LastError = say.T("%s，这个任务已停用", why)
	off.State.Fault = &domain.TriggerFault{Kind: "closed", Why: why, First: now, At: now, Times: 1}
	saveTrigger(ctx, h, off)
	if _, err := callOff(ctx, h, tr.ID, why); err != nil {
		fmt.Fprintf(os.Stderr, "alex triggers: what %s was about to do for a closed goal still waits: %v\n", tr.ID, err)
	}
}

// goalIsOpen refuses to turn a task on that would only be turned off again.
func goalIsOpen(ctx context.Context, h *Hub, tr domain.Trigger) error {
	tr.State.Retry = domain.TriggerRetry{} // it begins anew
	goal, err := closedGoalOf(ctx, h, tr, nil)
	if err == nil && goal != "" {
		return say.Errorf("「%s」已经结束。先重新打开这件事项，再启用任务", goal)
	}
	return err
}
