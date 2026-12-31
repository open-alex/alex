package hub

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/say"
)

// Equal adapter-local IDs are not evidence that two conversations coincide.
func sharedMessage(ev FeishuInboundEvent) string {
	if ev.tenant == "" || !feishu.IsValidMessageID(ev.MessageID) || !strings.HasPrefix(ev.ChatID, "oc_") {
		return ""
	}
	return domain.ComputeHash(ev.tenant, ev.ChatID, ev.MessageID)
}

// A voice is a bot connection, never a profile name or the owner of the bot.
// An absent preference keeps the group's admission policy. Losing a pinned
// connection does not give another one the floor.
func botVoice(bot string, main domain.FeishuConfig) string {
	if bot != "" {
		return "bot:" + bot
	}
	return "main:" + domain.ComputeHash(main.Mode, main.Brand, main.AppID, main.OwnerOpenID, main.BaseURL)
}

func groupVoice(ctx context.Context, h *Hub, chat string) (string, error) {
	voice, err := h.store.GetSystemState(ctx, "group-voice:"+chat)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	choice, _, _ := strings.Cut(voice, "|")
	return choice, err
}

func maySpeak(ctx context.Context, h *Hub, bot, chat string) bool {
	voice, err := groupVoice(ctx, h, chat)
	return err == nil && (voice == "" || voice == botVoice(bot, h.GetFeishuConfig(ctx)))
}

type voiceChoice struct {
	Chat       string `json:"chat_id"`
	Profile    string `json:"profile_id"`
	Mode       string `json:"mode"`
	Connection string `json:"connection"`
}

func chooseVoice(ctx context.Context, h *Hub, q voiceChoice) error {
	h.groups.his.Lock()
	defer h.groups.his.Unlock()
	groups, err := listGroups(ctx, h)
	if err != nil {
		return err
	}
	for _, g := range groups {
		if g.Chat != q.Chat || g.Profile != q.Profile || q.Chat == "" || g.Connection != q.Connection {
			continue
		}
		voice := ""
		switch q.Mode {
		case "auto":
		case "silent":
			voice = "silent"
		case "only":
			if g.Off || !g.Open {
				return say.Errorf("请先启用这个群里的机器人")
			}
			voice = g.Connection
		default:
			return say.Errorf("未知的发言方式")
		}
		h.groups.voice.Lock()
		defer h.groups.voice.Unlock()
		if err = h.store.SetSystemState(ctx, "group-voice:"+q.Chat, voice+"|"+domain.NewID("voice")); err != nil {
			return err
		}
		for _, other := range groups {
			if other.Chat == q.Chat && voice != "" && other.Connection != voice {
				if err := silenceGroup(ctx, h, other.bot, other.Chat); err != nil {
					return err
				}
			}
		}
		h.bus.Publish("group.updated", map[string]any{"chat_id": q.Chat})
		return nil
	}
	return sql.ErrNoRows
}

// Serialize the last identity check and submission against a voice change.
// A queued answer cannot be moved to another application by editing settings.
func postAsBot(ctx context.Context, h *Hub, client feishu.Client, at feishu.GroupPlace, words decide.Cleared, whom, key, expected string) (feishu.GroupPost, error) {
	h.groups.voice.RLock()
	defer h.groups.voice.RUnlock()
	if !maySpeak(ctx, h, at.Bot, at.Chat) || expected != "" && expected != botVoice(at.Bot, h.GetFeishuConfig(ctx)) {
		return "", say.Errorf("群发言身份已变更，未发送")
	}
	return feishu.PostToGroup(ctx, client, at, words, whom, key)
}
