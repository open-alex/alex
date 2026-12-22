package hub

import (
	"context"
	"errors"
	"slices"
	"strings"
	"unicode"

	"github.com/open-alex/alex/internal/domain"
)

// failureReason tells the owner in plain words why something was not done and
// what to do next. An error in Chinese was written for the owner and has to say
// both itself.
func failureReason(ctx context.Context, h *Hub, err error) string {
	reason := err.Error()
	switch {
	case errors.Is(err, context.Canceled):
		reason = "处理到一半被打断了。请再发一次"
	case errors.Is(err, ErrNoCapable):
		reason = "现在没有在线的设备能做这件事。打开一台设备，等它连上后再发一次"
		nodes, _ := h.store.ListNodes(ctx)
		if slices.ContainsFunc(nodes, func(n domain.Node) bool { return h.nodes.IsOnline(n.ID) }) {
			reason = "现在没有在线的设备能做这件事。请到网页看看设备上的助手装好、登录了没有，弄好后再发一次"
		}
	case errors.Is(err, errNodeOffline):
		reason = "设备刚刚断开了。等它重新连上后再发一次"
	case !strings.ContainsFunc(reason, func(r rune) bool { return unicode.Is(unicode.Han, r) }):
		reason = "Alex 内部出错了（" + reason + "）。请再发一次，还不行就到网页看看"
	}
	return strings.TrimRight(reason, "。") + "。"
}
