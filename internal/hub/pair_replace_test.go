package hub

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/coder/websocket"

	"github.com/open-alex/alex/internal/version"
)

// A code pairs the device it was made for. It takes the place of a known device
// only when the owner chose that, and never while that device is connected.
func TestPairingCodeTakesNoOtherDevicesPlace(t *testing.T) {
	h := newTestHub(t)
	url, token := addDevice(t, h, "laptop")
	known, err := h.store.GetNode(t.Context(), "laptop")
	if err != nil {
		t.Fatal(err)
	}
	pair := func(path, body string) (status int, code string) {
		t.Helper()
		w := webCall(t, h, http.MethodPost, "/api/v1/nodes/pair"+path, json.RawMessage(body), nil)
		var out struct {
			Code string `json:"pairing_token"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out.Code
	}
	exchange := func(code, id, name string) int {
		t.Helper()
		status, _ := pair("/exchange", fmt.Sprintf(`{"pairing_token":%q,"node_id":%q,"node_name":%q}`, code, id, name))
		return status
	}
	replaced := func() bool {
		t.Helper()
		n, err := h.store.GetNode(t.Context(), "laptop")
		if err != nil {
			t.Fatal(err)
		}
		return n.AuthTokenHash != known.AuthTokenHash
	}
	online := func() *websocket.Conn {
		t.Helper()
		c, reply := signIn(t, url, "laptop", token, fmt.Sprintf(`{"protocol_version":%d}`, version.ProtocolVersion))
		if reply.Error != nil {
			t.Fatal(reply.Error)
		}
		return c
	}

	online()
	_, guest := pair("/tokens", `{"node_name":"guest","node_id":"guest"}`)
	for _, as := range [][2]string{{"laptop", known.Name}, {"laptop", "guest"}, {"laptop", ""}, {"guest", known.Name}} {
		if status := exchange(guest, as[0], as[1]); status != http.StatusConflict {
			t.Errorf("a code for guest was taken from %v: %d", as, status)
		}
	}
	if status, _ := pair("/tokens", fmt.Sprintf(`{"node_name":%q,"replace":true}`, known.Name)); status != http.StatusConflict {
		t.Errorf("made a code against a device that is connected: %d", status)
	}
	if status, _ := pair("", fmt.Sprintf(`{"name":%q,"replace":true}`, known.Name)); status != http.StatusConflict {
		t.Errorf("replaced a device that is connected: %d", status)
	}
	if replaced() || !h.nodes.IsOnline("laptop") {
		t.Fatal("the laptop lost its place")
	}
	if status := exchange(guest, "guest", "guest"); status != http.StatusOK {
		t.Fatalf("the guest cannot come in with its own code: %d", status)
	}

	h.nodes.DisconnectNode("laptop")
	for _, body := range []string{fmt.Sprintf(`{"node_name":%q}`, known.Name), `{"node_name":"another","node_id":"laptop"}`} {
		if status, _ := pair("/tokens", body); status != http.StatusConflict {
			t.Errorf("made a code against a device nobody asked to replace, %s: %d", body, status)
		}
	}
	if status, _ := pair("", fmt.Sprintf(`{"name":%q}`, known.Name)); status != http.StatusConflict || replaced() {
		t.Errorf("replaced a device nobody asked to replace: %d", status)
	}
	_, code := pair("/tokens", fmt.Sprintf(`{"node_name":%q,"node_id":"laptop","replace":true}`, known.Name))
	online()
	if status := exchange(code, "laptop", known.Name); status != http.StatusConflict || replaced() {
		t.Errorf("replaced a device that came back: %d", status)
	}
	h.nodes.DisconnectNode("laptop")
	if status := exchange(code, "laptop", known.Name); status != http.StatusOK || !replaced() {
		t.Errorf("the owner's choice does nothing: %d", status)
	}

	// Another device took the name while the code was on its way.
	_, late := pair("/tokens", `{"node_name":"late"}`)
	if status, _ := pair("", `{"name":"late"}`); status != http.StatusOK {
		t.Fatal(status)
	}
	if status := exchange(late, "late", "late"); status != http.StatusConflict {
		t.Errorf("an old code replaced a device that came after it: %d", status)
	}
}
