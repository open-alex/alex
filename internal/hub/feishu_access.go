package hub

import (
	"context"
	"errors"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/say"
)

// refuseFeishu is the gate for every private message, whichever way it came in. It
// returns why the bot stays silent, or "" to go on.
func refuseFeishu(ctx context.Context, h *Hub, cfg domain.FeishuConfig, ev FeishuInboundEvent) string {
	if ev.ChatType == "p2p" {
		if feishu.FromOwner(cfg, ev.SenderID) {
			noteOwnerHeard(ctx, h, cfg, ev)
			return ""
		}
		if feishu.KnowsOwner(cfg) {
			feishu.Log("没有回答一条私聊，发送人 %s 不是填写的本人账号", ev.SenderID)
		} else {
			feishu.Log("没有回答一条私聊，因为没填本人的飞书账号。请到网页「渠道」页填写。")
		}
		noteRefusedDM(ctx, h, cfg, ev)
		return "private message not from the owner"
	}
	return "not a private message" // see hearGroup
}

// noteOwnerHeard remembers that the number filled in really is the owner's.
// Every other private message is a stranger's from then on.
func noteOwnerHeard(ctx context.Context, h *Hub, cfg domain.FeishuConfig, ev FeishuInboundEvent) {
	if ev.bot != nil || cfg.OwnerOpenID == "" {
		return
	}
	h.feishuMgr.mu.Lock()
	h.feishuMgr.refusedDM = nil
	h.feishuMgr.mu.Unlock()
	now := feishu.Via(cfg) + " " + cfg.OwnerOpenID
	if heard, _ := h.store.GetSystemState(ctx, feishu.OwnerHeardKey); heard != now {
		if err := h.store.SetSystemState(ctx, feishu.OwnerHeardKey, now); err != nil {
			feishu.Log("没记下本人的账号已经对上: %v", err)
		}
	}
}

func noteRefusedDM(ctx context.Context, h *Hub, cfg domain.FeishuConfig, ev FeishuInboundEvent) {
	if heard, _ := h.store.GetSystemState(ctx, feishu.OwnerHeardKey); ev.SenderID == "" || heard == feishu.Via(cfg)+" "+cfg.OwnerOpenID {
		return
	}
	h.feishuMgr.mu.Lock()
	h.feishuMgr.refusedDM = &feishu.RefusedDM{SenderID: ev.SenderID, Text: ev.preview(), At: h.now(), Via: feishu.Via(cfg)}
	h.feishuMgr.mu.Unlock()
}

// refusedFeishuDM is for the owner alone. It must not get into FeishuStatus,
// which every open page hears.
func refusedFeishuDM(h *Hub, cfg domain.FeishuConfig) *feishu.RefusedDM {
	h.feishuMgr.mu.Lock()
	defer h.feishuMgr.mu.Unlock()
	dm := h.feishuMgr.refusedDM
	if dm == nil || dm.Via != feishu.Via(cfg) || feishu.FromOwner(cfg, dm.SenderID) {
		return nil
	}
	return dm
}

// preview is enough of a message to recognize it by.
func (ev FeishuInboundEvent) preview() string {
	if ev.MsgType != "text" && ev.MsgType != "post" {
		return say.T("[不是文字消息]")
	}
	return feishu.TruncatePlain(feishu.MentionPrefixRe.ReplaceAllString(ev.Text, ""), 40)
}

// noteClosedGroup tells the owner about a group once that somebody wants an
// answer in. A reminder that did not get through is sent again next time.
func noteClosedGroup(ctx context.Context, h *Hub, cfg domain.FeishuConfig, chatID string) error {
	feishu.Log("群 %s 没打开，没有回答里面的 @", chatID)
	key := "feishu-closed-group:" + chatID
	if told, _ := h.store.GetSystemState(ctx, key); told != "" {
		return nil
	}
	text := say.T("%s里有人 @ 我。这个群没打开，我没有回答。\n\n要我在这个群里回答，请到网页「渠道」页打开它。同一个群只提醒这一次。", feishuGroupLabel(ctx, h, "", chatID, 0))
	if err := tellPrivately(ctx, h, h.getFeishuClient(ctx), cfg, text, "/channels", key); err != nil {
		if errors.Is(err, errNobodyToTell) {
			return nil
		}
		return err
	}
	return h.store.SetSystemState(ctx, key, "told")
}

func feishuGroupLabel(ctx context.Context, h *Hub, bot, chatID string, maxAge time.Duration) string {
	name := feishuGroupNames(ctx, h, bot, maxAge)[chatID]
	if name == "" {
		known, _ := h.store.GetGroup(ctx, bot, chatID)
		name = known.Name
	}
	if name == "" {
		return say.T("一个群")
	}
	return say.T("群「%s」", feishu.PlainInMD(name))
}

// feishuGroupNames keeps the last answer when Feishu cannot be asked; a group
// the bot has left simply has no name.
func feishuGroupNames(ctx context.Context, h *Hub, bot string, maxAge time.Duration) map[string]string {
	h.feishuMgr.mu.Lock()
	last := h.feishuMgr.groupNames[bot]
	h.feishuMgr.mu.Unlock()
	names := last.Names
	client, ok := h.botClient(ctx, bot).(interface {
		GroupNames(context.Context) (map[string]string, error)
	})
	if !ok || h.now().Sub(last.At) < maxAge {
		return names
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if fetched, err := client.GroupNames(ctx); err == nil {
		names = fetched
	} else {
		feishu.Log("没取到群名: %v", err)
	}
	h.feishuMgr.mu.Lock()
	if h.feishuMgr.groupNames == nil {
		h.feishuMgr.groupNames = map[string]feishu.GroupNames{}
	}
	h.feishuMgr.groupNames[bot] = feishu.GroupNames{Names: names, At: h.now()}
	h.feishuMgr.mu.Unlock()
	return names
}
