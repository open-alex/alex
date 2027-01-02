package hub

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// consentRoutes shows the owner what the system of a device lets Alex do, and has it ask him
// there for what is missing.
func consentRoutes(h *Hub, mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/nodes/{node}/consents", func(w http.ResponseWriter, r *http.Request) {
		var body protocol.ConsentsParams
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		node := domain.NodeID(r.PathValue("node"))
		switch h.nodes.way(node, protocol.WayConsents) {
		case protocol.WayAway:
			unreachable(w, errDeviceAway)
			return
		case protocol.WayOld:
			unreachable(w, errOldDevice)
			return
		}
		raw, err := h.nodes.callRPC(r.Context(), node, protocol.MethodConsents, body, 40*time.Second)
		var has protocol.Consents
		if err == nil {
			err = json.Unmarshal(raw, &has)
		}
		if err != nil {
			status := http.StatusBadGateway
			if errors.Is(err, errNodeOffline) {
				status = http.StatusServiceUnavailable
			}
			http.Error(w, err.Error(), status)
			return
		}
		h.nodes.stands(node, protocol.WayDesktop, has.Desktop)
		writeJSON(w, http.StatusOK, has)
	})
}
