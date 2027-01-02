package hub

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// What he told the front desk to see through is a goal of the conversation that heard it.
// That one goes on with it, and not whichever sits at the desk by then: it waits for the
// work it handed out, hears how that ended, and is checked like any other goal.

// deskGoal is the goal that the event, or what led to it, was made into.
func deskGoal(ctx context.Context, h *Hub, event string) *pursuit {
	ids := deskSources(ctx, h, event)
	e, err := h.store.DeskEventBy(ctx, ids[len(ids)-1])
	if err != nil || e.Input == "" {
		return nil
	}
	for _, r := range pursuits(ctx, h) {
		if r.Word == e.Input {
			return r
		}
	}
	return nil
}

// handedOut lists the work that was handed out for a goal, and how much of it goes on.
func (r *pursuit) handedOut(ctx context.Context, h *Hub) (all []store.DeskTask, going int, err error) {
	tasks, err := h.store.DeskTasks(ctx)
	if err != nil {
		return nil, 0, err
	}
	atWork, err := h.store.DeskTasksAtWork(ctx)
	if err != nil {
		return nil, 0, err
	}
	for _, t := range tasks {
		if t.At.Before(r.Since.Add(-time.Hour)) { // it may have been handed out before he was heard to want a goal
			continue
		}
		if g := deskGoal(ctx, h, t.Event); g == nil || g.Mission != r.Mission {
			continue
		}
		all = append(all, t)
		if slices.ContainsFunc(atWork, func(w store.DeskTask) bool { return w.Thread == t.Thread }) {
			going++
		}
	}
	return all, going, nil
}

// handedOutFirst waits for that work, and where the goal is at the desk also until the turn
// that hears of its end has begun.
func (r *pursuit) handedOutFirst(ctx context.Context, h *Hub) (why string, first bool) {
	_, going, err := r.handedOut(ctx, h)
	switch {
	case err != nil:
		return "", true
	case going > 0:
		return say.T("等派出去的 %d 件做完", going), true
	case !isDesk(ctx, h, r.Thread):
		return "", false
	}
	open, err := h.store.DeskEvents(ctx, store.DeskOpen)
	return "", err != nil || slices.ContainsFunc(open, func(e store.DeskEvent) bool {
		if e.Began || e.Quiet() || e.Kind == store.DeskSaid {
			return false
		}
		g := deskGoal(ctx, h, e.ID)
		return g != nil && g.Mission == r.Mission
	})
}

// handedOutWords tells a round which conversations did part of it.
func (r *pursuit) handedOutWords(ctx context.Context, h *Hub) string {
	all, _, err := r.handedOut(ctx, h)
	if err != nil || len(all) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n你为它派出去过这些，都停下来了。先用 alex_desk_task 看各条的结果和证据，没做到的用 alex_session_send 发回去改，不要自己重做：")
	for _, t := range all[max(0, len(all)-deskShown):] {
		fmt.Fprintf(&b, "\n- 《%s》%s", plainLabel(t.Title, 60), t.Thread)
	}
	return b.String()
}

// reachedAtDesk settles at the desk what was made into the goal.
func (r *pursuit) reachedAtDesk(ctx context.Context, h *Hub) {
	list, err := h.store.DeskEvents(ctx, store.DeskOpen, store.DeskTodo, store.DeskUnhandled)
	if err != nil {
		return
	}
	for _, e := range list {
		if r.Word != "" && e.Input == r.Word {
			_, _ = h.store.SettleDeskEvent(ctx, e.ID, store.DeskSettled, "")
		}
	}
}

// goalHears tells whether the end of that work is for the conversation with the goal, which
// has left the desk, and so not for the one that sits there now.
func goalHears(ctx context.Context, h *Hub, t store.DeskTask, desk domain.ThreadID) bool {
	r := deskGoal(ctx, h, t.Event)
	return r.active() && r.Thread != desk
}
