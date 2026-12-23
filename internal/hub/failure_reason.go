package hub

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"unicode"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// failureReason tells the owner in plain words why something was not done and
// what to do next. An error of ours was written for the owner and has to say
// both itself.
func failureReason(ctx context.Context, h *Hub, err error) string {
	reason := err.Error()
	var refused refusal
	var remote *protocol.WireError
	ours := say.Ours(err) || errors.As(err, &refused) || errors.As(err, &remote) && remote.Ours
	switch {
	case errors.Is(err, context.Canceled):
		reason = say.T("处理到一半被打断了。请再发一次")
	case errors.Is(err, ErrNoCapable):
		reason = say.T("现在没有在线的设备能做这件事。打开一台设备，等它连上后再发一次")
		nodes, _ := h.store.ListNodes(ctx)
		if slices.ContainsFunc(nodes, func(n domain.Node) bool { return h.nodes.IsOnline(n.ID) }) {
			reason = say.T("现在没有在线的设备能做这件事。请到网页看看设备上的助手装好、登录了没有，弄好后再发一次")
		}
	case errors.Is(err, errNodeOffline):
		reason = say.T("设备刚刚断开了。等它重新连上后再发一次")
	// A device from before 2026-12-23 cannot say whose words it sends, only that they are Chinese.
	case !ours && !strings.ContainsFunc(reason, func(r rune) bool { return unicode.Is(unicode.Han, r) }):
		reason = say.T("Alex 内部出错了（%s）。请再发一次，还不行就到网页看看", reason)
	}
	return say.T("%s。", strings.TrimRight(reason, "。."))
}

// notSent answers a message no device could take. Our page shows the answer to
// the owner as it is, other callers check the code in it.
func notSent(h *Hub, r *http.Request, err error) string {
	if r.Header.Get("X-Alex-Web") == "1" && (errors.Is(err, ErrNoCapable) || errors.Is(err, errNodeOffline)) {
		return failureReason(r.Context(), h, err)
	}
	return err.Error()
}
