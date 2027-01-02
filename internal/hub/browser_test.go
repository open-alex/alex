package hub

import (
	"net/http"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/protocol"
)

// He may sign in to Alex in the browser that agents use. What an agent then does there
// must not count as done by him.
func TestTheBrowserOfAgentsOnlyLooksAtAlex(t *testing.T) {
	h, cmds := ownerSite(t)
	inBrowser := func(r *http.Request) {
		viaDomain(r)
		r.Header.Set("User-Agent", "Mozilla/5.0 Chrome/159.0.0.0 Safari/537.36 "+protocol.BrowserMark)
	}
	if w := webCall(t, h, "GET", "/api/v1/threads", nil, inBrowser); w.Code != 200 {
		t.Fatalf("he sees nothing there: %d %s", w.Code, w.Body)
	}
	said := map[string]string{"prompt": "看看"}
	for path, body := range map[string]any{
		"/api/v1/chat/send":                said,
		"/api/v1/approvals/none/resolve":   map[string]string{"decision": "approve"},
		"/api/v1/threads/thr_none/browser": nil,
	} {
		if w := webCall(t, h, "POST", path, body, inBrowser); w.Code != http.StatusForbidden && w.Code != http.StatusMethodNotAllowed {
			t.Errorf("POST %s: %d %s", path, w.Code, w.Body)
		}
	}
	if w := webCall(t, h, "PATCH", "/api/v1/config", map[string]string{"default_permission": "full"}, inBrowser); w.Code != http.StatusForbidden {
		t.Errorf("settings: %d %s", w.Code, w.Body)
	}
	// The same from his own browser.
	speak(t, h, "/api/v1/chat/send", said, viaDomain)
	nextDispatch(t, cmds)
}

func TestWhoMayLookIntoABrowser(t *testing.T) {
	b, now := newBrowsers(), time.Now()
	pass := func() string {
		ticket, err := b.pass("thr_a", "nod_a", now)
		if err != nil {
			t.Fatal(err)
		}
		return ticket
	}
	if _, ok := b.enter("thr_b", pass(), now); ok {
		t.Error("a ticket opened another conversation")
	}
	if _, ok := b.enter("thr_a", pass(), now.Add(time.Hour)); ok {
		t.Error("a ticket opened long after")
	}
	ticket := pass()
	page, ok := b.enter("thr_a", ticket, now)
	if !ok {
		t.Fatal("a good ticket did not open")
	}
	if _, ok := b.enter("thr_a", ticket, now); ok {
		t.Error("a ticket opened twice")
	}
	frame := []byte(`{"viewer":"` + page.viewer + `","text":{"tabs":[]}}`)
	b.written("nod_b", frame)
	if frames, _ := page.take(); len(frames) != 0 {
		t.Error("another device drew on the page")
	}
	b.written("nod_a", frame)
	if frames, _ := page.take(); len(frames) != 1 {
		t.Errorf("%d frames", len(frames))
	}
	b.away("nod_b")
	if _, over := page.take(); over != "" {
		t.Error("another device ended the page")
	}
	b.away("nod_a")
	if _, over := page.take(); over != "away" {
		t.Errorf("over: %q", over)
	}
}
