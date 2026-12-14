package feishu

import (
	"encoding/json/v2"
	"fmt"
	"strings"
	"time"

	"github.com/open-alex/alex/pkg/plugin"
)

const (
	// Schema 2.0 compact visual tokens & platform safe limits.
	compactHeaderPadding = "6px 10px 6px 10px"
	compactBodyPadding   = "6px 10px 8px 10px"
	traceBodyPadding     = "8px 12px 10px 12px"
	compactBodySpacing   = "2px"
	maxCardMarkdownRunes = 6000
	maxToolDetailRunes   = 450
	maxThinkingRunes     = 500
	safeCardMaxBytes     = 24 * 1024
	safeCardMaxComps     = 180
)

// TurnCardOptions carries optional Feishu-specific rendering assets and AppLink rewriting config.
type TurnCardOptions struct {
	LoadingImageKey string
	WebBaseURL      string
	Brand           string
	LinkOpenMode    string
}

// CardLinkOptions controls AppLink wrapping for links rendered inside Feishu cards.
type CardLinkOptions struct {
	WebBaseURL   string
	Brand        string
	LinkOpenMode string
}

// BuildTurnCard constructs a Feishu Card Schema 2.0 borderless conversation/trace card with
// 3-tier grouped trace panels (trace_overview -> trace_group_N -> thinking + trace_tool_N)
// and automatic 24 KiB / 180-component budget degradation so 20+ tool runs never fail Feishu validation.
func BuildTurnCard(snap plugin.TurnCardSnapshot) map[string]any {
	return BuildTurnCardWithOptions(snap, TurnCardOptions{})
}

// BuildTurnCardWithOptions constructs a TurnCard using optional Feishu assets like an animated spinner custom_icon.
func BuildTurnCardWithOptions(snap plugin.TurnCardSnapshot, opts TurnCardOptions) map[string]any {
	working := cloneTurnSnapshotForBudget(snap)
	omittedGroups := 0
	omittedTools := 0

	card := assembleTurnCard(working, omittedGroups, omittedTools, opts)
	for !withinSafeCardLimits(card) {
		if stripOldestGroupDetail(&working) {
			card = assembleTurnCard(working, omittedGroups, omittedTools, opts)
			continue
		}
		if len(working.Groups) > 1 {
			omittedTools += len(working.Groups[0].Tools)
			working.Groups = working.Groups[1:]
			omittedGroups++
			card = assembleTurnCard(working, omittedGroups, omittedTools, opts)
			continue
		}
		if len(working.Tools) > 4 {
			omittedTools += len(working.Tools) - 4
			working.Tools = working.Tools[len(working.Tools)-4:]
			omittedGroups++
			card = assembleTurnCard(working, omittedGroups, omittedTools, opts)
			continue
		}
		// Final fallback: drop remaining verbose traces and bound markdown.
		working.Groups = nil
		working.Tools = nil
		working.Markdown = truncatePlain(working.Markdown, 3900)
		card = assembleTurnCard(working, omittedGroups, omittedTools, opts)
		break
	}
	return card
}

