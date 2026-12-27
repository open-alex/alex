package hub

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

// A reaction is a receipt for one particular message. It never supplies a
// decision for a gate and it never starts a new conversation.
const okReaction = "alex-reaction-ok"

type reactedTo struct {
	route    OutboxPayload
	thread   domain.ThreadID
	answer   domain.MessageID
	approval bool
}

// Feishu supplies no chat ID in a reaction event. Trust only our own recorded
// delivery to this bot's private conversation with the current owner.
func reactionSource(ctx context.Context, h *Hub, bot *botConnection, card string) (a reactedTo, err error) {
	var raw string
	err = h.store.Reader().QueryRowContext(ctx, `SELECT o.payload_json,coalesce(a.thread_id,o.thread_id),a.id IS NOT NULL
        FROM outbox o LEFT JOIN approvals a ON o.idempotency_key GLOB 'notice-*' AND a.id=substr(o.idempotency_key,8)
        WHERE o.channel='feishu' AND o.status='sent' AND json_valid(o.payload_json) AND (
        o.idempotency_key GLOB 'feishu-reply-*' AND (json_extract(o.payload_json,'$.shown.message')=?1 OR json_extract(o.payload_json,'$.shown.answer')=?1)
        OR a.id IS NOT NULL AND json_extract(o.payload_json,'$.message_id')=?1) ORDER BY o.rowid DESC LIMIT 1`, card).Scan(&raw, &a.thread, &a.approval)
	if err != nil {
		return a, err
	}
	if a.approval {
		var notice noticeState
		if json.Unmarshal([]byte(raw), &notice) != nil || notice.ApprovalRoute == nil {
			return a, sql.ErrNoRows
		}
		a.route = *notice.ApprovalRoute
	} else if json.Unmarshal([]byte(raw), &a.route) != nil {
		return a, sql.ErrNoRows
	}
	p := a.route
	if p.ChatType != "p2p" || p.BotScope != bot.scopeID() || p.OwnerScope == "" || p.OwnerScope != feishuOwnerBinding(h.GetFeishuConfig(ctx)) || p.Recalled != "" || p.ChatID == "" {
		return a, sql.ErrNoRows
	}
	th, err := h.store.GetThread(ctx, a.thread)
	if err != nil || !h.localProfileAllowed(ctx, th) {
		return a, cmp.Or(err, sql.ErrNoRows)
	}
	if !a.approval {
		d, _, err := h.store.TurnFor(ctx, takenOverAs(ctx, h, p.Shown.Turn))
		if err != nil || d.Item.Status != "done" || d.Item.ThreadID != a.thread || d.Item.ReplyID == "" || d.Item.Others {
			return a, cmp.Or(err, sql.ErrNoRows)
		}
		a.answer = d.Item.ReplyID
	}
	return a, nil
}

func hearOK(ctx context.Context, h *Hub, bot *botConnection, cfg domain.FeishuConfig, event *larkim.P2MessageReactionCreatedV1) error {
	if event == nil || event.EventV2Base == nil || event.EventV2Base.Header == nil || event.EventV2Base.Header.AppID == "" || event.EventV2Base.Header.AppID != cfg.AppID || event.Event == nil {
		return nil
	}
	e := event.Event
	if e.UserId == nil || e.ReactionType == nil || derefStrPtr(e.OperatorType) != "user" || derefStrPtr(e.ReactionType.EmojiType) != "OK" {
		return nil
	}
	main, err := readFeishuConfig(ctx, h)
	if err != nil {
		return err
	}
	current := bot.settings(main)
	id, who, when := derefStrPtr(e.MessageId), derefStrPtr(e.UserId.OpenId), cmp.Or(derefStrPtr(e.ActionTime), event.EventV2Base.Header.EventID)
	if id == "" || when == "" || who == "" || current.AppID != cfg.AppID || who != current.OwnerOpenID || feishuOwnerBinding(current) == "" {
		return nil
	}
	a, err := reactionSource(ctx, h, bot, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	// Different deliveries of the same event share one persisted inbox row.
	key := "ok-" + domain.ComputeHash(cfg.AppID, who, id, when)
	_, _, err = hearFeishu(ctx, h, FeishuInboundEvent{bot: bot, ownerBinding: feishuOwnerBinding(current), MessageID: key,
		ChatID: a.route.ChatID, ChatType: "p2p", ThreadID: a.route.FeishuThreadID, ParentID: id, SenderID: who, MsgType: okReaction})
	return err
}

func acknowledgeOK(ctx context.Context, h *Hub, ev FeishuInboundEvent, reply *feishuReply) (SendResult, error) {
	a, err := reactionSource(ctx, h, ev.bot, ev.ParentID)
	if err != nil || reply.route.OwnerScope == "" || reply.route.OwnerScope != a.route.OwnerScope || ev.ChatID != a.route.ChatID || ev.ownerBinding == "" {
		return SendResult{RouteAction: "dropped"}, nil
	}
	if a.approval {
		return SendResult{ThreadID: a.thread, RouteAction: "status_reply", StatusText: say.T("OK 只表示收到。要批准这次操作，请点审批卡上的「批准」。")}, nil
	}
	quoted := quoteForModel(ctx, h, a.answer)
	if quoted == "" {
		return SendResult{RouteAction: "dropped"}, nil
	}
	notice := say.T("你在这条回复上点了 OK。")
	return h.Send(ctx, SendRequest{ThreadID: a.thread, Channel: "feishu", ExternalChatID: "main",
		ExternalMsgID: ev.bot.key(ev.MessageID), by: fromFeishu(reply.route.OwnerScope), ownerBinding: reply.route.OwnerScope,
		feishuRoute: &reply.route, PermissionMode: domain.PermPlan, placed: true, controlNotice: notice, Prompt: notice,
		modelPrompt: "本人在这条回复上点了 OK。这是收到回复的回执，不是批准、验收或新的执行指令。简短确认，不要执行操作。" + quoted})
}
