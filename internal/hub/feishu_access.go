package hub

import (
	"context"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

// feishuKnowsOwner is false until the owner's account is filled in. The HTTP
// sandbox has no real senders, so it goes without one.
func feishuKnowsOwner(cfg domain.FeishuConfig) bool {
	return cfg.OwnerOpenID != "" || cfg.Mode == "http"
}

func feishuFromOwner(cfg domain.FeishuConfig, sender string) bool {
	return feishuKnowsOwner(cfg) && (cfg.OwnerOpenID == "" || sender == cfg.OwnerOpenID)
}

func feishuLog(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "alex feishu: "+format+"\n", args...)
}

// refuseFeishu is the gate for every message, whichever way it came in. It
// returns why the bot stays silent, or "" to go on.
func refuseFeishu(ctx context.Context, h *Hub, cfg domain.FeishuConfig, ev FeishuInboundEvent) string {
	if ev.ChatType == "p2p" {
		if feishuFromOwner(cfg, ev.SenderID) {
			noteOwnerHeard(ctx, h, cfg, ev)
			return ""
		}
		if feishuKnowsOwner(cfg) {
			feishuLog("没有回答一条私聊，发送人 %s 不是填写的本人账号", ev.SenderID)
		} else {
			feishuLog("没有回答一条私聊，因为没填本人的飞书账号。请到网页「渠道」页填写。")
		}
		noteRefusedDM(ctx, h, cfg, ev)
		return "private message not from the owner"
	}
	// Topic groups, and any chat type Feishu adds later, follow the group rule.
	if !ev.IsMention {
		return "group message without a mention"
	}
	if ev.ChatID != "" && slices.Contains(cfg.AllowedChatIDs, ev.ChatID) {
		return ""
	}
	if ev.ChatID != "" {
		if err := noteClosedGroup(ctx, h, cfg, ev.ChatID, !ev.mentionGuessed); err != nil {
			feishuLog("群 %s 有人 @ 机器人，没能提醒本人: %v", ev.ChatID, err)
		}
	}
	return "group outside Feishu allowlist"
}

// FeishuRefusedDM lets the owner recognize their own message on the channel
// page and claim the account it came from, instead of hunting for an open_id.
type FeishuRefusedDM struct {
	SenderID string    `json:"sender_id"`
	Text     string    `json:"text"`
	At       time.Time `json:"at"`
	via      string
}

// feishuVia names the app behind the settings. It numbers accounts its own way,
// and lark-cli brings an app of its own.
func feishuVia(cfg domain.FeishuConfig) string { return cfg.Mode + " " + cfg.AppID }

const feishuOwnerHeardKey = "feishu_owner_heard"

// noteOwnerHeard remembers that the number filled in really is the owner's.
// Every other private message is a stranger's from then on.
func noteOwnerHeard(ctx context.Context, h *Hub, cfg domain.FeishuConfig, ev FeishuInboundEvent) {
	if ev.bot != nil || cfg.OwnerOpenID == "" {
		return
	}
	h.feishuMgr.mu.Lock()
	h.feishuMgr.refusedDM = nil
	h.feishuMgr.mu.Unlock()
	now := feishuVia(cfg) + " " + cfg.OwnerOpenID
	if heard, _ := h.store.GetSystemState(ctx, feishuOwnerHeardKey); heard != now {
		if err := h.store.SetSystemState(ctx, feishuOwnerHeardKey, now); err != nil {
			feishuLog("没记下本人的账号已经对上: %v", err)
		}
	}
}

func noteRefusedDM(ctx context.Context, h *Hub, cfg domain.FeishuConfig, ev FeishuInboundEvent) {
	if heard, _ := h.store.GetSystemState(ctx, feishuOwnerHeardKey); ev.SenderID == "" || heard == feishuVia(cfg)+" "+cfg.OwnerOpenID {
		return
	}
	h.feishuMgr.mu.Lock()
	h.feishuMgr.refusedDM = &FeishuRefusedDM{SenderID: ev.SenderID, Text: ev.preview(), At: h.now(), via: feishuVia(cfg)}
	h.feishuMgr.mu.Unlock()
}

// refusedFeishuDM is for the owner alone. It must not get into FeishuStatus,
// which every open page hears.
func refusedFeishuDM(h *Hub, cfg domain.FeishuConfig) *FeishuRefusedDM {
	h.feishuMgr.mu.Lock()
	defer h.feishuMgr.mu.Unlock()
	dm := h.feishuMgr.refusedDM
	if dm == nil || dm.via != feishuVia(cfg) || feishuFromOwner(cfg, dm.SenderID) {
		return nil
	}
	return dm
}

