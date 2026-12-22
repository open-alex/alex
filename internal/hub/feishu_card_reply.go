package hub

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

// FeishuReplyCardInput configures Schema 2.0 static reply card rendering, AppLink wrapping,
// and fail-closed audience isolation for non-p2p or restricted visibility chats.
type FeishuReplyCardInput struct {
	Title        string
	Markdown     string
	StatusTag    string
	State        FeishuTurnState
	ErrorMessage string
	ThreadID     string
	AllowRetry   bool
	WebURL       string
	ChatType     string // "p2p" | "group" | "topic"
	Visibility   string // "" | "owner_dm" | "shared_group" | "external_safe"
	Buttons      []map[string]any
}

type feishuReplyCardContext struct {
	in          FeishuReplyCardInput
	linkOpts    FeishuCardLinkOptions
	restricted  bool
	isFailed    bool
	title       string
	statusTag   string
	footerURL   string
	errorNotice string
	allowRetry  bool
}

// BuildFeishuReplyCards compiles a reply into 1..3 borderless Feishu Card Schema 2.0 payloads
// sharing TurnCard's visual container, enforcing the 4-table budget, scrubbing internal links
// in non-p2p/restricted chats, and splitting along Markdown AST boundaries with (1/N) pagination.
func BuildFeishuReplyCards(in FeishuReplyCardInput, linkOpts FeishuCardLinkOptions) []map[string]any {
	rc := prepareFeishuReplyCardContext(in, linkOpts)
	rawMD := normalizeFeishuMarkdownNewlines(in.Markdown)
	if rc.restricted {
		rawMD = scrubFeishuInternalLinks(rawMD, linkOpts.WebBaseURL)
	}
	plan := planFeishuMarkdownSections(rawMD, rc.title != "")
	singleRC := rc
	if singleRC.title == "" && plan.ExtractedTitle != "" {
		singleRC.title = plan.ExtractedTitle
	}
	sections := plan.Sections
	if len(sections) == 0 {
		sections = []feishuPlannedSection{{
			Kind:        feishuSectionKindLead,
			Content:     defaultFeishuReplyBody(singleRC),
			Collapsible: false,
		}}
	}

	single := assembleFeishuReplyCard(singleRC, sections, 1, 1, false)
	if withinFeishuReplyCardLimits(single) {
		return []map[string]any{single}
	}

	return buildFeishuASTMultiCards(rc, rawMD)
}

func buildFeishuASTMultiCards(rc feishuReplyCardContext, rawMD string) []map[string]any {
	plan := planFeishuMarkdownSections(rawMD, rc.title != "")
	if rc.title == "" && plan.ExtractedTitle != "" {
		rc.title = plan.ExtractedTitle
	}
	sections := plan.Sections
	if len(sections) == 0 {
		sections = []feishuPlannedSection{{
			Kind:        feishuSectionKindLead,
			Content:     defaultFeishuReplyBody(rc),
			Collapsible: false,
		}}
	}

	expanded := make([]feishuPlannedSection, 0, len(sections))
	for _, sec := range sections {
		probe := assembleFeishuReplyCard(rc, []feishuPlannedSection{sec}, 1, feishuReplyCardMaxSplits, true)
		if withinFeishuReplyCardLimits(probe) {
			expanded = append(expanded, sec)
			continue
		}
		subParts, _ := splitFeishuOversizedSectionAST(sec, splitFeishuSectionTargetBytes, true)
		expanded = append(expanded, subParts...)
	}

	pages, truncated := packFeishuSectionsIntoCardsAST(rc, expanded)
	totalPages := len(pages)
	cards := make([]map[string]any, 0, totalPages)
	for i, pageSections := range pages {
		isLast := i == totalPages-1
		card := assembleFeishuReplyCard(rc, pageSections, i+1, totalPages, isLast && truncated)
		if !withinFeishuReplyCardLimits(card) {
			card = shrinkFeishuCardToFitLimits(rc, pageSections, i+1, totalPages)
		}
		cards = append(cards, card)
	}
	return cards
}

func isFeishuStandaloneHeadingSection(sec feishuPlannedSection) bool {
	if sec.Collapsible || sec.Kind != feishuSectionKindLead {
		return false
	}
	trimmed := strings.TrimSpace(sec.Content)
	if trimmed == "" || strings.Contains(trimmed, "\n") {
		return false
	}
	_, ok := parseFeishuAnyATXHeadingLevel(trimmed)
	return ok
}

