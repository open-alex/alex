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
		"/api/v1/chat/send":                 said,
		"/api/v1/approvals/none/resolve":    map[string]string{"decision": "approve"},
		"/api/v1/threads/thr_none/browser":  nil,
		"/api/v1/threads/thr_none/takeover": nil,
		"/api/v1/terminals":                 map[string]any{"node": "nod_mac"},
		"/api/v1/terminals/term_none/open":  nil,
		"/api/v1/terminals/term_none/end":   nil,
		"/api/v1/nodes/nod_test/desktop":    nil,
		"/api/v1/nodes/nod_test/consents":   nil,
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

// A ticket is all that lets a page in to a device, whichever way it goes.
func TestATicketLetsInOnce(t *testing.T) {
	r, now := newSwitchboard(), time.Now()
	nh := &NodeHub{relay: r, terminals: newTerminals()}
	ticket := func(to pass) string {
		t.Helper()
		token, err := r.ticket(to, now)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	browser, term := pass{way: protocol.WayBrowser, node: "nod_a", about: "thr_a"}, pass{way: protocol.WayTerminal, node: "nod_a", about: "term_a"}
	if _, ok := r.enter("", now); ok {
		t.Error("no ticket opened")
	}
	if _, ok := r.enter(ticket(browser), now.Add(time.Hour)); ok {
		t.Error("a ticket opened long after")
	}
	token := ticket(browser)
	p, ok := r.enter(token, now)
	if !ok || p.about != "thr_a" {
		t.Fatal("a good ticket did not open")
	}
	if _, ok := r.enter(token, now); ok {
		t.Error("a ticket opened twice")
	}
	frame := []byte(`{"viewer":"` + p.viewer + `","text":{"tabs":[]}}`)
	browserWrote(r, "nod_b", frame)
	nh.terminalWrote("nod_a", frame)
	if all, _ := p.take(); len(all) != 0 {
		t.Error("another device, or another way, drew on the page")
	}
	browserWrote(r, "nod_a", frame)
	if all, _ := p.take(); len(all) != 1 || !all[0].text {
		t.Errorf("%+v", all)
	}

	// Two may look at a browser. A terminal has one size, so the last page has it.
	if _, ok := r.enter(ticket(browser), now); !ok || p.over != "" {
		t.Errorf("a second page beside it: %v %q", ok, p.over)
	}
	one, _ := r.enter(ticket(term), now)
	two, _ := r.enter(ticket(term), now)
	if _, over := one.take(); over != "taken" {
		t.Errorf("over: %q", over)
	}
	if r.leave(one) {
		t.Error("the one that was replaced let go of the terminal")
	}
	r.away("nod_b")
	if _, over := two.take(); over != "" {
		t.Error("another device ended the page")
	}
	r.away("nod_a")
	if _, over := two.take(); over != "away" {
		t.Errorf("over: %q", over)
	}
	if !r.leave(two) {
		t.Error("the last one did not let go")
	}
}
