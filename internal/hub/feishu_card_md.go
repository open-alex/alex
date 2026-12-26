package hub

import (
	"fmt"
	"html"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/yuin/goldmark"
	gast "github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"

	"github.com/open-alex/alex/internal/say"
)

const (
	// feishuMaxNativeTables is Feishu Card Schema 2.0's hard limit on native Markdown tables
	// per card; exceeding 4 tables causes Feishu OpenAPI to reject the card with error 200621.
	feishuMaxNativeTables = 4

	feishuLinkOpenSidebarSemi = "sidebar-semi"
	feishuLinkOpenWindow      = "window"
	feishuLinkOpenExternal    = "external"

	feishuDefaultAppLinkWindowWidth  = 1180
	feishuDefaultAppLinkWindowHeight = 800
)

var (
	feishuGFMParser        = goldmark.New(goldmark.WithExtensions(extension.GFM)).Parser()
	feishuTaskListLineRe   = regexp.MustCompile(`^((?:\s*>\s*)*\s*(?:[-*+]|\d+[.)])\s+)\[([ xX])\](\s+|$)`)
	feishuMDLinkPattern    = regexp.MustCompile(`\[([^\]\n]+)\]\((https?://[^\s)]+)\)`)
	feishuURLTextPattern   = regexp.MustCompile(`(?i)(?:https?://|//|www\.)[^\s<>()"']+|/[a-z][a-z0-9_-]*(?:/[^\s<>()"']*|[?#][^\s<>()"']*)`)
	feishuBareRoutePattern = regexp.MustCompile(`(?i)(^|[\s(<>「“'"])(/(?:c|api|nodes|models|channels|missions|automations|telemetry|knowledge|settings))($|[\s),.;:!?<>」”'"])`)
)

type feishuCardMDOptions struct {
	RemainingTables    int
	EnforceTableBudget bool
	MaxRunes           int
	TruncationNotice   string
	StripInternalLinks bool
	WebBaseURL         string
	WrapLink           func(string) string
	Pictures           map[string]string // see brought
}

type feishuCardMDResult struct {
	Content        string
	NativeTables   int
	DegradedTables int
	Truncated      bool
}

type feishuSourceEdit struct {
	start       int
	stop        int
	replacement string
}

func normalizeFeishuLinkOpenMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case feishuLinkOpenWindow:
		return feishuLinkOpenWindow
	case feishuLinkOpenExternal:
		return feishuLinkOpenExternal
	case feishuLinkOpenSidebarSemi, "":
		return feishuLinkOpenSidebarSemi
	default:
		return feishuLinkOpenSidebarSemi
	}
}

// wrapFeishuAppLink wraps rawURL with Feishu/Lark's official client/web_url/open AppLink protocol
// when rawURL belongs to webBaseURL's origin and mode != "external".
func wrapFeishuAppLink(rawURL, webBaseURL, brand, mode string) string {
	target := strings.TrimSpace(rawURL)
	if target == "" {
		return ""
	}
	normMode := normalizeFeishuLinkOpenMode(mode)
	if normMode == feishuLinkOpenExternal {
		return target
	}
	parsedTarget, err := url.Parse(target)
	if err != nil || !parsedTarget.IsAbs() {
		return target
	}
	if isFeishuAppLinkHost(parsedTarget.Host) {
		return target
	}
	base := strings.TrimSpace(webBaseURL)
	if base == "" {
		return target
	}
	parsedBase, err := url.Parse(base)
	if err != nil || !parsedBase.IsAbs() {
		return target
	}
	if !feishuSameOrigin(parsedTarget, parsedBase) {
		return target
	}
	host := "applink.feishu.cn"
	if strings.EqualFold(strings.TrimSpace(brand), "lark") {
		host = "applink.larksuite.com"
	}
	encoded := url.QueryEscape(target)
	if normMode == feishuLinkOpenWindow {
		return fmt.Sprintf(
			"https://%s/client/web_url/open?mode=window&width=%d&height=%d&url=%s",
			host,
			feishuDefaultAppLinkWindowWidth,
			feishuDefaultAppLinkWindowHeight,
			encoded,
		)
	}
	return fmt.Sprintf("https://%s/client/web_url/open?mode=sidebar-semi&url=%s", host, encoded)
}

