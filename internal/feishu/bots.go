package feishu

import (
	"errors"

	"github.com/larksuite/oapi-sdk-go/v3/ws"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

const (
	BotConnecting = "connecting"
	BotConnected  = "connected"
	BotFailed     = "failed"
)

func BotKey(bot, id string) string {
	if bot == "" {
		return id
	}
	return "bot:" + bot + ":" + id
}

var (
	ErrBotOff = say.Errorf("机器人已停用，没有发出。")
	ErrNoKey  = say.Errorf("恢复密钥 recovery.key 不在，机器人的密钥打不开。放回原处，再启动 Alex")
)

// BotConfig has no group in it: which of them the owner closed is in the store.
func BotConfig(p domain.Profile) domain.FeishuConfig {
	return domain.FeishuConfig{Enabled: true, Mode: "ws", Brand: p.Bot.Brand, AppID: p.Bot.AppID, OwnerOpenID: p.Bot.Owner}
}

// WhyNotConnected puts what Feishu or the network answered into words the owner
// can act on.
func WhyNotConnected(err error) string {
	if refused := (*ws.ClientError)(nil); errors.As(err, &refused) {
		return say.T("飞书不让它连，多半是应用停用了、密钥换过，或者别的电脑上的 Alex 也连着它。到飞书开发者后台看看，或者换一个机器人")
	}
	return say.T("网络不通，或者飞书没有回应。会自己再试")
}
