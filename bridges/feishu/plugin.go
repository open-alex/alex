package feishu

import (
	"bytes"
	"context"
	"crypto/subtle"
	_ "embed"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	lark "github.com/larksuite/oapi-sdk-go/v3"
	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
	larkcardkit "github.com/larksuite/oapi-sdk-go/v3/service/cardkit/v1"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
	"github.com/larksuite/oapi-sdk-go/v3/ws"

	"github.com/open-alex/alex/pkg/plugin"
)

const (
	pluginID              = "feishu"
	seenMessageTTL        = 10 * time.Minute
	seenMessageMaxCount   = 2048
	cardKitSeqReserveStep = 256
)

// Plugin implements pkg/plugin.ChannelPlugin and pkg/plugin.IdentityProvider directly on top of
// Feishu/Lark OpenAPI + WebSocket long connection (github.com/larksuite/oapi-sdk-go/v3).
type Plugin struct {
	cfg     Config
	client  *lark.Client
	baseURL string
	logger  *slog.Logger

	mu              sync.Mutex // guards seenMsgs, userTokens, ownerChatID, botOpenID, loadingImgKey, nameCache
	seenMsgs        map[string]time.Time
	userTokens      map[string]userTokenEntry
	ownerChatID     string
	botOpenID       string
	loadingImgKey   string
	loadingImgTried bool
	nameCache       map[string]cachedName
}

type cachedName struct {
	name      string
	expiresAt time.Time
}

type userTokenEntry struct {
	AccessToken  string
	RefreshToken string
	ExpiresAt    time.Time
}

// BotInfo summarizes the bot identity returned by /open-apis/bot/v3/info.
type BotInfo struct {
	AppName string `json:"app_name"`
	OpenID  string `json:"open_id"`
}

// NewPlugin creates a Feishu ChannelPlugin backed by OpenLark SDK v3.
func NewPlugin(cfg Config, logger *slog.Logger) (*Plugin, error) {
	if strings.TrimSpace(cfg.AppID) == "" || strings.TrimSpace(cfg.AppSecret) == "" {
		return nil, errors.New("feishu plugin: app_id and app_secret are required")
	}
	if logger == nil {
		logger = slog.Default()
	}
	baseURL := lark.FeishuBaseUrl
	if strings.EqualFold(cfg.Brand, "lark") {
		baseURL = lark.LarkBaseUrl
	}
	client := lark.NewClient(
		cfg.AppID,
		cfg.AppSecret,
		lark.WithOpenBaseUrl(baseURL),
		lark.WithLogLevel(larkcore.LogLevelWarn),
	)
	return &Plugin{
		cfg:         cfg,
		client:      client,
		baseURL:     baseURL,
		logger:      logger.With("plugin", pluginID, "app_id", cfg.AppID),
		seenMsgs:    make(map[string]time.Time),
		userTokens:  make(map[string]userTokenEntry),
		nameCache:   make(map[string]cachedName),
		ownerChatID: strings.TrimSpace(cfg.OwnerChatID),
	}, nil
}

//go:embed icons/feishu.svg
var feishuIconSVG []byte

// StaticManifest returns the Feishu/Lark plugin's metadata, capabilities, and self-registered
// SVG icon bytes without requiring runtime bot credentials.
func StaticManifest() plugin.Manifest {
	return plugin.Manifest{
		ID:          pluginID,
		Name:        "Feishu / Lark (OpenLark Direct)",
		Version:     "0.3.0",
		Description: "Native OpenLark WebSocket + Schema 2.0 streaming card bridge for Alex",
		Capabilities: []plugin.Capability{
			plugin.CapabilityStreamingCards,
			plugin.CapabilityInteractiveButtons,
			plugin.CapabilityThreads,
			plugin.CapabilityUserOAuth,
		},
		Icons: plugin.IconSet{
			DefaultSVG: feishuIconSVG,
		},
	}
}

// RegisterFactory registers the Feishu plugin manifest and factory into reg under ID "feishu".
func RegisterFactory(reg *plugin.Registry) error {
	return reg.Register(StaticManifest(), func(raw map[string]any) (plugin.ChannelPlugin, error) {
		cfg := Config{
			AppID:        mapStr(raw, "app_id"),
			AppSecret:    mapStr(raw, "app_secret"),
			Brand:        mapStr(raw, "brand"),
			OwnerOpenID:  mapStr(raw, "owner_open_id"),
			OwnerChatID:  mapStr(raw, "owner_chat_id"),
			WebURL:       mapStr(raw, "web_url"),
			LinkOpenMode: NormalizeLinkOpenMode(mapStr(raw, "link_open_mode")),
		}
		if reqMention, ok := raw["require_group_mention"].(bool); ok {
			cfg.RequireGroupMention = reqMention
		}
		return NewPlugin(cfg, nil)
	})
}

// Manifest implements plugin.ChannelPlugin.
func (p *Plugin) Manifest() plugin.Manifest {
	return StaticManifest()
}

// DefaultOwnerTarget implements plugin.ChannelPlugin.
func (p *Plugin) DefaultOwnerTarget() plugin.ReplyTarget {
	p.mu.Lock()
	chatID := p.ownerChatID
	p.mu.Unlock()
	if chatID != "" {
		return plugin.ReplyTarget{ChatID: chatID, ChatType: "p2p"}
	}
	if p.cfg.OwnerOpenID != "" {
		return plugin.ReplyTarget{ChatID: "open_id:" + p.cfg.OwnerOpenID, ChatType: "p2p"}
	}
	return plugin.ReplyTarget{}
}

// BotReady implements plugin.IdentityProvider.
func (p *Plugin) BotReady(ctx context.Context) bool {
	_, err := p.FetchBotInfo(ctx)
	return err == nil
}

// UserAuthorized implements plugin.IdentityProvider for optional enterprise user OAuth tokens.
func (p *Plugin) UserAuthorized(_ context.Context, userID string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	tok, ok := p.userTokens[userID]
	return ok && tok.AccessToken != "" && time.Now().UTC().Before(tok.ExpiresAt)
}

// StartUserAuth implements plugin.IdentityProvider, generating an OpenLark OAuth2 authorize URL
// for enterprise user-identity actions (e.g. creating/inviting group chats under user identity).
func (p *Plugin) StartUserAuth(_ context.Context, _ string, scopes []string) (plugin.AuthChallenge, error) {
	accountsHost := defaultFeishuAccountsDomain
	if strings.EqualFold(p.cfg.Brand, "lark") {
		accountsHost = defaultLarkAccountsDomain
	}
	q := url.Values{
		"client_id":     {p.cfg.AppID},
		"response_type": {"code"},
	}
	if len(scopes) > 0 {
		q.Set("scope", strings.Join(scopes, " "))
	}
	return plugin.AuthChallenge{
		VerificationURL: fmt.Sprintf("https://%s/open-apis/authen/v1/authorize?%s", accountsHost, q.Encode()),
		ExpiresIn:       10 * time.Minute,
		Hint:            "请在浏览器或飞书中完成个人身份授权，以便 Alex 在受限企业租户中代为执行建群/拉人操作。",
	}, nil
}

// FetchBotInfo queries /open-apis/bot/v3/info to verify bot credentials and discover its display name.
func (p *Plugin) FetchBotInfo(ctx context.Context) (BotInfo, error) {
	resp, err := p.client.Do(ctx, &larkcore.ApiReq{
		HttpMethod:                http.MethodGet,
		ApiPath:                   "/open-apis/bot/v3/info",
		SupportedAccessTokenTypes: []larkcore.AccessTokenType{larkcore.AccessTokenTypeTenant},
	})
	if err != nil {
		return BotInfo{}, fmt.Errorf("feishu.bot_info: %w", err)
	}
	var payload struct {
		Code int     `json:"code"`
		Msg  string  `json:"msg"`
		Bot  BotInfo `json:"bot"`
	}
	if err := json.Unmarshal(resp.RawBody, &payload); err != nil {
		return BotInfo{}, fmt.Errorf("feishu.bot_info.unmarshal: %w", err)
	}
	if payload.Code != 0 {
		return BotInfo{}, fmt.Errorf("feishu.bot_info: code %d: %s", payload.Code, payload.Msg)
	}
	if oid := strings.TrimSpace(payload.Bot.OpenID); oid != "" {
		p.mu.Lock()
		p.botOpenID = oid
		p.mu.Unlock()
	}
	return payload.Bot, nil
}