// rewriteFeishuMarkdownAppLinks rewrites inline Markdown links `[text](url)` pointing to
// webBaseURL's origin into Feishu AppLinks, leaving fenced code blocks and external URLs intact.
func rewriteFeishuMarkdownAppLinks(md, webBaseURL, brand, mode string) string {
	if strings.TrimSpace(md) == "" || strings.TrimSpace(webBaseURL) == "" || normalizeFeishuLinkOpenMode(mode) == feishuLinkOpenExternal {
		return md
	}
	lines := strings.Split(md, "\n")
	var (
		fenceChar byte
		fenceLen  int
	)
	for i, line := range lines {
		nextChar, nextLen, isFence := scanMarkdownFenceLine(line, fenceChar, fenceLen)
		if isFence {
			fenceChar, fenceLen = nextChar, nextLen
			continue
		}
		if fenceChar != 0 || !strings.Contains(line, "](") {
			continue
		}
		lines[i] = feishuMDLinkPattern.ReplaceAllStringFunc(line, func(match string) string {
			sub := feishuMDLinkPattern.FindStringSubmatch(match)
			if len(sub) != 3 {
				return match
			}
			wrapped := wrapFeishuAppLink(sub[2], webBaseURL, brand, mode)
			if wrapped == sub[2] {
				return match
			}
			return "[" + sub[1] + "](" + wrapped + ")"
		})
	}
	return strings.Join(lines, "\n")
}

func feishuSameOrigin(a, b *url.URL) bool {
	if !strings.EqualFold(a.Scheme, b.Scheme) {
		return false
	}
	return strings.EqualFold(feishuNormalizeHostPort(a), feishuNormalizeHostPort(b))
}

func feishuNormalizeHostPort(u *url.URL) string {
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if port == "" || (strings.EqualFold(u.Scheme, "https") && port == "443") || (strings.EqualFold(u.Scheme, "http") && port == "80") {
		return host
	}
	return host + ":" + port
}

func isFeishuAppLinkHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	return h == "applink.feishu.cn" || h == "applink.larksuite.com"
}

// scrubFeishuInternalLinks removes internal Markdown destinations and URLs in restricted/group contexts.
func scrubFeishuInternalLinks(textVal, webBaseURL string) string {
	opts := feishuCardMDOptions{WebBaseURL: webBaseURL, StripInternalLinks: true}
	return scrubFeishuURLText(transformFeishuMDLinesOutsideFences(textVal, opts), webBaseURL)
}

func scrubFeishuURLText(textVal, webBaseURL string) string {
	scrubbed := feishuURLTextPattern.ReplaceAllStringFunc(textVal, func(raw string) string {
		if strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//") {
			path, _, _ := strings.Cut(raw, "?")
			path, _, _ = strings.Cut(path, "#")
			root, _, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
			switch strings.ToLower(root) {
			case "c", "api", "nodes", "models", "channels", "missions", "automations", "telemetry", "knowledge", "settings":
			default:
				return raw
			}
		}
		if isFeishuInternalLink(raw, webBaseURL) {
			return say.T("〔内部链接〕")
		}
		return raw
	})
	for {
		next := feishuBareRoutePattern.ReplaceAllString(scrubbed, say.T("${1}〔内部链接〕${3}"))
		if next == scrubbed {
			return scrubbed
		}
		scrubbed = next
	}
}

func isFeishuInternalLink(raw, webBaseURL string) bool {
	raw = html.UnescapeString(strings.TrimSpace(strings.TrimRight(raw, ".,，。;；!！")))
	if strings.HasPrefix(raw, "www.") {
		raw = "https://" + raw
	}
	target, err := url.Parse(raw)
	if err != nil {
		return true
	}
	host := strings.ToLower(strings.TrimSuffix(target.Hostname(), "."))
	if host == "" {
		return true
	}
	if (host == "applink.feishu.cn" || host == "applink.larksuite.com") &&
		strings.EqualFold(target.Path, "/client/web_url/open") {
		return true
	}
	base, err := url.Parse(strings.TrimSpace(webBaseURL))
	if err != nil {
		return false
	}
	baseHost := strings.ToLower(strings.TrimSuffix(base.Hostname(), "."))
	return baseHost != "" && baseHost == host
}

// parseFeishuGFM parses Markdown using goldmark with GFM extensions.
func parseFeishuGFM(src []byte) gast.Node {
	return feishuGFMParser.Parse(text.NewReader(src))
}

