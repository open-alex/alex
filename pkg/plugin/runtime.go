package plugin

import (
	"context"
	"crypto/subtle"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sync/errgroup"
)

const (
	defaultCardFlushInterval     = 300 * time.Millisecond
	defaultReconcileInterval     = 60 * time.Second
	defaultReconcileRetryInitial = 1 * time.Second
	defaultReconcileRetryMax     = 30 * time.Second
	nonOwnerReplyCooldown        = 24 * time.Hour
	maxTrackedNonOwnerSenders    = 512
)

// RuntimeConfig configures the generic Bridge Runtime.
type RuntimeConfig struct {
	InstanceKey         string // optional instance identifier (e.g. "personal", "work") for multi-bot isolation
	DisplayName         string // human-readable instance label used as title only when p2p_mode == "dedicated"
	MaskID              string // optional ChannelMask ID worn by this channel instance (empty = unmasked Alex)
	OwnerExternalID     string // platform-verified Owner ID on this external channel; empty = unpaired (fail-closed)
	IsSystemDefault     bool   // true when this single instance is Hub's System Default Notification Bot
	AccessPolicy        string // "owner_only" (default) | "whitelist_assistant"
	NonOwnerReplyText   string // optional static notice sent at most once per 24h per non-owner sender (empty = silent drop)
	RequireGroupMention *bool  // defaults to true; in groups require explicit @self or existing owner-bound topic thread
	DefaultSpaceID      string
	DefaultHarness      string
	DefaultModel        string
	DefaultWorkdir      string
	P2PMode             string // "dedicated" (default, one persistent thread per bot) | "main" (merges into the Space main Thread)
	MirrorWebTurns      bool   // when true, mirror Web-originated turns on threads bound to this instance
	HideProcess         bool   // when true, default to direct final-result replies without thinking/tool trace cards
	ReceiveUnboundGates *bool  // when true, escalate unbound Gates (e.g. Web/alert) to DefaultOwnerTarget
	WebBaseURL          string
	CardFlushInterval   time.Duration
	ReconcileInterval   time.Duration
	Logger              *slog.Logger
}

// SessionBinding is the runtime's in-memory view of a Hub-persisted ChannelBinding.
// Hub SQLite is the single source of truth; no local bindings.json file is read or written.
type SessionBinding struct {
	SessionKey         string      `json:"session_key"`
	Target             ReplyTarget `json:"target"`
	ThreadID           string      `json:"thread_id"`
	ThreadKind         string      `json:"thread_kind"`
	MatterID           string      `json:"matter_id,omitempty"`
	Title              string      `json:"title,omitempty"`
	Harness            string      `json:"harness,omitempty"`
	Model              string      `json:"model,omitempty"`
	ShowProcess        *bool       `json:"show_process,omitempty"`
	MultiThreadEnabled *bool       `json:"multi_thread_enabled,omitempty"`
	ActiveRunID        string      `json:"active_run_id,omitempty"`
	LastPrompt         string      `json:"last_prompt,omitempty"`
	UpdatedAt          time.Time   `json:"updated_at"`
}

const (
	handoffInPlaceWindow = 15 * time.Minute
	settledCardRetention = 24 * time.Hour
)

type trackedGate struct {
	req     GateCardRequest
	receipt GateCardReceipt
}

// liveCard is the single unified runtime handle for both direct Turn cards ("turn:<turnID>")
// and handed-off Matter cards ("matter:<matterID>").
type liveCard struct {
	persistedID       atomic.Pointer[string]
	subjectKind       string // "turn" | "matter"
	subjectKey        string // "turn:<turnID>" | "matter:<matterID>"
	sessionKey        string
	threadID          string
	turnID            string
	matterID          string
	originMsgID       string
	target            ReplyTarget
	session           TurnCardSession
	showProcess       bool
	readOnly          bool
	title             string
	nodeID            string
	harness           string
	model             string
	reactionMessageID string
	reactionID        string
	startedAt         time.Time
	settledAt         time.Time
	snap              TurnCardSnapshot
	lastFlush         time.Time
	dirty             bool
	settled           bool
	openingCard       bool   // true while OpenTurnCard is in flight (prevents rapid-terminal double-reply, Opus P2-F)
	inFlightKey       string // atomic claim under Runtime.mu preventing concurrent reconcile/SSE duplicate sends (Opus P2-A)
	deliveredReplyKey string // identifies the exact terminal conclusion already delivered; cleared on new run activation (Opus P1-A)
	pauseFlush        bool   // stops 5s periodic flush when awaiting milestone, waiting for Gate, or awaiting quota fallback
	activeRunID       string
	activeRunIDs      map[string]struct{} // tracks parallel DAG runs on matter cards
	postedSegments    []string
	routingNote       string // optional 1-line hint appended once on ambiguous multi-thread routing

	// version is monotonically incremented under Runtime.mu whenever a snapshot is queued.
	// sendSem + verMu serialize session.Update per card and drop stale snapshots without holding
	// any sync.Mutex across network I/O.
	version         int64
	sendSem         chan struct{}
	verMu           sync.Mutex // guards lastSentVersion only
	lastSentVersion int64
}

func newLiveCard(subjectKind, subjectKey string) *liveCard {
	return &liveCard{
		subjectKind:  subjectKind,
		subjectKey:   subjectKey,
		activeRunIDs: make(map[string]struct{}),
		sendSem:      make(chan struct{}, 1),
	}
}

func (c *liveCard) persistedCardID() string {
	if p := c.persistedID.Load(); p != nil {
		return *p
	}
	return ""
}

func (c *liveCard) setPersistedCardID(id string) {
	id = strings.TrimSpace(id)
	if id == "" {
		c.persistedID.Store(nil)
		return
	}
	cp := id
	c.persistedID.Store(&cp)
}

func liveCardSubjectKey(kind, turnID, matterID, fallbackRunID string) string {
	switch kind {
	case "matter":
		return "matter:" + fallbackStr(matterID, fallbackRunID)
	default:
		return "turn:" + fallbackStr(turnID, fallbackRunID)
	}
}

func turnDeliveryKey(runID string, st TurnState) string {
	return "turn:" + runID + ":" + string(st)
}

// matterDeliveryKey identifies a distinct terminal/failure milestone delivery for a matter card.
// Non-failure waiting_human milestones (e.g. design/merge Gate prompts) return "" so they never
// suppress subsequent milestones or the final done/verifying conclusion (Opus P1-A).
func matterDeliveryKey(runID, toState string, isFailure bool) string {
	if toState == "waiting_human" && !isFailure {
		return ""
	}
	if isFailure {
		return "matter:" + runID + ":" + toState + ":fail"
	}
	return "matter:" + runID + ":" + toState
}

// claimReplyDeliveryLocked atomically reserves delivery of key under r.mu so concurrent SSE and
// reconcile paths never emit duplicate final replies (Opus P2-A).
func claimReplyDeliveryLocked(card *liveCard, key string) bool {
	if card == nil || key == "" {
		return true
	}
	if card.inFlightKey == key || card.deliveredReplyKey == key {
		return false
	}
	card.inFlightKey = key
	return true
}

func (r *Runtime) finishReplyDelivery(card *liveCard, key string, delivered bool) {
	if card == nil || key == "" {
		return
	}
	r.mu.Lock()
	if card.inFlightKey == key {
		card.inFlightKey = ""
	}
	if delivered {
		card.deliveredReplyKey = key
	}
	r.mu.Unlock()
}

// Runtime binds any ChannelPlugin to an Alex Hub via HubAPI (Events + SSE + REST).
type Runtime struct {
	hub    HubAPI
	plugin ChannelPlugin
	cfg    RuntimeConfig
	logger *slog.Logger
	now    func() time.Time

	reconcileCh          chan struct{}
	reconcileLoopRunning atomic.Bool

	mu               sync.Mutex // guards bindings, threadToKey, matterToKey, cards, runToCard, gates, nonOwnerNotified
	bindings         map[string]*SessionBinding
	threadToKey      map[string]string
	matterToKey      map[string]string
	cards            map[string]*liveCard
	runToCard        map[string]*liveCard
	gates            map[string]*trackedGate
	nonOwnerNotified map[string]time.Time
}

// NewRuntime constructs a generic Bridge Runtime for plugin and hub.
func NewRuntime(hub HubAPI, ch ChannelPlugin, cfg RuntimeConfig) (*Runtime, error) {
	if hub == nil {
		return nil, fmt.Errorf("plugin runtime: hub client is required")
	}
	if ch == nil {
		return nil, fmt.Errorf("plugin runtime: channel plugin is required")
	}
	if cfg.CardFlushInterval <= 0 {
		cfg.CardFlushInterval = defaultCardFlushInterval
	}
	if cfg.ReconcileInterval <= 0 {
		cfg.ReconcileInterval = defaultReconcileInterval
	}
	if cfg.WebBaseURL == "" {
		cfg.WebBaseURL = hub.BaseURL()
	}
	if strings.TrimSpace(cfg.P2PMode) == "" {
		cfg.P2PMode = "dedicated"
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Runtime{
		hub:              hub,
		plugin:           ch,
		cfg:              cfg,
		logger:           logger.With("plugin", ch.Manifest().ID),
		now:              func() time.Time { return time.Now().UTC() },
		reconcileCh:      make(chan struct{}, 1),
		bindings:         make(map[string]*SessionBinding),
		threadToKey:      make(map[string]string),
		matterToKey:      make(map[string]string),
		cards:            make(map[string]*liveCard),
		runToCard:        make(map[string]*liveCard),
		gates:            make(map[string]*trackedGate),
		nonOwnerNotified: make(map[string]time.Time),
	}, nil
}

// Close satisfies the lifecycle contract for hosted and standalone bridge runners.
func (r *Runtime) Close() error {
	return nil
}

// Run hydrates the in-memory channel binding mirror, then streams SSE events, runs the
// single-flight background card reconciler (triggered by SSE connect/resync and periodic safety
// ticks), flushes streaming turn cards, and runs the ChannelPlugin listener concurrently until canceled.
func (r *Runtime) Run(ctx context.Context) error {
	r.syncBindingsFromHub(ctx)

	g, gCtx := errgroup.WithContext(ctx)

	g.Go(func() error {
		return r.runReconcileLoop(gCtx)
	})

	g.Go(func() error {
		return r.hub.StreamEvents(gCtx, func(ev SSEEvent) {
			r.handleSSEEvent(gCtx, ev)
		})
	})

	g.Go(func() error {
		return r.runFlushLoop(gCtx)
	})

	g.Go(func() error {
		return r.plugin.Start(gCtx, r)
	})

	return g.Wait()
}

// isVerifiedOwner performs constant-time comparison against the instance's configured OwnerExternalID.
// When OwnerExternalID is empty (unpaired instance), it always fails closed and returns false.
func (r *Runtime) isVerifiedOwner(senderID string) bool {
	owner := strings.TrimSpace(r.cfg.OwnerExternalID)
	cand := strings.TrimSpace(senderID)
	if owner == "" || cand == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(owner), []byte(cand)) == 1
}

func (r *Runtime) requireGroupMention() bool {
	if r.cfg.RequireGroupMention != nil {
		return *r.cfg.RequireGroupMention
	}
	return true
}

func isSharedGroupTarget(target ReplyTarget) bool {
	ct := strings.ToLower(strings.TrimSpace(target.ChatType))
	return ct != "" && ct != "p2p"
}

func isSensitiveGateKind(kind string) bool {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "secret_grant", "high_risk_tool", "permission_request",
		"code_merge", "budget_cap", "outbound_send", "mitigation_approval":
		return true
	default:
		return false
	}
}

// AdmitInbound implements InboundSink: evaluates owner identity and group-mention rules BEFORE
// any attachment download, quote resolution, or Hub API call. Always fails closed when unpaired.
func (r *Runtime) AdmitInbound(_ context.Context, env InboundEnvelope) AdmitDecision {
	owner := strings.TrimSpace(r.cfg.OwnerExternalID)
	if owner == "" {
		r.logger.Warn("rejected inbound message: channel instance has no owner_external_id configured (unpaired fail-closed)",
			"channel", r.sourceChannelTag(),
			"chat_type", env.Target.ChatType,
			"chat_id", env.Target.ChatID,
			"sender_id", env.SenderID,
		)
		return AdmitDecision{Allow: false, Reason: "unpaired_owner"}
	}
	if !r.isVerifiedOwner(env.SenderID) {
		if strings.EqualFold(strings.TrimSpace(r.cfg.AccessPolicy), "whitelist_assistant") {
			if isSharedGroupTarget(env.Target) && r.requireGroupMention() && !env.MentionedSelf {
				return AdmitDecision{Allow: false, Reason: "group_not_mentioned"}
			}
			return AdmitDecision{Allow: true, ExternalAssistant: true, Reason: "whitelist_assistant"}
		}
		r.logger.Info("rejected non-owner inbound message",
			"channel", r.sourceChannelTag(),
			"chat_type", env.Target.ChatType,
			"chat_id", env.Target.ChatID,
			"sender_id", env.SenderID,
			"mentioned_self", env.MentionedSelf,
		)
		autoReply := ""
		staticNotice := strings.TrimSpace(r.cfg.NonOwnerReplyText)
		if staticNotice != "" && (!isSharedGroupTarget(env.Target) || env.MentionedSelf) {
			senderKey := strings.TrimSpace(env.SenderID)
			if senderKey != "" {
				now := r.now()
				r.mu.Lock()
				last, seen := r.nonOwnerNotified[senderKey]
				if !seen || now.Sub(last) >= nonOwnerReplyCooldown {
					if len(r.nonOwnerNotified) >= maxTrackedNonOwnerSenders {
						for k, ts := range r.nonOwnerNotified {
							if now.Sub(ts) >= nonOwnerReplyCooldown {
								delete(r.nonOwnerNotified, k)
							}
						}
					}
					if len(r.nonOwnerNotified) < maxTrackedNonOwnerSenders {
						r.nonOwnerNotified[senderKey] = now
						autoReply = staticNotice
					}
				}
				r.mu.Unlock()
			}
		}
		return AdmitDecision{Allow: false, Reason: "non_owner", AutoReply: autoReply}
	}
	if isSharedGroupTarget(env.Target) && r.requireGroupMention() && !env.MentionedSelf {
		// Allow Owner follow-ups without repeated @mention ONLY inside an existing Owner-bound native topic thread.
		allowedTopicFollowup := false
		if env.Target.ThreadID != "" {
			r.mu.Lock()
			_, allowedTopicFollowup = r.bindings[env.Target.SessionKey()]
			r.mu.Unlock()
		}
		if !allowedTopicFollowup {
			return AdmitDecision{Allow: false, Reason: "group_not_mentioned"}
		}
	}
	return AdmitDecision{Allow: true, Reason: "owner"}
}

// HandleMessage implements InboundSink: processes slash commands or dispatches an Agent turn.
func (r *Runtime) HandleMessage(ctx context.Context, msg InboundMessage) error {
	// Defense-in-depth admission guard: never ingest events, process slash commands, or dispatch turns
	// for unpaired instances, non-owners, or unmentioned group chatter even if a plugin skipped AdmitInbound.
	dec := r.AdmitInbound(ctx, InboundEnvelope{
		Channel:       msg.Channel,
		MessageID:     msg.MessageID,
		Target:        msg.Target,
		SenderID:      msg.SenderID,
		MentionedSelf: msg.Mentioned,
	})
	if !dec.Allow {
		if dec.AutoReply != "" {
			if err := r.plugin.SendText(ctx, msg.Target, dec.AutoReply); err != nil {
				r.logger.Warn("send non-owner static notice failed", "err", err)
			}
		}
		return nil
	}
	if dec.ExternalAssistant {
		return r.handleExternalAssistantMessage(ctx, msg)
	}

	text := strings.TrimSpace(msg.Text)
	if text == "" && len(msg.Attachments) == 0 {
		if notice := strings.TrimSpace(msg.UnsupportedNotice); notice != "" {
			r.logger.Info("replying with unsupported inbound message notice", "channel", msg.Channel, "message_id", msg.MessageID, "notice", notice)
			if err := r.plugin.SendText(ctx, msg.Target, notice); err != nil {
				r.logger.Warn("send unsupported inbound notice failed", "err", err)
			}
		}
		return nil
	}

	summary := text
	if summary == "" {
		summary = fmt.Sprintf("[%d 个附件]", len(msg.Attachments))
	}
	// Best-effort ingest into Hub Event Bus for unified audit and Reactor rules.
	if err := r.hub.IngestEvent(ctx, IngestEventRequest{
		SpaceID: r.cfg.DefaultSpaceID,
		Source:  "bridge." + r.plugin.Manifest().ID,
		Kind:    "im.message.received",
		Summary: truncateRunes(summary, 240),
		Payload: map[string]any{
			"channel":          r.sourceChannelTag(),
			"plugin":           msg.Channel,
			"chat_id":          msg.Target.ChatID,
			"thread_id":        msg.Target.ThreadID,
			"chat_type":        msg.Target.ChatType,
			"message_id":       msg.MessageID,
			"sender_id":        msg.SenderID,
			"sender_name":      msg.SenderName,
			"mentioned":        msg.Mentioned,
			"attachment_count": len(msg.Attachments),
		},
	}); err != nil {
		r.logger.Warn("ingest inbound message event failed", "err", err)
	}

	if len(msg.Attachments) == 0 && strings.HasPrefix(text, "/") {
		return r.handleSlashCommand(ctx, msg, text)
	}
	allAttachments := msg.Attachments
	if len(msg.QuotedAttachments) > 0 {
		allAttachments = make([]RawInboundAttachment, 0, len(msg.Attachments)+len(msg.QuotedAttachments))
		allAttachments = append(allAttachments, msg.Attachments...)
		allAttachments = append(allAttachments, msg.QuotedAttachments...)
	}
	return r.dispatchPromptTurn(ctx, msg.Target, text, msg.Quoted, allAttachments, msg.Warnings, strings.TrimSpace(msg.SenderName), strings.TrimSpace(msg.SenderID))
}

// HandleAction implements InboundSink: routes interactive card button/form callbacks to Hub.
func (r *Runtime) HandleAction(ctx context.Context, cb ActionCallback) (ActionResult, error) {
	if !r.isVerifiedOwner(cb.OperatorID) {
		r.logger.Warn("rejected non-owner card action",
			"channel", r.sourceChannelTag(),
			"action", cb.Action,
			"operator_id", cb.OperatorID,
			"gate_id", cb.GateID,
			"run_id", cb.RunID,
		)
		return ActionResult{ToastType: "error", ToastText: "仅主人可操作"}, nil
	}
	switch cb.Action {
	case "interrupt":
		if cb.RunID == "" {
			return ActionResult{ToastType: "warning", ToastText: "缺少任务 ID"}, nil
		}
		if err := r.hub.CancelRun(ctx, cb.RunID, cb.OperatorID); err != nil {
			return ActionResult{ToastType: "error", ToastText: "中断失败: " + err.Error()}, nil
		}
		return ActionResult{ToastType: "info", ToastText: "已发送中断请求"}, nil

	case "retry":
		target, prompt, ok := r.lookupRetryContext(cb.ChatID, cb.MatterID)
		if !ok || prompt == "" {
			return ActionResult{ToastType: "warning", ToastText: "未找到可重试的上一轮指令"}, nil
		}
		go func() {
			bgCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if err := r.dispatchPromptTurnWithRouting(bgCtx, target, prompt, nil, nil, nil, "", strings.TrimSpace(cb.OperatorID), true); err != nil {
				r.logger.Warn("retry dispatch failed", "matter_id", cb.MatterID, "err", err)
			}
		}()
		return ActionResult{ToastType: "info", ToastText: "正在重新派发任务…"}, nil

	case "gate_resolve":
		if cb.GateID == "" || cb.Option == "" {
			return ActionResult{ToastType: "warning", ToastText: "审批参数不完整"}, nil
		}
		if err := r.hub.ResolveGate(ctx, cb.GateID, cb.Option, cb.Comment, cb.OperatorID); err != nil {
			return ActionResult{ToastType: "error", ToastText: "审批提交失败: " + err.Error()}, nil
		}
		r.mu.Lock()
		tg := r.gates[cb.GateID]
		delete(r.gates, cb.GateID)
		r.mu.Unlock()

		res := &GateCardResolution{
			GateID:     cb.GateID,
			Option:     cb.Option,
			Note:       cb.Comment,
			ResolvedBy: cb.OperatorID,
			ResolvedAt: r.now(),
		}
		if tg != nil {
			res.Title = tg.req.Title
			res.Summary = tg.req.Summary
			res.WebURL = tg.req.WebURL
		}
		return ActionResult{
			ToastType:   "success",
			ToastText:   "已处理审批: " + cb.Option,
			GateUpdated: res,
		}, nil

	default:
		return ActionResult{ToastType: "warning", ToastText: "未知卡片操作: " + cb.Action}, nil
	}
}