func (p *Plugin) refreshBotOpenID(ctx context.Context) bool {
	infoCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	info, err := p.FetchBotInfo(infoCtx)
	if err != nil {
		p.logger.Warn("fetch feishu bot open_id failed; group @mentions will fail closed until bot open_id is resolved", "err", err)
		return false
	}
	p.logger.Info("resolved feishu bot identity", "bot_open_id", info.OpenID, "app_name", info.AppName)
	return strings.TrimSpace(info.OpenID) != ""
}

func (p *Plugin) retryBotOpenIDUntilResolved(ctx context.Context) {
	backoff := 10 * time.Second
	const maxBackoff = 60 * time.Second
	for {
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		if p.getBotOpenID() != "" || p.refreshBotOpenID(ctx) {
			return
		}
		backoff = min(backoff*2, maxBackoff)
	}
}

func (p *Plugin) getBotOpenID() string {
	p.mu.Lock()
	id := p.botOpenID
	p.mu.Unlock()
	return id
}

// isBotMentioned reports whether mentions explicitly address THIS bot's own open_id.
// Fails closed (returns false) when botOpenID is unknown so @someone-else never wakes the bot.
func (p *Plugin) isBotMentioned(mentions []*larkim.MentionEvent) bool {
	botID := strings.TrimSpace(p.getBotOpenID())
	if botID == "" || len(mentions) == 0 {
		return false
	}
	for _, m := range mentions {
		if m == nil || m.Id == nil {
			continue
		}
		cand := strings.TrimSpace(derefStr(m.Id.OpenId))
		if cand != "" && subtle.ConstantTimeCompare([]byte(cand), []byte(botID)) == 1 {
			return true
		}
	}
	return false
}

// Start connects to Feishu's official WebSocket long-connection event bus and blocks until ctx cancels.
func (p *Plugin) Start(ctx context.Context, sink plugin.InboundSink) error {
	// Fetch and cache the bot's own open_id up front so group @mention detection checks
	// specifically whether THIS bot was mentioned (fail-closed if unavailable).
	if !p.refreshBotOpenID(ctx) {
		go p.retryBotOpenIDUntilResolved(ctx)
	}

	eventHandler := dispatcher.NewEventDispatcher("", "").
		OnP2MessageReceiveV1(func(evCtx context.Context, event *larkim.P2MessageReceiveV1) error {
			return p.onMessageReceive(evCtx, event, sink)
		}).
		OnP2CardActionTrigger(func(evCtx context.Context, event *callback.CardActionTriggerEvent) (*callback.CardActionTriggerResponse, error) {
			return p.onCardAction(evCtx, event, sink)
		}).
		OnP2MessageReactionCreatedV1(func(context.Context, *larkim.P2MessageReactionCreatedV1) error {
			return nil
		}).
		OnP2MessageReactionDeletedV1(func(context.Context, *larkim.P2MessageReactionDeletedV1) error {
			return nil
		})

	wsClient := ws.NewClient(
		p.cfg.AppID,
		p.cfg.AppSecret,
		ws.WithEventHandler(eventHandler),
		ws.WithDomain(p.baseURL),
		ws.WithLogLevel(larkcore.LogLevelWarn),
	)
	p.logger.Info("connecting to Feishu WebSocket long-connection event bus", "domain", p.baseURL)
	return wsClient.Start(ctx)
}

// OpenTurnCard creates a new interactive Schema 2.0 turn card in Feishu and returns a streaming session.
// It prefers Feishu's native CardKit streaming entity (POST /open-apis/cardkit/v1/cards) for smooth
// element-level typewriter streaming, and transparently falls back to im/v1/messages PATCH when
// cardkit:card:write is not yet granted on the app.
func (p *Plugin) OpenTurnCard(ctx context.Context, req plugin.TurnCardOpenRequest) (plugin.TurnCardSession, error) {
	opts := p.turnCardOptions(ctx, req.Snapshot)
	cardJSON, err := marshalCard(BuildTurnCardWithOptions(req.Snapshot, opts))
	if err != nil {
		return nil, err
	}
	if cardID, ckErr := p.createCardKitEntity(ctx, cardJSON); ckErr == nil && cardID != "" {
		refJSON, mErr := json.Marshal(map[string]any{
			"type": "card",
			"data": map[string]any{"card_id": cardID},
		})
		if mErr == nil {
			msgID, sendErr := p.sendInteractiveCard(ctx, req.Target, string(refJSON))
			if sendErr == nil {
				return &cardKitTurnSession{
					plugin:       p,
					cardID:       cardID,
					messageID:    msgID,
					seq:          1,
					seqHighWater: cardKitSeqReserveStep,
					structSig:    snapshotStructSig(req.Snapshot),
				}, nil
			}
			p.logger.Warn("send CardKit card message failed, falling back to im/v1/messages", "err", sendErr)
		}
	} else if ckErr != nil {
		p.logger.Warn("CardKit entity create unavailable, falling back to im/v1/messages PATCH (enable cardkit:card:write for native typewriter streaming)", "err", ckErr)
	}

	msgID, err := p.sendInteractiveCard(ctx, req.Target, cardJSON)
	if err != nil {
		return nil, err
	}
	return &patchTurnCardSession{
		plugin:    p,
		messageID: msgID,
	}, nil
}

// SendGateCard sends an interactive Gate approval card to req.Target.
func (p *Plugin) SendGateCard(ctx context.Context, req plugin.GateCardRequest) (plugin.GateCardReceipt, error) {
	cardJSON, err := marshalCard(BuildGateCardWithOptions(req, p.cardLinkOptions()))
	if err != nil {
		return plugin.GateCardReceipt{}, err
	}
	msgID, err := p.sendInteractiveCard(ctx, req.Target, cardJSON)
	if err != nil {
		return plugin.GateCardReceipt{}, err
	}
	return plugin.GateCardReceipt{
		MessageID: msgID,
		ChatID:    req.Target.ChatID,
	}, nil
}

// UpdateGateCard locks an existing Gate card into its resolved read-only state via im/v1/messages/:id PATCH.
func (p *Plugin) UpdateGateCard(ctx context.Context, receipt plugin.GateCardReceipt, state plugin.GateCardResolution) error {
	cardJSON, err := marshalCard(BuildResolvedGateCardWithOptions(state, p.cardLinkOptions()))
	if err != nil {
		return err
	}
	return p.patchCard(ctx, receipt.MessageID, cardJSON)
}

// SendRichMessage implements plugin.RichMessagePlugin: sends a borderless native Feishu "post"
// (rich text with official `tag: "md"` + inline AppLink footer links) and returns its message ID.
func (p *Plugin) SendRichMessage(ctx context.Context, target plugin.ReplyTarget, msg plugin.RichMessage) (string, error) {
	opts := p.cardLinkOptions()
	postJSON, err := BuildPostContent(msg, opts.WebBaseURL, opts.Brand, opts.LinkOpenMode)
	if err != nil {
		return "", err
	}
	return p.sendMessage(ctx, target, larkim.MsgTypePost, postJSON)
}

// SendText sends a borderless native Feishu "post" markdown reply (used for direct-result mode & slash commands).
func (p *Plugin) SendText(ctx context.Context, target plugin.ReplyTarget, text string) error {
	_, err := p.SendRichMessage(ctx, target, plugin.RichMessage{Markdown: text})
	return err
}

// AddWorkingReaction implements plugin.ReactionPlugin: adds a subtle OnIt reaction on the user's message
// when process display is turned off so the user gets quiet acknowledgment without process cards.
func (p *Plugin) AddWorkingReaction(ctx context.Context, messageID string) (string, error) {
	req := larkim.NewCreateMessageReactionReqBuilder().
		MessageId(messageID).
		Body(larkim.NewCreateMessageReactionReqBodyBuilder().
			ReactionType(larkim.NewEmojiBuilder().EmojiType("OnIt").Build()).
			Build()).
		Build()
	resp, err := p.client.Im.MessageReaction.Create(ctx, req)
	if err != nil {
		return "", fmt.Errorf("feishu.reaction.add(%s): %w", messageID, err)
	}
	if !resp.Success() || resp.Data == nil || resp.Data.ReactionId == nil {
		return "", fmt.Errorf("feishu.reaction.add(%s): code %d: %s", messageID, resp.Code, resp.Msg)
	}
	return *resp.Data.ReactionId, nil
}

