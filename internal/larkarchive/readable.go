package larkarchive

import (
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"
)

// Shown is what a person reads in a message. Kind is empty for plain words,
// everything else in Text is Markdown.
type Shown struct {
	Kind, Text string
	Cut        bool // the rest was never kept
}

const (
	cardMark = "[卡片]"
	postMark = "[富文本]"
)

// The labels the source puts before what is not plain words.
var kinds = map[string]string{
	cardMark: "card", postMark: "post", "[图片]": "image", "[文件]": "file", "[视频]": "video", "[语音]": "audio",
	"[表情包]": "sticker", "[合并转发]": "forward", "[位置]": "place", "[系统消息]": "system", "[名片]": "person",
	"[群分享]": "group", "[分享日程]": "event", "[日历]": "event", "[红包]": "gift", "[视频会议]": "meeting", "[邮件]": "mail",
}

var (
	innerNumbers = regexp.MustCompile(`\s*\(?\b(?:imageKey|stickerId|key|chatId|userId|type)=[^\s),]*\)?|<openCardContent \d+字节>`)
	fileSize     = regexp.MustCompile(`\s*\([^()]*?(\d+)字节[^()]*\)$`)
	forwarded    = regexp.MustCompile(`^  (\d+): (.*)$`)
	anImage      = regexp.MustCompile(`!\[([^\]\n]*)\]\([^)\n]*\)`)
	aLink        = regexp.MustCompile(`\[([^\]\n]*)\]\(([^)\s]*)[^)\n]*\)`)
	atSomebody   = regexp.MustCompile(`(?s)<at\b[^>]*>(.*?)</at>|<at\b[^>]*/?>`)
	aBreak       = regexp.MustCompile(`<br\s*/?>`)
	aTag         = regexp.MustCompile(`</?(?:font|text_tag|number_tag|link|person|raw|a)\b[^>]*>`)
	manyLines    = regexp.MustCompile(`\n{3,}`)
)

// Readable turns what was kept of a message into what a person can read. It
// also takes the cards that were cut off in the middle when they were kept.
// called names a sender by its number, and may know nothing.
func Readable(text string, called func(string) string) Shown {
	label, rest := "", text
	if end := strings.Index(text, "]"); strings.HasPrefix(text, "[") && end > 0 {
		if kinds[text[:end+1]] != "" {
			label, rest = text[:end+1], strings.TrimSpace(text[end+1:])
		}
	}
	out := Shown{Kind: kinds[label], Text: rest}
	switch out.Kind {
	case "":
		out.Text = text
	case "card":
		out.Text, out.Cut = card(rest)
		out.Text = breaks(safe(innerNumbers.ReplaceAllString(out.Text, "")))
	case "post":
		out.Text = breaks(safe(rest))
	case "forward":
		lines := strings.Split(rest, "\n")
		for i, line := range lines {
			m := forwarded.FindStringSubmatch(line)
			if m == nil {
				lines[i] = plain(line)
				continue
			}
			who := ""
			if called != nil {
				who = called(m[1])
			}
			said := Readable(m[2], called)
			if said.Kind != "" && said.Text == "" {
				said.Text = strings.SplitAfter(m[2], "]")[0]
			} else if said.Kind == "" {
				said.Text = plain(said.Text)
			}
			if who != "" {
				said.Text = "**" + plain(who) + "**：" + said.Text
			}
			lines[i] = "- " + strings.ReplaceAll(said.Text, "\n", "\n  ")
		}
		out.Text = strings.Join(lines, "\n")
		// A list needs a line of its own before it.
		out.Text = strings.Replace(out.Text, "\n- ", "\n\n- ", 1)
	case "file", "video":
		if m := fileSize.FindStringSubmatch(rest); m != nil {
			var n float64
			_, _ = fmt.Sscan(m[1], &n)
			size := fmt.Sprintf("%.0f KB", max(1, n/1024))
			if n >= 1<<20 {
				size = fmt.Sprintf("%.1f MB", n/(1<<20))
			}
			rest = fileSize.ReplaceAllString(rest, "") + " · " + size
		}
		out.Text = plain(strings.TrimPrefix(strings.TrimSpace(rest), "· "))
	case "image":
		out.Text = ""
	default:
		out.Text = plain(strings.Trim(innerNumbers.ReplaceAllString(rest, ""), " ,"))
	}
	out.Text = strings.TrimSpace(manyLines.ReplaceAllString(out.Text, "\n\n"))
	return out
}

// Flat keeps the words of a card instead of how it is built.
func Flat(text string) string {
	if !strings.HasPrefix(text, cardMark) {
		return text
	}
	body, cut := card(strings.TrimSpace(text[len(cardMark):]))
	if cut {
		body += "\n\n…"
	}
	return strings.TrimSpace(cardMark + " " + body)
}

