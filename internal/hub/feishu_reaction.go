package hub

import (
	"context"
	"strings"
	"sync"
	"time"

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

// keep names the row of a message, and the reaction another process left on it,
// which matters until this one has put its own there.
func (t *feishuReactionTracker) keep(originMessageID string, row domain.OutboxID, reactionID string) {
	s := t.slot(originMessageID)
	t.mu.Lock()
	defer t.mu.Unlock()
	if s.row = row; reactionID != "" && s.state == "" {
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
	t.setWhile(ctx, client, originMessageID, state, always)
}

func always() bool { return true }

// setWhile is SetState for what may be out of date once the marks before it are
// through. It reports whether it still held.
func (t *feishuReactionTracker) setWhile(ctx context.Context, client FeishuRichClient, originMessageID string, state FeishuReactionState, holds func() bool) bool {
	if client == nil || !isValidFeishuMessageID(originMessageID) || feishuStatusEmoji(state) == "" && state != FeishuReactionStopped {
		return true
	}
	s := t.slot(originMessageID)
	select {
	case s.gate <- struct{}{}:
	case <-ctx.Done():
		return true
	}
	return t.change(ctx, client, s, originMessageID, state, holds)
}

// first is for the mark that says a message has been heard. It takes the first
// place in line at once, and what it returns makes the change: the answer may be
// done before Feishu has taken this one.
func (t *feishuReactionTracker) first(ctx context.Context, client FeishuRichClient, originMessageID string) (put func()) {
	s := t.slot(originMessageID)
	select {
	case s.gate <- struct{}{}:
		return func() { t.change(ctx, client, s, originMessageID, FeishuReactionProcessing, always) }
	default:
		return func() {} // it is being marked already
	}
}

// change is made by whoever has the gate of a message, and opens it again.
func (t *feishuReactionTracker) change(ctx context.Context, client FeishuRichClient, s *feishuReactionSlot, originMessageID string, state FeishuReactionState, holds func() bool) bool {
	defer func() { <-s.gate }()
	if ctx.Err() != nil {
		return true // the number of the last mark is kept for the next process
	}
	if !holds() {
		return false
	}
	emoji := feishuStatusEmoji(state)

	t.mu.Lock()
	prevID := s.reactionID
	prevEmoji := s.emoji
	t.mu.Unlock()

	if emoji != "" && prevEmoji == emoji && prevID != "" {
		return true
	}

	ctx, done := toItsEnd(ctx)
	defer done()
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
	return true
}

// toItsEnd gives what is being told to Feishu three of the five seconds in which
// the Hub stops. Feishu may have taken it already, and the next process has to know
// its number: a mark or a card that nobody knows of says "in progress" for good.
func toItsEnd(ctx context.Context) (longer context.Context, done func()) {
	longer, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stop := context.AfterFunc(ctx, func() { time.AfterFunc(3*time.Second, cancel) })
	return longer, func() { stop(); cancel() }
}

// Forget removes cached reaction state for originMessageID once no further updates are expected.
func (t *feishuReactionTracker) Forget(originMessageID string) {
	t.mu.Lock()
	delete(t.byOrigin, originMessageID)
	t.mu.Unlock()
}