func normalizeFeishuMarkdownNewlines(md string) string {
	s := strings.ReplaceAll(md, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return strings.TrimSpace(s)
}

func adaptFeishuMarkdown(md string, opts feishuCardMDOptions) feishuCardMDResult {
	normalized := normalizeFeishuMarkdownNewlines(md)
	if normalized == "" {
		return feishuCardMDResult{}
	}

	remainingTables := opts.RemainingTables
	switch {
	case remainingTables < 0:
		remainingTables = 0
	case remainingTables == 0 && !opts.EnforceTableBudget:
		remainingTables = feishuMaxNativeTables
	}

	adapted, nativeTables, degradedTables := adaptFeishuExcessTablesAST(normalized, remainingTables)
	adapted = transformFeishuMDLinesOutsideFences(adapted, opts)
	if opts.StripInternalLinks {
		adapted = scrubFeishuURLText(adapted, opts.WebBaseURL)
	}

	truncated := false
	if opts.MaxRunes > 0 {
		adapted, truncated = truncateFeishuMarkdown(adapted, opts.MaxRunes, opts.TruncationNotice)
	} else {
		adapted = closeMarkdownFences(adapted)
	}

	return feishuCardMDResult{
		Content:        adapted,
		NativeTables:   nativeTables,
		DegradedTables: degradedTables,
		Truncated:      truncated,
	}
}

func adaptFeishuExcessTablesAST(md string, remainingTables int) (out string, nativeCount, degradedCount int) {
	src := []byte(md)
	doc := parseFeishuGFM(src)

	var edits []feishuSourceEdit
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
		if nativeCount < remainingTables {
			nativeCount++
			return gast.WalkSkipChildren, nil
		}
		start, stop, found := feishuTableSourceRange(src, tbl)
		if !found {
			return gast.WalkSkipChildren, nil
		}
		prefix := feishuLeadingQuotePrefix(src[start:stop])
		replacement := renderFeishuDegradedTable(src, tbl, prefix)
		edits = append(edits, feishuSourceEdit{
			start:       start,
			stop:        stop,
			replacement: replacement,
		})
		degradedCount++
		return gast.WalkSkipChildren, nil
	}); err != nil {
		return md, nativeCount, degradedCount
	}

	if len(edits) == 0 {
		return md, nativeCount, degradedCount
	}
	slices.SortFunc(edits, func(a, b feishuSourceEdit) int {
		return a.start - b.start
	})

	var b strings.Builder
	b.Grow(len(src) + 128)
	cursor := 0
	for _, ed := range edits {
		if ed.start < cursor || ed.stop > len(src) || ed.start > ed.stop {
			continue
		}
		b.Write(src[cursor:ed.start])
		b.WriteString(ed.replacement)
		cursor = ed.stop
	}
	b.Write(src[cursor:])
	return b.String(), nativeCount, degradedCount
}

// feishuTableSourceRange locates the full line-aligned byte span [start, stop) of a goldmark GFM table.
func feishuTableSourceRange(src []byte, tbl *extast.Table) (start, stop int, ok bool) {
	minPos := len(src)
	maxPos := -1
	dataRowCount := 0

	for row := tbl.FirstChild(); row != nil; row = row.NextSibling() {
		if _, isRow := row.(*extast.TableRow); isRow {
			dataRowCount++
		}
		for cell := row.FirstChild(); cell != nil; cell = cell.NextSibling() {
			lines := cell.Lines()
			for i := range lines.Len() {
				seg := lines.At(i)
				if seg.Start < minPos {
					minPos = seg.Start
				}
				if seg.Stop > maxPos {
					maxPos = seg.Stop
				}
			}
		}
	}
	if maxPos < 0 || minPos >= len(src) {
		return 0, 0, false
	}

	start = minPos
	for start > 0 && src[start-1] != '\n' {
		start--
	}
	stop = maxPos
	for stop < len(src) && src[stop] != '\n' {
		stop++
	}
	if dataRowCount == 0 && stop < len(src) && src[stop] == '\n' {
		nextLineEnd := stop + 1
		for nextLineEnd < len(src) && src[nextLineEnd] != '\n' {
			nextLineEnd++
		}
		stop = nextLineEnd
	}
	return start, stop, true
}