func prepareFeishuReplyCardContext(in FeishuReplyCardInput, linkOpts FeishuCardLinkOptions) feishuReplyCardContext {
	restricted := isFeishuRestrictedReplyAudience(in)
	isFailed := in.State == FeishuTurnStateFailed
	title := strings.TrimSpace(in.Title)
	statusTag := strings.TrimSpace(in.StatusTag)

	if title != "" && statusTag != "" {
		suffix := " · " + statusTag
		if before, ok := strings.CutSuffix(title, suffix); ok {
			title = strings.TrimSpace(before)
		}
	}
	if restricted {
		title = scrubFeishuInternalLinks(title, linkOpts.WebBaseURL)
		statusTag = ""
	}
	if title != "" {
		title = feishuTruncatePlain(stripFeishuInlineMarkdown(title), maxFeishuReplyTitleRunes)
	}

	var footerURL string
	if !restricted && strings.TrimSpace(in.WebURL) != "" {
		footerURL = wrapFeishuAppLink(in.WebURL, linkOpts.WebBaseURL, linkOpts.Brand, linkOpts.LinkOpenMode)
	}

	errorNotice := ""
	if !restricted && isFailed {
		rawErr := strings.TrimSpace(in.ErrorMessage)
		if rawErr != "" && !strings.Contains(in.Markdown, rawErr) {
			errorNotice = feishuTruncatePlain(rawErr, 320)
		}
	}

	allowRetry := !restricted && isFailed && in.AllowRetry && strings.TrimSpace(in.ThreadID) != ""

	return feishuReplyCardContext{
		in:          in,
		linkOpts:    linkOpts,
		restricted:  restricted,
		isFailed:    isFailed,
		title:       title,
		statusTag:   statusTag,
		footerURL:   footerURL,
		errorNotice: errorNotice,
		allowRetry:  allowRetry,
	}
}

func isFeishuRestrictedReplyAudience(in FeishuReplyCardInput) bool {
	switch strings.ToLower(strings.TrimSpace(in.Visibility)) {
	case "", "owner_dm":
	default:
		return true
	}
	return !strings.EqualFold(strings.TrimSpace(in.ChatType), "p2p")
}

func defaultFeishuReplyBody(rc feishuReplyCardContext) string {
	if rc.isFailed {
		if rc.restricted {
			return "当前服务响应异常中断，请稍后重试或联系负责人确认。"
		}
		if errMsg := strings.TrimSpace(rc.in.ErrorMessage); errMsg != "" {
			return feishuTruncatePlain(errMsg, 320)
		}
		return "执行失败，请稍后重试。"
	}
	if rc.in.State == FeishuTurnStateCanceled {
		return "已停止。"
	}
	return "已完成。"
}

func packFeishuSectionsIntoCardsAST(rc feishuReplyCardContext, sections []feishuPlannedSection) (pages [][]feishuPlannedSection, truncated bool) {
	cursor := 0
	for pageIdx := 0; pageIdx < feishuReplyCardMaxSplits && cursor < len(sections); pageIdx++ {
		var cur []feishuPlannedSection
		for cursor < len(sections) {
			candidate := append(append([]feishuPlannedSection(nil), cur...), sections[cursor])
			probe := assembleFeishuReplyCard(rc, candidate, pageIdx+1, feishuReplyCardMaxSplits, pageIdx == feishuReplyCardMaxSplits-1)
			if withinFeishuReplyCardLimits(probe) {
				cur = candidate
				cursor++
				continue
			}
			if len(cur) == 0 {
				if len(sections[cursor].Content) > 3072 {
					targetBytes := max(2048, len(sections[cursor].Content)*2/3)
					subChunks, _ := splitFeishuOversizedSectionAST(sections[cursor], targetBytes, true)
					if len(subChunks) > 1 {
						rest := append([]feishuPlannedSection(nil), subChunks...)
						rest = append(rest, sections[cursor+1:]...)
						sections = append(sections[:cursor], rest...)
						continue
					}
				}
				cur = candidate
				cursor++
			}
			break
		}
		if cursor < len(sections) && len(cur) > 1 && isFeishuStandaloneHeadingSection(cur[len(cur)-1]) {
			cur = cur[:len(cur)-1]
			cursor--
		}
		if len(cur) > 0 {
			pages = append(pages, cur)
		}
	}
	if cursor < len(sections) {
		truncated = true
	}
	if len(pages) == 0 {
		pages = [][]feishuPlannedSection{{{Kind: feishuSectionKindLead, Content: defaultFeishuReplyBody(rc)}}}
	}
	return pages, truncated
}

