package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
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

// lastWords reads until the Hub ends the connection. Without an error it did not.
func lastWords(t *testing.T, c *websocket.Conn) (said []byte, err error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	for {
		_, data, err := c.Read(ctx)
		if ctx.Err() != nil {
			return said, nil
		} else if err != nil {
			return said, err
		}
		said = data
	}
}

// Removing a device or pairing it anew while it is signing in: what the device
// says about itself is written after that and must not bring its old key back.
func TestRemovingADeviceWhileItSignsInHolds(t *testing.T) {
	h := newTestHub(t)
	for _, change := range []string{`DELETE FROM nodes WHERE id=?`, `UPDATE nodes SET auth_token_hash='another' WHERE id=?`} {
		id := domain.NodeID(fmt.Sprint("studio-", strings.Fields(change)[0]))
		url, token := addDevice(t, h, id)
		c := dial(t, url, string(id), token)
		// The one connection that writes is taken, so the device gets as far as wanting it.
		writer, err := h.store.Writer().Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		waiting := h.store.Writer().Stats().WaitCount
		if err := c.Write(t.Context(), websocket.MessageText, []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":"reg","method":"node.register","params":{"protocol_version":%d}}`, version.ProtocolVersion))); err != nil {
			t.Fatal(err)
		}
		waitForCondition(t, 5*time.Second, func() bool { return h.store.Writer().Stats().WaitCount > waiting }, "the device never signed in")
		if _, err := writer.ExecContext(t.Context(), change, string(id)); err != nil {
			t.Fatal(err)
		}
		_ = writer.Close()
		if data, err := lastWords(t, c); err == nil || h.nodes.IsOnline(id) {
			t.Fatalf("%s: the device stays connected with credentials that no longer count: %s", change, data)
		}
		if n, err := h.store.GetNode(t.Context(), id); err == nil && n.AuthTokenHash == store.HashToken(token) {
			t.Fatalf("%s: the old key is back", change)
		}
	}
}

// The page removes a device that was away when it asked and comes back meanwhile.
func TestADeviceComingBackWhileItIsRemovedIsGone(t *testing.T) {
	h := newTestHub(t)
	for i := range 8 { // which of the two writes first is up to the database
		id := domain.NodeID(fmt.Sprint("studio-", i))
		url, token := addDevice(t, h, id)
		writer, err := h.store.Writer().Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		oneMoreWaits := func() func() bool {
			waiting := h.store.Writer().Stats().WaitCount
			return func() bool { return h.store.Writer().Stats().WaitCount > waiting }
		}
		wait, removed := oneMoreWaits(), make(chan int, 1)
		go func() { removed <- webCall(t, h, http.MethodDelete, "/api/v1/nodes/"+string(id), nil, nil).Code }()
		waitForCondition(t, 5*time.Second, wait, "the removal never started")
		wait = oneMoreWaits()
		c := dial(t, url, string(id), token)
		if err := c.Write(t.Context(), websocket.MessageText, []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":"reg","method":"node.register","params":{"protocol_version":%d}}`, version.ProtocolVersion))); err != nil {
			t.Fatal(err)
		}
		waitForCondition(t, 5*time.Second, wait, "the device never signed in")
		_ = writer.Close()
		said, err := lastWords(t, c)
		if code := <-removed; code != http.StatusOK || err == nil || h.nodes.IsOnline(id) {
			t.Fatalf("round %d: the device was removed (HTTP %d) and stays connected: %s", i, code, said)
		}
		if _, err := h.store.GetNode(t.Context(), id); err == nil {
			t.Fatalf("round %d: the removed device is back in the list", i)
		}
	}
}
