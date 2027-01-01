package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/larksuite/oapi-sdk-go/v3/ws"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/say"
)

// botConnection is the bot of one profile. A name or app ID in an incoming
// message never selects a connection.
type botConnection struct {
	profile string
	cfg     domain.FeishuConfig
	client  feishu.Client
	scope   string
	// Everything below is guarded by feishuMgr.mu.
	cancel  context.CancelFunc
	state   string
	problem string
}

func (b *botConnection) key(id string) string {
	return feishu.BotKey(b.scopeID(), id)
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
	if errors.Is(err, sql.ErrNoRows) || err == nil && (!p.Enabled || feishuOwnerBinding(feishu.BotConfig(p)) != b.scope) {
		err = feishu.ErrBotOff
	}
	return string(p.PersonaID), err
}

// botLine is how the client of a profile's bot reaches Feishu. It asks the
// profile every time, so whoever still holds the client of a bot that was
// switched off, deleted or replaced sends nothing more. Taking something back,
// like the mark on a message, still gets through.
type botLine struct {
	h   *Hub
	bot *botConnection
}

func (l botLine) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method != http.MethodDelete {
		if _, err := l.bot.persona(r.Context(), l.h); err != nil {
			if r.Body != nil {
				_ = r.Body.Close()
			}
			return nil, err
		}
	}
	return http.DefaultTransport.RoundTrip(r)
}

// settings are what holds for a message to this bot, or to the main one. What the
// owner sets for that one holds for all of his bots.
func (b *botConnection) settings(main domain.FeishuConfig) domain.FeishuConfig {
	if b == nil {
		return main
	}
	cfg := b.cfg
	cfg.DefaultTier, cfg.ShowProcess = main.DefaultTier, main.ShowProcess
	return cfg
}

func (h *Hub) botClient(ctx context.Context, key string) feishu.Client {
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
	if ctx.Err() != nil { // another start or a stop came first
		h.feishuMgr.mu.Unlock()
		return
	}
	h.feishuMgr.bots, h.feishuMgr.syncBots = nil, func() { syncBots(ctx, h) }
	h.feishuMgr.mu.Unlock()
	if err := profilesChanged(ctx, h); err != nil {
		feishu.Log("停用的机器人还有没收尾的: %v", err)
	}
	takeUpReplies(ctx, h) // theirs could not be answered before
	h.groups.resume(ctx, h)
}

// profilesChanged brings the bots in line, if the main one is connected at all,
// and ends what those that are gone were still at.
func profilesChanged(ctx context.Context, h *Hub) error {
	h.feishuMgr.mu.Lock()
	again := h.feishuMgr.syncBots
	h.feishuMgr.mu.Unlock()
	if again != nil {
		again()
	}
	h.bus.Publish("profile.updated", map[string]any{})
	return silenceBots(ctx, h)
}

