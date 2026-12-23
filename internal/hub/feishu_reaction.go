package hub

import (
	"context"
	"strings"
	"sync"

	"github.com/open-alex/alex/internal/domain"
)

// FeishuReactionState represents the lifecycle emoji reactions on a user's origin message.
type FeishuReactionState string

const (
	FeishuReactionQueued       FeishuReactionState = "queued"
	FeishuReactionProcessing   FeishuReactionState = "processing"
	FeishuReactionWaitingHuman FeishuReactionState = "waiting_human"
	FeishuReactionFailed       FeishuReactionState = "failed"
	FeishuReactionDone         FeishuReactionState = "done"
	FeishuReactionStopped      FeishuReactionState = "stopped" // neither done nor failed, so it only takes the last one off
)

func feishuStatusEmoji(state FeishuReactionState) string {
	switch state {
	case FeishuReactionQueued:
		return "OneSecond"
	case FeishuReactionProcessing:
		return "OnIt"
	case FeishuReactionWaitingHuman:
		return "Alarm"
	case FeishuReactionFailed:
		return "ERROR"
	case FeishuReactionDone:
		return "DONE"
	default:
		return ""
	}
}

func isValidFeishuMessageID(id string) bool {
	if !strings.HasPrefix(id, "om_") || len(id) <= 3 {
		return false
	}
	for _, r := range id {
		switch r {
		case ' ', '\t', '\n', '\r', '/', '?', '#', '&', '%':
			return false
		}
	}
	return true
}

type feishuReactionSlot struct {
	gate       chan struct{}
	row        domain.OutboxID // answers the message, and keeps the number for the next process
	reactionID string
	emoji      string
	state      FeishuReactionState
}

// feishuReactionTracker serializes emoji reaction transitions per originMessageID using a
// 1-slot semaphore without holding any mutex across network I/O. It only removes the bot's
// own previously created reaction_id.
type feishuReactionTracker struct {
	mu       sync.Mutex
	byOrigin map[string]*feishuReactionSlot
	save     func(ctx context.Context, row domain.OutboxID, reactionID string)
}

func newFeishuReactionTracker(save func(ctx context.Context, row domain.OutboxID, reactionID string)) *feishuReactionTracker {
	return &feishuReactionTracker{
		byOrigin: make(map[string]*feishuReactionSlot),
		save:     save,
	}
}

// keep names the row of a message, and the reaction another process left on it.
func (t *feishuReactionTracker) keep(originMessageID string, row domain.OutboxID, reactionID string) {
	s := t.slot(originMessageID)
	t.mu.Lock()
	defer t.mu.Unlock()
	if s.row = row; reactionID != "" {
		s.reactionID = reactionID
	}
}

func (t *feishuReactionTracker) slot(originMessageID string) *feishuReactionSlot {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.byOrigin[originMessageID]
	if s == nil {
		s = &feishuReactionSlot{
			gate: make(chan struct{}, 1),
		}
		t.byOrigin[originMessageID] = s
	}
	return s
}

// SetState transitions the bot's reaction on originMessageID to state.
// Best-effort: API errors are swallowed so reactions never block the main reply flow.
func (t *feishuReactionTracker) SetState(ctx context.Context, client FeishuRichClient, originMessageID string, state FeishuReactionState) {
	if client != nil && isValidFeishuMessageID(originMessageID) {
		t.next(ctx, originMessageID)(client, state)
	}
}

// next takes the next place in line for a message, and returns what makes the
// change and lets the one after it go ahead. It has to be called.
func (t *feishuReactionTracker) next(ctx context.Context, originMessageID string) func(FeishuRichClient, FeishuReactionState) {
	s := t.slot(originMessageID)
	select {
	case s.gate <- struct{}{}:
	case <-ctx.Done():
		return func(FeishuRichClient, FeishuReactionState) {}
	}
	return func(client FeishuRichClient, state FeishuReactionState) {
		defer func() { <-s.gate }()
		t.set(ctx, client, s, originMessageID, state)
	}
}

func (t *feishuReactionTracker) set(ctx context.Context, client FeishuRichClient, s *feishuReactionSlot, originMessageID string, state FeishuReactionState) {
	emoji := feishuStatusEmoji(state)
	if emoji == "" && state != FeishuReactionStopped {
		return
	}
	t.mu.Lock()
	prevID := s.reactionID
	prevEmoji := s.emoji
	t.mu.Unlock()

	if emoji != "" && prevEmoji == emoji && prevID != "" {
		return
	}

	if prevID != "" {
		_ = client.RemoveReaction(ctx, originMessageID, prevID)
	}
	var newID string
	var err error
	if emoji != "" {
		newID, err = client.AddStatusReaction(ctx, originMessageID, state)
	}

	t.mu.Lock()
	if err == nil {
		s.reactionID = newID
		s.emoji = emoji
		s.state = state
	} else {
		s.reactionID = ""
		s.emoji = ""
		s.state = ""
	}
	row, saved := s.row, s.reactionID
	t.mu.Unlock()
	if row != "" {
		t.save(ctx, row, saved)
	}
}

// Forget removes cached reaction state for originMessageID once no further updates are expected.
func (t *feishuReactionTracker) Forget(originMessageID string) {
	t.mu.Lock()
	delete(t.byOrigin, originMessageID)
	t.mu.Unlock()
}