func card(rest string) (string, bool) {
	at := strings.Index(rest, "{\"")
	if at < 0 {
		return rest, false
	}
	tree, whole := partly(rest[at:])
	root, ok := tree.(map[string]any)
	if ok && whole {
		ok = false
		for _, k := range []string{"schema", "config", "header", "body", "elements", "i18n_elements", "card_link"} {
			if _, has := root[k]; has {
				ok = true
			}
		}
	}
	if !ok {
		return rest, false // words that happen to have a brace in them
	}
	title := strings.TrimSpace(rest[:at])
	blocks := []string{}
	if title != "" {
		blocks = append(blocks, "**"+plain(title)+"**")
	}
	if head, ok := root["header"].(map[string]any); ok {
		head = open(head)
		for i, part := range []any{head["title"], head["subtitle"]} {
			words := strings.TrimSpace(inline(part))
			if words == "" || strings.Contains(plain(title), words) {
				continue
			}
			if i == 0 {
				words = "**" + words + "**"
			}
			blocks = append(blocks, words)
		}
	}
	for _, k := range []string{"body", "elements", "i18n_elements"} {
		if words := strings.TrimSpace(block(root[k])); words != "" {
			blocks = append(blocks, words)
		}
	}
	return strings.Join(blocks, "\n\n"), !whole
}

// partly reads as much of a JSON value as there is.
func partly(raw string) (any, bool) {
	inside, escaped := false, 0
	for i := 0; i < len(raw); i++ {
		switch {
		case inside && raw[i] == '\\':
			escaped = i
			i++
		case raw[i] == '"':
			inside = !inside
		}
	}
	whole := true
	if inside {
		whole = false
		if at := strings.LastIndex(raw, `\`); at >= 0 && at == escaped && (at == len(raw)-1 || raw[at+1] == 'u' && len(raw)-at < 6) {
			raw = raw[:at]
		}
		raw += `"`
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	v, err := value(dec, 0)
	return v, whole && err == nil
}

func value(dec *json.Decoder, deep int) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	d, ok := tok.(json.Delim)
	if !ok {
		return tok, nil
	}
	if deep > 60 {
		return nil, io.ErrUnexpectedEOF
	}
	if d == '[' {
		list := []any{}
		for dec.More() {
			v, err := value(dec, deep+1)
			if v != nil {
				list = append(list, v)
			}
			if err != nil {
				return list, err
			}
		}
		_, err = dec.Token()
		return list, err
	}
	m := map[string]any{}
	for dec.More() {
		k, err := dec.Token()
		if err != nil {
			return m, err
		}
		v, err := value(dec, deep+1)
		if name, ok := k.(string); ok && v != nil {
			m[name] = v
		}
		if err != nil {
			return m, err
		}
	}
	_, err = dec.Token()
	return m, err
}

// Feishu hands a card on either as it was written or with every part in a
// "property" of its own.
func open(m map[string]any) map[string]any {
	inner, ok := m["property"].(map[string]any)
	if !ok {
		return m
	}
	out := map[string]any{}
	for k, v := range inner {
		out[k] = v
	}
	for k, v := range m {
		if k != "property" {
			out[k] = v
		}
	}
	return out
}

func text(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case json.Number:
		return v.String()
	}
	return ""
}

func each(v any) []any {
	switch v := v.(type) {
	case []any:
		return v
	case nil:
		return nil
	}
	return []any{v}
}

