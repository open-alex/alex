package main

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/open-alex/alex/bridges/feishu"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/vault"
	"github.com/open-alex/alex/pkg/plugin"
)

const (
	wizardMaxSessions = 64
	restartMinBackoff = 2 * time.Second
	restartMaxBackoff = 45 * time.Second
)

// builtInChannelHost hosts built-in private channel plugins compiled into the alex single binary
// strictly through the pkg/plugin.ChannelPlugin + pkg/plugin.Runtime contracts.
// Because it resides in cmd/alex (the composition root), internal/** stays free of bridge/SDK imports.
type channelSecretStore interface {
	domain.SecretStore
	ResolveSecret(ctx context.Context, scope domain.AuthScope, spaceID, name string) ([]byte, error)
}

type builtInChannelHost struct {
	alexHome       string
	internalHubURL string
	store          domain.Store
	auth           *vault.AuthService
	secrets        channelSecretStore
	registry       *plugin.Registry
	logger         *slog.Logger
	descriptors    map[string]domain.ChannelPluginDescriptor

	parentMu      sync.RWMutex // guards parentCtx and defaultWebURL
	parentCtx     context.Context
	defaultWebURL string

	mu      sync.Mutex // guards runners and wizards (never held across network/DB I/O)
	runners map[string]*managedChannelRunner
	wizards map[string]*pendingWizard
}

type managedChannelRunner struct {
	instanceID string
	cancel     context.CancelFunc
	done       chan struct{}

	mu            sync.RWMutex // guards live status fields
	runtime       *plugin.Runtime
	status        domain.ChannelStatus
	lastError     string
	lastHeartbeat *time.Time
}

type pendingWizard struct {
	pluginID  string
	expiresAt time.Time
	feishu    *feishu.RegistrationSession
}

