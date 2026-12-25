package hub

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

// feishuStop is something the owner stopped with a sentence, for the card under
// that sentence.
type feishuStop struct {
	Thread domain.ThreadID `json:"thread"`
	Name   string          `json:"name"`
	Rest   string          `json:"rest,omitempty"`  // what becomes of its reminders, and of what was handed over there
	Alone  string          `json:"alone,omitempty"` // what else runs and was left alone
	Idle   bool            `json:"idle,omitempty"`  // nothing ran there itself, so Rest says it all
}

// howStopsGo is what the card says, and whether there is more to come. Nothing
// is called stopped before its device reports the end.
func howStopsGo(ctx context.Context, h *Hub, stops []feishuStop) (text string, going bool) {
	var lines []string
	for _, s := range stops {
		note := stopNote(ctx, h, s.Thread)
		going = going || note != ""
		if note == "" && !s.Idle {
			note = say.T("已停止。")
		}
		if note = andThen(note, s.Rest); s.Name != "" {
			note = say.T("停的是「%s」。%s", s.Name, note)
		}
		lines = append(lines, note+s.Alone)
	}
	if len(lines) == 1 {
		return lines[0], going
	}
	return "- " + strings.Join(lines, "\n- "), going
}

// showStop answers a sentence that stopped something. The one card stays with
// the stop until it is through, see followStop.
func (r *feishuReply) showStop(ctx context.Context, res SendResult) {
	if len(r.route.Stops) == 0 {
		r.say(ctx, FeishuTurnStateCompleted, res.ThreadID, res.StatusText)
		return
	}
	text, going := howStopsGo(ctx, r.h, r.route.Stops)
	// Most devices need a moment. The phone rings once, so better with the outcome.
	for wait := 0; going && wait < 15 && ctx.Err() == nil; wait++ {
		time.Sleep(100 * time.Millisecond)
		text, going = howStopsGo(ctx, r.h, r.route.Stops)
	}
	state := FeishuTurnStateCompleted
	if going {
		state = FeishuTurnStateRunning
	}
	r.say(ctx, state, res.ThreadID, text)
}

// followStop rewrites the card once everything it names has stopped, or once the
// work is over that it offers to stop. The outbox worker asks again and again,
// also after a restart.
func followStop(ctx context.Context, h *Hub, client FeishuRichClient, row domain.OutboxEntry, p OutboxPayload) {
	// A tap on a card is answered with a new version of it, which must not
	// arrive after this one.
	if time.Since(row.UpdatedAt) < 2*time.Second {
		return
	}
	text, going := howStopsGo(ctx, h, p.Stops)
	offer := len(p.Stops) == 0
	if offer {
		var err error
		_, going, text, err = recalledWork(ctx, h, p.Recalled)
		going = going || err != nil
	}
	if going {
		return
	}
	r := replyTo(ctx, h, p)
	r.id, r.key = row.ID, row.IdempotencyKey
	r.target.ThreadID = string(row.ThreadID)
	err := client.PatchCard(ctx, r.target, p.Card, feishuTextCard(client, r.target, text))
	if err != nil && offer { // not worth another message: its button finds out as well
		_, _ = h.store.UpdateOutboxStatus(ctx, row.ID, "failed", row.RetryCount+1)
		return
	}
	if err != nil {
		feishuLog("停好了，但原来那张卡片没改成，另外说一次: %v", err)
		_, _ = h.store.PatchOutbox(ctx, row.ID, map[string]any{"text": text, "stops": nil})
		return
	}
	r.mark(ctx, client, FeishuReactionDone)
	_, _ = h.store.UpdateOutboxStatus(ctx, row.ID, "sent", 0)
}

func feishuTextCard(client FeishuRichClient, target FeishuReplyTarget, text string) map[string]any {
	return instantCards(client, target, FeishuTurnStateCompleted, text)[0]
}

// mark puts the last emoji on the message.
func (r *feishuReply) mark(ctx context.Context, client FeishuRichClient, state FeishuReactionState) {
	marks := r.h.feishuLive.reactions
	marks.keep(r.route.ReplyTo, r.id, feishuMark(ctx, r.h, r.id))
	marks.SetState(ctx, client, r.route.ReplyTo, state)
	marks.Forget(r.route.ReplyTo)
}

// stopSaid lets the turns of a conversation end without a word when they have
// nothing to show: the card under the sentence that stops them says it.
func (m *feishuLiveManager) stopSaid(thread domain.ThreadID) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.turns {
		if t.threadID == thread {
			t.mu.Lock()
			t.stopSaid = true
			t.mu.Unlock()
		}
	}
}

// nameOfWork calls what a conversation is busy with by the sentence that asked
// for it. A few words say little without the matter they were about.
func nameOfWork(ctx context.Context, h *Hub, th domain.Thread) string {
	title := cleanThreadTitle(th.Title)
	_, waits, _ := toBegin(ctx, h, th.ID)
	var asked []string
	turns, _ := currentTurns(ctx, h, th.ID)
	for _, d := range turns {
		var said string
		_ = h.store.Reader().QueryRowContext(ctx, `SELECT content FROM messages WHERE id=? AND sender_type='user' AND sender_id<>'handoff' AND recalled=0`, d.Item.InputID).Scan(&said)
		asked = append(asked, said)
	}
	for _, said := range append(asked, waits.Text) {
		if said = cleanThreadTitle(said); said == "" || said == say.T(feishuOnlyParts) {
			continue
		}
		if utf8.RuneCountInString(said) < 8 && !strings.HasPrefix(title, said) {
			said = plainLabel(title, 32) + " · " + said
		}
		return plainLabel(said, 48)
	}
	return plainLabel(title, 48)
}