func shrinkFeishuCardToFitLimits(rc feishuReplyCardContext, pageSections []feishuPlannedSection, pageNum, pageTotal int) map[string]any {
	working := append([]feishuPlannedSection(nil), pageSections...)
	for len(working) > 1 {
		card := assembleFeishuReplyCard(rc, working, pageNum, pageTotal, true)
		if withinFeishuReplyCardLimits(card) {
			return card
		}
		working = working[:len(working)-1]
	}
	if len(working) == 1 {
		limit := max(400, utf8.RuneCountInString(working[0].Content)*2/3)
		for limit >= 200 {
			cp := working[0]
			cp.Content, _ = truncateFeishuMarkdown(cp.Content, limit, "…")
			card := assembleFeishuReplyCard(rc, []feishuPlannedSection{cp}, pageNum, pageTotal, true)
			if withinFeishuReplyCardLimits(card) {
				return card
			}
			limit = limit * 2 / 3
		}
	}
	fallback := []feishuPlannedSection{{Kind: feishuSectionKindLead, Content: feishuTruncatePlain(defaultFeishuReplyBody(rc), 200)}}
	card := assembleFeishuReplyCard(rc, fallback, pageNum, pageTotal, true)
	if withinFeishuReplyCardLimits(card) {
		return card
	}
	rc.footerURL = ""
	rc.errorNotice = ""
	rc.allowRetry = false
	return assembleFeishuReplyCard(rc, fallback, pageNum, pageTotal, true)
}

func assembleFeishuReplyCard(rc feishuReplyCardContext, sections []feishuPlannedSection, pageNum, pageTotal int, truncated bool) map[string]any {
	isFirst := pageNum == 1
	isLast := pageNum == pageTotal
	elements := make([]map[string]any, 0, len(sections)+4)

	if hdr := buildFeishuReplyHeaderElement(rc, pageNum, pageTotal); hdr != nil {
		elements = append(elements, hdr)
	}

	secRes := buildFeishuSectionElements(feishuSectionPlan{Sections: sections}, feishuSectionBuildOptions{
		WebBaseURL:         rc.linkOpts.WebBaseURL,
		Brand:              rc.linkOpts.Brand,
		LinkOpenMode:       rc.linkOpts.LinkOpenMode,
		StripInternalLinks: rc.restricted,
		RemainingTables:    feishuMaxNativeTables,
		EnforceTableBudget: true,
	})
	for idx, el := range secRes.Elements {
		if idx == 0 && len(elements) > 0 {
			el["margin"] = "6px 0px 0px 0px"
		}
		elements = append(elements, el)
	}

	if truncated {
		notice := "<font color='grey'>…（内容过长，已节选展示核心部分）</font>"
		if !rc.restricted {
			if rc.footerURL != "" {
				notice = fmt.Sprintf("<font color='grey'>…（内容超过飞书卡片容量上限，已拆分为 %d 张卡片展示前段，完整内容请点击下方查看详情）</font>", pageTotal)
			} else {
				notice = fmt.Sprintf("<font color='grey'>…（内容超过飞书卡片容量上限，已拆分为 %d 张卡片展示前段）</font>", pageTotal)
			}
		}
		elements = append(elements, map[string]any{
			"tag":       "markdown",
			"content":   notice,
			"text_size": "x-small",
			"margin":    "6px 0px 0px 0px",
		})
	}

	if isLast && !rc.restricted && rc.errorNotice != "" {
		elements = append(elements, map[string]any{
			"tag":       "markdown",
			"content":   fmt.Sprintf("<text_tag color='yellow'>错误</text_tag>　%s", feishuEscapeInlineMD(rc.errorNotice)),
			"text_size": "x-small",
			"margin":    "6px 0px 0px 0px",
		})
	}

	if isLast && !rc.restricted {
		elements = append(elements, rc.in.Buttons...)
	}

	if isLast && !rc.restricted && rc.footerURL != "" {
		elements = append(elements, map[string]any{
			"tag":        "markdown",
			"element_id": "reply_footer",
			"content":    fmt.Sprintf("<font color='grey'>[查看详情](%s)</font>", rc.footerURL),
			"text_align": "right",
			"text_size":  "x-small",
			"margin":     "6px 0px 0px 0px",
		})
	}

	summary := buildFeishuReplyCardSummary(rc, sections, pageNum, pageTotal, isFirst)
	return map[string]any{
		"schema": "2.0",
		"config": map[string]any{
			"update_multi": true,
			"width_mode":   "default",
			"summary": map[string]any{
				"content": summary,
			},
		},
		"body": map[string]any{
			"direction":        "vertical",
			"vertical_spacing": feishuCompactBodySpacing,
			"padding":          feishuTraceBodyPadding,
			"elements":         elements,
		},
	}
}

