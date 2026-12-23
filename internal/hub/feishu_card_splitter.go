package hub

import (
	"encoding/json"

	"strings"
	"unicode/utf8"

	gast "github.com/yuin/goldmark/ast"
	extast "github.com/yuin/goldmark/extension/ast"

	"github.com/open-alex/alex/internal/say"
)

type feishuMarkdownBlockKind string

const (
	feishuBlockKindHeading       feishuMarkdownBlockKind = "heading"
	feishuBlockKindParagraph     feishuMarkdownBlockKind = "paragraph"
	feishuBlockKindFencedCode    feishuMarkdownBlockKind = "fenced_code"
	feishuBlockKindIndentedCode  feishuMarkdownBlockKind = "indented_code"
	feishuBlockKindTable         feishuMarkdownBlockKind = "table"
	feishuBlockKindJSON          feishuMarkdownBlockKind = "json"
	feishuBlockKindListItem      feishuMarkdownBlockKind = "list_item"
	feishuBlockKindBlockquote    feishuMarkdownBlockKind = "blockquote"
	feishuBlockKindThematicBreak feishuMarkdownBlockKind = "thematic_break"
)

type feishuMarkdownBlock struct {
	Kind       feishuMarkdownBlockKind
	Start      int
	Stop       int
	Text       string
	FenceChar  byte
	FenceLen   int
	FenceOpen  string
	HeadingLvl int
}

type feishuMarkdownUnit struct {
	Blocks []feishuMarkdownBlock
	Text   string
}

type feishuByteSpan struct {
	start int
	stop  int
}

type feishuLineSpan struct {
	text  string
	start int
	stop  int
}

func parseFeishuMarkdownBlocks(md string) []feishuMarkdownBlock {
	normalized := normalizeFeishuMarkdownNewlines(md)
	if normalized == "" {
		return nil
	}
	src := []byte(normalized)
	doc := parseFeishuGFM(src)

	tableSpans := collectFeishuTopLevelTableSpans(src, doc)
	listItemSpans := collectFeishuTopLevelListItemSpans(src, doc)
	lines := splitFeishuLinesWithOffsets(normalized)

	var blocks []feishuMarkdownBlock
	i := 0
	for i < len(lines) {
		if strings.TrimSpace(lines[i].text) == "" {
			i++
			continue
		}

		if fChar, fLen, isFence := scanMarkdownFenceLine(lines[i].text, 0, 0); isFence {
			blk, nextIdx := consumeFeishuFencedCodeBlock(normalized, lines, i, fChar, fLen)
			blocks = append(blocks, blk)
			i = nextIdx
			continue
		}

		if sp, ok := matchFeishuSpanAtOffset(tableSpans, lines[i].start); ok {
			blk, nextIdx := consumeFeishuSpanBlock(normalized, lines, i, sp, feishuBlockKindTable)
			blocks = append(blocks, blk)
			i = nextIdx
			continue
		}

		if sp, ok := matchFeishuSpanAtOffset(listItemSpans, lines[i].start); ok {
			blk, nextIdx := consumeFeishuSpanBlock(normalized, lines, i, sp, feishuBlockKindListItem)
			blocks = append(blocks, blk)
			i = nextIdx
			continue
		}

		if lvl, ok := parseFeishuAnyATXHeadingLevel(lines[i].text); ok {
			blocks = append(blocks, feishuMarkdownBlock{
				Kind:       feishuBlockKindHeading,
				Start:      lines[i].start,
				Stop:       lines[i].stop,
				Text:       normalized[lines[i].start:lines[i].stop],
				HeadingLvl: lvl,
			})
			i++
			continue
		}

		if isFeishuThematicBreakLine(lines[i].text) {
			blocks = append(blocks, feishuMarkdownBlock{
				Kind:  feishuBlockKindThematicBreak,
				Start: lines[i].start,
				Stop:  lines[i].stop,
				Text:  normalized[lines[i].start:lines[i].stop],
			})
			i++
			continue
		}

		if isFeishuBlockquoteLine(lines[i].text) {
			blk, nextIdx := consumeFeishuBlockquote(normalized, lines, i, tableSpans)
			blocks = append(blocks, blk)
			i = nextIdx
			continue
		}

		if blk, nextIdx, ok := tryConsumeFeishuRawJSONBlock(normalized, lines, i); ok {
			blocks = append(blocks, blk)
			i = nextIdx
			continue
		}

		if isFeishuIndentedCodeLine(lines[i].text) {
			blk, nextIdx := consumeFeishuIndentedCodeBlock(normalized, lines, i)
			blocks = append(blocks, blk)
			i = nextIdx
			continue
		}

		blk, nextIdx := consumeFeishuParagraphBlock(normalized, lines, i, tableSpans, listItemSpans)
		blocks = append(blocks, blk)
		i = nextIdx
	}
	return blocks
}

