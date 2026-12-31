package hub

import (
	"context"
	"encoding/json"
	"time"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

const (
	waitingNow   = "followup_now"
	waitingApart = "followup_apart"
)

func (r *feishuReply) waitingButtons(ctx context.Context, res SendResult) (buttons []map[string]any) {
	if res.heldID == "" || r.target.Restricted || !r.h.verifiedOwner(ctx, r.route.OwnerScope) {
		return nil
	}
	f, err := r.h.store.FollowupBy(ctx, res.heldID, "")
	if err != nil || f.ThreadID != res.ThreadID || f.Status != store.FollowupHeld {
		return nil
	}
	turns, _, err := underWay(ctx, r.h, f.ThreadID)
	last, e := r.h.store.GetLatestSessionByThread(ctx, f.ThreadID)
	if err != nil || e != nil || !canCutIn(ctx, r.h, f, last, turns) {
		return nil
	}
	add := func(label, action, style string) {
		value := map[string]any{"action": action, "thread_id": string(f.ThreadID), "followup": f.ID, "turn": turns[len(turns)-1].Item.ID}
		buttons = append(buttons, map[string]any{
			"tag": "button", "text": map[string]any{"tag": "plain_text", "content": label}, "type": style, "size": "small",
			"behaviors": []map[string]any{{"type": "callback", "value": value}},
		})
	}
	if hearsMidTurn(last.Harness) {
		add(say.T("现在就说"), waitingNow, "primary")
	}
	if th, err := r.h.store.GetThread(ctx, f.ThreadID); err == nil && canBeginApart(ctx, r.h, f, th) {
		add(say.T("另开对话"), waitingApart, "default")
	}
	return buttons
}

type waitingCard struct {
	thread, turn, bot, owner, chat, message string
}

func (c waitingCard) check(ctx context.Context, h *Hub, f store.Followup) error {
	row, err := h.store.OutboxByKey(ctx, "feishu-reply-"+f.Key)
	var p OutboxPayload
	if err != nil || json.Unmarshal([]byte(row.PayloadJSON), &p) != nil || p.ChatType != "p2p" ||
		p.BotScope != c.bot || p.OwnerScope != c.owner || c.chat == "" || p.ChatID != c.chat ||
		c.message == "" || p.Card != c.message || string(f.ThreadID) != c.thread || c.turn == "" {
		return feishu.ErrCardLost
	}
	switch f.Status {
	case store.FollowupSending:
		return feishu.RefusalError(say.T("这句正在送出，不会重复发送。"))
	case store.FollowupSent:
		return feishu.RefusalError(say.T("这句已经送出，不会重复发送。"))
	case store.FollowupDropped:
		return feishu.RefusalError(say.T("这句已撤回，不会再发。"))
	case store.FollowupApart:
		return feishu.RefusalError(say.T("这句已经另开对话。"))
	case store.FollowupUnsent:
		return feishu.RefusalError(say.T("上一轮已结束，这句没有送出。请到网页查看。"))
	case store.FollowupHeld:
	default:
		return feishu.RefusalError(say.T("这句已不在排队，请到网页查看。"))
	}
	turns, _, err := underWay(ctx, h, f.ThreadID)
	if err != nil {
		return err
	}
	if len(turns) == 0 || turns[len(turns)-1].Item.ID != c.turn || turns[len(turns)-1].Item.StopAt != nil {
		return feishu.RefusalError(say.T("原来那一轮已结束，按钮已失效。"))
	}
	return nil
}

func tapWaiting(ctx context.Context, h *Hub, bot *botConnection, event *callback.CardActionTriggerRequest, cfg domain.FeishuConfig, budget time.Duration) *callback.CardActionTriggerResponse {
	val := event.Action.Value
	id, _ := val["followup"].(string)
	c := waitingCard{bot: bot.scopeID(), owner: feishuOwnerBinding(cfg)}
	c.thread, _ = val["thread_id"].(string)
	c.turn, _ = val["turn"].(string)
	if event.Context != nil {
		c.chat, c.message = event.Context.OpenChatID, event.Context.OpenMessageID
	}
	if id == "" || c.thread == "" || c.turn == "" {
		return &callback.CardActionTriggerResponse{Toast: &callback.Toast{Type: "error", Content: feishu.ErrCardLost.Error()}}
	}
	apart := val["action"] == waitingApart
	done := make(chan *callback.Toast, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), feishu.CardActionAsyncTimeout)
		defer cancel()
		who := SendRequest{ownerBinding: c.owner, by: fromFeishu(c.owner)}
		_, err := actOnWaiting(ctx, h, id, who, apart, "", &c)
		switch {
		case err != nil:
			done <- &callback.Toast{Type: "error", Content: failureReason(ctx, h, err)}
		case apart:
			done <- &callback.Toast{Type: "success", Content: say.T("已另开对话，结果在网页上查看。")}
		default:
			done <- &callback.Toast{Type: "success", Content: say.T("已插话")}
		}
	}()
	select {
	case toast := <-done:
		return &callback.CardActionTriggerResponse{Toast: toast}
	case <-time.After(budget):
		return &callback.CardActionTriggerResponse{Toast: &callback.Toast{Type: "info", Content: say.T("正在处理，稍等")}}
	}
}
