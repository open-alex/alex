package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/version"
)

// For tests that supply a device directly, without the registration handshake.
func (nh *NodeHub) attachConn(nodeID domain.NodeID, nc *nodeConn) {
	nc.since = nh.clock()
	nh.mu.Lock()
	defer nh.mu.Unlock()
	if old := nh.conns[nodeID]; old != nil && old != nc {
		_ = old.conn.CloseNow()
	}
	nh.conns[nodeID] = nc
}

// The browser can send as soon as /status counts the device. Hold the writer
// so registration cannot finish while we check both discovery and dispatch.
func TestDeviceOnlineOnlyAfterCatalogCommit(t *testing.T) {
	for _, mode := range []string{"ready", "cancelled", "write failure"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()
			h := newTestHub(t)
			if _, _, err := h.EnsureDefaults(ctx); err != nil {
				t.Fatal(err)
			}
			checkOnline := func(want int) {
				t.Helper()
				status := webCall(t, h, http.MethodGet, "/api/v1/status", nil, nil)
				var summary struct {
					Online *int `json:"nodes_online"`
				}
				if status.Code != http.StatusOK || json.Unmarshal(status.Body.Bytes(), &summary) != nil || summary.Online == nil || *summary.Online != want {
					t.Fatalf("expected %d online, got %s", want, status.Body)
				}
			}
			const id domain.NodeID = "studio"
			url, token := addDevice(t, h, id)
			c := dial(t, url, string(id), token)
			w, err := h.store.Writer().Conn(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = w.Close() }()
			before := h.store.Writer().Stats().WaitCount
			catalog := []domain.NodeHarness{{Harness: domain.HarnessFake, Status: "ready"}}
			if mode == "write failure" {
				if _, err = w.ExecContext(ctx, "CREATE TRIGGER unavailable BEFORE INSERT ON node_harnesses BEGIN SELECT RAISE(ABORT, 'catalog unavailable'); END"); err != nil {
					t.Fatal(err)
				}
			}
			p, _ := json.Marshal(protocol.NodeRegisterParams{ProtocolVersion: version.ProtocolVersion, NodeName: "Studio", Harnesses: catalog})
			frame, _ := json.Marshal(protocol.WireMessage{ID: "reg", Method: protocol.MethodNodeRegister, Params: p})
			if err := c.Write(ctx, websocket.MessageText, frame); err != nil {
				t.Fatal(err)
			}
			waitForCondition(t, 4*time.Second, func() bool { return h.store.Writer().Stats().WaitCount > before }, "waiting to save the catalog")
			if h.nodes.IsOnline(id) || len(h.nodes.connected()) != 0 || h.nodes.conn(id) != nil {
				t.Error("device was advertised while its executors were still missing")
			}
			checkOnline(0)
			if !h.nodes.hasConnection(id) {
				t.Fatal("registering device lost its replacement protection")
			}
			if mode == "cancelled" {
				go func() { h.nodes.DisconnectNode(id) }()
				waitForCondition(t, 4*time.Second, func() bool { return !h.nodes.hasConnection(id) }, "device to be removed before catalog commit")
			}
			if err = w.Close(); err != nil {
				t.Fatal(err)
			}
			if mode == "ready" {
				waitForCondition(t, 4*time.Second, func() bool { return h.nodes.IsOnline(id) }, "device to become available")
				// Dispatch before the client reads either frame.
				first := protocol.DispatchCommandParams{Harness: domain.HarnessFake}
				if err := h.nodes.sendMethod(ctx, id, "first", protocol.MethodDispatchCommand, first); err != nil {
					t.Fatal(err)
				}
			}
			_, reply, err := c.Read(ctx)
			if mode != "ready" {
				if err == nil || ctx.Err() != nil || h.nodes.IsOnline(id) {
					t.Errorf("unexpected registration %q: %v", reply, err)
				}
				waitForCondition(t, 4*time.Second, func() bool { return !h.nodes.hasConnection(id) }, "registration to be cleared")
				checkOnline(0)
				return
			}
			var ack protocol.WireMessage
			if err != nil || json.Unmarshal(reply, &ack) != nil || ack.ID != "reg" || ack.Error != nil || len(ack.Result) == 0 {
				t.Fatalf("registration: %q %v", reply, err)
			}
			checkOnline(1)
			_, payload, err := c.Read(ctx)
			var command protocol.WireMessage
			if err != nil || json.Unmarshal(payload, &command) != nil || command.ID != "first" || command.Method != protocol.MethodDispatchCommand {
				t.Fatalf("first command after registration: %q %v", payload, err)
			}
			selected, err := h.nodes.SelectNode(ctx, id, domain.HarnessFake, nil, nil)
			if err != nil || selected.ID != id {
				t.Fatalf("first dispatch after registration: %v", err)
			}
		})
	}
}
