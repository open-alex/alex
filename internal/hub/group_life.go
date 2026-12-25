package hub

import (
	"context"
	"database/sql"
	"errors"

	"github.com/open-alex/alex/internal/domain"
)

// silenceGroups ends what bots that are gone were asked in groups.
func silenceGroups(ctx context.Context, h *Hub, there map[string]bool) error {
	open, err := h.store.OpenAsks(ctx)
	if err != nil {
		return err
	}
	for _, a := range open {
		if there[a.Bot] {
			continue
		}
		stopped, e := h.store.StopAsks(ctx, a.Bot, a.ChatID, errBotOff.Error(), h.now())
		err = errors.Join(err, e)
		h.groups.end(stopped...)
	}
	return err
}

// recallAsk forgets a question from a group that whoever asked it took back, and
// stops looking for an answer.
func recallAsk(ctx context.Context, h *Hub, message string) (m domain.Message, ours bool, err error) {
	a, err := h.store.AskByKey(ctx, message)
	if errors.Is(err, sql.ErrNoRows) {
		return m, false, nil
	}
	m = domain.Message{ExternalMsgID: message, ThreadID: a.ThreadID, Recalled: true}
	if err != nil {
		return m, true, err
	}
	if _, err = h.store.WithdrawAsk(ctx, a.ID, h.now()); err != nil {
		return m, true, err
	}
	h.groups.end(a)
	if a.State == domain.AskWaiting {
		h.groups.aside(func() { markAsk(context.WithoutCancel(ctx), h, a, FeishuReactionStopped) })
	}
	defer h.bus.Publish("group.updated", map[string]any{"chat_id": a.ChatID})
	said, err := h.store.RecallMessageByExternalID(ctx, message)
	if errors.Is(err, sql.ErrNoRows) { // nobody had begun
		return m, true, nil
	}
	if err == nil {
		m = said
		h.bus.Publish("message.recalled", map[string]any{"message_id": m.ID, "thread_id": m.ThreadID, "external_msg_id": message})
	}
	return m, true, err
}
