package hub

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// browserWay shows the browser of a device beside a conversation. Several pages can look at
// it at once.
var browserWay = way{
	most: 32 << 20, // far more than a device sends before a page has drawn it
	shut: say.Errorf("这台设备没有开放浏览器"),
	meet: func(ctx context.Context, h *Hub, p *page) (func(bool, []byte) error, func(bool), error) {
		tell := func(ctx context.Context, f protocol.BrowserFrame) error {
			f.Viewer = p.viewer
			return h.nodes.tell(ctx, p.node, protocol.MethodBrowserFrame, f)
		}
		hear := func(text bool, raw []byte) error {
			if !text || !json.Valid(raw) {
				return nil
			}
			return tell(ctx, protocol.BrowserFrame{Text: raw})
		}
		gone := func(bool) { _ = tell(context.WithoutCancel(ctx), protocol.BrowserFrame{Leave: true}) }
		return hear, gone, tell(ctx, protocol.BrowserFrame{Thread: domain.ThreadID(p.about)})
	},
}

// browserWrote comes from a device, in the loop that reads its connection.
func browserWrote(r *switchboard, node domain.NodeID, raw json.RawMessage) {
	var f protocol.BrowserFrame
	if json.Unmarshal(raw, &f) != nil {
		return
	}
	switch p := r.to(protocol.WayBrowser, node, f.Viewer); {
	case p == nil:
	case f.Over != "":
		p.end(f.Over)
	case f.Data != nil:
		p.give(relayed{raw: f.Data})
	default:
		p.give(relayed{text: true, raw: f.Text})
	}
}

func browserRoutes(h *Hub, mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/threads/{thread}/browser", func(w http.ResponseWriter, r *http.Request) {
		thread := domain.ThreadID(r.PathValue("thread"))
		last, err := h.store.GetLatestSessionByThread(r.Context(), thread)
		if err != nil {
			http.Error(w, say.T("这条对话还没有开始，没有可以看的浏览器"), http.StatusConflict)
			return
		}
		if err = h.nodes.reach(last.NodeID, protocol.WayBrowser); err != nil {
			unreachable(w, err)
			return
		}
		grant(h, w, pass{way: protocol.WayBrowser, node: last.NodeID, about: string(thread)}, nil)
	})
	// The same browser without a conversation: these tabs are of the device itself.
	mux.HandleFunc("POST /api/v1/devices/{device}/browser", func(w http.ResponseWriter, r *http.Request) {
		node := domain.NodeID(r.PathValue("device"))
		if err := h.nodes.reach(node, protocol.WayBrowser); err != nil {
			unreachable(w, err)
			return
		}
		grant(h, w, pass{way: protocol.WayBrowser, node: node, about: ofTheDevice}, nil)
	})
}

// ofTheDevice stands where the browser of a device wants to hear whose tabs to show.
const ofTheDevice = "device"
