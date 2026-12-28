package node

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/open-alex/alex/internal/protocol"
)

// After a night in a bag the device may be on another network. Its old connection
// takes whatever is written to it for many minutes and leads nowhere.
func TestDeviceLooksForItsHubWhenItGoesQuiet(t *testing.T) {
	arrived := make(chan time.Time, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = c.CloseNow() }()
		began := time.Now()
		arrived <- began
		for {
			var msg protocol.WireMessage
			if wsjson.Read(r.Context(), c, &msg) != nil {
				return
			}
			switch {
			case msg.Method == protocol.MethodNodeRegister:
				result, _ := json.Marshal(protocol.NodeRegisterResult{NodeID: "nod_mac"})
				_ = wsjson.Write(r.Context(), c, protocol.WireMessage{ID: msg.ID, Result: result})
			case msg.ID != "" && time.Since(began) < time.Second: // what every Hub since 3.0.0 does
				_ = wsjson.Write(r.Context(), c, protocol.WireMessage{ID: msg.ID, Result: json.RawMessage(`{"ok":true}`)})
			}
		}
	}))
	defer srv.Close()
	d, err := NewDaemon(t.Context(), DaemonConfig{NodeName: "mac", NodeDir: t.TempDir(), HubWSURL: "ws" + strings.TrimPrefix(srv.URL, "http")})
	if err != nil {
		t.Fatal(err)
	}
	d.beat, d.silence = 50*time.Millisecond, 400*time.Millisecond
	defer func() { _ = d.Close(t.Context()) }()
	stop := runTestDaemon(t.Context(), d)
	defer stop()

	first := <-arrived
	select {
	case again := <-arrived:
		if stayed := again.Sub(first); stayed < time.Second {
			t.Fatalf("left a Hub that still answered after %s", stayed)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("still waiting on a connection that nobody answers")
	}
}
