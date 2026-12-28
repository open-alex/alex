package node

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// The Hub below decodes only what 3.0.1 knew and then sends one request this
// device does not have.
func TestNewDeviceWorksWithOldHubAndRefusesUnknownRequests(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	replies := make(chan protocol.WireMessage, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = c.CloseNow() }()
		for {
			_, data, err := c.Read(ctx)
			if err != nil {
				return
			}
			var msg protocol.WireMessage
			_ = json.Unmarshal(data, &msg)
			if msg.Method != protocol.MethodNodeRegister {
				replies <- msg
				continue
			}
			var old struct {
				ProtocolVersion int                  `json:"protocol_version"`
				NodeName        string               `json:"node_name"`
				Harnesses       []domain.NodeHarness `json:"harnesses"`
			}
			if json.Unmarshal(msg.Params, &old) != nil || old.ProtocolVersion != 1 || old.NodeName != "Studio" {
				t.Errorf("an old Hub cannot read %s", msg.Params)
			}
			for _, frame := range []string{
				`{"jsonrpc":"2.0","id":"` + msg.ID + `","result":{"node_id":"studio","hub_instance_id":"old","protocol_version":1,"last_hub_acked_seq":0}}`,
				`{"jsonrpc":"2.0","method":"hub.notice_without_reply"}`,
				`{"jsonrpc":"2.0","id":"q1","method":"hub.dropped_long_ago","params":{}}`,
				`{"jsonrpc":"2.0","id":"q2","method":"hub.workdir_info","params":{"dir":"/"}}`,
			} {
				if c.Write(ctx, websocket.MessageText, []byte(frame)) != nil {
					return
				}
			}
		}
	}))
	defer srv.Close()
	d, err := NewDaemon(ctx, DaemonConfig{NodeID: "studio", NodeName: "Studio", NodeDir: t.TempDir(), HubWSURL: "ws" + strings.TrimPrefix(srv.URL, "http"), BearerToken: "x"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close(context.Background()) }()
	stop := runTestDaemon(ctx, d)
	defer stop()

	for _, id := range []string{"q1", "q2"} {
		select {
		case msg := <-replies:
			if msg.ID != id {
				t.Fatalf("%s was never answered, got %+v", id, msg)
			}
			if id == "q1" && (msg.Error == nil || msg.Error.Message != "这台设备的版本不支持") {
				t.Fatalf("unknown request answered with %+v", msg)
			}
			if id == "q2" && msg.Error != nil {
				t.Fatalf("a known request failed: %+v", msg.Error)
			}
		case <-ctx.Done():
			t.Fatalf("no answer to %s", id)
		}
	}
	if err := d.WaitConnected(ctx); err != nil {
		t.Fatal(err)
	}
}