func (r *Runtime) handleSlashCommand(ctx context.Context, msg InboundMessage, text string) error {
	fields := strings.Fields(text)
	cmd := strings.ToLower(fields[0])
	arg := strings.TrimSpace(strings.TrimPrefix(text, fields[0]))
	key := msg.Target.SessionKey()

	switch cmd {
	case "/help":
		help := strings.Join([]string{
			"Alex 指令列表：",
			"• `/main` — 切到当前 Space 的主对话（与 Web 主对话框共用同一条上下文）",
			"• `/new [标题]` — 手动开启一条新的独立话题（不自动超时切题）",
			"• `/threads [on|off]` — 查看当前聊天的活跃话题列表，或开关单 Bot 自动多话题路由",
			"• `/task <标题>` — 从当前对话派生可追踪事项（私聊与主对话自动派生独立事项线程，不打断当前主线）",
			"• `/status` — 查看当前对话绑定、默认 Harness/模型、过程开关与在线节点",
			"• `/process [on|off]` — 切换是否显示思考与工具调用过程（关闭后直接回复最终结果）",
			"• `/harness <id>` — 切换当前会话默认 Harness（如 `agy` / `codex` / `claude-code`）",
			"• `/model <name>` — 切换当前会话默认模型（传 `auto` 恢复默认）",
			"• `/stop` — 中断当前正在执行的任务",
			"直接发送文本即可继续对话；引用历史事项卡片回复会精确回到对应事项。",
		}, "\n")
		return r.plugin.SendText(ctx, msg.Target, help)

	case "/process", "/thinking":
		if isSharedGroupTarget(msg.Target) {
			return r.plugin.SendText(ctx, msg.Target, "群聊已锁定关闭过程展示，仅回复最终结论。")
		}
		switch strings.ToLower(arg) {
		case "":
			r.mu.Lock()
			enabled := r.effectiveShowProcessLocked(r.bindings[key])
			r.mu.Unlock()
			state := "开启（显示思考与工具过程）"
			if !enabled {
				state = "关闭（仅直接回复最终结果）"
			}
			return r.plugin.SendText(ctx, msg.Target, fmt.Sprintf("当前过程显示状态：**%s**\n使用 `/process on` 或 `/process off` 切换。", state))
		case "on", "true", "1", "yes", "开", "开启":
			val := true
			if err := r.persistBindingPrefs(ctx, msg.Target, strings.TrimSpace(msg.SenderID), nil, nil, &val, nil); err != nil {
				return r.plugin.SendText(ctx, msg.Target, "更新过程显示失败："+err.Error())
			}
			return r.plugin.SendText(ctx, msg.Target, "已**开启**过程显示：从你的下一条消息开始生效，正在进行的任务保持原来的显示方式。")
		case "off", "false", "0", "no", "关", "关闭":
			val := false
			if err := r.persistBindingPrefs(ctx, msg.Target, strings.TrimSpace(msg.SenderID), nil, nil, &val, nil); err != nil {
				return r.plugin.SendText(ctx, msg.Target, "更新过程显示失败："+err.Error())
			}
			return r.plugin.SendText(ctx, msg.Target, "已**关闭**过程显示：从你的下一条消息开始生效，正在进行的任务保持原来的显示方式。")
		default:
			return r.plugin.SendText(ctx, msg.Target, "用法：`/process on`（显示过程）或 `/process off`（仅直接回复结果）")
		}

	case "/threads":
		switch strings.ToLower(arg) {
		case "on", "true", "1", "yes", "开", "开启":
			if !strings.EqualFold(strings.TrimSpace(msg.Target.ChatType), "p2p") {
				return r.plugin.SendText(ctx, msg.Target, "自动多话题路由仅适用于单聊（P2P）；群聊为避免成员间上下文串话始终保持单一绑定话题。")
			}
			val := true
			if err := r.persistBindingPrefs(ctx, msg.Target, strings.TrimSpace(msg.SenderID), nil, nil, nil, &val); err != nil {
				return r.plugin.SendText(ctx, msg.Target, "开启多话题路由失败："+err.Error())
			}
			return r.plugin.SendText(ctx, msg.Target, "已为当前单聊**开启**自动多话题路由（使用 Hub 已配置的话题分类器：Jev / 本地小模型，对外隔离面具不外发 Jev）：短追问和引用回复保持确定性路由，明显的新复杂话题会自动拆分独立话题，一次性问答留在默认话题。发送 `/threads` 可随时查看与切换。")
		case "off", "false", "0", "no", "关", "关闭":
			val := false
			if err := r.persistBindingPrefs(ctx, msg.Target, strings.TrimSpace(msg.SenderID), nil, nil, nil, &val); err != nil {
				return r.plugin.SendText(ctx, msg.Target, "关闭多话题路由失败："+err.Error())
			}
			return r.plugin.SendText(ctx, msg.Target, "已**关闭**自动多话题路由：所有平铺消息将持续归入当前绑定话题（引用历史消息或发 `/new` 仍有效）。")
		case "":
			btAPI, ok := r.hub.(BindingThreadsHubAPI)
			if !ok {
				return r.plugin.SendText(ctx, msg.Target, "当前 Hub 客户端未启用话题列表查询。")
			}
			resp, err := btAPI.ListChannelBindingThreads(ctx, r.sourceChannelTag(), key)
			if err != nil {
				return r.plugin.SendText(ctx, msg.Target, "获取话题列表失败："+err.Error())
			}
			modeLabel := "关闭"
			if resp.MultiThreadEnabled {
				modeLabel = "开启"
			}
			var sb strings.Builder
			fmt.Fprintf(&sb, "**当前聊天的活跃话题**（自动多话题路由：`%s`，可用 `/threads on|off` 切换）：\n", modeLabel)
			if len(resp.Threads) == 0 {
				sb.WriteString("• 暂无已绑定的活跃话题，直接发消息即可开始。\n")
			} else {
				for i, th := range resp.Threads {
					badges := make([]string, 0, 2)
					if th.Active {
						badges = append(badges, "当前")
					}
					if th.Role == "default" {
						badges = append(badges, "默认")
					}
					badgeStr := ""
					if len(badges) > 0 {
						badgeStr = " [" + strings.Join(badges, "·") + "]"
					}
					line := fmt.Sprintf("%d. **%s**%s", i+1, fallbackStr(th.Title, "未命名话题"), badgeStr)
					if url := r.threadWebURL(th.ThreadID); url != "" {
						line += fmt.Sprintf(" — [打开](%s)", url)
					}
					if th.StatusLine != "" {
						line += "\n   " + th.StatusLine
					}
					sb.WriteString(line + "\n")
				}
			}
			sb.WriteString("\n提示：引用任一话题的历史消息回复即可切回该话题；发送 `/new [标题]` 手动开新话题，`/main` 切回主对话。")
			return r.sendOwnerSensitiveSlashReply(ctx, msg.Target, strings.TrimSpace(sb.String()))
		default:
			return r.plugin.SendText(ctx, msg.Target, "用法：`/threads`（查看话题列表）、`/threads on`（开启自动多话题路由）或 `/threads off`（关闭）")
		}

	case "/main":
		if isSharedGroupTarget(msg.Target) {
			return r.plugin.SendText(ctx, msg.Target, "群聊不支持切回主对话，请在私聊中使用 `/main`。")
		}
		res, err := r.hub.ResetChannelBinding(ctx, ResetChannelBindingRequest{
			Channel:       r.sourceChannelTag(),
			SessionKey:    key,
			ChatID:        msg.Target.ChatID,
			ThreadKey:     msg.Target.ThreadID,
			ChatType:      msg.Target.ChatType,
			SpaceID:       r.cfg.DefaultSpaceID,
			TargetMode:    "main",
			SourceActor:   strings.TrimSpace(msg.SenderName),
			SourceActorID: strings.TrimSpace(msg.SenderID),
		})
		if err != nil {
			return r.plugin.SendText(ctx, msg.Target, "切回主对话失败："+err.Error())
		}
		r.cacheRouteBinding(key, msg.Target, res, "", "")
		return r.plugin.SendText(ctx, msg.Target, "已切回主对话，后续消息将与 Web 主对话框共享同一条连续上下文。")

	case "/new":
		res, err := r.hub.ResetChannelBinding(ctx, ResetChannelBindingRequest{
			Channel:       r.sourceChannelTag(),
			SessionKey:    key,
			ChatID:        msg.Target.ChatID,
			ThreadKey:     msg.Target.ThreadID,
			ChatType:      msg.Target.ChatType,
			SpaceID:       r.cfg.DefaultSpaceID,
			TargetMode:    "new_topic",
			Title:         arg,
			SourceActor:   strings.TrimSpace(msg.SenderName),
			SourceActorID: strings.TrimSpace(msg.SenderID),
		})
		if err != nil {
			return r.plugin.SendText(ctx, msg.Target, "开启新话题失败："+err.Error())
		}
		r.cacheRouteBinding(key, msg.Target, res, "", "")
		if res.Thread.Title != "" {
			return r.plugin.SendText(ctx, msg.Target, fmt.Sprintf("已开启新话题：**%s**", res.Thread.Title))
		}
		return r.plugin.SendText(ctx, msg.Target, "已开启新话题。")

	case "/task":
		if arg == "" {
			return r.plugin.SendText(ctx, msg.Target, "用法：`/task <事项标题>`")
		}
		route, err := r.hub.RouteInboundChannel(ctx, r.buildRouteRequest(msg.Target, strings.TrimSpace(msg.SenderName), strings.TrimSpace(msg.SenderID), "", false, true))
		if err != nil {
			return r.plugin.SendText(ctx, msg.Target, "定位当前对话失败："+err.Error())
		}
		promoted, err := r.hub.PromoteThreadToMatter(ctx, route.Thread.ID, PromoteThreadRequest{
			Title:      arg,
			Intent:     arg,
			Fork:       route.Thread.Kind == "main" || msg.Target.ChatType == "p2p",
			OperatorID: strings.TrimSpace(msg.SenderID),
		})
		if err != nil {
			return r.plugin.SendText(ctx, msg.Target, "创建事项失败："+err.Error())
		}
		link := r.threadWebURL(promoted.Thread.ID)
		reply := fmt.Sprintf("已创建事项：**%s**", promoted.Matter.Title)
		if link != "" && !isSharedGroupTarget(msg.Target) {
			reply += fmt.Sprintf("\n[在 Web 中打开](%s)", link)
		}
		return r.plugin.SendText(ctx, msg.Target, reply)

	case "/harness":
		if arg == "" {
			return r.plugin.SendText(ctx, msg.Target, "用法：`/harness <agy|codex|claude-code|mock>`")
		}
		val := arg
		if strings.EqualFold(arg, "auto") {
			val = ""
		}
		if err := r.persistBindingPrefs(ctx, msg.Target, strings.TrimSpace(msg.SenderID), &val, nil, nil, nil); err != nil {
			return r.plugin.SendText(ctx, msg.Target, "更新 Harness 失败："+err.Error())
		}
		return r.sendOwnerSensitiveSlashReply(ctx, msg.Target, fmt.Sprintf("当前会话默认 Harness 已设为：`%s`", arg))

	case "/model":
		if arg == "" {
			return r.plugin.SendText(ctx, msg.Target, "用法：`/model <model_name|auto>`")
		}
		val := arg
		if strings.EqualFold(arg, "auto") {
			val = ""
		}
		if err := r.persistBindingPrefs(ctx, msg.Target, strings.TrimSpace(msg.SenderID), nil, &val, nil, nil); err != nil {
			return r.plugin.SendText(ctx, msg.Target, "更新模型失败："+err.Error())
		}
		return r.sendOwnerSensitiveSlashReply(ctx, msg.Target, fmt.Sprintf("当前会话默认模型已设为：`%s`", arg))

	case "/stop":
		r.mu.Lock()
		var runID string
		if b := r.bindings[key]; b != nil {
			runID = b.ActiveRunID
		}
		r.mu.Unlock()
		if runID == "" {
			return r.plugin.SendText(ctx, msg.Target, "当前会话没有正在运行的任务。")
		}
		if err := r.hub.CancelRun(ctx, runID, strings.TrimSpace(msg.SenderID)); err != nil {
			return r.plugin.SendText(ctx, msg.Target, "中断失败："+err.Error())
		}
		return r.plugin.SendText(ctx, msg.Target, fmt.Sprintf("已请求中断任务 `%s`。", runID))

	case "/status":
		nodes, err := r.hub.ListNodes(ctx)
		if err != nil {
			return r.plugin.SendText(ctx, msg.Target, "获取节点状态失败："+err.Error())
		}
		r.mu.Lock()
		b := r.bindings[key]
		showProc := r.effectiveShowProcessLocked(b)
		r.mu.Unlock()
		if isSharedGroupTarget(msg.Target) {
			showProc = false
		}

		procLabel := "开启（显示思考/工具）"
		if !showProc {
			procLabel = "关闭（直接回复结果）"
		}
		var sb strings.Builder
		if b != nil && b.ThreadID != "" {
			label := "主对话"
			if b.ThreadKind == "matter" && b.Title != "" {
				label = "事项：" + b.Title
			} else if b.ThreadKind == "topic" {
				label = fallbackStr(b.Title, "独立话题")
			}
			fmt.Fprintf(&sb, "**当前对话**：%s\n", label)
			fmt.Fprintf(&sb, "**默认配置**：Harness=`%s` · Model=`%s` · 过程显示=`%s`\n", fallbackStr(b.Harness, fallbackStr(r.cfg.DefaultHarness, "auto")), fallbackStr(b.Model, fallbackStr(r.cfg.DefaultModel, "auto")), procLabel)
		} else {
			fmt.Fprintf(&sb, "**当前对话**：尚未建立绑定（直连模式：`%s` · 过程显示=`%s`）\n", r.cfg.P2PMode, procLabel)
		}
		sb.WriteString("\n**在线节点**：\n")
		onlineCount := 0
		for _, n := range nodes {
			if n.State == "online" {
				onlineCount++
				fmt.Fprintf(&sb, "• `%s` (%s) — %d/%d slots · %s\n", n.ID, n.Name, n.ActiveSlots, n.CapacitySlots, strings.Join(n.HarnessInstances, ", "))
			}
		}
		if onlineCount == 0 {
			sb.WriteString("• 暂无在线节点\n")
		}
		return r.sendOwnerSensitiveSlashReply(ctx, msg.Target, sb.String())

	default:
		return r.dispatchPromptTurn(ctx, msg.Target, text, msg.Quoted, nil, nil, strings.TrimSpace(msg.SenderName), strings.TrimSpace(msg.SenderID))
	}
}

func (r *Runtime) uploadInboundAttachments(ctx context.Context, spaceID string, raw []RawInboundAttachment) ([]AttachmentRef, []string) {
	if len(raw) == 0 {
		return nil, nil
	}
	uploaded := make([]AttachmentRef, 0, len(raw))
	var warnings []string
	for _, item := range raw {
		if len(item.Data) == 0 {
			continue
		}
		ref, err := r.hub.UploadAttachment(ctx, UploadAttachmentRequest{
			SpaceID:      spaceID,
			Name:         item.Name,
			MediaType:    item.MediaType,
			Origin:       "channel",
			SourceKey:    item.SourceKey,
			Data:         item.Data,
			DurationMS:   item.DurationMS,
			Transcribe:   item.Kind == "audio",
			ProcessVideo: item.Kind == "video",
		})
		if err != nil {
			r.logger.Warn("upload inbound attachment failed", "name", item.Name, "kind", item.Kind, "err", err)
			warnings = append(warnings, fmt.Sprintf("%s 上传失败（%s）", fallbackStr(item.Name, "附件"), err.Error()))
			continue
		}
		if item.Kind == "forward" {
			ref.Kind = "forward"
			ref.ForwardCount = item.ForwardCount
			ref.ForwardPreview = slices.Clone(item.ForwardPreview)
		}
		if item.DurationMS > 0 && ref.DurationMS == 0 {
			ref.DurationMS = item.DurationMS
		}
		if item.Kind == "audio" && ref.Transcript != nil && (ref.Transcript.Status == "failed" || ref.Transcript.Status == "unavailable") {
			reason := strings.TrimSpace(ref.Transcript.Error)
			if reason == "" {
				if ref.Transcript.Status == "unavailable" {
					reason = "未配置语音识别服务"
				} else {
					reason = "语音转写失败"
				}
			}
			warnings = append(warnings, fmt.Sprintf("语音已保留在 Web 对话中并支持重试转写（%s）", reason))
		}
		if len(item.PosterData) > 0 && ref.PosterArtifactID == "" {
			if posterRef, pErr := r.hub.UploadAttachment(ctx, UploadAttachmentRequest{
				SpaceID:   spaceID,
				Name:      fallbackStr(item.PosterName, "poster.jpg"),
				MediaType: "image/jpeg",
				Origin:    "channel",
				SourceKey: item.SourceKey + ":poster",
				Data:      item.PosterData,
			}); pErr == nil {
				ref.PosterArtifactID = posterRef.ArtifactID
			} else {
				r.logger.Warn("upload inbound poster failed", "name", item.Name, "err", pErr)
			}
		}
		uploaded = append(uploaded, ref)
	}
	return uploaded, warnings
}

func (r *Runtime) dispatchPromptTurn(ctx context.Context, target ReplyTarget, prompt string, quoted *QuotedMessage, rawAttachments []RawInboundAttachment, warnings []string, actor, actorID string) error {
	return r.dispatchPromptTurnWithRouting(ctx, target, prompt, quoted, rawAttachments, warnings, actor, actorID, false)
}

func (r *Runtime) sendOwnerSensitiveSlashReply(ctx context.Context, target ReplyTarget, content string) error {
	if !isSharedGroupTarget(target) {
		return r.plugin.SendText(ctx, target, content)
	}
	ownerTarget := r.plugin.DefaultOwnerTarget()
	if ownerTarget.ChatID == "" {
		return r.plugin.SendText(ctx, target, "该指令包含私有环境信息，请在私聊中使用。")
	}
	if err := r.plugin.SendText(ctx, ownerTarget, content); err != nil {
		return r.plugin.SendText(ctx, target, "该指令包含私有环境信息，请私聊查看。")
	}
	return r.plugin.SendText(ctx, target, "已通过私聊发送给你。")
}

