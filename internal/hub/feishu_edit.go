package hub

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"
)

// lookAgainFor is how long a message in a group is looked up again after it was
// sent.
const lookAgainFor = 10 * time.Minute

// waitForMention waits for a mention that is added by editing. Feishu tells a bot of
// a message once, when it is sent, and has no event for an edit. So whoever
// forgot the mention and adds it would wait for nothing. What mentions nobody is
// looked up again for a while: often in the first minute, then less.
//
// place is the group, or the topic in it. find gives those messages since then
// that mention the bot by now, each with what takes it.
func waitForMention(ctx context.Context, h *Hub, bot *botConnection, place, id string, said time.Time, find func(ctx context.Context, since time.Time) (map[string]func() error, error)) {
	m, place := &h.feishuMgr, bot.key(place)
	m.mu.Lock()
	defer m.mu.Unlock()
	if waiting := m.unmentioned[place]; waiting != nil {
		waiting[id] = said
		return
	}
	if m.unmentioned == nil {
		m.unmentioned = map[string]map[string]time.Time{}
	}
	waiting := map[string]time.Time{id: said}
	m.unmentioned[place] = waiting
	// next is how long to wait before the next look, and what is still looked for.
	// It is nothing once everything is taken or too old.
	next := func() (since time.Time, wait time.Duration) {
		m.mu.Lock()
		defer m.mu.Unlock()
		var last time.Time
		for id, at := range waiting {
			if h.now().Sub(at) > lookAgainFor {
				delete(waiting, id)
				continue
			}
			if since.IsZero() || at.Before(since) {
				since = at
			}
			if at.After(last) {
				last = at
			}
		}
		switch {
		case ctx.Err() != nil || len(waiting) == 0:
			delete(m.unmentioned, place)
		case m.lookEvery > 0:
			wait = m.lookEvery
		case h.now().Sub(last) < time.Minute:
			wait = 5 * time.Second
		default:
			wait = 15 * time.Second
		}
		return since, wait
	}
	go func() {
		failed := false
		for since, wait := next(); wait > 0; since, wait = next() {
			select {
			case <-ctx.Done():
				continue
			case <-time.After(wait):
			}
			found, err := find(ctx, since)
			for id, take := range found {
				m.mu.Lock()
				_, ours := waiting[id]
				m.mu.Unlock()
				if !ours {
					continue
				}
				if err = take(); err == nil {
					m.mu.Lock()
					delete(waiting, id)
					m.mu.Unlock()
				}
			}
			if err != nil && !failed && ctx.Err() == nil {
				feishuLog("群 %s 里没 @ 机器人的消息，没能回看有没有补上: %v", place, err)
			}
			failed = err != nil
		}
	}()
}

// answersIn tells whether the bot would answer a mention in this group.
func answersIn(ctx context.Context, h *Hub, bot *botConnection, chat string) bool {
	if bot == nil {
		if main, err := readFeishuConfig(ctx, h); err != nil || !slices.Contains(main.AllowedChatIDs, chat) {
			return false
		}
	}
	g, err := h.store.GetGroup(ctx, bot.scopeID(), chat)
	return errors.Is(err, sql.ErrNoRows) || err == nil && g.ClosedAt.IsZero()
}
