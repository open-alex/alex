package plugin

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"
)

const defaultCardFlushInterval = 300 * time.Millisecond

// RuntimeConfig configures the generic Bridge Runtime.
type RuntimeConfig struct {
	InstanceKey         string // optional instance identifier (e.g. "personal", "work") for multi-bot isolation
	DisplayName         string // human-readable instance label used as title only when p2p_mode == "dedicated"
	MaskID              string // optional ChannelMask ID worn by this channel instance (empty = unmasked Alex)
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
	Logger              *slog.Logger
}

// SessionBinding is the runtime's in-memory view of a Hub-persisted ChannelBinding.
// Hub SQLite is the single source of truth; no local bindings.json file is read or written.
type SessionBinding struct {
	SessionKey  string      `json:"session_key"`
	Target      ReplyTarget `json:"target"`
	ThreadID    string      `json:"thread_id"`
	ThreadKind  string      `json:"thread_kind"`
	MatterID    string      `json:"matter_id,omitempty"`
	Title       string      `json:"title,omitempty"`
	Harness     string      `json:"harness,omitempty"`
	Model       string      `json:"model,omitempty"`
	ShowProcess *bool       `json:"show_process,omitempty"`
	ActiveRunID string      `json:"active_run_id,omitempty"`
	LastPrompt  string      `json:"last_prompt,omitempty"`
	UpdatedAt   time.Time   `json:"updated_at"`
}

type activeTurn struct {
	sessionKey        string
	threadID          string
	turnID            string
	target            ReplyTarget
	session           TurnCardSession
	showProcess       bool
	reactionMessageID string
	reactionID        string
	startedAt         time.Time
	snap              TurnCardSnapshot
	lastFlush         time.Time
	dirty             bool
	postedSegments    []string
}

const handoffInPlaceWindow = 15 * time.Minute

type trackedGate struct {
	req     GateCardRequest
	receipt GateCardReceipt
}

type trackedHandoff struct {
	target         ReplyTarget
	originMsgID    string
	session        TurnCardSession
	title          string
	nodeID         string
	harness        string
	model          string
	readOnly       bool
	startedAt      time.Time
	snap           TurnCardSnapshot
	lastFlush      time.Time
	dirty          bool
	settled        bool
	activeRunID    string
	postedSegments []string
}

// Runtime binds any ChannelPlugin to an Alex Hub via HubAPI (Events + SSE + REST).
type Runtime struct {
	hub    HubAPI
	plugin ChannelPlugin
	cfg    RuntimeConfig
	logger *slog.Logger
	now    func() time.Time

	mu          sync.Mutex // guards bindings, threadToKey, matterToKey, turns, gates, handoffs
	bindings    map[string]*SessionBinding
	threadToKey map[string]string
	matterToKey map[string]string
	turns       map[string]*activeTurn
	gates       map[string]*trackedGate
	handoffs    map[string]*trackedHandoff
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
		hub:         hub,
		plugin:      ch,
		cfg:         cfg,
		logger:      logger.With("plugin", ch.Manifest().ID),
		now:         func() time.Time { return time.Now().UTC() },
		bindings:    make(map[string]*SessionBinding),
		threadToKey: make(map[string]string),
		matterToKey: make(map[string]string),
		turns:       make(map[string]*activeTurn),
		gates:       make(map[string]*trackedGate),
		handoffs:    make(map[string]*trackedHandoff),
	}, nil
}

// Close satisfies the lifecycle contract for hosted and standalone bridge runners.
func (r *Runtime) Close() error {
	return nil
}

