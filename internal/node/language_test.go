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

	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// Each request is answered in the language it came with. The device inside the
// Hub's own process leaves the choice to the Hub.
func TestDeviceSpeaksWhatTheHubAsksFor(t *testing.T) {
	defer say.Use("")
	for _, inHub := range []bool{false, true} {
		checkDeviceLanguage(t, inHub)
	}
}

func checkDeviceLanguage(t *testing.T, inHub bool) {
	t.Helper()
	say.Use("")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	replies := make(chan protocol.WireMessage, 3)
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
			for _, frame := range []string{
				`{"id":"` + msg.ID + `","result":{"node_id":"studio","protocol_version":1}}`,
				`{"id":"one","method":"hub.not_here"}`,
				`{"id":"two","method":"hub.not_here","language":"en"}`,
				`{"id":"three","method":"hub.not_here"}`,
			} {
				_ = c.Write(ctx, websocket.MessageText, []byte(frame))
			}
		}
	}))
	defer srv.Close()
	d, err := NewDaemon(ctx, DaemonConfig{NodeID: "studio", NodeName: "Studio", NodeDir: t.TempDir(), HubWSURL: "ws" + strings.TrimPrefix(srv.URL, "http"), BearerToken: "x", InHub: inHub})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close(context.Background()) }()
	stop := runTestDaemon(ctx, d)
	defer stop()
	for _, id := range []string{"one", "two", "three"} {
		want := "这台设备的版本不支持"
		if id == "two" && !inHub {
			want = "The version on this device does not support this"
		}
		select {
		case msg := <-replies:
			if msg.ID != id || msg.Error == nil || msg.Error.Message != want || !msg.Error.Ours {
				t.Errorf("in the Hub %v, %s: %+v", inHub, id, msg.Error)
			}
		case <-ctx.Done():
			t.Fatalf("no answer to %s", id)
		}
	}
}
