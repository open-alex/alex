package hub

import (
	"context"
	"encoding/json"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

// feishuReply is the one row that answers a Feishu message. Taking it comes
// before all other work, so another copy of the message finds it taken.
type feishuReply struct {
	h      *Hub
	client FeishuClient // nil while an extra bot reconnects
	id     domain.OutboxID
	key    string
	route  OutboxPayload
	target FeishuReplyTarget
}

func replyTo(ctx context.Context, h *Hub, route OutboxPayload) *feishuReply {
	return &feishuReply{h: h, client: h.botClient(ctx, route.BotScope), route: route, target: FeishuReplyTarget{
		ChatID:          route.ChatID,
		OriginMessageID: route.ReplyTo,
		ChatType:        route.ChatType,
		FeishuThreadID:  route.FeishuThreadID,
		WebBaseURL:      webBase(h),
		LinkOpenMode:    feishuLinkOpenSidebarSemi,
		Restricted:      route.BotScope != "" && route.OwnerScope == "" || route.ChatType != "p2p",
	}}
}

// answer replies with what came of a message.
func (r *feishuReply) answer(ctx context.Context, cfg domain.FeishuConfig, res SendResult) {
	switch res.RouteAction {
	case "ask":
		r.ask(ctx, res.Asking)
	case "dropped":
		r.leave(ctx)
	case "stopped":
		r.link(ctx, res)
		r.showStop(ctx, res)
	case "held":
		// "继续" picks its conversation from these rows, and what was just
		// stopped is one. An answer about progress is not.
		r.link(ctx, res)
		fallthrough
	case "status_reply":
		r.say(ctx, FeishuTurnStateCompleted, res.ThreadID, res.StatusText)
	default:
		r.follow(ctx, cfg, res)
	}
}

// leave takes the mark off a message that gets no answer of its own.
func (r *feishuReply) leave(ctx context.Context) {
	ctx = context.WithoutCancel(ctx)
	if rich, ok := r.client.(FeishuRichClient); ok {
		r.mark(ctx, rich, FeishuReactionStopped)
	}
	_, _ = r.h.store.PatchOutbox(ctx, r.id, map[string]any{"kept": nil})
	_, _ = r.h.store.UpdateOutboxStatus(ctx, r.id, "canceled", 0)
}

// takeFeishuReply takes cfg, the settings of the bot that was written to, and
// owner, who the owner is to Alex whichever bot he writes to.
func takeFeishuReply(ctx context.Context, h *Hub, cfg domain.FeishuConfig, owner string, ev FeishuInboundEvent) (*feishuReply, error) {
	if ev.MessageID == "" || ev.ChatID == "" {
		return nil, say.Errorf("飞书消息没有编号")
	}
	route := OutboxPayload{Inbound: true, BotScope: ev.bot.scopeID(), ChatID: ev.ChatID, ChatType: ev.ChatType, FeishuThreadID: ev.ThreadID, ReplyTo: ev.MessageID}
	// An unverified event cannot resume a CLI that has seen a private profile.
	if ev.ChatType == "p2p" && ev.SenderID != "" && ev.SenderID == cfg.OwnerOpenID && ev.ownerBinding == feishuOwnerBinding(cfg) {
		route.OwnerScope = owner
	}
	r := replyTo(ctx, h, route)
	r.key = "feishu-reply-" + ev.bot.key(ev.MessageID)
	kept := r.route
	kept.Kept = keepEvent(ev)
	payload, err := json.Marshal(kept)
	if err != nil {
		return nil, err
	}
	row, err := h.store.CreateOutbox(ctx, domain.OutboxEntry{Channel: "feishu", IdempotencyKey: r.key, PayloadJSON: string(payload)})
	r.id = row.ID
	return r, err
}

func (r *feishuReply) link(ctx context.Context, res SendResult) {
	if err := r.h.store.LinkOutbox(context.WithoutCancel(ctx), r.id, res.ChatID, res.ThreadID); err != nil {
		feishuLog("消息 %s 没有关联到对话 %s: %v", r.route.ReplyTo, res.ThreadID, err)
	}
}

// follow shows the work that was started and answers when it ends.
func (r *feishuReply) follow(ctx context.Context, cfg domain.FeishuConfig, res SendResult) {
	r.link(ctx, res)
	joinTurn(ctx, r.h, r.id, res)
	if rich, ok := r.client.(FeishuRichClient); ok {
		r.target.ThreadID = string(res.ThreadID)
		r.h.feishuLive.StartTurn(ctx, rich, res, r.target, cfg.ShowProcessEnabled() && !r.target.Restricted, r.id)
	}
}

// say answers right away. What does not get through stays in the row for the
// outbox worker to send again.
func (r *feishuReply) say(ctx context.Context, state FeishuTurnState, thread domain.ThreadID, text string, buttons ...map[string]any) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	err := say.Errorf("机器人没有连上")
	if rich, ok := r.client.(FeishuRichClient); ok {
		r.target.ThreadID = string(thread)
		r.h.feishuLive.reactions.keep(r.route.ReplyTo, r.id, feishuMark(ctx, r.h, r.id))
		r.route.Card, err = r.h.feishuLive.DeliverInstantReply(ctx, rich, r.target, state, text, r.key, buttons...)
	} else if r.client != nil {
		err = r.client.ReplyMessage(ctx, r.route.ChatID, r.route.ReplyTo, text)
	}
	if err == nil {
		err = r.said(ctx, state == FeishuTurnStateRunning)
	} else {
		r.route.Stops = nil // the words sent later are the last ones
		feishuLog("消息 %s 的回复没有送到，稍后再送: %v", r.route.ReplyTo, err)
		if len(buttons) > 0 { // what is sent later is plain text
			text += say.T("\n\n到网页首页点选：%s", webBase(r.h))
		}
		r.route.Text = text
		payload, _ := json.Marshal(r.route)
		_, err = r.h.store.UpdateOutboxPayload(ctx, r.id, string(payload))
	}
	if err != nil {
		feishuLog("消息 %s 的回复没记下来: %v", r.route.ReplyTo, err)
	}
}

