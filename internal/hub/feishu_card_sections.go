package hub

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	gast "github.com/yuin/goldmark/ast"
	extast "github.com/yuin/goldmark/extension/ast"

	"github.com/open-alex/alex/internal/say"
)

const (
	feishuSafeCardMaxBytes           = 24 * 1024 // safely below Feishu's 30 KiB hard card limit
	feishuSafeCardMaxComps           = 180       // safely below Feishu's 200-component hard limit
	feishuReplyCardMaxSplits         = 3         // up to 3 consecutive cards per reply
	replyFlatThresholdRunes          = 1400      // short/medium replies stay flat without collapsible shells
	replyLeadShortRunes              = 240
	replyAutoExpandFirstBudget       = 600
	replyOversizedSectionRunes       = 4500
	appendixCodeMinLines             = 25
	appendixCodeMinRunes             = 1200
	appendixTableMinDataRows         = 12
	maxFeishuReplyTitleRunes         = 120
	maxFeishuSectionHeaderTitleRunes = 72
	splitFeishuSectionTargetBytes    = 14 * 1024
)

type feishuSectionKind string

const (
	feishuSectionKindLead       feishuSectionKind = "lead"
	feishuSectionKindSubsection feishuSectionKind = "subsection"
	feishuSectionKindAppendix   feishuSectionKind = "appendix"
)

type feishuPlannedSection struct {
	Kind        feishuSectionKind
	Level       int
	Title       string
	Content     string
	Collapsible bool
	Expanded    bool
	Hint        string
}

type feishuSectionPlan struct {
	ExtractedTitle string
	Sections       []feishuPlannedSection
	HasCollapsible bool
	TotalRunes     int
}

type feishuSectionBuildOptions struct {
	WebBaseURL         string
	Brand              string
	LinkOpenMode       string
	StripInternalLinks bool
	RemainingTables    int
	EnforceTableBudget bool
	Pictures           map[string]string
}

type feishuSectionElementsResult struct {
	Elements       []map[string]any
	NativeTables   int
	DegradedTables int
}

func planFeishuMarkdownSections(md string, hasExplicitTitle bool) feishuSectionPlan {
	body := normalizeFeishuMarkdownNewlines(md)
	if body == "" {
		return feishuSectionPlan{}
	}

	var extractedTitle string
	if !hasExplicitTitle {
		if title, rest, ok := extractFeishuLeadingHeadingFenceAware(body); ok {
			extractedTitle = feishuTruncatePlain(stripFeishuInlineMarkdown(title), maxFeishuReplyTitleRunes)
			body = rest
		}
	}

	totalRunes := utf8.RuneCountInString(body)
	lead, subsections := parseFeishuStructuredSubsections(body)

	if len(subsections) > 1 && totalRunes > replyFlatThresholdRunes {
		sections := make([]feishuPlannedSection, 0, len(subsections)+2)
		if lead != "" {
			sections = append(sections, extractFeishuInlineAppendices(lead)...)
		}
		leadRunes := utf8.RuneCountInString(lead)
		firstPanel := true
		for _, sub := range subsections {
			if sub.Content == "" {
				sections = append(sections, feishuPlannedSection{
					Kind:    feishuSectionKindLead,
					Content: strings.Repeat("#", sub.Level) + " " + sub.Title,
				})
				continue
			}
			subRunes := utf8.RuneCountInString(sub.Content)
			sub.Collapsible = true
			sub.Expanded = firstPanel && (leadRunes == 0 || (leadRunes <= replyLeadShortRunes && subRunes <= replyAutoExpandFirstBudget))
			sub.Hint = buildFeishuSectionHint(sub.Content)
			sections = append(sections, sub)
			firstPanel = false
		}
		return finalizeFeishuSectionPlan(extractedTitle, sections, totalRunes)
	}

	appendixSections := extractFeishuInlineAppendices(body)
	if feishuHasAnyCollapsible(appendixSections) {
		return finalizeFeishuSectionPlan(extractedTitle, appendixSections, totalRunes)
	}

	return feishuSectionPlan{
		ExtractedTitle: extractedTitle,
		Sections: []feishuPlannedSection{{
			Kind:        feishuSectionKindLead,
			Content:     body,
			Collapsible: false,
		}},
		HasCollapsible: false,
		TotalRunes:     totalRunes,
	}
}