func newBuiltInChannelHost(
	alexHome string,
	listenAddr string,
	defaultWebURL string,
	store domain.Store,
	auth *vault.AuthService,
	secrets channelSecretStore,
	logger *slog.Logger,
) (*builtInChannelHost, error) {
	reg, err := defaultPluginRegistry()
	if err != nil {
		return nil, err
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &builtInChannelHost{
		alexHome:       alexHome,
		internalHubURL: loopbackHubURLFromListen(listenAddr),
		defaultWebURL:  strings.TrimRight(strings.TrimSpace(defaultWebURL), "/"),
		store:          store,
		auth:           auth,
		secrets:        secrets,
		registry:       reg,
		logger:         logger.With("component", "channel_host"),
		descriptors: map[string]domain.ChannelPluginDescriptor{
			"feishu": feishuPluginDescriptor(),
		},
		runners: make(map[string]*managedChannelRunner),
		wizards: make(map[string]*pendingWizard),
	}, nil
}

func loopbackHubURLFromListen(listenAddr string) string {
	_, port, err := net.SplitHostPort(strings.TrimSpace(listenAddr))
	if err != nil || port == "" {
		return defaultHubURL
	}
	return "http://127.0.0.1:" + port
}

func feishuPluginDescriptor() domain.ChannelPluginDescriptor {
	return domain.ChannelPluginDescriptor{
		ID:             "feishu",
		Name:           "Feishu / Lark (OpenLark Built-in)",
		Version:        "0.3.0",
		Description:    "Built-in OpenLark WebSocket long-connection plugin with Schema 2.0 streaming trace cards and one-click bot registration.",
		Builtin:        true,
		SupportsWizard: true,
		Capabilities:   []string{"markdown", "interactive_cards", "streaming_updates", "threads", "reactions", "user_oauth"},
		Fields: []domain.ChannelFieldSpec{
			{
				Key:      "brand",
				Label:    "租户版本",
				Kind:     "select",
				Required: true,
				Default:  "feishu",
				Options: []domain.ChannelFieldOption{
					{Value: "feishu", Label: "飞书（国内版 open.feishu.cn）"},
					{Value: "lark", Label: "Lark（国际版 open.larksuite.com）"},
				},
			},
			{Key: "app_id", Label: "App ID", Kind: "text", Required: true, Placeholder: "cli_xxxxxxxxxxxxxxxx"},
			{Key: "app_secret", Label: "App Secret", Kind: "secret", Required: true, Placeholder: "加密存入 Vault，仅写不读"},
			{Key: "owner_open_id", Label: "Owner Open ID", Kind: "text", Required: true, Placeholder: "ou_...（必填，用于核验主人身份与审批归属；留空将拒收全部入站消息）", Description: "仅允许该飞书 open_id 触发主人能力与审批；留空将进入未配对锁定状态（fail-closed）。"},
			{Key: "default_space_id", Label: "默认 Space", Kind: "text", Default: "", Placeholder: "留空使用当前默认空间，例如 default / homelab"},
			{Key: "default_harness", Label: "默认 Harness", Kind: "text", Default: "agy", Placeholder: "agy / codex / claude-code"},
			{Key: "default_model", Label: "默认模型", Kind: "text", Placeholder: "留空跟随 Harness 默认"},
			{Key: "default_workdir", Label: "默认工作目录", Kind: "text", Placeholder: "可选，派单默认目录"},
			{Key: "web_url", Label: "卡片详情链接前缀", Kind: "text", Placeholder: "留空沿用 Hub 对外 Web 地址"},
			{
				Key:      "link_open_mode",
				Label:    "内置链接打开方式",
				Kind:     "select",
				Required: false,
				Default:  "sidebar-semi",
				Options: []domain.ChannelFieldOption{
					{Value: "sidebar-semi", Label: "飞书侧边栏半屏打开（推荐，不中断对话）"},
					{Value: "window", Label: "飞书独立窗口打开"},
					{Value: "external", Label: "系统默认浏览器打开"},
				},
			},
			{
				Key:      "p2p_mode",
				Label:    "私聊对话路由",
				Kind:     "select",
				Required: false,
				Default:  "dedicated",
				Options: []domain.ChannelFieldOption{
					{Value: "dedicated", Label: "该 Bot 独立常驻私聊线程（默认，一号一会话）"},
					{Value: "main", Label: "直连 Space 主对话（与 Web 主对话框合流）"},
				},
			},
			{Key: "mirror_web_turns", Label: "同步回显在 Web 端向该会话发出的回复到此 Bot", Kind: "bool", Default: "false"},
			{Key: "show_process", Label: "默认展示思考与工具过程", Kind: "bool", Default: "false"},
			{Key: "require_group_mention", Label: "群聊必须 @Bot 才响应", Kind: "bool", Default: "true"},
			{Key: "receive_unbound_gates", Label: "接收 Web/告警等未绑定审批推送", Kind: "bool", Default: "false"},
		},
	}
}

func (h *builtInChannelHost) SetDefaultWebURL(webURL string) {
	h.parentMu.Lock()
	h.defaultWebURL = strings.TrimRight(strings.TrimSpace(webURL), "/")
	h.parentMu.Unlock()
}

func (h *builtInChannelHost) getDefaultWebURL() string {
	h.parentMu.RLock()
	defer h.parentMu.RUnlock()
	return h.defaultWebURL
}

func (h *builtInChannelHost) ListPlugins() []domain.ChannelPluginDescriptor {
	ids := h.registry.IDs()
	out := make([]domain.ChannelPluginDescriptor, 0, len(ids))
	for _, id := range ids {
		if d, ok := h.descriptors[id]; ok {
			out = append(out, d)
			continue
		}
		out = append(out, domain.ChannelPluginDescriptor{
			ID:      id,
			Name:    id,
			Version: "0.1.0",
			Builtin: true,
		})
	}
	return out
}

func (h *builtInChannelHost) HasPlugin(pluginID string) bool {
	_, ok := h.descriptors[strings.ToLower(strings.TrimSpace(pluginID))]
	return ok
}

func (h *builtInChannelHost) PluginIcon(pluginID, variant string) (string, []byte, bool) {
	m, ok := h.registry.Manifest(strings.ToLower(strings.TrimSpace(pluginID)))
	if !ok {
		return "", nil, false
	}
	raw, ok := m.Icons.Resolve(strings.ToLower(strings.TrimSpace(variant)))
	if !ok {
		return "", nil, false
	}
	return "image/svg+xml", raw, true
}

func (h *builtInChannelHost) InstanceIconVariant(pluginID string, cfg map[string]any) string {
	m, ok := h.registry.Manifest(strings.ToLower(strings.TrimSpace(pluginID)))
	if !ok || m.Icons.VariantSelector == nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(m.Icons.VariantSelector(cfg)))
}