func (r *Runtime) dispatchPromptTurnWithRouting(ctx context.Context, target ReplyTarget, prompt string, quoted *QuotedMessage, rawAttachments []RawInboundAttachment, warnings []string, actor, actorID string, bypassMultiThread bool) error {
	key := target.SessionKey()
	route, err := r.hub.RouteInboundChannel(ctx, r.buildRouteRequest(target, actor, actorID, prompt, len(rawAttachments) > 0, bypassMultiThread))
	if err != nil {
		if sendErr := r.plugin.SendText(ctx, target, "路由对话失败："+err.Error()); sendErr != nil {
			r.logger.Warn("send route error notice failed", "err", sendErr)
		}
		return fmt.Errorf("runtime.route_inbound: %w", err)
	}

	spaceID := fallbackStr(route.Thread.SpaceID, r.cfg.DefaultSpaceID)
	uploaded, uploadWarnings := r.uploadInboundAttachments(ctx, spaceID, rawAttachments)
	allWarnings := append(slices.Clone(warnings), uploadWarnings...)
	if len(rawAttachments) > 0 && len(uploaded) == 0 && strings.TrimSpace(prompt) == "" {
		msg := "附件上传失败：" + strings.Join(allWarnings, "；")
		if sendErr := r.plugin.SendText(ctx, target, msg); sendErr != nil {
			r.logger.Warn("send upload failure notice failed", "err", sendErr)
		}
		return fmt.Errorf("runtime.upload_attachments: all %d attachment(s) failed", len(rawAttachments))
	}
	if len(allWarnings) > 0 {
		notice := "部分附件处理提示：" + strings.Join(allWarnings, "；")
		if sendErr := r.plugin.SendText(ctx, target, notice); sendErr != nil {
			r.logger.Warn("send attachment warning notice failed", "err", sendErr)
		}
	}

	harness := fallbackStr(route.Binding.Prefs.Harness, r.cfg.DefaultHarness)
	model := fallbackStr(route.Binding.Prefs.Model, r.cfg.DefaultModel)
	showProcess := !r.cfg.HideProcess
	if route.Binding.Prefs.ShowProcess != nil {
		showProcess = *route.Binding.Prefs.ShowProcess
	}
	if isSharedGroupTarget(target) {
		// Tier-3 shared-group safeguard: never stream thinking/tool trace cards into group chats.
		showProcess = false
	}

	showProcessSnap := showProcess
	sent, err := r.hub.SendThreadTurn(ctx, route.Thread.ID, SendThreadTurnRequest{
		Prompt:            prompt,
		Quoted:            quoted,
		Attachments:       uploaded,
		HarnessInstanceID: harness,
		Model:             model,
		Workdir:           r.cfg.DefaultWorkdir,
		SourceChannel:     r.sourceChannelTag(),
		SourceActor:       actor,
		SourceActorID:     actorID,
		ChatType:          target.ChatType,
		SourceMessageID:   target.ReplyToMessageID,
		ParentMessageID:   target.ParentMessageID,
		Origin:            "channel",
		ShowProcess:       &showProcessSnap,
	})
	if err != nil {
		if sendErr := r.plugin.SendText(ctx, target, "派发失败："+err.Error()); sendErr != nil {
			r.logger.Warn("send dispatch error notice failed", "err", sendErr)
		}
		return fmt.Errorf("runtime.send_turn: %w", err)
	}
	if sent.Queued {
		if route.MatchedBy != "message_ref" {
			r.cacheRouteBinding(key, target, route, "", prompt)
		}
		var notice string
		if sent.ActiveRunState == "outcome_unknown" {
			notice = fmt.Sprintf("当前对话上一轮正在等待节点断线重连对账，消息已入队（共 %d 条），对账完成后会自动合并处理。", max(1, sent.QueuedCount))
		} else {
			notice = fmt.Sprintf("当前对话仍在执行中，消息已入队（共 %d 条），本轮完成后会自动合并处理；发送 `/stop` 可立即中断当前轮。", max(1, sent.QueuedCount))
		}
		if sendErr := r.plugin.SendText(ctx, target, notice); sendErr != nil {
			r.logger.Warn("send queued inbox notice failed", "err", sendErr)
		}
		return nil
	}
	run := sent.Run
	if route.MatchedBy != "message_ref" {
		r.cacheRouteBinding(key, target, route, run.ID, prompt)
	}

	// Only display a card header title for tracked Matter threads; keep direct/main and topic cards chrome-free.
	cardTitle := ""
	matterID := ""
	if route.Matter != nil {
		matterID = route.Matter.ID
		if route.Thread.Kind == "matter" {
			cardTitle = route.Matter.Title
		}
	}
	now := r.now()
	snap := TurnCardSnapshot{
		State:    TurnStateRunning,
		MatterID: matterID,
		RunID:    run.ID,
		Title:    cardTitle,
		Harness:  fallbackStr(run.HarnessInstanceID, harness),
		Model:    fallbackStr(run.Model, model),
		NodeID:   run.NodeID,
		Phase:    "已派发，正在启动 Agent…",
		WebURL:   r.threadWebURL(route.Thread.ID),
	}

	subjKey := liveCardSubjectKey("turn", sent.Turn.ID, "", run.ID)
	card := newLiveCard("turn", subjKey)
	card.sessionKey = key
	card.threadID = route.Thread.ID
	card.turnID = sent.Turn.ID
	card.matterID = matterID
	card.originMsgID = target.ReplyToMessageID
	card.target = target
	card.showProcess = showProcess
	card.title = cardTitle
	card.nodeID = run.NodeID
	card.harness = snap.Harness
	card.model = snap.Model
	card.reactionMessageID = target.ReplyToMessageID
	card.startedAt = now
	card.snap = snap
	card.lastFlush = now
	card.activeRunID = run.ID
	card.routingNote = strings.TrimSpace(route.RoutingNote)
	if run.ID != "" {
		card.activeRunIDs[run.ID] = struct{}{}
	}

	// Register in-memory and persist empty-handle row BEFORE OpenTurnCard so rapid terminal events
	// (e.g. node_rejected) or crashes during card creation never lose the final reply (Opus P1-1, P2-6, P2-9).
	card.openingCard = showProcess
	r.mu.Lock()
	r.cards[subjKey] = card
	if run.ID != "" {
		r.runToCard[run.ID] = card
	}
	r.mu.Unlock()
	r.persistNewLiveCard(ctx, card)

	if showProcess {
		// Re-read the latest snapshot in case run.terminal arrived before OpenTurnCard began (Opus P2-F).
		r.mu.Lock()
		openSnap := cloneSnapshot(card.snap)
		r.mu.Unlock()
		cardSess, openErr := r.plugin.OpenTurnCard(ctx, TurnCardOpenRequest{
			Target:   target,
			Snapshot: openSnap,
		})
		if openErr != nil {
			r.logger.Warn("open turn card failed", "run_id", run.ID, "err", openErr)
			r.mu.Lock()
			card.openingCard = false
			alreadySettled := card.settled
			dKey := turnDeliveryKey(card.activeRunID, card.snap.State)
			claimed := alreadySettled && claimReplyDeliveryLocked(card, dKey)
			fallbackSnap := cloneSnapshot(card.snap)
			fallbackVer := card.version
			posted := slices.Clone(card.postedSegments)
			r.mu.Unlock()
			if claimed {
				ok := r.deliverDirectTurnReply(ctx, run.ID, target, fallbackSnap, posted)
				r.finishReplyDelivery(card, dKey, ok)
				if ok {
					r.settlePersistedCard(ctx, card, fallbackVer)
				}
			}
			return openErr
		}
		if pcs, okP := cardSess.(PersistableCardSession); okP {
			pcs.SetOnStateChange(r.makeCardStateChangeHook(card))
		}
		if msgID := strings.TrimSpace(cardSess.MessageID()); msgID != "" {
			if refErr := r.hub.RecordChannelMessageRef(ctx, RecordChannelMessageRefRequest{
				Channel:           r.sourceChannelTag(),
				ExternalMessageID: msgID,
				ThreadID:          route.Thread.ID,
				TurnID:            sent.Turn.ID,
			}); refErr != nil {
				r.logger.Debug("record outbound turn card message ref failed", "message_id", msgID, "err", refErr)
			}
		}
		var (
			replaySnap   TurnCardSnapshot
			replayVer    int64
			dKey         string
			claimedReply bool
		)
		r.mu.Lock()
		card.openingCard = false
		card.session = cardSess
		alreadySettled := card.settled
		if alreadySettled || card.dirty {
			card.version++
			replayVer = card.version
			replaySnap = cloneSnapshot(card.snap)
			card.dirty = false
		}
		if alreadySettled {
			dKey = turnDeliveryKey(card.activeRunID, card.snap.State)
			claimedReply = claimReplyDeliveryLocked(card, dKey)
		}
		posted := slices.Clone(card.postedSegments)
		r.mu.Unlock()
		r.updatePersistedCardHandle(ctx, card, cardSess)
		if replayVer > 0 && (!alreadySettled || openSnap.State != replaySnap.State || openSnap.Markdown != replaySnap.Markdown) {
			if uErr := r.sendCardSnapshot(ctx, card, cardSess, replayVer, replaySnap); uErr != nil {
				r.logger.Warn("replay buffered turn state after card open failed", "run_id", run.ID, "err", uErr)
				if claimedReply {
					ok := r.deliverDirectTurnReply(ctx, run.ID, target, replaySnap, posted)
					r.finishReplyDelivery(card, dKey, ok)
					if ok {
						r.settlePersistedCard(ctx, card, replayVer)
					}
					return nil
				}
			}
		}
		if claimedReply {
			r.finishReplyDelivery(card, dKey, true)
			r.settlePersistedCard(ctx, card, replayVer)
		}
		return nil
	}
	if rp, ok := r.plugin.(ReactionPlugin); ok && target.ReplyToMessageID != "" {
		if rid, rErr := rp.AddWorkingReaction(ctx, target.ReplyToMessageID); rErr == nil {
			r.mu.Lock()
			settledAlready := card.settled
			if !settledAlready {
				card.reactionID = rid
			}
			r.mu.Unlock()
			if settledAlready {
				_ = rp.RemoveReaction(ctx, target.ReplyToMessageID, rid) //nolint:errcheck // best-effort cleanup if turn already settled
			}
		} else {
			r.logger.Debug("add working reaction skipped", "message_id", target.ReplyToMessageID, "err", rErr)
		}
	}
	return nil
}

func (r *Runtime) handleSSEEvent(ctx context.Context, ev SSEEvent) {
	switch {
	case ev.Event == "system.resync":
		if r.reconcileLoopRunning.Load() {
			// Single-flight background reconcile so SSE consumer never blocks on Hub/Feishu I/O (Opus P1-2).
			r.scheduleReconcile()
		} else {
			r.syncBindingsFromHub(ctx)
			if err := r.reconcileActiveLiveCards(ctx); err != nil {
				r.logger.Debug("sync reconcile on system.resync failed", "err", err)
			}
		}
	case ev.Event == "turn.created":
		r.handleTurnCreatedSSE(ctx, ev)
	case ev.Event == "turn.terminal":
		r.handleTurnTerminalSSE(ctx, ev)
	case strings.HasPrefix(ev.Event, "run."):
		r.handleRunSSE(ctx, ev)
	case ev.Event == "gate.opened":
		r.handleGateOpenedSSE(ctx, ev)
	case ev.Event == "matter.created":
		r.handleMatterCreatedSSE(ctx, ev)
	case ev.Event == "matter.milestone":
		r.handleMatterMilestoneSSE(ctx, ev)
	case ev.Event == "thread.update":
		r.handleThreadUpdateSSE(ctx, ev)
	case ev.Event == "system.notice" || strings.HasPrefix(ev.Event, "system.watchdog."):
		r.handleSystemNoticeSSE(ctx, ev)
	case ev.Event == "owner.dm_notice":
		r.handleOwnerDMNoticeSSE(ctx, ev)
	}
}

func (r *Runtime) handleTurnCreatedSSE(ctx context.Context, ev SSEEvent) {
	fromInbox := boolVal(ev.Data, "from_inbox")
	origin := strVal(ev.Data, "origin")
	sourceChannel := strVal(ev.Data, "source_channel")
	isMirroredWeb := r.cfg.MirrorWebTurns && origin == "web"
	isInboxForChannel := fromInbox && (sourceChannel == r.sourceChannelTag() || r.cfg.MirrorWebTurns)
	isPermissionResume := origin == "system" && sourceChannel == "permission_gate"
	if !isMirroredWeb && !isInboxForChannel && !isPermissionResume {
		return
	}
	threadID := strVal(ev.Data, "thread_id")
	turnID := strVal(ev.Data, "turn_id")
	runID := strVal(ev.Data, "run_id")
	if threadID == "" || runID == "" {
		return
	}
	subjKey := liveCardSubjectKey("turn", turnID, "", runID)
	lookupBinding := func() (string, *SessionBinding, bool) {
		r.mu.Lock()
		defer r.mu.Unlock()
		if _, exists := r.runToCard[runID]; exists {
			return "", nil, true
		}
		if _, exists := r.cards[subjKey]; exists {
			return "", nil, true
		}
		key, ok := r.threadToKey[threadID]
		if !ok {
			return "", nil, false
		}
		b := r.bindings[key]
		if b == nil || b.Target.ChatID == "" {
			return "", nil, false
		}
		return key, b, false
	}
	key, b, dup := lookupBinding()
	if dup {
		return
	}
	if b == nil && isPermissionResume {
		r.syncBindingsFromHub(ctx)
		key, b, dup = lookupBinding()
		if dup {
			return
		}
	}
	if b == nil {
		return
	}
	// Never mirror private Web turns into shared group chats or non-owner chats (closes N5, P2-10, P2-C).
	// When ownerChatID has not yet been learned after restart (open_id: fallback), wait instead of mirroring to arbitrary P2P chats.
	if isMirroredWeb && !isInboxForChannel && !isPermissionResume {
		if isSharedGroupTarget(b.Target) {
			return
		}
		ownerTarget := r.plugin.DefaultOwnerTarget()
		if ownerTarget.ChatID == "" || strings.HasPrefix(ownerTarget.ChatID, "open_id:") || b.Target.ChatID != ownerTarget.ChatID {
			return
		}
	}
	r.mu.Lock()
	if _, exists := r.runToCard[runID]; exists {
		r.mu.Unlock()
		return
	}
	if _, exists := r.cards[subjKey]; exists {
		r.mu.Unlock()
		return
	}
	target := b.Target
	target.ReplyToMessageID = strings.TrimSpace(strVal(ev.Data, "source_message_id"))
	// Prefer the inbound Turn's persisted show_process snapshot over live binding preference.
	showProcess := r.effectiveShowProcessLocked(b)
	if rawSP, ok := ev.Data["show_process"].(bool); ok {
		showProcess = rawSP
	}
	cardTitle := ""
	if b.ThreadKind == "matter" {
		cardTitle = b.Title
	}
	b.ActiveRunID = runID
	b.UpdatedAt = r.now()
	r.mu.Unlock()

	now := r.now()
	phase := "来自 Web 的对话正在执行…"
	if isPermissionResume {
		phase = "已收到审批结果，继续执行中…"
	} else if fromInbox {
		merged := int64Val(ev.Data, "merged_count")
		if merged > 1 {
			phase = fmt.Sprintf("已合并 %d 条排队消息，正在执行…", merged)
		} else {
			phase = "正在处理排队消息…"
		}
	}
	matterID := strVal(ev.Data, "matter_id")
	snap := TurnCardSnapshot{
		State:    TurnStateRunning,
		MatterID: matterID,
		RunID:    runID,
		Title:    cardTitle,
		Harness:  strVal(ev.Data, "harness"),
		Model:    strVal(ev.Data, "model"),
		Phase:    phase,
		WebURL:   r.threadWebURL(threadID),
	}
	var cardSess TurnCardSession
	if showProcess {
		var err error
		cardSess, err = r.plugin.OpenTurnCard(ctx, TurnCardOpenRequest{Target: target, Snapshot: snap})
		if err != nil {
			r.logger.Warn("open mirrored web turn card failed", "run_id", runID, "err", err)
			return
		}
		if msgID := strings.TrimSpace(cardSess.MessageID()); msgID != "" {
			if refErr := r.hub.RecordChannelMessageRef(ctx, RecordChannelMessageRefRequest{
				Channel:           r.sourceChannelTag(),
				ExternalMessageID: msgID,
				ThreadID:          threadID,
				TurnID:            turnID,
			}); refErr != nil {
				r.logger.Debug("record mirrored turn card ref failed", "message_id", msgID, "err", refErr)
			}
		}
	}
	card := newLiveCard("turn", subjKey)
	card.sessionKey = key
	card.threadID = threadID
	card.turnID = turnID
	card.matterID = matterID
	card.originMsgID = target.ReplyToMessageID
	card.target = target
	card.session = cardSess
	card.showProcess = showProcess
	card.title = cardTitle
	card.harness = snap.Harness
	card.model = snap.Model
	card.startedAt = now
	card.snap = snap
	card.lastFlush = now
	card.activeRunID = runID
	card.activeRunIDs[runID] = struct{}{}

	r.mu.Lock()
	r.cards[subjKey] = card
	r.runToCard[runID] = card
	r.mu.Unlock()

	// Always persist turn tracking rows (even when show_process=false) so restarts or SSE drops
	// never lose the final reply (Opus P1-1).
	r.persistNewLiveCard(ctx, card)
}

func (r *Runtime) handleTurnTerminalSSE(ctx context.Context, ev SSEEvent) {
	turnID := strings.TrimSpace(strVal(ev.Data, "turn_id"))
	runID := strings.TrimSpace(strVal(ev.Data, "run_id"))
	if turnID == "" && runID == "" {
		return
	}
	now := r.now()
	r.mu.Lock()
	card := r.lookupCardLocked(runID, turnID, "")
	if card == nil || card.subjectKind != "turn" || card.settled {
		r.mu.Unlock()
		return
	}
	effectiveRunID := fallbackStr(runID, card.activeRunID)
	deferToOpen := card.showProcess && card.session == nil && card.openingCard
	dKey := ""
	if !deferToOpen {
		dKey = turnDeliveryKey(effectiveRunID, TurnStateFailed)
		if !claimReplyDeliveryLocked(card, dKey) {
			r.mu.Unlock()
			return
		}
	}
	errMsg := strings.TrimSpace(strVal(ev.Data, "error_message"))
	card.snap.Elapsed = max(0, now.Sub(card.startedAt))
	if tokIn := int64Val(ev.Data, "tokens_in"); tokIn > 0 {
		card.snap.TokensIn = tokIn
	}
	if tokOut := int64Val(ev.Data, "tokens_out"); tokOut > 0 {
		card.snap.TokensOut = tokOut
	}
	if cost := floatVal(ev.Data, "cost_usd"); cost > 0 {
		card.snap.CostUSD = cost
	}
	card.snap.State = TurnStateFailed
	card.snap.Phase = "执行失败"
	card.snap.ErrorMessage = fallbackStr(errMsg, "额度或限流受限，未能找到可用备选执行节点")
	for i := range card.snap.Tools {
		if card.snap.Tools[i].Status == "running" {
			card.snap.Tools[i].Status = "error"
		}
	}
	if b := r.bindings[card.sessionKey]; b != nil && (b.ActiveRunID == runID || b.ActiveRunID == card.activeRunID) {
		b.ActiveRunID = ""
		b.UpdatedAt = now
	}
	card.settled = true
	card.pauseFlush = true
	card.settledAt = now
	card.lastFlush = now
	card.dirty = false
	clear(card.activeRunIDs)
	card.version++
	sendVer := card.version
	snapCopy := cloneSnapshot(card.snap)
	showProcess := card.showProcess
	sess := card.session
	target := card.target
	reactionMsgID := card.reactionMessageID
	reactionID := card.reactionID
	postedSegments := slices.Clone(card.postedSegments)
	r.mu.Unlock()

	if reactionMsgID != "" && reactionID != "" {
		if rp, ok := r.plugin.(ReactionPlugin); ok {
			if err := rp.RemoveReaction(ctx, reactionMsgID, reactionID); err != nil {
				r.logger.Debug("remove working reaction failed", "message_id", reactionMsgID, "err", err)
			}
		}
	}
	if deferToOpen {
		return
	}
	delivered := true
	if !showProcess || sess == nil {
		delivered = r.deliverDirectTurnReply(ctx, effectiveRunID, target, snapCopy, postedSegments)
	} else if err := r.sendCardSnapshot(ctx, card, sess, sendVer, snapCopy); err != nil {
		r.logger.Warn("settle paused turn card on turn.terminal failed", "subject", card.subjectKey, "err", err)
		delivered = r.deliverDirectTurnReply(ctx, effectiveRunID, target, snapCopy, postedSegments)
	}
	r.finishReplyDelivery(card, dKey, delivered)
	if delivered {
		r.settlePersistedCard(ctx, card, sendVer)
	}
}