// RemoveReaction implements plugin.ReactionPlugin: cleans up the working reaction once the final answer lands.
func (p *Plugin) RemoveReaction(ctx context.Context, messageID, reactionID string) error {
	req := larkim.NewDeleteMessageReactionReqBuilder().
		MessageId(messageID).
		ReactionId(reactionID).
		Build()
	resp, err := p.client.Im.MessageReaction.Delete(ctx, req)
	if err != nil {
		return fmt.Errorf("feishu.reaction.delete(%s): %w", messageID, err)
	}
	if !resp.Success() {
		return fmt.Errorf("feishu.reaction.delete(%s): code %d: %s", messageID, resp.Code, resp.Msg)
	}
	return nil
}

// SendDirectResultPreview sends a clean final-result-only reply preview (when ShowProcess is off).
func (p *Plugin) SendDirectResultPreview(ctx context.Context, openID string) (string, error) {
	target := plugin.ReplyTarget{
		ChatID:   "open_id:" + openID,
		ChatType: "p2p",
	}
	text := "### 根因结论与修复摘要\n\n已定位到 `api-gateway` 502 飙升是因为最近重构丢失了 `MaxIdleConnsPerHost` 配置，导致高并发连接频繁重建触发上游 `EOF`。\n\n已完成以下改动并通过全部竞态与压测验证：\n- `internal/proxy/pool.go`：恢复 `MaxIdleConnsPerHost = 256`、`IdleConnTimeout = 45s`\n- `internal/proxy/retry.go`：补充幂等 `GET/HEAD` 的 1 次抖动重试\n- 压测结果：`42.1k req/s`、`0 EOF`、`TIME_WAIT < 30`\n\n> 当前处于「**隐藏过程 · 直接回复结果**」模式；在飞书里发 `/process on` 即可随时切回思考与工具过程展示。"
	card := map[string]any{
		"schema": "2.0",
		"config": map[string]any{"update_multi": true, "width_mode": "default"},
		"body": map[string]any{
			"direction": "vertical",
			"padding":   traceBodyPadding,
			"elements": []map[string]any{{
				"tag":        "markdown",
				"content":    sanitizeCardMarkdown(text, maxCardMarkdownRunes),
				"text_align": "left",
				"text_size":  "normal_v2",
				"margin":     "0px",
			}},
		},
	}
	cardJSON, err := marshalCard(card)
	if err != nil {
		return "", err
	}
	msgID, err := p.sendInteractiveCard(ctx, target, cardJSON)
	if err != nil {
		return "", err
	}
	return msgID + " (direct_result_only)", nil
}

// SendPreviewCard runs a live multi-step streaming card demo (running -> tools -> typewriter markdown -> completed)
// directly in the owner's Feishu chat and returns "<message_id> (<mode>)".
func (p *Plugin) SendPreviewCard(ctx context.Context, openID string) (string, error) {
	target := plugin.ReplyTarget{
		ChatID:   "open_id:" + openID,
		ChatType: "p2p",
	}
	snap := plugin.TurnCardSnapshot{
		State:    plugin.TurnStateRunning,
		MatterID: "preview",
		RunID:    "a1b2c3d4",
		Title:    "流式卡片实时演示",
		Harness:  "agy",
		Model:    "gemini-4-carbon-medium",
		NodeID:   "local-workstation",
		Phase:    "正在检查代码并运行测试…",
		Tools: []plugin.ToolActivity{
			{
				Name:    "read_file",
				Status:  "running",
				Summary: "bridges/feishu/card_schema.go",
				Input:   "Path: bridges/feishu/card_schema.go",
			},
		},
		Elapsed: 1 * time.Second,
		WebURL:  p.cfg.HubURL,
	}
	sess, err := p.OpenTurnCard(ctx, plugin.TurnCardOpenRequest{
		Target:   target,
		Snapshot: snap,
	})
	if err != nil {
		return "", err
	}
	mode := "message_patch"
	if _, ok := sess.(*cardKitTurnSession); ok {
		mode = "cardkit_streaming"
	}

	sleepStep := func(d time.Duration) error {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
			return nil
		}
	}

	// Step 1: finish tool 1, start tool 2.
	if err := sleepStep(700 * time.Millisecond); err != nil {
		return sess.MessageID(), err
	}
	snap.Tools[0].Status = "done"
	snap.Tools[0].Output = "Read 430 lines — compact Schema 2.0 borderless trace layout"
	snap.Tools[0].Elapsed = 1 * time.Second
	snap.Tools = append(snap.Tools, plugin.ToolActivity{
		Name:    "run_command",
		Status:  "running",
		Summary: "go test -race ./bridges/feishu/...",
		Input:   "go test -race -count=1 ./bridges/feishu/...",
	})
	snap.Elapsed = 2 * time.Second
	if err := sess.Update(ctx, snap); err != nil {
		return sess.MessageID(), err
	}

	// Step 2: finish tool 2 and begin live streaming markdown chunks.
	if err := sleepStep(700 * time.Millisecond); err != nil {
		return sess.MessageID(), err
	}
	snap.Tools[1].Status = "done"
	snap.Tools[1].Output = "ok  github.com/open-alex/alex/bridges/feishu  1.2s"
	snap.Tools[1].Elapsed = 1 * time.Second
	snap.Elapsed = 3 * time.Second

	chunks := []string{
		"已升级为 **真正的流式卡片渲染**（当前传输模式：`",
		mode + "`）：\n\n",
		"1. **执行阶段**：顶部 `trace_overview` 自动展开，能实时看到每个工具从 `● 蓝灯运行中` 跳到 `● 绿灯完成`，右上角显示红色「中断」按钮；\n",
		"2. **正文流式输出**：`agy` 驱动现在按 250ms 实时透传 `TextDelta`，卡片正文逐段丝滑吐字（支持 CardKit 原生打字机与自动降级）；\n",
		"3. **完成自动收口**：任务结束后 `trace_overview` 自动折叠收起、右上角「中断」按钮消失，只留干净正文和 `x-small` 遥测页脚。",
	}
	var md strings.Builder
	for i, ch := range chunks {
		md.WriteString(ch)
		snap.Markdown = md.String()
		snap.Elapsed = time.Duration(3+i) * time.Second
		if err := sess.Update(ctx, snap); err != nil {
			return sess.MessageID(), err
		}
		if err := sleepStep(550 * time.Millisecond); err != nil {
			return sess.MessageID(), err
		}
	}

	// Final state: completed (auto-collapses trace_overview, removes Interrupt button, turns streaming_mode=false).
	snap.State = plugin.TurnStateCompleted
	snap.Elapsed = 6 * time.Second
	snap.TokensIn = 1480
	snap.TokensOut = 340
	snap.CostUSD = 0.0089
	if err := sess.Update(ctx, snap); err != nil {
		return sess.MessageID(), err
	}
	return fmt.Sprintf("%s (%s)", sess.MessageID(), mode), nil
}