func assembleTurnCard(snap plugin.TurnCardSnapshot, omittedGroups, omittedTools int, opts TurnCardOptions) map[string]any {
	isRunning := snap.State == plugin.TurnStateRunning
	liveTitle, statusColor, dotColor := turnStatePresentation(snap.State)
	compactTitle := truncatePlain(strings.TrimSpace(snap.Title), 72)

	bodyElements := make([]map[string]any, 0, 8)

	// 1. Top row: muted harness tag (plus Matter title only when explicitly provided) and optional action buttons.
	topSummary := buildTurnTopSummary(snap, compactTitle)
	actionButtons := buildTurnActionButtons(snap)
	if len(actionButtons) > 0 {
		cols := make([]map[string]any, 0, 1+len(actionButtons))
		if topSummary != nil {
			cols = append(cols, map[string]any{
				"tag":            "column",
				"width":          "weighted",
				"weight":         1,
				"vertical_align": "center",
				"elements":       []map[string]any{topSummary},
			})
		}
		for _, btn := range actionButtons {
			cols = append(cols, map[string]any{
				"tag":            "column",
				"width":          "auto",
				"vertical_align": "center",
				"elements":       []map[string]any{btn},
			})
		}
		bodyElements = append(bodyElements, map[string]any{
			"tag":                "column_set",
			"element_id":         "task_action_row",
			"flex_mode":          "none",
			"horizontal_spacing": "8px",
			"vertical_align":     "center",
			"margin":             "0px",
			"columns":            cols,
		})
	} else if topSummary != nil {
		topSummary["margin"] = "0px 0px 4px 0px"
		bodyElements = append(bodyElements, topSummary)
	}

	// 2. Primary status line OR borderless trace_overview collapsible panel.
	hasTrace := len(snap.Groups) > 0 || len(snap.Tools) > 0
	if hasTrace {
		bodyElements = append(bodyElements, buildTraceOverviewPanel(snap, isRunning, liveTitle, dotColor, omittedGroups, omittedTools, opts.LoadingImageKey))
	} else {
		statusLine := fmt.Sprintf("<text_tag color='%s'>%s</text_tag>　%s", normalizeTagColor(statusColor), liveTitle, formatElapsed(snap.Elapsed))
		statusDiv := map[string]any{
			"tag":        "div",
			"element_id": "task_status",
			"width":      "auto",
			"margin":     "0px",
			"text": map[string]any{
				"tag":       "lark_md",
				"content":   statusLine,
				"text_size": "small",
			},
		}
		if isRunning {
			statusDiv["icon"] = loadingIconElement(opts.LoadingImageKey, true)
		}
		bodyElements = append(bodyElements, statusDiv)
	}

	// 3. Main human-readable Markdown output (clean separation from trace block).
	bodyMD := RewriteMarkdownAppLinks(buildTurnBodyMarkdown(snap), opts.WebBaseURL, opts.Brand, opts.LinkOpenMode)
	topMargin := "8px 0px 0px 0px"
	if hasTrace {
		topMargin = "10px 0px 0px 0px"
	}
	bodyElements = append(bodyElements, map[string]any{
		"tag":        "markdown",
		"element_id": "final_output",
		"content":    bodyMD,
		"text_align": "left",
		"text_size":  "normal_v2",
		"margin":     topMargin,
	})

	// 4. Error notice (subtle yellow tag + concise detail).
	if snap.State == plugin.TurnStateFailed && strings.TrimSpace(snap.ErrorMessage) != "" {
		bodyElements = append(bodyElements, map[string]any{
			"tag":       "markdown",
			"content":   fmt.Sprintf("<text_tag color='yellow'>错误</text_tag>　%s", escapeInlineMD(truncatePlain(snap.ErrorMessage, 320))),
			"text_size": "x-small",
			"margin":    "6px 0px 0px 0px",
		})
	}

	// 5. Ultra-lightweight x-small two-column footer (no <hr> line clutter).
	bodyElements = append(bodyElements, buildTraceFooter(snap, CardLinkOptions{
		WebBaseURL:   opts.WebBaseURL,
		Brand:        opts.Brand,
		LinkOpenMode: opts.LinkOpenMode,
	}))

	summaryText := buildCardSummaryPreview(snap, compactTitle, liveTitle)

	cfg := map[string]any{
		"update_multi":   true,
		"width_mode":     "default",
		"streaming_mode": isRunning,
		"style": map[string]any{
			"color": map[string]any{
				"trace_success": map[string]any{
					"light_mode": "rgba(92,184,119,1)",
					"dark_mode":  "rgba(118,204,142,1)",
				},
				"trace_failure": map[string]any{
					"light_mode": "rgba(208,180,92,1)",
					"dark_mode":  "rgba(226,202,124,1)",
				},
				"trace_running": map[string]any{
					"light_mode": "rgba(96,184,232,1)",
					"dark_mode":  "rgba(124,202,248,1)",
				},
			},
		},
		"summary": map[string]any{
			"content": summaryText,
		},
	}
	if isRunning {
		cfg["streaming_config"] = map[string]any{
			"print_frequency_ms": map[string]any{"default": 40},
			"print_step":         map[string]any{"default": 4},
			"print_strategy":     "fast",
		}
	}

	return map[string]any{
		"schema": "2.0",
		"config": cfg,
		"body": map[string]any{
			"direction":        "vertical",
			"vertical_spacing": compactBodySpacing,
			"padding":          traceBodyPadding,
			"elements":         bodyElements,
		},
	}
}

// BuildGateCard constructs a lightweight interactive Feishu Schema 2.0 action card
// (white card surface + soft grey inset preview block + compact horizontal action row).
func BuildGateCard(req plugin.GateCardRequest) map[string]any {
	return BuildGateCardWithOptions(req, CardLinkOptions{})
}

