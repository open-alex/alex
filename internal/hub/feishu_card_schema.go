package hub

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

const (
	feishuTraceBodyPadding       = "8px 12px 10px 12px"
	feishuCompactBodySpacing     = "2px"
	feishuMaxCardMarkdownRunes   = 6000
	feishuMaxApprovalSummaryRune = 3600
	feishuMaxResolvedSummaryRune = 2000
	feishuMinApprovalSummaryRune = 300
	feishuFallbackSummaryRune    = 200
	feishuMaxToolDetailRunes     = 450
	feishuMaxThinkingRunes       = 500
)

var (
	feishuShellWrapperRe = regexp.MustCompile(`^(?:/bin/(?:zsh|bash|sh)|zsh|bash|sh)\s+-[a-z]*c\s+([\s\S]+)$`)
	feishuDeltaMarkerRe  = regexp.MustCompile(`\[\[alex-delta[^\]]*\]\]`)
)

// FeishuTurnState represents the lifecycle state of a turn rendered in a Feishu Schema 2.0 card.
type FeishuTurnState string

const (
	FeishuTurnStateRunning   FeishuTurnState = "running"
	FeishuTurnStateCompleted FeishuTurnState = "completed"
	FeishuTurnStateFailed    FeishuTurnState = "failed"
	FeishuTurnStateCanceled  FeishuTurnState = "canceled"
	FeishuTurnStateMerged    FeishuTurnState = "merged" // a later message gets the answer
	FeishuTurnStateUnsent    FeishuTurnState = "unsent" // no turn began, so there is none to try again
)

// FeishuToolStep represents one tool execution row inside a TurnCard's collapsible trace panel.
type FeishuToolStep struct {
	ID          string
	RawTool     string
	DisplayName string
	Category    string
	Summary     string
	Input       string
	Output      string
	Status      string // "running" | "done" | "error" | "blocked" | unclear
	Elapsed     time.Duration
}

// FeishuTurnCardSnapshot is the side-effect-free input snapshot for BuildFeishuTurnCard.
type FeishuTurnCardSnapshot struct {
	ThreadID     string
	SessionID    string
	Title        string
	NodeName     string
	Harness      string
	Model        string
	State        FeishuTurnState
	Phase        string
	Retrying     string // while the model does not answer and is asked again
	Notice       string // why this turn runs in a new session
	Tier         string // what it works with instead of the chosen permission, see tierInEffect
	Waits        string // why a turn that has come to its end is still running
	Markdown     string
	ErrorMessage string
	Elapsed      time.Duration
	TokensIn     int64
	TokensOut    int64
	CostUSD      float64
	Tools        []FeishuToolStep
	Thinking     []string
	WebURL       string
	Restricted   bool
}

// FeishuTurnCardOptions carries optional Feishu assets and AppLink rewriting settings.
type FeishuTurnCardOptions struct {
	LoadingImageKey string
	WebBaseURL      string
	Brand           string
	LinkOpenMode    string
	Again           int // tells it from the cards its message had before
}

// FeishuCardLinkOptions controls AppLink wrapping for links rendered inside Feishu cards.
type FeishuCardLinkOptions struct {
	WebBaseURL   string
	Brand        string
	LinkOpenMode string
}

// FeishuApprovalCardInput holds the domain approval and contextual metadata for a pending card.
type FeishuApprovalCardInput struct {
	Approval    domain.Approval
	NodeName    string
	ThreadTitle string
	WebURL      string
	Restricted  bool
}

// FeishuApprovalResolution holds the outcome metadata for locking a resolved approval card.
type FeishuApprovalResolution struct {
	Approval    domain.Approval
	NodeName    string
	ThreadTitle string
	Approved    bool
	ResolvedVia string
	Resolver    string
	Note        string
	ResolvedAt  time.Time
	WebURL      string
	Restricted  bool
}

// BuildFeishuTurnCard constructs a borderless Feishu Card Schema 2.0 conversation/trace card
// with collapsible execution steps, streaming config while running, semantic tool labels via
// protocol.HumanizeTool, and automatic 24 KiB / 180-component budget degradation.
func BuildFeishuTurnCard(snap FeishuTurnCardSnapshot, opts FeishuTurnCardOptions) map[string]any {
	working := cloneFeishuTurnSnapshotForBudget(snap)
	omittedTools := 0

	card := assembleFeishuTurnCard(working, omittedTools, opts)
	for !withinFeishuSafeCardLimits(card) {
		if stripOldestFeishuTurnDetail(&working) {
			card = assembleFeishuTurnCard(working, omittedTools, opts)
			continue
		}
		if len(working.Tools) > 4 {
			drop := max(1, len(working.Tools)-4)
			omittedTools += drop
			working.Tools = working.Tools[drop:]
			card = assembleFeishuTurnCard(working, omittedTools, opts)
			continue
		}
		if len(working.Tools) > 0 {
			omittedTools++
			working.Tools = working.Tools[1:]
			card = assembleFeishuTurnCard(working, omittedTools, opts)
			continue
		}
		working.Thinking = nil
		working.Markdown = feishuTruncatePlain(working.Markdown, 3600)
		card = assembleFeishuTurnCard(working, omittedTools, opts)
		if !withinFeishuSafeCardLimits(card) {
			working.Markdown = feishuTruncatePlain(working.Markdown, 1200)
			card = assembleFeishuTurnCard(working, omittedTools, opts)
		}
		break
	}
	return card
}

func assembleFeishuTurnCard(snap FeishuTurnCardSnapshot, omittedTools int, opts FeishuTurnCardOptions) map[string]any {
	isRunning := snap.State == FeishuTurnStateRunning
	liveTitle, statusColor, dotColor := feishuTurnStatePresentation(snap.State)
	compactTitle := feishuTruncatePlain(cleanFeishuThreadTitle(snap.Title), 72)

	bodyElements := make([]map[string]any, 0, 8)

	// 1. Top row: indigo Harness·Model badge + muted title, and optional action button.
	topSummary := buildFeishuTurnTopSummary(snap, compactTitle)
	actionButtons := buildFeishuTurnActionButtons(snap)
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

	// 2. Execution trace collapsible panel (expanded while running, auto-collapsed when finished)
	// or compact task_status line when no tools/thinking exist.
	hasTrace := len(snap.Tools) > 0 || len(snap.Thinking) > 0 || omittedTools > 0
	if hasTrace {
		bodyElements = append(bodyElements, buildFeishuTraceOverviewPanel(snap, isRunning, liveTitle, dotColor, omittedTools, opts.LoadingImageKey))
	} else {
		statusLine := fmt.Sprintf("<text_tag color='%s'>%s</text_tag>　%s", feishuNormalizeTagColor(statusColor), liveTitle, feishuFormatElapsed(snap.Elapsed))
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
			statusDiv["icon"] = feishuLoadingIconElement(opts.LoadingImageKey, true)
		}
		bodyElements = append(bodyElements, statusDiv)
	}

	// 3. Main human-readable Markdown output.
	bodyMD := BuildFeishuTurnBodyMarkdown(snap, opts)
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
	if snap.State == FeishuTurnStateFailed && strings.TrimSpace(snap.ErrorMessage) != "" {
		errText := strings.TrimSpace(snap.ErrorMessage)
		if snap.Restricted {
			errText = scrubFeishuInternalLinks(errText, opts.WebBaseURL)
		}
		bodyElements = append(bodyElements, map[string]any{
			"tag":       "markdown",
			"content":   say.T("<text_tag color='yellow'>错误</text_tag>\u3000%s", feishuEscapeInlineMD(feishuTruncatePlain(errText, 320))),
			"text_size": "x-small",
			"margin":    "6px 0px 0px 0px",
		})
	}

	// 5. Ultra-lightweight x-small two-column footer.
	bodyElements = append(bodyElements, buildFeishuTraceFooter(snap, FeishuCardLinkOptions{
		WebBaseURL:   opts.WebBaseURL,
		Brand:        opts.Brand,
		LinkOpenMode: opts.LinkOpenMode,
	}))

	summaryText := buildFeishuCardSummaryPreview(snap, compactTitle, liveTitle)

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
			"vertical_spacing": feishuCompactBodySpacing,
			"padding":          feishuTraceBodyPadding,
			"elements":         bodyElements,
		},
	}
}