// SendStressPreviewCard replays a realistic 6-phase, 24-tool-call + 6-thinking-block investigation
// live over CardKit streaming to verify trace grouping, thinking panels, and Feishu 24KB/180-component bounds.
func (p *Plugin) SendStressPreviewCard(ctx context.Context, openID string) (string, error) {
	target := plugin.ReplyTarget{
		ChatID:   "open_id:" + openID,
		ChatType: "p2p",
	}

	type phaseSpec struct {
		title    string
		thinking string
		tools    []plugin.ToolActivity
	}
	phases := []phaseSpec{
		{
			title:    "收集网关 502 告警上下文与最近发布变更",
			thinking: "先确认告警时间窗口是否与最近两次上线重合，对比 upstream 配置与最近 10 条 commit，锁定可疑改动范围。",
			tools: []plugin.ToolActivity{
				{Name: "search_metrics", Summary: "api-gateway p99 & 5xx spike (15m)", Input: "query: rate(http_502_total[5m])", Output: "502 rate jumped 0.01% -> 4.8% at 07:10", Elapsed: 1 * time.Second},
				{Name: "read_file", Summary: "deploy/gateway/upstream.yaml", Input: "path: deploy/gateway/upstream.yaml", Output: "keepalive: 256, upstream_idle_timeout: 60s", Elapsed: 1 * time.Second},
				{Name: "git_log", Summary: "git log -n 10 --oneline", Input: "git log -n 10 --oneline", Output: "a83c19f refactor(proxy): unify http.Transport", Elapsed: 1 * time.Second},
				{Name: "git_diff", Summary: "git diff HEAD~2..HEAD -- internal/proxy/", Input: "git diff HEAD~2..HEAD", Output: "removed custom MaxIdleConnsPerHost override", Elapsed: 1 * time.Second},
			},
		},
		{
			title:    "核对连接池参数与宿主机 Socket 分布",
			thinking: "默认 http.DefaultTransport 的 MaxIdleConnsPerHost 只有 2，高并发下会疯狂建连拆连并触发上游 keepalive 竞争 EOF。",
			tools: []plugin.ToolActivity{
				{Name: "grep_search", Summary: "MaxIdleConnsPerHost internal/", Input: "pattern: MaxIdleConnsPerHost", Output: "0 matches in internal/proxy/", Elapsed: 1 * time.Second},
				{Name: "read_file", Summary: "internal/proxy/transport.go", Input: "lines 1-90", Output: "MaxIdleConnsPerHost unset (defaults to 2)", Elapsed: 1 * time.Second},
				{Name: "read_file", Summary: "internal/proxy/retry.go", Input: "lines 1-75", Output: "no retry on idempotent GET EOF", Elapsed: 1 * time.Second},
				{Name: "run_command", Summary: "ss -s && netstat TIME_WAIT count", Input: "ss -s", Output: "TIME-WAIT: 14,820 (normal baseline < 400)", Elapsed: 1 * time.Second},
			},
		},
		{
			title:    "交叉验证慢请求 Trace 与上游 Reset 日志",
			thinking: "再拉取 5 分钟维度 SLO 表和 gateway 日志，确认 502 是否全部集中在 upstream unexpected EOF，排除下游 DB 抖动。",
			tools: []plugin.ToolActivity{
				{Name: "query_sql", Summary: "SELECT route, p99_ms, err_rate FROM gateway_slo_5m", Input: "limit 10 order by err_rate desc", Output: "/v1/orders 5.4% 502, /v1/search 4.1% 502", Elapsed: 1 * time.Second},
				{Name: "run_command", Summary: "journalctl -u api-gateway | grep 502", Input: "tail -n 50", Output: "http: proxy error: EOF (x412 in 5m)", Elapsed: 1 * time.Second},
				{Name: "web_fetch", Status: "error", Summary: "prometheus /api/v1/query timeout (已回退本地采样)", Input: "GET http://prom:9090/api/v1/query", Output: "context deadline exceeded (2s)", Elapsed: 2 * time.Second},
				{Name: "run_command", Summary: "curl localhost:9090/metrics | grep upstream_reset", Input: "grep upstream_reset", Output: "upstream_eof_total 1894", Elapsed: 1 * time.Second},
			},
		},
		{
			title:    "编写连接池与幂等重试最小修复补丁",
			thinking: "将 MaxIdleConnsPerHost 显式拉回 256、IdleConnTimeout 设为 45s（低于上游 60s 避免半开连接），并补齐 GET EOF 抖动重试与回归单测。",
			tools: []plugin.ToolActivity{
				{Name: "read_file", Summary: "internal/proxy/pool.go", Input: "lines 1-120", Output: "NewTransport() constructor located", Elapsed: 1 * time.Second},
				{Name: "edit_file", Summary: "internal/proxy/pool.go (MaxIdleConnsPerHost=256)", Input: "set MaxIdleConnsPerHost: 256, IdleConnTimeout: 45s", Output: "applied +12/-2 lines", Elapsed: 1 * time.Second},
				{Name: "edit_file", Summary: "internal/proxy/retry.go (idempotent EOF retry)", Input: "add jittered 1x retry for GET/HEAD EOF", Output: "applied +19/-3 lines", Elapsed: 1 * time.Second},
				{Name: "edit_file", Summary: "internal/proxy/pool_test.go (churn regression test)", Input: "add TestTransportReusesIdleConnsUnderBurst", Output: "applied +46/-0 lines", Elapsed: 1 * time.Second},
			},
		},
		{
			title:    "执行并发竞态测试、压测与 Lint 门禁",
			thinking: "验证修复在高并发下无竞态、无连接泄漏，并对比压测分配开销，确保提交满足 CI 全套守卫。",
			tools: []plugin.ToolActivity{
				{Name: "run_test", Summary: "go test -race -count=1 ./internal/proxy/...", Input: "go test -race ./internal/proxy/...", Output: "ok  internal/proxy  2.14s (18/18 passed)", Elapsed: 2 * time.Second},
				{Name: "run_command", Summary: "go test -bench=BenchmarkProxyPool -benchmem", Input: "benchtime=2s", Output: "42,100 req/s · 0 EOF · TIME_WAIT < 30", Elapsed: 2 * time.Second},
				{Name: "run_command", Summary: "golangci-lint run ./internal/proxy/...", Input: "golangci-lint run", Output: "0 issues.", Elapsed: 1 * time.Second},
				{Name: "git_diff", Summary: "git diff --stat", Input: "git diff --stat", Output: "3 files changed, 77 insertions(+), 5 deletions(-)", Elapsed: 1 * time.Second},
			},
		},
		{
			title:    "核对回滚预案、沉淀 Postmortem 与子代理复核",
			thinking: "把根因与参数约束写入 brain/postmortems 防止后续重构再次删掉连接池配置，并拉起只读 Code Reviewer 做最终把关。",
			tools: []plugin.ToolActivity{
				{Name: "read_file", Summary: "docs/runbooks/gateway-502.md", Input: "verify rollback steps", Output: "single-click helm rollback confirmed", Elapsed: 1 * time.Second},
				{Name: "write_file", Summary: "brain/postmortems/2026-12-09-gateway-pool.md", Input: "write postmortem draft", Output: "saved 68 lines", Elapsed: 1 * time.Second},
				{Name: "run_command", Summary: "git status -s", Input: "git status -s", Output: "clean staged diff on fix/gateway-idle-pool", Elapsed: 1 * time.Second},
				{Name: "invoke_subagent", Summary: "Code Reviewer: 复核补丁边界与回滚安全性", Input: "review diff against AGENTS.md", Output: "LGTM — bounded retry, no goroutine leak", Elapsed: 2 * time.Second},
			},
		},
	}

	snap := plugin.TurnCardSnapshot{
		State:    plugin.TurnStateRunning,
		MatterID: "stress-24",
		RunID:    "sre9f2a1",
		Title:    "SRE 排查：api-gateway 502 飙升根因定位与修复（24 工具 + 6 思考）",
		Harness:  "agy",
		Model:    "gemini-4-carbon-high",
		NodeID:   "linux-devbox",
		Phase:    "正在启动多阶段排查…",
		Elapsed:  1 * time.Second,
		WebURL:   p.cfg.HubURL,
	}

	sess, err := p.OpenTurnCard(ctx, plugin.TurnCardOpenRequest{
		Target:   target,
		Snapshot: snap,
	})
	if err != nil {
		return "", err
	}
	mode := "message_patch"
	if _, ok := sess.(*cardKitTurnSession); ok {
		mode = "cardkit_streaming"
	}

	sleepStep := func(d time.Duration) error {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
			return nil
		}
	}

	elapsedSec := 1
	for _, ph := range phases {
		// Enter phase: thinking + first 2 tools running.
		runningTools := make([]plugin.ToolActivity, 0, len(ph.tools))
		for i, t := range ph.tools {
			tc := t
			switch i {
			case 0:
				tc.Status = "done"
			case 1:
				tc.Status = "running"
			default:
				continue
			}
			runningTools = append(runningTools, tc)
		}
		snap.Groups = append(snap.Groups, plugin.TraceGroup{
			Title:    ph.title,
			Thinking: []string{ph.thinking},
			Tools:    runningTools,
			Elapsed:  2 * time.Second,
			Status:   "running",
		})
		elapsedSec += 2
		snap.Elapsed = time.Duration(elapsedSec) * time.Second
		snap.Phase = ph.title
		if err := sess.Update(ctx, snap); err != nil {
			return sess.MessageID(), err
		}
		if err := sleepStep(550 * time.Millisecond); err != nil {
			return sess.MessageID(), err
		}

		// Finish all 4 tools in this phase.
		doneTools := make([]plugin.ToolActivity, len(ph.tools))
		hasErr := false
		for i, t := range ph.tools {
			tc := t
			if tc.Status == "" {
				tc.Status = "done"
			}
			if tc.Status == "error" {
				hasErr = true
			}
			doneTools[i] = tc
		}
		status := "done"
		if hasErr {
			status = "partial_error"
		}
		snap.Groups[len(snap.Groups)-1] = plugin.TraceGroup{
			Title:    ph.title,
			Thinking: []string{ph.thinking},
			Tools:    doneTools,
			Elapsed:  3 * time.Second,
			Status:   status,
		}
		elapsedSec++
		snap.Elapsed = time.Duration(elapsedSec) * time.Second
		if err := sess.Update(ctx, snap); err != nil {
			return sess.MessageID(), err
		}
		if err := sleepStep(450 * time.Millisecond); err != nil {
			return sess.MessageID(), err
		}
	}

	// Stream final conclusion via CardKit native typewriter element fast-path.
	chunks := []string{
		"### 根因结论与修复摘要\n\n",
		"**根因**：提交 `a83c19f` 合并 `http.Transport` 时遗漏了 `MaxIdleConnsPerHost`，回退为 Go 默认值 `2`，导致高并发下连接频繁重建、`TIME_WAIT` 飙升至 `14,820`，并与上游 60s keepalive 产生竞态 `EOF` 引发 **4.8% 502**。\n\n",
		"**已完成验证**：\n- `internal/proxy/pool.go`：恢复 `MaxIdleConnsPerHost = 256`、`IdleConnTimeout = 45s`（严格小于上游 60s）\n- `internal/proxy/retry.go`：为幂等 `GET/HEAD` 的 `io.EOF` 补充 1 次带抖动重试\n- `go test -race`（18/18）与压测（`42.1k req/s`，`0 EOF`）全部通过，Postmortem 草案已落盘\n\n",
		"> 本次回放共包含 **6 个执行阶段 · 24 次工具调用 · 6 段思考过程**（含 1 次中间超时重试），已自动受控在飞书 24 KiB / 180 组件安全预算内，点开上方 `耗时` 面板可逐层展开查看。",
	}
	var md strings.Builder
	for _, ch := range chunks {
		md.WriteString(ch)
		snap.Markdown = md.String()
		elapsedSec++
		snap.Elapsed = time.Duration(elapsedSec) * time.Second
		if err := sess.Update(ctx, snap); err != nil {
			return sess.MessageID(), err
		}
		if err := sleepStep(550 * time.Millisecond); err != nil {
			return sess.MessageID(), err
		}
	}

	snap.State = plugin.TurnStateCompleted
	snap.TokensIn = 41200
	snap.TokensOut = 3180
	snap.CostUSD = 0.0438
	if err := sess.Update(ctx, snap); err != nil {
		return sess.MessageID(), err
	}
	finalCard := BuildTurnCard(snap)
	bytesLen, comps := CardMetrics(finalCard)
	return fmt.Sprintf("%s (%s, 6 groups / 24 tools / 6 thinking, %d bytes, %d components)", sess.MessageID(), mode, bytesLen, comps), nil
}