func (r *Runtime) handleRunSSE(ctx context.Context, ev SSEEvent) {
	runID := strings.TrimSpace(strVal(ev.Data, "run_id"))
	if runID == "" {
		return
	}
	turnID := strings.TrimSpace(strVal(ev.Data, "turn_id"))
	matterID := strings.TrimSpace(strVal(ev.Data, "matter_id"))
	kind := strVal(ev.Data, "kind")
	summary := strVal(ev.Data, "summary")
	text := strVal(ev.Data, "text")
	terminal := boolVal(ev.Data, "terminal")
	if kind == "terminal" {
		terminal = true
	}

	r.mu.Lock()
	card := r.lookupCardLocked(runID, turnID, matterID)
	if card == nil {
		r.mu.Unlock()
		return
	}
	// For quiet (show_process=false) matter cards, still reset deliveredReplyKey/activeRunID on a new
	// run's started event so retries after an intermediate milestone deliver the final conclusion (Opus P1-A),
	// while ignoring all progress/tool/delta events (Opus P1-2).
	if card.subjectKind == "matter" && (!card.showProcess || card.session == nil) {
		var reactivateQuiet bool
		var quietRunSwap bool
		if kind == "started" {
			if card.settled {
				card.settled = false
				card.settledAt = time.Time{}
				reactivateQuiet = true
			}
			card.deliveredReplyKey = ""
			if card.activeRunID != runID {
				card.activeRunID = runID
				quietRunSwap = true
			}
			card.activeRunIDs[runID] = struct{}{}
			r.runToCard[runID] = card
		}
		r.mu.Unlock()
		if quietRunSwap || reactivateQuiet {
			r.updatePersistedCardRun(ctx, card, runID, strings.TrimSpace(strVal(ev.Data, "node_id")), strings.TrimSpace(strVal(ev.Data, "harness_instance_id")), strings.TrimSpace(strVal(ev.Data, "model")), reactivateQuiet)
		}
		return
	}

	now := r.now()
	var (
		needPersistRun bool
		reactivateCard bool
		newNodeID      string
		newHarness     string
		newModel       string
	)
	if card.subjectKind == "turn" {
		// Quota fallback or stale-session cold retry swaps run_id under the SAME turn_id.
		if !terminal && card.activeRunID != runID {
			if card.settled {
				reactivateCard = true
			}
			card.activeRunID = runID
			card.activeRunIDs[runID] = struct{}{}
			r.runToCard[runID] = card
			card.settled = false
			card.pauseFlush = false
			card.deliveredReplyKey = ""
			card.settledAt = time.Time{}
			card.snap.State = TurnStateRunning
			card.snap.RunID = runID
			card.snap.ErrorMessage = ""
			card.dirty = true
			if b := r.bindings[card.sessionKey]; b != nil && b.ThreadID == card.threadID {
				b.ActiveRunID = runID
				b.UpdatedAt = now
			}
			needPersistRun = true
		} else if card.settled {
			// Ignore duplicate/late run events (including duplicate run.terminal after reconcile, Opus P2-A).
			r.mu.Unlock()
			return
		}
	} else {
		// Matter card: track activeRunIDs as a set so parallel DAG steps do not thrash elapsed/status (Opus P2-6).
		if !terminal {
			if kind == "started" {
				card.deliveredReplyKey = ""
			}
			if card.settled && kind == "started" {
				card.startedAt = now
				card.snap.Tools = nil
				card.settled = false
				card.settledAt = time.Time{}
				reactivateCard = true
			} else if card.settled {
				r.mu.Unlock()
				return
			}
			if card.pauseFlush && kind == "started" {
				card.pauseFlush = false
				reactivateCard = true
			}
			if _, seen := card.activeRunIDs[runID]; !seen {
				card.activeRunIDs[runID] = struct{}{}
				r.runToCard[runID] = card
				needPersistRun = true
			}
			if card.activeRunID != runID {
				card.activeRunID = runID
				needPersistRun = true
			}
			card.snap.State = TurnStateRunning
			card.snap.RunID = runID
			card.snap.ErrorMessage = ""
		} else if card.settled {
			// Ignore duplicate terminal events for already settled single-run matters.
			r.mu.Unlock()
			return
		}
	}

	card.snap.RunID = runID
	card.snap.Elapsed = max(0, now.Sub(card.startedAt))
	if h := strings.TrimSpace(strVal(ev.Data, "harness_instance_id")); h != "" {
		card.harness = h
		card.snap.Harness = h
		newHarness = h
	}
	if m := strings.TrimSpace(strVal(ev.Data, "model")); m != "" {
		card.model = m
		card.snap.Model = m
		newModel = m
	}
	if n := strings.TrimSpace(strVal(ev.Data, "node_id")); n != "" {
		card.nodeID = n
		card.snap.NodeID = n
		newNodeID = n
	}

	switch kind {
	case "started":
		if card.subjectKind == "matter" {
			card.snap.Phase = fmt.Sprintf("已在 %s 启动执行…", fallbackStr(card.nodeID, "执行节点"))
		} else {
			card.snap.Phase = "Agent 已启动，正在思考…"
		}
		card.dirty = true
	case "progress":
		if card.showProcess && summary != "" {
			card.snap.Phase = summary
			card.dirty = true
		}
	case "tool_call":
		if card.showProcess {
			applyToolActivity(&card.snap.Tools, summary)
			card.snap.Phase = "执行工具：" + summary
			card.dirty = true
		}
	case "tool_result":
		if card.showProcess {
			completeToolActivity(&card.snap.Tools, summary, "done")
			card.dirty = true
		}
	case "tool_error":
		if card.showProcess {
			completeToolActivity(&card.snap.Tools, summary, "error")
			card.dirty = true
		}
	case "message", "message_delta":
		switch {
		case card.subjectKind == "matter":
			card.snap.Phase = "正在整理结论…"
			card.dirty = true
		case text != "":
			card.snap.Markdown = text
			card.snap.Phase = "正在输出回复…"
			card.dirty = true
		case summary != "" && card.snap.Markdown == "":
			card.snap.Markdown = summary
			card.dirty = true
		}
	}

	var (
		flushNow       bool
		settleDB       bool
		needTranscript bool
		deferToOpen    bool
		claimedReply   bool
		dKey           string
		sendVer        int64
		snapCopy       TurnCardSnapshot
		showProcess    = card.showProcess
		subjectKind    = card.subjectKind
		sess           = card.session
		opening        = card.openingCard
		target         = card.target
		reactionMsgID  = card.reactionMessageID
		reactionID     = card.reactionID
		postedSegments []string
	)

	if terminal {
		delete(card.activeRunIDs, runID)
		termState := strVal(ev.Data, "terminal_state")
		errorCode := strings.TrimSpace(strVal(ev.Data, "error_code"))
		errMsg := strings.TrimSpace(strVal(ev.Data, "error_message"))
		card.snap.TokensIn = int64Val(ev.Data, "tokens_in")
		card.snap.TokensOut = int64Val(ev.Data, "tokens_out")
		card.snap.CostUSD = floatVal(ev.Data, "cost_usd")

		switch {
		case card.subjectKind == "turn":
			isQuotaOrRateLimit := termState == "failed_quota" ||
				(termState == "failed_transient" && errorCode == "rate_limited")
			if isQuotaOrRateLimit {
				// Pause without settling or emitting a premature failure reply while Hub attempts
				// fallback handoff; if fallback exhausts, turn.terminal or reconcile will settle (Opus P2-2).
				card.snap.Phase = "配额或限流受限，正在尝试备选执行节点…"
				card.pauseFlush = true
				card.lastFlush = now
				card.dirty = false
				if card.showProcess && card.session != nil {
					card.version++
					sendVer = card.version
					snapCopy = cloneSnapshot(card.snap)
					flushNow = true
				}
				break
			}
			card.snap.ErrorMessage = errMsg
			if text != "" {
				card.snap.Markdown = text
			} else if card.snap.Markdown == "" && summary != "" {
				card.snap.Markdown = summary
			}
			if card.snap.Markdown == "" {
				needTranscript = true
			}
			if card.routingNote != "" && card.snap.Markdown != "" && !strings.Contains(card.snap.Markdown, card.routingNote) {
				card.snap.Markdown = strings.TrimSpace(card.snap.Markdown) + "\n\n> " + card.routingNote
			}
			toolFinal := "done"
			if termState != "succeeded" && termState != "" && termState != "canceled" {
				toolFinal = "error"
			}
			for i := range card.snap.Tools {
				if card.snap.Tools[i].Status == "running" {
					card.snap.Tools[i].Status = toolFinal
				}
			}
			switch termState {
			case "canceled":
				card.snap.State = TurnStateCanceled
				card.snap.Phase = "已中断"
			case "succeeded", "":
				card.snap.State = TurnStateCompleted
				card.snap.Phase = "已完成"
			default:
				card.snap.State = TurnStateFailed
				card.snap.Phase = "执行失败"
				if card.snap.ErrorMessage == "" {
					card.snap.ErrorMessage = summary
				}
			}
			if b := r.bindings[card.sessionKey]; b != nil && b.ActiveRunID == runID {
				b.ActiveRunID = ""
				b.UpdatedAt = now
			}
			card.settled = true
			card.pauseFlush = true
			card.settledAt = now
			card.lastFlush = now
			card.dirty = false
			card.version++
			sendVer = card.version
			postedSegments = slices.Clone(card.postedSegments)
			snapCopy = cloneSnapshot(card.snap)
			settleDB = true
			if showProcess && sess == nil && opening {
				// OpenTurnCard is currently in flight on dispatchPromptTurn; let it render the final
				// snapshot once when it returns instead of emitting a duplicate direct reply (Opus P2-F).
				deferToOpen = true
			} else {
				dKey = turnDeliveryKey(runID, card.snap.State)
				claimedReply = claimReplyDeliveryLocked(card, dKey)
				flushNow = claimedReply
			}
		case len(card.activeRunIDs) > 0:
			// Parallel DAG matter still has other running steps; keep card running and wait for
			// remaining steps or matter.milestone (Opus P2-6).
			if termState != "succeeded" && termState != "" && termState != "canceled" {
				completeToolActivity(&card.snap.Tools, summary, "error")
			} else {
				completeToolActivity(&card.snap.Tools, summary, "done")
			}
			card.dirty = true
			if now.Sub(card.lastFlush) >= r.cfg.CardFlushInterval {
				card.lastFlush = now
				card.dirty = false
				card.version++
				sendVer = card.version
				snapCopy = cloneSnapshot(card.snap)
				flushNow = true
			}
		default:
			toolFinal := "done"
			if termState != "succeeded" && termState != "" && termState != "canceled" {
				toolFinal = "error"
			}
			for i := range card.snap.Tools {
				if card.snap.Tools[i].Status == "running" {
					card.snap.Tools[i].Status = toolFinal
				}
			}
			isQuotaOrRateLimit := termState == "failed_quota" ||
				(termState == "failed_transient" && errorCode == "rate_limited")
			switch {
			case termState == "succeeded" || termState == "":
				// Freeze elapsed and pause 5s ticks while waiting for matter.milestone or open Gate (Opus P1-1).
				card.snap.Phase = "执行完成，正在汇总回传…"
				card.pauseFlush = true
			case termState == "canceled":
				card.snap.State = TurnStateCanceled
				card.snap.Phase = "已中断"
				card.settled = true
				card.pauseFlush = true
				card.settledAt = now
				settleDB = true
			case isQuotaOrRateLimit:
				// Pause 5s ticks while Hub attempts fallback; next run.started will unpause.
				card.snap.Phase = "配额或限流受限，正在尝试备选执行节点…"
				card.pauseFlush = true
			default:
				card.snap.State = TurnStateFailed
				card.snap.Phase = "执行失败"
				card.snap.ErrorMessage = fallbackStr(errMsg, summary)
				card.snap.Markdown = fmt.Sprintf("子任务 **%s** 在 **%s** 执行失败。", card.title, fallbackStr(card.nodeID, "执行节点"))
				card.settled = true
				card.pauseFlush = true
				card.settledAt = now
				settleDB = true
			}
			card.lastFlush = now
			card.dirty = false
			card.version++
			sendVer = card.version
			snapCopy = cloneSnapshot(card.snap)
			flushNow = true
		}
	} else if card.showProcess && card.session != nil && card.dirty && now.Sub(card.lastFlush) >= r.cfg.CardFlushInterval {
		card.lastFlush = now
		card.dirty = false
		card.version++
		sendVer = card.version
		snapCopy = cloneSnapshot(card.snap)
		flushNow = true
	}
	r.mu.Unlock()

	if needPersistRun && !settleDB {
		r.updatePersistedCardRun(ctx, card, runID, newNodeID, newHarness, newModel, reactivateCard)
	}
	if terminal && subjectKind == "turn" && settleDB {
		if reactionMsgID != "" && reactionID != "" {
			if rp, ok := r.plugin.(ReactionPlugin); ok {
				if err := rp.RemoveReaction(ctx, reactionMsgID, reactionID); err != nil {
					r.logger.Debug("remove working reaction failed", "message_id", reactionMsgID, "err", err)
				}
			}
		}
	}
	if deferToOpen {
		if needTranscript {
			if recovered, err := r.hub.GetRunTranscript(ctx, runID); err == nil && recovered != "" {
				var (
					postSess TurnCardSession
					postVer  int64
					postSnap TurnCardSnapshot
				)
				r.mu.Lock()
				if card.snap.Markdown == "" {
					card.snap.Markdown = recovered
				}
				if card.session != nil && !card.openingCard {
					card.version++
					postVer = card.version
					postSess = card.session
					postSnap = cloneSnapshot(card.snap)
				}
				r.mu.Unlock()
				if postSess != nil {
					if err := r.sendCardSnapshot(ctx, card, postSess, postVer, postSnap); err != nil {
						r.logger.Warn("push recovered transcript after card open failed", "run_id", runID, "err", err)
					}
				}
			}
		}
		return
	}
	if !flushNow {
		return
	}
	if needTranscript {
		if recovered, err := r.hub.GetRunTranscript(ctx, runID); err == nil && recovered != "" {
			snapCopy.Markdown = recovered
		}
		r.mu.Lock()
		rNote := card.routingNote
		r.mu.Unlock()
		if rNote != "" && snapCopy.Markdown != "" && !strings.Contains(snapCopy.Markdown, rNote) {
			snapCopy.Markdown = strings.TrimSpace(snapCopy.Markdown) + "\n\n> " + rNote
		}
	}
	if subjectKind == "turn" && !showProcess {
		if !terminal || !settleDB || !claimedReply {
			return
		}
		ok := r.deliverDirectTurnReply(ctx, runID, target, snapCopy, postedSegments)
		r.finishReplyDelivery(card, dKey, ok)
		if ok {
			r.settlePersistedCard(ctx, card, sendVer)
		}
		return
	}
	delivered := true
	if sess != nil {
		if err := r.sendCardSnapshot(ctx, card, sess, sendVer, snapCopy); err != nil {
			r.logger.Warn("update live card failed", "subject", card.subjectKey, "run_id", runID, "terminal", terminal, "err", err)
			if terminal && settleDB && subjectKind == "turn" && claimedReply {
				// Fallback to quoted reply if in-place card update fails on terminal (e.g. expired edit window).
				delivered = r.deliverDirectTurnReply(ctx, runID, target, snapCopy, postedSegments)
			}
		}
	} else if terminal && settleDB && subjectKind == "turn" && claimedReply {
		delivered = r.deliverDirectTurnReply(ctx, runID, target, snapCopy, postedSegments)
	}
	if dKey != "" {
		r.finishReplyDelivery(card, dKey, delivered)
	}
	// For matter cards, leave DB settling to handleMatterMilestoneSSE/reconcile so a crash between
	// run.terminal(failed_fatal) and matter.milestone never drops the quoted failure reply.
	if settleDB && delivered && (subjectKind == "turn" || snapCopy.State == TurnStateCanceled) {
		r.settlePersistedCard(ctx, card, sendVer)
	}
}

func (r *Runtime) deliverDirectTurnReply(ctx context.Context, runID string, target ReplyTarget, snap TurnCardSnapshot, postedSegments []string) bool {
	reply := strings.TrimSpace(snap.Markdown)
	if len(postedSegments) > 0 && snap.State == TurnStateCompleted {
		if reply == "" || isDuplicateOfPosted(reply, postedSegments) {
			return true
		}
	}
	if reply == "" {
		switch snap.State {
		case TurnStateFailed:
			reply = "执行失败：" + fallbackStr(snap.ErrorMessage, "未知错误")
		case TurnStateCanceled:
			reply = "任务已中断。"
		case TurnStateRunning, TurnStateCompleted:
			reply = "已完成。"
		}
	}
	if rmp, ok := r.plugin.(RichMessagePlugin); ok {
		if _, err := rmp.SendRichMessage(ctx, target, RichMessage{Markdown: reply}); err != nil {
			r.logger.Warn("send direct rich final reply failed", "run_id", runID, "err", err)
			return false
		}
		return true
	}
	if err := r.plugin.SendText(ctx, target, reply); err != nil {
		r.logger.Warn("send direct final reply failed", "run_id", runID, "err", err)
		return false
	}
	return true
}

func (r *Runtime) lookupCardLocked(runID, turnID, matterID string) *liveCard {
	if runID != "" {
		if c := r.runToCard[runID]; c != nil {
			return c
		}
	}
	if turnID != "" {
		if c := r.cards[liveCardSubjectKey("turn", turnID, "", "")]; c != nil {
			return c
		}
	}
	if matterID != "" {
		if c := r.cards[liveCardSubjectKey("matter", "", matterID, "")]; c != nil {
			return c
		}
	}
	return nil
}

