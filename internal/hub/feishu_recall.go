package hub

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// unnamed is the key under which a conversation keeps the name it has only
// because the words it was called by were taken back.
func unnamed(tid domain.ThreadID) string { return "unnamed:" + string(tid) }

// Old conversations can still be recalled by their original 48-character prefix.
func legacyTitle(words string) string {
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
	if old := legacyTitle(words); th.Title == old {
		first = old
	}
	var waitErr error
	if first != "" && msg.Recalled {
		waitErr = h.store.UnsayWaitTitle(ctx, msg.ID, first, say.T("已撤回 · %s", msg.CreatedAt.Local().Format("15:04")))
	}
	if !named && th.Title != first {
		return errors.Join(waitErr, h.store.Unsay(ctx, th.ID, words, first, th.Title))
	}
	var next string
	_ = h.store.Reader().QueryRowContext(ctx, `SELECT content FROM messages WHERE thread_id=? AND sender_type='user' AND sender_id<>'handoff' AND recalled=0 AND content<>'' AND lower(trim(content))<>'/stop' AND external_msg_id NOT LIKE 'pick\_%' ESCAPE '\' ORDER BY rowid LIMIT 1`, th.ID).Scan(&next)
	if next = titleFrom(next); next == "" {
		next = say.T("已撤回 · %s", msg.CreatedAt.Local().Format("15:04"))
		err = h.store.SetSystemState(ctx, unnamed(th.ID), next)
	}
	if err = errors.Join(err, h.store.Unsay(ctx, th.ID, words, first, next), h.store.Unsay(ctx, th.ID, words, th.Title, next)); err == nil {
		h.feishuLive.rename(ctx, th.ID, next)
	}
	return errors.Join(waitErr, err)
}

// nameAgain calls such a conversation by what is said in it next.
func nameAgain(ctx context.Context, h *Hub, req SendRequest) error {
	was, err := h.store.GetSystemState(ctx, unnamed(req.ThreadID))
	next := initialTitle(req)
	if errors.Is(err, sql.ErrNoRows) || err == nil && (was == "" || next == "" || req.controlNotice != "" || req.chose) {
		return nil
	}
	th, e := h.store.GetThread(ctx, req.ThreadID)
	if err = errors.Join(err, e); err == nil && th.Title == was {
		err = h.store.Unsay(ctx, th.ID, was, was, next)
		h.feishuLive.rename(ctx, th.ID, next)
	}
	return errors.Join(err, h.store.SetSystemState(ctx, unnamed(req.ThreadID), ""))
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
	} else if forgot {
		h.feishuLive.endRecalled(ctx, message) // Alex had asked back
	}
	return forgot, err
}

// endRecalled ends the wait of a sentence that was taken back before anything
// came of it, and says so where the wait shows. Feishu takes no reply to a message
// that is gone, so where nothing shows it is said in the chat.
func (m *feishuLiveManager) endRecalled(ctx context.Context, message string) {
	row, err := m.hub.store.OutboxByKey(ctx, "feishu-reply-"+message)
	if err != nil {
		return
	}
	text := say.T("这句已经撤回，不会再发。")
	told := correct(ctx, m.hub, row, text)
	if t := m.cardOf(row.ID); t != nil {
		if told = told || t.showProcess; t.showProcess {
			t.end(text, FeishuTurnStateUnsent)
		} else {
			t.end("", FeishuTurnStateCanceled)
		}
		t.wake(true)
	} else if row.Status != "pending" || m.holds(row.ID) {
		return // its last words are said, or on their way
	} else {
		_, _ = m.hub.store.UpdateOutboxStatus(ctx, row.ID, "canceled", 0)
	}
	if !told {
		m.wg.Go(func() {
			if _, err := sayInChat(context.WithoutCancel(ctx), m.hub, row, text, "gone-"+message); err != nil {
				feishuLog("消息 %s 撤回了，没能说明不会再发: %v", message, err)
			}
		})
	}
}

// correct rewrites what Alex said at once under a sentence, that it waits or a
// question about it, when that no longer holds. It reports false if nothing was said.
func correct(ctx context.Context, h *Hub, row domain.OutboxEntry, words string) bool {
	var p OutboxPayload
	_ = json.Unmarshal([]byte(row.PayloadJSON), &p)
	r := replyTo(ctx, h, p)
	rich, ok := r.client.(FeishuRichClient)
	if !ok || p.Card == "" {
		return false
	}
	r.target.ThreadID = string(row.ThreadID)
	h.feishuLive.wg.Go(func() { // nobody has to wait for Feishu
		if err := rich.PatchCard(context.WithoutCancel(ctx), r.target, p.Card, feishuTextCard(rich, r.target, words)); err != nil {
			feishuLog("消息 %s 下面的话过时了，但没改成: %v", p.ReplyTo, err)
		}
	})
	return true
}