func (h *builtInChannelHost) SecretKeys(pluginID string) []string {
	d, ok := h.descriptors[strings.ToLower(strings.TrimSpace(pluginID))]
	if !ok {
		return nil
	}
	var keys []string
	for _, f := range d.Fields {
		if f.Kind == "secret" {
			keys = append(keys, f.Key)
		}
	}
	return keys
}

func (h *builtInChannelHost) LiveStats(instanceID string) (domain.ChannelLiveStats, bool) {
	h.mu.Lock()
	runner := h.runners[instanceID]
	h.mu.Unlock()
	if runner == nil {
		return domain.ChannelLiveStats{}, false
	}
	runner.mu.RLock()
	defer runner.mu.RUnlock()
	bindings := 0
	if runner.runtime != nil {
		bindings = runner.runtime.BindingCount()
	}
	return domain.ChannelLiveStats{
		Status:        runner.status,
		LastError:     runner.lastError,
		BindingCount:  bindings,
		LastHeartbeat: runner.lastHeartbeat,
	}, true
}

// StartAll launches every enabled managed built-in channel instance stored in SQLite.
func (h *builtInChannelHost) StartAll(ctx context.Context, scope domain.AuthScope) {
	h.parentMu.Lock()
	h.parentCtx = ctx
	h.parentMu.Unlock()

	items, err := h.store.Channels().ListChannelInstances(ctx, scope)
	if err != nil {
		h.logger.Error("list channel instances on startup failed", "err", err)
		return
	}
	for _, inst := range items {
		if inst.Mode != domain.ChannelModeManaged || !inst.Enabled {
			continue
		}
		if syncErr := h.SyncInstance(ctx, inst); syncErr != nil {
			h.logger.Warn("auto-start managed channel failed",
				"plugin", inst.PluginID, "instance_key", inst.InstanceKey, "err", syncErr)
			if uErr := h.store.Channels().UpdateChannelRuntimeState(ctx, scope, inst.ID, domain.ChannelStatusError, syncErr.Error(), nil); uErr != nil {
				h.logger.Warn("record startup channel error failed", "instance_id", inst.ID, "err", uErr)
			}
		}
	}
}

// StopAll gracefully stops every running managed built-in plugin and waits for exit.
func (h *builtInChannelHost) StopAll() {
	h.mu.Lock()
	runners := make([]*managedChannelRunner, 0, len(h.runners))
	for id, r := range h.runners {
		runners = append(runners, r)
		delete(h.runners, id)
	}
	h.mu.Unlock()

	for _, r := range runners {
		r.cancel()
	}
	for _, r := range runners {
		select {
		case <-r.done:
		case <-time.After(4 * time.Second):
			h.logger.Warn("timed out waiting for channel runner shutdown", "instance_id", r.instanceID)
		}
	}
}

func (h *builtInChannelHost) StopInstance(_ context.Context, instanceID string) error {
	h.mu.Lock()
	runner := h.runners[instanceID]
	delete(h.runners, instanceID)
	h.mu.Unlock()
	if runner == nil {
		return nil
	}
	runner.cancel()
	select {
	case <-runner.done:
	case <-time.After(4 * time.Second):
		h.logger.Warn("channel runner stop wait timed out", "instance_id", instanceID)
	}
	return nil
}