// BuildGateCardWithOptions constructs a lightweight interactive Gate card with AppLink wrapping.
func BuildGateCardWithOptions(req plugin.GateCardRequest, linkOpts CardLinkOptions) map[string]any {
	titleText := escapeInlineMD(truncatePlain(fallbackTitle(req.Title, "操作确认"), 64))
	headerLine := fmt.Sprintf("**%s**", titleText)
	if strings.EqualFold(req.Priority, "urgent") {
		headerLine = "<text_tag color='red'>紧急</text_tag>  " + headerLine
	} else if kindLabel := gateKindLabel(req.Kind); kindLabel != "" {
		headerLine += fmt.Sprintf("  <text_tag color='neutral'>%s</text_tag>", escapeInlineMD(kindLabel))
	}

	elements := make([]map[string]any, 0, 8)
	elements = append(elements, map[string]any{
		"tag":       "markdown",
		"content":   headerLine,
		"text_size": "normal_v2",
		"margin":    "0px",
	})

	if summary := strings.TrimSpace(req.Summary); summary != "" {
		rendered := RewriteMarkdownAppLinks(
			sanitizeCardMarkdown(summary, 4000),
			linkOpts.WebBaseURL,
			linkOpts.Brand,
			linkOpts.LinkOpenMode,
		)
		elements = append(elements, buildInsetPreviewBox(rendered))
	}

	if len(req.Options) > 0 && len(req.Options) <= 3 {
		cols := make([]map[string]any, 0, len(req.Options))
		for idx, opt := range req.Options {
			cols = append(cols, map[string]any{
				"tag":            "column",
				"width":          "auto",
				"vertical_align": "center",
				"elements": []map[string]any{
					buildGateOptionButton(req, opt, idx, "default"),
				},
			})
		}
		elements = append(elements, map[string]any{
			"tag":                "column_set",
			"flex_mode":          "none",
			"horizontal_spacing": "8px",
			"vertical_align":     "center",
			"margin":             "8px 0px 0px 0px",
			"columns":            cols,
		})
	} else {
		for idx, opt := range req.Options {
			elements = append(elements, buildGateOptionButton(req, opt, idx, "fill"))
		}
	}

	wrappedURL := WrapAppLink(req.WebURL, linkOpts.WebBaseURL, linkOpts.Brand, linkOpts.LinkOpenMode)
	elements = append(elements, buildCompactFooter(fmt.Sprintf("待确认 · #%s", shortID(req.GateID)), wrappedURL))

	return map[string]any{
		"schema": "2.0",
		"config": map[string]any{
			"update_multi": true,
			"width_mode":   "default",
			"summary": map[string]any{
				"content": "待确认：" + truncatePlain(fallbackTitle(req.Title, "操作确认"), 64),
			},
		},
		"body": map[string]any{
			"direction":        "vertical",
			"vertical_spacing": compactBodySpacing,
			"padding":          traceBodyPadding,
			"elements":         elements,
		},
	}
}

// BuildResolvedGateCard locks an interactive Gate card into a quiet, readable completed state
// keeping the grey preview box intact and replacing buttons with a compact status + detail link line.
func BuildResolvedGateCard(res plugin.GateCardResolution) map[string]any {
	return BuildResolvedGateCardWithOptions(res, CardLinkOptions{})
}

// BuildResolvedGateCardWithOptions constructs a resolved Gate card with AppLink wrapping.
func BuildResolvedGateCardWithOptions(res plugin.GateCardResolution, linkOpts CardLinkOptions) map[string]any {
	lower := strings.ToLower(res.Option)
	approved := strings.Contains(lower, "approve") || strings.Contains(lower, "allow") || strings.Contains(lower, "confirm") || strings.Contains(lower, "merge")
	statusLabel := "已处理"
	if approved {
		statusLabel = "已确认"
	} else if strings.Contains(lower, "reject") || strings.Contains(lower, "deny") || strings.Contains(lower, "cancel") {
		statusLabel = "已拒绝"
	}

	elements := make([]map[string]any, 0, 4)
	elements = append(elements, map[string]any{
		"tag":       "markdown",
		"content":   fmt.Sprintf("**%s**", escapeInlineMD(truncatePlain(fallbackTitle(res.Title, "操作确认"), 64))),
		"text_size": "normal_v2",
		"margin":    "0px",
	})
	if summary := strings.TrimSpace(res.Summary); summary != "" {
		rendered := RewriteMarkdownAppLinks(
			sanitizeCardMarkdown(summary, 2000),
			linkOpts.WebBaseURL,
			linkOpts.Brand,
			linkOpts.LinkOpenMode,
		)
		elements = append(elements, buildInsetPreviewBox(rendered))
	}

	statusParts := []string{statusLabel}
	if opt := strings.TrimSpace(res.Option); opt != "" {
		statusParts = append(statusParts, opt)
	}
	if note := strings.TrimSpace(res.Note); note != "" {
		statusParts = append(statusParts, truncatePlain(note, 60))
	}
	if !res.ResolvedAt.IsZero() {
		statusParts = append(statusParts, res.ResolvedAt.Local().Format("15:04"))
	}
	wrappedURL := WrapAppLink(res.WebURL, linkOpts.WebBaseURL, linkOpts.Brand, linkOpts.LinkOpenMode)
	footerMD := fmt.Sprintf("<font color='grey'>%s</font>", escapeInlineMD(strings.Join(statusParts, " · ")))
	if wrappedURL != "" {
		footerMD += fmt.Sprintf("  <font color='grey'>·</font>  [查看详情](%s)", wrappedURL)
	}
	elements = append(elements, map[string]any{
		"tag":       "markdown",
		"content":   footerMD,
		"text_size": "x-small",
		"margin":    "6px 0px 0px 0px",
	})

	return map[string]any{
		"schema": "2.0",
		"config": map[string]any{
			"update_multi": true,
			"width_mode":   "default",
			"summary": map[string]any{
				"content": fmt.Sprintf("%s：%s", statusLabel, truncatePlain(fallbackTitle(res.Title, "操作确认"), 64)),
			},
		},
		"body": map[string]any{
			"direction":        "vertical",
			"vertical_spacing": compactBodySpacing,
			"padding":          traceBodyPadding,
			"elements":         elements,
		},
	}
}

func buildInsetPreviewBox(markdownContent string) map[string]any {
	return map[string]any{
		"tag":              "column_set",
		"flex_mode":        "none",
		"background_style": "grey",
		"margin":           "6px 0px 0px 0px",
		"columns": []map[string]any{{
			"tag":            "column",
			"width":          "weighted",
			"weight":         1,
			"vertical_align": "top",
			"padding":        "10px 12px 10px 12px",
			"elements": []map[string]any{{
				"tag":        "markdown",
				"content":    markdownContent,
				"text_align": "left",
				"text_size":  "normal_v2",
				"margin":     "0px",
			}},
		}},
	}
}