// sayInChat tells the owner something about a message he took back.
func sayInChat(ctx context.Context, h *Hub, row domain.OutboxEntry, text, key string, buttons ...map[string]any) (card string, err error) {
	var p OutboxPayload
	if err = json.Unmarshal([]byte(row.PayloadJSON), &p); err != nil {
		return "", err
	}
	r := replyTo(ctx, h, p)
	rich, ok := r.client.(FeishuRichClient)
	if !ok || r.target.Restricted {
		return "", nil
	}
	r.target.OriginMessageID = "" // nobody can reply to it any more
	r.target.ThreadID = string(row.ThreadID)
	return rich.SendReplyCards(ctx, r.target, instantCards(rich, r.target, FeishuTurnStateRunning, text, buttons...), key)
}

// sentenceWith finds the sentence a message is part of. A picture goes with what
// was said after it.
func sentenceWith(ctx context.Context, h *Hub, message string) string {
	var p OutboxPayload
	row, err := h.store.OutboxByKey(ctx, "feishu-reply-"+message)
	if err == nil && json.Unmarshal([]byte(row.PayloadJSON), &p) == nil && p.With != "" {
		return sentenceWith(ctx, h, p.With)
	}
	return message
}

// takeOff takes a picture off the sentence it was put together with. There is no
// such sentence while Alex still sorts it, or asks about it.
func takeOff(ctx context.Context, h *Hub, picture, words string) error {
	var p OutboxPayload
	row, err := h.store.OutboxByKey(ctx, "feishu-reply-"+words)
	if err = cmp.Or(err, json.Unmarshal([]byte(row.PayloadJSON), &p)); err != nil {
		return err
	}
	mine := func(file string) bool { return p.Parts[file] == picture }
	if f, e := h.store.FollowupBy(ctx, "", words); e == nil { // it waits
		held, release := hold(ctx, h, f.ThreadID)
		defer release()
		if f, err = h.store.FollowupBy(held, "", words); err != nil {
			return err
		}
		req := unpack(f)
		req.AssetIDs = slices.DeleteFunc(req.AssetIDs, mine)
		f.Request = pack(req)
		if _, err = h.store.MoveFollowup(held, f, f.Status); err != nil || f.Turn == "" {
			return err
		}
	}
	m, err := h.store.GetMessageByExternalID(ctx, words)
	if err != nil {
		return err
	}
	return h.store.SetAttachments(ctx, m.ID, slices.DeleteFunc(m.Attachments, func(a domain.MessageAttachment) bool { return mine(a.ID) }))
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
			_ = ref.client.PatchCard(ctx, ref.target, ref.messageID, card)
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

// isRecalled tells whether a sentence of the conversation was taken back.
func isRecalled(ctx context.Context, h *Hub, id domain.MessageID) (gone bool) {
	_ = h.store.Reader().QueryRowContext(ctx, `SELECT recalled FROM messages WHERE id=?`, id).Scan(&gone)
	return gone
}

// recalledWork finds the turn that something which was taken back is part of, if
// it still goes on, and else says how that ended.
func recalledWork(ctx context.Context, h *Hub, message string) (d store.Delivery, live bool, over string, err error) {
	words := sentenceWith(ctx, h, message)
	f, e := h.store.FollowupBy(ctx, "", words)
	if e == nil && f.Status == store.FollowupDropped {
		return d, false, say.T("这句已经撤回，不会再发。"), nil
	}
	m, err := h.store.GetMessageByExternalID(ctx, words)
	if err != nil {
		return d, false, "", err
	}
	began := m.ID
	if f.Turn != "" { // it waited, or was added to what was going on
		err = h.store.Reader().QueryRowContext(ctx, `SELECT json_extract(item,'$.input_message_id') FROM instructions WHERE id=?`, f.Turn).Scan(&began)
	}
	if err == nil {
		d, live, err = openTurn(ctx, h, m.ThreadID, began)
		live = live && d.Item.ID != ""
	}
	if err != nil || live {
		return d, live, "", err
	}
	over = say.T("那句没有做完，已经停了。")
	if last, _, err := h.store.TurnFor(ctx, takenOverAs(ctx, h, began)); err == nil && last.State == "done" {
		over = say.T("那句已经做完。")
	}
	return d, false, over, nil
}

// settleRecalled sees to the turn that something which was taken back is part of.
// If it has not gone out yet, it goes without that. Else the owner is asked:
// taking words back is not the same as calling the work off.
func settleRecalled(ctx context.Context, h *Hub, message string) error {
	d, live, _, err := recalledWork(ctx, h, message)
	if errors.Is(err, sql.ErrNoRows) || err == nil && (!live || d.Item.StopAt != nil) {
		return nil
	}
	if err == nil && d.State == "queued" {
		var back bool
		if back, err = h.store.Unqueue(ctx, d.Item.ID); back {
			turnedAway(ctx, h, d.Item.ID, &protocol.WireError{Code: protocol.CodeBusy})
			goOn(ctx, h, d.Item.ThreadID, "")
			return nil
		}
	}
	rest, e := saidFor(ctx, h, domain.Message{ID: d.Item.InputID, ThreadID: d.Item.ThreadID})
	if err = cmp.Or(err, e); err != nil {
		return err
	}
	if len(rest) > 0 {
		return notTakenBack(ctx, h, message)
	}
	row, err := h.store.OutboxByKey(ctx, "feishu-reply-"+message)
	if err != nil {
		return err
	}
	row.ThreadID = d.Item.ThreadID
	card, err := sayInChat(ctx, h, row, say.T("你撤回的那句已经在做了，没有停。要停就点下面，不点就接着做完。"), "recalled-"+message, map[string]any{
		"tag": "button", "text": map[string]any{"tag": "plain_text", "content": say.T("停下")}, "type": "danger", "size": "medium", "margin": "4px 0px 0px 0px",
		"behaviors": []map[string]any{{"type": "callback", "value": map[string]any{"action": "interrupt", "thread_id": d.Item.ThreadID, "recalled": message}}},
	})
	if err != nil || card == "" {
		return err
	}
	var p OutboxPayload
	_ = json.Unmarshal([]byte(row.PayloadJSON), &p)
	return followOffer(ctx, h, d.Item.ThreadID, OutboxPayload{BotScope: p.BotScope, OwnerScope: p.OwnerScope, ChatID: p.ChatID, ChatType: p.ChatType, Card: card, Recalled: message})
}

// notTakenBack is for what went out together with other words. Whether these are
// still wanted without it, only the owner can tell.
func notTakenBack(ctx context.Context, h *Hub, message string) error {
	row, err := h.store.OutboxByKey(ctx, "feishu-reply-"+message)
	if err == nil {
		_, err = sayInChat(ctx, h, row, say.T("没撤成：它和别的话一起交上去了。要停就说「停」。"), "recalled-"+message)
	}
	return err
}

// followOffer has the outbox worker rewrite the card that offers to stop a turn,
// once there is nothing left to stop, see followStop.
func followOffer(ctx context.Context, h *Hub, tid domain.ThreadID, p OutboxPayload) error {
	raw, _ := json.Marshal(p)
	key := "feishu-recalled-" + p.Recalled
	_, err := h.store.CreateOutbox(ctx, domain.OutboxEntry{Channel: "feishu", ThreadID: tid, IdempotencyKey: key, PayloadJSON: string(raw)})
	if errors.Is(err, store.ErrOutboxTaken) {
		var row domain.OutboxEntry
		if row, err = h.store.OutboxByKey(ctx, key); err == nil {
			_, err = h.store.PatchOutbox(ctx, row.ID, p)
		}
	}
	return err
}

// stopRecalled stops the work of a message that was taken back, and nothing else
// in its conversation. The card that offered it, in the chat of route, goes on to
// say how the stop goes.
func stopRecalled(ctx context.Context, h *Hub, route OutboxPayload, event *callback.CardActionTriggerEvent, tid domain.ThreadID) *callback.CardActionTriggerResponse {
	message, _ := event.Event.Action.Value["recalled"].(string)
	if message == "" || event.Event.Context == nil {
		return stopFromCard(ctx, h, tid)
	}
	ctx = context.WithoutCancel(ctx)
	d, live, text, err := recalledWork(ctx, h, message)
	if err == nil && live {
		h.feishuLive.stopSaid(tid)
		// Another sentence may have begun that turn, which was taken back as well.
		text, err = leave(ctx, h, tid, []domain.MessageID{d.Item.InputID})
		stops := []feishuStop{{Thread: tid}} // the card says already which one, and its words are gone
		if now, going := howStopsGo(ctx, h, stops); err == nil && going {
			text = now
			offer := route
			offer.ChatID, offer.Card, offer.Recalled, offer.Stops = event.Event.Context.OpenChatID, event.Event.Context.OpenMessageID, message, stops
			err = followOffer(ctx, h, tid, offer)
		}
		text = cmp.Or(text, say.T("已停止。")) // it ended at this moment
	}
	if err != nil {
		return &callback.CardActionTriggerResponse{Toast: &callback.Toast{Type: "error", Content: failureReason(ctx, h, err)}}
	}
	resp := &callback.CardActionTriggerResponse{Toast: &callback.Toast{Type: "info", Content: text}}
	r := replyTo(ctx, h, route)
	if rich, ok := r.client.(FeishuRichClient); ok {
		r.target.ThreadID = string(tid)
		resp.Card = &callback.Card{Type: "raw", Data: feishuTextCard(rich, r.target, text)}
	}
	return resp
}
