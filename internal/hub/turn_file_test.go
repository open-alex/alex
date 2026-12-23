package hub

import (
	"bytes"
	"mime"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

func getFile(t *testing.T, h *Hub, sid domain.SessionID, path string, edit func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	return webCall(t, h, "GET", "/api/v1/sessions/"+string(sid)+"/file?path="+url.QueryEscape(path), nil, edit)
}

// A file an executor made on another device reaches the owner whole and under its
// own name, after the turn is over, and nobody else. The device program is the
// real one.
func TestTheOwnerCanHaveTheFileATurnMade(t *testing.T) {
	h := newTestHub(t)
	id := domain.NodeID("nod_mac")
	if err := h.store.UpsertNode(t.Context(), domain.Node{ID: id, Name: "mac", AuthTokenHash: store.HashToken("t"), Status: domain.NodeOffline}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(h.nodes.ServeWS))
	defer srv.Close()
	hand := &handAdapter{events: make(chan protocol.AdapterEvent, 16), started: make(chan domain.SessionID, 1)}
	d, err := node.NewDaemon(t.Context(), node.DaemonConfig{NodeID: string(id), NodeName: "mac", NodeDir: t.TempDir(), BearerToken: "t",
		HubWSURL: "ws" + strings.TrimPrefix(srv.URL, "http"), Harnesses: []domain.NodeHarness{{Harness: domain.HarnessFake, Status: "ready"}},
		Adapters: map[domain.HarnessKind]protocol.HarnessAdapter{domain.HarnessFake: hand}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close(t.Context()) }()
	go func() { _ = d.Run(t.Context()) }()
	if err := d.WaitConnected(t.Context()); err != nil {
		t.Fatal(err)
	}

	work := t.TempDir()
	sent := chat(t, h, "做一份装修手册", map[string]string{"cwd": work})
	sid := <-hand.started
	made := bytes.Repeat([]byte("从零装修\n"), 400_000) // comes over in several pieces
	if err := os.WriteFile(filepath.Join(work, "从零装修手册.html"), made, 0o600); err != nil {
		t.Fatal(err)
	}
	hand.events <- protocol.AdapterEvent{SessionID: sid, Kind: "started", CLISessionID: "native"}
	hand.events <- protocol.AdapterEvent{SessionID: sid, Kind: "message", Text: "做好了：[手册](./从零装修手册.html)"}
	hand.events <- protocol.AdapterEvent{SessionID: sid, Kind: "completed"}
	waitForCondition(t, 5*time.Second, func() bool { return openThread(t, h, sent.ThreadID).Session.Status == domain.SessionCompleted }, "the turn to end")

	w := getFile(t, h, sid, "./从零装修手册.html", nil)
	if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), made) {
		t.Fatalf("%d, %d bytes of %d: %.200s", w.Code, w.Body.Len(), len(made), w.Body)
	}
	how, with, err := mime.ParseMediaType(w.Header().Get("Content-Disposition"))
	if err != nil || how != "attachment" || with["filename"] != "从零装修手册.html" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("%v %v", w.Header(), err)
	}
	for path, want := range map[string]string{"./没有.html": "设备上没有这个文件", "/etc/hosts": "这个文件不在允许取用的目录里"} {
		if w := getFile(t, h, sid, path, nil); w.Code != http.StatusConflict || !strings.HasPrefix(w.Body.String(), want) {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
	}
	if w := getFile(t, h, "ses_none", "./从零装修手册.html", nil); w.Code != http.StatusNotFound {
		t.Errorf("no such turn: %d", w.Code)
	}
	for who, edit := range map[string]func(*http.Request){
		"another machine": func(r *http.Request) { r.RemoteAddr = "192.0.2.2:5000" },
		"another page":    func(r *http.Request) { r.Header.Del("X-Alex-Web") },
	} {
		if w := getFile(t, h, sid, "./从零装修手册.html", edit); w.Code != http.StatusForbidden {
			t.Errorf("%s: %d", who, w.Code)
		}
	}
}

func TestWhyAFileCannotBeHad(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	sent := chat(t, h, "做一份手册", nil)
	mac.dispatched(1)
	if w := getFile(t, h, sent.SessionID, "a.html", nil); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "更新") {
		t.Errorf("a device with an older Alex: %d %s", w.Code, w.Body)
	}
	mac.drop()
	waitForCondition(t, 5*time.Second, func() bool { return !h.nodes.IsOnline(mac.id) }, "the device to be gone")
	if w := getFile(t, h, sent.SessionID, "a.html", nil); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "不在线") {
		t.Errorf("a device that is off: %d %s", w.Code, w.Body)
	}
}