func (r *Runtime) handleMatterCreatedSSE(ctx context.Context, ev SSEEvent) {
	originThreadID := strVal(ev.Data, "origin_thread_id")
	matterID := strVal(ev.Data, "matter_id")
	matterThreadID := strVal(ev.Data, "thread_id")
	eventSource := strings.ToLower(strings.TrimSpace(strVal(ev.Data, "source_channel")))
	if originThreadID == "" || matterID == "" {
		return
	}
	ownTag := r.sourceChannelTag()
	if eventSource == "" || eventSource != ownTag {
		return
	}
	subjKey := liveCardSubjectKey("matter", "", matterID, "")
	lookupOrigin := func() (ReplyTarget, string, bool, bool) {
		r.mu.Lock()
		defer r.mu.Unlock()
		if _, exists := r.cards[subjKey]; exists {
			return ReplyTarget{}, "", false, true
		}
		if key, ok := r.threadToKey[originThreadID]; ok {
			if b := r.bindings[key]; b != nil && b.Target.ChatID != "" {
				return b.Target, key, r.effectiveShowProcessLocked(b), false
			}
		}
		return ReplyTarget{}, "", !r.cfg.HideProcess, false
	}
	target, sessionKey, bindingShowProcess, dup := lookupOrigin()
	if dup {
		return
	}
	if target.ChatID == "" {
		r.syncBindingsFromHub(ctx)
		target, sessionKey, bindingShowProcess, dup = lookupOrigin()
		if dup || target.ChatID == "" {
			return
		}
	}

	// Inherit the originating Turn's show_process snapshot; fall back to binding preference only when absent.
	showProcess := bindingShowProcess
	if rawSP, ok := ev.Data["show_process"].(bool); ok {
		showProcess = rawSP
	}

	originMsgID := strings.TrimSpace(strVal(ev.Data, "origin_message_id"))
	target.ReplyToMessageID = originMsgID
	title := fallbackStr(strings.TrimSpace(strVal(ev.Data, "title")), "后台任务")
	runID := strings.TrimSpace(strVal(ev.Data, "run_id"))
	nodeID := strings.TrimSpace(strVal(ev.Data, "node_id"))
	harness := strings.TrimSpace(strVal(ev.Data, "harness"))
	model := strings.TrimSpace(strVal(ev.Data, "model"))
	readOnly := boolVal(ev.Data, "readonly")
	webURL := r.threadWebURL(fallbackStr(matterThreadID, originThreadID))

	nodeDesc := fallbackStr(nodeID, "执行节点")
	modeDesc := "后台执行"
	if readOnly {
		modeDesc = "只读模式"
	}
	now := r.now()

	// When show_process is false, skip live handoff cards completely and send a single concise
	// quoted receipt (zero periodic refreshes, zero process/command disclosure, zero card state).
	if !showProcess {
		receiptMD := fmt.Sprintf("已转交 **%s**（%s）处理 **%s**，完成后会自动引用原消息回传结论。", nodeDesc, modeDesc, title)
		if rmp, ok := r.plugin.(RichMessagePlugin); ok {
			msg := RichMessage{Markdown: receiptMD}
			if webURL != "" {
				msg.FooterLinks = []MessageLink{{Label: "查看详情", URL: webURL}}
			}
			sentMsgID, err := rmp.SendRichMessage(ctx, target, msg)
			if err != nil {
				r.logger.Warn("send quiet handoff receipt failed", "matter_id", matterID, "err", err)
			} else if sentMsgID = strings.TrimSpace(sentMsgID); sentMsgID != "" && matterThreadID != "" {
				if refErr := r.hub.RecordChannelMessageRef(ctx, RecordChannelMessageRefRequest{
					Channel:           ownTag,
					ExternalMessageID: sentMsgID,
					ThreadID:          matterThreadID,
				}); refErr != nil {
					r.logger.Debug("record quiet handoff receipt ref failed", "message_id", sentMsgID, "err", refErr)
				}
			}
		} else {
			if webURL != "" {
				receiptMD += "\n" + webURL
			}
			if err := r.plugin.SendText(ctx, target, receiptMD); err != nil {
				r.logger.Warn("send quiet handoff receipt text failed", "matter_id", matterID, "err", err)
			}
		}
		card := newLiveCard("matter", subjKey)
		card.sessionKey = sessionKey
		card.threadID = fallbackStr(matterThreadID, originThreadID)
		card.matterID = matterID
		card.originMsgID = originMsgID
		card.target = target
		card.showProcess = false
		card.readOnly = readOnly
		card.title = title
		card.nodeID = nodeID
		card.harness = harness
		card.model = model
		card.startedAt = now
		card.activeRunID = runID
		if runID != "" {
			card.activeRunIDs[runID] = struct{}{}
		}
		card.pauseFlush = true
		card.snap.WebURL = webURL
		r.mu.Lock()
		r.cards[subjKey] = card
		if runID != "" {
			r.runToCard[runID] = card
		}
		r.mu.Unlock()
		// Persist quiet handoff row (render_state_json="{}") so missed completion milestones
		// during SSE disconnect or restart are still delivered via reconcile (Opus P1-1).
		r.persistNewLiveCard(ctx, card)
		return
	}

	phase := fmt.Sprintf("已转交 %s（%s），完成后结论会自动回传", nodeDesc, modeDesc)
	body := fmt.Sprintf("已转交 **%s**（%s）处理 **%s**，完成后会自动将结论发回本对话，无需等待。", nodeDesc, modeDesc, title)
	snap := TurnCardSnapshot{
		State:    TurnStateRunning,
		MatterID: matterID,
		RunID:    runID,
		Title:    title,
		NodeID:   nodeID,
		Harness:  harness,
		Model:    model,
		Phase:    phase,
		Markdown: body,
		WebURL:   webURL,
	}
	card := newLiveCard("matter", subjKey)
	card.sessionKey = sessionKey
	card.threadID = fallbackStr(matterThreadID, originThreadID)
	card.matterID = matterID
	card.originMsgID = originMsgID
	card.target = target
	card.showProcess = true
	card.readOnly = readOnly
	card.title = title
	card.nodeID = nodeID
	card.harness = harness
	card.model = model
	card.startedAt = now
	card.snap = cloneSnapshot(snap)
	card.lastFlush = now
	card.activeRunID = runID
	if runID != "" {
		card.activeRunIDs[runID] = struct{}{}
	}

	r.mu.Lock()
	r.sweepSettledCardsLocked(now)
	r.cards[subjKey] = card
	if runID != "" {
		r.runToCard[runID] = card
	}
	r.mu.Unlock()

	// Persist empty-handle row BEFORE OpenTurnCard so crash or open failure never loses completion delivery (Opus P2-6).
	r.persistNewLiveCard(ctx, card)

	cardSess, err := r.plugin.OpenTurnCard(ctx, TurnCardOpenRequest{
		Target:   target,
		Snapshot: snap,
	})
	if err != nil {
		r.logger.Warn("open handoff card failed", "matter_id", matterID, "err", err)
		return
	}
	if pcs, okP := cardSess.(PersistableCardSession); okP {
		pcs.SetOnStateChange(r.makeCardStateChangeHook(card))
	}
	if msgID := strings.TrimSpace(cardSess.MessageID()); msgID != "" && matterThreadID != "" {
		if refErr := r.hub.RecordChannelMessageRef(ctx, RecordChannelMessageRefRequest{
			Channel:           ownTag,
			ExternalMessageID: msgID,
			ThreadID:          matterThreadID,
		}); refErr != nil {
			r.logger.Debug("record handoff card ref failed", "message_id", msgID, "err", refErr)
		}
	}
	r.mu.Lock()
	card.session = cardSess
	r.mu.Unlock()
	r.updatePersistedCardHandle(ctx, card, cardSess)
}

func (r *Runtime) handleMatterMilestoneSSE(ctx context.Context, ev SSEEvent) {
	matterID := strVal(ev.Data, "matter_id")
	toState := strVal(ev.Data, "to_state")
	title := strVal(ev.Data, "title")
	text := strVal(ev.Data, "text")
	outcome := strings.TrimSpace(strVal(ev.Data, "outcome"))
	errorCode := strings.TrimSpace(strVal(ev.Data, "error_code"))
	isFailureMilestone := isStructuredFailureMilestone(outcome, errorCode)

	if rawEsc, ok := ev.Data["escalate_external"]; ok {
		if esc, okBool := rawEsc.(bool); okBool && !esc {
			// Even when outbound push is suppressed (quiet hours, rate limit, or manual Web UI close),
			// settle any non-running milestone state in place so cards never stay stuck "执行中" (Opus P1-1).
			if matterID != "" && (toState == "done" || toState == "canceled" || toState == "verifying" || toState == "waiting_human") {
				r.settleMatterCardSilently(ctx, matterID, title, toState, isFailureMilestone, text)
			}
			return
		}
	}
	originThreadID := strVal(ev.Data, "origin_thread_id")
	eventSource := strings.ToLower(strings.TrimSpace(strVal(ev.Data, "source_channel")))
	targetChannel := strings.ToLower(strings.TrimSpace(strVal(ev.Data, "target_channel")))
	matterThreadID := strVal(ev.Data, "matter_thread_id")
	if matterID == "" {
		return
	}
	ownTag := r.sourceChannelTag()
	if targetChannel != "" && targetChannel != ownTag {
		// Hub explicitly stamped target_channel to a different bot instance; never cross-deliver.
		return
	}
	if strings.Contains(eventSource, ":") && eventSource != ownTag {
		// Milestone originated from a different channel instance (e.g. "feishu:work" vs "feishu:personal").
		return
	}
	if originThreadID == "" && targetChannel != ownTag {
		return
	}
	lookupOriginTarget := func() (target ReplyTarget, skipDuplicate bool) {
		r.mu.Lock()
		defer r.mu.Unlock()
		key, ok := r.threadToKey[originThreadID]
		var b *SessionBinding
		if ok {
			b = r.bindings[key]
		}
		// Skip if the matter's own thread is already directly bound to the same chat to avoid duplicate pings.
		if matterThreadID != "" {
			if mKey, mOK := r.threadToKey[matterThreadID]; mOK && ok && mKey == key {
				return ReplyTarget{}, true
			}
		}
		if b == nil || b.Target.ChatID == "" {
			return ReplyTarget{}, false
		}
		t := b.Target
		t.ReplyToMessageID = ""
		return t, false
	}
	target, skipDup := lookupOriginTarget()
	if skipDup {
		return
	}
	if target.ChatID == "" && (eventSource == ownTag || targetChannel == ownTag) {
		// Re-hydrate Hub-persisted bindings once after restarts before falling back to DefaultOwnerTarget.
		if originThreadID != "" {
			r.syncBindingsFromHub(ctx)
			target, skipDup = lookupOriginTarget()
			if skipDup {
				return
			}
		}
		if target.ChatID == "" {
			target = r.plugin.DefaultOwnerTarget()
			target.ReplyToMessageID = ""
		}
	}
	if target.ChatID == "" {
		return
	}

	if text == "" {
		text = fmt.Sprintf("派生事项 **%s** 状态已更新为 `%s`。", fallbackStr(title, matterID), toState)
	}
	cleanBody := cleanMilestoneNarrative(text)
	targetThread := fallbackStr(matterThreadID, originThreadID)
	detailURL := r.threadWebURL(targetThread)
	now := r.now()

	subjKey := liveCardSubjectKey("matter", "", matterID, "")
	var (
		card             *liveCard
		sess             TurnCardSession
		hoOriginMsgID    string
		hoSnap           TurnCardSnapshot
		hoElapsed        time.Duration
		hoWithinWin      bool
		hoPostedSegments []string
		hasCardSession   bool
		dKey             string
		claimedReply     = true
		settleVer        int64
	)
	r.mu.Lock()
	if existing := r.cards[subjKey]; existing != nil {
		card = existing
		if existing.snap.State == TurnStateFailed && toState == "waiting_human" {
			isFailureMilestone = true
		}
		dKey = matterDeliveryKey(existing.activeRunID, toState, isFailureMilestone)
		if dKey != "" {
			claimedReply = claimReplyDeliveryLocked(existing, dKey)
		}
		if !claimedReply {
			r.mu.Unlock()
			return
		}
		hoOriginMsgID = existing.originMsgID
		hoPostedSegments = slices.Clone(existing.postedSegments)
		if (existing.settled || existing.pauseFlush) && existing.snap.Elapsed > 0 {
			hoElapsed = existing.snap.Elapsed
		} else {
			hoElapsed = max(0, now.Sub(existing.startedAt))
		}
		hoWithinWin = hoElapsed <= handoffInPlaceWindow
		sess = existing.session
		hasCardSession = sess != nil && existing.showProcess
		hoSnap = cloneSnapshot(existing.snap)
		hoSnap.MatterID = matterID
		hoSnap.Title = fallbackStr(title, existing.title)
		hoSnap.NodeID = fallbackStr(hoSnap.NodeID, existing.nodeID)
		hoSnap.Harness = fallbackStr(hoSnap.Harness, existing.harness)
		hoSnap.Model = fallbackStr(hoSnap.Model, existing.model)
		hoSnap.Elapsed = hoElapsed
		hoSnap.WebURL = fallbackStr(detailURL, hoSnap.WebURL)
		toolFinal := "done"
		if isFailureMilestone {
			toolFinal = "error"
		}
		for i := range hoSnap.Tools {
			if hoSnap.Tools[i].Status == "running" {
				hoSnap.Tools[i].Status = toolFinal
			}
		}
		if toState != "waiting_human" || isFailureMilestone {
			existing.settled = true
			existing.settledAt = now
		}
		existing.pauseFlush = true
		existing.lastFlush = now
		existing.dirty = false
		clear(existing.activeRunIDs)
		existing.version++
		settleVer = existing.version
	}
	r.mu.Unlock()

	cardState, phase := milestoneCardStateAndPhase(toState, isFailureMilestone)

	// Smart completion delivery:
	// 1. Short (<= 15m) cancellation settles the handoff card quietly in place without an extra message.
	// 2. If the worker already sent the identical conclusion via quoted alex_post_update, settle the
	//    handoff card in place and skip sending a duplicate completion reply.
	// 3. Otherwise (done / verifying / waiting_human / failure), settle any live handoff card compactly
	//    AND send one native quote-reply to the originating user message so interleaved conversations
	//    stay clearly linked and mobile notifies.
	alreadyPosted := toState == "done" && len(hoPostedSegments) > 0 && isDuplicateOfPosted(cleanBody, hoPostedSegments)
	if hasCardSession && ((toState == "canceled" && hoWithinWin) || alreadyPosted) {
		hoSnap.State = TurnStateCompleted
		hoSnap.Phase = "已完成 · 结论已引用原消息回传"
		hoSnap.Markdown = fmt.Sprintf("已完成 **%s**，结论已引用原消息回传。", fallbackStr(title, hoSnap.Title))
		if toState == "canceled" {
			hoSnap.State = TurnStateCanceled
			hoSnap.Phase = "已取消"
			hoSnap.Markdown = cleanBody
		}
		uErr := r.sendCardSnapshot(ctx, card, sess, settleVer, hoSnap)
		if uErr == nil {
			r.finishReplyDelivery(card, dKey, true)
			r.settlePersistedCard(ctx, card, settleVer)
			return
		}
		r.logger.Warn("in-place handoff card update failed; falling back to reply", "matter_id", matterID, "err", uErr)
	} else if hasCardSession {
		settledSnap := cloneSnapshot(hoSnap)
		settledSnap.State = cardState
		settledSnap.Phase = phase
		switch {
		case isFailureMilestone:
			settledSnap.ErrorMessage = fallbackStr(settledSnap.ErrorMessage, cleanBody)
			settledSnap.Markdown = fmt.Sprintf("子任务 **%s** 执行失败，详情已引用原消息回复。", fallbackStr(title, settledSnap.Title))
		case toState == "done":
			settledSnap.Phase = "已完成 · 结论已回复下方"
			settledSnap.Markdown = fmt.Sprintf("已完成 **%s**，结论已引用原消息回复下方。", fallbackStr(title, settledSnap.Title))
		case toState == "verifying":
			settledSnap.Phase = "待确认验收 · 详见下方回复"
			settledSnap.Markdown = fmt.Sprintf("已完成 **%s**（待验收），结论已引用原消息回复下方。", fallbackStr(title, settledSnap.Title))
		case toState == "canceled":
			settledSnap.Markdown = cleanBody
		default:
			settledSnap.Markdown = cleanBody
		}
		if uErr := r.sendCardSnapshot(ctx, card, sess, settleVer, settledSnap); uErr != nil {
			r.logger.Debug("settle handoff card before milestone reply failed", "matter_id", matterID, "err", uErr)
		}
	}
	if target.ReplyToMessageID == "" {
		if hoOriginMsgID != "" {
			target.ReplyToMessageID = hoOriginMsgID
		} else if fallbackOriginMsgID := strings.TrimSpace(strVal(ev.Data, "origin_message_id")); fallbackOriginMsgID != "" {
			target.ReplyToMessageID = fallbackOriginMsgID
		}
	}
	sent := r.deliverMatterMilestoneReply(ctx, target, matterID, matterThreadID, title, toState, isFailureMilestone, cleanBody, detailURL, hoSnap, hoElapsed)
	if card != nil {
		r.finishReplyDelivery(card, dKey, sent)
		if sent && (toState != "waiting_human" || isFailureMilestone) {
			r.settlePersistedCard(ctx, card, settleVer)
		}
	}
}

func (r *Runtime) deliverMatterMilestoneReply(
	ctx context.Context,
	target ReplyTarget,
	matterID, matterThreadID, title, toState string,
	isFailureMilestone bool,
	cleanBody, detailURL string,
	hoSnap TurnCardSnapshot,
	hoElapsed time.Duration,
) bool {
	if rmp, ok := r.plugin.(RichMessagePlugin); ok {
		cleanTitle := fallbackStr(title, "事项进展")
		stateLabel := milestoneTitleSuffix(toState)
		if isFailureMilestone {
			stateLabel = "执行失败"
		}
		if stateLabel != "" {
			cleanTitle = cleanTitle + " · " + stateLabel
		}
		msg := RichMessage{
			Title:    cleanTitle,
			Markdown: cleanBody,
		}
		if detailURL != "" {
			msg.FooterLinks = []MessageLink{{Label: "查看详情", URL: detailURL}}
		}
		msgID, err := rmp.SendRichMessage(ctx, target, msg)
		if err != nil {
			r.logger.Warn("send matter milestone rich message failed", "matter_id", matterID, "err", err)
			return false
		}
		if msgID = strings.TrimSpace(msgID); msgID != "" && matterThreadID != "" {
			if refErr := r.hub.RecordChannelMessageRef(ctx, RecordChannelMessageRefRequest{
				Channel:           r.sourceChannelTag(),
				ExternalMessageID: msgID,
				ThreadID:          matterThreadID,
			}); refErr != nil {
				r.logger.Debug("record milestone rich message ref failed", "message_id", msgID, "err", refErr)
			}
		}
		return true
	}

	cardState, phase := milestoneCardStateAndPhase(toState, isFailureMilestone)
	snap := TurnCardSnapshot{
		State:    cardState,
		MatterID: matterID,
		RunID:    hoSnap.RunID,
		Title:    fallbackStr(title, "派生事项进展"),
		NodeID:   hoSnap.NodeID,
		Harness:  hoSnap.Harness,
		Model:    hoSnap.Model,
		Elapsed:  hoElapsed,
		Phase:    phase,
		Markdown: cleanBody,
		WebURL:   detailURL,
	}
	if isFailureMilestone {
		snap.ErrorMessage = fallbackStr(hoSnap.ErrorMessage, cleanBody)
	}
	cardSess, err := r.plugin.OpenTurnCard(ctx, TurnCardOpenRequest{Target: target, Snapshot: snap})
	if err != nil {
		if sErr := r.plugin.SendText(ctx, target, cleanBody+"\n"+detailURL); sErr != nil {
			r.logger.Warn("send matter milestone fallback text failed", "matter_id", matterID, "err", sErr)
			return false
		}
		return true
	}
	if msgID := strings.TrimSpace(cardSess.MessageID()); msgID != "" && matterThreadID != "" {
		if refErr := r.hub.RecordChannelMessageRef(ctx, RecordChannelMessageRefRequest{
			Channel:           r.sourceChannelTag(),
			ExternalMessageID: msgID,
			ThreadID:          matterThreadID,
		}); refErr != nil {
			r.logger.Debug("record milestone card message ref failed", "message_id", msgID, "err", refErr)
		}
	}
	return true
}