type feishuCardRenderState struct {
	Mode         string `json:"mode"` // "cardkit" | "patch"
	CardID       string `json:"card_id,omitempty"`
	MessageID    string `json:"message_id,omitempty"`
	SeqHighWater int    `json:"seq_high_water,omitempty"`
}

func marshalFeishuCardRenderState(st feishuCardRenderState) string {
	raw, err := json.Marshal(st)
	if err != nil {
		return "{}"
	}
	return string(raw)
}

// ResumeTurnCard implements plugin.ResumableCardPlugin, reconstructing an in-place updating Feishu
// card session from Hub-persisted opaque render_state_json without rolling back CardKit sequence.
func (p *Plugin) ResumeTurnCard(renderStateJSON string) (plugin.TurnCardSession, error) {
	raw := strings.TrimSpace(renderStateJSON)
	if raw == "" || raw == "{}" {
		return nil, errors.New("feishu.resume_turn_card: empty render state")
	}
	var st feishuCardRenderState
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		return nil, fmt.Errorf("feishu.resume_turn_card: unmarshal: %w", err)
	}
	switch strings.ToLower(strings.TrimSpace(st.Mode)) {
	case "cardkit":
		if strings.TrimSpace(st.CardID) == "" || strings.TrimSpace(st.MessageID) == "" {
			return nil, errors.New("feishu.resume_turn_card: cardkit state missing card_id or message_id")
		}
		hw := st.SeqHighWater
		if hw < cardKitSeqReserveStep {
			hw = cardKitSeqReserveStep
		}
		return &cardKitTurnSession{
			plugin:       p,
			cardID:       strings.TrimSpace(st.CardID),
			messageID:    strings.TrimSpace(st.MessageID),
			seq:          hw,
			seqHighWater: hw,
			// Empty structSig forces the first post-restart update to render the full card entity.
		}, nil
	case "patch":
		if strings.TrimSpace(st.MessageID) == "" {
			return nil, errors.New("feishu.resume_turn_card: patch state missing message_id")
		}
		return &patchTurnCardSession{
			plugin:    p,
			messageID: strings.TrimSpace(st.MessageID),
		}, nil
	default:
		return nil, fmt.Errorf("feishu.resume_turn_card: unsupported mode %q", st.Mode)
	}
}

type patchTurnCardSession struct {
	plugin    *Plugin
	messageID string
}

func (s *patchTurnCardSession) MessageID() string { return s.messageID }

func (s *patchTurnCardSession) RenderState() string {
	return marshalFeishuCardRenderState(feishuCardRenderState{
		Mode:      "patch",
		MessageID: s.messageID,
	})
}

func (s *patchTurnCardSession) SetOnStateChange(func(ctx context.Context, renderStateJSON string) error) {
}

func (s *patchTurnCardSession) Update(ctx context.Context, snap plugin.TurnCardSnapshot) error {
	cardJSON, err := marshalCard(BuildTurnCardWithOptions(snap, s.plugin.turnCardOptions(ctx, snap)))
	if err != nil {
		return err
	}
	return s.plugin.patchCard(ctx, s.messageID, cardJSON)
}

type cardKitTurnSession struct {
	plugin    *Plugin
	cardID    string
	messageID string

	mu            sync.Mutex // guards seq, seqHighWater, structSig, onStateChange
	seq           int
	seqHighWater  int
	structSig     string
	onStateChange func(ctx context.Context, renderStateJSON string) error

	// Optional transport hooks used by deterministic unit tests.
	streamElementFn func(ctx context.Context, cardID, elementID, content string, seq int) error
	updateEntityFn  func(ctx context.Context, cardID, cardJSON string, seq int) error
}

func (s *cardKitTurnSession) MessageID() string { return s.messageID }

func (s *cardKitTurnSession) RenderState() string {
	s.mu.Lock()
	hw := s.seqHighWater
	if hw < cardKitSeqReserveStep {
		hw = cardKitSeqReserveStep
	}
	s.mu.Unlock()
	return marshalFeishuCardRenderState(feishuCardRenderState{
		Mode:         "cardkit",
		CardID:       s.cardID,
		MessageID:    s.messageID,
		SeqHighWater: hw,
	})
}