func groupFeishuCohesiveUnits(blocks []feishuMarkdownBlock) []feishuMarkdownUnit {
	if len(blocks) == 0 {
		return nil
	}
	units := make([]feishuMarkdownUnit, 0, len(blocks))
	i := 0
	for i < len(blocks) {
		if blocks[i].Kind != feishuBlockKindHeading {
			units = append(units, feishuMarkdownUnit{
				Blocks: []feishuMarkdownBlock{blocks[i]},
				Text:   blocks[i].Text,
			})
			i++
			continue
		}
		start := i
		for i < len(blocks) && blocks[i].Kind == feishuBlockKindHeading {
			i++
		}
		if i < len(blocks) {
			i++
		}
		group := blocks[start:i]
		units = append(units, feishuMarkdownUnit{
			Blocks: group,
			Text:   joinFeishuBlocksText(group),
		})
	}
	return units
}

func joinFeishuBlocksText(blocks []feishuMarkdownBlock) string {
	if len(blocks) == 0 {
		return ""
	}
	if len(blocks) == 1 {
		return blocks[0].Text
	}
	var b strings.Builder
	for idx, blk := range blocks {
		if idx > 0 {
			if blocks[idx-1].Kind == feishuBlockKindListItem && blk.Kind == feishuBlockKindListItem {
				b.WriteByte('\n')
			} else {
				b.WriteString("\n\n")
			}
		}
		b.WriteString(blk.Text)
	}
	return b.String()
}

func joinFeishuUnitsText(units []feishuMarkdownUnit) string {
	if len(units) == 0 {
		return ""
	}
	var b strings.Builder
	for i, u := range units {
		if i > 0 {
			prevLast := units[i-1].Blocks[len(units[i-1].Blocks)-1]
			curFirst := u.Blocks[0]
			if prevLast.Kind == feishuBlockKindListItem && curFirst.Kind == feishuBlockKindListItem {
				b.WriteByte('\n')
			} else {
				b.WriteString("\n\n")
			}
		}
		b.WriteString(u.Text)
	}
	return b.String()
}

func splitFeishuMarkdownASTChunks(md string, maxChunkBytes int, allowIntraBlockFallback bool) (chunks []string, hasOversizedAtomic bool) {
	normalized := normalizeFeishuMarkdownNewlines(md)
	if normalized == "" {
		return nil, false
	}
	if maxChunkBytes <= 0 || len(normalized) <= maxChunkBytes {
		return []string{normalized}, false
	}

	blocks := parseFeishuMarkdownBlocks(normalized)
	units := groupFeishuCohesiveUnits(blocks)
	if len(units) == 0 {
		return []string{normalized}, false
	}

	var (
		out []string
		cur []feishuMarkdownUnit
	)
	flush := func() {
		if len(cur) == 0 {
			return
		}
		out = append(out, joinFeishuUnitsText(cur))
		cur = cur[:0]
	}

	for _, unit := range units {
		if len(unit.Text) > maxChunkBytes {
			flush()
			if !allowIntraBlockFallback {
				hasOversizedAtomic = true
				out = append(out, unit.Text)
				continue
			}
			hasOversizedAtomic = true
			out = append(out, splitFeishuOversizedUnitWithRepair(unit, maxChunkBytes)...)
			continue
		}

		candidate := append(append([]feishuMarkdownUnit(nil), cur...), unit)
		if len(cur) > 0 && len(joinFeishuUnitsText(candidate)) > maxChunkBytes {
			flush()
		}
		cur = append(cur, unit)
	}
	flush()
	return out, hasOversizedAtomic
}