func isStructuredFailureMilestone(outcome, errorCode string) bool {
	switch strings.ToLower(strings.TrimSpace(outcome)) {
	case "failed", "quota_exhausted":
		return true
	}
	switch strings.ToLower(strings.TrimSpace(errorCode)) {
	case "dag_failed", "run_failed", "quota_exhausted":
		return true
	}
	return false
}

func milestoneCardStateAndPhase(toState string, isFailure bool) (TurnState, string) {
	switch toState {
	case "waiting_human":
		if isFailure {
			return TurnStateFailed, "执行失败"
		}
		return TurnStateCompleted, "等待你的决策"
	case "verifying":
		return TurnStateCompleted, "待你确认验收"
	case "done":
		return TurnStateCompleted, "已完成"
	case "canceled":
		return TurnStateCanceled, "已取消"
	default:
		return TurnStateCompleted, "事项状态更新"
	}
}

func (r *Runtime) handleThreadUpdateSSE(ctx context.Context, ev SSEEvent) {
	threadID := strVal(ev.Data, "thread_id")
	runID := strVal(ev.Data, "run_id")
	matterID := strings.TrimSpace(strVal(ev.Data, "matter_id"))
	markdown := strings.TrimSpace(strVal(ev.Data, "markdown"))
	if threadID == "" || markdown == "" {
		return
	}
	eventSource := strings.ToLower(strings.TrimSpace(strVal(ev.Data, "source_channel")))
	ownTag := r.sourceChannelTag()
	if strings.Contains(eventSource, ":") && eventSource != ownTag {
		return
	}

	var target ReplyTarget
	r.mu.Lock()
	if runID != "" {
		if card := r.runToCard[runID]; card != nil {
			card.postedSegments = append(card.postedSegments, markdown)
			if card.target.ChatID != "" {
				target = card.target
			}
			if target.ReplyToMessageID == "" && card.originMsgID != "" {
				target.ReplyToMessageID = card.originMsgID
			}
		}
	}
	if matterID != "" {
		if card := r.cards[liveCardSubjectKey("matter", "", matterID, "")]; card != nil {
			if runID == "" || r.runToCard[runID] != card {
				card.postedSegments = append(card.postedSegments, markdown)
			}
			if target.ChatID == "" && card.target.ChatID != "" {
				target = card.target
			}
			if target.ReplyToMessageID == "" && card.originMsgID != "" {
				target.ReplyToMessageID = card.originMsgID
			}
		}
	}
	if target.ChatID == "" {
		if key, ok := r.threadToKey[threadID]; ok {
			if b := r.bindings[key]; b != nil && b.Target.ChatID != "" {
				target = b.Target
				target.ReplyToMessageID = ""
			}
		}
	}
	r.mu.Unlock()

	if target.ChatID == "" && eventSource == ownTag {
		r.syncBindingsFromHub(ctx)
		r.mu.Lock()
		if key, ok := r.threadToKey[threadID]; ok {
			if b := r.bindings[key]; b != nil && b.Target.ChatID != "" {
				target = b.Target
				target.ReplyToMessageID = ""
			}
		}
		r.mu.Unlock()
		if target.ChatID == "" {
			target = r.plugin.DefaultOwnerTarget()
			target.ReplyToMessageID = ""
		}
	}
	if target.ChatID == "" {
		return
	}
	if replyTo := strings.TrimSpace(strVal(ev.Data, "reply_to_message_id")); replyTo != "" && target.ReplyToMessageID == "" {
		target.ReplyToMessageID = replyTo
	}

	msg := RichMessage{
		Title:    strings.TrimSpace(strVal(ev.Data, "title")),
		Markdown: markdown,
	}
	if linkURL := strings.TrimSpace(strVal(ev.Data, "link_url")); linkURL != "" {
		msg.FooterLinks = []MessageLink{{
			Label: fallbackStr(strings.TrimSpace(strVal(ev.Data, "link_label")), "查看详情"),
			URL:   linkURL,
		}}
	}
	if rmp, ok := r.plugin.(RichMessagePlugin); ok {
		sentMsgID, err := rmp.SendRichMessage(ctx, target, msg)
		if err != nil {
			r.logger.Warn("send thread update rich message failed", "thread_id", threadID, "run_id", runID, "err", err)
			return
		}
		if sentMsgID = strings.TrimSpace(sentMsgID); sentMsgID != "" {
			if refErr := r.hub.RecordChannelMessageRef(ctx, RecordChannelMessageRefRequest{
				Channel:           r.sourceChannelTag(),
				ExternalMessageID: sentMsgID,
				ThreadID:          threadID,
				TurnID:            strVal(ev.Data, "turn_id"),
			}); refErr != nil {
				r.logger.Debug("record thread update message ref failed", "message_id", sentMsgID, "err", refErr)
			}
		}
		return
	}
	fallbackText := markdown
	if msg.Title != "" {
		fallbackText = "**" + msg.Title + "**\n\n" + fallbackText
	}
	if len(msg.FooterLinks) > 0 {
		fallbackText += "\n" + msg.FooterLinks[0].URL
	}
	if err := r.plugin.SendText(ctx, target, fallbackText); err != nil {
		r.logger.Warn("send thread update text fallback failed", "thread_id", threadID, "run_id", runID, "err", err)
	}
}

func milestoneTitleSuffix(toState string) string {
	switch toState {
	case "waiting_human":
		return "待决策"
	case "verifying":
		return "待确认"
	case "done":
		return "已完成"
	case "canceled":
		return "已取消"
	default:
		return ""
	}
}

func cleanMilestoneNarrative(raw string) string {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "派生事项 ") {
		if _, after, ok := strings.Cut(s, "」："); ok {
			rest := strings.TrimSpace(after)
			if rest != "" {
				return rest
			}
		}
		if _, after, ok := strings.Cut(s, "」:"); ok {
			rest := strings.TrimSpace(after)
			if rest != "" {
				return rest
			}
		}
	}
	return s
}

func isDuplicateOfPosted(finalReply string, posted []string) bool {
	normFinal := normalizeCompactSegment(finalReply)
	if normFinal == "" {
		return true
	}
	for _, seg := range posted {
		normSeg := normalizeCompactSegment(seg)
		if normSeg == "" {
			continue
		}
		if normFinal == normSeg {
			return true
		}
	}
	return false
}

func normalizeCompactSegment(s string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
}

func (r *Runtime) handleGateOpenedSSE(ctx context.Context, ev SSEEvent) {
	gateMap := ev.Data
	if nested, ok := ev.Data["gate"].(map[string]any); ok {
		gateMap = nested
	}
	gateID := strVal(gateMap, "id")
	if gateID == "" {
		return
	}
	matterID := strVal(gateMap, "matter_id")
	threadID := strVal(gateMap, "thread_id")
	runID := strVal(gateMap, "run_id")

	// Pause/settle any tracked live card for this matter/run/thread BEFORE checking presence suppression,
	// so cards never keep ticking "执行中" while blocked on a human decision Gate (Opus P1-1).
	r.pauseLiveCardForGate(ctx, matterID, threadID, runID)

	// Respect Hub's presence escalation flag when provided.
	if rawEsc, exists := ev.Data["escalate_external"]; exists {
		if esc, ok := rawEsc.(bool); ok && !esc {
			r.logger.Debug("skipping gate escalation suppressed by Hub presence", "reason", strVal(ev.Data, "presence_reason"))
			return
		}
	}

	eventSource := strings.ToLower(strings.TrimSpace(strVal(ev.Data, "source_channel")))
	targetChannel := strings.ToLower(strings.TrimSpace(strVal(ev.Data, "target_channel")))
	if targetChannel != "" && targetChannel != r.sourceChannelTag() {
		// Hub explicitly stamped target_channel to another instance (single-choice system default or origin bot).
		return
	}

	lookupGateTarget := func() ReplyTarget {
		r.mu.Lock()
		defer r.mu.Unlock()
		if matterID != "" {
			if key, ok := r.matterToKey[matterID]; ok {
				if b := r.bindings[key]; b != nil && b.Target.ChatID != "" {
					t := b.Target
					t.ReplyToMessageID = ""
					return t
				}
			}
		}
		if threadID != "" {
			if key, ok := r.threadToKey[threadID]; ok {
				if b := r.bindings[key]; b != nil && b.Target.ChatID != "" {
					t := b.Target
					t.ReplyToMessageID = ""
					return t
				}
			}
		}
		return ReplyTarget{}
	}
	target := lookupGateTarget()
	if target.ChatID == "" && eventSource == r.sourceChannelTag() {
		r.syncBindingsFromHub(ctx)
		target = lookupGateTarget()
	}

	if target.ChatID == "" {
		if targetChannel != r.sourceChannelTag() && !r.shouldDeliverUnboundGate(eventSource) {
			r.logger.Debug("skipping gate escalation owned by another channel or unbound-disabled",
				"gate_id", gateID, "event_source", eventSource, "target_channel", targetChannel, "instance_source", r.sourceChannelTag())
			return
		}
		target = r.plugin.DefaultOwnerTarget()
	}
	gateKind := strVal(gateMap, "kind")
	ownerOnlyDelivery := boolVal(ev.Data, "owner_only_delivery") || isSensitiveGateKind(gateKind)
	divertedToOwnerDM := false
	if ownerOnlyDelivery {
		// Kill Opus N1: privileged approval cards (secret_grant, high_risk_tool, permission_request,
		// code_merge, budget_cap, outbound_send, mitigation_approval) MUST ONLY be delivered to the
		// verified Owner's private DM — NEVER to shared group chats or non-owner P2P chats.
		ownerTarget := r.plugin.DefaultOwnerTarget()
		if ownerTarget.ChatID == "" {
			r.logger.Warn("suppressed sensitive gate card: no verified owner DM target configured", "gate_id", gateID, "kind", gateKind)
			return
		}
		if isSharedGroupTarget(target) {
			if target.ChatID != "" {
				noticeTarget := target
				if noticeTarget.ReplyToMessageID == "" {
					noticeTarget.ReplyToMessageID = strings.TrimSpace(strVal(ev.Data, "origin_message_id"))
				}
				if nErr := r.plugin.SendText(ctx, noticeTarget, "需要主人确认后继续，已私信通知主人处理。"); nErr != nil {
					r.logger.Debug("send neutral group gate notice failed", "gate_id", gateID, "err", nErr)
				}
			}
			target = ownerTarget
			divertedToOwnerDM = true
		} else if target.ChatID != ownerTarget.ChatID {
			// Divert any non-owner P2P target strictly to Owner DM without leaking anything to the other chat.
			target = ownerTarget
			divertedToOwnerDM = true
		}
	}
	if target.ChatID == "" {
		r.logger.Warn("no target chat available for gate escalation", "gate_id", gateID)
		return
	}
	if target.ReplyToMessageID == "" && !divertedToOwnerDM {
		if matterID != "" {
			r.mu.Lock()
			if card := r.cards[liveCardSubjectKey("matter", "", matterID, "")]; card != nil && card.originMsgID != "" && card.target.ChatID == target.ChatID {
				target.ReplyToMessageID = card.originMsgID
			}
			r.mu.Unlock()
		}
		if target.ReplyToMessageID == "" {
			target.ReplyToMessageID = strings.TrimSpace(strVal(ev.Data, "origin_message_id"))
		}
	}

	options := parseGateOptions(gateMap["options"])
	if len(options) == 0 {
		options = []GateOption{
			{ID: "approve", Label: "批准执行", Style: "primary"},
			{ID: "reject", Label: "拒绝", Style: "danger"},
		}
	}

	webURL := r.matterWebURL(matterID)
	if webURL == "" && threadID != "" {
		webURL = r.threadWebURL(threadID)
	}
	req := GateCardRequest{
		Target:   target,
		GateID:   gateID,
		MatterID: matterID,
		Kind:     strVal(gateMap, "kind"),
		Priority: fallbackStr(strVal(gateMap, "priority"), "normal"),
		Title:    fallbackStr(strVal(gateMap, "title"), "待确认审批"),
		Summary:  strVal(gateMap, "summary"),
		Options:  options,
		WebURL:   webURL,
	}
	receipt, err := r.plugin.SendGateCard(ctx, req)
	if err != nil {
		r.logger.Warn("send gate card failed", "gate_id", gateID, "err", err)
		return
	}
	r.mu.Lock()
	r.gates[gateID] = &trackedGate{req: req, receipt: receipt}
	r.mu.Unlock()
	if !divertedToOwnerDM {
		if gateThreadID := strVal(gateMap, "thread_id"); gateThreadID != "" && strings.TrimSpace(receipt.MessageID) != "" {
			if refErr := r.hub.RecordChannelMessageRef(ctx, RecordChannelMessageRefRequest{
				Channel:           r.sourceChannelTag(),
				ExternalMessageID: strings.TrimSpace(receipt.MessageID),
				ThreadID:          gateThreadID,
			}); refErr != nil {
				r.logger.Debug("record gate card message ref failed", "gate_id", gateID, "err", refErr)
			}
		}
	}
}

func (r *Runtime) runFlushLoop(ctx context.Context) error {
	ticker := time.NewTicker(r.cfg.CardFlushInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			r.flushDirtyTurns(ctx)
		}
	}
}

func (r *Runtime) flushDirtyTurns(ctx context.Context) {
	now := r.now()
	type pending struct {
		card    *liveCard
		sess    TurnCardSession
		version int64
		snap    TurnCardSnapshot
	}
	var batch []pending

	r.mu.Lock()
	r.sweepSettledCardsLocked(now)
	for _, card := range r.cards {
		if !card.showProcess || card.session == nil || card.settled || card.pauseFlush || card.snap.State != TurnStateRunning {
			continue
		}
		if !card.dirty && now.Sub(card.lastFlush) < 5*time.Second {
			continue
		}
		card.snap.Elapsed = max(0, now.Sub(card.startedAt))
		card.lastFlush = now
		card.dirty = false
		card.version++
		batch = append(batch, pending{
			card:    card,
			sess:    card.session,
			version: card.version,
			snap:    cloneSnapshot(card.snap),
		})
	}
	r.mu.Unlock()

	for _, item := range batch {
		if err := r.sendCardSnapshot(ctx, item.card, item.sess, item.version, item.snap); err != nil {
			r.logger.Warn("periodic live card flush failed", "subject", item.card.subjectKey, "err", err)
		}
	}
}

func (r *Runtime) sweepSettledCardsLocked(now time.Time) {
	for key, card := range r.cards {
		if !card.settled || card.settledAt.IsZero() {
			continue
		}
		if now.Sub(card.settledAt) <= settledCardRetention {
			continue
		}
		delete(r.cards, key)
		for runID, mapped := range r.runToCard {
			if mapped == card {
				delete(r.runToCard, runID)
			}
		}
	}
}

func (r *Runtime) settleMatterCardSilently(ctx context.Context, matterID, title, toState string, isFailure bool, text string) {
	now := r.now()
	subjKey := liveCardSubjectKey("matter", "", matterID, "")
	r.mu.Lock()
	card := r.cards[subjKey]
	if card == nil || card.session == nil || !card.showProcess || card.settled {
		r.mu.Unlock()
		return
	}
	if card.snap.State == TurnStateFailed && toState == "waiting_human" {
		isFailure = true
	}
	snap := cloneSnapshot(card.snap)
	snap.Title = fallbackStr(title, card.title)
	if card.pauseFlush && card.snap.Elapsed > 0 {
		snap.Elapsed = card.snap.Elapsed
	} else {
		snap.Elapsed = max(0, now.Sub(card.startedAt))
	}
	toolFinal := "done"
	if isFailure {
		toolFinal = "error"
	}
	for i := range snap.Tools {
		if snap.Tools[i].Status == "running" {
			snap.Tools[i].Status = toolFinal
		}
	}
	cardState, phase := milestoneCardStateAndPhase(toState, isFailure)
	snap.State = cardState
	snap.Phase = phase
	if clean := cleanMilestoneNarrative(text); clean != "" {
		snap.Markdown = clean
		if isFailure {
			snap.ErrorMessage = fallbackStr(snap.ErrorMessage, clean)
		}
	}
	sess := card.session
	if toState != "waiting_human" || isFailure {
		card.settled = true
		card.settledAt = now
		if dKey := matterDeliveryKey(card.activeRunID, toState, isFailure); dKey != "" {
			card.deliveredReplyKey = dKey
		}
	}
	card.pauseFlush = true
	card.lastFlush = now
	card.dirty = false
	clear(card.activeRunIDs)
	card.version++
	ver := card.version
	r.mu.Unlock()

	if err := r.sendCardSnapshot(ctx, card, sess, ver, snap); err != nil {
		r.logger.Debug("settle suppressed handoff card failed", "matter_id", matterID, "err", err)
	}
	if toState != "waiting_human" || isFailure {
		r.settlePersistedCard(ctx, card, ver)
	} else {
		r.updatePersistedCardVersion(ctx, card, ver)
	}
}

func (r *Runtime) pauseLiveCardForGate(ctx context.Context, matterID, threadID, runID string) {
	now := r.now()
	r.mu.Lock()
	var card *liveCard
	if matterID != "" {
		card = r.cards[liveCardSubjectKey("matter", "", matterID, "")]
	}
	if card == nil && runID != "" {
		card = r.runToCard[runID]
	}
	if card == nil && threadID != "" {
		for _, c := range r.cards {
			if c.subjectKind == "turn" && c.threadID == threadID && !c.settled {
				card = c
				break
			}
		}
	}
	if card == nil || card.session == nil || !card.showProcess || card.settled || (card.pauseFlush && card.snap.Phase == "等待你的决策") {
		r.mu.Unlock()
		return
	}
	if !card.pauseFlush || card.snap.Elapsed == 0 {
		card.snap.Elapsed = max(0, now.Sub(card.startedAt))
	}
	card.snap.State = TurnStateCompleted
	card.snap.Phase = "等待你的决策"
	for i := range card.snap.Tools {
		if card.snap.Tools[i].Status == "running" {
			card.snap.Tools[i].Status = "done"
		}
	}
	card.pauseFlush = true
	card.dirty = false
	card.lastFlush = now
	card.version++
	ver := card.version
	sess := card.session
	snap := cloneSnapshot(card.snap)
	r.mu.Unlock()

	if err := r.sendCardSnapshot(ctx, card, sess, ver, snap); err != nil {
		r.logger.Debug("pause live card for gate failed", "subject", card.subjectKey, "err", err)
	}
	// Do NOT mark settled_at in DB while awaiting approval: if Hub restarts before the user
	// resolves the Gate, reconcile must still track and deliver the final result (Opus P2-1).
	r.updatePersistedCardVersion(ctx, card, ver)
}

// sendCardSnapshot serializes updates per card via card.sendSem (never holding a sync.Mutex across
// network I/O) and drops stale snapshots whose monotonic version is <= lastSentVersion (Opus P1-1).
// Callers must pass sess read under Runtime.mu so card.session is never accessed unlocked (Opus P2-F).
func (r *Runtime) sendCardSnapshot(ctx context.Context, card *liveCard, sess TurnCardSession, version int64, snap TurnCardSnapshot) error {
	if card == nil || sess == nil {
		return nil
	}
	select {
	case card.sendSem <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-card.sendSem }()

	card.verMu.Lock()
	if version > 0 && version <= card.lastSentVersion {
		card.verMu.Unlock()
		return nil
	}
	if version > card.lastSentVersion {
		card.lastSentVersion = version
	}
	card.verMu.Unlock()

	return sess.Update(ctx, snap)
}