func buildGateOptionButton(req plugin.GateCardRequest, opt plugin.GateOption, idx int, width string) map[string]any {
	btnType := "default"
	switch opt.Style {
	case "primary":
		btnType = "primary"
	case "danger":
		btnType = "danger"
	}
	btn := map[string]any{
		"tag":        "button",
		"element_id": fmt.Sprintf("gate_opt_%d", idx),
		"text": map[string]any{
			"tag":     "plain_text",
			"content": truncatePlain(opt.Label, 24),
		},
		"type":  btnType,
		"size":  "small",
		"width": width,
		"behaviors": []map[string]any{{
			"type": "callback",
			"value": map[string]any{
				"action":    "gate_resolve",
				"gate_id":   req.GateID,
				"matter_id": req.MatterID,
				"option":    opt.ID,
			},
		}},
	}
	if width == "fill" {
		margin := "4px 0px 0px 0px"
		if idx > 0 {
			margin = "2px 0px 0px 0px"
		}
		btn["margin"] = margin
	}
	return btn
}

func gateKindLabel(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "code_merge":
		return "代码合并"
	case "design_confirm":
		return "方案确认"
	case "secret_grant":
		return "密钥授权"
	case "permission_request":
		return "权限申请"
	case "reply_draft", "external_send":
		return "待发送回复"
	case "approval", "human_decision":
		return "待决策"
	case "":
		return ""
	default:
		return truncatePlain(kind, 18)
	}
}

func buildTurnTopSummary(snap plugin.TurnCardSnapshot, compactTitle string) map[string]any {
	var badgeLabel string
	switch {
	case snap.Harness != "" && snap.Model != "":
		badgeLabel = snap.Harness + " · " + truncatePlain(snap.Model, 22)
	case snap.Harness != "":
		badgeLabel = snap.Harness
	case snap.NodeID != "":
		badgeLabel = snap.NodeID
	}

	if badgeLabel != "" {
		content := fmt.Sprintf("<text_tag color='indigo'>%s</text_tag>", escapeInlineMD(badgeLabel))
		if compactTitle != "" && compactTitle != "Alex" {
			content += fmt.Sprintf("　<font color='grey'>%s</font>", escapeInlineMD(compactTitle))
		}
		return map[string]any{
			"tag":        "div",
			"element_id": "task_source_badge",
			"width":      "fill",
			"margin":     "0px",
			"text": map[string]any{
				"tag":       "lark_md",
				"content":   content,
				"text_size": "notation",
			},
		}
	}

	if compactTitle == "" {
		return nil
	}
	return map[string]any{
		"tag":        "div",
		"element_id": "task_source_badge",
		"width":      "fill",
		"margin":     "0px",
		"text": map[string]any{
			"tag":        "plain_text",
			"content":    compactTitle,
			"text_size":  "notation",
			"text_color": "grey",
			"lines":      1,
		},
	}
}

func buildTurnActionButtons(snap plugin.TurnCardSnapshot) []map[string]any {
	switch snap.State {
	case plugin.TurnStateRunning:
		return []map[string]any{{
			"tag":        "button",
			"element_id": "interrupt",
			"text":       map[string]any{"tag": "plain_text", "content": "中断"},
			"type":       "danger",
			"size":       "small",
			"margin":     "0px",
			"behaviors": []map[string]any{{
				"type": "callback",
				"value": map[string]any{
					"action":    "interrupt",
					"run_id":    snap.RunID,
					"matter_id": snap.MatterID,
				},
			}},
		}}
	case plugin.TurnStateFailed, plugin.TurnStateCanceled:
		return []map[string]any{{
			"tag":        "button",
			"element_id": "retry",
			"text":       map[string]any{"tag": "plain_text", "content": "重试"},
			"type":       "primary",
			"size":       "small",
			"margin":     "0px",
			"behaviors": []map[string]any{{
				"type": "callback",
				"value": map[string]any{
					"action":    "retry",
					"matter_id": snap.MatterID,
				},
			}},
		}}
	case plugin.TurnStateCompleted:
		return nil
	default:
		return nil
	}
}

