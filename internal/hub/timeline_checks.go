package hub

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/store"
)

// matterRef is what the desk was woken for, as the page puts it into one place: the conversation
// that first had the work, or else what reached the desk.
type matterRef struct {
	ID     string          `json:"id"`
	Title  string          `json:"title"`
	Thread domain.ThreadID `json:"thread_id,omitempty"`
}

// timelineCheck is a turn that Alex began at the desk and that found nothing new about a matter.
// The page writes only when that was, at the matter. What it answered is there to be opened.
type timelineCheck struct {
	ID     domain.MessageID  `json:"id"` // of the answer
	At     time.Time         `json:"at"`
	Event  string            `json:"event"` // see timelineRow.Events
	Matter matterRef         `json:"matter"`
	About  []domain.ThreadID `json:"about,omitempty"` // the conversations that it is done in
	Thread timelineThread    `json:"thread"`          // where the answer stands
}

// matterAt is what something at the desk is about, with what led to it. Work that was handed out
// again is still the same.
func matterAt(ctx context.Context, h *Hub, event string) (m matterRef, from []string, err error) {
	from = deskSources(ctx, h, event)
	for i, id := range from {
		e, err := h.store.DeskEventBy(ctx, id)
		if err != nil {
			return m, from, err
		}
		switch {
		case e.Thread != "":
			m = matterRef{ID: string(e.Thread), Title: e.Title, Thread: e.Thread}
		case i == 0:
			task, title, err := h.store.DeskOnlyTask(ctx, id)
			if err != nil {
				return m, from, err
			}
			if task != "" { // what he said, and what he was told of the work, is one matter
				m = matterRef{ID: string(task), Title: title, Thread: task}
				break
			}
			what, err := h.store.DeskEventAsks(ctx, id)
			if err != nil {
				return m, from, err
			}
			if m = (matterRef{ID: id, Title: cmp.Or(what, e.Title, e.Text)}); e.Kind == store.DeskDue { // each time is an event of its own
				m.ID = "due-" + domain.ComputeHash(m.Title)[:12]
			}
		}
	}
	m.Title, _ = firstLetters(strings.Join(strings.Fields(feishu.CleanThreadTitle(m.Title)), " "), 40)
	m.Title = cmp.Or(m.Title, event)
	return m, from, nil
}

// checksOn lists those that fall into a page, given by the places where it ends and begins.
func checksOn(ctx context.Context, h *Hub, next, before int64) (out []timelineCheck, err error) {
	var from, to time.Time
	if next > 0 {
		if from, err = h.store.TimeOfRow(ctx, next); err != nil {
			return nil, err
		}
	}
	if before > 0 {
		if to, err = h.store.TimeOfRow(ctx, before); err != nil {
			return nil, err
		}
	}
	list, err := h.store.DeskChecks(ctx, from, to)
	if err != nil {
		return nil, err
	}
	desk := readDesk(ctx, h).Thread
	for _, c := range list {
		th, err := h.store.GetThread(ctx, c.Thread)
		if err != nil {
			return nil, err
		}
		if !h.localProfileAllowed(ctx, th) {
			continue
		}
		m, _, err := matterAt(ctx, h, c.Event)
		if err != nil {
			return nil, err
		}
		out = append(out, timelineCheck{ID: c.Reply, At: c.At, Event: c.Event, Matter: m, About: c.About,
			Thread: timelineThread{ID: th.ID, Title: feishu.CleanThreadTitle(th.Title), Desk: th.ID == desk}})
	}
	return out, nil
}

// toldTo adds to what the desk answered when Alex woke it which matter that was about, and how
// it is where the desk left it: to him, or as it failed.
func (b *timeline) toldTo(ctx context.Context, rows []*timelineRow) error {
	var turns []string
	for _, r := range rows {
		if r.woken() {
			turns = append(turns, r.step.turn.ID)
		}
	}
	if len(turns) == 0 {
		return nil
	}
	told, err := b.h.store.DeskHeard(ctx, turns)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if !r.woken() {
			continue
		}
		one := true
		for _, e := range told[r.step.turn.ID] {
			m, from, err := matterAt(ctx, b.h, e.Event)
			if err != nil {
				return err
			}
			one = one && (r.Matter == nil || r.Matter.ID == m.ID)
			r.Matter, r.Events = &m, slices.Concat(r.Events, from)
			switch {
			case r.Stands == standsGoesOn && e.Failed:
				r.Stands = standsBroke
			case (r.Stands == standsGoesOn || r.Stands == standsBroke) && e.His:
				r.Stands = standsOwner
			}
		}
		if !one {
			r.Matter = nil
		}
	}
	return nil
}

// woken tells whether a row is what the desk answered when Alex had begun a turn there.
func (r *timelineRow) woken() bool {
	return len(r.said) == 0 && r.step != nil && r.step.turn != nil && r.step.notice != nil && (r.Kind == "answer" || r.Kind == "failed")
}
