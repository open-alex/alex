package hub

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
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
// about its conversation, and finds another name if it was called by it.
func unsay(ctx context.Context, h *Hub, msg domain.Message, words string) error {
	th, err := h.store.GetThread(ctx, msg.ThreadID)
	if err != nil || words == "" {
		return err
	}
	if th.Title != titleFrom(words) {
		return h.store.Unsay(ctx, th.ID, words, th.Title, th.Title)
	}
	var next string
	_ = h.store.Reader().QueryRowContext(ctx, `SELECT content FROM messages WHERE thread_id=? AND sender_type='user' AND sender_id<>'handoff' AND recalled=0 AND content<>'' ORDER BY rowid LIMIT 1`, th.ID).Scan(&next)
	if next = titleFrom(next); next == "" {
		next = say.T("已撤回 · %s", msg.CreatedAt.Local().Format("15:04"))
	}
	if err = h.store.Unsay(ctx, th.ID, words, th.Title, next); err == nil {
		h.feishuLive.rename(ctx, th.ID, next)
	}
	return err
}

// forgetWaiting drops a sentence that was taken back and has not gone out yet. It
// reports false if there is none.
func forgetWaiting(ctx context.Context, h *Hub, message string) (forgot bool, err error) {
	f, e := h.store.FollowupBy(ctx, "", message)
	if e == nil {
		var release func() // so that it does not go out meanwhile
		ctx, release = hold(ctx, h, f.ThreadID)
		defer release()
		if f, e = h.store.FollowupBy(ctx, "", message); e == nil && (f.Status == store.FollowupHeld || f.Status == store.FollowupUnsent) {
			_ = unsay(ctx, h, domain.Message{ThreadID: f.ThreadID, CreatedAt: f.At}, f.Text)
			h.feishuLive.endRecalled(ctx, message) // first, or its card finds no turn and says that it failed
		}
	}
	if forgot, err = h.store.ForgetWaiting(ctx, message); forgot && e == nil {
		goneBefore(ctx, h, f)
	}
	return forgot, err
}

// endRecalled ends the wait of a sentence that was taken back before anything
// came of it. A card says so. Without one there is nothing to take back, and
// Feishu takes no reply to a message that is gone.
func (m *feishuLiveManager) endRecalled(ctx context.Context, message string) {
	row, err := m.hub.store.OutboxByKey(ctx, "feishu-reply-"+message)
	if err != nil {
		return
	}
	t := m.cardOf(row.ID)
	if t == nil {
		if row.Status == "pending" && !m.holds(row.ID) {
			_, _ = m.hub.store.UpdateOutboxStatus(ctx, row.ID, "canceled", 0)
		}
		return
	}
	t.mu.Lock()
	shows := t.hasCard()
	t.mu.Unlock()
	if shows {
		t.end(say.T("这句已经撤回，不会再发。"), FeishuTurnStateUnsent)
	} else {
		t.end("", FeishuTurnStateCanceled)
	}
	t.wake(true)
}

// rename changes what the cards of running turns are called, and those that ask
// for an approval.
func (m *feishuLiveManager) rename(ctx context.Context, thread domain.ThreadID, title string) {
	m.mu.Lock()
	asking := slices.Collect(maps.Values(m.approvals))
	m.mu.Unlock()
	for _, ref := range asking {
		ref.mu.Lock()
		shown := ref.approval.ThreadID == thread && !ref.busy && !ref.settled && ref.messageID != ""
		ref.busy = ref.busy || shown
		ref.mu.Unlock()
		if shown {
			card, _ := requestCard(ctx, m.hub, ref.approval, ref.target, ref.client.Brand(), title)
			_ = ref.client.PatchCard(ctx, ref.messageID, card)
			ref.showNext(ctx) // it may have been answered meanwhile
		}
	}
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

// offerStop says that the work a message began goes on without it. Taking words
// back is not the same as calling the work off, so the owner decides.
func offerStop(ctx context.Context, h *Hub, msg domain.Message) error {
	turns, err := h.store.LiveTurns(ctx, msg.ThreadID)
	if err != nil || !slices.ContainsFunc(turns, func(d store.Delivery) bool { return d.Item.InputID == msg.ID && d.Item.StopAt == nil }) {
		return err
	}
	row, err := h.store.OutboxByKey(ctx, "feishu-reply-"+msg.ExternalMsgID)
	var p OutboxPayload
	if err != nil || json.Unmarshal([]byte(row.PayloadJSON), &p) != nil {
		return err
	}
	r := replyTo(ctx, h, p)
	rich, ok := r.client.(FeishuRichClient)
	if !ok || r.target.Restricted {
		return nil
	}
	r.target.OriginMessageID = "" // nobody can reply to it any more
	r.target.ThreadID = string(msg.ThreadID)
	_, err = rich.SendReplyCards(ctx, r.target, instantCards(rich, r.target, FeishuTurnStateRunning, say.T("你撤回的那句已经在做了，没有停。要停就点下面，不点就接着做完。"), map[string]any{
		"tag": "button", "text": map[string]any{"tag": "plain_text", "content": say.T("停下")}, "type": "danger", "size": "medium", "margin": "4px 0px 0px 0px",
		"behaviors": []map[string]any{{"type": "callback", "value": map[string]any{"action": "interrupt", "thread_id": msg.ThreadID, "recalled": msg.ExternalMsgID}}},
	}), "recalled-"+msg.ExternalMsgID)
	return err
}

// stopRecalled stops the work of a message that was taken back. The card that
// offered it goes on to say how the stop goes.
func stopRecalled(ctx context.Context, h *Hub, event *callback.CardActionTriggerEvent, tid domain.ThreadID) *callback.CardActionTriggerResponse {
	key, _ := event.Event.Action.Value["recalled"].(string)
	turns, _ := h.store.LiveTurns(ctx, tid)
	if key == "" || event.Event.Context == nil || len(turns) == 0 {
		return stopFromCard(ctx, h, tid)
	}
	th, err := h.store.GetThread(ctx, tid)
	if err != nil {
		return stopFromCard(ctx, h, tid)
	}
	stops := []feishuStop{{Thread: tid, Name: nameOfWork(ctx, h, th)}}
	h.feishuLive.stopSaid(tid)
	resp := stopFromCard(ctx, h, tid)
	if resp.Toast.Type == "error" {
		return resp
	}
	p := OutboxPayload{ChatID: event.Event.Context.OpenChatID, ChatType: "p2p", Card: strings.TrimSpace(event.Event.Context.OpenMessageID), Stops: stops}
	raw, _ := json.Marshal(p)
	if _, err = h.store.CreateOutbox(ctx, domain.OutboxEntry{Channel: "feishu", ChatID: th.ChatID, ThreadID: tid, IdempotencyKey: "feishu-recalled-" + key, PayloadJSON: string(raw)}); err != nil {
		feishuLog("停了，但卡片不会跟着改: %v", err)
	}
	r := replyTo(ctx, h, p)
	if rich, ok := r.client.(FeishuRichClient); ok {
		r.target.ThreadID = string(tid)
		text, _ := howStopsGo(ctx, h, stops)
		resp.Card = &callback.Card{Type: "raw", Data: feishuTextCard(rich, r.target, text)}
	}
	return resp
}