// buildTraceOverviewPanel renders the outer borderless collapsible trace_overview
// containing either grouped phases (trace_group_N -> thinking + trace_tool_N) or direct trace_tool_N panels.
func buildTraceOverviewPanel(snap plugin.TurnCardSnapshot, isRunning bool, liveTitle, dotColor string, omittedGroups, omittedTools int, loadingImgKey string) map[string]any {
	elapsedPrefix := "耗时"
	if isRunning {
		elapsedPrefix = "已运行"
	}

	var stepLabel string
	children := make([]map[string]any, 0, len(snap.Groups)+len(snap.Tools)+1)
	if omittedGroups > 0 {
		children = append(children, map[string]any{
			"tag":        "markdown",
			"element_id": "alex_omission",
			"content":    fmt.Sprintf("<font color='grey'>已折叠更早的 %d 个执行阶段（完整 Trace 请点下方查看详情）</font>", omittedGroups),
			"text_size":  "x-small",
			"margin":     "2px 0px",
		})
	}

	if len(snap.Groups) > 0 {
		totalTools := omittedTools
		for idx, g := range snap.Groups {
			totalTools += len(g.Tools)
			children = append(children, buildTraceGroupPanel(g, idx))
		}
		totalPhases := len(snap.Groups) + omittedGroups
		stepLabel = fmt.Sprintf("共 %d 阶段 · %d 次工具调用", totalPhases, totalTools)
	} else {
		for idx, t := range snap.Tools {
			children = append(children, buildNestedToolPanel(t, fmt.Sprintf("%d", idx)))
		}
		stepLabel = fmt.Sprintf("共 %d 步", len(snap.Tools)+omittedTools)
	}

	headerMD := fmt.Sprintf(
		"%s %s　<font color='%s'>● %s</font>　<font color='grey'>%s</font>",
		elapsedPrefix,
		formatElapsed(snap.Elapsed),
		dotColor,
		liveTitle,
		stepLabel,
	)
	titleObj := map[string]any{
		"tag":       "markdown",
		"content":   headerMD,
		"text_size": "notation",
	}
	if isRunning {
		titleObj["icon"] = loadingIconElement(loadingImgKey, false)
	}

	return map[string]any{
		"tag":              "collapsible_panel",
		"element_id":       "trace_overview",
		"expanded":         isRunning,
		"direction":        "vertical",
		"vertical_spacing": "2px",
		"padding":          "2px 0px 0px 0px",
		"margin":           "0px",
		"header": map[string]any{
			"title":               titleObj,
			"vertical_align":      "center",
			"icon":                map[string]any{"tag": "standard_icon", "token": "down-small-ccm_outlined", "color": "grey", "size": "14px 14px"},
			"icon_position":       "right",
			"icon_expanded_angle": -180,
		},
		"elements": children,
	}
}

func buildTraceGroupPanel(g plugin.TraceGroup, idx int) map[string]any {
	statusLabel, statusColor := groupStatusPresentation(g)
	preview := escapeInlineMD(truncatePlain(fallbackTitle(g.Title, "执行阶段"), 82))

	var titleContent strings.Builder
	titleContent.WriteString(preview)
	if g.Elapsed > 0 {
		fmt.Fprintf(&titleContent, "　<font color='grey'>%s</font>", formatElapsed(g.Elapsed))
	}
	fmt.Fprintf(&titleContent, "　<font color='%s'>● %s</font>", statusColor, statusLabel)

	elements := make([]map[string]any, 0, 1+len(g.Thinking)+len(g.Tools))

	countParts := make([]string, 0, 2)
	if len(g.Thinking) > 0 {
		countParts = append(countParts, fmt.Sprintf("%d 段思考", len(g.Thinking)))
	}
	if len(g.Tools) > 0 {
		countParts = append(countParts, fmt.Sprintf("%d 次工具调用", len(g.Tools)))
	}
	if len(countParts) > 0 {
		elements = append(elements, map[string]any{
			"tag":    "div",
			"width":  "auto",
			"margin": "0px 0px 2px 0px",
			"text": map[string]any{
				"tag":        "plain_text",
				"content":    strings.Join(countParts, " · "),
				"text_size":  "notation",
				"text_color": "grey",
			},
			"icon": map[string]any{
				"tag":   "standard_icon",
				"token": "setting_outlined",
				"color": "grey",
			},
		})
	}

	for _, th := range g.Thinking {
		trimmed := strings.TrimSpace(th)
		if trimmed == "" {
			continue
		}
		elements = append(elements, map[string]any{
			"tag":       "markdown",
			"content":   formatFontLinesWithPrefix(truncatePlain(trimmed, maxThinkingRunes), "grey", "**思考过程**　"),
			"text_size": "notation",
			"margin":    "0px 0px 2px 20px",
			"icon": map[string]any{
				"tag":   "standard_icon",
				"token": "mindnote_outlined",
				"color": "grey",
			},
		})
	}

	for tIdx, t := range g.Tools {
		elements = append(elements, buildNestedToolPanel(t, fmt.Sprintf("%d_%d", idx, tIdx)))
	}

	return map[string]any{
		"tag":              "collapsible_panel",
		"element_id":       fmt.Sprintf("trace_group_%d", idx),
		"expanded":         false,
		"direction":        "vertical",
		"vertical_spacing": "2px",
		"padding":          "2px 0px 0px 0px",
		"margin":           "0px",
		"header": map[string]any{
			"title": map[string]any{
				"tag":       "markdown",
				"content":   titleContent.String(),
				"text_size": "notation",
			},
			"vertical_align":      "center",
			"icon":                map[string]any{"tag": "standard_icon", "token": "down-small-ccm_outlined", "color": "grey", "size": "14px 14px"},
			"icon_position":       "right",
			"icon_expanded_angle": -180,
		},
		"elements": elements,
	}
}