// Run hydrates the in-memory channel binding mirror from Hub SQLite, then streams SSE events,
// flushes streaming turn cards, and runs the ChannelPlugin listener concurrently until canceled.
func (r *Runtime) Run(ctx context.Context) error {
	r.syncBindingsFromHub(ctx)

	g, gCtx := errgroup.WithContext(ctx)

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

// HandleMessage implements InboundSink: processes slash commands or dispatches an Agent turn.
func (r *Runtime) HandleMessage(ctx context.Context, msg InboundMessage) error {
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
	switch cb.Action {
	case "interrupt":
		if cb.RunID == "" {
			return ActionResult{ToastType: "warning", ToastText: "缺少任务 ID"}, nil
		}
		if err := r.hub.CancelRun(ctx, cb.RunID); err != nil {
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
			if err := r.dispatchPromptTurn(bgCtx, target, prompt, nil, nil, nil, "", strings.TrimSpace(cb.OperatorID)); err != nil {
				r.logger.Warn("retry dispatch failed", "matter_id", cb.MatterID, "err", err)
			}
		}()
		return ActionResult{ToastType: "info", ToastText: "正在重新派发任务…"}, nil

	case "gate_resolve":
		if cb.GateID == "" || cb.Option == "" {
			return ActionResult{ToastType: "warning", ToastText: "审批参数不完整"}, nil
		}
		if err := r.hub.ResolveGate(ctx, cb.GateID, cb.Option, cb.Comment); err != nil {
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
			if err := r.persistBindingPrefs(ctx, msg.Target, nil, nil, &val); err != nil {
				return r.plugin.SendText(ctx, msg.Target, "更新过程显示失败："+err.Error())
			}
			return r.plugin.SendText(ctx, msg.Target, "已**开启**过程显示：后续对话将实时展示思考与工具调用折叠面板。")
		case "off", "false", "0", "no", "关", "关闭":
			val := false
			if err := r.persistBindingPrefs(ctx, msg.Target, nil, nil, &val); err != nil {
				return r.plugin.SendText(ctx, msg.Target, "更新过程显示失败："+err.Error())
			}
			return r.plugin.SendText(ctx, msg.Target, "已**关闭**过程显示：后续对话将跳过思考/工具卡片，完成后直接回复最终结果。")
		default:
			return r.plugin.SendText(ctx, msg.Target, "用法：`/process on`（显示过程）或 `/process off`（仅直接回复结果）")
		}

	case "/main":
		res, err := r.hub.ResetChannelBinding(ctx, ResetChannelBindingRequest{
			Channel:     r.sourceChannelTag(),
			SessionKey:  key,
			ChatID:      msg.Target.ChatID,
			ThreadKey:   msg.Target.ThreadID,
			ChatType:    msg.Target.ChatType,
			SpaceID:     r.cfg.DefaultSpaceID,
			TargetMode:  "main",
			SourceActor: strings.TrimSpace(msg.SenderName),
		})
		if err != nil {
			return r.plugin.SendText(ctx, msg.Target, "切回主对话失败："+err.Error())
		}
		r.cacheRouteBinding(key, msg.Target, res, "", "")
		return r.plugin.SendText(ctx, msg.Target, "已切回主对话，后续消息将与 Web 主对话框共享同一条连续上下文。")

	case "/new":
		res, err := r.hub.ResetChannelBinding(ctx, ResetChannelBindingRequest{
			Channel:     r.sourceChannelTag(),
			SessionKey:  key,
			ChatID:      msg.Target.ChatID,
			ThreadKey:   msg.Target.ThreadID,
			ChatType:    msg.Target.ChatType,
			SpaceID:     r.cfg.DefaultSpaceID,
			TargetMode:  "new_topic",
			Title:       arg,
			SourceActor: strings.TrimSpace(msg.SenderName),
		})
		if err != nil {
			return r.plugin.SendText(ctx, msg.Target, "开启新话题失败："+err.Error())
		}
		r.cacheRouteBinding(key, msg.Target, res, "", "")
		if res.Thread.Title != "" {
			return r.plugin.SendText(ctx, msg.Target, fmt.Sprintf("已开启新话题：**%s**（发送 `/main` 可随时切回主对话）", res.Thread.Title))
		}
		return r.plugin.SendText(ctx, msg.Target, "已开启新话题（发送 `/main` 可随时切回主对话）。")

	case "/task":
		if arg == "" {
			return r.plugin.SendText(ctx, msg.Target, "用法：`/task <事项标题>`")
		}
		route, err := r.hub.RouteInboundChannel(ctx, r.buildRouteRequest(msg.Target, strings.TrimSpace(msg.SenderName)))
		if err != nil {
			return r.plugin.SendText(ctx, msg.Target, "定位当前对话失败："+err.Error())
		}
		promoted, err := r.hub.PromoteThreadToMatter(ctx, route.Thread.ID, PromoteThreadRequest{
			Title:  arg,
			Intent: arg,
			Fork:   route.Thread.Kind == "main" || msg.Target.ChatType == "p2p",
		})
		if err != nil {
			return r.plugin.SendText(ctx, msg.Target, "创建事项失败："+err.Error())
		}
		link := r.threadWebURL(promoted.Thread.ID)
		reply := fmt.Sprintf("已创建事项：**%s**", promoted.Matter.Title)
		if link != "" {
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
		if err := r.persistBindingPrefs(ctx, msg.Target, &val, nil, nil); err != nil {
			return r.plugin.SendText(ctx, msg.Target, "更新 Harness 失败："+err.Error())
		}
		return r.plugin.SendText(ctx, msg.Target, fmt.Sprintf("当前会话默认 Harness 已设为：`%s`", arg))

	case "/model":
		if arg == "" {
			return r.plugin.SendText(ctx, msg.Target, "用法：`/model <model_name|auto>`")
		}
		val := arg
		if strings.EqualFold(arg, "auto") {
			val = ""
		}
		if err := r.persistBindingPrefs(ctx, msg.Target, nil, &val, nil); err != nil {
			return r.plugin.SendText(ctx, msg.Target, "更新模型失败："+err.Error())
		}
		return r.plugin.SendText(ctx, msg.Target, fmt.Sprintf("当前会话默认模型已设为：`%s`", arg))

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
		if err := r.hub.CancelRun(ctx, runID); err != nil {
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
		return r.plugin.SendText(ctx, msg.Target, sb.String())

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
	key := target.SessionKey()
	route, err := r.hub.RouteInboundChannel(ctx, r.buildRouteRequest(target, actor))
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
		SourceMessageID:   target.ReplyToMessageID,
		ParentMessageID:   target.ParentMessageID,
		Origin:            "channel",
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

	var cardSess TurnCardSession
	var reactionID string
	if showProcess {
		cardSess, err = r.plugin.OpenTurnCard(ctx, TurnCardOpenRequest{
			Target:   target,
			Snapshot: snap,
		})
		if err != nil {
			r.logger.Warn("open turn card failed", "run_id", run.ID, "err", err)
			return err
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
	} else if rp, ok := r.plugin.(ReactionPlugin); ok && target.ReplyToMessageID != "" {
		if rid, rErr := rp.AddWorkingReaction(ctx, target.ReplyToMessageID); rErr == nil {
			reactionID = rid
		} else {
			r.logger.Debug("add working reaction skipped", "message_id", target.ReplyToMessageID, "err", rErr)
		}
	}

	r.mu.Lock()
	r.turns[run.ID] = &activeTurn{
		sessionKey:        key,
		threadID:          route.Thread.ID,
		turnID:            sent.Turn.ID,
		target:            target,
		session:           cardSess,
		showProcess:       showProcess,
		reactionMessageID: target.ReplyToMessageID,
		reactionID:        reactionID,
		startedAt:         now,
		snap:              snap,
		lastFlush:         now,
	}
	r.mu.Unlock()
	return nil
}

func (r *Runtime) handleSSEEvent(ctx context.Context, ev SSEEvent) {
	switch {
	case ev.Event == "turn.created":
		r.handleTurnCreatedSSE(ctx, ev)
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
	lookupBinding := func() (string, *SessionBinding, bool) {
		r.mu.Lock()
		defer r.mu.Unlock()
		if _, exists := r.turns[runID]; exists {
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
	r.mu.Lock()
	if _, exists := r.turns[runID]; exists {
		r.mu.Unlock()
		return
	}
	target := b.Target
	target.ReplyToMessageID = strings.TrimSpace(strVal(ev.Data, "source_message_id"))
	showProcess := r.effectiveShowProcessLocked(b)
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
	snap := TurnCardSnapshot{
		State:    TurnStateRunning,
		MatterID: strVal(ev.Data, "matter_id"),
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
	r.mu.Lock()
	r.turns[runID] = &activeTurn{
		sessionKey:  key,
		threadID:    threadID,
		turnID:      turnID,
		target:      target,
		session:     cardSess,
		showProcess: showProcess,
		startedAt:   now,
		snap:        snap,
		lastFlush:   now,
	}
	r.mu.Unlock()
}

func (r *Runtime) handleRunSSE(ctx context.Context, ev SSEEvent) {
	runID := strVal(ev.Data, "run_id")
	if runID == "" {
		return
	}

	r.mu.Lock()
	turn, ok := r.turns[runID]
	if !ok {
		r.mu.Unlock()
		r.handleHandoffRunSSE(ctx, ev, runID)
		return
	}

	now := r.now()
	turn.snap.Elapsed = max(0, now.Sub(turn.startedAt))
	if h := strVal(ev.Data, "harness_instance_id"); h != "" {
		turn.snap.Harness = h
	}
	if m := strVal(ev.Data, "model"); m != "" {
		turn.snap.Model = m
	}
	if n := strVal(ev.Data, "node_id"); n != "" {
		turn.snap.NodeID = n
	}

	kind := strVal(ev.Data, "kind")
	summary := strVal(ev.Data, "summary")
	text := strVal(ev.Data, "text")
	terminal := boolVal(ev.Data, "terminal")
	flushNow := false

	switch kind {
	case "started":
		turn.snap.Phase = "Agent 已启动，正在思考…"
		turn.dirty = true
	case "progress":
		if summary != "" {
			turn.snap.Phase = summary
			turn.dirty = true
		}
	case "tool_call":
		applyToolActivity(&turn.snap.Tools, summary)
		turn.snap.Phase = "执行工具：" + summary
		turn.dirty = true
	case "message", "message_delta":
		if text != "" {
			turn.snap.Markdown = text
			turn.snap.Phase = "正在输出回复…"
			turn.dirty = true
		} else if summary != "" && turn.snap.Markdown == "" {
			turn.snap.Markdown = summary
			turn.dirty = true
		}
	case "terminal":
		terminal = true
	}

	var needTranscript bool
	var session TurnCardSession
	var snapCopy TurnCardSnapshot
	var showProcess bool
	var target ReplyTarget
	var reactionMsgID, reactionID string
	var postedSegments []string

	if terminal {
		termState := strVal(ev.Data, "terminal_state")
		turn.snap.TokensIn = int64Val(ev.Data, "tokens_in")
		turn.snap.TokensOut = int64Val(ev.Data, "tokens_out")
		turn.snap.CostUSD = floatVal(ev.Data, "cost_usd")
		turn.snap.ErrorMessage = strVal(ev.Data, "error_message")
		if text != "" {
			turn.snap.Markdown = text
		} else if turn.snap.Markdown == "" && summary != "" {
			turn.snap.Markdown = summary
		}
		if turn.snap.Markdown == "" {
			needTranscript = true
		}
		for i := range turn.snap.Tools {
			if turn.snap.Tools[i].Status == "running" {
				turn.snap.Tools[i].Status = "done"
			}
		}
		switch termState {
		case "canceled":
			turn.snap.State = TurnStateCanceled
			turn.snap.Phase = "已中断"
		case "succeeded", "":
			turn.snap.State = TurnStateCompleted
			turn.snap.Phase = "已完成"
		default:
			turn.snap.State = TurnStateFailed
			turn.snap.Phase = "执行失败"
			if turn.snap.ErrorMessage == "" {
				turn.snap.ErrorMessage = summary
			}
		}
		if b := r.bindings[turn.sessionKey]; b != nil && b.ActiveRunID == runID {
			b.ActiveRunID = ""
			b.UpdatedAt = now
		}
		delete(r.turns, runID)
		session = turn.session
		showProcess = turn.showProcess
		target = turn.target
		reactionMsgID = turn.reactionMessageID
		reactionID = turn.reactionID
		postedSegments = slices.Clone(turn.postedSegments)
		snapCopy = cloneSnapshot(turn.snap)
		flushNow = true
	} else if turn.showProcess && turn.dirty && now.Sub(turn.lastFlush) >= r.cfg.CardFlushInterval {
		turn.lastFlush = now
		turn.dirty = false
		session = turn.session
		showProcess = true
		snapCopy = cloneSnapshot(turn.snap)
		flushNow = true
	}
	r.mu.Unlock()

	if terminal {
		if reactionMsgID != "" && reactionID != "" {
			if rp, ok := r.plugin.(ReactionPlugin); ok {
				if err := rp.RemoveReaction(ctx, reactionMsgID, reactionID); err != nil {
					r.logger.Debug("remove working reaction failed", "message_id", reactionMsgID, "err", err)
				}
			}
		}
	}
	if !flushNow {
		return
	}
	if needTranscript {
		if recovered, err := r.hub.GetRunTranscript(ctx, runID); err == nil && recovered != "" {
			snapCopy.Markdown = recovered
		}
	}
	if !showProcess {
		// Direct-result mode: no process/thinking card, reply straight with a borderless native message.
		if !terminal {
			return
		}
		reply := strings.TrimSpace(snapCopy.Markdown)
		if len(postedSegments) > 0 && snapCopy.State == TurnStateCompleted {
			if reply == "" || isDuplicateOfPosted(reply, postedSegments) {
				return
			}
		}
		if reply == "" {
			switch snapCopy.State {
			case TurnStateFailed:
				reply = "执行失败：" + fallbackStr(snapCopy.ErrorMessage, "未知错误")
			case TurnStateCanceled:
				reply = "任务已中断。"
			case TurnStateRunning, TurnStateCompleted:
				reply = "已完成。"
			}
		}
		if rmp, ok := r.plugin.(RichMessagePlugin); ok {
			if _, err := rmp.SendRichMessage(ctx, target, RichMessage{Markdown: reply}); err != nil {
				r.logger.Warn("send direct rich final reply failed", "run_id", runID, "err", err)
			}
			return
		}
		if err := r.plugin.SendText(ctx, target, reply); err != nil {
			r.logger.Warn("send direct final reply failed", "run_id", runID, "err", err)
		}
		return
	}
	if session == nil {
		return
	}
	if err := session.Update(ctx, snapCopy); err != nil {
		r.logger.Warn("update turn card failed", "run_id", runID, "terminal", terminal, "err", err)
	}
}

func (r *Runtime) handleHandoffRunSSE(ctx context.Context, ev SSEEvent, runID string) {
	matterID := strings.TrimSpace(strVal(ev.Data, "matter_id"))
	if matterID == "" {
		return
	}
	r.mu.Lock()
	ho := r.handoffs[matterID]
	if ho == nil || ho.session == nil {
		r.mu.Unlock()
		return
	}
	kind := strVal(ev.Data, "kind")
	summary := strVal(ev.Data, "summary")
	terminal := boolVal(ev.Data, "terminal")
	now := r.now()

	// A retry or fallback run starting on the same handed-off Matter reactivates live tracking.
	if kind == "started" || (!terminal && ho.activeRunID != "" && ho.activeRunID != runID) {
		if ho.settled {
			ho.startedAt = now
			ho.snap.Tools = nil
		}
		ho.activeRunID = runID
		ho.settled = false
		ho.snap.State = TurnStateRunning
		ho.snap.ErrorMessage = ""
		ho.dirty = true
	} else if ho.activeRunID == "" {
		ho.activeRunID = runID
	}
	if ho.settled && !terminal {
		r.mu.Unlock()
		return
	}

	ho.snap.RunID = runID
	ho.snap.Elapsed = max(0, now.Sub(ho.startedAt))
	if h := strings.TrimSpace(strVal(ev.Data, "harness_instance_id")); h != "" {
		ho.harness = h
		ho.snap.Harness = h
	}
	if m := strings.TrimSpace(strVal(ev.Data, "model")); m != "" {
		ho.model = m
		ho.snap.Model = m
	}
	if n := strings.TrimSpace(strVal(ev.Data, "node_id")); n != "" {
		ho.nodeID = n
		ho.snap.NodeID = n
	}

	flushNow := false
	switch kind {
	case "started":
		ho.snap.Phase = fmt.Sprintf("已在 %s 启动执行…", fallbackStr(ho.nodeID, "执行节点"))
		ho.dirty = true
	case "progress":
		if summary != "" {
			ho.snap.Phase = summary
			ho.dirty = true
		}
	case "tool_call":
		applyToolActivity(&ho.snap.Tools, summary)
		ho.snap.Phase = "执行工具：" + summary
		ho.dirty = true
	case "message", "message_delta":
		ho.snap.Phase = "正在整理结论…"
		ho.dirty = true
	case "terminal":
		terminal = true
	}

	if terminal {
		termState := strVal(ev.Data, "terminal_state")
		errMsg := strings.TrimSpace(strVal(ev.Data, "error_message"))
		ho.snap.TokensIn = int64Val(ev.Data, "tokens_in")
		ho.snap.TokensOut = int64Val(ev.Data, "tokens_out")
		ho.snap.CostUSD = floatVal(ev.Data, "cost_usd")
		toolFinal := "done"
		if termState != "succeeded" && termState != "" && termState != "canceled" {
			toolFinal = "error"
		}
		for i := range ho.snap.Tools {
			if ho.snap.Tools[i].Status == "running" {
				ho.snap.Tools[i].Status = toolFinal
			}
		}
		lowerErr := strings.ToLower(errMsg)
		isQuotaOrRateLimit := termState == "failed_quota" ||
			(termState == "failed_transient" && (strings.Contains(lowerErr, "rate_limit") || strings.Contains(lowerErr, "rate limit") || strings.Contains(lowerErr, "429")))
		switch {
		case termState == "succeeded" || termState == "":
			ho.snap.Phase = "执行完成，正在汇总回传…"
			ho.dirty = true
			flushNow = true
		case termState == "canceled":
			ho.snap.State = TurnStateCanceled
			ho.snap.Phase = "已中断"
			ho.settled = true
			flushNow = true
		case isQuotaOrRateLimit:
			// Keep running while Hub attempts fallback handoff; if fallback exhausts,
			// matter.milestone (waiting_human) will settle the card as failed.
			ho.snap.Phase = "配额或限流受限，正在尝试备选执行节点…"
			ho.dirty = true
			flushNow = true
		default:
			ho.snap.State = TurnStateFailed
			ho.snap.Phase = "执行失败"
			ho.snap.ErrorMessage = fallbackStr(errMsg, summary)
			ho.snap.Markdown = fmt.Sprintf("子任务 **%s** 在 **%s** 执行失败。", ho.title, fallbackStr(ho.nodeID, "执行节点"))
			ho.settled = true
			flushNow = true
		}
		ho.lastFlush = now
		ho.dirty = false
	} else if ho.dirty && now.Sub(ho.lastFlush) >= r.cfg.CardFlushInterval {
		ho.lastFlush = now
		ho.dirty = false
		flushNow = true
	}

	var session TurnCardSession
	var snapCopy TurnCardSnapshot
	if flushNow {
		session = ho.session
		snapCopy = cloneSnapshot(ho.snap)
	}
	r.mu.Unlock()

	if flushNow && session != nil {
		if err := session.Update(ctx, snapCopy); err != nil {
			r.logger.Warn("update handoff card failed", "matter_id", matterID, "run_id", runID, "terminal", terminal, "err", err)
		}
	}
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
	r.mu.Lock()
	if _, exists := r.handoffs[matterID]; exists {
		r.mu.Unlock()
		return
	}
	var target ReplyTarget
	if key, ok := r.threadToKey[originThreadID]; ok {
		if b := r.bindings[key]; b != nil && b.Target.ChatID != "" {
			target = b.Target
		}
	}
	r.mu.Unlock()
	if target.ChatID == "" {
		r.syncBindingsFromHub(ctx)
		r.mu.Lock()
		if key, ok := r.threadToKey[originThreadID]; ok {
			if b := r.bindings[key]; b != nil && b.Target.ChatID != "" {
				target = b.Target
			}
		}
		r.mu.Unlock()
	}
	if target.ChatID == "" {
		return
	}

	originMsgID := strings.TrimSpace(strVal(ev.Data, "origin_message_id"))
	target.ReplyToMessageID = originMsgID
	title := fallbackStr(strings.TrimSpace(strVal(ev.Data, "title")), "后台任务")
	runID := strings.TrimSpace(strVal(ev.Data, "run_id"))
	nodeID := strings.TrimSpace(strVal(ev.Data, "node_id"))
	harness := strings.TrimSpace(strVal(ev.Data, "harness"))
	model := strings.TrimSpace(strVal(ev.Data, "model"))
	readOnly := boolVal(ev.Data, "readonly")

	nodeDesc := fallbackStr(nodeID, "执行节点")
	modeDesc := "后台执行"
	if readOnly {
		modeDesc = "只读模式"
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
		WebURL:   r.threadWebURL(fallbackStr(matterThreadID, originThreadID)),
	}
	cardSess, err := r.plugin.OpenTurnCard(ctx, TurnCardOpenRequest{
		Target:   target,
		Snapshot: snap,
	})
	if err != nil {
		r.logger.Warn("open handoff card failed", "matter_id", matterID, "err", err)
		return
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
	now := r.now()
	r.mu.Lock()
	for id, existing := range r.handoffs {
		if now.Sub(existing.startedAt) > 24*time.Hour {
			delete(r.handoffs, id)
		}
	}
	r.handoffs[matterID] = &trackedHandoff{
		target:      target,
		originMsgID: originMsgID,
		session:     cardSess,
		title:       title,
		nodeID:      nodeID,
		harness:     harness,
		model:       model,
		readOnly:    readOnly,
		startedAt:   now,
		snap:        cloneSnapshot(snap),
		lastFlush:   now,
		activeRunID: runID,
	}
	r.mu.Unlock()
}

func (r *Runtime) handleMatterMilestoneSSE(ctx context.Context, ev SSEEvent) {
	matterID := strVal(ev.Data, "matter_id")
	toState := strVal(ev.Data, "to_state")
	title := strVal(ev.Data, "title")
	text := strVal(ev.Data, "text")
	if rawEsc, ok := ev.Data["escalate_external"]; ok {
		if esc, okBool := rawEsc.(bool); okBool && !esc {
			// Even when outbound push is suppressed (e.g. owner manually closed on Web UI),
			// settle any open handoff card in place so it never remains stuck in "执行中".
			if matterID != "" && (toState == "done" || toState == "canceled") {
				r.settleHandoffCardSilently(ctx, matterID, title, toState, text)
			}
			return
		}
	}
	originThreadID := strVal(ev.Data, "origin_thread_id")
	eventSource := strings.ToLower(strings.TrimSpace(strVal(ev.Data, "source_channel")))
	matterThreadID := strVal(ev.Data, "matter_thread_id")
	if originThreadID == "" || matterID == "" {
		return
	}
	ownTag := r.sourceChannelTag()
	if strings.Contains(eventSource, ":") && eventSource != ownTag {
		// Milestone originated from a different channel instance (e.g. "feishu:work" vs "feishu:personal").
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
	if target.ChatID == "" && eventSource == ownTag {
		// Re-hydrate Hub-persisted bindings once after restarts before falling back to DefaultOwnerTarget.
		r.syncBindingsFromHub(ctx)
		target, skipDup = lookupOriginTarget()
		if skipDup {
			return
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
	isFailureMilestone := toState == "waiting_human" &&
		(strings.Contains(cleanBody, "执行失败") || strings.Contains(cleanBody, "额度受限") || strings.Contains(cleanBody, "失败"))
	cardState := TurnStateCompleted
	phase := "事项状态更新"
	switch toState {
	case "waiting_human":
		if isFailureMilestone {
			cardState = TurnStateFailed
			phase = "执行失败"
		} else {
			cardState = TurnStateCompleted
			phase = "等待你的决策"
		}
	case "verifying":
		cardState = TurnStateCompleted
		phase = "待你确认验收"
	case "done":
		cardState = TurnStateCompleted
		phase = "已完成"
	case "canceled":
		cardState = TurnStateCanceled
		phase = "已取消"
	}
	targetThread := fallbackStr(matterThreadID, originThreadID)
	detailURL := r.threadWebURL(targetThread)
	now := r.now()
	var (
		hoSession        TurnCardSession
		hoOriginMsgID    string
		hoSnap           TurnCardSnapshot
		hoElapsed        time.Duration
		hoWithinWin      bool
		hoPostedSegments []string
		hasHandoff       bool
	)
	r.mu.Lock()
	if ho := r.handoffs[matterID]; ho != nil {
		hasHandoff = true
		hoSession = ho.session
		hoOriginMsgID = ho.originMsgID
		hoPostedSegments = slices.Clone(ho.postedSegments)
		if ho.settled && ho.snap.Elapsed > 0 {
			hoElapsed = ho.snap.Elapsed
		} else {
			hoElapsed = max(0, now.Sub(ho.startedAt))
		}
		hoWithinWin = hoElapsed <= handoffInPlaceWindow
		if ho.snap.State == TurnStateFailed && toState == "waiting_human" {
			isFailureMilestone = true
			cardState = TurnStateFailed
			phase = "执行失败"
		}
		hoSnap = cloneSnapshot(ho.snap)
		hoSnap.MatterID = matterID
		hoSnap.Title = fallbackStr(title, ho.title)
		hoSnap.NodeID = fallbackStr(hoSnap.NodeID, ho.nodeID)
		hoSnap.Harness = fallbackStr(hoSnap.Harness, ho.harness)
		hoSnap.Model = fallbackStr(hoSnap.Model, ho.model)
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
		ho.settled = true
		if toState == "done" || toState == "canceled" {
			delete(r.handoffs, matterID)
		}
	}
	r.mu.Unlock()

	// Smart completion delivery:
	// 1. Short (<= 15m) cancellation settles the handoff card quietly in place without an extra message.
	// 2. If the worker already sent the identical conclusion via quoted alex_post_update, settle the
	//    handoff card in place and skip sending a duplicate completion reply.
	// 3. Otherwise (done / verifying / waiting_human / failure), ALWAYS settle the original handoff card
	//    compactly (stopping spinner & locking accurate elapsed) AND send one native quote-reply to the
	//    originating user message so interleaved conversations stay clearly linked and mobile notifies.
	alreadyPosted := toState == "done" && len(hoPostedSegments) > 0 && isDuplicateOfPosted(cleanBody, hoPostedSegments)
	if hasHandoff && hoSession != nil && ((toState == "canceled" && hoWithinWin) || alreadyPosted) {
		hoSnap.State = TurnStateCompleted
		hoSnap.Phase = "已完成 · 结论已引用原消息回传"
		hoSnap.Markdown = fmt.Sprintf("已完成 **%s**，结论已引用原消息回传。", fallbackStr(title, hoSnap.Title))
		if toState == "canceled" {
			hoSnap.State = TurnStateCanceled
			hoSnap.Phase = "已取消"
			hoSnap.Markdown = cleanBody
		}
		uErr := hoSession.Update(ctx, hoSnap)
		if uErr == nil {
			return
		}
		r.logger.Warn("in-place handoff card update failed; falling back to reply", "matter_id", matterID, "err", uErr)
	} else if hasHandoff && hoSession != nil {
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
		if uErr := hoSession.Update(ctx, settledSnap); uErr != nil {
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
			return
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
		return
	}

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
		if sErr := r.plugin.SendText(ctx, target, text+"\n"+detailURL); sErr != nil {
			r.logger.Warn("send matter milestone fallback text failed", "matter_id", matterID, "err", sErr)
		}
		return
	}
	if msgID := strings.TrimSpace(cardSess.MessageID()); msgID != "" && matterThreadID != "" {
		// Map the receipt card's message ID directly to matterThreadID so replying/quoting it routes into the Matter.
		if refErr := r.hub.RecordChannelMessageRef(ctx, RecordChannelMessageRefRequest{
			Channel:           r.sourceChannelTag(),
			ExternalMessageID: msgID,
			ThreadID:          matterThreadID,
		}); refErr != nil {
			r.logger.Debug("record milestone card message ref failed", "message_id", msgID, "err", refErr)
		}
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
		if turn := r.turns[runID]; turn != nil {
			target = turn.target
			turn.postedSegments = append(turn.postedSegments, markdown)
		}
	}
	if matterID != "" {
		if ho := r.handoffs[matterID]; ho != nil {
			ho.postedSegments = append(ho.postedSegments, markdown)
			if target.ChatID == "" && ho.target.ChatID != "" {
				target = ho.target
			}
			if target.ReplyToMessageID == "" && ho.originMsgID != "" {
				target.ReplyToMessageID = ho.originMsgID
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
	// Respect Hub's presence escalation flag when provided.
	if rawEsc, exists := ev.Data["escalate_external"]; exists {
		if esc, ok := rawEsc.(bool); ok && !esc {
			r.logger.Debug("skipping gate escalation suppressed by Hub presence", "reason", strVal(ev.Data, "presence_reason"))
			return
		}
	}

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
	eventSource := strings.ToLower(strings.TrimSpace(strVal(ev.Data, "source_channel")))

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
		if !r.shouldDeliverUnboundGate(eventSource) {
			r.logger.Debug("skipping gate escalation owned by another channel or unbound-disabled",
				"gate_id", gateID, "event_source", eventSource, "instance_source", r.sourceChannelTag())
			return
		}
		target = r.plugin.DefaultOwnerTarget()
	}
	if target.ChatID == "" {
		r.logger.Warn("no target chat available for gate escalation", "gate_id", gateID)
		return
	}
	if target.ReplyToMessageID == "" {
		if matterID != "" {
			r.mu.Lock()
			if ho := r.handoffs[matterID]; ho != nil && ho.originMsgID != "" {
				target.ReplyToMessageID = ho.originMsgID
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
		runID   string
		session TurnCardSession
		snap    TurnCardSnapshot
	}
	var batch []pending

	r.mu.Lock()
	for runID, turn := range r.turns {
		if !turn.showProcess || turn.session == nil {
			continue
		}
		if !turn.dirty && now.Sub(turn.lastFlush) < 5*time.Second {
			continue
		}
		turn.snap.Elapsed = max(0, now.Sub(turn.startedAt))
		turn.lastFlush = now
		turn.dirty = false
		batch = append(batch, pending{
			runID:   runID,
			session: turn.session,
			snap:    cloneSnapshot(turn.snap),
		})
	}
	for matterID, ho := range r.handoffs {
		if ho.session == nil || ho.settled || ho.snap.State != TurnStateRunning {
			continue
		}
		if !ho.dirty && now.Sub(ho.lastFlush) < 5*time.Second {
			continue
		}
		ho.snap.Elapsed = max(0, now.Sub(ho.startedAt))
		ho.lastFlush = now
		ho.dirty = false
		batch = append(batch, pending{
			runID:   fallbackStr(ho.activeRunID, matterID),
			session: ho.session,
			snap:    cloneSnapshot(ho.snap),
		})
	}
	r.mu.Unlock()

	for _, item := range batch {
		if err := item.session.Update(ctx, item.snap); err != nil {
			r.logger.Warn("periodic turn card flush failed", "run_id", item.runID, "err", err)
		}
	}
}

func (r *Runtime) settleHandoffCardSilently(ctx context.Context, matterID, title, toState, text string) {
	now := r.now()
	r.mu.Lock()
	ho := r.handoffs[matterID]
	if ho == nil || ho.session == nil || ho.settled {
		if ho != nil {
			delete(r.handoffs, matterID)
		}
		r.mu.Unlock()
		return
	}
	snap := cloneSnapshot(ho.snap)
	snap.Title = fallbackStr(title, ho.title)
	snap.Elapsed = max(0, now.Sub(ho.startedAt))
	for i := range snap.Tools {
		if snap.Tools[i].Status == "running" {
			snap.Tools[i].Status = "done"
		}
	}
	if toState == "canceled" {
		snap.State = TurnStateCanceled
		snap.Phase = "已取消"
	} else {
		snap.State = TurnStateCompleted
		snap.Phase = "已完成"
	}
	if clean := cleanMilestoneNarrative(text); clean != "" {
		snap.Markdown = clean
	}
	ho.settled = true
	session := ho.session
	delete(r.handoffs, matterID)
	r.mu.Unlock()

	if err := session.Update(ctx, snap); err != nil {
		r.logger.Debug("settle suppressed handoff card failed", "matter_id", matterID, "err", err)
	}
}

func (r *Runtime) effectiveShowProcessLocked(b *SessionBinding) bool {
	if b != nil && b.ShowProcess != nil {
		return *b.ShowProcess
	}
	return !r.cfg.HideProcess
}

func (r *Runtime) buildRouteRequest(target ReplyTarget, actor string) RouteInboundChannelRequest {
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
	}
}

func (r *Runtime) cacheRouteBinding(key string, target ReplyTarget, res RouteInboundChannelResponse, activeRunID, lastPrompt string) {
	matterID := ""
	if res.Matter != nil {
		matterID = res.Matter.ID
	}
	b := &SessionBinding{
		SessionKey:  key,
		Target:      target,
		ThreadID:    res.Thread.ID,
		ThreadKind:  res.Thread.Kind,
		MatterID:    matterID,
		Title:       res.Thread.Title,
		Harness:     res.Binding.Prefs.Harness,
		Model:       res.Binding.Prefs.Model,
		ShowProcess: res.Binding.Prefs.ShowProcess,
		ActiveRunID: activeRunID,
		LastPrompt:  lastPrompt,
		UpdatedAt:   r.now(),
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

func (r *Runtime) persistBindingPrefs(ctx context.Context, target ReplyTarget, harness, model *string, showProcess *bool) error {
	key := target.SessionKey()
	updated, err := r.hub.UpdateChannelBindingPrefs(ctx, UpdateChannelBindingPrefsRequest{
		Channel:      r.sourceChannelTag(),
		SessionKey:   key,
		ChatID:       target.ChatID,
		ThreadKey:    target.ThreadID,
		ChatType:     target.ChatType,
		SpaceID:      r.cfg.DefaultSpaceID,
		P2PMode:      r.cfg.P2PMode,
		DefaultTitle: r.cfg.DisplayName,
		Harness:      harness,
		Model:        model,
		ShowProcess:  showProcess,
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
			ThreadID:    item.ActiveThreadID,
			Harness:     item.Prefs.Harness,
			Model:       item.Prefs.Model,
			ShowProcess: item.Prefs.ShowProcess,
			UpdatedAt:   item.UpdatedAt,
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
	if r.cfg.ReceiveUnboundGates != nil {
		return *r.cfg.ReceiveUnboundGates
	}
	// Standalone single-instance callers without InstanceKey keep receiving unbound Gates by default.
	return strings.TrimSpace(r.cfg.InstanceKey) == ""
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
