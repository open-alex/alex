package hub

import (
	"context"
	"strconv"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

// The title belongs to the assignment, even if the conversation has since
// been renamed. Never substitute today's front desk for the one that sent it.
type deskAssignment struct {
	Message domain.MessageID `json:"message"`
	Title   string           `json:"title"`
	Source  domain.ThreadID  `json:"source,omitempty"`
	Reply   domain.MessageID `json:"reply,omitempty"`
}

func deskTaskView(ctx context.Context, h *Hub, tid domain.ThreadID, msgs []domain.Message) *deskAssignment {
	for _, m := range msgs {
		if m.Recalled || m.SenderType != "system" || m.SenderID != "hub-control" || !strings.HasPrefix(m.ExternalMsgID, "desk:") {
			continue
		}
		task, err := h.store.DeskTaskIn(ctx, tid)
		if err != nil || m.ExternalMsgID != "desk:"+task.Event+":"+strconv.Itoa(task.Part) {
			continue
		}
		view := &deskAssignment{Message: m.ID, Title: task.Title}
		event, err := h.store.DeskEventBy(ctx, task.Event)
		if err != nil {
			return view
		}
		from, reply := event.Thread, domain.MessageID("")
		if event.Kind == store.DeskSaid && event.Input != "" {
			key := strings.TrimPrefix(event.Key, store.DeskSaidKey(""))
			said, err := h.store.GetMessageByExternalID(ctx, key)
			if err != nil || said.ID != event.Input || said.Recalled || said.SenderType != "user" {
				return view
			}
			from, reply = said.ThreadID, said.ID
		}
		if from == "" || from == tid {
			return view
		}
		if th, err := h.store.GetThread(ctx, from); err == nil && h.localProfileAllowed(ctx, th) {
			if away, err := h.store.Archived(ctx, from); err == nil && !away {
				view.Source, view.Reply = from, reply
			}
		}
		return view
	}
	return nil
}