func (s *cardKitTurnSession) SetOnStateChange(fn func(ctx context.Context, renderStateJSON string) error) {
	s.mu.Lock()
	s.onStateChange = fn
	s.mu.Unlock()
}

// allocateSeq returns the next strictly increasing CardKit sequence number, reserving and
// persisting a fresh +256 high-water block via onStateChange BEFORE advancing past seqHighWater.
// Never holds s.mu across I/O.
func (s *cardKitTurnSession) allocateSeq(ctx context.Context) (int, error) {
	for {
		s.mu.Lock()
		if s.seq < s.seqHighWater {
			s.seq++
			seq := s.seq
			s.mu.Unlock()
			return seq, nil
		}
		base := max(s.seq, s.seqHighWater)
		nextHW := ((base / cardKitSeqReserveStep) + 1) * cardKitSeqReserveStep
		cb := s.onStateChange
		s.mu.Unlock()

		if cb != nil {
			stateJSON := marshalFeishuCardRenderState(feishuCardRenderState{
				Mode:         "cardkit",
				CardID:       s.cardID,
				MessageID:    s.messageID,
				SeqHighWater: nextHW,
			})
			if err := cb(ctx, stateJSON); err != nil {
				return 0, fmt.Errorf("feishu.cardkit.reserve_seq(%d): %w", nextHW, err)
			}
		}

		s.mu.Lock()
		if nextHW > s.seqHighWater {
			s.seqHighWater = nextHW
		}
		s.mu.Unlock()
	}
}

func (s *cardKitTurnSession) Update(ctx context.Context, snap plugin.TurnCardSnapshot) error {
	nextSig := snapshotStructSig(snap)
	seq, err := s.allocateSeq(ctx)
	if err != nil {
		return err
	}
	s.mu.Lock()
	sameStruct := s.structSig != "" && s.structSig == nextSig
	s.structSig = nextSig
	s.mu.Unlock()

	streamFn := s.streamElementFn
	if streamFn == nil {
		streamFn = s.plugin.streamCardKitElement
	}
	updateFn := s.updateEntityFn
	if updateFn == nil {
		updateFn = s.plugin.updateCardKitEntity
	}

	// Fast path: while running with identical trace structure, stream only final_output content
	// so Feishu client plays smooth native typewriter animation without full-card flicker.
	if snap.State == plugin.TurnStateRunning && sameStruct {
		bodyMD := buildTurnBodyMarkdown(snap)
		if err := streamFn(ctx, s.cardID, "final_output", bodyMD, seq); err == nil {
			return nil
		}
		// Fall through to full card update if element content update fails.
		seq, err = s.allocateSeq(ctx)
		if err != nil {
			return err
		}
	}

	cardJSON, err := marshalCard(BuildTurnCardWithOptions(snap, s.plugin.turnCardOptions(ctx, snap)))
	if err != nil {
		return err
	}
	return updateFn(ctx, s.cardID, cardJSON, seq)
}

func (p *Plugin) cardLinkOptions() CardLinkOptions {
	base := strings.TrimSpace(p.cfg.WebURL)
	if base == "" {
		base = strings.TrimSpace(p.cfg.HubURL)
	}
	return CardLinkOptions{
		WebBaseURL:   strings.TrimRight(base, "/"),
		Brand:        p.cfg.Brand,
		LinkOpenMode: NormalizeLinkOpenMode(p.cfg.LinkOpenMode),
	}
}

func (p *Plugin) turnCardOptions(ctx context.Context, snap plugin.TurnCardSnapshot) TurnCardOptions {
	link := p.cardLinkOptions()
	opts := TurnCardOptions{
		WebBaseURL:   link.WebBaseURL,
		Brand:        link.Brand,
		LinkOpenMode: link.LinkOpenMode,
	}
	if snap.State == plugin.TurnStateRunning {
		opts.LoadingImageKey = p.ensureLoadingImageKey(ctx)
	}
	return opts
}

func (p *Plugin) ensureLoadingImageKey(ctx context.Context) string {
	p.mu.Lock()
	if p.loadingImgKey != "" || p.loadingImgTried {
		key := p.loadingImgKey
		p.mu.Unlock()
		return key
	}
	p.loadingImgTried = true
	p.mu.Unlock()

	gifBytes, err := generateSpinnerGIF()
	if err != nil {
		p.logger.Warn("generate spinner gif failed", "err", err)
		return ""
	}
	req := larkim.NewCreateImageReqBuilder().
		Body(larkim.NewCreateImageReqBodyBuilder().
			ImageType("message").
			Image(bytes.NewReader(gifBytes)).
			Build()).
		Build()
	resp, err := p.client.Im.Image.Create(ctx, req)
	if err != nil {
		p.logger.Warn("upload animated spinner gif failed; falling back to static icon", "err", err)
		return ""
	}
	if !resp.Success() || resp.Data == nil || resp.Data.ImageKey == nil {
		p.logger.Warn("upload animated spinner gif rejected by Feishu; falling back to static icon", "code", resp.Code, "msg", resp.Msg)
		return ""
	}
	key := *resp.Data.ImageKey
	p.mu.Lock()
	p.loadingImgKey = key
	p.mu.Unlock()
	p.logger.Info("uploaded animated loading spinner icon", "image_key", key)
	return key
}

func snapshotStructSig(snap plugin.TurnCardSnapshot) string {
	var b strings.Builder
	b.WriteString(string(snap.State))
	b.WriteByte('|')
	b.WriteString(snap.RunID)
	b.WriteByte('|')
	b.WriteString(snap.NodeID)
	b.WriteByte('|')
	b.WriteString(snap.Harness)
	b.WriteByte('|')
	b.WriteString(snap.Model)
	b.WriteByte('|')
	b.WriteString(snap.Phase)
	b.WriteByte('|')
	// Bucket elapsed time to 5s intervals (matching Runtime flushDirtyTurns) so periodic
	// card ticks update "已运行 / 耗时" on CardKit cards without breaking 300ms typewriter streaming.
	if snap.Elapsed >= time.Second {
		fmt.Fprintf(&b, "%d", int(snap.Elapsed/(5*time.Second))+1)
	} else {
		b.WriteByte('0')
	}
	b.WriteByte('|')
	for _, g := range snap.Groups {
		b.WriteString(g.Title)
		b.WriteByte(':')
		b.WriteString(g.Status)
		b.WriteByte('[')
		for _, t := range g.Tools {
			b.WriteString(t.Name)
			b.WriteByte(':')
			b.WriteString(t.Status)
			b.WriteByte(',')
		}
		b.WriteString("];")
	}
	for _, t := range snap.Tools {
		b.WriteString(t.Name)
		b.WriteByte(':')
		b.WriteString(t.Status)
		b.WriteByte(';')
	}
	return b.String()
}

func (p *Plugin) createCardKitEntity(ctx context.Context, cardJSON string) (string, error) {
	req := larkcardkit.NewCreateCardReqBuilder().
		Body(larkcardkit.NewCreateCardReqBodyBuilder().
			Type("card_json").
			Data(cardJSON).
			Build()).
		Build()
	resp, err := p.client.Cardkit.V1.Card.Create(ctx, req)
	if err != nil {
		return "", fmt.Errorf("feishu.cardkit.create: %w", err)
	}
	if !resp.Success() {
		return "", fmt.Errorf("feishu.cardkit.create: code %d: %s", resp.Code, resp.Msg)
	}
	if resp.Data == nil || resp.Data.CardId == nil || *resp.Data.CardId == "" {
		return "", errors.New("feishu.cardkit.create: empty card_id")
	}
	return *resp.Data.CardId, nil
}

func (p *Plugin) streamCardKitElement(ctx context.Context, cardID, elementID, content string, seq int) error {
	req := larkcardkit.NewContentCardElementReqBuilder().
		CardId(cardID).
		ElementId(elementID).
		Body(larkcardkit.NewContentCardElementReqBodyBuilder().
			Content(content).
			Sequence(seq).
			Build()).
		Build()
	resp, err := p.client.Cardkit.V1.CardElement.Content(ctx, req)
	if err != nil {
		return fmt.Errorf("feishu.cardkit.stream(%s/%s): %w", cardID, elementID, err)
	}
	if !resp.Success() {
		return fmt.Errorf("feishu.cardkit.stream(%s/%s): code %d: %s", cardID, elementID, resp.Code, resp.Msg)
	}
	return nil
}

