package hub

import (
	"cmp"
	"context"

	"strings"
	"time"
	"unicode"

	"database/sql"
	"errors"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

const newTopicKey = "feishu-new-topic:"

// newTopicCommand reads "/new". With words behind it they start a new
// conversation. Alone it counts for the next message in this chat.
func newTopicCommand(ctx context.Context, h *Hub, chat, text string) (rest string, fresh, alone bool, err error) {
	word, rest := text, ""
	if i := strings.IndexFunc(text, unicode.IsSpace); i >= 0 {
		word, rest = text[:i], strings.TrimSpace(text[i:])
	}
	if strings.EqualFold(word, "/new") {
		if rest != "" {
			return rest, true, false, nil
		}
		return "", true, true, h.store.SetSystemState(ctx, newTopicKey+chat, h.now().UTC().Format(time.RFC3339))
	}
	kept, err := h.store.GetSystemState(ctx, newTopicKey+chat)
	if errors.Is(err, sql.ErrNoRows) || err == nil && kept == "" {
		return text, false, false, nil
	}
	if err != nil {
		return text, false, false, err
	}
	at, _ := time.Parse(time.RFC3339, kept)
	return text, h.now().Sub(at) < feishuWarmWindow, false, h.store.SetSystemState(ctx, newTopicKey+chat, "")
}

// quotedKeys names the messages a reply points at. A card of Alex answers one
// of the owner's messages, and that one is in the conversation.
func quotedKeys(ev FeishuInboundEvent, parent FeishuMessage) []string {
	var keys []string
	for _, id := range []string{ev.ParentID, parent.ParentID} {
		if id != "" {
			keys = append(keys, ev.bot.key(id))
		}
	}
	return keys
}

// ask puts the choice under the message, one button for each option.
func (r *feishuReply) ask(ctx context.Context, q *RouteQuestion) {
	var buttons []map[string]any
	for _, o := range q.Options {
		buttons = append(buttons, map[string]any{
			"tag": "button", "text": map[string]any{"tag": "plain_text", "content": o.Label}, "type": "default", "width": "fill", "size": "medium", "margin": "4px 0px 0px 0px",
			"behaviors": []map[string]any{{"type": "callback", "value": map[string]any{"action": "route", "route": q.ID, "choice": o.Choice}}},
		})
	}
	text := q.Text
	if _, rich := r.client.(FeishuRichClient); !rich {
		text += say.T("\n\n到网页首页点选：%s", webBase(r.h))
	}
	r.say(ctx, FeishuTurnStateCompleted, "", text, buttons...)
}

// followPicked goes on answering a Feishu message once the owner has chosen
// what it was about, on the card or on the page.
func followPicked(ctx context.Context, h *Hub, req SendRequest, res SendResult) {
	cfg, err := readFeishuConfig(ctx, h)
	key := "feishu-reply-" + req.ExternalMsgID
	row, e := h.store.OutboxByKey(ctx, key)
	if err = cmp.Or(err, e); err == nil {
		err = h.store.ReopenOutbox(ctx, row.ID)
	}
	if err != nil {
		feishuLog("消息 %s 选好了，但接不上原来的回复: %v", req.feishuRoute.ReplyTo, err)
		return
	}
	r := replyTo(ctx, h, *req.feishuRoute)
	// The question went out under the plain key, and Feishu sends each key once.
	r.id, r.key = row.ID, key+":picked"
	r.answer(ctx, cfg, res)
}

func routeFromCard(ctx context.Context, h *Hub, event *callback.CardActionTriggerEvent, cfg domain.FeishuConfig, budget time.Duration) *callback.CardActionTriggerResponse {
	id, _ := event.Event.Action.Value["route"].(string)
	choice, _ := event.Event.Action.Value["choice"].(string)
	toast := func(kind, text string) *callback.CardActionTriggerResponse {
		return &callback.CardActionTriggerResponse{Toast: &callback.Toast{Type: kind, Content: text}}
	}
	_, w, err := waitingFor(ctx, h, id)
	if err != nil {
		return toast("info", failureReason(ctx, h, err))
	}
	label := ""
	for _, o := range w.Question.Options {
		if o.Choice == choice {
			label = o.Label
		}
	}
	if label == "" || w.Feishu == nil {
		return toast("error", say.T("没有这个选项"))
	}
	card := BuildFeishuReplyCards(FeishuReplyCardInput{ChatType: "p2p", Markdown: say.T("你选了：%s", label)}, FeishuCardLinkOptions{WebBaseURL: webBase(h), Brand: cfg.Brand})[0]
	ctx = context.WithoutCancel(ctx)
	done := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(ctx, feishuCardActionAsyncTimeout)
		defer cancel()
		res, req, err := pickRoute(ctx, h, id, choice, SendRequest{ownerBinding: feishuOwnerBinding(cfg)})
		if err == nil {
			followPicked(ctx, h, req, res)
		}
		done <- err
	}()
	timer := time.NewTimer(budget)
	defer timer.Stop()
	select {
	case err := <-done:
		if err != nil {
			return toast("error", failureReason(ctx, h, err))
		}
		return &callback.CardActionTriggerResponse{Card: &callback.Card{Type: "raw", Data: card}}
	case <-timer.C:
	}
	go func() {
		ctx, cancel := context.WithTimeout(ctx, feishuCardActionAsyncTimeout)
		defer cancel()
		text := ""
		if err := <-done; err != nil {
			text = say.T("「%s」没办成：%s", label, failureReason(ctx, h, err))
			card = BuildFeishuReplyCards(FeishuReplyCardInput{ChatType: "p2p", Markdown: text}, FeishuCardLinkOptions{WebBaseURL: webBase(h), Brand: cfg.Brand})[0]
		}
		if rich, ok := h.getFeishuClient(ctx).(FeishuRichClient); ok && event.Event.Context != nil {
			_ = rich.PatchCard(ctx, event.Event.Context.OpenMessageID, card)
		}
	}()
	return toast("info", say.T("正在处理，稍等"))
}
