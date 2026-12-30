package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// choiceCard asks him in Feishu, with a button for each way to go on. Once that is
// settled it says how.
func choiceCard(h *Hub, c store.Choice, brand string) map[string]any {
	var elements []map[string]any
	add := func(size, margin, text string) {
		elements = append(elements, map[string]any{"tag": "markdown", "content": text, "text_size": size, "margin": margin})
	}
	page := ""
	if base := webBase(h); base != "" {
		page = feishu.WrapAppLink(strings.TrimRight(base, "/")+"/c/"+string(c.Thread), base, brand, feishu.LinkOpenSidebarSemi)
	}
	title := feishu.TruncatePlain(feishu.CleanThreadTitle(c.Title), 44)
	label, foot := say.T("等你选"), say.T("也可以在对话里直接说")
	if c.State != store.ChoiceOpen {
		label, foot = choiceEnd(c), c.Ended.Local().Format("15:04")
	}
	add("normal_v2", "0px", fmt.Sprintf("**%s**", feishu.EscapeInlineMD(c.Question)))
	if title != "" {
		add("x-small", "2px 0px 0px 0px", "<font color='grey'>"+feishu.EscapeInlineMD(title)+"</font>")
	}
	for i, o := range c.Options {
		if c.State != store.ChoiceOpen {
			continue
		}
		name, result := o.Name, feishu.EscapeInlineMD(o.Result)
		if i == c.Recommended {
			result = say.T("推荐") + " · " + result
		}
		elements = append(elements, map[string]any{
			"tag": "button", "text": map[string]any{"tag": "plain_text", "content": name}, "type": map[bool]string{true: "primary", false: "default"}[i == c.Recommended],
			"width": "fill", "size": "medium", "margin": "8px 0px 0px 0px",
			"behaviors": []map[string]any{{"type": "callback", "value": map[string]any{"action": phaseChoice, "choice": c.ID, "option": strconv.Itoa(i), "thread_id": string(c.Thread)}}},
		})
		add("x-small", "0px", "<font color='grey'>"+result+"</font>")
	}
	if c.State == store.ChoicePicked {
		add("normal_v2", "6px 0px 0px 0px", feishu.EscapeInlineMD(label))
		add("x-small", "0px", "<font color='grey'>"+feishu.EscapeInlineMD(c.Options[c.Picked].Result)+"</font>")
	} else if c.State != store.ChoiceOpen {
		add("normal_v2", "6px 0px 0px 0px", feishu.EscapeInlineMD(label))
	}
	elements = append(elements, feishu.BuildCompactFooter(foot, page))
	return map[string]any{
		"schema": "2.0",
		"config": map[string]any{"update_multi": true, "width_mode": "default", "summary": map[string]any{"content": say.T("%s：%s", label, feishu.TruncatePlain(c.Question, 64))}},
		"body": map[string]any{
			"direction": "vertical", "vertical_spacing": feishu.CompactBodySpacing, "padding": feishu.TraceBodyPadding, "elements": elements,
		},
	}
}

// waitingChoices lists the questions he has had time to answer on the page. They wait for
// as long as it takes, whatever has become of the turn that asked.
func waitingChoices(ctx context.Context, h *Hub, since time.Time) (out []notice, err error) {
	open, err := h.store.OpenChoices(ctx, "")
	if err != nil {
		return nil, err
	}
	for _, q := range open {
		if h.now().Sub(q.At) < noticeDelay {
			continue
		}
		row, err := h.store.OutboxByKey(ctx, noticePrefix+q.ID)
		if err == nil && row.Status != "pending" {
			continue
		}
		out = append(out, notice{id: q.ID, label: say.T("等你选"), why: say.T("要你选一个做法"), thread: q.Thread, title: feishu.CleanThreadTitle(q.Title), choice: &q, old: q.At.Before(since), recorded: err == nil})
	}
	return out, nil
}

// askInFeishu puts the question where he is talking in Feishu. If it does not get there,
// it goes to his private chat like any other, see ownerNotices.
func askInFeishu(ctx context.Context, h *Hub, c store.Choice) {
	t := h.feishuLive.running(c.Session)
	if t == nil {
		return
	}
	t.mu.Lock()
	client, target := t.client, t.target
	t.mu.Unlock()
	route, _ := feishuRoute(ctx, h, c.Thread)
	ctx = context.WithoutCancel(ctx)
	h.feishuLive.background(func() {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		sent, err := client.SendInteractiveCard(ctx, target, choiceCard(h, c, client.Brand()), noticePrefix+c.ID)
		if err != nil {
			feishu.Log("「%s」没问到飞书对话里: %v", c.Question, err)
			return
		}
		_, _ = h.store.CreateOutbox(ctx, domain.OutboxEntry{Channel: "feishu", IdempotencyKey: noticePrefix + c.ID, Status: "sent", PayloadJSON: noticeState{Message: sent, Asks: true, Bot: route.BotScope}.String()})
		settleChoiceCards(ctx, h) // he may have answered while it was on its way
	})
}