func splitFeishuOversizedUnitWithRepair(unit feishuMarkdownUnit, maxChunkBytes int) []string {
	if len(unit.Text) <= maxChunkBytes {
		return []string{unit.Text}
	}
	var headingPrefix string
	bodyIdx := 0
	for bodyIdx < len(unit.Blocks)-1 && unit.Blocks[bodyIdx].Kind == feishuBlockKindHeading {
		bodyIdx++
	}
	if bodyIdx > 0 {
		headingPrefix = joinFeishuBlocksText(unit.Blocks[:bodyIdx])
	}
	bodyBlock := unit.Blocks[bodyIdx]

	firstBudget := maxChunkBytes
	if headingPrefix != "" {
		overhead := len(headingPrefix) + 2
		if overhead < maxChunkBytes/2 {
			firstBudget = maxChunkBytes - overhead
		} else {
			parts := []string{headingPrefix}
			parts = append(parts, splitFeishuSingleAtomicBlockWithRepair(bodyBlock, maxChunkBytes, maxChunkBytes)...)
			return parts
		}
	}

	parts := splitFeishuSingleAtomicBlockWithRepair(bodyBlock, firstBudget, maxChunkBytes)
	if headingPrefix != "" && len(parts) > 0 {
		parts[0] = headingPrefix + "\n\n" + parts[0]
	}
	return parts
}

func splitFeishuSingleAtomicBlockWithRepair(blk feishuMarkdownBlock, firstBudget, maxChunkBytes int) []string {
	switch blk.Kind {
	case feishuBlockKindFencedCode:
		return splitFeishuFencedCodeBlockWithRepair(blk, firstBudget, maxChunkBytes)
	case feishuBlockKindTable:
		return splitFeishuMarkdownTableWithRepeatedHeader(blk.Text, firstBudget, maxChunkBytes)
	case feishuBlockKindJSON:
		return splitFeishuRawJSONBlockWithRepair(blk.Text, firstBudget, maxChunkBytes)
	default:
		return splitFeishuProseOrGenericBlockSafely(blk.Text, firstBudget, maxChunkBytes)
	}
}

func splitFeishuFencedCodeBlockWithRepair(blk feishuMarkdownBlock, firstBudget, maxChunkBytes int) []string {
	lines := strings.Split(blk.Text, "\n")
	if len(lines) == 0 {
		return nil
	}
	openLine := blk.FenceOpen
	if openLine == "" {
		openLine = lines[0]
	}
	fChar := blk.FenceChar
	fLen := blk.FenceLen
	if fChar == 0 || fLen < 3 {
		fChar, fLen = '`', 3
	}
	closeLine := strings.Repeat(string(fChar), fLen)

	bodyLines := lines[1:]
	if len(bodyLines) > 0 {
		if nextChar, _, isClose := scanMarkdownFenceLine(bodyLines[len(bodyLines)-1], fChar, fLen); isClose && nextChar == 0 {
			bodyLines = bodyLines[:len(bodyLines)-1]
		}
	}

	var (
		chunks []string
		cur    strings.Builder
	)
	chunkBudget := func() int {
		if len(chunks) == 0 {
			return firstBudget
		}
		return maxChunkBytes
	}
	startNew := func() {
		cur.Reset()
		cur.WriteString(openLine)
		cur.WriteByte('\n')
	}
	flush := func() {
		if cur.Len() <= len(openLine)+1 {
			return
		}
		raw := strings.TrimSuffix(cur.String(), "\n")
		chunks = append(chunks, raw+"\n"+closeLine)
		startNew()
	}

	startNew()
	closeOverhead := 1 + len(closeLine)
	for _, line := range bodyLines {
		limit := chunkBudget()
		if cur.Len() > len(openLine)+1 && cur.Len()+len(line)+closeOverhead > limit {
			flush()
			limit = chunkBudget()
		}
		avail := max(4, limit-cur.Len()-closeOverhead)
		for len(line) > avail {
			cut := feishuSafeUTF8ByteCut(line, avail)
			cur.WriteString(line[:cut])
			flush()
			line = line[cut:]
			limit = chunkBudget()
			avail = max(4, limit-cur.Len()-closeOverhead)
		}
		cur.WriteString(line)
		cur.WriteByte('\n')
	}
	flush()
	if len(chunks) == 0 {
		return []string{openLine + "\n" + closeLine}
	}
	return chunks
}

