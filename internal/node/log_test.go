package node

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/open-alex/alex/internal/protocol"
)

// Close waits for device jobs, not the reconnect loop. Stop and join Run
// before returning from a test that shares the package logger with the next one.
func runTestDaemon(parent context.Context, d *Daemon) func() {
	ctx, cancel := context.WithCancel(parent)
	var loop sync.WaitGroup
	loop.Go(func() { _ = d.Run(ctx) })
	return func() { cancel(); loop.Wait() }
}

// The log is read the next morning, next to the Hub's, to learn when the device was gone.
func TestEveryLineOfTheDeviceLogHasItsTime(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = c.CloseNow() }()
		var msg protocol.WireMessage
		if wsjson.Read(r.Context(), c, &msg) != nil {
			return
		}
		reply := protocol.WireMessage{ID: msg.ID}
		switch calls.Add(1) {
		case 1:
			reply.Error = &protocol.WireError{Code: -32602, Message: "protocol_version mismatch: node=1 hub=2"}
		case 2:
			reply.Error = &protocol.WireError{Code: -32000, Message: "not now"}
		default:
			reply.Result, _ = json.Marshal(protocol.NodeRegisterResult{NodeID: "nod_mac"})
		}
		_ = wsjson.Write(r.Context(), c, reply)
		_, _, _ = c.Read(r.Context())
	}))
	defer srv.Close()

	d, err := NewDaemon(t.Context(), DaemonConfig{NodeName: "mac", NodeDir: t.TempDir(), HubWSURL: "ws" + strings.TrimPrefix(srv.URL, "http")})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close(t.Context()) }()
	read, write := io.Pipe()
	previous := Log.Writer()
	Log.SetOutput(write)
	defer Log.SetOutput(previous)
	stop := runTestDaemon(t.Context(), d)
	defer stop()
	// A failing assertion can leave Run blocked writing another line.
	defer func() { _ = read.Close() }()

	stamped := regexp.MustCompile(`^\d{4}/\d\d/\d\d \d\d:\d\d:\d\d alex node "mac" `)
	buf := make([]byte, 4096)
	for _, want := range []string{"cannot talk to this Hub", "was refused: ", "disconnected", "connected"} {
		n, err := read.Read(buf)
		if err != nil {
			t.Fatal(err)
		}
		if line := string(buf[:n]); !stamped.MatchString(line) || !strings.Contains(line, want) {
			t.Fatalf("want %q with its time, got %q", want, line)
		}
	}
}
