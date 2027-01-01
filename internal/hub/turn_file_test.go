package hub

import (
	"bytes"
	"mime"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/protocol"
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
	hand := realDevice(t, h)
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
	if at, err := http.ParseTime(w.Header().Get("Last-Modified")); err != nil || time.Since(at) > 10*time.Second || at.After(time.Now()) {
		t.Errorf("written at %s, %v", at, err)
	}
	// What a file is called need not tell that it is a picture.
	if err := os.WriteFile(filepath.Join(work, "图"), []byte(pngStart), 0o600); err != nil {
		t.Fatal(err)
	}
	if kind := getFile(t, h, sid, "图", nil).Header().Get("Content-Type"); kind != "image/png" {
		t.Error(kind)
	}
	// A page that has it asks whether that is still it. It hears so only where it would get it.
	have := func(r *http.Request) { r.Header.Set("If-None-Match", w.Header().Get("ETag")) }
	if w := getFile(t, h, sid, "./从零装修手册.html", have); w.Code != http.StatusNotModified || w.Body.Len() > 0 {
		t.Errorf("unchanged: %d, %d bytes", w.Code, w.Body.Len())
	}
	if w := getFile(t, h, sid, "./从零装修手册.html", func(r *http.Request) { have(r); r.RemoteAddr = "192.0.2.2:5000" }); w.Code != http.StatusForbidden {
		t.Errorf("unchanged, for another machine: %d", w.Code)
	}
	if w := getFile(t, h, sid, "/etc/hosts", have); w.Code != http.StatusConflict {
		t.Errorf("unchanged, from elsewhere: %d", w.Code)
	}
	made[0]++
	if err := os.WriteFile(filepath.Join(work, "从零装修手册.html"), made, 0o600); err != nil {
		t.Fatal(err)
	}
	if w := getFile(t, h, sid, "./从零装修手册.html", have); w.Code != 200 || !bytes.Equal(w.Body.Bytes(), made) {
		t.Errorf("written anew: %d, %d bytes", w.Code, w.Body.Len())
	}
	which := func(paths []string, edit func(*http.Request)) *httptest.ResponseRecorder {
		return webCall(t, h, "POST", "/api/v1/sessions/"+string(sid)+"/files", map[string]any{"paths": paths}, edit)
	}
	if w := which([]string{"从零装修手册.html", "npm run build", "/etc/hosts", "没有.html"}, nil); w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"there":["从零装修手册.html"]}` {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	if w := which(slices.Repeat([]string{"a"}, 201), nil); w.Code != http.StatusBadRequest {
		t.Errorf("too many at once: %d", w.Code)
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
		if w := which([]string{"从零装修手册.html"}, edit); w.Code != http.StatusForbidden {
			t.Errorf("%s, which are there: %d", who, w.Code)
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
	// Not asked is not turned down: the page goes on showing what it has.
	if w := getFile(t, h, sent.SessionID, "a.html", nil); w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "不在线") {
		t.Errorf("a device that is off: %d %s", w.Code, w.Body)
	}
}

// changing is a reader for whom the file is written anew after the first piece.
type changing struct {
	*httptest.ResponseRecorder
	change func()
}

func (c *changing) Write(b []byte) (int, error) {
	defer c.change()
	return c.ResponseRecorder.Write(b)
}

// A service is started in "/", or where Alex keeps its data. What a conversation
// about no directory makes there cannot be written or not be handed out, so it
// has a place of its own, and keeps to it.
func TestATurnAboutNoDirectoryHasAPlaceForWhatItMakes(t *testing.T) {
	h := newTestHub(t)
	home := t.TempDir()
	own := filepath.Join(home, "nodes", "local")
	for _, dir := range []string{own, filepath.Join(home, "knowledge")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	hand := realDevice(t, h, func(c *node.DaemonConfig) { c.NodeDir = own })
	turn := func(tid domain.ThreadID, model string) (domain.ThreadID, protocol.AdapterStartRequest) {
		t.Helper()
		res := mustSend(t, h, map[string]any{"thread_id": tid, "prompt": "做一份装修手册", "harness": "fake", "model": model})
		req := <-hand.asked
		for _, ev := range []protocol.AdapterEvent{{Kind: "started", CLISessionID: "native-" + string(req.SessionID)}, {Kind: "completed"}} {
			ev.SessionID = req.SessionID
			hand.events <- ev
		}
		waitForCondition(t, 5*time.Second, func() bool { return h.AtRest(t.Context(), res.ThreadID) }, "the turn to end")
		return res.ThreadID, req
	}

	was, _ := os.Getwd()
	chosen, req := turn("", "one")
	if req.CWD != was {
		t.Errorf("started by hand in %s, it worked in %s", was, req.CWD)
	}
	var tid domain.ThreadID
	for _, at := range []string{filepath.Join(home, "knowledge"), "/"} {
		t.Chdir(at)
		if tid, req = turn("", "one"); req.CWD != filepath.Join(own, "work", string(tid)) || req.ScopeRoots[0] != req.CWD {
			t.Fatalf("started in %s, it worked in %s %v", at, req.CWD, req.ScopeRoots)
		}
	}
	// A conversation stays where it began, with the executor's own one or another.
	for _, model := range []string{"one", "two"} {
		if _, req = turn(chosen, model); (req.ResumeRef != "") != (model == "one") || req.CWD != was {
			t.Errorf("%s went on with %q in %s", model, req.ResumeRef, req.CWD)
		}
	}
	t.Chdir(was)
	for _, model := range []string{"one", "two"} {
		if _, req = turn(tid, model); (req.ResumeRef != "") != (model == "one") || req.CWD != filepath.Join(own, "work", string(tid)) {
			t.Errorf("%s went on with %q in %s", model, req.ResumeRef, req.CWD)
		}
	}

	made := filepath.Join(req.CWD, "手册.html")
	write := func(b byte) {
		if err := os.WriteFile(made, bytes.Repeat([]byte{b}, 5<<20), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write('a')
	if w := getFile(t, h, req.SessionID, "./手册.html", nil); w.Code != 200 || w.Body.Len() != 5<<20 {
		t.Fatalf("%d, %d bytes: %.200s", w.Code, w.Body.Len(), w.Body)
	}
	// It is written anew while it is on its way. Half of each is no file.
	r := httptest.NewRequest("GET", "http://127.0.0.1:9740/api/v1/sessions/"+string(req.SessionID)+"/file?path=./"+url.QueryEscape("手册.html"), nil)
	r.RemoteAddr = "127.0.0.1:12345"
	r.Header.Set("X-Alex-Web", "1")
	defer func() {
		if recover() != http.ErrAbortHandler {
			t.Error("two versions were put together")
		}
	}()
	h.Handler().ServeHTTP(&changing{httptest.NewRecorder(), func() { write('b') }}, r)
}
