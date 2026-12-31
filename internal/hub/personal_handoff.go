package hub

import (
	"context"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// A handoff is always initiated and confirmed on the owner's page. The bot
// receives just the checked summary; neither the source nor its thread is
// passed to the bot's model. An unconfirmed attempt is never replayed.
func handoffPersonal(ctx context.Context, h *Hub, s store.PersonalSource, q archiveRequest) error {
	if q.Action != "cancel" && (!s.Agent || s.Gap || !s.Enabled || s.Problem != "" || s.Partial != "" || s.Resuming) {
		return store.ErrPersonalChanged
	}
	rows, e := h.vault.PersonalSearch(ctx, s, q.Query, false, h.now())
	if e != nil {
		return e
	}
	for _, r := range rows {
		if r.Key != q.Key {
			continue
		}
		if q.Action != "cancel" && r.RuleID != "" {
			rule, ok := s.RuleByID(r.RuleID)
			if !ok || !rule.Active(h.now().UnixMilli()) {
				return store.ErrPersonalChanged
			}
		}
		if q.Action == "stage" {
			if r.Task != "draft" || r.Draft == "" || strings.TrimSpace(q.Summary) == "" || len(q.Summary) > 2000 {
				return store.ErrPersonalChanged
			}
			target, e := personalHandoffTarget(ctx, h, q.Connection, q.Chat)
			if e != nil {
				return e
			}
			voice, e := h.store.GetSystemState(ctx, "group-voice:"+target.Chat)
			if e != nil {
				return e
			}
			r.Transfer = store.PersonalTransfer{VoiceEpoch: voice, ID: domain.NewID("transfer"), Epoch: s.Epoch, Connection: target.Connection, Chat: target.Chat, By: target.By, Room: target.Name, Summary: strings.TrimSpace(q.Summary), Until: h.now().Add(5 * time.Minute).UnixMilli()}
			return h.vault.PersonalTask(ctx, s, r, "draft", "staged")
		}
		t := r.Transfer
		if r.Task != "staged" || q.Transfer == "" || t.ID != q.Transfer {
			return store.ErrPersonalChanged
		}
		if q.Action == "cancel" {
			r.Transfer = store.PersonalTransfer{}
			return h.vault.PersonalTask(ctx, s, r, "staged", "draft")
		}
		if q.Action != "confirm" || s.Epoch != t.Epoch || h.now().UnixMilli() >= t.Until {
			return store.ErrPersonalChanged
		}
		target, e := personalHandoffTarget(ctx, h, t.Connection, t.Chat)
		if e != nil || target.By != t.By || target.Name != t.Room {
			return store.ErrPersonalChanged
		}
		at := feishu.GroupPlace{Bot: target.bot, Chat: t.Chat}
		known, e := ownPlaces(ctx, h, "")
		if e != nil {
			return e
		}
		verdict := clearForGroup(ctx, h, decide.Draft{Room: at.Room(), Text: t.Summary}, "", known, func(context.Context, string) (string, error) { return "", feishu.ErrNotCleared })
		if verdict.Cleared.In(at.Room()) != t.Summary {
			return say.Errorf("群消息检查未通过，请取消并重新拟稿")
		}
		h.groups.his.Lock()
		defer h.groups.his.Unlock()
		target, e = personalHandoffTarget(ctx, h, t.Connection, t.Chat)
		if e != nil || target.By != t.By || target.Name != t.Room || h.now().UnixMilli() >= t.Until {
			return store.ErrPersonalChanged
		}
		voice, e := h.store.GetSystemState(ctx, "group-voice:"+target.Chat)
		if e != nil || voice != t.VoiceEpoch {
			return store.ErrPersonalChanged
		}
		client, ok := h.botClient(ctx, target.bot).(*feishu.OpenLarkClient)
		if !ok || client == nil {
			return say.Errorf("指定机器人未连接")
		}
		// Consume before sending. A crash from here on leaves an explicit unknown
		// result. No worker is allowed to automatically resubmit this transfer.
		if e = h.vault.PersonalTask(ctx, s, r, "staged", "unknown"); e != nil {
			return e
		}
		post, e := postAsBot(ctx, h, client, at, verdict.Cleared, "", t.ID, t.Connection)
		if e != nil || post == "" {
			return say.Errorf("结果未知，请在原群核对，不要重复发送")
		}
		r.Transfer.Receipt = string(post)
		if e = h.vault.PersonalTask(context.WithoutCancel(ctx), s, r, "unknown", "sent"); e != nil {
			return say.Errorf("回执未能保存，请核对原群，不要重复发送")
		}
		return nil
	}
	return store.ErrPersonalChanged
}
func personalHandoffTarget(ctx context.Context, h *Hub, connection, chat string) (groupView, error) {
	groups, e := listGroups(ctx, h)
	if e != nil {
		return groupView{}, e
	}
	for _, g := range groups {
		if g.Chat == chat && g.Connection == connection && g.Open && !g.Off && g.Voice == "only" {
			return g, nil
		}
	}
	return groupView{}, say.Errorf("请先在目标群指定唯一发言机器人")
}