func feishuLeadingQuotePrefix(block []byte) string {
	lineEnd := len(block)
	for i, ch := range block {
		if ch == '\n' {
			lineEnd = i
			break
		}
	}
	line := string(block[:lineEnd])
	var prefix strings.Builder
	rest := line
	for {
		trimmed := strings.TrimLeft(rest, " \t")
		if !strings.HasPrefix(trimmed, ">") {
			break
		}
		prefix.WriteString("> ")
		rest = strings.TrimPrefix(strings.TrimPrefix(trimmed, ">"), " ")
	}
	return prefix.String()
}

func renderFeishuDegradedTable(src []byte, tbl *extast.Table, linePrefix string) string {
	var headers []string
	var rows [][]string

	for child := tbl.FirstChild(); child != nil; child = child.NextSibling() {
		switch node := child.(type) {
		case *extast.TableHeader:
			headers = extractFeishuTableRowCells(src, node)
		case *extast.TableRow:
			rows = append(rows, extractFeishuTableRowCells(src, node))
		}
	}

	var b strings.Builder
	if len(rows) == 0 {
		parts := make([]string, 0, len(headers))
		for _, h := range headers {
			if h != "" {
				parts = append(parts, h)
			}
		}
		if len(parts) > 0 {
			b.WriteString(linePrefix)
			b.WriteString("- ")
			b.WriteString(strings.Join(parts, " · "))
		}
		return b.String()
	}

	for rowIdx, row := range rows {
		if rowIdx > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(linePrefix)
		b.WriteString("- ")

		if len(row) == 1 {
			val := row[0]
			if len(headers) > 0 && headers[0] != "" {
				b.WriteString(say.T("**%s**：%s", stripFeishuBoldDelimiters(headers[0]), val))
			} else {
				b.WriteString(val)
			}
			continue
		}

		lead := row[0]
		if lead == "" {
			lead = say.T("第 %d 项", rowIdx+1)
		}
		if strings.HasPrefix(lead, "**") && strings.HasSuffix(lead, "**") && len(lead) > 4 {
			b.WriteString(lead)
		} else {
			fmt.Fprintf(&b, "**%s**", lead)
		}

		kvParts := make([]string, 0, max(0, len(row)-1))
		for colIdx := 1; colIdx < len(row); colIdx++ {
			val := row[colIdx]
			if val == "" {
				continue
			}
			hdr := ""
			if colIdx < len(headers) {
				hdr = headers[colIdx]
			}
			if hdr != "" {
				kvParts = append(kvParts, fmt.Sprintf("%s %s", hdr, val))
			} else {
				kvParts = append(kvParts, val)
			}
		}
		if len(kvParts) > 0 {
			b.WriteString(say.T("："))
			b.WriteString(strings.Join(kvParts, say.T("；")))
		}
	}
	return b.String()
}

func extractFeishuTableRowCells(src []byte, row gast.Node) []string {
	cells := make([]string, 0, row.ChildCount())
	for cell := row.FirstChild(); cell != nil; cell = cell.NextSibling() {
		var parts []string
		lines := cell.Lines()
		for i := range lines.Len() {
			seg := lines.At(i)
			chunk := strings.TrimSpace(string(seg.Value(src)))
			if chunk != "" {
				parts = append(parts, chunk)
			}
		}
		textVal := strings.ReplaceAll(strings.Join(parts, " "), `\|`, "|")
		cells = append(cells, strings.TrimSpace(textVal))
	}
	return cells
}

func stripFeishuBoldDelimiters(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "**") && strings.HasSuffix(s, "**") && len(s) > 4 {
		return strings.TrimSpace(s[2 : len(s)-2])
	}
	return s
}

// scanMarkdownFenceLine tracks CommonMark fenced code blocks (backticks ` and tildes ~, 0-3 leading spaces).
func scanMarkdownFenceLine(line string, openChar byte, openLen int) (newChar byte, newLen int, isFence bool) {
	spaces := 0
	for spaces < len(line) && spaces < 3 && line[spaces] == ' ' {
		spaces++
	}
	rest := line[spaces:]
	if len(rest) < 3 {
		return openChar, openLen, false
	}
	ch := rest[0]
	if ch != '`' && ch != '~' {
		return openChar, openLen, false
	}
	count := 0
	for count < len(rest) && rest[count] == ch {
		count++
	}
	if count < 3 {
		return openChar, openLen, false
	}
	tail := rest[count:]
	if openChar == 0 {
		if ch == '`' && strings.ContainsRune(tail, '`') {
			return 0, 0, false
		}
		return ch, count, true
	}
	if ch == openChar && count >= openLen && strings.TrimSpace(tail) == "" {
		return 0, 0, true
	}
	return openChar, openLen, false
}