func (r *Runtime) makeCardStateChangeHook(card *liveCard) func(ctx context.Context, renderStateJSON string) error {
	return func(ctx context.Context, renderStateJSON string) error {
		liveAPI, ok := r.hub.(LiveCardHubAPI)
		if !ok {
			return nil
		}
		cardID := card.persistedCardID()
		if cardID == "" {
			return nil
		}
		_, err := liveAPI.UpdateChannelLiveCard(ctx, cardID, UpdateChannelLiveCardRequest{
			RenderStateJSON: &renderStateJSON,
		})
		return err
	}
}

func (r *Runtime) persistNewLiveCard(ctx context.Context, card *liveCard) {
	liveAPI, ok := r.hub.(LiveCardHubAPI)
	if !ok || card == nil {
		return
	}
	renderState := "{}"
	r.mu.Lock()
	sess := card.session
	showProc := card.showProcess
	ver := card.version
	startedAt := card.startedAt
	req := UpsertChannelLiveCardRequest{
		Channel:             r.sourceChannelTag(),
		SessionKey:          fallbackStr(card.sessionKey, card.target.SessionKey()),
		ChatID:              card.target.ChatID,
		ThreadKey:           card.target.ThreadID,
		ChatType:            card.target.ChatType,
		SubjectKind:         card.subjectKind,
		ThreadID:            card.threadID,
		TurnID:              card.turnID,
		MatterID:            card.matterID,
		OriginMessageID:     card.originMsgID,
		CurrentRunID:        card.activeRunID,
		ShowProcess:         &showProc,
		Title:               card.title,
		NodeID:              card.nodeID,
		Harness:             card.harness,
		Model:               card.model,
		WebURL:              card.snap.WebURL,
		LastRenderedVersion: &ver,
		StartedAt:           &startedAt,
	}
	r.mu.Unlock()

	var pcs PersistableCardSession
	if sess != nil {
		if p, okP := sess.(PersistableCardSession); okP {
			pcs = p
			if raw := strings.TrimSpace(p.RenderState()); raw != "" {
				renderState = raw
			}
		}
	}
	req.RenderStateJSON = renderState

	persisted, err := liveAPI.UpsertChannelLiveCard(ctx, req)
	if err != nil {
		r.logger.Warn("persist channel live card failed", "subject", card.subjectKey, "err", err)
		return
	}
	card.setPersistedCardID(persisted.ID)
	if pcs != nil {
		pcs.SetOnStateChange(r.makeCardStateChangeHook(card))
	}
	// Close any race where the card already settled in memory while UpsertChannelLiveCard was in flight.
	r.mu.Lock()
	alreadySettled := card.settled && card.deliveredReplyKey != ""
	settledVer := card.version
	r.mu.Unlock()
	if alreadySettled {
		r.settlePersistedCard(ctx, card, settledVer)
	}
}

func (r *Runtime) updatePersistedCardHandle(ctx context.Context, card *liveCard, sess TurnCardSession) {
	liveAPI, ok := r.hub.(LiveCardHubAPI)
	if !ok || card == nil || sess == nil {
		return
	}
	pcs, okP := sess.(PersistableCardSession)
	if !okP {
		return
	}
	raw := strings.TrimSpace(pcs.RenderState())
	if raw == "" || raw == "{}" {
		return
	}
	cardID := card.persistedCardID()
	if cardID == "" {
		r.persistNewLiveCard(ctx, card)
		return
	}
	if _, err := liveAPI.UpdateChannelLiveCard(ctx, cardID, UpdateChannelLiveCardRequest{
		RenderStateJSON: &raw,
	}); err != nil {
		r.logger.Debug("update persisted live card handle failed", "card_id", cardID, "err", err)
	}
}

func (r *Runtime) updatePersistedCardVersion(ctx context.Context, card *liveCard, version int64) {
	liveAPI, ok := r.hub.(LiveCardHubAPI)
	if !ok || card == nil {
		return
	}
	cardID := card.persistedCardID()
	if cardID == "" {
		return
	}
	if _, err := liveAPI.UpdateChannelLiveCard(ctx, cardID, UpdateChannelLiveCardRequest{
		LastRenderedVersion: &version,
	}); err != nil {
		r.logger.Debug("update persisted live card version failed", "card_id", cardID, "err", err)
	}
}

func (r *Runtime) updatePersistedCardRun(ctx context.Context, card *liveCard, runID, nodeID, harness, model string, reactivate bool) {
	liveAPI, ok := r.hub.(LiveCardHubAPI)
	if !ok || card == nil {
		return
	}
	cardID := card.persistedCardID()
	if reactivate || cardID == "" {
		r.persistNewLiveCard(ctx, card)
		return
	}
	req := UpdateChannelLiveCardRequest{
		CurrentRunID: &runID,
	}
	if nodeID != "" {
		req.NodeID = &nodeID
	}
	if harness != "" {
		req.Harness = &harness
	}
	if model != "" {
		req.Model = &model
	}
	if _, err := liveAPI.UpdateChannelLiveCard(ctx, cardID, req); err != nil {
		r.logger.Debug("update persisted live card run failed", "card_id", cardID, "run_id", runID, "err", err)
	}
}

func (r *Runtime) settlePersistedCard(ctx context.Context, card *liveCard, version int64) {
	liveAPI, ok := r.hub.(LiveCardHubAPI)
	if !ok || card == nil {
		return
	}
	cardID := card.persistedCardID()
	if cardID == "" {
		return
	}
	settled := true
	if _, err := liveAPI.UpdateChannelLiveCard(ctx, cardID, UpdateChannelLiveCardRequest{
		LastRenderedVersion: &version,
		Settled:             &settled,
	}); err != nil {
		r.logger.Debug("settle persisted live card failed", "card_id", cardID, "err", err)
	}
}

func (r *Runtime) scheduleReconcile() {
	select {
	case r.reconcileCh <- struct{}{}:
	default:
	}
}

func (r *Runtime) hasUnsettledCards() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, c := range r.cards {
		if !c.settled || c.deliveredReplyKey == "" {
			return true
		}
	}
	return false
}

// runReconcileLoop executes live-card reconciliation off the SSE reader goroutine (single-flight),
// with bounded exponential backoff on Hub errors and a low-frequency periodic safety sweep for any
// unsettled cards (Opus P1-2).
func (r *Runtime) runReconcileLoop(ctx context.Context) error {
	r.reconcileLoopRunning.Store(true)
	defer r.reconcileLoopRunning.Store(false)

	interval := r.cfg.ReconcileInterval
	if interval <= 0 {
		interval = defaultReconcileInterval
	}
	periodic := time.NewTicker(interval)
	defer periodic.Stop()

	var (
		retryTimer *time.Timer
		retryCh    <-chan time.Time
		backoff    = defaultReconcileRetryInitial
	)
	stopRetry := func() {
		if retryTimer != nil {
			retryTimer.Stop()
			retryTimer = nil
			retryCh = nil
		}
		backoff = defaultReconcileRetryInitial
	}
	defer stopRetry()

	runOnce := func() {
		r.syncBindingsFromHub(ctx)
		if err := r.reconcileActiveLiveCards(ctx); err != nil {
			if ctx.Err() != nil {
				return
			}
			r.logger.Warn("reconcile channel live cards failed; scheduling retry", "backoff", backoff, "err", err)
			if retryTimer != nil {
				retryTimer.Stop()
			}
			retryTimer = time.NewTimer(backoff)
			retryCh = retryTimer.C
			backoff = min(backoff*2, defaultReconcileRetryMax)
			return
		}
		stopRetry()
	}

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-r.reconcileCh:
			runOnce()
		case <-retryCh:
			retryTimer = nil
			retryCh = nil
			runOnce()
		case <-periodic.C:
			if r.hasUnsettledCards() {
				runOnce()
			}
		}
	}
}

// reconcileActiveLiveCards queries Hub for all unsettled live cards owned by this channel instance,
// reconstructs their channel-private card sessions after a restart or SSE resync, settles cards
// whose Turn/Matter already terminated while disconnected, and resumes tracking still-running cards.
func (r *Runtime) reconcileActiveLiveCards(ctx context.Context) error {
	liveAPI, ok := r.hub.(LiveCardHubAPI)
	if !ok {
		return nil
	}
	items, err := liveAPI.ReconcileChannelLiveCards(ctx, r.sourceChannelTag())
	if err != nil {
		return err
	}
	if len(items) == 0 {
		return nil
	}
	resumer, hasResumer := r.plugin.(ResumableCardPlugin)
	now := r.now()

	for _, item := range items {
		subjKey := liveCardSubjectKey(item.Card.SubjectKind, item.Card.TurnID, item.Card.MatterID, item.Card.CurrentRunID)

		// Resume channel-private session OUTSIDE r.mu to keep lock graph strictly disjoint.
		var (
			resumedSess TurnCardSession
			needResume  bool
		)
		r.mu.Lock()
		existing := r.cards[subjKey]
		needResume = existing == nil && hasResumer && item.Card.ShowProcess &&
			strings.TrimSpace(item.Card.RenderStateJSON) != "" &&
			strings.TrimSpace(item.Card.RenderStateJSON) != "{}"
		r.mu.Unlock()
		if needResume {
			if sess, rErr := resumer.ResumeTurnCard(item.Card.RenderStateJSON); rErr == nil {
				resumedSess = sess
			} else {
				r.logger.Warn("resume live card session failed", "card_id", item.Card.ID, "err", rErr)
			}
		}

		r.mu.Lock()
		card := r.cards[subjKey]
		restored := false
		var wirePCS PersistableCardSession
		if card == nil {
			card = newLiveCard(item.Card.SubjectKind, subjKey)
			card.sessionKey = item.Card.SessionKey
			card.threadID = item.Card.ThreadID
			card.turnID = item.Card.TurnID
			card.matterID = item.Card.MatterID
			card.originMsgID = item.Card.OriginMessageID
			card.target = ReplyTarget{
				ChatID:           item.Card.ChatID,
				ThreadID:         item.Card.ThreadKey,
				ChatType:         item.Card.ChatType,
				ReplyToMessageID: item.Card.OriginMessageID,
			}
			card.showProcess = item.Card.ShowProcess
			card.title = item.Card.Title
			card.nodeID = fallbackStr(item.NodeID, item.Card.NodeID)
			card.harness = fallbackStr(item.Harness, item.Card.Harness)
			card.model = fallbackStr(item.Model, item.Card.Model)
			card.startedAt = item.Card.StartedAt
			if card.startedAt.IsZero() {
				card.startedAt = now
			}
			card.lastFlush = now
			card.version = item.Card.LastRenderedVersion
			card.lastSentVersion = item.Card.LastRenderedVersion
			card.snap = TurnCardSnapshot{
				State:    TurnStateRunning,
				MatterID: item.Card.MatterID,
				RunID:    fallbackStr(item.CurrentRunID, item.Card.CurrentRunID),
				Title:    item.Card.Title,
				NodeID:   card.nodeID,
				Harness:  card.harness,
				Model:    card.model,
				WebURL:   item.Card.WebURL,
			}
			card.setPersistedCardID(item.Card.ID)
			if resumedSess != nil {
				card.session = resumedSess
				if pcs, okP := resumedSess.(PersistableCardSession); okP {
					wirePCS = pcs
				}
			}
			r.cards[subjKey] = card
			restored = true
		} else if card.persistedCardID() == "" {
			card.setPersistedCardID(item.Card.ID)
		}

		curRunID := fallbackStr(item.CurrentRunID, item.Card.CurrentRunID)

		// Never downgrade a locally settled card back to running/waiting_decision from a stale
		// reconcile read; only reactivate if Hub reports a genuinely newer run_id (Opus P2-B).
		if (item.Phase == "running" || item.Phase == "waiting_decision") && card.settled {
			if curRunID == "" || curRunID == card.activeRunID {
				r.mu.Unlock()
				if wirePCS != nil {
					wirePCS.SetOnStateChange(r.makeCardStateChangeHook(card))
				}
				continue
			}
			card.deliveredReplyKey = ""
			card.settledAt = time.Time{}
		}

		if curRunID != "" {
			if card.activeRunID != curRunID {
				card.deliveredReplyKey = ""
			}
			card.activeRunID = curRunID
			card.snap.RunID = curRunID
			r.runToCard[curRunID] = card
			if item.Phase == "running" {
				card.activeRunIDs[curRunID] = struct{}{}
			}
		}
		if item.NodeID != "" {
			card.nodeID = item.NodeID
			card.snap.NodeID = item.NodeID
		}
		if item.Harness != "" {
			card.harness = item.Harness
			card.snap.Harness = item.Harness
		}
		if item.Model != "" {
			card.model = item.Model
			card.snap.Model = item.Model
		}

		if item.Phase == "running" {
			card.settled = false
			card.pauseFlush = !card.showProcess
			card.snap.State = TurnStateRunning
			card.snap.Elapsed = max(0, now.Sub(card.startedAt))
			var (
				sendVer  int64
				snapCopy TurnCardSnapshot
				sess     = card.session
			)
			if restored && sess != nil && card.showProcess {
				card.snap.Phase = "已恢复跟踪，继续执行中…"
				card.lastFlush = now
				card.dirty = false
				card.version++
				sendVer = card.version
				snapCopy = cloneSnapshot(card.snap)
			}
			r.mu.Unlock()
			if wirePCS != nil {
				wirePCS.SetOnStateChange(r.makeCardStateChangeHook(card))
			}
			if sendVer > 0 {
				if uErr := r.sendCardSnapshot(ctx, card, sess, sendVer, snapCopy); uErr != nil {
					r.logger.Warn("refresh resumed live card failed", "card_id", item.Card.ID, "err", uErr)
				}
			}
			continue
		}

		// Waiting for human approval (Gate open): pause flushing and render waiting state,
		// but do NOT settle the DB row so subsequent restarts still track the resumed run (Opus P2-1).
		if item.Phase == "waiting_decision" {
			alreadyPaused := card.pauseFlush && card.snap.Phase == "等待你的决策"
			var (
				sendVer  int64
				snapCopy TurnCardSnapshot
				sess     = card.session
			)
			if !alreadyPaused {
				if !card.pauseFlush || card.snap.Elapsed == 0 {
					card.snap.Elapsed = max(0, now.Sub(card.startedAt))
				}
				card.snap.State = TurnStateCompleted
				card.snap.Phase = "等待你的决策"
				for i := range card.snap.Tools {
					if card.snap.Tools[i].Status == "running" {
						card.snap.Tools[i].Status = "done"
					}
				}
				card.pauseFlush = true
				card.dirty = false
				card.lastFlush = now
				if sess != nil && card.showProcess {
					card.version++
					sendVer = card.version
					snapCopy = cloneSnapshot(card.snap)
				}
			}
			r.mu.Unlock()
			if wirePCS != nil {
				wirePCS.SetOnStateChange(r.makeCardStateChangeHook(card))
			}
			if sendVer > 0 {
				if uErr := r.sendCardSnapshot(ctx, card, sess, sendVer, snapCopy); uErr != nil {
					r.logger.Debug("render waiting_decision during reconcile failed", "card_id", item.Card.ID, "err", uErr)
				}
				r.updatePersistedCardVersion(ctx, card, sendVer)
			}
			continue
		}

		// Authoritative terminal / non-running phase from Hub (completed | verifying | failed | canceled).
		elapsed := max(0, now.Sub(card.startedAt))
		if item.FinishedAt != nil && !item.FinishedAt.IsZero() {
			elapsed = max(0, item.FinishedAt.Sub(card.startedAt))
		}
		card.snap.Elapsed = elapsed
		if item.TokensIn > 0 {
			card.snap.TokensIn = item.TokensIn
		}
		if item.TokensOut > 0 {
			card.snap.TokensOut = item.TokensOut
		}
		if item.CostUSD > 0 {
			card.snap.CostUSD = item.CostUSD
		}
		if item.ErrorMessage != "" {
			card.snap.ErrorMessage = item.ErrorMessage
		}
		finalText := strings.TrimSpace(item.FinalText)
		toState := ""
		isFailure := false
		switch item.Phase {
		case "completed":
			toState = "done"
			card.snap.State = TurnStateCompleted
			card.snap.Phase = "已完成"
			if card.subjectKind == "matter" {
				card.snap.Phase = "已完成 · 结论已回复下方"
				card.snap.Markdown = fmt.Sprintf("已完成 **%s**，结论已引用原消息回复下方。", fallbackStr(card.title, "后台任务"))
			} else if finalText != "" {
				card.snap.Markdown = finalText
			}
		case "verifying":
			toState = "verifying"
			card.snap.State = TurnStateCompleted
			card.snap.Phase = "待确认验收 · 详见下方回复"
			card.snap.Markdown = fmt.Sprintf("已完成 **%s**（待验收），结论已引用原消息回复下方。", fallbackStr(card.title, "后台任务"))
		case "failed":
			toState = "waiting_human"
			isFailure = true
			card.snap.State = TurnStateFailed
			card.snap.Phase = "执行失败"
			if card.subjectKind == "matter" {
				card.snap.Markdown = fmt.Sprintf("子任务 **%s** 执行失败，详情已引用原消息回复。", fallbackStr(card.title, "后台任务"))
			} else if finalText != "" {
				card.snap.Markdown = finalText
			}
		case "canceled":
			toState = "canceled"
			card.snap.State = TurnStateCanceled
			if card.subjectKind == "matter" {
				card.snap.Phase = "已取消"
			} else {
				card.snap.Phase = "已中断"
			}
		}
		toolFinal := "done"
		if isFailure {
			toolFinal = "error"
		}
		for i := range card.snap.Tools {
			if card.snap.Tools[i].Status == "running" {
				card.snap.Tools[i].Status = toolFinal
			}
		}

		// If OpenTurnCard is still in flight on dispatchPromptTurn, update snapshot/settled and let
		// dispatchPromptTurn render the terminal card once instead of emitting a duplicate reply (Opus P2-F).
		if card.subjectKind == "turn" && card.showProcess && card.session == nil && card.openingCard {
			card.settled = true
			card.pauseFlush = true
			card.settledAt = now
			card.dirty = false
			card.lastFlush = now
			clear(card.activeRunIDs)
			r.mu.Unlock()
			if wirePCS != nil {
				wirePCS.SetOnStateChange(r.makeCardStateChangeHook(card))
			}
			continue
		}

		dKey := ""
		if card.subjectKind == "turn" {
			dKey = turnDeliveryKey(curRunID, card.snap.State)
		} else {
			dKey = matterDeliveryKey(curRunID, toState, isFailure)
		}
		if dKey != "" && card.inFlightKey == dKey {
			r.mu.Unlock()
			if wirePCS != nil {
				wirePCS.SetOnStateChange(r.makeCardStateChangeHook(card))
			}
			continue
		}
		if dKey != "" && card.deliveredReplyKey == dKey {
			ver := card.version
			r.mu.Unlock()
			if wirePCS != nil {
				wirePCS.SetOnStateChange(r.makeCardStateChangeHook(card))
			}
			// Already delivered this exact conclusion earlier; heal any unsettled DB row only.
			r.settlePersistedCard(ctx, card, ver)
			continue
		}
		claimedReply := claimReplyDeliveryLocked(card, dKey)
		card.settled = true
		card.pauseFlush = true
		card.settledAt = now
		card.dirty = false
		card.lastFlush = now
		clear(card.activeRunIDs)
		card.version++
		ver := card.version
		snapCopy := cloneSnapshot(card.snap)
		target := card.target
		subjectKind := card.subjectKind
		showProc := card.showProcess
		sess := card.session
		postedSegments := slices.Clone(card.postedSegments)
		matterID := card.matterID
		threadID := card.threadID
		title := card.title
		webURL := card.snap.WebURL
		r.mu.Unlock()

		if wirePCS != nil {
			wirePCS.SetOnStateChange(r.makeCardStateChangeHook(card))
		}

		var updateErr error
		if sess != nil && showProc {
			updateErr = r.sendCardSnapshot(ctx, card, sess, ver, snapCopy)
			if updateErr != nil {
				r.logger.Warn("reconcile in-place card update failed; falling back to quoted reply", "card_id", item.Card.ID, "err", updateErr)
			}
		}
		// Deliver final reply when claimed (covers restarts, SSE drops/overflows, show_process=false,
		// and expired edit-window fallbacks) regardless of whether card was restored from DB (Opus P1-1, P1-2, P2-A).
		delivered := true
		switch {
		case subjectKind == "turn" && (!showProc || sess == nil || updateErr != nil):
			if claimedReply {
				delivered = r.deliverDirectTurnReply(ctx, curRunID, target, snapCopy, postedSegments)
			}
		case subjectKind == "matter" && (item.Phase == "completed" || item.Phase == "verifying" || item.Phase == "failed"):
			if claimedReply {
				replyBody := finalText
				if replyBody == "" && isFailure {
					replyBody = "执行失败：" + fallbackStr(snapCopy.ErrorMessage, "请点击详情查看原因")
				}
				if replyBody == "" {
					replyBody = fmt.Sprintf("派生事项 **%s** 已进入「%s」。", fallbackStr(title, matterID), milestoneTitleSuffix(toState))
				}
				if item.Phase == "completed" && len(postedSegments) > 0 && isDuplicateOfPosted(replyBody, postedSegments) {
					delivered = true
				} else {
					delivered = r.deliverMatterMilestoneReply(ctx, target, matterID, threadID, title, toState, isFailure, replyBody, webURL, snapCopy, elapsed)
				}
			}
		}
		r.finishReplyDelivery(card, dKey, delivered)
		if delivered {
			r.settlePersistedCard(ctx, card, ver)
		}
	}
	return nil
}