func (h *builtInChannelHost) SyncInstance(ctx context.Context, inst domain.ChannelInstance) error {
	if err := h.StopInstance(ctx, inst.ID); err != nil {
		return err
	}
	if inst.Mode != domain.ChannelModeManaged || !inst.Enabled {
		return nil
	}
	scope := domain.AuthScope{TenantID: inst.TenantID, UserID: inst.OwnerUserID}
	rawCfg, err := h.buildFactoryConfig(ctx, scope, inst)
	if err != nil {
		return err
	}
	chPlugin, err := h.registry.Create(inst.PluginID, rawCfg)
	if err != nil {
		return fmt.Errorf("build plugin %s/%s: %w", inst.PluginID, inst.InstanceKey, err)
	}
	hubToken, err := h.ensureManagedHubToken(ctx, scope, inst)
	if err != nil {
		return err
	}
	webURL := strings.TrimRight(cfgString(rawCfg, "web_url"), "/")
	if webURL == "" {
		webURL = h.getDefaultWebURL()
	}
	if webURL == "" {
		webURL = h.internalHubURL
	}
	showProc := cfgBoolDefault(rawCfg, "show_process", false)
	mirrorWeb := cfgBoolDefault(rawCfg, "mirror_web_turns", false)
	recvUnbound := cfgBoolDefault(rawCfg, "receive_unbound_gates", false)
	reqGroupMention := cfgBoolDefault(rawCfg, "require_group_mention", true)
	ownerExternalID := strings.TrimSpace(inst.OwnerExternalID)
	if ownerExternalID == "" {
		ownerExternalID = cfgString(rawCfg, "owner_open_id")
	}
	instLogger := h.logger.With("plugin", inst.PluginID, "instance", inst.InstanceKey, "instance_id", inst.ID)
	hubClient := plugin.NewHubClient(h.internalHubURL, hubToken)
	rt, err := plugin.NewRuntime(hubClient, chPlugin, plugin.RuntimeConfig{
		InstanceKey:         inst.InstanceKey,
		DisplayName:         inst.DisplayName,
		MaskID:              inst.MaskID,
		OwnerExternalID:     ownerExternalID,
		AccessPolicy:        string(domain.NormalizeChannelAccessPolicy(inst.AccessPolicy)),
		NonOwnerReplyText:   strings.TrimSpace(inst.NonOwnerReplyText),
		RequireGroupMention: &reqGroupMention,
		DefaultSpaceID:      cfgString(rawCfg, "default_space_id"),
		DefaultHarness:      cfgString(rawCfg, "default_harness"),
		DefaultModel:        cfgString(rawCfg, "default_model"),
		DefaultWorkdir:      cfgString(rawCfg, "default_workdir"),
		P2PMode:             cfgString(rawCfg, "p2p_mode"),
		MirrorWebTurns:      mirrorWeb,
		HideProcess:         !showProc,
		ReceiveUnboundGates: &recvUnbound,
		WebBaseURL:          webURL,
		Logger:              instLogger,
	})
	if err != nil {
		return err
	}

	h.parentMu.RLock()
	baseCtx := h.parentCtx
	h.parentMu.RUnlock()
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	runCtx, cancel := context.WithCancel(baseCtx)
	now := time.Now().UTC()
	runner := &managedChannelRunner{
		instanceID:    inst.ID,
		cancel:        cancel,
		done:          make(chan struct{}),
		runtime:       rt,
		status:        domain.ChannelStatusStarting,
		lastHeartbeat: &now,
	}
	h.mu.Lock()
	h.runners[inst.ID] = runner
	h.mu.Unlock()

	h.setRunnerState(scope, runner, domain.ChannelStatusStarting, "")
	go h.superviseRunner(runCtx, scope, inst, runner, rt, instLogger)
	return nil
}

