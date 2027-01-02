package hub

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// The import of the owner's own sign-ins. Everything that names a site or holds a cookie
// stays on his devices: the Hub only carries a box between them that it cannot open. See
// package browser. These pages are for his own browser alone (ownerSettingsPage).
const (
	listPatience = 20 * time.Second
	takePatience = 3 * time.Minute // his browser may ask him to allow reading it
)

// onDevice runs a method on a device that has a browser, and says plainly when it is old,
// offline or closed rather than letting a raw error through.
func (h *Hub) onDevice(r *http.Request, node domain.NodeID, method string, params, into any, patience time.Duration) error {
	if err := h.nodes.reach(node, protocol.WayBrowser); err != nil {
		return err
	}
	raw, err := h.nodes.callRPC(r.Context(), node, method, params, patience)
	if err != nil {
		return err
	}
	if into == nil {
		return nil
	}
	return json.Unmarshal(raw, into)
}

// httpImportError turns what a device said into a page the owner can read.
func httpImportError(w http.ResponseWriter, err error) {
	code := http.StatusBadGateway
	if errors.Is(err, errOldDevice) || errors.Is(err, errNodeOffline) || errors.Is(err, errDeviceAway) {
		code = http.StatusConflict
	}
	http.Error(w, err.Error(), code)
}

func browserImportRoutes(h *Hub, mux *http.ServeMux) {
	// The browsers the owner has on a device, and of whom each keeps something.
	mux.HandleFunc("GET /api/v1/devices/{device}/browser/sources", func(w http.ResponseWriter, r *http.Request) {
		if !h.ownerWorkspace(r) || !h.ownerBrowserRequest(r) {
			http.Error(w, say.T("仅限本人"), http.StatusForbidden)
			return
		}
		var got json.RawMessage
		if err := h.onDevice(r, domain.NodeID(r.PathValue("device")), protocol.MethodBrowserSources, struct{}{}, &got, listPatience); err != nil {
			httpImportError(w, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, json.RawMessage(got))
	})
	mux.HandleFunc("GET /api/v1/devices/{device}/browser/sites", func(w http.ResponseWriter, r *http.Request) {
		if !h.ownerWorkspace(r) || !h.ownerBrowserRequest(r) {
			http.Error(w, say.T("仅限本人"), http.StatusForbidden)
			return
		}
		var got json.RawMessage
		if err := h.onDevice(r, domain.NodeID(r.PathValue("device")), protocol.MethodBrowserSites, protocol.BrowserSitesParams{Source: r.URL.Query().Get("source")}, &got, listPatience); err != nil {
			httpImportError(w, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, json.RawMessage(got))
	})
	mux.HandleFunc("POST /api/v1/threads/{thread}/browser/import", func(w http.ResponseWriter, r *http.Request) {
		last, err := h.store.GetLatestSessionByThread(r.Context(), domain.ThreadID(r.PathValue("thread")))
		if err != nil {
			http.Error(w, say.T("这条对话还没有开始，没有可以导入的浏览器"), http.StatusConflict)
			return
		}
		bringSignIns(h, w, r, last.NodeID)
	})
	mux.HandleFunc("POST /api/v1/devices/{device}/browser/import", func(w http.ResponseWriter, r *http.Request) {
		bringSignIns(h, w, r, domain.NodeID(r.PathValue("device")))
	})
}

// bringSignIns brings what he chose from a browser of his, on any of his devices, into the
// one that Alex has on this one. The box is made where it lands and filled where it comes
// from, so the Hub passes on only what it cannot read.
func bringSignIns(h *Hub, w http.ResponseWriter, r *http.Request, into domain.NodeID) {
	var in struct {
		From domain.NodeID   `json:"from"`
		Want json.RawMessage `json:"want"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in) != nil || in.From == "" || len(in.Want) == 0 {
		http.Error(w, say.T("没有说从哪里导入什么"), http.StatusBadRequest)
		return
	}
	var key, sealed protocol.BrowserTakeResult
	if err := h.onDevice(r, into, protocol.MethodBrowserKey, struct{}{}, &key, listPatience); err != nil {
		httpImportError(w, err)
		return
	}
	if err := h.onDevice(r, in.From, protocol.MethodBrowserTake, protocol.BrowserTakeParams{Want: in.Want, To: key.Sealed}, &sealed, takePatience); err != nil {
		httpImportError(w, err)
		return
	}
	var brought json.RawMessage
	if err := h.onDevice(r, into, protocol.MethodBrowserBring, protocol.BrowserBringParams{Key: key.Sealed, Sealed: sealed.Sealed}, &brought, listPatience); err != nil {
		httpImportError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, brought)
}