func buildFeishuSectionElements(plan feishuSectionPlan, opts feishuSectionBuildOptions) feishuSectionElementsResult {
	if len(plan.Sections) == 0 {
		return feishuSectionElementsResult{}
	}

	remainingTables := opts.RemainingTables
	switch {
	case remainingTables < 0:
		remainingTables = 0
	case remainingTables == 0 && !opts.EnforceTableBudget:
		remainingTables = feishuMaxNativeTables
	}

	elements := make([]map[string]any, 0, len(plan.Sections))
	totalNative := 0
	totalDegraded := 0
	panelIdx := 0

	for _, sec := range plan.Sections {
		content := strings.TrimSpace(sec.Content)
		if content == "" {
			continue
		}
		adapted := adaptFeishuMarkdown(content, feishuCardMDOptions{
			RemainingTables:    remainingTables,
			EnforceTableBudget: true,
			StripInternalLinks: opts.StripInternalLinks,
			WebBaseURL:         opts.WebBaseURL,
			Pictures:           opts.Pictures,
			WrapLink: func(raw string) string {
				if opts.StripInternalLinks {
					return raw
				}
				return wrapFeishuAppLink(raw, opts.WebBaseURL, opts.Brand, opts.LinkOpenMode)
			},
		})
		remainingTables = max(0, remainingTables-adapted.NativeTables)
		totalNative += adapted.NativeTables
		totalDegraded += adapted.DegradedTables

		if strings.TrimSpace(adapted.Content) == "" {
			continue
		}
		margin := "6px 0px 0px 0px"
		if len(elements) == 0 {
			margin = "0px"
		}
		if sec.Collapsible {
			elements = append(elements, buildFeishuSectionCollapsiblePanel(sec, adapted.Content, panelIdx, margin))
			panelIdx++
			continue
		}
		elements = append(elements, map[string]any{
			"tag":        "markdown",
			"content":    adapted.Content,
			"text_align": "left",
			"text_size":  "normal_v2",
			"margin":     margin,
		})
	}

	return feishuSectionElementsResult{
		Elements:       elements,
		NativeTables:   totalNative,
		DegradedTables: totalDegraded,
	}
}

func buildFeishuSectionCollapsiblePanel(sec feishuPlannedSection, adaptedBody string, idx int, margin string) map[string]any {
	titleText := feishuEscapeInlineMD(feishuTruncatePlain(feishuFallbackTitle(sec.Title, say.T("展开详情")), maxFeishuSectionHeaderTitleRunes))
	headerMD := fmt.Sprintf("**%s**", titleText)
	if hint := strings.TrimSpace(sec.Hint); hint != "" {
		headerMD += fmt.Sprintf("　<font color='grey'>%s</font>", feishuEscapeInlineMD(hint))
	}
	return map[string]any{
		"tag":              "collapsible_panel",
		"element_id":       fmt.Sprintf("sec_p_%d", idx),
		"expanded":         sec.Expanded,
		"direction":        "vertical",
		"vertical_spacing": "4px",
		"padding":          "4px 0px 2px 0px",
		"margin":           margin,
		"header": map[string]any{
			"title": map[string]any{
				"tag":       "markdown",
				"content":   headerMD,
				"text_size": "small",
			},
			"vertical_align":      "center",
			"icon":                map[string]any{"tag": "standard_icon", "token": "down-small-ccm_outlined", "color": "grey", "size": "14px 14px"},
			"icon_position":       "right",
			"icon_expanded_angle": -180,
		},
		"elements": []map[string]any{{
			"tag":        "markdown",
			"content":    adaptedBody,
			"text_align": "left",
			"text_size":  "normal_v2",
			"margin":     "0px",
		}},
	}
}

func finalizeFeishuSectionPlan(extractedTitle string, sections []feishuPlannedSection, totalRunes int) feishuSectionPlan {
	cleaned := make([]feishuPlannedSection, 0, len(sections))
	hasCol := false
	for _, s := range sections {
		if strings.TrimSpace(s.Content) == "" {
			continue
		}
		if s.Collapsible {
			hasCol = true
		}
		cleaned = append(cleaned, s)
	}
	return feishuSectionPlan{
		ExtractedTitle: extractedTitle,
		Sections:       cleaned,
		HasCollapsible: hasCol,
		TotalRunes:     totalRunes,
	}
}

func feishuHasAnyCollapsible(sections []feishuPlannedSection) bool {
	for _, s := range sections {
		if s.Collapsible {
			return true
		}
	}
	return false
}