func (h *builtInChannelHost) superviseRunner(
	ctx context.Context,
	scope domain.AuthScope,
	inst domain.ChannelInstance,
	runner *managedChannelRunner,
	rt *plugin.Runtime,
	logger *slog.Logger,
) {
	defer close(runner.done)
	defer func() {
		if closeErr := rt.Close(); closeErr != nil {
			logger.Warn("close plugin runtime failed", "err", closeErr)
		}
	}()

	backoff := restartMinBackoff
	for {
		if ctx.Err() != nil {
			h.setRunnerState(scope, runner, domain.ChannelStatusStopped, "")
			return
		}
		h.setRunnerState(scope, runner, domain.ChannelStatusConnected, "")
		logger.Info("built-in channel plugin instance running", "display_name", inst.DisplayName)

		runErr := runSafely(ctx, rt)
		if ctx.Err() != nil || errors.Is(runErr, context.Canceled) {
			h.setRunnerState(scope, runner, domain.ChannelStatusStopped, "")
			return
		}
		msg := "plugin exited unexpectedly"
		if runErr != nil {
			msg = runErr.Error()
		}
		logger.Warn("built-in channel plugin exited, restarting", "err", msg, "backoff", backoff)
		h.setRunnerState(scope, runner, domain.ChannelStatusError, msg)

		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			h.setRunnerState(scope, runner, domain.ChannelStatusStopped, "")
			return
		case <-timer.C:
		}
		backoff = min(backoff*2, restartMaxBackoff)
	}
}

func runSafely(ctx context.Context, rt *plugin.Runtime) (retErr error) {
	defer func() {
		if rec := recover(); rec != nil {
			retErr = fmt.Errorf("plugin panic recovered: %v", rec)
		}
	}()
	return rt.Run(ctx)
}

func (h *builtInChannelHost) setRunnerState(scope domain.AuthScope, r *managedChannelRunner, status domain.ChannelStatus, lastErr string) {
	now := time.Now().UTC()
	r.mu.Lock()
	r.status = status
	r.lastError = lastErr
	r.lastHeartbeat = &now
	r.mu.Unlock()

	dbCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := h.store.Channels().UpdateChannelRuntimeState(dbCtx, scope, r.instanceID, status, lastErr, &now); err != nil {
		if !errors.Is(err, domain.ErrNotFound) {
			h.logger.Debug("persist channel runtime state failed", "instance_id", r.instanceID, "err", err)
		}
	}
}

func (h *builtInChannelHost) buildFactoryConfig(ctx context.Context, scope domain.AuthScope, inst domain.ChannelInstance) (map[string]any, error) {
	raw := make(map[string]any)
	if len(inst.ConfigJSON) > 0 {
		if err := json.Unmarshal(inst.ConfigJSON, &raw); err != nil {
			return nil, fmt.Errorf("parse config_json: %w", err)
		}
	}
	if h.secrets != nil {
		for _, secretKey := range h.SecretKeys(inst.PluginID) {
			secName := domain.ChannelSecretName(inst.PluginID, inst.InstanceKey, secretKey)
			plain, err := h.secrets.ResolveSecret(ctx, scope, domain.ReservedChannelSecretSpace, secName)
			if err == nil && len(plain) > 0 {
				raw[secretKey] = string(plain)
			}
		}
	}
	if ownerExt := strings.TrimSpace(inst.OwnerExternalID); ownerExt != "" && inst.PluginID == "feishu" {
		raw["owner_open_id"] = ownerExt
	}
	if cfgString(raw, "web_url") == "" {
		if pub := h.getDefaultWebURL(); pub != "" {
			raw["web_url"] = pub
		} else if h.internalHubURL != "" {
			raw["web_url"] = h.internalHubURL
		}
	}
	if cfgString(raw, "link_open_mode") == "" {
		raw["link_open_mode"] = feishu.LinkOpenSidebarSemi
	}
	return raw, nil
}

