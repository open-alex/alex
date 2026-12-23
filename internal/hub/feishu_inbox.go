package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/store"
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
		WebBaseURL:      h.getPublicHubURL(),
		LinkOpenMode:    feishuLinkOpenSidebarSemi,
		Restricted:      route.BotScope != "" || route.ChatType != "p2p",
	}}
}

// answer replies with what came of a message.
func (r *feishuReply) answer(ctx context.Context, cfg domain.FeishuConfig, res SendResult) {
	switch res.RouteAction {
	case "ask":
		r.ask(ctx, res.Asking)
	case "stopped":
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

func takeFeishuReply(ctx context.Context, h *Hub, cfg domain.FeishuConfig, ev FeishuInboundEvent) (*feishuReply, error) {
	if ev.MessageID == "" || ev.ChatID == "" {
		return nil, say.Errorf("飞书消息没有编号")
	}
	r := replyTo(ctx, h, OutboxPayload{Inbound: true, BotScope: ev.bot.scopeID(), ChatID: ev.ChatID, ChatType: ev.ChatType, FeishuThreadID: ev.ThreadID, ReplyTo: ev.MessageID})
	r.key = "feishu-reply-" + ev.bot.key(ev.MessageID)
	// An unverified event cannot resume a CLI that has seen a private profile.
	if ev.bot == nil && ev.ChatType == "p2p" && ev.SenderID != "" && ev.SenderID == cfg.OwnerOpenID && ev.ownerBinding == feishuOwnerBinding(cfg) {
		r.route.OwnerScope = ev.ownerBinding
	}
	payload, err := json.Marshal(r.route)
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
		err = r.h.feishuLive.DeliverInstantReply(ctx, rich, r.target, state, text, r.key, buttons...)
	} else if r.client != nil {
		err = r.client.ReplyMessage(ctx, r.route.ChatID, r.route.ReplyTo, text)
	}
	if err == nil {
		_, err = r.h.store.UpdateOutboxStatus(ctx, r.id, "sent", 0)
	} else {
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

// fail answers a message that started nothing. A group only learns that; the
// reason goes to the owner in private.
func (r *feishuReply) fail(ctx context.Context, cfg domain.FeishuConfig, ev FeishuInboundEvent, res SendResult, cause error) SendResult {
	feishuLog("消息 %s 没有处理成功: %v", ev.MessageID, cause)
	if res.StatusText == "" {
		res.StatusText = say.T("没发出去：%s", failureReason(ctx, r.h, cause))
	}
	if ev.ChatType != "p2p" {
		reason := say.T("%s里 @ 我的一条消息没有处理成功：「%s」\n\n%s", feishuGroupLabel(ctx, r.h, ev.ChatID, time.Minute), feishuPlainInMD(ev.preview()), res.StatusText)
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
		h.feishuLive.OnSessionTerminal(thread, session, FeishuTurnStateFailed, text)
	} else {
		h.attachPendingFeishuReply(ctx, thread, session, command, text)
	}
}

var (
	feishuNeverStarted       = say.Later("Alex 刚才重启，这条没处理完。请再发一次。")
	feishuResultUnknown      = say.Later("没做完就断了，执行结果未确认，不会自动重做。先核对做到了哪一步，要接着做就说「继续」。")
	feishuGroupResultUnknown = say.Later("没做完就断了，执行结果未确认，不会自动重做。要接着做，请再 @ 我说一次。")
)

// answerCutOff answers what the last run took in and did not finish. Feishu
// takes those messages for delivered.
func answerCutOff(ctx context.Context, h *Hub) {
	rows, err := h.store.ListOutbox(ctx, "pending")
	if err != nil {
		feishuLog("没能检查上次没处理完的消息: %v", err)
	}
	for _, row := range rows {
		age := h.startedAt.Sub(row.CreatedAt)
		var route OutboxPayload
		if row.Channel != "feishu" || row.ThreadID != "" || age <= 0 || age > 24*time.Hour || json.Unmarshal([]byte(row.PayloadJSON), &route) != nil || !route.Inbound || route.Text != "" {
			continue
		}
		if route.Text, err = cutOffAnswer(ctx, h, row, route.ChatType != "p2p"); err == nil && route.Text != "" {
			payload, _ := json.Marshal(route)
			_, err = h.store.UpdateOutboxPayload(ctx, row.ID, string(payload))
		}
		if err != nil {
			feishuLog("消息 %s 没处理完，也没能说明: %v", route.ReplyTo, err)
		}
	}
}

// cutOffAnswer is empty while the answer is still on its way.
func cutOffAnswer(ctx context.Context, h *Hub, row domain.OutboxEntry, group bool) (string, error) {
	msg, err := h.store.GetMessageByExternalID(ctx, strings.TrimPrefix(row.IdempotencyKey, "feishu-reply-"))
	if errors.Is(err, sql.ErrNoRows) {
		return say.T(feishuNeverStarted), nil
	}
	if err != nil {
		return "", err
	}
	// Linked before looking for the answer, so one that arrives in between finds the row.
	if err := h.store.LinkOutbox(ctx, row.ID, msg.ChatID, msg.ThreadID); err != nil {
		return "", err
	}
	var answer string
	err = h.store.Reader().QueryRowContext(ctx, `SELECT content FROM messages WHERE thread_id=? AND sender_type='assistant' AND recalled=0
 AND rowid>(SELECT rowid FROM messages WHERE id=?) ORDER BY rowid LIMIT 1`, msg.ThreadID, msg.ID).Scan(&answer)
	if !errors.Is(err, sql.ErrNoRows) {
		return answer, err
	}
	open, err := h.store.OpenDeliveries(ctx)
	if err != nil || slices.ContainsFunc(open, func(d store.Delivery) bool { return d.Item.ThreadID == msg.ThreadID }) {
		return "", err
	}
	var handedOver bool
	if err := h.store.Reader().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM instructions WHERE json_extract(item,'$.input_message_id')=?)`, msg.ID).Scan(&handedOver); err != nil {
		return "", err
	}
	if !handedOver {
		return say.T(feishuNeverStarted), nil
	}
	if group {
		return say.T(feishuGroupResultUnknown), nil
	}
	return say.T(feishuResultUnknown), nil
}
