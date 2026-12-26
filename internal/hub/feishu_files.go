package hub

import (
	"cmp"
	"context"
	"regexp"
	"strings"

	gast "github.com/yuin/goldmark/ast"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

var (
	feishuWebLink = regexp.MustCompile(`(?i)^([a-z][a-z0-9+.-]*:|//|#|\?|img_)`)
	feishuAnyLink = regexp.MustCompile(`!?\[([^\]\n]*)\]\([^)\n]*\)`)
)

// onDevice tells whether a link leads to a file next to whoever wrote it. No
// page shows such a file, so from a phone it opens nothing.
func onDevice(link string) bool { return link != "" && !feishuWebLink.MatchString(link) }

// whereFiles says where the files are that an answer links to, or shows without
// Feishu having them.
func whereFiles(ctx context.Context, h *Hub, thread domain.ThreadID, md string, shown map[string]string) string {
	src, found := []byte(md), false
	_ = gast.Walk(parseFeishuGFM(src), func(n gast.Node, entering bool) (gast.WalkStatus, error) {
		link := ""
		switch n := n.(type) {
		case *gast.Link:
			link = string(n.Destination)
		case *gast.Image:
			link = string(n.Destination)
		}
		if found = shown[link] == "" && onDevice(link); found {
			return gast.WalkStop, nil
		}
		return gast.WalkContinue, nil
	})
	if !found {
		return ""
	}
	sess, err := h.store.GetLatestSessionByThread(ctx, thread)
	if err != nil {
		return ""
	}
	device, dir := nodeLabel(ctx, h, sess.NodeID), cmp.Or(sess.WorktreePath, sess.CWD)
	if dir == "" || dir == "." {
		return say.T("文件在设备「%s」上。", device)
	}
	return say.T("文件在设备「%s」的 `%s` 里。", device, feishuSanitizeInlineCode(dir))
}

// feishuPreview is the beginning of a text as a notification shows it, which
// knows no Markdown.
func feishuPreview(md string, runes int) string {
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
	return feishuTruncatePlain(stripFeishuInlineMarkdown(strings.Join(out, " ")), runes)
}
