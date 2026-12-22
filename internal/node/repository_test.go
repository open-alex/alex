package node

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/open-alex/alex/internal/collab"
	"github.com/open-alex/alex/internal/protocol"
)

func TestRepositoryScanScope(t *testing.T) {
	ctx := t.Context()
	node := t.TempDir()
	root, _ := filepath.EvalSymlinks(t.TempDir())
	outside := t.TempDir()
	if _, err := scanRepositories(ctx, node, ""); err == nil {
		t.Fatal("missing grant")
	}
	b, _ := json.Marshal([]string{root})
	if err := os.WriteFile(filepath.Join(node, "project-roots.json"), b, 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{outside, filepath.Join(root, ".hidden"), filepath.Join(root, "src", "repo"), filepath.Join(root, "vendor", "third")} {
		if err := exec.CommandContext(ctx, "git", "init", "-q", path).Run(); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(root, "alias")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{outside, filepath.Join(root, "alias"), "/", "."} {
		if _, e := scanRepositories(ctx, node, path); e == nil {
			t.Fatal("invalid path accepted")
		}
	}
	result, e := scanRepositories(ctx, node, "")
	if e != nil || len(result.Paths) != 1 || result.Paths[0] != filepath.Join(root, "src", "repo") {
		t.Fatal(result, e)
	}
}

// Running out of time on a huge directory must reach the page as an answer.
// It must not take the device offline and refuse the next sentence.
func TestTimedOutLookupAnswersAndKeepsDeviceOnline(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	replies := make(chan protocol.WireMessage, 64)
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(replies)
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
			if json.Unmarshal(data, &msg) == nil {
				replies <- msg
			}
		}
	}))
	defer hub.Close()
	c, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(hub.URL, "http"), nil)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.CloseNow() }()

	node := t.TempDir()
	root, _ := filepath.EvalSymlinks(t.TempDir())
	b, _ := json.Marshal([]string{root})
	if err := os.WriteFile(filepath.Join(node, "project-roots.json"), b, 0600); err != nil {
		t.Fatal(err)
	}
	d := &Daemon{cfg: DaemonConfig{NodeDir: node}, dirSlots: make(chan struct{}, 1)}
	late, stop := context.WithDeadline(ctx, time.Now())
	defer stop()
	for _, lookup := range []struct {
		method, params, answer string
		serve                  func(context.Context, *websocket.Conn, protocol.WireMessage)
	}{
		{protocol.MethodRepoScan, `{}`, "目录太大", d.serveRepoScan},
		{protocol.MethodProjectDir, `{}`, "目录太大", d.serveProjectDir},
		{protocol.MethodRepositoryMap, `[{}]`, "扫描超时", d.serveRepositoryMap},
		{collab.Method, `{}`, "无法执行", d.serveNative},
	} {
		for range 10 {
			d.dirSlots <- struct{}{}
			lookup.serve(late, c, protocol.WireMessage{ID: "rpc", Method: lookup.method, Params: json.RawMessage(lookup.params)})
			select {
			case reply, online := <-replies:
				if !online {
					t.Fatal(lookup.method, "took the device offline")
				}
				if said, _ := json.Marshal(reply); !strings.Contains(string(said), lookup.answer) {
					t.Fatal(lookup.method, string(said))
				}
			case <-ctx.Done():
				t.Fatal(lookup.method, "was never answered")
			}
		}
	}
}
