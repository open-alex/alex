package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/larksuite/oapi-sdk-go/v3/ws"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

// botConnection is the bot of one profile. A name or app ID in an incoming
// message never selects a connection.
type botConnection struct {
	profile string
	cfg     domain.FeishuConfig
	client  FeishuClient
	scope   string
	// Everything below is guarded by feishuMgr.mu.
	cancel  context.CancelFunc
	state   string
	problem string
}

const (
	botConnecting = "connecting"
	botConnected  = "connected"
	botFailed     = "failed"
)

func (b *botConnection) key(id string) string {
	if b == nil {
		return id
	}
	return "bot:" + b.scope + ":" + id
}
func (b *botConnection) scopeID() string {
	if b == nil {
		return ""
	}
	return b.scope
}

// persona names how the bot talks today, which the owner can change while it is
// connected.
func (b *botConnection) persona(ctx context.Context, h *Hub) (string, error) {
	p, err := h.store.GetProfile(ctx, b.profile)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !p.Enabled {
		err = say.Errorf("这个机器人的 profile 停用了或不在了，请到网页核对后再发一次")
	}
	return string(p.PersonaID), err
}

// botConfig has no group in it: a profile does not answer in groups yet.
func botConfig(p domain.Profile) domain.FeishuConfig {
	return domain.FeishuConfig{Enabled: true, Mode: "ws", Brand: p.Bot.Brand, AppID: p.Bot.AppID, OwnerOpenID: p.Bot.Owner}
}

func (h *Hub) botClient(ctx context.Context, key string) FeishuClient {
	if key == "" {
		return h.getFeishuClient(ctx)
	}
	h.feishuMgr.mu.Lock()
	defer h.feishuMgr.mu.Unlock()
	if b := h.feishuMgr.bots[key]; b != nil {
		return b.client
	}
	return nil
}

// openBots connects the bots of the profiles for as long as ctx, the connection
// of the main one, lives.
func openBots(ctx context.Context, h *Hub) {
	h.feishuMgr.mu.Lock()
	h.feishuMgr.bots, h.feishuMgr.syncBots = nil, func() { syncBots(ctx, h) }
	h.feishuMgr.mu.Unlock()
	logOldBots(ctx, h)
	profilesChanged(h)
}

// profilesChanged brings the bots in line, if the main one is connected at all.
func profilesChanged(h *Hub) {
	h.feishuMgr.mu.Lock()
	again := h.feishuMgr.syncBots
	h.feishuMgr.mu.Unlock()
	if again != nil {
		again()
	}
}

// syncBots makes the connections match the profiles: what is new or had failed
// is connected, what was switched off or deleted is let go.
func syncBots(ctx context.Context, h *Hub) {
	h.feishuMgr.botSync.Lock()
	defer h.feishuMgr.botSync.Unlock()
	list, err := h.store.ListProfiles(ctx)
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		feishuLog("没读到 profile，机器人的连接没有更新: %v", err)
		return
	}
	primary := h.GetFeishuConfig(ctx)
	secrets, want := map[string]string{}, map[string]*botConnection{}
	for _, p := range list {
		if !p.Enabled || p.Bot.AppID == "" {
			continue
		}
		cfg := botConfig(p)
		cfg.DefaultTier = primary.DefaultTier
		b := &botConnection{profile: p.ID, cfg: cfg, scope: feishuOwnerBinding(cfg), state: botConnecting}
		want[b.scope] = b
		if secrets[b.scope], _, err = h.vault.GetSecret(ctx, p.Bot.Secret); err != nil {
			b.state, b.problem = botFailed, say.T("这个机器人的密钥打不开，请重新扫码")
			continue
		}
		b.client = NewOpenLarkFeishuClientWithBaseURL(cfg.Brand, cfg.AppID, secrets[b.scope], feishuStandIn(h, primary))
	}
	h.feishuMgr.mu.Lock()
	defer h.feishuMgr.mu.Unlock()
	if ctx.Err() != nil {
		return
	}
	for scope, b := range h.feishuMgr.bots {
		if want[scope] == nil || b.state == botFailed {
			if b.cancel != nil {
				b.cancel()
			}
			delete(h.feishuMgr.bots, scope)
		}
	}
	if h.feishuMgr.bots == nil {
		h.feishuMgr.bots = map[string]*botConnection{}
	}
	for scope, b := range want {
		if h.feishuMgr.bots[scope] != nil {
			continue
		}
		h.feishuMgr.bots[scope] = b
		if client, ok := b.client.(*OpenLarkFeishuClient); ok {
			own, cancel := context.WithCancel(ctx)
			b.cancel = cancel
			go h.runBotWS(own, b.cfg, secrets[scope], client, b)
		}
	}
}