// syncBots makes the connections match the profiles: what is new or had failed
// is connected, what was switched off or deleted is let go.
func syncBots(ctx context.Context, h *Hub) {
	h.feishuMgr.botSync.Lock()
	defer h.feishuMgr.botSync.Unlock()
	list, err := h.store.ListProfiles(ctx)
	if err != nil {
		feishu.Log("没读到 profile，机器人的连接没有更新: %v", err)
		return
	}
	primary := h.GetFeishuConfig(ctx)
	secrets, want := map[string]string{}, map[string]*botConnection{}
	for _, p := range list {
		if !p.Enabled || p.Bot.AppID == "" {
			continue
		}
		cfg := feishu.BotConfig(p)
		b := &botConnection{profile: p.ID, cfg: cfg, scope: feishuOwnerBinding(cfg), state: feishu.BotConnecting}
		want[b.scope] = b
		switch {
		case primary.AppID == cfg.AppID:
			b.state, b.problem = feishu.BotFailed, say.T("它和「渠道」页的主机器人是同一个应用，不能两边都连。请在那边换一个，或者这里换一个")
			continue
		case h.vault == nil:
			b.state, b.problem = feishu.BotFailed, feishu.ErrNoKey.Error()
			continue
		}
		if secrets[b.scope], _, err = h.vault.GetSecret(ctx, p.Bot.Secret); err != nil {
			b.state, b.problem = feishu.BotFailed, say.T("这个机器人的密钥打不开，请重新扫码")
			continue
		}
		client := feishu.NewOpenLarkClientWithBaseURL(cfg.Brand, cfg.AppID, secrets[b.scope], feishuStandIn(h, primary))
		client.HTTPClient.Transport = botLine{h, b}
		b.client = client
	}
	h.feishuMgr.mu.Lock()
	defer h.feishuMgr.mu.Unlock()
	if ctx.Err() != nil {
		return
	}
	for scope, b := range h.feishuMgr.bots {
		if want[scope] == nil || b.state == feishu.BotFailed {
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
		if client, ok := b.client.(*feishu.OpenLarkClient); ok {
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
	up := func() {
		h.ensureOutboxWorker().Hurry()
		b.now(h, feishu.BotConnected, "")
	}
	return []ws.ClientOption{
		ws.WithOnReady(up),
		ws.WithOnReconnected(up),
		ws.WithOnReconnecting(func() { b.now(h, feishu.BotConnecting, feishu.WhyNotConnected(nil)) }),
		ws.WithOnError(func(err error) {
			feishu.Log("profile 的机器人没连上: %v", err)
			b.now(h, feishu.BotConnecting, feishu.WhyNotConnected(err))
		}),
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
func pollProfileBot(ctx context.Context, h *Hub, id, session string) (feishu.RegistrationPollView, error) {
	h.feishuMgr.mu.Lock()
	s := h.feishuMgr.regSessions[session]
	h.feishuMgr.mu.Unlock()
	if s == nil || s.Profile != id {
		return feishu.RegistrationPollView{Status: "expired"}, nil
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
	if h.vault == nil {
		return feishu.ErrNoKey
	}
	bot.Secret = feishu.AppSecretVaultKey + ":" + id + ":" + bot.AppID
	if err := h.vault.SetSecret(ctx, bot.Secret, "channel:feishu", secret); err != nil {
		return err
	}
	if err := h.store.SetProfileBot(ctx, id, bot); err != nil {
		return errors.Join(err, h.vault.DeleteSecret(ctx, bot.Secret))
	}
	return profilesChanged(ctx, h)
}

// mainBotFree keeps the main bot from being set up with the application of a
// profile: Feishu hands every message to just one of two connections.
func mainBotFree(ctx context.Context, h *Hub, app string) error {
	list, err := h.store.ListProfiles(ctx)
	for _, p := range list {
		if app != "" && p.Bot.AppID == app {
			return say.Errorf("这个应用是 profile「%s」的机器人，不能两边都用。先在那份 profile 里换一个，或者这里换一个", p.Name)
		}
	}
	return err
}

// silenceBots ends what still waits for a bot that is gone. The turn is stopped,
// and both the record of the message and the conversation say that nothing went out.
func silenceBots(ctx context.Context, h *Hub) error {
	ctx = context.WithoutCancel(ctx)
	profiles, err := h.store.ListProfiles(ctx)
	if err != nil {
		return err
	}
	there := map[string]bool{"": true}
	for _, p := range profiles {
		if p.Enabled && p.Bot.AppID != "" {
			there[feishuOwnerBinding(feishu.BotConfig(p))] = true
		}
	}
	if err = silenceGroups(ctx, h, there); err != nil {
		return err
	}
	waiting, err := h.store.ListOutbox(ctx, "pending")
	if err != nil {
		return err
	}
	said := map[domain.ThreadID]bool{"": true}
	for _, row := range waiting {
		var reply OutboxPayload
		if json.Unmarshal([]byte(row.PayloadJSON), &reply) != nil || there[reply.BotScope] {
			continue
		}
		if h.feishuLive.knows(strings.TrimPrefix(row.IdempotencyKey, "feishu-reply-")) {
			continue // still on its way, and workOn asks again once it is through
		}
		if _, e := h.store.PatchOutbox(ctx, row.ID, map[string]string{"why": feishu.ErrBotOff.Error()}); e != nil {
			return e
		}
		if _, e := h.store.UpdateOutboxStatus(ctx, row.ID, "canceled", row.RetryCount); e != nil {
			return e
		}
		if e := stopReplyTurn(ctx, h, row.ThreadID, reply.Shown.Turn); e != nil {
			err = say.Errorf("机器人已经断开，但它正在答的那一轮还没停：%w", e)
		}
		if said[row.ThreadID] {
			continue
		}
		said[row.ThreadID] = true
		if _, e := h.store.AppendMessage(ctx, domain.Message{ChatID: row.ChatID, ThreadID: row.ThreadID, SenderType: "system", SenderID: "hub", Direction: "internal", Content: feishu.ErrBotOff.Error()}); e != nil {
			return e
		}
		h.bus.Publish("thread.updated", map[string]any{"thread_id": row.ThreadID})
	}
	return err
}

func stopReplyTurn(ctx context.Context, h *Hub, thread domain.ThreadID, turn domain.MessageID) error {
	if thread == "" || turn == "" {
		return nil
	}
	turns, err := h.store.LiveTurns(ctx, thread)
	for _, d := range turns {
		if d.Item.InputID == turn {
			_, err = stopTurn(ctx, h, d, "bot switched off")
		}
	}
	return err
}

func (h *Hub) checkBot(scope string, b *botConnection) bool {
	h.feishuMgr.mu.Lock()
	defer h.feishuMgr.mu.Unlock()
	return b != nil && scope != "" && h.feishuMgr.bots[scope] == b
}

// botOwnsThread keeps a button to what its bot has a part in. What is between
// the owner and Alex alone he settles from any of his bots.
func (h *Hub) botOwnsThread(ctx context.Context, b *botConnection, tid domain.ThreadID) bool {
	if notOfAGroup(ctx, h.store, tid) != nil { // which has no buttons
		return false
	}
	var total, matched int
	e := h.store.Reader().QueryRowContext(ctx, `SELECT count(*),coalesce(sum(CASE WHEN coalesce(json_extract(payload_json,'$.bot_scope'),'')=? THEN 1 ELSE 0 END),0)
 FROM outbox WHERE thread_id=? AND channel='feishu'`, b.scopeID(), tid).Scan(&total, &matched)
	if e != nil || total == matched && (total > 0 || b == nil) {
		return e == nil
	}
	th, e := h.store.GetThread(ctx, tid)
	return e == nil && h.localProfileAllowed(ctx, th)
}

// ownNumber asks which of those mentioned in a group is the bot itself. known is
// what an earlier answer said, for when Feishu does not say. Without either a
// mention counts for somebody else, and the pages tell the owner why the bot is
// silent.
func ownNumber(ctx context.Context, h *Hub, bot *botConnection, known string, ask func(context.Context) (string, error)) string {
	id, err := ask(ctx)
	if id = strings.TrimSpace(id); err != nil || id == "" {
		id = known
	}
	why := ""
	if id == "" {
		why = say.T("飞书没告诉它自己的编号，分不清群里 @ 的是不是它，所以现在在群里不回答。下次有人 @ 时会再查一次")
		feishu.Log("没查到机器人自己的编号，分不清 @ 的是不是它: %v", err)
	}
	h.feishuMgr.mu.Lock()
	was := h.feishuMgr.nameless[bot.scopeID()]
	if h.feishuMgr.nameless == nil {
		h.feishuMgr.nameless = map[string]string{}
	}
	h.feishuMgr.nameless[bot.scopeID()] = why
	h.feishuMgr.mu.Unlock()
	switch {
	case was == why || ctx.Err() != nil:
	case bot != nil:
		h.bus.Publish("profile.updated", map[string]any{"profile_id": bot.profile})
	default:
		h.bus.Publish("feishu.status", h.FeishuStatus(ctx))
	}
	return id
}