func (r *Runtime) effectiveShowProcessLocked(b *SessionBinding) bool {
	if b != nil && b.ShowProcess != nil {
		return *b.ShowProcess
	}
	return !r.cfg.HideProcess
}

func (r *Runtime) buildRouteRequest(target ReplyTarget, actor, actorID, messageText string, hasAttachments, isSlashCommand bool) RouteInboundChannelRequest {
	return RouteInboundChannelRequest{
		Channel:         r.sourceChannelTag(),
		SessionKey:      target.SessionKey(),
		ChatID:          target.ChatID,
		ThreadKey:       target.ThreadID,
		ChatType:        target.ChatType,
		ParentMessageID: target.ParentMessageID,
		RootMessageID:   target.RootMessageID,
		SpaceID:         r.cfg.DefaultSpaceID,
		P2PMode:         r.cfg.P2PMode,
		MaskID:          r.cfg.MaskID,
		DefaultTitle:    r.cfg.DisplayName,
		SourceActor:     actor,
		SourceActorID:   actorID,
		MessageText:     strings.TrimSpace(messageText),
		HasAttachments:  hasAttachments,
		IsSlashCommand:  isSlashCommand,
	}
}

func (r *Runtime) cacheRouteBinding(key string, target ReplyTarget, res RouteInboundChannelResponse, activeRunID, lastPrompt string) {
	matterID := ""
	if res.Matter != nil {
		matterID = res.Matter.ID
	}
	b := &SessionBinding{
		SessionKey:         key,
		Target:             target,
		ThreadID:           res.Thread.ID,
		ThreadKind:         res.Thread.Kind,
		MatterID:           matterID,
		Title:              res.Thread.Title,
		Harness:            res.Binding.Prefs.Harness,
		Model:              res.Binding.Prefs.Model,
		ShowProcess:        res.Binding.Prefs.ShowProcess,
		MultiThreadEnabled: res.Binding.Prefs.MultiThreadEnabled,
		ActiveRunID:        activeRunID,
		LastPrompt:         lastPrompt,
		UpdatedAt:          r.now(),
	}
	r.mu.Lock()
	r.bindings[key] = b
	if b.ThreadID != "" {
		r.threadToKey[b.ThreadID] = key
	}
	if b.MatterID != "" {
		r.matterToKey[b.MatterID] = key
	}
	r.mu.Unlock()
}

func (r *Runtime) persistBindingPrefs(ctx context.Context, target ReplyTarget, actorID string, harness, model *string, showProcess, multiThreadEnabled *bool) error {
	key := target.SessionKey()
	updated, err := r.hub.UpdateChannelBindingPrefs(ctx, UpdateChannelBindingPrefsRequest{
		Channel:            r.sourceChannelTag(),
		SessionKey:         key,
		ChatID:             target.ChatID,
		ThreadKey:          target.ThreadID,
		ChatType:           target.ChatType,
		SpaceID:            r.cfg.DefaultSpaceID,
		P2PMode:            r.cfg.P2PMode,
		MaskID:             r.cfg.MaskID,
		DefaultTitle:       r.cfg.DisplayName,
		SourceActorID:      actorID,
		Harness:            harness,
		Model:              model,
		ShowProcess:        showProcess,
		MultiThreadEnabled: multiThreadEnabled,
	})
	if err != nil {
		return err
	}
	r.mu.Lock()
	b := r.bindings[key]
	if b == nil {
		b = &SessionBinding{SessionKey: key, Target: target, ThreadID: updated.ActiveThreadID}
		r.bindings[key] = b
	}
	b.ThreadID = updated.ActiveThreadID
	b.Harness = updated.Prefs.Harness
	b.Model = updated.Prefs.Model
	b.ShowProcess = updated.Prefs.ShowProcess
	b.MultiThreadEnabled = updated.Prefs.MultiThreadEnabled
	b.UpdatedAt = updated.UpdatedAt
	if b.ThreadID != "" {
		r.threadToKey[b.ThreadID] = key
	}
	r.mu.Unlock()
	return nil
}

func (r *Runtime) syncBindingsFromHub(ctx context.Context) {
	items, err := r.hub.ListChannelBindings(ctx, r.sourceChannelTag())
	if err != nil {
		r.logger.Debug("sync channel bindings from hub skipped", "err", err)
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, item := range items {
		if item.SessionKey == "" {
			continue
		}
		r.bindings[item.SessionKey] = &SessionBinding{
			SessionKey: item.SessionKey,
			Target: ReplyTarget{
				ChatID:   item.ChatID,
				ThreadID: item.ThreadKey,
				ChatType: item.ChatType,
			},
			ThreadID:           item.ActiveThreadID,
			Harness:            item.Prefs.Harness,
			Model:              item.Prefs.Model,
			ShowProcess:        item.Prefs.ShowProcess,
			MultiThreadEnabled: item.Prefs.MultiThreadEnabled,
			UpdatedAt:          item.UpdatedAt,
		}
		if item.ActiveThreadID != "" {
			r.threadToKey[item.ActiveThreadID] = item.SessionKey
		}
	}
}

func (r *Runtime) lookupRetryContext(chatID, matterID string) (ReplyTarget, string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if matterID != "" {
		if key, ok := r.matterToKey[matterID]; ok {
			if b := r.bindings[key]; b != nil {
				return b.Target, b.LastPrompt, true
			}
		}
	}
	if chatID != "" {
		if b := r.bindings[chatID]; b != nil {
			return b.Target, b.LastPrompt, true
		}
	}
	return ReplyTarget{}, "", false
}

func (r *Runtime) matterWebURL(matterID string) string {
	if r.cfg.WebBaseURL == "" || matterID == "" {
		return ""
	}
	return strings.TrimRight(r.cfg.WebBaseURL, "/") + "/?m=" + matterID
}

func (r *Runtime) threadWebURL(threadID string) string {
	if r.cfg.WebBaseURL == "" || threadID == "" {
		return ""
	}
	return strings.TrimRight(r.cfg.WebBaseURL, "/") + "/?t=" + threadID
}

func applyToolActivity(tools *[]ToolActivity, summary string) {
	summary = strings.TrimSpace(summary)
	if summary == "" {
		return
	}
	name := summary
	status := "running"
	detail := ""
	if idx := strings.Index(summary, ":"); idx > 0 {
		detail = strings.TrimSpace(summary[idx+1:])
		summary = strings.TrimSpace(summary[:idx])
	}
	if l := strings.Index(summary, "["); l > 0 {
		if r := strings.Index(summary[l:], "]"); r > 1 {
			tag := strings.ToLower(strings.TrimSpace(summary[l+1 : l+r]))
			name = strings.TrimSpace(summary[:l])
			switch tag {
			case "done", "completed", "ok":
				status = "done"
			case "error", "failed":
				status = "error"
			default:
				status = "running"
			}
		}
	}
	// Update the latest running entry for the same tool if transitioning to done/error.
	for i := len(*tools) - 1; i >= 0; i-- {
		if (*tools)[i].Name == name && (*tools)[i].Status == "running" {
			(*tools)[i].Status = status
			if detail != "" {
				(*tools)[i].Summary = detail
			}
			return
		}
	}
	*tools = append(*tools, ToolActivity{
		Name:    name,
		Status:  status,
		Summary: detail,
	})
}

func completeToolActivity(tools *[]ToolActivity, summary, finalStatus string) {
	if len(*tools) == 0 {
		return
	}
	name := strings.TrimSpace(summary)
	if idx := strings.Index(name, ":"); idx > 0 {
		name = strings.TrimSpace(name[:idx])
	}
	if l := strings.Index(name, "["); l > 0 {
		name = strings.TrimSpace(name[:l])
	}
	if name != "" {
		for i := len(*tools) - 1; i >= 0; i-- {
			if (*tools)[i].Status == "running" && strings.EqualFold((*tools)[i].Name, name) {
				(*tools)[i].Status = finalStatus
				return
			}
		}
	}
	// Fallback: complete the most recent running tool when summary omits or normalizes the tool name.
	for i := len(*tools) - 1; i >= 0; i-- {
		if (*tools)[i].Status == "running" {
			(*tools)[i].Status = finalStatus
			return
		}
	}
}

func parseGateOptions(raw any) []GateOption {
	items, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]GateOption, 0, len(items))
	for _, it := range items {
		switch v := it.(type) {
		case string:
			style := "default"
			if strings.Contains(strings.ToLower(v), "approve") || strings.Contains(strings.ToLower(v), "allow") {
				style = "primary"
			} else if strings.Contains(strings.ToLower(v), "reject") || strings.Contains(strings.ToLower(v), "deny") {
				style = "danger"
			}
			out = append(out, GateOption{ID: v, Label: v, Style: style})
		case map[string]any:
			id := strVal(v, "id")
			label := fallbackStr(strVal(v, "label"), id)
			if id == "" {
				continue
			}
			out = append(out, GateOption{
				ID:    id,
				Label: label,
				Style: strVal(v, "style"),
			})
		}
	}
	return out
}

func cloneSnapshot(s TurnCardSnapshot) TurnCardSnapshot {
	cp := s
	if len(s.Tools) > 0 {
		cp.Tools = append([]ToolActivity(nil), s.Tools...)
	}
	if len(s.Groups) > 0 {
		cp.Groups = make([]TraceGroup, len(s.Groups))
		for i, g := range s.Groups {
			gc := g
			if len(g.Thinking) > 0 {
				gc.Thinking = append([]string(nil), g.Thinking...)
			}
			if len(g.Tools) > 0 {
				gc.Tools = append([]ToolActivity(nil), g.Tools...)
			}
			cp.Groups[i] = gc
		}
	}
	return cp
}

func truncateRunes(s string, maxLen int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= maxLen {
		return string(r)
	}
	return string(r[:maxLen]) + "…"
}

func fallbackStr(v, def string) string {
	if strings.TrimSpace(v) != "" {
		return v
	}
	return def
}

func strVal(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	if s, ok := m[key].(string); ok {
		return s
	}
	return ""
}

func boolVal(m map[string]any, key string) bool {
	if m == nil {
		return false
	}
	if b, ok := m[key].(bool); ok {
		return b
	}
	return false
}

func int64Val(m map[string]any, key string) int64 {
	if m == nil {
		return 0
	}
	switch v := m[key].(type) {
	case float64:
		return int64(v)
	case int64:
		return v
	case int:
		return int64(v)
	default:
		return 0
	}
}

// BindingCount returns the number of active chat/thread-to-Matter bindings held by this runtime.
func (r *Runtime) BindingCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.bindings)
}

func (r *Runtime) sourceChannelTag() string {
	pluginID := strings.ToLower(strings.TrimSpace(r.plugin.Manifest().ID))
	key := strings.ToLower(strings.TrimSpace(r.cfg.InstanceKey))
	if key == "" {
		return pluginID
	}
	return pluginID + ":" + key
}

// shouldDeliverUnboundGate decides whether a Gate whose Matter has no local chat binding
// in this instance may fall back to DefaultOwnerTarget without cross-posting another bot's Gate.
func (r *Runtime) shouldDeliverUnboundGate(eventSource string) bool {
	ownTag := r.sourceChannelTag()
	ownPlugin := strings.ToLower(strings.TrimSpace(r.plugin.Manifest().ID))
	switch {
	case eventSource == ownTag:
		return true
	case strings.Contains(eventSource, ":"):
		// Explicitly originated from another channel instance (e.g. "feishu:work" vs "feishu:personal").
		return false
	case eventSource != "" && eventSource != "web" && eventSource != "alert" && eventSource != "cron" && eventSource != "webhook" && eventSource != "mcp" && eventSource != ownPlugin:
		// Originated from a different channel plugin altogether.
		return false
	case eventSource == ownPlugin && strings.TrimSpace(r.cfg.InstanceKey) != "":
		// Legacy bare plugin source (e.g. "feishu") when running multi-instance: respect ReceiveUnboundGates.
		return r.receiveUnboundEnabled()
	default:
		return r.receiveUnboundEnabled()
	}
}

func (r *Runtime) receiveUnboundEnabled() bool {
	if r.cfg.IsSystemDefault {
		return true
	}
	if r.cfg.ReceiveUnboundGates != nil {
		return *r.cfg.ReceiveUnboundGates
	}
	// Standalone single-instance callers without InstanceKey keep receiving unbound Gates by default.
	return strings.TrimSpace(r.cfg.InstanceKey) == ""
}

// handleSystemNoticeSSE delivers Hub system.notice / system.watchdog.* alerts strictly to the
// single Hub-designated System Default Notification Bot's Owner DM (A11.5).
func (r *Runtime) handleSystemNoticeSSE(ctx context.Context, ev SSEEvent) {
	if strings.TrimSpace(r.cfg.OwnerExternalID) == "" {
		return
	}
	targetChannel := strings.ToLower(strings.TrimSpace(strVal(ev.Data, "target_channel")))
	if targetChannel == "" || targetChannel != r.sourceChannelTag() {
		return
	}
	summary := strings.TrimSpace(strVal(ev.Data, "summary"))
	if summary == "" {
		return
	}
	ownerTarget := r.plugin.DefaultOwnerTarget()
	if ownerTarget.ChatID == "" {
		return
	}
	kind := strings.TrimSpace(strVal(ev.Data, "kind"))
	if kind == "" {
		kind = ev.Event
	}
	prefix := "系统通知"
	if strings.HasPrefix(kind, "system.watchdog.") {
		prefix = "系统告警"
	}
	msg := fmt.Sprintf("[%s] %s", prefix, summary)
	if err := r.plugin.SendText(ctx, ownerTarget, msg); err != nil {
		r.logger.Warn("deliver system notice to owner DM failed", "kind", kind, "err", err)
	}
}

// handleOwnerDMNoticeSSE delivers private Owner-only DM notices (e.g. Tier-3 alex_dm_owner or
// shared-group egress leak diversions) strictly to the verified Owner's DM.
func (r *Runtime) handleOwnerDMNoticeSSE(ctx context.Context, ev SSEEvent) {
	if strings.TrimSpace(r.cfg.OwnerExternalID) == "" {
		return
	}
	targetChannel := strings.ToLower(strings.TrimSpace(strVal(ev.Data, "target_channel")))
	if targetChannel == "" || targetChannel != r.sourceChannelTag() {
		return
	}
	ownerTarget := r.plugin.DefaultOwnerTarget()
	if ownerTarget.ChatID == "" {
		return
	}
	title := strings.TrimSpace(strVal(ev.Data, "title"))
	body := strings.TrimSpace(strVal(ev.Data, "body"))
	if body == "" && title == "" {
		return
	}
	var msg string
	switch {
	case title != "" && body != "":
		msg = fmt.Sprintf("**%s**\n%s", title, body)
	case body != "":
		msg = body
	default:
		msg = title
	}
	if err := r.plugin.SendText(ctx, ownerTarget, msg); err != nil {
		r.logger.Warn("deliver owner DM notice failed", "err", err)
	}
}

// handleExternalAssistantMessage handles admitted non-owner messages strictly via Hub's isolated
// Tier-2 whitelist assistant endpoint: never touches Owner threads, bindings, live cards, slash
// commands, or the Owner's main event bus.
func (r *Runtime) handleExternalAssistantMessage(ctx context.Context, msg InboundMessage) error {
	replyTarget := msg.Target
	if msg.MessageID != "" {
		replyTarget.ReplyToMessageID = msg.MessageID
	}
	text := strings.TrimSpace(msg.Text)
	if text == "" {
		return r.plugin.SendText(ctx, replyTarget, "当前对外助理仅支持文本咨询，请直接发送文字描述您的问题。")
	}
	if strings.HasPrefix(text, "/") {
		return r.plugin.SendText(ctx, replyTarget, "该管理指令仅限本人使用。如需咨询公开信息，请直接用自然语言提问。")
	}
	extHub, ok := r.hub.(ExternalAssistantHubAPI)
	if !ok {
		r.logger.Warn("external assistant requested but HubClient does not support ExternalAssistantHubAPI",
			"channel", r.sourceChannelTag(),
			"sender_id", msg.SenderID,
		)
		return r.plugin.SendText(ctx, replyTarget, "抱歉，当前对外助理服务暂不可用，请直接联系相关负责人确认。")
	}
	resp, err := extHub.ExternalAssistantReply(ctx, ExternalAssistantReplyRequest{
		ChatID:        strings.TrimSpace(msg.Target.ChatID),
		ChatType:      strings.TrimSpace(msg.Target.ChatType),
		SenderID:      strings.TrimSpace(msg.SenderID),
		SenderDisplay: strings.TrimSpace(msg.SenderName),
		MessageID:     strings.TrimSpace(msg.MessageID),
		Text:          text,
	})
	if err != nil {
		r.logger.Warn("external assistant reply failed",
			"channel", r.sourceChannelTag(),
			"sender_id", msg.SenderID,
			"err", err,
		)
		return r.plugin.SendText(ctx, replyTarget, "抱歉，当前暂无法处理该请求，请稍后再试或直接联系相关负责人。")
	}
	reply := strings.TrimSpace(resp.ReplyText)
	if reply == "" {
		return nil
	}
	return r.plugin.SendText(ctx, replyTarget, reply)
}

func floatVal(m map[string]any, key string) float64 {
	if m == nil {
		return 0
	}
	if f, ok := m[key].(float64); ok {
		return f
	}
	return 0
}