func buildFeishuReplyHeaderElement(rc feishuReplyCardContext, pageNum, pageTotal int) map[string]any {
	isFirst := pageNum == 1
	pageSuffix := ""
	if pageTotal > 1 {
		pageSuffix = fmt.Sprintf("<font color='grey'>(%d/%d)</font>", pageNum, pageTotal)
	}

	if rc.isFailed && isFirst {
		tagText := "执行失败"
		if rc.restricted {
			tagText = "暂未完成"
		}
		headerParts := []string{fmt.Sprintf("<text_tag color='yellow'>%s</text_tag>", tagText)}
		if rc.title != "" {
			headerParts = append(headerParts, fmt.Sprintf("**%s**", feishuEscapeInlineMD(feishuTruncatePlain(rc.title, 64))))
		}
		if pageSuffix != "" {
			headerParts = append(headerParts, pageSuffix)
		}
		headerMD := map[string]any{
			"tag":       "markdown",
			"content":   strings.Join(headerParts, "  "),
			"text_size": "normal_v2",
			"margin":    "0px",
		}
		if rc.allowRetry {
			retryBtn := map[string]any{
				"tag":        "button",
				"element_id": "reply_retry",
				"text":       map[string]any{"tag": "plain_text", "content": "重试"},
				"type":       "primary",
				"size":       "small",
				"margin":     "0px",
				"behaviors": []map[string]any{{
					"type": "callback",
					"value": map[string]any{
						"action":    "retry",
						"thread_id": rc.in.ThreadID,
					},
				}},
			}
			return map[string]any{
				"tag":                "column_set",
				"element_id":         "reply_action_row",
				"flex_mode":          "none",
				"horizontal_spacing": "8px",
				"vertical_align":     "center",
				"margin":             "0px",
				"columns": []map[string]any{
					{
						"tag":            "column",
						"width":          "weighted",
						"weight":         1,
						"vertical_align": "center",
						"elements":       []map[string]any{headerMD},
					},
					{
						"tag":            "column",
						"width":          "auto",
						"vertical_align": "center",
						"elements":       []map[string]any{retryBtn},
					},
				},
			}
		}
		return headerMD
	}

	if rc.title == "" && (rc.statusTag == "" || !isFirst) && pageTotal <= 1 {
		return nil
	}

	parts := make([]string, 0, 3)
	if rc.title != "" {
		parts = append(parts, fmt.Sprintf("**%s**", feishuEscapeInlineMD(feishuTruncatePlain(rc.title, 72))))
	}
	if isFirst && rc.statusTag != "" {
		parts = append(parts, fmt.Sprintf("<text_tag color='%s'>%s</text_tag>", feishuReplyStatusTagColor(rc.statusTag), feishuEscapeInlineMD(feishuTruncatePlain(rc.statusTag, 20))))
	}
	if pageSuffix != "" {
		parts = append(parts, pageSuffix)
	}
	textSize := "normal_v2"
	if rc.title == "" && rc.statusTag == "" {
		textSize = "x-small"
	}
	return map[string]any{
		"tag":       "markdown",
		"content":   strings.Join(parts, "  "),
		"text_size": textSize,
		"margin":    "0px",
	}
}

func feishuReplyStatusTagColor(label string) string {
	switch strings.TrimSpace(label) {
	case "已完成":
		return "green"
	case "待确认", "待决策":
		return "wathet"
	case "执行失败", "暂未完成":
		return "yellow"
	default:
		return "neutral"
	}
}