// preview is enough of a message to recognize it by.
func (ev FeishuInboundEvent) preview() string {
	if ev.MsgType != "text" && ev.MsgType != "post" {
		return say.T("[不是文字消息]")
	}
	return feishuTruncatePlain(feishuMentionPrefixRe.ReplaceAllString(ev.Text, ""), 40)
}

// noteClosedGroup keeps the group for the channel page and tells the owner
// about it once. A reminder that did not get through is sent again next time.
func noteClosedGroup(ctx context.Context, h *Hub, cfg domain.FeishuConfig, chatID string, remind bool) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	feishuLog("群 %s 没打开，没有回答里面的 @", chatID)
	ag, per, err := h.resolveAgentAndPersona(ctx, "", "")
	if err != nil {
		return err
	}
	scope := domain.ExternalTrustDomain(chatID)
	chat, err := h.store.UpsertChat(ctx, domain.Chat{Channel: "feishu", ExternalChatID: scope, AgentID: ag.ID, PersonaID: per.ID})
	if err != nil {
		return err
	}
	if err := h.store.SetChatTrustDomain(ctx, chat.ID, scope, nil); err != nil {
		return err
	}
	key := "feishu-closed-group:" + chatID
	client, ok := h.getFeishuClient(ctx).(FeishuRichClient)
	if told, _ := h.store.GetSystemState(ctx, key); !remind || told != "" || !ok || cfg.OwnerOpenID == "" {
		return nil
	}
	in := FeishuReplyCardInput{ChatType: "p2p", Markdown: say.T("%s里有人 @ 我。这个群没打开，我没有回答。\n\n要我在这个群里回答，请到网页「渠道」页打开它。同一个群只提醒这一次。", feishuGroupLabel(ctx, h, chatID, 0))}
	link := FeishuCardLinkOptions{WebBaseURL: h.getPublicHubURL(), Brand: cfg.Brand, LinkOpenMode: feishuLinkOpenSidebarSemi}
	if link.WebBaseURL != "" {
		in.WebURL = link.WebBaseURL + "/channels"
	}
	if _, err := client.SendInteractiveCard(ctx, FeishuReplyTarget{ChatID: "open_id:" + cfg.OwnerOpenID, ChatType: "p2p"}, BuildFeishuReplyCards(in, link)[0], key); err != nil {
		return err
	}
	return h.store.SetSystemState(ctx, key, "told")
}

type feishuGroup struct {
	ChatID string `json:"chat_id"`
	Name   string `json:"name,omitempty"`
	Open   bool   `json:"open"`
}

// feishuGroups lists what the owner can switch: every group that mentioned the
// bot, plus any that were written into the settings by hand.
func feishuGroups(ctx context.Context, h *Hub) ([]feishuGroup, error) {
	ids, err := h.store.ListFeishuGroups(ctx)
	if err != nil {
		return nil, err
	}
	open := h.GetFeishuConfig(ctx).AllowedChatIDs
	for _, id := range open {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	groups := make([]feishuGroup, 0, len(ids))
	if len(ids) == 0 {
		return groups, nil
	}
	names := feishuGroupNames(ctx, h, time.Minute)
	for _, id := range ids {
		groups = append(groups, feishuGroup{ChatID: id, Name: names[id], Open: slices.Contains(open, id)})
	}
	return groups, nil
}

func feishuGroupLabel(ctx context.Context, h *Hub, chatID string, maxAge time.Duration) string {
	name := feishuGroupNames(ctx, h, maxAge)[chatID]
	if name == "" {
		return say.T("一个群")
	}
	return say.T("群「%s」", feishuPlainInMD(name))
}

// feishuPlainInMD keeps words written by other people from styling a card or
// putting links in it.
func feishuPlainInMD(s string) string {
	return feishuEscapeInlineMD(stripFeishuInlineMarkdown(feishuTruncatePlain(s, 40)))
}

// feishuGroupNames keeps the last answer when Feishu cannot be asked; a group
// the bot has left simply has no name.
func feishuGroupNames(ctx context.Context, h *Hub, maxAge time.Duration) map[string]string {
	h.feishuMgr.mu.Lock()
	names, at := h.feishuMgr.groupNames, h.feishuMgr.groupNamesAt
	h.feishuMgr.mu.Unlock()
	client, ok := h.getFeishuClient(ctx).(interface {
		GroupNames(context.Context) (map[string]string, error)
	})
	if !ok || h.now().Sub(at) < maxAge {
		return names
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if fetched, err := client.GroupNames(ctx); err == nil {
		names = fetched
	} else {
		feishuLog("没取到群名: %v", err)
	}
	h.feishuMgr.mu.Lock()
	h.feishuMgr.groupNames, h.feishuMgr.groupNamesAt = names, h.now()
	h.feishuMgr.mu.Unlock()
	return names
}