func (h *builtInChannelHost) ensureManagedHubToken(ctx context.Context, scope domain.AuthScope, inst domain.ChannelInstance) (string, error) {
	if h.secrets == nil {
		return "", errors.New("vault secret store unavailable")
	}
	secName := domain.ChannelSecretName(inst.PluginID, inst.InstanceKey, domain.ChannelHubTokenSecretKey)
	if plain, err := h.secrets.ResolveSecret(ctx, scope, domain.ReservedChannelSecretSpace, secName); err == nil && len(plain) > 0 {
		if rec, authErr := h.auth.AuthenticateBearerRecord(ctx, string(plain)); authErr == nil {
			if strings.TrimSpace(inst.HubTokenID) != rec.ID {
				inst.HubTokenID = rec.ID
				inst.UpdatedAt = time.Now().UTC()
				if uErr := h.store.Channels().UpdateChannelInstance(ctx, scope, inst); uErr != nil {
					h.logger.Warn("sync managed bridge hub_token_id failed", "instance_id", inst.ID, "err", uErr)
				}
			}
			return string(plain), nil
		}
	}
	tokName := fmt.Sprintf("bridge:%s:%s", inst.PluginID, inst.InstanceKey)
	issued, err := h.auth.CreateAccessToken(ctx, scope, tokName, []string{vault.ScopeAPIFull}, 0)
	if err != nil {
		return "", err
	}
	if err := h.secrets.PutSecret(ctx, scope, domain.ReservedChannelSecretSpace, secName, "managed bridge hub token", []byte(issued.Token)); err != nil {
		return "", err
	}
	inst.HubTokenID = issued.Record.ID
	inst.UpdatedAt = time.Now().UTC()
	if err := h.store.Channels().UpdateChannelInstance(ctx, scope, inst); err != nil {
		return "", err
	}
	return issued.Token, nil
}

func (h *builtInChannelHost) TestInstance(ctx context.Context, inst domain.ChannelInstance, sendPreview bool, targetOpenID string) (domain.ChannelTestResult, error) {
	scope := domain.AuthScope{TenantID: inst.TenantID, UserID: inst.OwnerUserID}
	rawCfg, err := h.buildFactoryConfig(ctx, scope, inst)
	if err != nil {
		return domain.ChannelTestResult{}, err
	}
	switch inst.PluginID {
	case "feishu":
		p, err := feishu.NewPlugin(feishu.Config{
			AppID:               cfgString(rawCfg, "app_id"),
			AppSecret:           cfgString(rawCfg, "app_secret"),
			Brand:               cfgString(rawCfg, "brand"),
			OwnerOpenID:         cfgString(rawCfg, "owner_open_id"),
			OwnerChatID:         cfgString(rawCfg, "owner_chat_id"),
			HubURL:              h.getDefaultWebURL(),
			WebURL:              cfgString(rawCfg, "web_url"),
			LinkOpenMode:        cfgString(rawCfg, "link_open_mode"),
			RequireGroupMention: cfgBoolDefault(rawCfg, "require_group_mention", true),
		}, h.logger)
		if err != nil {
			return domain.ChannelTestResult{OK: false, Detail: err.Error()}, nil
		}
		verifyCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		info, infoErr := p.FetchBotInfo(verifyCtx)
		if infoErr != nil {
			return domain.ChannelTestResult{OK: false, Detail: infoErr.Error()}, nil
		}
		res := domain.ChannelTestResult{
			OK:        true,
			BotName:   info.AppName,
			BotOpenID: info.OpenID,
			Detail:    fmt.Sprintf("已验证机器人 %s (%s)", info.AppName, info.OpenID),
		}
		recipient := strings.TrimSpace(targetOpenID)
		if recipient == "" {
			recipient = cfgString(rawCfg, "owner_open_id")
		}
		if sendPreview && recipient != "" {
			mid, mErr := p.SendPreviewCard(verifyCtx, recipient)
			if mErr != nil {
				res.Detail = fmt.Sprintf("凭据有效（%s），但测试卡片发送失败：%v", info.AppName, mErr)
				return res, nil
			}
			res.MessageID = mid
			res.Detail = fmt.Sprintf("凭据有效（%s），测试预览卡已发送 (%s)", info.AppName, mid)
		}
		return res, nil
	default:
		return domain.ChannelTestResult{}, fmt.Errorf("test not supported for plugin %q", inst.PluginID)
	}
}