func groupStatusPresentation(g plugin.TraceGroup) (label, color string) {
	switch g.Status {
	case "running":
		return "执行中", "trace_running"
	case "error":
		return "失败", "trace_failure"
	case "partial_error":
		return "部分失败", "trace_failure"
	case "done":
		return "已完成", "green"
	}
	var running, failed, done int
	for _, t := range g.Tools {
		switch t.Status {
		case "error":
			failed++
		case "done":
			done++
		default:
			running++
		}
	}
	switch {
	case failed > 0 && done > 0:
		return "部分失败", "trace_failure"
	case failed > 0:
		return "失败", "trace_failure"
	case running > 0:
		return "执行中", "trace_running"
	default:
		return "已完成", "green"
	}
}

func buildNestedToolPanel(t plugin.ToolActivity, idSuffix string) map[string]any {
	lampColor := "trace_running"
	switch t.Status {
	case "done":
		lampColor = "trace_success"
	case "error":
		lampColor = "trace_failure"
	}

	name := escapeInlineMD(truncatePlain(t.Name, 48))
	var titleContent strings.Builder
	fmt.Fprintf(&titleContent, "<font color='%s'>●</font>　%s", lampColor, name)
	if detail := strings.TrimSpace(t.Summary); detail != "" && detail != t.Name {
		fmt.Fprintf(&titleContent, "　<font color='grey'>%s</font>", escapeInlineMD(truncatePlain(detail, 64)))
	}
	if t.Elapsed > 0 {
		fmt.Fprintf(&titleContent, "　<font color='grey'>%s</font>", formatElapsed(t.Elapsed))
	}

	sections := make([]map[string]any, 0, 2)
	if in := strings.TrimSpace(t.Input); in != "" {
		sections = append(sections, map[string]any{
			"tag":       "markdown",
			"content":   fmt.Sprintf("**输入**\n\n```text\n%s\n```", sanitizeCodeBlockText(in, 250)),
			"text_size": "notation",
			"margin":    "0px",
		})
	}
	if out := strings.TrimSpace(t.Output); out != "" {
		sections = append(sections, map[string]any{
			"tag":       "markdown",
			"content":   fmt.Sprintf("**输出**\n\n```text\n%s\n```", sanitizeCodeBlockText(out, maxToolDetailRunes)),
			"text_size": "notation",
			"margin":    "0px",
		})
	}
	if len(sections) == 0 && strings.TrimSpace(t.Summary) != "" && t.Input == "" && t.Output == "" {
		// Compact single-line summary when I/O was omitted or stripped by budget guard.
		sections = append(sections, map[string]any{
			"tag":       "markdown",
			"content":   fmt.Sprintf("<font color='grey'>%s</font>", escapeInlineMD(truncatePlain(t.Summary, 160))),
			"text_size": "notation",
			"margin":    "0px",
		})
	}

	panel := map[string]any{
		"tag":              "collapsible_panel",
		"element_id":       "trace_tool_" + idSuffix,
		"expanded":         false,
		"direction":        "vertical",
		"vertical_spacing": "4px",
		"padding":          "4px 0px 0px 0px",
		"margin":           "0px 0px 0px 20px",
		"header": map[string]any{
			"title": map[string]any{
				"tag":       "markdown",
				"content":   titleContent.String(),
				"text_size": "notation",
				"icon": map[string]any{
					"tag":   "standard_icon",
					"token": toolStandardIcon(t.Name),
					"color": "grey",
				},
			},
			"vertical_align":      "center",
			"icon":                map[string]any{"tag": "standard_icon", "token": "down-small-ccm_outlined", "color": "grey", "size": "12px 12px"},
			"icon_position":       "right",
			"icon_expanded_angle": -180,
		},
		"elements": sections,
	}
	return panel
}

func buildTurnBodyMarkdown(snap plugin.TurnCardSnapshot) string {
	md := strings.TrimSpace(snap.Markdown)
	if md == "" {
		switch snap.State {
		case plugin.TurnStateRunning:
			phase := strings.TrimSpace(snap.Phase)
			if phase == "" {
				phase = "正在思考…"
			}
			return formatFontLines(phase, "grey")
		case plugin.TurnStateCompleted:
			return "<font color='grey'>任务已完成。</font>"
		case plugin.TurnStateCanceled:
			return "<font color='grey'>任务已中断。</font>"
		case plugin.TurnStateFailed:
			return "<font color='grey'>任务执行失败，请查看下方错误或点击右上角重试。</font>"
		}
	}
	return sanitizeCardMarkdown(md, maxCardMarkdownRunes)
}

func buildTraceFooter(snap plugin.TurnCardSnapshot, linkOpts CardLinkOptions) map[string]any {
	parts := make([]string, 0, 5)
	if snap.RunID != "" {
		parts = append(parts, "任务 #"+shortID(snap.RunID))
	}
	parts = append(parts, "耗时 "+formatElapsed(snap.Elapsed))
	if snap.NodeID != "" {
		parts = append(parts, snap.NodeID)
	}
	if snap.TokensIn > 0 || snap.TokensOut > 0 {
		parts = append(parts, fmt.Sprintf("%s/%s tok", formatTokens(snap.TokensIn), formatTokens(snap.TokensOut)))
	}
	if snap.CostUSD > 0 {
		parts = append(parts, fmt.Sprintf("$%.4f", snap.CostUSD))
	}
	wrappedURL := WrapAppLink(snap.WebURL, linkOpts.WebBaseURL, linkOpts.Brand, linkOpts.LinkOpenMode)
	return buildCompactFooter(strings.Join(parts, " · "), wrappedURL)
}

