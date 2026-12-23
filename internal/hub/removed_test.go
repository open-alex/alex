package hub

import (
	"context"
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

// The same for a device that is there and reports which executors it has.
func TestRemovingADeviceWhileItReportsItsExecutorsHolds(t *testing.T) {
	h := newTestHub(t)
	for _, change := range []string{`DELETE FROM nodes WHERE id=?`, `UPDATE nodes SET auth_token_hash='another' WHERE id=?`} {
		id := domain.NodeID(fmt.Sprint("studio-", strings.Fields(change)[0]))
		url, token := addDevice(t, h, id)
		c, _ := signIn(t, url, string(id), token, fmt.Sprintf(`{"protocol_version":%d}`, version.ProtocolVersion))
		writer, err := h.store.Writer().Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		waiting := h.store.Writer().Stats().WaitCount
		if err := c.Write(t.Context(), websocket.MessageText, []byte(`{"jsonrpc":"2.0","method":"`+protocol.MethodNodeHarnesses+`","params":{"harnesses":[{"harness":"cc","installed":true}]}}`)); err != nil {
			t.Fatal(err)
		}
		waitForCondition(t, 5*time.Second, func() bool { return h.store.Writer().Stats().WaitCount > waiting }, "the report never came")
		if _, err := writer.ExecContext(t.Context(), change, string(id)); err != nil {
			t.Fatal(err)
		}
		_ = writer.Close()
		// Once it answers the next message, the report before it has been dealt with.
		if err := c.Write(t.Context(), websocket.MessageText, []byte(`{"jsonrpc":"2.0","id":"beat","method":"node.heartbeat","params":{}}`)); err != nil {
			t.Fatal(err)
		}
		for said := ""; !strings.Contains(said, `"id":"beat"`); {
			_, data, err := c.Read(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			said = string(data)
		}
		if n, err := h.store.GetNode(t.Context(), id); err == nil && n.AuthTokenHash == store.HashToken(token) {
			t.Fatalf("%s: the device is back with its old key", change)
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