// block gives parts that stand below each other.
func block(v any) string {
	if list, ok := v.([]any); ok {
		out, buttons := []string{}, []string{}
		flush := func() {
			if len(buttons) > 0 {
				out, buttons = append(out, strings.Join(buttons, "  ")), nil
			}
		}
		for _, it := range list {
			words := strings.TrimSpace(block(it))
			if words == "" {
				continue
			}
			if m, ok := it.(map[string]any); ok && m["tag"] == "button" {
				buttons = append(buttons, words)
				continue
			}
			flush()
			out = append(out, words)
		}
		flush()
		return strings.Join(out, "\n\n")
	}
	m, ok := v.(map[string]any)
	if !ok {
		return plain(text(v))
	}
	m = open(m)
	switch tag := text(m["tag"]); tag {
	case "hr":
		return "---"
	case "div", "note", "person_list":
		parts := []string{}
		for _, k := range []string{"text", "elements", "persons"} {
			if words := strings.TrimSpace(inline(m[k])); words != "" {
				parts = append(parts, words)
			}
		}
		for _, f := range each(m["fields"]) {
			if words := strings.TrimSpace(inline(f)); words != "" {
				parts = append(parts, words)
			}
		}
		if extra := strings.TrimSpace(block(m["extra"])); extra != "" {
			parts = append(parts, extra)
		}
		return strings.Join(parts, "\n")
	case "column_set":
		cells, oneLine := []string{}, true
		for _, c := range each(m["columns"]) {
			if words := strings.TrimSpace(block(c)); words != "" {
				cells = append(cells, words)
				oneLine = oneLine && !strings.Contains(words, "\n") && len([]rune(words)) <= 60
			}
		}
		if oneLine {
			return strings.Join(cells, " · ")
		}
		return strings.Join(cells, "\n\n")
	case "collapsible_panel":
		head, _ := m["header"].(map[string]any)
		title := strings.TrimSpace(inline(open(head)["title"]))
		if title != "" {
			title = "**" + strings.Trim(title, "*") + "**\n\n"
		}
		return title + block(m["elements"])
	case "table":
		return table(m)
	case "chart":
		return strings.TrimSpace("[图表] " + plain(text(m["title"])))
	case "list":
		lines := []string{}
		for i, it := range each(m["items"]) {
			item, _ := it.(map[string]any)
			mark := "- "
			if item["type"] == "ol" || m["type"] == "ol" {
				mark = fmt.Sprintf("%d. ", i+1)
			}
			level, _ := item["level"].(json.Number)
			n, _ := level.Int64()
			lines = append(lines, strings.Repeat("   ", int(min(max(n, 0), 6)))+mark+strings.TrimSpace(inline(item["elements"])))
		}
		return strings.Join(lines, "\n")
	case "heading":
		return "**" + strings.TrimSpace(inline(firstOf(m, "content", "elements"))) + "**"
	case "blockquote":
		return "> " + strings.ReplaceAll(strings.TrimSpace(inline(firstOf(m, "content", "elements"))), "\n", "\n> ")
	case "code_block":
		code := text(m["content"])
		for _, line := range each(m["contents"]) {
			l, _ := line.(map[string]any)
			for _, c := range each(l["contents"]) {
				part, _ := c.(map[string]any)
				code += text(part["content"])
			}
		}
		return "```\n" + strings.ReplaceAll(strings.TrimRight(code, "\n"), "```", "'''") + "\n```"
	case "", "column", "form", "interactive_container", "action", "actions", "body", "repeat":
		for _, k := range []string{"elements", "actions", "zh_cn", "zh-CN", "en_us"} {
			if words := block(m[k]); words != "" {
				return words
			}
		}
		if tag == "" {
			return inline(m)
		}
		return ""
	}
	return inline(m)
}

func firstOf(m map[string]any, names ...string) any {
	for _, k := range names {
		if v, ok := m[k]; ok && v != "" {
			return v
		}
	}
	return nil
}

// inline gives parts that stand in one line.
func inline(v any) string {
	if list, ok := v.([]any); ok {
		out := ""
		for _, it := range list {
			if m, ok := it.(map[string]any); ok && open(m)["tag"] == "list" {
				out += "\n" + block(it) + "\n"
				continue
			}
			out += inline(it)
		}
		return out
	}
	m, ok := v.(map[string]any)
	if !ok {
		return plain(text(v))
	}
	m = open(m)
	words := text(m["content"])
	switch text(m["tag"]) {
	case "markdown", "lark_md", "markdown_v1":
		if words != "" {
			return words
		}
		return inline(firstOf(m, "elements", "fallback"))
	case "br":
		return "\n"
	case "hr":
		return "\n\n---\n\n"
	case "img", "img_combination", "custom_icon", "avatar":
		if text(m["tag"]) != "img" && text(m["tag"]) != "img_combination" {
			return ""
		}
		if alt := strings.TrimSpace(inline(m["alt"])); alt != "" {
			return "[图片：" + alt + "]"
		}
		return "[图片]"
	case "standard_icon":
		return ""
	case "button", "link", "a":
		label := strings.TrimSpace(inline(firstOf(m, "text", "content", "elements")))
		to := webAddress(m)
		if to == "" {
			if label != "" && m["tag"] == "button" {
				return "「" + label + "」"
			}
			return label
		}
		return "[" + firstWord(label, "打开链接") + "](" + to + ")"
	case "at", "person":
		return "@" + firstWord(strings.TrimPrefix(strings.TrimSpace(plain(firstWord(words, text(firstOf(m, "user_name", "name"))))), "@"), "有人")
	case "at_all":
		return "@所有人"
	case "code_span":
		return "`" + strings.ReplaceAll(words, "`", "'") + "`"
	case "emoji":
		return "[" + firstWord(text(firstOf(m, "emoji", "key")), "表情") + "]"
	case "input", "select_static", "multi_select_static", "select_person", "multi_select_person", "overflow", "date_picker", "picker_time", "picker_datetime", "checker", "select_img":
		if label := strings.TrimSpace(inline(firstOf(m, "label", "text", "placeholder"))); label != "" {
			return "「" + label + "」"
		}
		return ""
	}
	if words != "" {
		words = plain(words)
		style, _ := m["textStyle"].(map[string]any)
		for _, a := range each(style["attributes"]) {
			if a == "bold" && strings.TrimSpace(words) == words {
				words = "**" + words + "**"
			}
		}
		return words
	}
	return inline(firstOf(m, "text", "elements", "title"))
}