func buildCompactFooter(statusText, webURL string) map[string]any {
	cols := []map[string]any{{
		"tag":            "column",
		"width":          "weighted",
		"weight":         1,
		"vertical_align": "center",
		"elements": []map[string]any{{
			"tag":       "markdown",
			"content":   fmt.Sprintf("<font color='grey'>%s</font>", escapeInlineMD(statusText)),
			"text_size": "x-small",
			"margin":    "0px",
		}},
	}}
	if strings.TrimSpace(webURL) != "" {
		cols = append(cols, map[string]any{
			"tag":            "column",
			"width":          "auto",
			"vertical_align": "center",
			"elements": []map[string]any{{
				"tag":       "markdown",
				"content":   fmt.Sprintf("<font color='grey'>[查看详情](%s)</font>", webURL),
				"text_size": "x-small",
				"margin":    "0px",
			}},
		})
	}
	return map[string]any{
		"tag":                "column_set",
		"element_id":         "card_footer",
		"flex_mode":          "none",
		"horizontal_spacing": "8px",
		"vertical_align":     "center",
		"margin":             "6px 0px 0px 0px",
		"columns":            cols,
	}
}

func buildCardSummaryPreview(snap plugin.TurnCardSnapshot, title, liveTitle string) string {
	prefix := strings.TrimSpace(title)
	if snap.State == plugin.TurnStateRunning {
		if prefix == "" {
			return liveTitle
		}
		return fmt.Sprintf("%s · %s", prefix, liveTitle)
	}
	snippet := truncatePlain(strings.ReplaceAll(snap.Markdown, "\n", " "), 80)
	if snippet == "" {
		if prefix == "" {
			return liveTitle
		}
		return fmt.Sprintf("%s · %s", prefix, liveTitle)
	}
	if prefix == "" {
		return snippet
	}
	return fmt.Sprintf("%s · %s：%s", prefix, liveTitle, snippet)
}

// CardMetrics returns the serialized JSON byte size and total Schema 2.0 component tag count.
func CardMetrics(card map[string]any) (bytesLen int, components int) {
	raw, err := json.Marshal(card)
	if err == nil {
		bytesLen = len(raw)
	}
	components = countCardComponents(card)
	return bytesLen, components
}

func withinSafeCardLimits(card map[string]any) bool {
	b, c := CardMetrics(card)
	return b <= safeCardMaxBytes && c <= safeCardMaxComps
}

func countCardComponents(v any) int {
	switch node := v.(type) {
	case map[string]any:
		n := 0
		if tag, ok := node["tag"].(string); ok && tag != "" {
			n = 1
		}
		for _, child := range node {
			n += countCardComponents(child)
		}
		return n
	case []map[string]any:
		n := 0
		for _, child := range node {
			n += countCardComponents(child)
		}
		return n
	case []any:
		n := 0
		for _, child := range node {
			n += countCardComponents(child)
		}
		return n
	default:
		return 0
	}
}

func cloneTurnSnapshotForBudget(s plugin.TurnCardSnapshot) plugin.TurnCardSnapshot {
	cp := s
	if len(s.Tools) > 0 {
		cp.Tools = append([]plugin.ToolActivity(nil), s.Tools...)
	}
	if len(s.Groups) > 0 {
		cp.Groups = make([]plugin.TraceGroup, len(s.Groups))
		for i, g := range s.Groups {
			gc := g
			if len(g.Thinking) > 0 {
				gc.Thinking = append([]string(nil), g.Thinking...)
			}
			if len(g.Tools) > 0 {
				gc.Tools = append([]plugin.ToolActivity(nil), g.Tools...)
			}
			cp.Groups[i] = gc
		}
	}
	return cp
}

// stripOldestGroupDetail degrades card payload monotonically to stay within Feishu's safe limits:
// 1) strip oldest group's verbose tool Input/Output first (preserving group & tool headers)
// 2) strip oldest group's thinking text if still over budget.
func stripOldestGroupDetail(snap *plugin.TurnCardSnapshot) bool {
	for i := range snap.Groups {
		for j := range snap.Groups[i].Tools {
			if snap.Groups[i].Tools[j].Input != "" || snap.Groups[i].Tools[j].Output != "" {
				snap.Groups[i].Tools[j].Input = ""
				snap.Groups[i].Tools[j].Output = ""
				return true
			}
		}
	}
	for i := range snap.Groups {
		if len(snap.Groups[i].Thinking) > 0 {
			snap.Groups[i].Thinking = nil
			return true
		}
	}
	for j := range snap.Tools {
		if snap.Tools[j].Input != "" || snap.Tools[j].Output != "" {
			snap.Tools[j].Input = ""
			snap.Tools[j].Output = ""
			return true
		}
	}
	return false
}