// said notes which card answers the message. The row stays open while there is
// more to come on that card.
func (r *feishuReply) said(ctx context.Context, more bool) error {
	_, err := r.h.store.PatchOutbox(ctx, r.id, OutboxPayload{Card: r.route.Card, Stops: r.route.Stops, About: r.route.About})
	if err == nil && !more {
		_, err = r.h.store.UpdateOutboxStatus(ctx, r.id, "sent", 0)
	}
	return err
}

// fail answers a message that started nothing. A group only learns that; the
// reason goes to the owner in private.
func (r *feishuReply) fail(ctx context.Context, cfg domain.FeishuConfig, ev FeishuInboundEvent, res SendResult, cause error) SendResult {
	feishuLog("消息 %s 没有处理成功: %v", ev.MessageID, cause)
	if res.StatusText == "" {
		res.StatusText = say.T("没发出去：%s", failureReason(ctx, r.h, cause))
	}
	if ev.ChatType != "p2p" {
		reason := say.T("%s里 @ 我的一条消息没有处理成功：「%s」\n\n%s", feishuGroupLabel(ctx, r.h, "", ev.ChatID, time.Minute), feishuPlainInMD(ev.preview()), res.StatusText)
		res.StatusText = say.T("这条没有处理成功，请稍后再试。")
		if err := r.tellOwner(ctx, cfg, reason); err == nil {
			res.StatusText = say.T("这条没有处理成功，已转告本人。")
		} else {
			feishuLog("没能转告本人: %v", err)
		}
	}
	res.RouteAction = "not_started"
	r.say(ctx, FeishuTurnStateFailed, res.ThreadID, res.StatusText)
	return res
}

func (r *feishuReply) tellOwner(ctx context.Context, cfg domain.FeishuConfig, text string) error {
	rich, ok := r.client.(FeishuRichClient)
	if !ok || cfg.OwnerOpenID == "" {
		return say.Errorf("没有能私聊本人的机器人")
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	card := BuildFeishuReplyCards(FeishuReplyCardInput{ChatType: "p2p", Markdown: text}, FeishuCardLinkOptions{WebBaseURL: r.target.WebBaseURL, Brand: cfg.Brand})[0]
	_, err := rich.SendInteractiveCard(ctx, FeishuReplyTarget{ChatID: "open_id:" + cfg.OwnerOpenID, ChatType: "p2p"}, card, r.key+":owner")
	return err
}

// closeFeishuTurn answers a message whose work ended without an answer. A live
// turn does not outlast a restart, and lark-cli and the sandbox never have one.
// The words then go into the row for the outbox worker.
func closeFeishuTurn(ctx context.Context, h *Hub, thread domain.ThreadID, session domain.SessionID, command, private, group string) {
	ctx = context.WithoutCancel(ctx)
	text := group
	if th, err := h.store.GetThread(ctx, thread); err == nil {
		if chat, err := h.store.GetChat(ctx, th.ChatID); err == nil && !domain.IsExternalTrustDomain(chat.ExternalChatID) {
			text = private
		}
	}
	if h.feishuLive.running(session) != nil {
		h.feishuLive.OnSessionTerminal(ctx, thread, session, FeishuTurnStateFailed, text)
		return
	}
	state := FeishuTurnStateFailed
	if sess, err := h.store.GetSession(ctx, session); err == nil && sess.Status == domain.SessionInterrupted {
		state = FeishuTurnStateCanceled // the owner's own stop
	}
	fillFeishuReply(ctx, h, thread, session, command, text, state)
}

var (
	feishuNeverStarted       = say.Later("Alex 刚才重启，这条没处理完。请再发一次。")
	feishuResultUnknown      = say.Later("没做完就断了，执行结果未确认，不会自动重做。先核对做到了哪一步，要接着做就说「继续」。")
	feishuGroupResultUnknown = say.Later("没做完就断了，执行结果未确认，不会自动重做。要接着做，请再 @ 我说一次。")
)