func (p *Plugin) updateCardKitEntity(ctx context.Context, cardID, cardJSON string, seq int) error {
	req := larkcardkit.NewUpdateCardReqBuilder().
		CardId(cardID).
		Body(larkcardkit.NewUpdateCardReqBodyBuilder().
			Card(larkcardkit.NewCardBuilder().
				Type("card_json").
				Data(cardJSON).
				Build()).
			Sequence(seq).
			Build()).
		Build()
	resp, err := p.client.Cardkit.V1.Card.Update(ctx, req)
	if err != nil {
		return fmt.Errorf("feishu.cardkit.update(%s): %w", cardID, err)
	}
	if !resp.Success() {
		return fmt.Errorf("feishu.cardkit.update(%s): code %d: %s", cardID, resp.Code, resp.Msg)
	}
	return nil
}

func (p *Plugin) onMessageReceive(ctx context.Context, event *larkim.P2MessageReceiveV1, sink plugin.InboundSink) error {
	if event == nil || event.Event == nil || event.Event.Message == nil {
		return nil
	}
	msg := event.Event.Message
	msgID := derefStr(msg.MessageId)
	if msgID == "" || p.markSeenDuplicate(msgID) {
		return nil
	}
	// Ignore messages sent by bots to prevent echo loops.
	if event.Event.Sender != nil && derefStr(event.Event.Sender.SenderType) == "app" {
		return nil
	}

	chatID := derefStr(msg.ChatId)
	chatType := derefStr(msg.ChatType)
	threadID := derefStr(msg.ThreadId)
	parentID := derefStr(msg.ParentId)
	rootID := derefStr(msg.RootId)
	mentionedSelf := p.isBotMentioned(msg.Mentions)

	senderOpenID := ""
	if event.Event.Sender != nil && event.Event.Sender.SenderId != nil {
		senderOpenID = strings.TrimSpace(derefStr(event.Event.Sender.SenderId.OpenId))
	}
	target := plugin.ReplyTarget{
		ChatID:           chatID,
		ThreadID:         threadID,
		ReplyToMessageID: msgID,
		ParentMessageID:  parentID,
		RootMessageID:    rootID,
		ChatType:         chatType,
	}

	// Gate BEFORE parsing content, downloading attachments, resolving quotes, or mutating ownerChatID
	// (closes Hole 1, N2, and first-comer ownerChatID hijack).
	dec := sink.AdmitInbound(ctx, plugin.InboundEnvelope{
		Channel:       pluginID,
		MessageID:     msgID,
		Target:        target,
		SenderID:      senderOpenID,
		MentionedSelf: mentionedSelf,
	})
	if !dec.Allow {
		if dec.AutoReply != "" {
			replyText := dec.AutoReply
			go func() {
				replyCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				if err := p.SendText(replyCtx, target, replyText); err != nil {
					p.logger.Warn("send non-owner static reply failed", "message_id", msgID, "err", err)
				}
			}()
		}
		return nil
	}

	// Only update cached ownerChatID when OwnerOpenID is configured AND matches the verified sender.
	cfgOwner := strings.TrimSpace(p.cfg.OwnerOpenID)
	if chatType == "p2p" && chatID != "" && cfgOwner != "" &&
		subtle.ConstantTimeCompare([]byte(senderOpenID), []byte(cfgOwner)) == 1 {
		p.mu.Lock()
		p.ownerChatID = chatID
		p.mu.Unlock()
	}

	msgType := derefStr(msg.MessageType)
	rawContent := derefStr(msg.Content)
	mentions := msg.Mentions

	// Process parsing and message-resource downloads asynchronously so Feishu's 3-second WS event
	// ack never times out while downloading large attachments or dispatching to Hub.
	go func() {
		handleCtx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		parsed := p.extractInboundMessage(handleCtx, msgID, msgType, rawContent, mentions)
		var (
			quoted     *plugin.QuotedMessage
			quotedAtts []plugin.RawInboundAttachment
		)
		if parentID != "" {
			remainingAtts := max(0, maxFeishuInboundAttachments-len(parsed.Attachments))
			var quotedWarnings []string
			quoted, quotedAtts, quotedWarnings = p.resolveQuotedMessage(handleCtx, parentID, chatID, remainingAtts)
			if len(quotedWarnings) > 0 {
				parsed.Warnings = append(parsed.Warnings, quotedWarnings...)
			}
		}
		if parsed.Text == "" && len(parsed.Attachments) == 0 && len(quotedAtts) == 0 && parsed.UnsupportedNotice == "" {
			return
		}
		if parsed.UnsupportedNotice != "" && parsed.Text == "" && len(parsed.Attachments) == 0 && len(quotedAtts) == 0 {
			p.logger.Info("feishu inbound message not dispatched", "message_id", msgID, "msg_type", msgType, "notice", parsed.UnsupportedNotice)
		}
		inbound := plugin.InboundMessage{
			Channel:           pluginID,
			MessageID:         msgID,
			Target:            target,
			SenderID:          senderOpenID,
			SenderName:        p.resolveInboundActorDisplay(handleCtx, msgID, senderOpenID),
			Text:              parsed.Text,
			Quoted:            quoted,
			Attachments:       parsed.Attachments,
			QuotedAttachments: quotedAtts,
			UnsupportedNotice: parsed.UnsupportedNotice,
			Warnings:          parsed.Warnings,
			Mentioned:         mentionedSelf,
			OccurredAt:        time.Now().UTC(),
		}
		if err := sink.HandleMessage(handleCtx, inbound); err != nil {
			p.logger.Warn("handle inbound feishu message failed", "message_id", msgID, "err", err)
		}
	}()
	return nil
}

const nameCacheTTL = 30 * time.Minute

// resolveInboundActorDisplay returns only the sender's display name (never concatenating mutable
// group chat titles into SourceActor, closing Opus N7).
func (p *Plugin) resolveInboundActorDisplay(ctx context.Context, messageID, senderOpenID string) string {
	return p.resolveSenderName(ctx, messageID, senderOpenID)
}