func transformFeishuMDLinesOutsideFences(md string, opts feishuCardMDOptions) string {
	lines := strings.Split(md, "\n")
	var (
		fenceChar byte
		fenceLen  int
	)
	for i, line := range lines {
		nextChar, nextLen, isFence := scanMarkdownFenceLine(line, fenceChar, fenceLen)
		if isFence {
			fenceChar, fenceLen = nextChar, nextLen
			continue
		}
		if fenceChar != 0 {
			continue
		}
		updated := adaptFeishuTaskListLine(line)
		updated = transformFeishuInlineOutsideCodeSpans(updated, opts)
		lines[i] = updated
	}
	return strings.Join(lines, "\n")
}

func adaptFeishuTaskListLine(line string) string {
	m := feishuTaskListLineRe.FindStringSubmatchIndex(line)
	if m == nil {
		return line
	}
	prefix := line[m[2]:m[3]]
	mark := line[m[4]:m[5]]
	ws := line[m[6]:m[7]]
	rest := line[m[1]:]
	glyph := "☐"
	if mark == "x" || mark == "X" {
		glyph = "☑"
	}
	if ws == "" && rest != "" {
		ws = " "
	}
	return prefix + glyph + ws + rest
}

func transformFeishuInlineOutsideCodeSpans(line string, opts feishuCardMDOptions) string {
	if !strings.Contains(line, "](") {
		return line
	}
	var out strings.Builder
	out.Grow(len(line) + 32)
	n := len(line)
	i := 0
	for i < n {
		if line[i] == '`' {
			ticks := 0
			for i+ticks < n && line[i+ticks] == '`' {
				ticks++
			}
			delim := line[i : i+ticks]
			closeIdx := strings.Index(line[i+ticks:], delim)
			if closeIdx >= 0 {
				end := i + ticks + closeIdx + ticks
				out.WriteString(line[i:end])
				i = end
				continue
			}
			out.WriteString(delim)
			i += ticks
			continue
		}

		if line[i] == '!' && i+1 < n && line[i+1] == '[' {
			if replacement, nextIdx, ok := tryRewriteFeishuInlineImage(line, i, opts); ok {
				out.WriteString(replacement)
				i = nextIdx
				continue
			}
		}

		if line[i] == '[' {
			if replacement, nextIdx, ok := tryRewriteFeishuInlineLink(line, i, opts); ok {
				out.WriteString(replacement)
				i = nextIdx
				continue
			}
		}

		out.WriteByte(line[i])
		i++
	}
	return out.String()
}

func parseFeishuBracketParen(s string, bracketStart int) (label, dest string, endIdx int, ok bool) {
	if bracketStart >= len(s) || s[bracketStart] != '[' {
		return "", "", 0, false
	}
	depth := 0
	closeBracket := -1
	for j := bracketStart; j < len(s); j++ {
		if s[j] == '\\' && j+1 < len(s) {
			j++
			continue
		}
		if s[j] == '[' {
			depth++
		} else if s[j] == ']' {
			depth--
			if depth == 0 {
				closeBracket = j
				break
			}
		}
	}
	if closeBracket < 0 || closeBracket+1 >= len(s) || s[closeBracket+1] != '(' {
		return "", "", 0, false
	}
	parenDepth := 0
	closeParen := -1
	for j := closeBracket + 1; j < len(s); j++ {
		if s[j] == '\\' && j+1 < len(s) {
			j++
			continue
		}
		if s[j] == '(' {
			parenDepth++
		} else if s[j] == ')' {
			parenDepth--
			if parenDepth == 0 {
				closeParen = j
				break
			}
		}
	}
	if closeParen < 0 {
		return "", "", 0, false
	}
	label = s[bracketStart+1 : closeBracket]
	rawDest := strings.TrimSpace(s[closeBracket+2 : closeParen])
	dest = extractFeishuLinkDestinationURL(rawDest)
	return label, dest, closeParen + 1, true
}

func extractFeishuLinkDestinationURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "<") {
		if end := strings.IndexByte(raw, '>'); end > 1 {
			return strings.TrimSpace(raw[1:end])
		}
	}
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

func tryRewriteFeishuInlineImage(line string, bangIdx int, opts feishuCardMDOptions) (string, int, bool) {
	alt, dest, endIdx, ok := parseFeishuBracketParen(line, bangIdx+1)
	if !ok || dest == "" {
		return "", 0, false
	}
	if opts.StripInternalLinks && isFeishuInternalLink(dest, opts.WebBaseURL) {
		return alt, endIdx, true
	}
	if key, marked := opts.Pictures[dest]; key != "" {
		return "![" + alt + "](" + key + ")", endIdx, true
	} else if marked { // it comes as a file, below
		name := filepath.Base(devicePath(dest))
		if alt = strings.TrimSpace(alt); alt == name {
			alt = ""
		}
		return strings.TrimSpace(alt + " `" + feishuSanitizeInlineCode(feishuTruncatePlain(name, 160)) + "`"), endIdx, true
	}
	lower := strings.ToLower(dest)
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		// Preserve Feishu native img_key references (e.g. img_v3_...) untouched.
		if strings.HasPrefix(lower, "img_") && !strings.ContainsAny(dest, "./") {
			return line[bangIdx:endIdx], endIdx, true
		}
		// Feishu refuses the whole card for a picture it does not host.
		return say.T("图片：%s `%s`", strings.TrimSpace(alt), feishuSanitizeInlineCode(feishuTruncatePlain(dest, 160))), endIdx, true
	}
	cleanAlt := strings.TrimSpace(alt)
	linkLabel := say.T("查看图片")
	if cleanAlt != "" {
		linkLabel = say.T("查看图片：%s", cleanAlt)
	}
	targetURL := dest
	if opts.WrapLink != nil {
		targetURL = opts.WrapLink(dest)
	}
	return "[" + linkLabel + "](" + targetURL + ")", endIdx, true
}

func tryRewriteFeishuInlineLink(line string, bracketIdx int, opts feishuCardMDOptions) (string, int, bool) {
	label, dest, endIdx, ok := parseFeishuBracketParen(line, bracketIdx)
	if !ok || dest == "" {
		return "", 0, false
	}
	if opts.StripInternalLinks && isFeishuInternalLink(dest, opts.WebBaseURL) {
		return label, endIdx, true
	}
	if onDevice(dest) {
		path := "`" + feishuSanitizeInlineCode(dest) + "`"
		if strings.Trim(label, "`") == dest {
			return path, endIdx, true
		}
		return label + " " + path, endIdx, true
	}
	if opts.WrapLink == nil {
		return "", 0, false
	}
	wrapped := opts.WrapLink(dest)
	if wrapped == dest {
		return "", 0, false
	}
	return "[" + label + "](" + wrapped + ")", endIdx, true
}

// closeMarkdownFences closes any unfinished fenced code block.
func closeMarkdownFences(md string) string {
	var (
		fenceChar byte
		fenceLen  int
	)
	for line := range strings.SplitSeq(md, "\n") {
		nextChar, nextLen, isFence := scanMarkdownFenceLine(line, fenceChar, fenceLen)
		if isFence {
			fenceChar, fenceLen = nextChar, nextLen
		}
	}
	if fenceChar == 0 {
		return md
	}
	return md + "\n" + strings.Repeat(string(fenceChar), fenceLen)
}

// truncateFeishuMarkdown bounds Markdown by UTF-8 runes and closes any unfinished code fence.
func truncateFeishuMarkdown(md string, maxRunes int, notice string) (string, bool) {
	runes := []rune(md)
	if maxRunes <= 0 || len(runes) <= maxRunes {
		return closeMarkdownFences(md), false
	}
	cut := maxRunes
	window := min(120, maxRunes/4)
	for i := cut - 1; i >= cut-window && i > 0; i-- {
		if runes[i] == '\n' {
			cut = i
			break
		}
	}
	prefix := strings.TrimRight(string(runes[:cut]), " \t\n")
	prefix = closeMarkdownFences(prefix)
	if notice == "" {
		notice = say.T("\n\n<font color='grey'>…（内容较长，完整结果请点击下方查看详情）</font>")
	}
	return prefix + notice, true
}
