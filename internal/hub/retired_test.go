package hub

import (
	"net/http"
	"testing"
)

// These only kept a list or handed a page back. No page, command, chat or device used them.
func TestAddressesNobodyUsesAreGone(t *testing.T) {
	h := newTestHub(t)
	for _, call := range [][3]string{ // what changes something is refused before anybody looks for it, see doors
		{"GET", "/api/v1/plugins", ""},
		{"POST", "/api/v1/plugins/install", `{"id":"helper","version":"1.0.0"}`},
		{"POST", "/api/v1/plugins/helper/invoke", `{"tool_name":"summarize"}`},
		{"POST", "/api/v1/previews", `{"title":"report","body":"<p>ok</p>"}`},
	} {
		if w := peerCall(h, call[0], call[1], call[2], loopbackPeer, asOwner); w.Code != map[string]int{"GET": http.StatusNotFound, "POST": http.StatusMethodNotAllowed}[call[0]] {
			t.Errorf("%s %s still answers %d: %s", call[0], call[1], w.Code, w.Body)
		}
	}
}
