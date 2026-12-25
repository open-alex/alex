package hub

import (
	"regexp"
	"strings"

	"github.com/open-alex/alex/internal/say"
)

// Feishu writes a number of its own for everybody who is mentioned.
var feishuNumberRe = regexp.MustCompile(`(@_user_\d+|@_all\b)( ?)`)

// withNames puts names in the place of those numbers. An empty name leaves the
// mention out.
func withNames(text string, names map[string]string) string {
	return feishuNumberRe.ReplaceAllStringFunc(text, func(all string) string {
		key := strings.TrimSpace(all)
		name, known := names[key]
		switch {
		case key == "@_all":
			name = "所有人"
		case !known:
			return all
		case name == "":
			return ""
		}
		return "@" + name + strings.TrimPrefix(all, key)
	})
}

// feishuWords is a message in words: what it says, and what else is in it that
// nobody opens for a model that only reads it.
func feishuWords(kind, raw string, names map[string]string) string {
	parts := messageResources("", kind, raw)
	switch kind {
	case "", "text", "interactive":
		return withNames(extractFeishuContentText(kind, raw), names)
	case "post":
		said := extractFeishuContentText(kind, raw)
		if strings.HasPrefix(said, "{") { // pictures and nothing else
			said = ""
		}
		if len(parts) > 0 {
			said += "\n" + notOpened("image", parts)
		}
		return strings.TrimSpace(withNames(said, names))
	}
	return notOpened(kind, parts)
}

// notOpened tells of what a message brings besides words.
func notOpened(kind string, parts []messageResource) string {
	switch kind {
	case "image":
		if len(parts) > 1 {
			return say.T("（%d 张图片，这里看不到）", len(parts))
		}
		return say.T("（一张图片，这里看不到）")
	case "file":
		if len(parts) > 0 && parts[0].Name != "" {
			return say.T("（文件：%s，没有打开）", parts[0].Name)
		}
		return say.T("（一个文件，没有打开）")
	case "audio":
		return say.T("（一段语音，这里听不到）")
	case "media":
		return say.T("（一段视频，这里看不到）")
	case "interactive":
		return say.T("（一张卡片，这里看不到内容）")
	case "system": // somebody joined, and the like
		return ""
	}
	return say.T("（一条这里看不了的消息）")
}