func splitFeishuMarkdownTableWithRepeatedHeader(tableMD string, firstBudget, maxChunkBytes int) []string {
	lines := strings.Split(strings.TrimSpace(tableMD), "\n")
	if len(lines) < 3 {
		return splitFeishuProseOrGenericBlockSafely(tableMD, firstBudget, maxChunkBytes)
	}
	header := lines[0] + "\n" + lines[1]
	dataRows := lines[2:]
	if len(header)+32 >= maxChunkBytes {
		return splitFeishuProseOrGenericBlockSafely(tableMD, firstBudget, maxChunkBytes)
	}

	var (
		chunks []string
		cur    strings.Builder
		hasRow bool
	)
	chunkBudget := func() int {
		if len(chunks) == 0 {
			return firstBudget
		}
		return maxChunkBytes
	}
	startNew := func() {
		cur.Reset()
		cur.WriteString(header)
		hasRow = false
	}
	flush := func() {
		if !hasRow {
			return
		}
		chunks = append(chunks, cur.String())
		startNew()
	}

	startNew()
	for _, row := range dataRows {
		limit := chunkBudget()
		if hasRow && cur.Len()+1+len(row) > limit {
			flush()
			limit = chunkBudget()
		}
		if !hasRow && cur.Len()+1+len(row) > limit {
			avail := max(16, limit-cur.Len()-1)
			cut := feishuSafeUTF8ByteCut(row, avail)
			row = strings.TrimRight(row[:cut], " ")
			if !strings.HasSuffix(row, "|") {
				row += " … |"
			}
		}
		cur.WriteByte('\n')
		cur.WriteString(row)
		hasRow = true
	}
	flush()
	if len(chunks) == 0 {
		return []string{header}
	}
	return chunks
}

func splitFeishuRawJSONBlockWithRepair(rawJSON string, firstBudget, maxChunkBytes int) []string {
	fenced := feishuMarkdownBlock{
		Kind:      feishuBlockKindFencedCode,
		Text:      "```json\n" + strings.TrimSpace(rawJSON) + "\n```",
		FenceChar: '`',
		FenceLen:  3,
		FenceOpen: "```json",
	}
	return splitFeishuFencedCodeBlockWithRepair(fenced, firstBudget, maxChunkBytes)
}

func splitFeishuProseOrGenericBlockSafely(textVal string, firstBudget, maxChunkBytes int) []string {
	remaining := strings.TrimSpace(textVal)
	if remaining == "" {
		return nil
	}
	var chunks []string
	for remaining != "" {
		limit := maxChunkBytes
		if len(chunks) == 0 {
			limit = firstBudget
		}
		if len(remaining) <= limit {
			chunks = append(chunks, remaining)
			break
		}
		cut := findFeishuSafeProseCut(remaining, limit)
		piece := strings.TrimSpace(remaining[:cut])
		if piece != "" {
			chunks = append(chunks, closeMarkdownFences(piece))
		}
		remaining = strings.TrimSpace(remaining[cut:])
	}
	return chunks
}

func findFeishuSafeProseCut(s string, maxBytes int) int {
	if maxBytes >= len(s) {
		return len(s)
	}
	limit := feishuSafeUTF8ByteCut(s, maxBytes)
	minSearch := max(limit/2, 1)

	if idx := strings.LastIndexByte(s[:limit], '\n'); idx >= minSearch {
		return idx + 1
	}
	bestSentence := -1
	for i := minSearch; i < limit; {
		r, sz := utf8.DecodeRuneInString(s[i:])
		if r == '。' || r == '！' || r == '？' || r == '；' {
			bestSentence = i + sz
		} else if (r == '.' || r == '!' || r == '?') && i+sz < len(s) && (s[i+sz] == ' ' || s[i+sz] == '\n') {
			bestSentence = i + sz
		}
		i += sz
	}
	if bestSentence > minSearch && !feishuCutsInsideMarkdownLink(s, bestSentence) {
		return bestSentence
	}
	if start, ok := feishuEnclosingMarkdownLinkStart(s, limit); ok && start >= minSearch {
		return start
	}
	if idx := strings.LastIndexByte(s[:limit], ' '); idx >= minSearch {
		return idx + 1
	}
	return limit
}

func feishuCutsInsideMarkdownLink(s string, pos int) bool {
	_, ok := feishuEnclosingMarkdownLinkStart(s, pos)
	return ok
}

func feishuEnclosingMarkdownLinkStart(s string, pos int) (int, bool) {
	openBracket := strings.LastIndexByte(s[:pos], '[')
	if openBracket < 0 {
		return 0, false
	}
	closeParen := strings.IndexByte(s[openBracket:], ')')
	if closeParen < 0 {
		return 0, false
	}
	end := openBracket + closeParen + 1
	if end <= pos {
		return 0, false
	}
	if strings.Contains(s[openBracket:end], "](") {
		return openBracket, true
	}
	return 0, false
}

