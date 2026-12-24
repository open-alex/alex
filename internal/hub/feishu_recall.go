package hub

import (
	"context"
	"errors"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

// titleFrom is what a conversation is called after the words that began it.
func titleFrom(words string) string {
	title := []rune(cleanThreadTitle(words))
	if len(title) > 48 {
		return string(title[:48]) + "..."
	}
	return string(title)
}

// unsay takes a sentence its author took back out of everything that is kept
// about its conversation, and finds another name if it was called by it or by a
// name made of it.
func unsay(ctx context.Context, h *Hub, msg domain.Message, words string) error {
	th, err := h.store.GetThread(ctx, msg.ThreadID)
	if err != nil {
		return err
	}
	named, err := h.store.NamedAfter(ctx, th.ID, msg.ID)
	if err != nil || words == "" && !named {
		return err
	}
	first := titleFrom(words) // the goal goes by it still when the conversation has another name by now
	if !named && th.Title != first {
		return h.store.Unsay(ctx, th.ID, words, first, th.Title)
	}
	var next string
	_ = h.store.Reader().QueryRowContext(ctx, `SELECT content FROM messages WHERE thread_id=? AND sender_type='user' AND sender_id<>'handoff' AND recalled=0 AND content<>'' ORDER BY rowid LIMIT 1`, th.ID).Scan(&next)
	if next = titleFrom(next); next == "" {
		next = say.T("已撤回 · %s", msg.CreatedAt.Local().Format("15:04"))
	}
	if err = errors.Join(h.store.Unsay(ctx, th.ID, words, first, next), h.store.Unsay(ctx, th.ID, words, th.Title, next)); err == nil {
		h.feishuLive.rename(ctx, th.ID, next)
	}
	return err
}

// rename changes what the cards of running turns are called.
func (m *feishuLiveManager) rename(_ context.Context, thread domain.ThreadID, title string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.turns {
		if t.threadID == thread {
			t.mu.Lock()
			t.snap.Title = title
			t.mu.Unlock()
			t.wake(true)
		}
	}
}