func buildFeishuReplyCardSummary(rc feishuReplyCardContext, sections []feishuPlannedSection, pageNum, pageTotal int, isFirst bool) string {
	prefix := ""
	if rc.title != "" {
		prefix = rc.title
	} else if rc.isFailed && isFirst {
		if rc.restricted {
			prefix = "暂未完成"
		} else {
			prefix = "执行失败"
		}
	}
	snippet := ""
	if len(sections) > 0 {
		snippet = feishuTruncatePlain(stripFeishuInlineMarkdown(strings.ReplaceAll(sections[0].Content, "\n", " ")), 76)
	}
	var base string
	switch {
	case prefix != "" && snippet != "":
		base = prefix + "：" + snippet
	case prefix != "":
		base = prefix
	case snippet != "":
		base = snippet
	default:
		base = "Alex 回复"
	}
	if pageTotal > 1 {
		return feishuTruncatePlain(fmt.Sprintf("(%d/%d) %s", pageNum, pageTotal, base), 96)
	}
	return feishuTruncatePlain(base, 96)
}

// BuildFeishuTestCard builds a clean Schema 2.0 connectivity test card verifying bot readiness,
// streaming process cards, interactive approvals, and an optional AppLink back to the Web UI.
func BuildFeishuTestCard(botName, webURL, brand string) map[string]any {
	displayBot := feishuFallbackTitle(feishuTruncatePlain(strings.TrimSpace(botName), 40), "Alex")
	elements := []map[string]any{
		{
			"tag":       "markdown",
			"content":   fmt.Sprintf("**%s**  <text_tag color='green'>已连接</text_tag>", feishuEscapeInlineMD(displayBot)),
			"text_size": "normal_v2",
			"margin":    "0px",
		},
		{
			"tag":       "markdown",
			"content":   "流式过程卡片与交互审批已就绪。现在可以直接发送消息开始协作。",
			"text_size": "normal_v2",
			"margin":    "6px 0px 0px 0px",
		},
	}

	var wrappedURL string
	if trimmed := strings.TrimSpace(webURL); trimmed != "" {
		wrappedURL = wrapFeishuAppLink(trimmed, trimmed, brand, feishuLinkOpenSidebarSemi)
	}
	elements = append(elements, buildFeishuCompactFooter("Schema 2.0 测试卡片", wrappedURL))

	return map[string]any{
		"schema": "2.0",
		"config": map[string]any{
			"update_multi": true,
			"width_mode":   "default",
			"summary": map[string]any{
				"content": displayBot + " · 连接测试成功",
			},
		},
		"body": map[string]any{
			"direction":        "vertical",
			"vertical_spacing": feishuCompactBodySpacing,
			"padding":          feishuTraceBodyPadding,
			"elements":         elements,
		},
	}
}

// --- Stage 3 Transport Helpers ---

// FeishuCardJSON marshals a Schema 2.0 card payload using standard encoding/json.
func FeishuCardJSON(card map[string]any) (string, error) {
	raw, err := json.Marshal(card)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// FeishuTurnSnapshotStructSig returns a deterministic hash of the non-streaming structural fields
// of a turn snapshot so CardKit can skip full-card rebuilds during pure text streaming deltas.
func FeishuTurnSnapshotStructSig(snap FeishuTurnCardSnapshot) string {
	var b strings.Builder
	fmt.Fprintf(&b, "s=%s|h=%s|m=%s|t=%s|n=%s|th=%s|ss=%s|err=%s|r=%t|tk=%d|ti=%d|to=%d|c=%.4f|",
		snap.State,
		snap.Harness,
		snap.Model,
		snap.Title,
		snap.NodeName,
		snap.ThreadID,
		snap.SessionID,
		snap.ErrorMessage,
		snap.Restricted,
		len(snap.Thinking),
		snap.TokensIn,
		snap.TokensOut,
		snap.CostUSD,
	)
	for _, tool := range snap.Tools {
		fmt.Fprintf(&b, "%s:%s:%s:%s:%d:%d|",
			tool.ID,
			tool.RawTool,
			tool.DisplayName,
			tool.Status,
			len(tool.Input),
			len(tool.Output),
		)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:8])
}
