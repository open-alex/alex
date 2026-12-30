package hub

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/protocol"
)

func TestReleasesAreReadFromAFileOfSomebodyElse(t *testing.T) {
	h, mac := newerDesk(t)
	mac.answer = func(msg protocol.WireMessage) any {
		if msg.Method == protocol.MethodFindCommit {
			return protocol.CommitPlace{Repository: "/work/site"}
		}
		return nil
	}
	h.cfg.HomeDir = t.TempDir()
	path := filepath.Join(h.cfg.HomeDir, publishingFile)
	shown := func() (items []publishingItem) {
		t.Helper()
		w := webCall(t, h, "GET", "/api/v1/publishing", nil, nil)
		var out struct{ Items []publishingItem }
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != 200 || out.Items == nil {
			t.Fatalf("%d %s %v", w.Code, w.Body, err)
		}
		return out.Items
	}
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if got := shown(); len(got) != 0 {
		t.Fatalf("no file: %+v", got)
	}
	for _, broken := range []string{"", "{", "[]", `{"items":"none"}`, strings.Repeat(" ", publishingBytes) + `{"items":[{"title":"x"}]}`} {
		if write(broken); len(shown()) != 0 {
			t.Fatalf("%.20q is shown", broken)
		}
	}

	commit := strings.Repeat("abc1234567", 4)
	res := chat(t, h, "上线以后核对", map[string]string{"harness": "cc", "cwd": "/work/site"})
	asks(t, h, mac.dispatched(1), map[string]any{"action": "wait", "until": "commit", "commit": commit[:9], "branch": "origin/main", "then": "核对线上版本"})
	raw, _ := json.Marshal(map[string]any{"items": []any{
		map[string]any{"commit": strings.ToUpper(commit), "title": "waited for", "state": "held", "reason": "first\nsecond", "at": "2026-12-30T10:00:00+08:00", "thread_id": "thr_made_up"},
		map[string]any{"commit": strings.Repeat("d", 40), "title": strings.Repeat("长", 900), "state": "exploded", "reason": strings.Repeat("因", 20000), "at": "yesterday", "thread_id": "thr_made_up"},
		map[string]any{"title": 12}, "text", nil, map[string]any{"commit": "../../etc", "state": "live"},
	}})
	write(string(raw))
	got := shown()
	if len(got) != 2 {
		t.Fatalf("%+v", got)
	}
	if it := got[0]; it.Thread != res.ThreadID || it.State != "held" || it.Reason != "first\nsecond" || it.At == "" {
		t.Fatalf("%+v", it)
	}
	if it := got[1]; it.Thread != "" || it.State != "unknown" || it.At != "" || len([]rune(it.Title)) != 201 || len([]rune(it.Reason)) != 8001 {
		t.Fatalf("%q %q %q %d %d", it.Thread, it.State, it.At, len(it.Title), len(it.Reason))
	}

	for name, from := range map[string]func(*http.Request){
		"another device":   func(r *http.Request) { r.RemoteAddr = "192.0.2.5:1234" },
		"no page":          func(r *http.Request) { r.Header.Del("X-Alex-Web") },
		"another site":     func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
		"the command line": func(r *http.Request) { r.Header.Set(fromTheCommandLine, "1") },
	} {
		if w := webCall(t, h, "GET", "/api/v1/publishing", nil, from); w.Code != http.StatusForbidden && w.Code != http.StatusUnauthorized || strings.Contains(w.Body.String(), "waited for") {
			t.Fatalf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	if w := webCall(t, h, "GET", "/api/v1/publishing", nil, viaDomain); w.Code != 200 {
		t.Fatalf("his own site: %d %s", w.Code, w.Body)
	}
}

func TestOpenPagesHearOfAnotherReleaseFile(t *testing.T) {
	h := stagingHub(t)
	h.cfg.HomeDir = t.TempDir()
	events, stop := h.bus.Subscribe()
	defer stop()
	go watchPublishing(t.Context(), h)
	time.Sleep(100 * time.Millisecond) // it has looked once by then
	if err := os.WriteFile(filepath.Join(h.cfg.HomeDir, publishingFile), []byte(`{"items":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for late := time.After(3 * publishingLook); ; {
		select {
		case ev := <-events:
			if ev.Type == "publishing.updated" {
				return
			}
		case <-late:
			t.Fatal("nobody was told")
		}
	}
}