func splitFeishuLinesWithOffsets(s string) []feishuLineSpan {
	rawLines := strings.Split(s, "\n")
	out := make([]feishuLineSpan, len(rawLines))
	offset := 0
	for i, line := range rawLines {
		out[i] = feishuLineSpan{
			text:  line,
			start: offset,
			stop:  offset + len(line),
		}
		offset += len(line) + 1
	}
	return out
}

func collectFeishuTopLevelTableSpans(src []byte, doc gast.Node) []feishuByteSpan {
	var spans []feishuByteSpan
	for child := doc.FirstChild(); child != nil; child = child.NextSibling() {
		tbl, ok := child.(*extast.Table)
		if !ok {
			continue
		}
		start, stop, found := feishuTableSourceRange(src, tbl)
		if found {
			spans = append(spans, feishuByteSpan{start: start, stop: stop})
		}
	}
	return spans
}

func collectFeishuTopLevelListItemSpans(src []byte, doc gast.Node) []feishuByteSpan {
	var spans []feishuByteSpan
	for child := doc.FirstChild(); child != nil; child = child.NextSibling() {
		list, ok := child.(*gast.List)
		if !ok {
			continue
		}
		var itemStarts []int
		listEnd := -1
		for item := list.FirstChild(); item != nil; item = item.NextSibling() {
			li, ok := item.(*gast.ListItem)
			if !ok {
				continue
			}
			minPos, maxPos, found := feishuNodeByteBounds(src, li)
			if !found {
				continue
			}
			lineStart := feishuExpandToLineStart(src, minPos)
			itemStarts = append(itemStarts, lineStart)
			lineEnd := feishuExpandToLineEnd(src, maxPos)
			if lineEnd > listEnd {
				listEnd = lineEnd
			}
		}
		for idx, st := range itemStarts {
			stop := listEnd
			if idx+1 < len(itemStarts) {
				stop = feishuTrimTrailingNewlines(src, itemStarts[idx+1])
			} else {
				stop = feishuExtendStopForTrailingFences(src, st, stop)
			}
			if stop > st {
				spans = append(spans, feishuByteSpan{start: st, stop: stop})
			}
		}
	}
	return spans
}