func extractFeishuLeadingHeadingFenceAware(md string) (title, rest string, ok bool) {
	lines := strings.Split(md, "\n")
	if len(lines) < 2 {
		return "", md, false
	}
	first := strings.TrimSpace(lines[0])
	if !strings.HasPrefix(first, "# ") || strings.HasPrefix(first, "##") {
		return "", md, false
	}
	candidate := strings.TrimSpace(strings.TrimPrefix(first, "# "))
	remaining := strings.TrimSpace(strings.Join(lines[1:], "\n"))
	if candidate == "" || remaining == "" {
		return "", md, false
	}
	return candidate, remaining, true
}

func parseFeishuHeadingLine(line string) (level int, title string, ok bool) {
	trimmed := strings.TrimLeft(line, " ")
	if len(line)-len(trimmed) > 3 {
		return 0, "", false
	}
	switch {
	case strings.HasPrefix(trimmed, "## "):
		t := strings.TrimSpace(strings.TrimRight(strings.TrimPrefix(trimmed, "## "), "# "))
		if t != "" {
			return 2, stripFeishuInlineMarkdown(t), true
		}
	case strings.HasPrefix(trimmed, "### "):
		t := strings.TrimSpace(strings.TrimRight(strings.TrimPrefix(trimmed, "### "), "# "))
		if t != "" {
			return 3, stripFeishuInlineMarkdown(t), true
		}
	}
	return 0, "", false
}

func parseFeishuStructuredSubsections(md string) (lead string, subsections []feishuPlannedSection) {
	lines := strings.Split(md, "\n")
	hasH2 := false
	hasH3 := false

	var (
		fenceChar byte
		fenceLen  int
	)
	for _, line := range lines {
		nextChar, nextLen, isFence := scanMarkdownFenceLine(line, fenceChar, fenceLen)
		if isFence {
			fenceChar, fenceLen = nextChar, nextLen
			continue
		}
		if fenceChar != 0 {
			continue
		}
		if lvl, _, ok := parseFeishuHeadingLine(line); ok {
			switch lvl {
			case 2:
				hasH2 = true
			case 3:
				hasH3 = true
			}
		}
	}

	splitLevel := 0
	if hasH2 {
		splitLevel = 2
	} else if hasH3 {
		splitLevel = 3
	}
	if splitLevel == 0 {
		return md, nil
	}

	lead, rawSubs := splitFeishuByHeadingLevel(lines, splitLevel)
	if splitLevel == 2 {
		expandedSubs := make([]feishuPlannedSection, 0, len(rawSubs))
		for _, sub := range rawSubs {
			if utf8.RuneCountInString(sub.Content) > replyOversizedSectionRunes {
				subLead, h3Subs := splitFeishuByHeadingLevel(strings.Split(sub.Content, "\n"), 3)
				if len(h3Subs) > 0 {
					if strings.TrimSpace(subLead) != "" {
						expandedSubs = append(expandedSubs, feishuPlannedSection{
							Kind:    feishuSectionKindSubsection,
							Level:   2,
							Title:   sub.Title,
							Content: subLead,
						})
					}
					for _, h3 := range h3Subs {
						h3.Title = sub.Title + " · " + h3.Title
						expandedSubs = append(expandedSubs, h3)
					}
					continue
				}
			}
			expandedSubs = append(expandedSubs, sub)
		}
		return lead, expandedSubs
	}
	return lead, rawSubs
}

func splitFeishuByHeadingLevel(lines []string, targetLevel int) (lead string, subs []feishuPlannedSection) {
	var (
		fenceChar byte
		fenceLen  int
		curTitle  string
		curLevel  int
		curLines  []string
		leadLines []string
		inSub     bool
	)
	flush := func() {
		body := strings.TrimSpace(strings.Join(curLines, "\n"))
		if !inSub {
			leadLines = append(leadLines, curLines...)
			return
		}
		subs = append(subs, feishuPlannedSection{
			Kind:    feishuSectionKindSubsection,
			Level:   curLevel,
			Title:   curTitle,
			Content: body,
		})
	}

	for _, line := range lines {
		nextChar, nextLen, isFence := scanMarkdownFenceLine(line, fenceChar, fenceLen)
		if isFence {
			fenceChar, fenceLen = nextChar, nextLen
			curLines = append(curLines, line)
			continue
		}
		if fenceChar == 0 {
			if lvl, title, ok := parseFeishuHeadingLine(line); ok && lvl == targetLevel {
				flush()
				inSub = true
				curTitle = title
				curLevel = lvl
				curLines = nil
				continue
			}
		}
		curLines = append(curLines, line)
	}
	flush()

	return strings.TrimSpace(strings.Join(leadLines, "\n")), subs
}