// feishuStandIn is where a stand-in for Feishu answers: the one a test sets, or
// the address the main bot is on in place of Feishu.
func feishuStandIn(h *Hub, primary domain.FeishuConfig) string {
	h.feishuMgr.mu.Lock()
	defer h.feishuMgr.mu.Unlock()
	if h.feishuMgr.openBaseURL == "" && primary.Mode == "http" {
		return primary.BaseURL
	}
	return h.feishuMgr.openBaseURL
}

// watch keeps what the page shows about the connection true while the SDK
// connects, loses it and tries again on its own.
func (b *botConnection) watch(h *Hub) []ws.ClientOption {
	up := func() { b.now(h, botConnected, "") }
	return []ws.ClientOption{
		ws.WithOnReady(up),
		ws.WithOnReconnected(up),
		ws.WithOnReconnecting(func() { b.now(h, botConnecting, "") }),
		ws.WithOnError(func(err error) { b.now(h, botConnecting, err.Error()) }),
	}
}

func (b *botConnection) now(h *Hub, state, problem string) {
	h.feishuMgr.mu.Lock()
	b.state, b.problem = state, problem
	h.feishuMgr.mu.Unlock()
	h.bus.Publish("profile.updated", map[string]any{"profile_id": b.profile})
}

// pollProfileBot asks Feishu once whether the owner has finished his scan. The
// session of another profile, or of the main bot, is none of its business.
func pollProfileBot(ctx context.Context, h *Hub, id, session string) (FeishuRegistrationPollView, error) {
	h.feishuMgr.mu.Lock()
	s := h.feishuMgr.regSessions[session]
	h.feishuMgr.mu.Unlock()
	if s == nil || s.profile != id {
		return FeishuRegistrationPollView{Status: "expired"}, nil
	}
	return h.PollFeishuRegistration(ctx, session)
}

// takeProfileBot hands the application the owner just made to his profile. A
// bot he had before is replaced.
func takeProfileBot(ctx context.Context, h *Hub, id string, bot domain.ProfileBot, secret string) error {
	if bot.Owner == "" {
		return say.Errorf("飞书没说是谁扫的码，请重新扫一次")
	}
	if h.GetFeishuConfig(ctx).AppID == bot.AppID {
		return say.Errorf("这个机器人是「渠道」页连着的那一个，请扫码新建一个")
	}
	before, err := h.store.GetProfile(ctx, id)
	if err != nil {
		return err
	}
	old, err := oldBots(ctx, h)
	if err != nil {
		return err
	}
	bot.Secret = feishuAppSecretVaultKey + ":" + id + ":" + bot.AppID
	if err := h.vault.SetSecret(ctx, bot.Secret, "channel:feishu", secret); err != nil {
		return err
	}
	if err := h.store.SetProfileBot(ctx, id, bot); err != nil {
		return errors.Join(err, h.vault.DeleteSecret(ctx, bot.Secret))
	}
	replaceOldBot(ctx, h, old, bot.AppID, before.Name)
	profilesChanged(h)
	h.bus.Publish("profile.updated", map[string]any{"profile_id": id})
	return dropBotReplies(ctx, h, before)
}

// dropBotReplies gives up on answers nobody is left to send.
func dropBotReplies(ctx context.Context, h *Hub, p domain.Profile) error {
	scope := feishuOwnerBinding(botConfig(p))
	waiting, err := h.store.ListOutbox(ctx, "pending")
	if err != nil || scope == "" {
		return err
	}
	for _, row := range waiting {
		var reply OutboxPayload
		if json.Unmarshal([]byte(row.PayloadJSON), &reply) == nil && reply.BotScope == scope {
			if _, err = h.store.UpdateOutboxStatus(ctx, row.ID, "failed", row.RetryCount); err != nil {
				return err
			}
		}
	}
	return nil
}

func (h *Hub) checkBot(scope string, b *botConnection) bool {
	h.feishuMgr.mu.Lock()
	defer h.feishuMgr.mu.Unlock()
	return b != nil && scope != "" && h.feishuMgr.bots[scope] == b
}
func (h *Hub) botOwnsThread(ctx context.Context, b *botConnection, tid domain.ThreadID) bool {
	var total, matched int
	e := h.store.Reader().QueryRowContext(ctx, `SELECT count(*),coalesce(sum(CASE WHEN coalesce(json_extract(payload_json,'$.bot_scope'),'')=? THEN 1 ELSE 0 END),0)
 FROM outbox WHERE thread_id=? AND channel='feishu'`, b.scopeID(), tid).Scan(&total, &matched)
	return e == nil && total == matched && (total > 0 || b == nil)
}