func (p *Plugin) resolveSenderName(ctx context.Context, messageID, openID string) string {
	cacheKey := "u:" + openID
	if openID != "" {
		if cached, ok := p.getCachedName(cacheKey); ok {
			return cached
		}
	}
	if messageID == "" {
		return ""
	}
	lookupCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	resp, err := p.client.Do(lookupCtx, &larkcore.ApiReq{
		HttpMethod:                http.MethodGet,
		ApiPath:                   "/open-apis/im/v1/messages/" + url.PathEscape(messageID) + "?user_id_type=open_id&with_sender_name=true",
		SupportedAccessTokenTypes: []larkcore.AccessTokenType{larkcore.AccessTokenTypeTenant},
	})
	if err != nil {
		p.logger.Debug("resolve feishu sender name failed", "open_id", openID, "err", err)
		return ""
	}
	var payload struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			Items []struct {
				Sender struct {
					Name string `json:"name"`
				} `json:"sender"`
			} `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(resp.RawBody, &payload); err != nil {
		p.logger.Debug("decode feishu sender name response failed", "open_id", openID, "err", err)
		return ""
	}
	if payload.Code != 0 {
		p.logger.Debug("resolve feishu sender name rejected", "open_id", openID, "code", payload.Code, "msg", payload.Msg)
		return ""
	}
	if len(payload.Data.Items) > 0 {
		if name := strings.TrimSpace(payload.Data.Items[0].Sender.Name); name != "" {
			if openID != "" {
				p.putCachedName(cacheKey, name)
			}
			return name
		}
	}
	return ""
}

func (p *Plugin) getCachedName(key string) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if entry, ok := p.nameCache[key]; ok && time.Now().UTC().Before(entry.expiresAt) {
		return entry.name, true
	}
	return "", false
}

func (p *Plugin) putCachedName(key, name string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.nameCache[key] = cachedName{
		name:      name,
		expiresAt: time.Now().UTC().Add(nameCacheTTL),
	}
}

func (p *Plugin) onCardAction(ctx context.Context, event *callback.CardActionTriggerEvent, sink plugin.InboundSink) (*callback.CardActionTriggerResponse, error) {
	if event == nil || event.Event == nil || event.Event.Action == nil {
		return &callback.CardActionTriggerResponse{}, nil
	}
	act := event.Event.Action
	cb := plugin.ActionCallback{
		Channel:  pluginID,
		Action:   mapStr(act.Value, "action"),
		RunID:    mapStr(act.Value, "run_id"),
		MatterID: mapStr(act.Value, "matter_id"),
		GateID:   mapStr(act.Value, "gate_id"),
		Option:   mapStr(act.Value, "option"),
		Comment:  strings.TrimSpace(act.InputValue),
		Values:   act.Value,
	}
	if cb.Comment == "" && act.FormValue != nil {
		cb.Comment = strings.TrimSpace(mapStr(act.FormValue, "note"))
	}
	if event.Event.Operator != nil {
		cb.OperatorID = event.Event.Operator.OpenID
	}
	if event.Event.Context != nil {
		cb.MessageID = event.Event.Context.OpenMessageID
		cb.ChatID = event.Event.Context.OpenChatID
	}

	res, err := sink.HandleAction(ctx, cb)
	if err != nil {
		return &callback.CardActionTriggerResponse{
			Toast: &callback.Toast{
				Type:    "error",
				Content: err.Error(),
			},
		}, nil
	}

	out := &callback.CardActionTriggerResponse{}
	if res.ToastText != "" {
		toastType := res.ToastType
		if toastType == "" {
			toastType = "info"
		}
		out.Toast = &callback.Toast{
			Type:    toastType,
			Content: res.ToastText,
		}
	}
	if res.GateUpdated != nil {
		out.Card = &callback.Card{
			Type: "raw",
			Data: BuildResolvedGateCard(*res.GateUpdated),
		}
	}
	return out, nil
}

func (p *Plugin) sendInteractiveCard(ctx context.Context, target plugin.ReplyTarget, cardJSON string) (string, error) {
	return p.sendMessage(ctx, target, larkim.MsgTypeInteractive, cardJSON)
}

func (p *Plugin) sendMessage(ctx context.Context, target plugin.ReplyTarget, msgType, contentJSON string) (string, error) {
	// Quote-reply to the originating message in both P2P and group/topic chats so interleaved
	// conversations remain clearly linked; fall back to Create if the parent message was recalled.
	if target.ReplyToMessageID != "" {
		req := larkim.NewReplyMessageReqBuilder().
			MessageId(target.ReplyToMessageID).
			Body(larkim.NewReplyMessageReqBodyBuilder().
				MsgType(msgType).
				Content(contentJSON).
				ReplyInThread(target.ThreadID != "").
				Build()).
			Build()
		resp, err := p.client.Im.Message.Reply(ctx, req)
		if err == nil && resp.Success() {
			if resp.Data != nil && resp.Data.MessageId != nil {
				return *resp.Data.MessageId, nil
			}
			return "", nil
		}
		if target.ChatID == "" {
			if err != nil {
				return "", fmt.Errorf("feishu.reply_%s: %w", msgType, err)
			}
			return "", fmt.Errorf("feishu.reply_%s: code %d: %s", msgType, resp.Code, resp.Msg)
		}
		if err != nil {
			p.logger.Warn("feishu reply failed, falling back to direct create", "reply_to", target.ReplyToMessageID, "msg_type", msgType, "err", err)
		} else {
			p.logger.Warn("feishu reply rejected, falling back to direct create", "reply_to", target.ReplyToMessageID, "msg_type", msgType, "code", resp.Code, "msg", resp.Msg)
		}
	}

	receiveIDType := "chat_id"
	receiveID := target.ChatID
	if strings.HasPrefix(receiveID, "open_id:") {
		receiveIDType = "open_id"
		receiveID = strings.TrimPrefix(receiveID, "open_id:")
	}
	if receiveID == "" {
		return "", fmt.Errorf("feishu.send_%s: empty target chat_id/open_id", msgType)
	}
	req := larkim.NewCreateMessageReqBuilder().
		ReceiveIdType(receiveIDType).
		Body(larkim.NewCreateMessageReqBodyBuilder().
			ReceiveId(receiveID).
			MsgType(msgType).
			Content(contentJSON).
			Build()).
		Build()
	resp, err := p.client.Im.Message.Create(ctx, req)
	if err != nil {
		return "", fmt.Errorf("feishu.create_%s: %w", msgType, err)
	}
	if !resp.Success() {
		return "", fmt.Errorf("feishu.create_%s: code %d: %s", msgType, resp.Code, resp.Msg)
	}
	if resp.Data != nil && resp.Data.MessageId != nil {
		return *resp.Data.MessageId, nil
	}
	return "", nil
}

func (p *Plugin) patchCard(ctx context.Context, messageID, cardJSON string) error {
	if messageID == "" {
		return errors.New("feishu.patch_card: empty message_id")
	}
	req := larkim.NewPatchMessageReqBuilder().
		MessageId(messageID).
		Body(larkim.NewPatchMessageReqBodyBuilder().
			Content(cardJSON).
			Build()).
		Build()
	resp, err := p.client.Im.Message.Patch(ctx, req)
	if err != nil {
		return fmt.Errorf("feishu.patch_card(%s): %w", messageID, err)
	}
	if !resp.Success() {
		return fmt.Errorf("feishu.patch_card(%s): code %d: %s", messageID, resp.Code, resp.Msg)
	}
	return nil
}

func (p *Plugin) markSeenDuplicate(msgID string) bool {
	now := time.Now().UTC()
	p.mu.Lock()
	defer p.mu.Unlock()
	if ts, ok := p.seenMsgs[msgID]; ok && now.Sub(ts) < seenMessageTTL {
		return true
	}
	if len(p.seenMsgs) >= seenMessageMaxCount {
		for k, ts := range p.seenMsgs {
			if now.Sub(ts) >= seenMessageTTL {
				delete(p.seenMsgs, k)
			}
		}
	}
	p.seenMsgs[msgID] = now
	return false
}

func extractFeishuMessageText(msgType, rawContent string, mentions []*larkim.MentionEvent) string {
	var text string
	switch msgType {
	case "text":
		var body struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal([]byte(rawContent), &body); err == nil {
			text = body.Text
		}
	case "post":
		text = extractPostPlainText(rawContent)
	default:
		return ""
	}
	for _, m := range mentions {
		if m != nil && m.Key != nil && *m.Key != "" {
			text = strings.ReplaceAll(text, *m.Key, "")
		}
	}
	return strings.TrimSpace(text)
}

func extractPostPlainText(rawContent string) string {
	var post map[string]any
	if err := json.Unmarshal([]byte(rawContent), &post); err != nil {
		return ""
	}
	// Feishu post content may be either {"title":...,"content":[...]} or {"zh_cn":{"title":...,"content":[...]}}.
	body := post
	if _, hasContent := post["content"]; !hasContent {
		for _, v := range post {
			if nested, ok := v.(map[string]any); ok {
				if _, ok := nested["content"]; ok {
					body = nested
					break
				}
			}
		}
	}
	var sb strings.Builder
	if title, ok := body["title"].(string); ok && strings.TrimSpace(title) != "" {
		sb.WriteString(strings.TrimSpace(title))
		sb.WriteByte('\n')
	}
	if rows, ok := body["content"].([]any); ok {
		for _, row := range rows {
			items, ok := row.([]any)
			if !ok {
				continue
			}
			for _, item := range items {
				m, ok := item.(map[string]any)
				if !ok {
					continue
				}
				if t, ok := m["text"].(string); ok {
					sb.WriteString(t)
				}
			}
			sb.WriteByte('\n')
		}
	}
	return strings.TrimSpace(sb.String())
}

func marshalCard(card map[string]any) (string, error) {
	raw, err := json.Marshal(card)
	if err != nil {
		return "", fmt.Errorf("feishu.marshal_card: %w", err)
	}
	return string(raw), nil
}

func derefStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func mapStr(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	if s, ok := m[key].(string); ok {
		return s
	}
	return ""
}
