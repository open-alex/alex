package feishu

import (
	"regexp"
	"strings"
)

var (
	feishuWebLink = regexp.MustCompile(`(?i)^([a-z][a-z0-9+.-]*:|//|#|\?|img_)`)
	AnyLink       = regexp.MustCompile(`!?\[([^\]\n]*)\]\([^)\n]*\)`)
)

// OnDevice tells whether a link leads to a file next to whoever wrote it. No
// page shows such a file, so from a phone it opens nothing.
func OnDevice(link string) bool { return link != "" && !feishuWebLink.MatchString(link) }

// Preview is the beginning of a text as a notification shows it, which
// knows no Markdown.
func Preview(md string, runes int) string {
	var out []string
	for line := range strings.SplitSeq(md, "\n") {
		if strings.Trim(line, "|-: \t") == "" {
			continue // nothing, or the rule under the head of a table
		}
		line = strings.TrimLeft(line, "#> \t")
		if strings.HasPrefix(line, "|") {
			line = strings.Join(strings.FieldsFunc(line, func(r rune) bool { return r == '|' }), " ")
		}
		out = append(out, strings.TrimSpace(line))
	}
	return TruncatePlain(stripFeishuInlineMarkdown(strings.Join(out, " ")), runes)
}
