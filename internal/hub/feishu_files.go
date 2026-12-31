package hub

import (
	"cmp"
	"context"

	gast "github.com/yuin/goldmark/ast"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/say"
)

// whereFiles says where the files are that an answer links to.
func whereFiles(ctx context.Context, h *Hub, thread domain.ThreadID, md string) string {
	src, found := []byte(md), false
	_ = gast.Walk(feishu.ParseGFM(src), func(n gast.Node, entering bool) (gast.WalkStatus, error) {
		if link, ok := n.(*gast.Link); ok && entering && feishu.OnDevice(string(link.Destination)) {
			found = true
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
	return say.T("文件在设备「%s」的 `%s` 里。", device, feishu.SanitizeInlineCode(dir))
}