type feishuAppendixBlock struct {
	start int
	stop  int
	title string
	hint  string
}

func extractFeishuInlineAppendices(md string) []feishuPlannedSection {
	trimmed := strings.TrimSpace(md)
	if trimmed == "" {
		return nil
	}

	blocks := append(findFeishuOversizedCodeBlocks(trimmed), findFeishuLargeTableBlocks(trimmed)...)
	// What little is left around a single block says that the block is the answer.
	alone := len(blocks) == 1 && utf8.RuneCountInString(trimmed[:blocks[0].start]+trimmed[blocks[0].stop:]) <= replyLeadShortRunes
	if len(blocks) == 0 || alone {
		return []feishuPlannedSection{{
			Kind:        feishuSectionKindLead,
			Content:     trimmed,
			Collapsible: false,
		}}
	}

	for i := 1; i < len(blocks); i++ {
		for j := i; j > 0 && blocks[j].start < blocks[j-1].start; j-- {
			blocks[j], blocks[j-1] = blocks[j-1], blocks[j]
		}
	}

	sections := make([]feishuPlannedSection, 0, len(blocks)*2+1)
	cursor := 0
	for _, blk := range blocks {
		if blk.start < cursor || blk.stop > len(trimmed) || blk.start >= blk.stop {
			continue
		}
		before := strings.TrimSpace(trimmed[cursor:blk.start])
		above := before[strings.LastIndexByte(before, '\n')+1:]
		if _, heads := parseFeishuAnyATXHeadingLevel(above); heads {
			before = strings.TrimSpace(strings.TrimSuffix(before, above))
			blk.title = stripFeishuInlineMarkdown(strings.Trim(above, "# "))
		}
		if before != "" {
			sections = append(sections, feishuPlannedSection{
				Kind:        feishuSectionKindLead,
				Content:     before,
				Collapsible: false,
			})
		}
		body := strings.TrimSpace(trimmed[blk.start:blk.stop])
		if body != "" {
			sections = append(sections, feishuPlannedSection{
				Kind:        feishuSectionKindAppendix,
				Title:       blk.title,
				Content:     body,
				Collapsible: true,
				Expanded:    false,
				Hint:        blk.hint,
			})
		}
		cursor = blk.stop
	}
	if after := strings.TrimSpace(trimmed[cursor:]); after != "" {
		sections = append(sections, feishuPlannedSection{
			Kind:        feishuSectionKindLead,
			Content:     after,
			Collapsible: false,
		})
	}
	return sections
}

func findFeishuOversizedCodeBlocks(md string) []feishuAppendixBlock {
	var (
		blocks    []feishuAppendixBlock
		fenceChar byte
		fenceLen  int
		openStart int
		openLang  string
		bodyLines int
		offset    int
	)
	lines := strings.Split(md, "\n")
	for _, line := range lines {
		lineStart := offset
		lineEnd := offset + len(line)
		offset = lineEnd + 1

		nextChar, nextLen, isFence := scanMarkdownFenceLine(line, fenceChar, fenceLen)
		if isFence {
			if fenceChar == 0 {
				fenceChar, fenceLen = nextChar, nextLen
				openStart = lineStart
				openLang = extractFeishuFenceLang(line)
				bodyLines = 0
			} else {
				blockText := md[openStart:lineEnd]
				if bodyLines > appendixCodeMinLines || utf8.RuneCountInString(blockText) > appendixCodeMinRunes {
					hint := say.T("%d 行", bodyLines)
					if openLang != "" {
						hint = say.T("%s · %d 行", openLang, bodyLines)
					}
					blocks = append(blocks, feishuAppendixBlock{
						start: openStart,
						stop:  lineEnd,
						title: say.T("代码"),
						hint:  hint,
					})
				}
				fenceChar, fenceLen = 0, 0
				openLang = ""
				bodyLines = 0
			}
			continue
		}
		if fenceChar != 0 {
			bodyLines++
		}
	}
	if fenceChar != 0 {
		blockText := md[openStart:]
		if bodyLines > appendixCodeMinLines || utf8.RuneCountInString(blockText) > appendixCodeMinRunes {
			hint := say.T("%d 行", bodyLines)
			if openLang != "" {
				hint = say.T("%s · %d 行", openLang, bodyLines)
			}
			blocks = append(blocks, feishuAppendixBlock{
				start: openStart,
				stop:  len(md),
				title: say.T("代码"),
				hint:  hint,
			})
		}
	}
	return blocks
}