func buildFeishuTurnTopSummary(snap FeishuTurnCardSnapshot, compactTitle string) map[string]any {
	harnessLabel := feishuFriendlyHarnessName(snap.Harness)
	var badgeLabel string
	switch {
	case harnessLabel != "" && strings.TrimSpace(snap.Model) != "":
		badgeLabel = harnessLabel + " · " + feishuTruncatePlain(strings.TrimSpace(snap.Model), 24)
	case harnessLabel != "":
		badgeLabel = harnessLabel
	case strings.TrimSpace(snap.Model) != "":
		badgeLabel = feishuTruncatePlain(strings.TrimSpace(snap.Model), 24)
	case strings.TrimSpace(snap.NodeName) != "":
		badgeLabel = feishuTruncatePlain(strings.TrimSpace(snap.NodeName), 24)
	}

	if badgeLabel != "" {
		content := fmt.Sprintf("<text_tag color='indigo'>%s</text_tag>", feishuEscapeInlineMD(badgeLabel))
		if compactTitle != "" && compactTitle != "Alex" {
			content += fmt.Sprintf("　<font color='grey'>%s</font>", feishuEscapeInlineMD(compactTitle))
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

func buildFeishuTurnActionButtons(snap FeishuTurnCardSnapshot) []map[string]any {
	switch snap.State {
	case FeishuTurnStateRunning:
		return []map[string]any{{
			"tag":        "button",
			"element_id": "interrupt",
			"text":       map[string]any{"tag": "plain_text", "content": say.T("停止")},
			"type":       "danger",
			"size":       "small",
			"margin":     "0px",
			"behaviors": []map[string]any{{
				"type": "callback",
				"value": map[string]any{
					"action":     "interrupt",
					"thread_id":  snap.ThreadID,
					"session_id": snap.SessionID,
				},
			}},
		}}
	case FeishuTurnStateFailed, FeishuTurnStateCanceled:
		return []map[string]any{{
			"tag":        "button",
			"element_id": "retry",
			"text":       map[string]any{"tag": "plain_text", "content": say.T("重试")},
			"type":       "primary",
			"size":       "small",
			"margin":     "0px",
			"behaviors": []map[string]any{{
				"type": "callback",
				"value": map[string]any{
					"action":    "retry",
					"thread_id": snap.ThreadID,
				},
			}},
		}}
	default:
		return nil
	}
}

func buildFeishuTraceOverviewPanel(snap FeishuTurnCardSnapshot, isRunning bool, liveTitle, dotColor string, omittedTools int, loadingImgKey string) map[string]any {
	elapsedPrefix := say.T("耗时")
	if isRunning {
		elapsedPrefix = say.T("已运行")
	}

	children := make([]map[string]any, 0, len(snap.Thinking)+len(snap.Tools)+1)
	if omittedTools > 0 {
		notice := say.T("已省略更早的 %d 个执行步骤（完整记录请点下方查看详情）", omittedTools)
		if snap.Restricted {
			notice = say.T("已省略更早的 %d 个执行步骤", omittedTools)
		}
		children = append(children, map[string]any{
			"tag":        "markdown",
			"element_id": "trace_omission",
			"content":    fmt.Sprintf("<font color='grey'>%s</font>", notice),
			"text_size":  "x-small",
			"margin":     "2px 0px",
		})
	}

	for _, th := range snap.Thinking {
		trimmed := strings.TrimSpace(th)
		if trimmed == "" {
			continue
		}
		children = append(children, map[string]any{
			"tag":       "markdown",
			"content":   feishuFormatFontLinesWithPrefix(feishuTruncatePlain(trimmed, feishuMaxThinkingRunes), "grey", say.T("**思考过程**\u3000")),
			"text_size": "notation",
			"margin":    "0px 0px 2px 16px",
			"icon": map[string]any{
				"tag":   "standard_icon",
				"token": "mindnote_outlined",
				"color": "grey",
			},
		})
	}

	for idx, t := range snap.Tools {
		children = append(children, buildFeishuNestedToolPanel(t, fmt.Sprintf("%d", idx)))
	}

	totalSteps := len(snap.Tools) + omittedTools
	var stepParts []string
	if len(snap.Thinking) > 0 {
		stepParts = append(stepParts, say.T("%d 段思考", len(snap.Thinking)))
	}
	if totalSteps > 0 {
		stepParts = append(stepParts, say.T("共 %d 步", totalSteps))
	}
	stepLabel := strings.Join(stepParts, " · ")

	headerMD := fmt.Sprintf(
		"%s %s　<font color='%s'>● %s</font>",
		elapsedPrefix,
		feishuFormatElapsed(snap.Elapsed),
		dotColor,
		liveTitle,
	)
	if stepLabel != "" {
		headerMD += fmt.Sprintf("　<font color='grey'>%s</font>", stepLabel)
	}

	titleObj := map[string]any{
		"tag":       "markdown",
		"content":   headerMD,
		"text_size": "notation",
	}
	if isRunning {
		titleObj["icon"] = feishuLoadingIconElement(loadingImgKey, false)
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

func buildFeishuNestedToolPanel(t FeishuToolStep, idSuffix string) map[string]any {
	lampColor := "trace_running"
	switch strings.ToLower(strings.TrimSpace(t.Status)) {
	case "done", "ok", "completed":
		lampColor = "trace_success"
	case "error", "failed", "denied", "blocked":
		lampColor = "trace_failure"
	case unclear:
		lampColor = "grey"
	}

	displayName, category := humanizeFeishuToolStep(t)
	safeName := feishuEscapeInlineMD(feishuTruncatePlain(displayName, 48))
	if t.Status == unclear {
		safeName += "　" + say.T("结果不明")
	}

	var titleContent strings.Builder
	fmt.Fprintf(&titleContent, "<font color='%s'>●</font>　%s", lampColor, safeName)
	if detail := strings.TrimSpace(t.Summary); detail != "" && detail != displayName && detail != t.RawTool {
		fmt.Fprintf(&titleContent, "　<font color='grey'>%s</font>", feishuEscapeInlineMD(feishuTruncatePlain(detail, 64)))
	}
	if t.Elapsed > 0 {
		fmt.Fprintf(&titleContent, "　<font color='grey'>%s</font>", feishuFormatElapsed(t.Elapsed))
	}

	sections := make([]map[string]any, 0, 2)
	if in := strings.TrimSpace(t.Input); in != "" {
		sections = append(sections, map[string]any{
			"tag":       "markdown",
			"content":   say.T("**输入**\n\n```text\n%s\n```", feishuSanitizeCodeBlockText(in, 250)),
			"text_size": "notation",
			"margin":    "0px",
		})
	}
	if out := strings.TrimSpace(t.Output); out != "" {
		sections = append(sections, map[string]any{
			"tag":       "markdown",
			"content":   say.T("**输出**\n\n```text\n%s\n```", feishuSanitizeCodeBlockText(out, feishuMaxToolDetailRunes)),
			"text_size": "notation",
			"margin":    "0px",
		})
	}
	if len(sections) == 0 && strings.TrimSpace(t.Summary) != "" && t.Input == "" && t.Output == "" {
		sections = append(sections, map[string]any{
			"tag":       "markdown",
			"content":   fmt.Sprintf("<font color='grey'>%s</font>", feishuEscapeInlineMD(feishuTruncatePlain(t.Summary, 160))),
			"text_size": "notation",
			"margin":    "0px",
		})
	}

	return map[string]any{
		"tag":              "collapsible_panel",
		"element_id":       "trace_tool_" + idSuffix,
		"expanded":         false,
		"direction":        "vertical",
		"vertical_spacing": "4px",
		"padding":          "4px 0px 0px 0px",
		"margin":           "0px 0px 0px 16px",
		"header": map[string]any{
			"title": map[string]any{
				"tag":       "markdown",
				"content":   titleContent.String(),
				"text_size": "notation",
				"icon": map[string]any{
					"tag":   "standard_icon",
					"token": feishuToolStandardIcon(category, t.RawTool),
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
}

func humanizeFeishuToolStep(t FeishuToolStep) (displayName, category string) {
	lbl := protocol.HumanizeTool(t.RawTool)
	displayName = strings.TrimSpace(t.DisplayName)
	lowDisplay := strings.ToLower(displayName)
	if displayName == "" || strings.HasPrefix(lowDisplay, "mcp__") || strings.HasPrefix(lowDisplay, "alex_") || strings.HasPrefix(lowDisplay, "alex/") {
		if displayName != "" && t.RawTool == "" {
			lbl = protocol.HumanizeTool(displayName)
		}
		displayName = lbl.DisplayName
	}
	category = strings.TrimSpace(t.Category)
	if category == "" {
		category = lbl.Category
	}
	return displayName, category
}

// BuildFeishuTurnBodyMarkdown produces the adapted Markdown content for a TurnCard's final_output element.
// It is exported so the CardKit streaming transport can send incremental element-content updates.
func BuildFeishuTurnBodyMarkdown(snap FeishuTurnCardSnapshot, opts FeishuTurnCardOptions) string {
	if snap.Notice != "" && !snap.Restricted {
		line := feishuFormatFontLines(snap.Notice, "grey")
		snap.Notice = ""
		return line + "\n\n" + BuildFeishuTurnBodyMarkdown(snap, opts)
	}
	if snap.Tier != "" && !snap.Restricted {
		line := feishuFormatFontLines(snap.Tier, "orange")
		snap.Tier = ""
		return line + "\n\n" + BuildFeishuTurnBodyMarkdown(snap, opts)
	}
	if lines := blockedSteps(snap); lines != "" {
		snap.Tools = nil
		return lines + "\n\n" + BuildFeishuTurnBodyMarkdown(snap, opts)
	}
	if snap.Waits != "" && snap.State == FeishuTurnStateRunning && !snap.Restricted {
		line := feishuFormatFontLines(snap.Waits, "grey")
		snap.Waits = ""
		return BuildFeishuTurnBodyMarkdown(snap, opts) + "\n\n" + line
	}
	md := strings.TrimSpace(snap.Markdown)
	if md == "" {
		switch snap.State {
		case FeishuTurnStateRunning:
			phase := cmp.Or(snap.Retrying, strings.TrimSpace(snap.Phase))
			if phase == "" {
				phase = say.T("正在思考…")
			}
			return feishuFormatFontLines(phase, "grey")
		case FeishuTurnStateCompleted:
			return say.T("<font color='grey'>任务已完成。</font>")
		case FeishuTurnStateCanceled:
			return say.T("<font color='grey'>已停止。</font>")
		case FeishuTurnStateFailed:
			return say.T("<font color='grey'>任务执行失败，请查看下方错误或点击右上角重试。</font>")
		default:
			return say.T("<font color='grey'>正在处理…</font>")
		}
	}

	adapted := adaptFeishuMarkdown(md, feishuCardMDOptions{
		RemainingTables:    feishuMaxNativeTables,
		MaxRunes:           feishuMaxCardMarkdownRunes,
		StripInternalLinks: snap.Restricted,
		WebBaseURL:         opts.WebBaseURL,
		WrapLink: func(raw string) string {
			if snap.Restricted {
				return raw
			}
			return wrapFeishuAppLink(raw, opts.WebBaseURL, opts.Brand, opts.LinkOpenMode)
		},
	}).Content
	if snap.Restricted {
		adapted = scrubFeishuInternalLinks(adapted, opts.WebBaseURL)
	}
	if snap.Retrying != "" && snap.State == FeishuTurnStateRunning {
		adapted += "\n\n" + feishuFormatFontLines(snap.Retrying, "grey")
	}
	return adapted
}

// blockedSteps names what the auto tier did not let through. The steps
// themselves are folded away.
func blockedSteps(snap FeishuTurnCardSnapshot) string {
	const shown = 3
	var lines []string
	more := 0
	for _, t := range snap.Tools {
		switch {
		case t.Status != "blocked" || snap.Restricted:
		case len(lines) == shown:
			more++
		default:
			name, _ := humanizeFeishuToolStep(t)
			lines = append(lines, feishuFormatFontLines(say.T("自动模式拦下了 %s：%s", feishuTruncatePlain(cmp.Or(strings.TrimSpace(t.Summary), name), 80), feishuTruncatePlain(strings.TrimSpace(t.Output), 200)), "orange"))
		}
	}
	if more > 0 {
		lines = append(lines, feishuFormatFontLines(say.T("另有 %d 步也被拦下", more), "orange"))
	}
	return strings.Join(lines, "\n")
}

func buildFeishuTraceFooter(snap FeishuTurnCardSnapshot, linkOpts FeishuCardLinkOptions) map[string]any {
	parts := make([]string, 0, 5)
	parts = append(parts, say.T("耗时 %s", feishuFormatElapsed(snap.Elapsed)))
	if node := strings.TrimSpace(snap.NodeName); node != "" {
		parts = append(parts, node)
	}
	if snap.TokensIn > 0 || snap.TokensOut > 0 {
		parts = append(parts, fmt.Sprintf("%s/%s tok", feishuFormatTokens(snap.TokensIn), feishuFormatTokens(snap.TokensOut)))
	}
	if snap.CostUSD > 0 {
		parts = append(parts, fmt.Sprintf("$%.4f", snap.CostUSD))
	}
	var wrappedURL string
	if !snap.Restricted && strings.TrimSpace(snap.WebURL) != "" {
		wrappedURL = wrapFeishuAppLink(snap.WebURL, linkOpts.WebBaseURL, linkOpts.Brand, linkOpts.LinkOpenMode)
	}
	return buildFeishuCompactFooter(strings.Join(parts, " · "), wrappedURL)
}

func buildFeishuCompactFooter(statusText, webURL string) map[string]any {
	cols := []map[string]any{{
		"tag":            "column",
		"width":          "weighted",
		"weight":         1,
		"vertical_align": "center",
		"elements": []map[string]any{{
			"tag":       "markdown",
			"content":   fmt.Sprintf("<font color='grey'>%s</font>", feishuEscapeInlineMD(statusText)),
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
				"content":   say.T("<font color='grey'>[查看详情](%s)</font>", webURL),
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

func buildFeishuCardSummaryPreview(snap FeishuTurnCardSnapshot, title, liveTitle string) string {
	prefix := strings.TrimSpace(title)
	if snap.State == FeishuTurnStateRunning {
		if prefix == "" {
			return liveTitle
		}
		return fmt.Sprintf("%s · %s", prefix, liveTitle)
	}
	snippet := feishuTruncatePlain(stripFeishuInlineMarkdown(strings.ReplaceAll(snap.Markdown, "\n", " ")), 80)
	if snippet == "" {
		if prefix == "" {
			return liveTitle
		}
		return fmt.Sprintf("%s · %s", prefix, liveTitle)
	}
	if prefix == "" {
		return snippet
	}
	return say.T("%s · %s：%s", prefix, liveTitle, snippet)
}

// --- Approval Cards ---

// presentedApproval is a request in words, the same on a card and on the pages.
type presentedApproval struct {
	KindLabel   string         `json:"kind"`
	Title       string         `json:"title"` // in Alex's words, never the executor's
	Command     string         `json:"-"`
	Flags       []string       `json:"flags,omitempty"`
	Parts       []approvalPart `json:"parts,omitempty"`
	Dir         string         `json:"dir,omitempty"`
	Says        string         `json:"says,omitempty"` // what the executor says about it
	NodeLabel   string         `json:"-"`
	ThreadTitle string         `json:"-"`
}

// approvalPart is one thing to read before agreeing.
type approvalPart struct {
	Label  string `json:"label,omitempty"`
	Text   string `json:"text"`
	Form   string `json:"form"`             // "bash" and "code" are shown as written, "line" on one line, "text" as Markdown
	Hidden int    `json:"hidden,omitempty"` // characters cut off before it got here
}

// BuildFeishuApprovalCard constructs a pending interactive Schema 2.0 approval card.
func BuildFeishuApprovalCard(in FeishuApprovalCardInput, linkOpts FeishuCardLinkOptions) map[string]any {
	presented := presentApproval(in.Approval, in.NodeName, in.ThreadTitle)
	summaryLimit := feishuMaxApprovalSummaryRune
	card := assembleFeishuApprovalCard(in, presented, linkOpts, summaryLimit)
	for !withinFeishuSafeCardLimits(card) && summaryLimit > feishuMinApprovalSummaryRune {
		summaryLimit = max(feishuMinApprovalSummaryRune, summaryLimit*2/3)
		card = assembleFeishuApprovalCard(in, presented, linkOpts, summaryLimit)
	}
	if !withinFeishuSafeCardLimits(card) {
		card = assembleFeishuApprovalCard(in, presented, linkOpts, feishuFallbackSummaryRune)
	}
	return card
}

func assembleFeishuApprovalCard(in FeishuApprovalCardInput, p presentedApproval, linkOpts FeishuCardLinkOptions, detailLimit int) map[string]any {
	titleText := feishuEscapeInlineMD(feishuTruncatePlain(feishuFallbackTitle(p.Title, say.T("操作确认")), 72))
	headerLine := fmt.Sprintf("**%s**", titleText)
	headerLine += feishuApprovalTags(p)

	elements := make([]map[string]any, 0, 6)
	elements = append(elements, map[string]any{
		"tag":       "markdown",
		"content":   headerLine,
		"text_size": "normal_v2",
		"margin":    "0px",
	})

	if ctxLine := formatFeishuApprovalContext(p); ctxLine != "" {
		elements = append(elements, map[string]any{
			"tag":        "markdown",
			"element_id": "approval_context",
			"content":    fmt.Sprintf("<font color='grey'>%s</font>", feishuEscapeInlineMD(ctxLine)),
			"text_size":  "x-small",
			"margin":     "2px 0px 0px 0px",
		})
	}

	if previewMD := buildFeishuApprovalPreviewMD(p, detailLimit, in.Restricted, in.WebURL, linkOpts); previewMD != "" {
		elements = append(elements, buildFeishuInsetPreviewBox(previewMD))
	}

	approvalID := string(in.Approval.ID)
	approveBtn := map[string]any{
		"tag":        "button",
		"element_id": "approval_approve",
		"text":       map[string]any{"tag": "plain_text", "content": say.T("批准")},
		"type":       "primary",
		"size":       "small",
		"width":      "default",
		"behaviors": []map[string]any{{
			"type": "callback",
			"value": map[string]any{
				"action":      "approval_resolve",
				"approval_id": approvalID,
				"decision":    "approve",
			},
		}},
	}
	denyBtn := map[string]any{
		"tag":        "button",
		"element_id": "approval_deny",
		"text":       map[string]any{"tag": "plain_text", "content": say.T("拒绝")},
		"type":       "danger",
		"size":       "small",
		"width":      "default",
		"behaviors": []map[string]any{{
			"type": "callback",
			"value": map[string]any{
				"action":      "approval_resolve",
				"approval_id": approvalID,
				"decision":    "deny",
			},
		}},
	}
	elements = append(elements, map[string]any{
		"tag":                "column_set",
		"element_id":         "approval_actions",
		"flex_mode":          "none",
		"horizontal_spacing": "8px",
		"vertical_align":     "center",
		"margin":             "8px 0px 0px 0px",
		"columns": []map[string]any{
			{
				"tag":            "column",
				"width":          "auto",
				"vertical_align": "center",
				"elements":       []map[string]any{approveBtn},
			},
			{
				"tag":            "column",
				"width":          "auto",
				"vertical_align": "center",
				"elements":       []map[string]any{denyBtn},
			},
		},
	})

	var wrappedURL string
	if !in.Restricted && strings.TrimSpace(in.WebURL) != "" {
		wrappedURL = wrapFeishuAppLink(in.WebURL, linkOpts.WebBaseURL, linkOpts.Brand, linkOpts.LinkOpenMode)
	}
	elements = append(elements, buildFeishuCompactFooter(say.T("待确认 · #%s", feishuShortID(approvalID)), wrappedURL))

	summaryPreview := say.T("待确认：%s", feishuTruncatePlain(feishuFallbackTitle(p.Title, say.T("操作确认")), 64))
	return map[string]any{
		"schema": "2.0",
		"config": map[string]any{
			"update_multi": true,
			"width_mode":   "default",
			"summary":      map[string]any{"content": summaryPreview},
		},
		"body": map[string]any{
			"direction":        "vertical",
			"vertical_spacing": feishuCompactBodySpacing,
			"padding":          feishuTraceBodyPadding,
			"elements":         elements,
		},
	}
}

// BuildFeishuResolvedApprovalCard locks an approval card after resolution by keeping the title
// and grey preview box intact while removing all interactive buttons.
func BuildFeishuResolvedApprovalCard(res FeishuApprovalResolution, linkOpts FeishuCardLinkOptions) map[string]any {
	presented := presentApproval(res.Approval, res.NodeName, res.ThreadTitle)
	summaryLimit := feishuMaxResolvedSummaryRune
	card := assembleFeishuResolvedApprovalCard(res, presented, linkOpts, summaryLimit)
	for !withinFeishuSafeCardLimits(card) && summaryLimit > feishuMinApprovalSummaryRune {
		summaryLimit = max(feishuMinApprovalSummaryRune, summaryLimit*2/3)
		card = assembleFeishuResolvedApprovalCard(res, presented, linkOpts, summaryLimit)
	}
	if !withinFeishuSafeCardLimits(card) {
		card = assembleFeishuResolvedApprovalCard(res, presented, linkOpts, feishuFallbackSummaryRune)
	}
	return card
}

func assembleFeishuResolvedApprovalCard(res FeishuApprovalResolution, p presentedApproval, linkOpts FeishuCardLinkOptions, detailLimit int) map[string]any {
	statusLabel, via, note := say.T("已拒绝"), feishuResolvedViaLabel(res.ResolvedVia, res.Resolver), strings.TrimSpace(res.Note)
	if res.Approval.Status == domain.ApprovalExpired {
		// Nobody decided this one, so naming a person or a channel would mislead.
		statusLabel, via, note = say.T("已失效"), "", cmp.Or(note, say.T("没有执行，要继续就直接说"))
		if res.Approval.Resolver == "stopped" {
			statusLabel = say.T("已停止")
		}
	} else if res.Approved {
		statusLabel = say.T("已批准")
	}
	titleText := feishuEscapeInlineMD(feishuTruncatePlain(feishuFallbackTitle(p.Title, say.T("操作确认")), 72))
	headerLine := fmt.Sprintf("**%s**", titleText)
	headerLine += feishuApprovalTags(p)

	elements := make([]map[string]any, 0, 4)
	elements = append(elements, map[string]any{
		"tag":       "markdown",
		"content":   headerLine,
		"text_size": "normal_v2",
		"margin":    "0px",
	})
	if ctxLine := formatFeishuApprovalContext(p); ctxLine != "" {
		elements = append(elements, map[string]any{
			"tag":        "markdown",
			"element_id": "approval_context",
			"content":    fmt.Sprintf("<font color='grey'>%s</font>", feishuEscapeInlineMD(ctxLine)),
			"text_size":  "x-small",
			"margin":     "2px 0px 0px 0px",
		})
	}
	if previewMD := buildFeishuApprovalPreviewMD(p, detailLimit, res.Restricted, res.WebURL, linkOpts); previewMD != "" {
		elements = append(elements, buildFeishuInsetPreviewBox(previewMD))
	}

	parts := []string{statusLabel}
	if via != "" {
		parts = append(parts, via)
	}
	if note != "" {
		parts = append(parts, feishuTruncatePlain(note, 60))
	}
	if !res.ResolvedAt.IsZero() {
		parts = append(parts, res.ResolvedAt.Local().Format("15:04"))
	}

	var wrappedURL string
	if !res.Restricted && strings.TrimSpace(res.WebURL) != "" {
		wrappedURL = wrapFeishuAppLink(res.WebURL, linkOpts.WebBaseURL, linkOpts.Brand, linkOpts.LinkOpenMode)
	}
	footerMD := fmt.Sprintf("<font color='grey'>%s</font>", feishuEscapeInlineMD(strings.Join(parts, " · ")))
	if wrappedURL != "" {
		footerMD += say.T("  <font color='grey'>·</font>  [查看详情](%s)", wrappedURL)
	}
	elements = append(elements, map[string]any{
		"tag":        "markdown",
		"element_id": "approval_footer",
		"content":    footerMD,
		"text_size":  "x-small",
		"margin":     "6px 0px 0px 0px",
	})

	resolvedPreview := say.T("%s：%s", statusLabel, feishuTruncatePlain(feishuFallbackTitle(p.Title, say.T("操作确认")), 64))
	return map[string]any{
		"schema": "2.0",
		"config": map[string]any{
			"update_multi": true,
			"width_mode":   "default",
			"summary":      map[string]any{"content": resolvedPreview},
		},
		"body": map[string]any{
			"direction":        "vertical",
			"vertical_spacing": feishuCompactBodySpacing,
			"padding":          feishuTraceBodyPadding,
			"elements":         elements,
		},
	}
}

func feishuResolvedViaLabel(via, resolver string) string {
	lowVia := strings.ToLower(strings.TrimSpace(via))
	lowRes := strings.ToLower(strings.TrimSpace(resolver))
	switch {
	case lowVia == "web" || strings.Contains(lowVia, "web") || lowRes == "web":
		return say.T("Web 端")
	case lowVia == "feishu" || lowVia == "lark" || strings.HasPrefix(lowVia, "channel:") || strings.Contains(lowVia, "feishu") || strings.HasPrefix(lowRes, "feishu"):
		return say.T("飞书端")
	case strings.TrimSpace(via) != "":
		return feishuTruncatePlain(via, 20)
	case strings.TrimSpace(resolver) != "":
		return feishuTruncatePlain(resolver, 20)
	default:
		return ""
	}
}

func formatFeishuApprovalContext(p presentedApproval) string {
	var parts []string
	if p.NodeLabel != "" {
		parts = append(parts, p.NodeLabel)
	}
	if p.ThreadTitle != "" {
		parts = append(parts, feishuTruncatePlain(p.ThreadTitle, 44))
	}
	return strings.Join(parts, " · ")
}

func feishuApprovalTags(p presentedApproval) string {
	tags := ""
	if p.KindLabel != "" {
		tags = fmt.Sprintf("  <text_tag color='neutral'>%s</text_tag>", feishuEscapeInlineMD(p.KindLabel))
	}
	for _, flag := range p.Flags {
		tags += fmt.Sprintf("  <text_tag color='orange'>%s</text_tag>", feishuEscapeInlineMD(flag))
	}
	return tags
}

// buildFeishuApprovalPreviewMD shows as much as fits, and says what does not.
func buildFeishuApprovalPreviewMD(p presentedApproval, maxRunes int, restricted bool, webURL string, linkOpts FeishuCardLinkOptions) string {
	var blocks []string
	cut := false
	room := shareRoom(maxRunes, p.Parts)
	for i, part := range p.Parts {
		text := part.Text
		if restricted && part.Form == "code" { // others in the group may not be meant to read the file
			cut = true
			blocks = append(blocks, "**"+feishuEscapeInlineMD(part.Label)+"** "+say.T("%d 字，内容不在群里显示", utf8.RuneCountInString(text)+part.Hidden))
			continue
		}
		if restricted && (part.Form == "line" || part.Form == "text") {
			text = scrubFeishuInternalLinks(text, linkOpts.WebBaseURL)
		}
		r := []rune(text)
		kept := string(r[:min(len(r), room[i])])
		label := ""
		if part.Label != "" {
			label = "**" + feishuEscapeInlineMD(part.Label) + "**"
		}
		switch part.Form {
		case "line":
			kept = strings.TrimSpace(label + "　`" + feishuSanitizeInlineCode(strings.Join(strings.Fields(kept), " ")) + "`")
		case "text":
			kept = strings.TrimSpace(label + "\n" + closeMarkdownFences(transformFeishuMDLinesOutsideFences(kept, feishuCardMDOptions{})))
		default:
			lang := strings.TrimPrefix(part.Form, "code")
			kept = strings.TrimSpace(label + fmt.Sprintf("\n```%s\n%s\n```", lang, strings.ReplaceAll(kept, "```", "``\\`")))
		}
		blocks = append(blocks, kept)
		if rest := len(r) - min(len(r), room[i]) + part.Hidden; rest > 0 {
			cut = true
			blocks = append(blocks, "<font color='orange'>"+say.T("还有 %d 字没显示", rest)+"</font>")
		}
	}
	if cut {
		see, open := say.T("全文请在网页上看，再决定。"), say.Later("[去网页看全文](%s)，再决定。")
		if slices.ContainsFunc(p.Parts, func(part approvalPart) bool { return part.Hidden > 0 }) {
			see, open = say.T("更多请在网页上看，再决定。"), say.Later("[去网页看更多](%s)，再决定。") // too long even for the page
		}
		if link := wrapFeishuAppLink(webURL, linkOpts.WebBaseURL, linkOpts.Brand, linkOpts.LinkOpenMode); link != "" && !restricted {
			see = say.T(open, link)
		}
		blocks = append(blocks, see)
	}
	for _, line := range []string{p.Dir, p.Says} {
		if line != "" {
			blocks = append(blocks, fmt.Sprintf("<font color='grey'>%s</font>", feishuEscapeInlineMD(feishuTruncatePlain(line, 200))))
		}
	}
	return strings.Join(blocks, "\n")
}

// shareRoom divides a card's room so that one long text does not push out the
// others: what comes before a change says nothing without what comes after it.
func shareRoom(room int, parts []approvalPart) []int {
	given := make([]int, len(parts))
	order := make([]int, len(parts))
	for i := range order {
		order[i] = i
	}
	size := func(i int) int { return utf8.RuneCountInString(parts[i].Text) }
	slices.SortStableFunc(order, func(a, b int) int { return size(a) - size(b) })
	for n, i := range order {
		given[i] = min(size(i), room/(len(order)-n))
		room -= given[i]
	}
	return given
}

func buildFeishuInsetPreviewBox(markdownContent string) map[string]any {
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

// presentApproval says what a request is for, without raw JSON fields like
// availableDecisions or outer shell wrappers.
func presentApproval(approval domain.Approval, nodeName, threadTitle string) presentedApproval {
	raw := protocol.MaskApproval(approval.Payload)
	nodeLabel := strings.TrimSpace(nodeName)
	if nodeLabel == "" && approval.NodeID != "" {
		nodeLabel = string(approval.NodeID)
	}
	cleanTitle := cleanFeishuThreadTitle(threadTitle)
	fallbackKind := feishuApprovalKindLabel(string(approval.Kind))

	trimmedRaw := strings.TrimSpace(raw)
	if strings.HasPrefix(trimmedRaw, "{") {
		var parsed map[string]any
		if err := json.Unmarshal([]byte(trimmedRaw), &parsed); err == nil && parsed != nil {
			hidden, _ := parsed["hidden"].(map[string]any)
			// 1. Codex / shell command approval shape.
			if feishuIsCommandApprovalObj(parsed) {
				command := feishuExtractCommandFromObj(parsed)
				p := presentedApproval{
					KindLabel:   say.T("命令执行"),
					Title:       say.T("请求执行命令"),
					Command:     command,
					Says:        labeled(say.T("执行器的说明："), feishuPickString(parsed, "reason")),
					Dir:         labeled(say.T("目录："), feishuPickString(parsed, "cwd")),
					NodeLabel:   nodeLabel,
					ThreadTitle: cleanTitle,
				}
				if command != "" {
					p.Title = say.T("请求执行终端命令")
					p.Parts = []approvalPart{{Text: command, Form: "bash", Hidden: cutFrom(hidden, "command")}}
				}
				p.Parts = append(p.Parts, codexWants(parsed).parts(0)...)
				return p
			}

			// Codex asks for nothing but more room.
			if _, ok := parsed["permissions"]; ok && feishuPickString(parsed, "tool") == "" {
				p := presentGrants(parsed, hidden)
				p.Says = labeled(say.T("执行器的说明："), feishuPickString(parsed, "reason"))
				p.Dir = labeled(say.T("目录："), feishuPickString(parsed, "cwd"))
				p.NodeLabel, p.ThreadTitle = nodeLabel, cleanTitle
				return p
			}

			// 2. A tool and everything it is to be given ({ tool, args }).
			if toolName := feishuPickString(parsed, "tool"); toolName != "" {
				args, _ := parsed["args"].(map[string]any)
				p := presentTool(toolName, args, hidden)
				if feishuPickString(args, "command") != "" {
					if dir := feishuPickString(parsed, "start_dir"); dir != "" {
						p.Dir = say.T("起始目录：%s（命令里或之前切换过目录的话，以实际为准）", dir)
					}
				}
				if root := feishuPickString(parsed, "grantRoot"); root != "" {
					p.Parts = append(p.Parts, approvalPart{Label: say.T("这条对话里都能写入"), Text: root, Form: "line"})
				}
				p.Says = cmp.Or(p.Says, labeled(say.T("执行器的说明："), feishuPickString(parsed, "reason")))
				p.NodeLabel, p.ThreadTitle = nodeLabel, cleanTitle
				return p
			}

			// 3. RSI proposal shape.
			rsiTitle := feishuPickString(parsed, "title")
			rsiRec := feishuPickString(parsed, "recommendation")
			if approval.Kind == "rsi_proposal" || (rsiTitle != "" && rsiRec != "") {
				if rsiTitle == "" {
					rsiTitle = say.T("待审批巡检提案")
				}
				return presentedApproval{
					KindLabel:   say.T("巡检提案"),
					Title:       rsiTitle,
					Parts:       textPart(rsiRec, cutFrom(hidden, "recommendation")),
					NodeLabel:   nodeLabel,
					ThreadTitle: cleanTitle,
				}
			}

			// 4. Generic structured payload (explicitly excludes raw keys like availableDecisions).
			genericTitle := ""
			for _, key := range []string{"summary", "title", "message"} {
				if v := feishuPickString(parsed, key); v != "" {
					genericTitle = v
					break
				}
			}
			if genericTitle == "" {
				genericTitle = fallbackKind
			}
			p := presentedApproval{
				KindLabel:   fallbackKind,
				Title:       feishuTruncatePlain(genericTitle, 120),
				Says:        labeled(say.T("执行器的说明："), feishuPickString(parsed, "reason")),
				Dir:         labeled(say.T("目录："), feishuPickString(parsed, "cwd")),
				NodeLabel:   nodeLabel,
				ThreadTitle: cleanTitle,
			}
			for _, key := range []string{"path", "target", "url"} {
				if v := feishuPickString(parsed, key); v != "" {
					p.Parts = []approvalPart{{Label: say.T("目标"), Text: v, Form: "line", Hidden: cutFrom(hidden, key)}}
					break
				}
			}
			p.Parts = append(p.Parts, codexWants(parsed).parts(0)...)
			if len(p.Parts) == 0 && p.Title == fallbackKind && p.Says == "" {
				p.Parts = textPart(say.T("请求里没有写明要做什么，Alex 读不出来。拿不准就拒绝。"), 0)
			}
			return p
		}
	}

	// Plain-text fallback.
	var lines []string
	for line := range strings.SplitSeq(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		if t := strings.TrimSpace(line); t != "" {
			lines = append(lines, t)
		}
	}
	title, rest := fallbackKind, lines
	if len(lines) > 0 {
		title = feishuTruncatePlain(lines[0], 120)
		if !strings.HasSuffix(title, "…") { // the title says all of the first line
			rest = lines[1:]
		}
	}
	return presentedApproval{
		KindLabel:   fallbackKind,
		Title:       title,
		Parts:       textPart(strings.Join(rest, "\n"), 0),
		NodeLabel:   nodeLabel,
		ThreadTitle: cleanTitle,
	}
}

// toolParts names what tools are commonly given, in the order to read it in.
var toolParts = []struct{ key, label, form string }{
	{"file_path", say.Later("文件"), "line"}, {"notebook_path", say.Later("文件"), "line"}, {"path", say.Later("路径"), "line"}, {"target", say.Later("目标"), "line"},
	{"url", say.Later("网址"), "line"}, {"query", say.Later("搜索"), "line"}, {"command", say.Later("命令"), "bash"},
	{"old_string", say.Later("改动前"), "code"}, {"new_string", say.Later("改动后"), "code"}, {"content", say.Later("写入内容"), "code"}, {"new_source", say.Later("新内容"), "code"}, {"diff", say.Later("改动"), "code"},
}

// presentTool puts a tool request into words. Whatever has no name of its own is
// listed as it is: the owner agrees to all of it, seen or not.
func presentTool(tool string, args, hidden map[string]any) presentedApproval {
	label := protocol.HumanizeTool(tool).DisplayName
	if label == tool {
		label = say.T("使用工具 %s", tool)
	}
	p := presentedApproval{KindLabel: say.T("工具权限"), Title: say.T("请求%s", label)}
	bash := strings.EqualFold(tool, "Bash")
	named := map[string]bool{}
	for _, part := range toolParts {
		text, ok := args[part.key].(string)
		if !ok || part.form == "line" && strings.TrimSpace(text) == "" {
			continue
		}
		named[part.key] = true
		text = cmp.Or(text, say.T("（空）"))
		if len(p.Parts) == 0 && part.form != "code" {
			brief := text
			if strings.HasSuffix(part.key, "_path") {
				brief = path.Base(text) // the whole path is on the next line
			}
			p.Title = say.T("%s：%s", p.Title, feishuTruncatePlain(brief, 96))
		}
		if bash && part.form == "bash" {
			part.label = "" // the title says so already
		}
		p.Parts = append(p.Parts, approvalPart{Label: say.T(part.label), Text: text, Form: part.form, Hidden: cutFrom(hidden, part.key)})
	}
	if bash {
		p.KindLabel, p.Title, p.Command = say.T("命令执行"), say.T("请求执行终端命令"), feishuPickString(args, "command")
	}
	for _, flag := range []struct{ key, label string }{{"dangerouslyDisableSandbox", say.T("绕开沙箱")}, {"run_in_background", say.T("后台运行")}} {
		on, isBool := args[flag.key].(bool)
		named[flag.key] = isBool
		if on {
			p.Flags = append(p.Flags, flag.label)
		}
	}
	// Of Claude's own tools, those with a command also take a remark on it.
	if command, ok := args["command"].(string); ok && command != "" && !strings.HasPrefix(tool, "mcp__") {
		p.Says = labeled(say.T("Claude 的说明："), feishuPickString(args, "description"))
		named["description"] = p.Says != ""
	}
	var rest []string
	left := 0
	for _, key := range slices.Sorted(maps.Keys(args)) {
		if named[key] {
			continue
		}
		text, plain := args[key].(string)
		if !plain {
			b, _ := json.Marshal(args[key])
			text = string(b)
		}
		rest, left = append(rest, key+": "+text), left+cutFrom(hidden, key)
	}
	if len(rest) > 0 {
		p.Parts = append(p.Parts, approvalPart{Label: say.T("其他参数"), Text: strings.Join(rest, "\n"), Form: "code", Hidden: left})
	}
	return p
}

func cutFrom(hidden map[string]any, key string) int {
	n, _ := hidden[key].(float64)
	return int(n)
}

func textPart(text string, hidden int) []approvalPart {
	if text == "" {
		return nil
	}
	return []approvalPart{{Text: text, Form: "text", Hidden: hidden}}
}

func labeled(label, text string) string {
	if text == "" {
		return ""
	}
	return label + text
}

func feishuApprovalKindLabel(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "tool_perm":
		return say.T("工具权限")
	case "plan_confirm":
		return say.T("方案确认")
	case "secret_access":
		return say.T("密钥访问")
	case "rsi_proposal":
		return say.T("巡检提案")
	default:
		return say.T("敏感操作")
	}
}

func feishuIsCommandApprovalObj(obj map[string]any) bool {
	if feishuPickString(obj, "kind") == "command" {
		return true
	}
	if _, ok := obj["command"].(string); ok {
		return true
	}
	if _, ok := obj["commandActions"].([]any); ok {
		return true
	}
	if _, ok := obj["proposedExecpolicyAmendment"].([]any); ok {
		return true
	}
	return false
}

func feishuExtractCommandFromObj(obj map[string]any) string {
	// Codex splits a command into what it recognizes. Only the whole says it all.
	if direct := feishuPickString(obj, "command"); direct != "" {
		return cleanFeishuShellCommand(direct)
	}
	if actions, ok := obj["commandActions"].([]any); ok {
		for _, act := range actions {
			if m, ok := act.(map[string]any); ok {
				if cmd := feishuPickString(m, "command"); cmd != "" {
					return cleanFeishuShellCommand(cmd)
				}
			}
		}
	}
	if amend, ok := obj["proposedExecpolicyAmendment"].([]any); ok && len(amend) > 0 {
		parts := make([]string, 0, len(amend))
		allStr := true
		for _, item := range amend {
			s, ok := item.(string)
			if !ok {
				allStr = false
				break
			}
			parts = append(parts, s)
		}
		if allStr {
			if joined := strings.TrimSpace(strings.Join(parts, " ")); joined != "" {
				return cleanFeishuShellCommand(joined)
			}
		}
	}
	return ""
}

// cleanFeishuShellCommand strips outer shell wrappers like `/bin/zsh -lc '...'`.
func cleanFeishuShellCommand(raw string) string {
	s := strings.TrimSpace(raw)
	m := feishuShellWrapperRe.FindStringSubmatch(s)
	if len(m) != 2 {
		return s
	}
	inner := strings.TrimSpace(m[1])
	if len(inner) >= 2 && ((inner[0] == '\'' && inner[len(inner)-1] == '\'') || (inner[0] == '"' && inner[len(inner)-1] == '"')) {
		return strings.TrimSpace(inner[1 : len(inner)-1])
	}
	return inner
}

func feishuPickString(obj map[string]any, key string) string {
	if obj == nil {
		return ""
	}
	v, ok := obj[key].(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(v)
}

func cleanFeishuThreadTitle(raw string) string {
	s := feishuDeltaMarkerRe.ReplaceAllString(raw, "")
	s = strings.ReplaceAll(s, "`", "")
	return strings.TrimSpace(s)
}

// --- Shared Card Metrics & Budget Helpers ---

// FeishuCardMetrics returns the serialized JSON byte size and total Schema 2.0 component tag count.
func FeishuCardMetrics(card map[string]any) (bytesLen, comps int) {
	raw, err := json.Marshal(card)
	if err == nil {
		bytesLen = len(raw)
	}
	comps = countFeishuCardComponents(card)
	return bytesLen, comps
}

func withinFeishuSafeCardLimits(card map[string]any) bool {
	b, c := FeishuCardMetrics(card)
	return b <= feishuSafeCardMaxBytes && c <= feishuSafeCardMaxComps
}

func countFeishuCardComponents(v any) int {
	switch node := v.(type) {
	case map[string]any:
		n := 0
		if tag, ok := node["tag"].(string); ok && tag != "" {
			n = 1
		}
		for _, child := range node {
			n += countFeishuCardComponents(child)
		}
		return n
	case []map[string]any:
		n := 0
		for _, child := range node {
			n += countFeishuCardComponents(child)
		}
		return n
	case []any:
		n := 0
		for _, child := range node {
			n += countFeishuCardComponents(child)
		}
		return n
	default:
		return 0
	}
}

func cloneFeishuTurnSnapshotForBudget(s FeishuTurnCardSnapshot) FeishuTurnCardSnapshot {
	cp := s
	if len(s.Tools) > 0 {
		cp.Tools = append([]FeishuToolStep(nil), s.Tools...)
	}
	if len(s.Thinking) > 0 {
		cp.Thinking = append([]string(nil), s.Thinking...)
	}
	return cp
}

func stripOldestFeishuTurnDetail(snap *FeishuTurnCardSnapshot) bool {
	for i := range snap.Tools {
		if snap.Tools[i].Input != "" || snap.Tools[i].Output != "" {
			snap.Tools[i].Input = ""
			snap.Tools[i].Output = ""
			return true
		}
	}
	if len(snap.Thinking) > 0 {
		snap.Thinking = snap.Thinking[1:]
		return true
	}
	return false
}

func feishuLoadingIconElement(imgKey string, withSize bool) map[string]any {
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

func feishuTurnStatePresentation(state FeishuTurnState) (title, tagColor, dotColor string) {
	switch state {
	case FeishuTurnStateRunning:
		return say.T("执行中"), "wathet", "trace_running"
	case FeishuTurnStateCompleted:
		return say.T("已完成"), "green", "trace_success"
	case FeishuTurnStateFailed:
		return say.T("执行失败"), "yellow", "trace_failure"
	case FeishuTurnStateCanceled:
		return say.T("已停止"), "grey", "grey"
	case FeishuTurnStateMerged:
		return say.T("并到后一句"), "grey", "grey"
	case FeishuTurnStateUnsent:
		return say.T("没有发出去"), "grey", "grey"
	default:
		return say.T("处理中"), "wathet", "trace_running"
	}
}

func feishuFriendlyHarnessName(raw string) string {
	trimmed := strings.TrimSpace(raw)
	switch strings.ToLower(trimmed) {
	case "cc", "claude", "claude-code", "claudecode":
		return "Claude Code"
	case "codex":
		return "Codex"
	case "agy", "antigravity":
		return "Antigravity"
	case "pi":
		return "Pi"
	case "fake":
		return "Fake"
	default:
		return feishuTruncatePlain(trimmed, 24)
	}
}

func feishuToolStandardIcon(category, rawTool string) string {
	switch strings.ToLower(strings.TrimSpace(category)) {
	case "command":
		return "command_outlined"
	case "file":
		low := strings.ToLower(rawTool)
		if strings.Contains(low, "edit") || strings.Contains(low, "write") || strings.Contains(low, "change") || strings.Contains(low, "patch") {
			return "edit_outlined"
		}
		return "file-link-text_outlined"
	case "search":
		return "search_outlined"
	case "knowledge":
		return "doc-checklist_outlined"
	case "history":
		return "search_outlined"
	case "comms":
		return "web-card_outlined"
	case "security":
		return "setting_outlined"
	case "thinking":
		return "mindnote_outlined"
	case "mission":
		return "data-sheet_outlined"
	}
	n := strings.ToLower(strings.TrimSpace(rawTool))
	switch {
	case strings.Contains(n, "bash") || strings.Contains(n, "command") || strings.Contains(n, "exec") || strings.Contains(n, "shell"):
		return "command_outlined"
	case strings.Contains(n, "read") || strings.Contains(n, "view"):
		return "file-link-text_outlined"
	case strings.Contains(n, "edit") || strings.Contains(n, "write") || strings.Contains(n, "patch"):
		return "edit_outlined"
	case strings.Contains(n, "search") || strings.Contains(n, "grep") || strings.Contains(n, "glob"):
		return "search_outlined"
	case strings.Contains(n, "web") || strings.Contains(n, "fetch") || strings.Contains(n, "http"):
		return "web-card_outlined"
	case strings.Contains(n, "git") || strings.Contains(n, "diff"):
		return "code_outlined"
	default:
		return "setting_outlined"
	}
}

func feishuNormalizeTagColor(color string) string {
	if color == "" || color == "grey" {
		return "neutral"
	}
	return color
}

func feishuFormatFontLines(textVal, color string) string {
	return feishuFormatFontLinesWithPrefix(textVal, color, "")
}

func feishuFormatFontLinesWithPrefix(textVal, color, prefix string) string {
	lines := strings.Split(textVal, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		escaped := feishuEscapeInlineMD(trimmed)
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

func feishuSanitizeCodeBlockText(s string, maxRunes int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) > maxRunes {
		s = string(r[:maxRunes]) + "…"
	}
	return strings.ReplaceAll(s, "```", "``\\`")
}

func feishuSanitizeInlineCode(s string) string {
	return strings.ReplaceAll(s, "`", "'")
}

func feishuFormatElapsed(d time.Duration) string {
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

func feishuFormatTokens(n int64) string {
	if n >= 1000 {
		return fmt.Sprintf("%.1fk", float64(n)/1000.0)
	}
	return fmt.Sprintf("%d", n)
}

func feishuShortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func feishuTruncatePlain(s string, maxRunes int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…"
}

// feishuEscapeInlineMD keeps plain text plain. A picture in it would do more
// than look odd: Feishu refuses the whole card unless it hosts the picture.
func feishuEscapeInlineMD(s string) string {
	replacer := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "![", "&#33;&#91;")
	return replacer.Replace(s)
}

func feishuFallbackTitle(s, def string) string {
	if strings.TrimSpace(s) != "" {
		return s
	}
	return def
}
