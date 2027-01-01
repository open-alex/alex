package hub

import (
	"encoding/json"
	"net/http"
	"net/netip"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

const (
	macBrowser   = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 Chrome/159.0.0.0"
	phoneBrowser = "Mozilla/5.0 (iPhone; CPU iPhone OS 20_0 like Mac OS X) AppleWebKit/605.1.15"
)

// A page that nobody has touched for a while measures nothing that anybody waits for, and
// one from before it said so may be such a page.
func TestOnlyPagesInUseTellHowLateNewsIs(t *testing.T) {
	h := newTestHub(t)
	h.health.past = map[int64]healthPoint{}
	read := func(body map[string]any) healthPoint {
		t.Helper()
		h.health.mu.Lock()
		h.health.buckets = nil
		h.health.mu.Unlock()
		h.health.past = map[int64]healthPoint{}
		if w := webCall(t, h, "POST", "/api/v1/health/timing", body, viaLocal); w.Code != 200 {
			t.Fatal(w.Code, w.Body)
		}
		collectHealth(t.Context(), h, time.Now())
		return h.health.latest.History[0]
	}
	late := []int{900, 1077}
	for name, body := range map[string]map[string]any{
		"left open":      {"push": late, "click": []int{80}, "idle": (pageLeft + time.Second).Milliseconds()},
		"an older page":  {"push": late, "click": []int{80}},
		"a broken clock": {"push": late, "click": []int{80}, "idle": -1},
	} {
		if p := read(body); p.Latency[pushTime] != nil || p.Slow != "" || p.Latency[clickTime] == nil {
			t.Errorf("%s: %+v", name, p)
		}
	}
	if p := read(map[string]any{"push": late, "idle": pageLeft.Milliseconds()}); p.Latency[pushTime] == nil || *p.Latency[pushTime] != 1077 {
		t.Errorf("in use: %+v", p)
	}
}

func TestSlowPageIsNamedByItsDevice(t *testing.T) {
	h := newTestHub(t)
	h.health.past = map[int64]healthPoint{}
	for id, at := range map[string]struct{ os, from string }{
		"office": {"darwin", "198.51.100.7"}, "devbox": {"linux", "198.51.100.7"},
		"twin-a": {"darwin", "198.51.100.8"}, "twin-b": {"darwin", "198.51.100.8"},
		"hub": {"darwin", "127.0.0.1"},
	} {
		n := domain.Node{ID: domain.NodeID(id), Name: "name of " + id, Labels: map[string]string{"os": at.os}}
		if err := h.store.UpsertNode(t.Context(), n); err != nil {
			t.Fatal(err)
		}
		h.nodes.conns[n.ID] = &nodeConn{nodeID: n.ID, registered: true, from: netip.MustParseAddr(at.from)}
	}
	from := func(agent, remote, forwarded string) string {
		r, _ := http.NewRequestWithContext(t.Context(), "POST", "/", nil)
		r.RemoteAddr = remote
		r.Header.Set("User-Agent", agent)
		if forwarded != "" {
			r.Header.Set("X-Forwarded-For", forwarded)
		}
		return pageFrom(h, r)
	}
	for _, c := range []struct{ agent, remote, forwarded, want string }{
		{macBrowser, "192.0.2.10:443", "198.51.100.7", "name of office"},
		{macBrowser, "192.0.2.10:443", "203.0.113.1, 198.51.100.7", "name of office"}, // only the last is heard by the proxy
		{phoneBrowser, "192.0.2.10:443", "198.51.100.7", "iPhone 198.51.100.7"},
		{macBrowser, "192.0.2.10:443", "198.51.100.8", "Mac 198.51.100.8"}, // two of them
		{macBrowser, "127.0.0.1:5000", "", "name of hub"},
		{macBrowser, "192.0.2.10:443", "nonsense", "Mac"},
	} {
		if got := from(c.agent, c.remote, c.forwarded); got != c.want {
			t.Errorf("%+v: %q", c, got)
		}
	}

	// The slowest page of the minute gives the name, also when the Hub starts again in it.
	idle := int64(0)
	h.health.pushed("fast", &idle, []time.Duration{50 * time.Millisecond, 60 * time.Millisecond})
	h.health.pushed("name of office", &idle, []time.Duration{2 * time.Second})
	now := time.Now()
	collectHealth(t.Context(), h, now)
	p := h.health.latest.History[0]
	raw, _ := json.Marshal(p)
	if p.Slow != "name of office" {
		t.Fatalf("%s", raw)
	}
	h.health.mu.Lock()
	h.health.buckets = nil
	h.health.mu.Unlock()
	collectHealth(t.Context(), h, now)
	if p = h.health.latest.History[0]; p.Slow != "name of office" || p.Latency[pushTime] == nil {
		t.Fatalf("after a restart: %+v", p)
	}
}