func firstWord(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func webAddress(m map[string]any) string {
	places := []any{m["url"], m["href"], m["multi_url"], m["default_url"]}
	for _, b := range append(each(m["behaviors"]), each(m["actions"])...) {
		if one, ok := b.(map[string]any); ok {
			one = open(one)
			places = append(places, one["default_url"], one["url"], one["action"])
		}
	}
	for _, p := range places {
		if inner, ok := p.(map[string]any); ok {
			p = firstOf(inner, "url", "default_url", "pc_url")
		}
		if to := text(p); strings.HasPrefix(to, "https://") || strings.HasPrefix(to, "http://") {
			return strings.NewReplacer("(", "%28", ")", "%29", " ", "%20", "\n", "").Replace(to)
		}
	}
	return ""
}

func table(m map[string]any) string {
	var names, heads []string
	for _, c := range each(m["columns"]) {
		col, _ := c.(map[string]any)
		col = open(col)
		if name := text(col["name"]); name != "" {
			names = append(names, name)
			heads = append(heads, plain(firstWord(text(firstOf(col, "display_name", "displayName")), name)))
		}
	}
	if len(names) == 0 {
		return ""
	}
	cell := func(s string) string {
		return strings.NewReplacer("\n", " ", `\|`, `\|`, "|", `\|`).Replace(strings.TrimSpace(s))
	}
	line := func(cells []string) string { return "| " + strings.Join(cells, " | ") + " |" }
	lines := []string{line(heads), "|" + strings.Repeat(" --- |", len(heads))}
	rows := each(m["rows"])
	for i, r := range rows {
		if i == 20 {
			break
		}
		row, _ := r.(map[string]any)
		cells := make([]string, len(names))
		for j, name := range names {
			v := row[name]
			if data, ok := v.(map[string]any); ok && data["data"] != nil {
				v = data["data"]
			}
			cells[j] = cell(inline(v))
		}
		lines = append(lines, line(cells))
	}
	out := strings.Join(lines, "\n")
	if len(rows) > 20 {
		out += fmt.Sprintf("\n\n共 %d 行，只列前 20 行", len(rows))
	}
	return out
}

var marks = strings.NewReplacer(`\`, `\\`, "*", `\*`, "_", `\_`, "`", "\\`", "[", `\[`, "]", `\]`, "<", `\<`, "#", `\#`, "~", `\~`, "|", `\|`)

func plain(s string) string { return marks.Replace(s) }

// What somebody else wrote loads nothing and leads nowhere but to the web.
func safe(md string) string {
	md = atSomebody.ReplaceAllStringFunc(md, func(s string) string {
		m := atSomebody.FindStringSubmatch(s)
		if strings.Contains(s, `id=all`) || strings.Contains(s, `id="all"`) {
			return "@所有人"
		}
		return "@" + firstWord(strings.TrimPrefix(strings.TrimSpace(m[1]), "@"), "有人")
	})
	md = aTag.ReplaceAllString(aBreak.ReplaceAllString(md, "\n"), "")
	md = anImage.ReplaceAllStringFunc(md, func(s string) string {
		if alt := strings.TrimSpace(anImage.FindStringSubmatch(s)[1]); alt != "" {
			return "［图片：" + alt + "］"
		}
		return "［图片］"
	})
	return aLink.ReplaceAllStringFunc(md, func(s string) string {
		m := aLink.FindStringSubmatch(s)
		if strings.HasPrefix(m[2], "https://") || strings.HasPrefix(m[2], "http://") {
			return s
		}
		return m[1]
	})
}

// Feishu starts a new line where one was typed, Markdown only after an empty one.
func breaks(md string) string {
	lines := strings.Split(md, "\n")
	code := false
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			code = !code
		}
		if !code && i+1 < len(lines) && strings.TrimSpace(line) != "" && strings.TrimSpace(lines[i+1]) != "" && !strings.HasPrefix(line, "|") && !strings.HasPrefix(strings.TrimSpace(line), "```") {
			lines[i] = strings.TrimRight(line, " ") + "  "
		}
	}
	return strings.Join(lines, "\n")
}
