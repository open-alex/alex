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
)

// A device that cannot read its records must not sign in as one that has none.
func TestADeviceThatCannotReadItsRecordsDoesNotSignIn(t *testing.T) {
	heard := make(chan string, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = c.CloseNow() }()
		_, data, err := c.Read(r.Context())
		if err != nil {
			heard <- ""
			return
		}
		var msg protocol.WireMessage
		_ = json.Unmarshal(data, &msg)
		heard <- msg.Method + string(msg.Params)
	}))
	defer srv.Close()
	d, err := NewDaemon(t.Context(), DaemonConfig{NodeID: "studio", NodeName: "Studio", NodeDir: t.TempDir(), HubWSURL: "ws" + strings.TrimPrefix(srv.URL, "http"), BearerToken: "x"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close(context.Background()) }()
	if _, err := d.journal.db.Exec(`ALTER TABLE outbound_events RENAME TO unreadable`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := d.connectOnce(ctx); err == nil || !strings.Contains(err.Error(), "outbound_events") {
		t.Errorf("does not say what is wrong: %v", err)
	}
	if said := <-heard; said != "" {
		t.Errorf("signed in all the same: %s", said)
	}
	if _, err := d.journal.db.Exec(`ALTER TABLE unreadable RENAME TO outbound_events`); err != nil {
		t.Fatal(err)
	}
	_ = d.connectOnce(ctx)
	if said := <-heard; !strings.HasPrefix(said, protocol.MethodNodeRegister) {
		t.Errorf("does not sign in once its records are back: %q", said)
	}
}