func loadingIconElement(imgKey string, withSize bool) map[string]any {
	if strings.TrimSpace(imgKey) != "" {
		el := map[string]any{
			"tag":     "custom_icon",
			"img_key": imgKey,
		}
		if withSize {
			el["size"] = "18px 18px"
		}
		return el
	}
	el := map[string]any{
		"tag":   "standard_icon",
		"token": "loading_outlined",
		"color": "grey",
	}
	if withSize {
		el["size"] = "14px 14px"
	}
	return el
}

func turnStatePresentation(state plugin.TurnState) (title, tagColor, dotColor string) {
	switch state {
	case plugin.TurnStateRunning:
		return "执行中", "wathet", "trace_running"
	case plugin.TurnStateCompleted:
		return "已完成", "green", "trace_success"
	case plugin.TurnStateFailed:
		return "执行失败", "yellow", "trace_failure"
	case plugin.TurnStateCanceled:
		return "已中断", "grey", "grey"
	default:
		return "处理中", "wathet", "trace_running"
	}
}

// toolStandardIcon maps common Agent tool names to Feishu native standard_icon tokens.
func toolStandardIcon(name string) string {
	n := strings.ToLower(strings.TrimSpace(name))
	switch {
	case strings.Contains(n, "bash") || strings.Contains(n, "command") || strings.Contains(n, "exec") || strings.Contains(n, "shell") || strings.Contains(n, "terminal"):
		return "command_outlined"
	case strings.Contains(n, "read") || strings.Contains(n, "view") || strings.Contains(n, "cat") || strings.Contains(n, "open"):
		return "file-link-text_outlined"
	case strings.Contains(n, "edit") || strings.Contains(n, "write") || strings.Contains(n, "patch") || strings.Contains(n, "replace"):
		return "edit_outlined"
	case strings.Contains(n, "search") || strings.Contains(n, "grep") || strings.Contains(n, "find") || strings.Contains(n, "glob"):
		return "search_outlined"
	case strings.Contains(n, "web") || strings.Contains(n, "fetch") || strings.Contains(n, "http") || strings.Contains(n, "browser"):
		return "web-card_outlined"
	case strings.Contains(n, "git") || strings.Contains(n, "diff") || strings.Contains(n, "commit"):
		return "code_outlined"
	case strings.Contains(n, "test") || strings.Contains(n, "lint") || strings.Contains(n, "check"):
		return "doc-checklist_outlined"
	case strings.Contains(n, "sql") || strings.Contains(n, "db") || strings.Contains(n, "query"):
		return "data-sheet_outlined"
	case strings.Contains(n, "agent") || strings.Contains(n, "subagent"):
		return "robot_outlined"
	default:
		return "setting_outlined"
	}
}

func normalizeTagColor(color string) string {
	if color == "" || color == "grey" {
		return "neutral"
	}
	return color
}

// formatFontLines wraps each non-empty line independently in <font color='...'> so Feishu's
// inline parser never leaks dangling </font> tags across newlines.
func formatFontLines(text, color string) string {
	return formatFontLinesWithPrefix(text, color, "")
}

func formatFontLinesWithPrefix(text, color, prefix string) string {
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		escaped := escapeInlineMD(trimmed)
		if strings.Count(escaped, "`")%2 == 1 {
			escaped += "`"
		}
		if len(out) == 0 && prefix != "" {
			out = append(out, fmt.Sprintf("%s<font color='%s'>%s</font>", prefix, color, escaped))
		} else {
			out = append(out, fmt.Sprintf("<font color='%s'>%s</font>", color, escaped))
		}
	}
	return strings.Join(out, "\n")
}

// sanitizeCardMarkdown bounds length safely on UTF-8 rune boundaries and auto-closes
// an unclosed fenced code block so streaming updates never break Feishu Card 2.0 layout.
func sanitizeCardMarkdown(md string, maxRunes int) string {
	r := []rune(md)
	if len(r) > maxRunes {
		md = string(r[:maxRunes]) + "\n\n<font color='grey'>…（内容较长，完整结果请点击下方查看详情）</font>"
	}
	if strings.Count(md, "```")%2 == 1 {
		md += "\n```"
	}
	return md
}

func sanitizeCodeBlockText(s string, maxRunes int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) > maxRunes {
		s = string(r[:maxRunes]) + "…"
	}
	return strings.ReplaceAll(s, "```", "``\\`")
}

func formatElapsed(d time.Duration) string {
	secs := max(0, int(d.Seconds()))
	if secs < 60 {
		return fmt.Sprintf("%ds", secs)
	}
	m := secs / 60
	s := secs % 60
	if s == 0 {
		return fmt.Sprintf("%dm", m)
	}
	return fmt.Sprintf("%dm %ds", m, s)
}

func formatTokens(n int64) string {
	if n >= 1000 {
		return fmt.Sprintf("%.1fk", float64(n)/1000.0)
	}
	return fmt.Sprintf("%d", n)
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func truncatePlain(s string, maxRunes int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…"
}

func escapeInlineMD(s string) string {
	replacer := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	return replacer.Replace(s)
}

func fallbackTitle(s, def string) string {
	if strings.TrimSpace(s) != "" {
		return s
	}
	return def
}
