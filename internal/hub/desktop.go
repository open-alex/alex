package hub

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// desktopWay shows the screen of a device. Once the two ends have met, all that passes here
// is shut, and as soon as they find a way of their own, nothing does.
var desktopWay = way{
	most:  24 << 20, // the device makes no more pictures long before that
	alone: true,
	shut:  say.Errorf("这台设备现在不能用远程桌面"),
	meet: func(ctx context.Context, h *Hub, p *page) (func(bool, []byte) error, func(bool), error) {
		tell := func(ctx context.Context, f protocol.DesktopFrame) error {
			f.Viewer = p.viewer
			return h.nodes.tell(ctx, p.node, protocol.MethodDesktopFrame, f)
		}
		hear := func(text bool, raw []byte) error {
			if text {
				return tell(ctx, protocol.DesktopFrame{Text: raw})
			}
			return tell(ctx, protocol.DesktopFrame{Data: raw})
		}
		gone := func(bool) { _ = tell(context.WithoutCancel(ctx), protocol.DesktopFrame{Leave: true}) }
		return hear, gone, tell(ctx, protocol.DesktopFrame{Start: true})
	},
}

// desktopWrote comes from a device, in the loop that reads its connection.
func (nh *NodeHub) desktopWrote(node domain.NodeID, raw json.RawMessage) {
	var f protocol.DesktopFrame
	if json.Unmarshal(raw, &f) != nil {
		return
	}
	if f.Way != "" {
		nh.stands(node, protocol.WayDesktop, f.Way)
		return
	}
	switch p := nh.relay.to(protocol.WayDesktop, node, f.Viewer); {
	case p == nil:
	case f.Over != "":
		p.end(f.Over)
	case f.Data != nil:
		p.give(relayed{raw: f.Data})
	default:
		p.give(relayed{text: true, raw: f.Text})
	}
}

func desktopRoutes(h *Hub, mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/nodes/{node}/desktop", func(w http.ResponseWriter, r *http.Request) {
		node := domain.NodeID(r.PathValue("node"))
		switch h.nodes.way(node, protocol.WayDesktop) {
		case protocol.WayAsks, protocol.WayDark: // that may be over. The device looks again, and says why if it is not
		default:
			if err := h.nodes.reach(node, protocol.WayDesktop); err != nil {
				unreachable(w, err)
				return
			}
		}
		grant(h, w, pass{way: protocol.WayDesktop, node: node, about: string(node)}, nil)
	})
	// Turned on and off by him, and how the device stands now.
	mux.HandleFunc("POST /api/v1/nodes/{node}/desktop/setup", func(w http.ResponseWriter, r *http.Request) {
		var body protocol.DesktopSetParams
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		node := domain.NodeID(r.PathValue("node"))
		switch h.nodes.way(node, protocol.WayDesktop) {
		case protocol.WayAway:
			unreachable(w, errDeviceAway)
			return
		case protocol.WayOld:
			unreachable(w, errOldDevice)
			return
		}
		raw, err := h.nodes.callRPC(r.Context(), node, protocol.MethodDesktopSet, body, 25*time.Second)
		var stands protocol.DesktopStanding
		if err == nil {
			err = json.Unmarshal(raw, &stands)
		}
		if err != nil {
			status := http.StatusBadGateway
			if errors.Is(err, errNodeOffline) {
				status = http.StatusServiceUnavailable
			}
			http.Error(w, err.Error(), status)
			return
		}
		h.nodes.stands(node, protocol.WayDesktop, stands.Way)
		writeJSON(w, http.StatusOK, stands)
	})
}

// stands takes a device's word for a way that has changed since it registered, and has the
// pages read it again.
func (nh *NodeHub) stands(node domain.NodeID, name, state string) {
	nh.mu.Lock()
	nc := nh.conns[node]
	if nc == nil || state == "" || nc.ways[name] == state {
		nh.mu.Unlock()
		return
	}
	ways := maps.Clone(nc.ways)
	ways[name] = state
	nc.ways = ways
	nh.mu.Unlock()
	if nh.onWays != nil {
		nh.onWays(node)
	}
}