func (h *builtInChannelHost) StartWizard(ctx context.Context, pluginID, botName string) (domain.ChannelWizardSession, error) {
	if pluginID != "feishu" {
		return domain.ChannelWizardSession{}, fmt.Errorf("plugin %q does not support one-click wizard", pluginID)
	}
	sess, err := feishu.StartAlexBotRegistration(ctx, botName)
	if err != nil {
		return domain.ChannelWizardSession{}, err
	}
	id := domain.NewID()
	exp := time.Now().UTC().Add(sess.ExpiresIn)
	userCode := ""
	if parsed, pErr := url.Parse(sess.QRURL); pErr == nil {
		userCode = parsed.Query().Get("user_code")
	}
	intervalSec := max(int(sess.Interval.Seconds()), 3)

	h.mu.Lock()
	now := time.Now().UTC()
	for k, w := range h.wizards {
		if now.After(w.expiresAt) {
			delete(h.wizards, k)
		}
	}
	if len(h.wizards) >= wizardMaxSessions {
		h.mu.Unlock()
		return domain.ChannelWizardSession{}, errors.New("too many active wizard sessions; retry later")
	}
	h.wizards[id] = &pendingWizard{pluginID: pluginID, expiresAt: exp, feishu: sess}
	h.mu.Unlock()

	return domain.ChannelWizardSession{
		SessionID:   id,
		PluginID:    pluginID,
		CreateURL:   sess.QRURL,
		UserCode:    userCode,
		ExpiresAt:   exp,
		IntervalSec: intervalSec,
	}, nil
}

func (h *builtInChannelHost) PollWizard(ctx context.Context, pluginID, sessionID string) (domain.ChannelWizardPollResult, error) {
	h.mu.Lock()
	w := h.wizards[sessionID]
	h.mu.Unlock()
	if w == nil || w.pluginID != pluginID {
		return domain.ChannelWizardPollResult{}, fmt.Errorf("wizard session %q: %w", sessionID, domain.ErrNotFound)
	}
	if time.Now().UTC().After(w.expiresAt) {
		h.mu.Lock()
		delete(h.wizards, sessionID)
		h.mu.Unlock()
		return domain.ChannelWizardPollResult{Status: "expired", Message: "创建链接已过期，请重新生成"}, nil
	}
	status, regRes, err := w.feishu.PollOnce(ctx)
	if err != nil {
		return domain.ChannelWizardPollResult{Status: "error", Message: err.Error()}, nil
	}
	switch status {
	case "pending":
		return domain.ChannelWizardPollResult{Status: "pending", Message: "等待你在飞书中确认创建机器人…"}, nil
	case "expired":
		h.mu.Lock()
		delete(h.wizards, sessionID)
		h.mu.Unlock()
		return domain.ChannelWizardPollResult{Status: "expired", Message: "创建链接已过期，请重新生成"}, nil
	case "denied":
		h.mu.Lock()
		delete(h.wizards, sessionID)
		h.mu.Unlock()
		return domain.ChannelWizardPollResult{Status: "error", Message: "已取消机器人创建"}, nil
	case "completed":
		h.mu.Lock()
		delete(h.wizards, sessionID)
		h.mu.Unlock()
		botName := ""
		botOpenID := ""
		if p, pErr := feishu.NewPlugin(feishu.Config{
			AppID:     regRes.AppID,
			AppSecret: regRes.AppSecret,
			Brand:     regRes.TenantBrand,
		}, h.logger); pErr == nil {
			infoCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			if info, iErr := p.FetchBotInfo(infoCtx); iErr == nil {
				botName = info.AppName
				botOpenID = info.OpenID
			}
		}
		return domain.ChannelWizardPollResult{
			Status:    "completed",
			Message:   "机器人已创建并安全加密写入 Vault",
			BotName:   botName,
			BotOpenID: botOpenID,
			Config: map[string]any{
				"app_id":        regRes.AppID,
				"brand":         regRes.TenantBrand,
				"owner_open_id": regRes.OwnerOpenID,
			},
			Secrets: map[string]string{
				"app_secret": regRes.AppSecret,
			},
		}, nil
	default:
		return domain.ChannelWizardPollResult{Status: "pending"}, nil
	}
}

func cfgString(m map[string]any, key string) string {
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(s)
}

func cfgBoolDefault(m map[string]any, key string, def bool) bool {
	v, ok := m[key]
	if !ok || v == nil {
		return def
	}
	switch t := v.(type) {
	case bool:
		return t
	case string:
		lower := strings.ToLower(strings.TrimSpace(t))
		if lower == "true" || lower == "1" {
			return true
		}
		if lower == "false" || lower == "0" {
			return false
		}
	}
	return def
}