func extractFeishuFenceLang(line string) string {
	trimmed := strings.TrimLeft(line, " `~")
	fields := strings.Fields(trimmed)
	if len(fields) == 0 {
		return ""
	}
	return feishuTruncatePlain(fields[0], 18)
}

func findFeishuLargeTableBlocks(md string) []feishuAppendixBlock {
	src := []byte(md)
	doc := parseFeishuGFM(src)
	var blocks []feishuAppendixBlock
	if err := gast.Walk(doc, func(node gast.Node, entering bool) (gast.WalkStatus, error) {
		if !entering {
			return gast.WalkContinue, nil
		}
		if node.Kind() == gast.KindFencedCodeBlock || node.Kind() == gast.KindCodeBlock {
			return gast.WalkSkipChildren, nil
		}
		tbl, ok := node.(*extast.Table)
		if !ok {
			return gast.WalkContinue, nil
		}
		rowCount := 0
		for child := tbl.FirstChild(); child != nil; child = child.NextSibling() {
			if _, isRow := child.(*extast.TableRow); isRow {
				rowCount++
			}
		}
		if rowCount <= appendixTableMinDataRows {
			return gast.WalkSkipChildren, nil
		}
		start, stop, found := feishuTableSourceRange(src, tbl)
		if !found {
			return gast.WalkSkipChildren, nil
		}
		blocks = append(blocks, feishuAppendixBlock{
			start: start,
			stop:  stop,
			title: say.T("表格"),
			hint:  say.T("%d 行", rowCount),
		})
		return gast.WalkSkipChildren, nil
	}); err != nil {
		return nil
	}
	return blocks
}

func buildFeishuSectionHint(body string) string {
	runes := utf8.RuneCountInString(strings.TrimSpace(body))
	hasCode := strings.Contains(body, "```") || strings.Contains(body, "~~~")
	if hasCode {
		return say.T("含代码 · 约 %d 字", runes)
	}
	return say.T("约 %d 字", runes)
}

func stripFeishuInlineMarkdown(s string) string {
	s = feishuAnyLink.ReplaceAllString(s, "$1")
	s = strings.NewReplacer("**", "", "__", "", "`", "", "~~", "").Replace(s)
	return strings.TrimSpace(s)
}

func splitFeishuOversizedSectionAST(sec feishuPlannedSection, maxChunkBytes int, allowIntraBlockFallback bool) (parts []feishuPlannedSection, hasOversizedAtomic bool) {
	if maxChunkBytes <= 0 || len(sec.Content) <= maxChunkBytes {
		return []feishuPlannedSection{sec}, false
	}
	rawChunks, oversized := splitFeishuMarkdownASTChunks(sec.Content, maxChunkBytes, allowIntraBlockFallback)
	if len(rawChunks) == 0 {
		return []feishuPlannedSection{sec}, oversized
	}
	parts = make([]feishuPlannedSection, 0, len(rawChunks))
	for idx, raw := range rawChunks {
		part := sec
		part.Content = raw
		if idx > 0 {
			part.Expanded = false
			if part.Title != "" {
				part.Title = buildFeishuMarkdownChunkTitle(sec.Title, idx+1)
			}
		}
		if part.Collapsible {
			part.Hint = buildFeishuSectionHint(raw)
		}
		parts = append(parts, part)
	}
	return parts, oversized
}

func feishuSafeUTF8ByteCut(s string, maxBytes int) int {
	if maxBytes >= len(s) {
		return len(s)
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	if cut == 0 {
		_, size := utf8.DecodeRuneInString(s)
		return size
	}
	return cut
}

func withinFeishuReplyCardLimits(card map[string]any) bool {
	if countFeishuCardComponents(card) > feishuSafeCardMaxComps {
		return false
	}
	raw, err := json.Marshal(card)
	if err != nil {
		return false
	}
	// The IM API embeds the card JSON as an escaped string in its request body.
	wire, err := json.Marshal(string(raw))
	return err == nil && len(wire) <= feishuSafeCardMaxBytes
}