// settleChoiceCards has the cards of questions that are over say so. One that cannot be
// reached now is tried again with the next notices.
func settleChoiceCards(ctx context.Context, h *Hub) {
	list, _ := h.store.StaleChoiceCards(ctx)
	if len(list) == 0 {
		return
	}
	cfg, err := readFeishuConfig(ctx, h)
	if err != nil {
		return
	}
	target := feishu.ReplyTarget{ChatID: "open_id:" + cfg.OwnerOpenID, ChatType: "p2p", WebBaseURL: webBase(h), LinkOpenMode: feishu.LinkOpenSidebarSemi}
	for _, c := range list {
		var sent noticeState
		_ = json.Unmarshal([]byte(c.Payload), &sent)
		client, ok := h.botClient(ctx, sent.Bot).(feishu.RichClient)
		if !ok {
			continue
		}
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		err := client.PatchCard(ctx, target, sent.Message, choiceCard(h, c.Choice, client.Brand()))
		if err == nil || turnedDown(err) { // he may have deleted it
			_ = h.store.ChoiceShown(ctx, c.ID)
		}
		cancel()
	}
}

func pickFromCard(ctx context.Context, h *Hub, bot *botConnection, event *callback.CardActionTriggerEvent, cfg domain.FeishuConfig, budget time.Duration) *callback.CardActionTriggerResponse {
	toast := func(kind, text string) *callback.CardActionTriggerResponse {
		return &callback.CardActionTriggerResponse{Toast: &callback.Toast{Type: kind, Content: text}}
	}
	id, _ := event.Event.Action.Value["choice"].(string)
	number, _ := event.Event.Action.Value["option"].(string)
	option, err := strconv.Atoi(number)
	if err != nil {
		return toast("error", say.T("没有这个选项"))
	}
	c, err := h.store.GetChoice(ctx, id)
	if err != nil {
		return toast("error", say.T("找不到这个问题，请到网页上看"))
	}
	if !h.botOwnsThread(ctx, bot, c.Thread) {
		return toast("error", say.T("会话不属于此应用"))
	}
	route := OutboxPayload{Inbound: true, BotScope: bot.scopeID(), OwnerScope: feishuOwnerBinding(cfg), ChatType: "p2p"}
	if at := event.Event.Context; at != nil {
		route.ChatID, route.ReplyTo = at.OpenChatID, at.OpenMessageID
	}
	settled := func(c store.Choice) *callback.Card {
		return &callback.Card{Type: "raw", Data: choiceCard(h, c, cfg.Brand)}
	}
	ctx = context.WithoutCancel(ctx)
	done := make(chan *callback.CardActionTriggerResponse, 1)
	go func() {
		ctx, cancel := context.WithTimeout(ctx, feishu.CardActionAsyncTimeout)
		defer cancel()
		c, res, err := pickChoice(ctx, h, id, option, speaker{Name: theOwner, Proved: true}, &route)
		var over choiceOverError
		switch {
		case errors.As(err, &over):
			resp := toast("info", err.Error())
			resp.Card = settled(over.Choice)
			done <- resp
		case err != nil:
			done <- toast("error", failureReason(ctx, h, err))
		default:
			resp := &callback.CardActionTriggerResponse{Card: settled(c)}
			if res.StatusText != "" {
				resp.Toast = &callback.Toast{Type: "info", Content: res.StatusText}
			}
			done <- resp
		}
	}()
	timer := time.NewTimer(budget)
	defer timer.Stop()
	select {
	case resp := <-done:
		if resp.Card != nil {
			_ = h.store.ChoiceShown(ctx, id)
			choiceMoved(ctx, h, c.Thread)
		}
		return resp
	case <-timer.C:
	}
	go func() {
		<-done
		choiceMoved(ctx, h, c.Thread)
	}()
	return toast("info", say.T("正在处理，稍等"))
}

// followTap answers a tap below the card, as if he had written there.
func followTap(ctx context.Context, h *Hub, req SendRequest, res SendResult) {
	cfg, err := readFeishuConfig(ctx, h)
	r := replyTo(ctx, h, *req.feishuRoute)
	payload, _ := json.Marshal(r.route)
	row, e := h.store.CreateOutbox(ctx, domain.OutboxEntry{Channel: "feishu", IdempotencyKey: "feishu-reply-" + req.ExternalMsgID, PayloadJSON: string(payload)})
	if err = cmp.Or(err, e); err != nil {
		feishu.Log("选好了，但飞书里接不上回复: %v", err)
		return
	}
	r.id = row.ID
	r.follow(ctx, cfg, res)
}
