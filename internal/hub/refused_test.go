package hub

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/coder/websocket"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/version"
)

func dial(t *testing.T, url, id, token string) *websocket.Conn {
	t.Helper()
	c, resp, err := websocket.Dial(t.Context(), url, &websocket.DialOptions{HTTPHeader: http.Header{
		"Authorization": {"Bearer " + token}, "X-Alex-Node-ID": {id},
	}})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.CloseNow() })
	return c
}

// signIn registers with the given parameters and returns the reply.
func signIn(t *testing.T, url, id, token, params string) (*websocket.Conn, protocol.WireMessage) {
	t.Helper()
	c := dial(t, url, id, token)
	return c, register(t, c, params)
}

func register(t *testing.T, c *websocket.Conn, params string) protocol.WireMessage {
	t.Helper()
	if err := c.Write(t.Context(), websocket.MessageText, []byte(`{"jsonrpc":"2.0","id":"reg","method":"node.register","params":`+params+`}`)); err != nil {
		t.Fatal(err)
	}
	_, data, err := c.Read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var msg protocol.WireMessage
	if err := json.Unmarshal(data, &msg); err != nil || msg.ID != "reg" {
		t.Fatalf("unexpected reply %s: %v", data, err)
	}
	return msg
}

func deviceText(t *testing.T, h *Hub, id domain.NodeID) (status, refused, ver string) {
	t.Helper()
	w := webCall(t, h, http.MethodGet, "/api/v1/nodes/"+string(id), nil, nil)
	var body struct {
		Node struct{ Status, Refused, Version string } `json:"node"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	return body.Node.Status, body.Node.Refused, body.Node.Version
}

func TestDevicePageSaysWhyVersionsCannotTalk(t *testing.T) {
	h := newTestHub(t)
	const id = domain.NodeID("studio")
	url, token := addDevice(t, h, id)
	changes, stop := h.bus.Subscribe()
	defer stop()

	for _, tc := range []struct {
		name, params, want, version string
	}{
		{"older", `{"node_name":"Studio"}`, "这台设备上的 Alex 版本太旧，和这里连不上。在那台电脑上更新并重新启动 Alex 就能连上", ""},
		{"newer", fmt.Sprintf(`{"node_name":"Studio","protocol_version":%d,"version":"9.0.0","commit":"abc"}`, version.ProtocolVersion+1), "这台设备上的 Alex 版本比这里新，连不上。把这里的 Alex 更新到同一版，设备会自己连回来", "9.0.0"},
	} {
		_, reply := signIn(t, url, string(id), token, tc.params)
		if reply.Error == nil || !strings.Contains(reply.Error.Message, "protocol_version mismatch") {
			t.Fatalf("%s: the Hub took a device it cannot talk to: %+v", tc.name, reply)
		}
		if status, refused, v := deviceText(t, h, id); status != "offline" || refused != tc.want || v != tc.version {
			t.Fatalf("%s: device is shown as %s %q %q", tc.name, status, refused, v)
		}
	}

	// The page is told of both, and never that the device is back.
	for range 2 {
		if on := (<-changes).Payload.(map[string]any)["online"]; on != false {
			t.Fatalf("a refused device was announced as online: %v", on)
		}
	}
	signIn(t, url, string(id), token, fmt.Sprintf(`{"node_name":"Studio","protocol_version":%d,"version":"9.0.0","commit":"abc"}`, version.ProtocolVersion+1))
	if len(changes) != 0 {
		t.Fatal("a device that keeps trying makes the pages reload each time")
	}

	c, reply := signIn(t, url, string(id), token, fmt.Sprintf(`{"node_name":"Studio","protocol_version":%d,"version":"3.0.1"}`, version.ProtocolVersion))
	if reply.Error != nil {
		t.Fatalf("a device of the same version was refused: %+v", reply.Error)
	}
	if status, refused, _ := deviceText(t, h, id); status != "online" || refused != "" {
		t.Fatalf("device is shown as %s %q", status, refused)
	}

	// Another copy with the same credentials does not push the working one out.
	signIn(t, url, string(id), token, `{"node_name":"Studio"}`)
	if status, refused, _ := deviceText(t, h, id); status != "online" || refused != "" {
		t.Fatalf("an outdated copy took the place of the device: %s %q", status, refused)
	}
	_ = c.Close(websocket.StatusNormalClosure, "stop")
}

// A connection that was let in and has not registered yet is not cut off when
// the device is removed or paired anew, so it is asked again when it registers.
func TestOpenConnectionOfARemovedDeviceIsNotTaken(t *testing.T) {
	h := newTestHub(t)
	for _, removed := range []bool{true, false} {
		id := domain.NodeID(fmt.Sprint("studio-", removed))
		url, token := addDevice(t, h, id)
		c := dial(t, url, string(id), token)
		err := h.store.UpdateNodeAuthTokenHash(t.Context(), id, "another")
		if removed {
			err = h.store.DeleteNode(t.Context(), id)
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Write(t.Context(), websocket.MessageText, []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":"reg","method":"node.register","params":{"protocol_version":%d}}`, version.ProtocolVersion))); err != nil {
			t.Fatal(err)
		}
		if _, data, err := c.Read(t.Context()); err == nil || h.nodes.IsOnline(id) {
			t.Fatalf("removed=%v: taken with credentials that no longer count: %s", removed, data)
		}
	}
}

func TestDevicePageSaysItsCredentialsAreNotKnown(t *testing.T) {
	h := newTestHub(t)
	const id = domain.NodeID("studio")
	url, token := addDevice(t, h, id)
	changes, stop := h.bus.Subscribe()
	defer stop()
	try := func(token string) {
		t.Helper()
		c, resp, err := websocket.Dial(t.Context(), url, &websocket.DialOptions{HTTPHeader: http.Header{
			"Authorization": {"Bearer " + token}, "X-Alex-Node-Name": {"Studio"},
		}})
		if err == nil {
			_ = c.CloseNow()
			t.Fatal("taken with credentials nobody gave out")
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatal(resp.Status)
		}
	}
	try("from-another-life")
	if status, refused, _ := deviceText(t, h, id); status != "offline" || refused != "Alex 不认这台设备带来的凭据，连不上。点「配对设备」填同一个名字，再到那台电脑上运行给出的命令" {
		t.Fatalf("device is shown as %s %q", status, refused)
	}
	<-changes
	try("from-another-life")
	if len(changes) != 0 {
		t.Fatal("a device that keeps trying makes the pages reload each time")
	}
	signIn(t, url, string(id), token, fmt.Sprintf(`{"node_name":"Studio","protocol_version":%d}`, version.ProtocolVersion))
	try("from-another-life")
	if status, refused, _ := deviceText(t, h, id); status != "online" || refused != "" {
		t.Fatalf("a stranger changed how the device is shown: %s %q", status, refused)
	}
}