func feishuNodeByteBounds(src []byte, root gast.Node) (minPos, maxPos int, ok bool) {
	minPos = len(src)
	maxPos = -1
	if err := gast.Walk(root, func(n gast.Node, entering bool) (gast.WalkStatus, error) {
		if !entering {
			return gast.WalkContinue, nil
		}
		if tbl, isTbl := n.(*extast.Table); isTbl {
			st, sp, found := feishuTableSourceRange(src, tbl)
			if found {
				if st < minPos {
					minPos = st
				}
				if sp > maxPos {
					maxPos = sp
				}
			}
			return gast.WalkSkipChildren, nil
		}
		if n.Type() == gast.TypeBlock {
			lines := n.Lines()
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
		return gast.WalkContinue, nil
	}); err != nil {
		return 0, 0, false
	}
	if maxPos < 0 || minPos >= len(src) {
		return 0, 0, false
	}
	return minPos, maxPos, true
}

func feishuExtendStopForTrailingFences(src []byte, start, stop int) int {
	segment := string(src[start:stop])
	var (
		fenceChar byte
		fenceLen  int
	)
	for line := range strings.SplitSeq(segment, "\n") {
		nc, nl, isFence := scanMarkdownFenceLine(strings.TrimLeft(line, " \t"), fenceChar, fenceLen)
		if isFence {
			fenceChar, fenceLen = nc, nl
		}
	}
	if fenceChar == 0 {
		return stop
	}
	pos := stop
	for pos < len(src) {
		if src[pos] == '\n' {
			pos++
		}
		lineEnd := pos
		for lineEnd < len(src) && src[lineEnd] != '\n' {
			lineEnd++
		}
		line := string(src[pos:lineEnd])
		nc, nl, isFence := scanMarkdownFenceLine(strings.TrimLeft(line, " \t"), fenceChar, fenceLen)
		pos = lineEnd
		if isFence && nc == 0 {
			return pos
		}
		if isFence {
			fenceChar, fenceLen = nc, nl
		}
	}
	return len(src)
}

func feishuExpandToLineStart(src []byte, pos int) int {
	for pos > 0 && src[pos-1] != '\n' {
		pos--
	}
	return pos
}

func feishuExpandToLineEnd(src []byte, pos int) int {
	for pos < len(src) && src[pos] != '\n' {
		pos++
	}
	return pos
}

func feishuTrimTrailingNewlines(src []byte, pos int) int {
	for pos > 0 && (src[pos-1] == '\n' || src[pos-1] == '\r') {
		pos--
	}
	return pos
}

func matchFeishuSpanAtOffset(spans []feishuByteSpan, offset int) (feishuByteSpan, bool) {
	for _, sp := range spans {
		if sp.start == offset {
			return sp, true
		}
	}
	return feishuByteSpan{}, false
}

func consumeFeishuSpanBlock(md string, lines []feishuLineSpan, startIdx int, sp feishuByteSpan, kind feishuMarkdownBlockKind) (feishuMarkdownBlock, int) {
	nextIdx := startIdx + 1
	for nextIdx < len(lines) && lines[nextIdx].start < sp.stop {
		nextIdx++
	}
	stop := min(sp.stop, len(md))
	return feishuMarkdownBlock{
		Kind:  kind,
		Start: sp.start,
		Stop:  stop,
		Text:  strings.TrimRight(md[sp.start:stop], "\n"),
	}, nextIdx
}

func consumeFeishuFencedCodeBlock(md string, lines []feishuLineSpan, startIdx int, fChar byte, fLen int) (feishuMarkdownBlock, int) {
	openLine := lines[startIdx].text
	start := lines[startIdx].start
	endIdx := startIdx
	for j := startIdx + 1; j < len(lines); j++ {
		endIdx = j
		nextChar, _, isClose := scanMarkdownFenceLine(lines[j].text, fChar, fLen)
		if isClose && nextChar == 0 {
			return feishuMarkdownBlock{
				Kind:      feishuBlockKindFencedCode,
				Start:     start,
				Stop:      lines[j].stop,
				Text:      md[start:lines[j].stop],
				FenceChar: fChar,
				FenceLen:  fLen,
				FenceOpen: openLine,
			}, j + 1
		}
	}
	return feishuMarkdownBlock{
		Kind:      feishuBlockKindFencedCode,
		Start:     start,
		Stop:      lines[endIdx].stop,
		Text:      md[start:lines[endIdx].stop],
		FenceChar: fChar,
		FenceLen:  fLen,
		FenceOpen: openLine,
	}, endIdx + 1
}

func parseFeishuAnyATXHeadingLevel(line string) (int, bool) {
	trimmed := strings.TrimLeft(line, " ")
	if len(line)-len(trimmed) > 3 || len(trimmed) < 2 || trimmed[0] != '#' {
		return 0, false
	}
	lvl := 0
	for lvl < len(trimmed) && lvl < 6 && trimmed[lvl] == '#' {
		lvl++
	}
	if lvl == 0 || lvl >= len(trimmed) || (trimmed[lvl] != ' ' && trimmed[lvl] != '\t') {
		return 0, false
	}
	return lvl, true
}

func isFeishuThematicBreakLine(line string) bool {
	trimmed := strings.TrimSpace(line)
	if len(trimmed) < 3 {
		return false
	}
	ch := trimmed[0]
	if ch != '-' && ch != '*' && ch != '_' {
		return false
	}
	count := 0
	for i := range len(trimmed) {
		switch trimmed[i] {
		case ch:
			count++
		case ' ', '\t':
		default:
			return false
		}
	}
	return count >= 3
}

func isFeishuBlockquoteLine(line string) bool {
	trimmed := strings.TrimLeft(line, " ")
	return len(line)-len(trimmed) <= 3 && strings.HasPrefix(trimmed, ">")
}

func isFeishuIndentedCodeLine(line string) bool {
	return strings.HasPrefix(line, "    ") || strings.HasPrefix(line, "\t")
}

func consumeFeishuBlockquote(md string, lines []feishuLineSpan, startIdx int, tableSpans []feishuByteSpan) (feishuMarkdownBlock, int) {
	start := lines[startIdx].start
	endIdx := startIdx
	for j := startIdx + 1; j < len(lines); j++ {
		if strings.TrimSpace(lines[j].text) == "" {
			break
		}
		if _, isTbl := matchFeishuSpanAtOffset(tableSpans, lines[j].start); isTbl {
			break
		}
		if _, _, isFence := scanMarkdownFenceLine(lines[j].text, 0, 0); isFence {
			break
		}
		if !isFeishuBlockquoteLine(lines[j].text) {
			break
		}
		endIdx = j
	}
	return feishuMarkdownBlock{
		Kind:  feishuBlockKindBlockquote,
		Start: start,
		Stop:  lines[endIdx].stop,
		Text:  md[start:lines[endIdx].stop],
	}, endIdx + 1
}

func consumeFeishuIndentedCodeBlock(md string, lines []feishuLineSpan, startIdx int) (feishuMarkdownBlock, int) {
	start := lines[startIdx].start
	endIdx := startIdx
	for j := startIdx + 1; j < len(lines); j++ {
		if strings.TrimSpace(lines[j].text) == "" {
			if j+1 < len(lines) && isFeishuIndentedCodeLine(lines[j+1].text) {
				continue
			}
			break
		}
		if !isFeishuIndentedCodeLine(lines[j].text) {
			break
		}
		endIdx = j
	}
	return feishuMarkdownBlock{
		Kind:  feishuBlockKindIndentedCode,
		Start: start,
		Stop:  lines[endIdx].stop,
		Text:  md[start:lines[endIdx].stop],
	}, endIdx + 1
}

func tryConsumeFeishuRawJSONBlock(md string, lines []feishuLineSpan, startIdx int) (feishuMarkdownBlock, int, bool) {
	first := strings.TrimSpace(lines[startIdx].text)
	if len(first) == 0 || (first[0] != '{' && first[0] != '[') {
		return feishuMarkdownBlock{}, startIdx, false
	}
	if first[0] == '[' && (strings.Contains(first, "](") || strings.Contains(first, "]:")) {
		return feishuMarkdownBlock{}, startIdx, false
	}

	depth := 0
	inString := false
	escaped := false
	start := lines[startIdx].start

	for j := startIdx; j < len(lines); j++ {
		line := lines[j].text
		for k := range len(line) {
			ch := line[k]
			if inString {
				if escaped {
					escaped = false
					continue
				}
				switch ch {
				case '\\':
					escaped = true
				case '"':
					inString = false
				}
				continue
			}
			switch ch {
			case '"':
				inString = true
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth < 0 {
					return feishuMarkdownBlock{}, startIdx, false
				}
			}
		}
		if depth == 0 && !inString {
			candidate := strings.TrimSpace(md[start:lines[j].stop])
			if (strings.HasPrefix(candidate, "{") || strings.HasPrefix(candidate, "[")) && json.Valid([]byte(candidate)) {
				return feishuMarkdownBlock{
					Kind:  feishuBlockKindJSON,
					Start: start,
					Stop:  lines[j].stop,
					Text:  md[start:lines[j].stop],
				}, j + 1, true
			}
			return feishuMarkdownBlock{}, startIdx, false
		}
	}
	return feishuMarkdownBlock{}, startIdx, false
}

func consumeFeishuParagraphBlock(md string, lines []feishuLineSpan, startIdx int, tableSpans, listItemSpans []feishuByteSpan) (feishuMarkdownBlock, int) {
	start := lines[startIdx].start
	endIdx := startIdx
	for j := startIdx + 1; j < len(lines); j++ {
		if strings.TrimSpace(lines[j].text) == "" {
			break
		}
		if _, _, isFence := scanMarkdownFenceLine(lines[j].text, 0, 0); isFence {
			break
		}
		if _, ok := matchFeishuSpanAtOffset(tableSpans, lines[j].start); ok {
			break
		}
		if _, ok := matchFeishuSpanAtOffset(listItemSpans, lines[j].start); ok {
			break
		}
		if _, ok := parseFeishuAnyATXHeadingLevel(lines[j].text); ok {
			break
		}
		if isFeishuThematicBreakLine(lines[j].text) || isFeishuBlockquoteLine(lines[j].text) {
			break
		}
		endIdx = j
	}
	return feishuMarkdownBlock{
		Kind:  feishuBlockKindParagraph,
		Start: start,
		Stop:  lines[endIdx].stop,
		Text:  md[start:lines[endIdx].stop],
	}, endIdx + 1
}

func buildFeishuMarkdownChunkTitle(baseTitle string, partNumber int) string {
	if baseTitle == "" || partNumber <= 1 {
		return baseTitle
	}
	return say.T("%s（续 %d）", baseTitle, partNumber)
}
