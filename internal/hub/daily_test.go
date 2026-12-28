package hub

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

const feedbackPath = "/api/v1/settings/daily"

func TestDailyFeedbackOnlyOnTheOwnersPage(t *testing.T) {
	h := privateTestHub(t)
	addTestCollaborator(t, h)
	addBoss(t, h)
	ctx := t.Context()
	get := func(want bool) {
		t.Helper()
		w := webCall(t, h, "GET", feedbackPath, nil, viaDomain)
		var got struct {
			Enabled *bool
			Report  json.RawMessage
		}
		if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Enabled == nil || *got.Enabled != want || (got.Report != nil) != want {
			t.Fatalf("want enabled=%t, got %d %s", want, w.Code, w.Body)
		}
	}
	set := func(on bool) {
		t.Helper()
		w := webCall(t, h, "PUT", feedbackPath, map[string]bool{"enabled": on}, viaDomain)
		if w.Code != 200 {
			t.Fatalf("set: %d %s", w.Code, w.Body)
		}
	}
	get(false)
	if n := rows(t, h, "SELECT count(*) FROM system_state WHERE key LIKE 'daily-%'"); n != 0 {
		t.Fatalf("saved %d entries while off", n)
	}
	if w := webCall(t, h, "PUT", feedbackPath, map[string]string{"title": "enable"}, viaDomain); w.Code != 400 {
		t.Fatal(w.Code)
	}
	if w := webCall(t, h, "PUT", feedbackPath, map[string]any{"enabled": true, "from": "group"}, viaDomain); w.Code != 400 {
		t.Fatal(w.Code)
	}
	get(false)
	set(true)
	get(true)
	if w := webCall(t, h, "GET", feedbackPath, nil, viaLocal); w.Code != 200 {
		t.Fatalf("local owner: %d", w.Code)
	}
	for name, via := range everybody {
		if name == "本人域名" || name == "本人网页" {
			continue
		}
		for _, method := range []string{"GET", "PUT"} {
			w := webCall(t, h, method, feedbackPath, map[string]bool{"enabled": false}, via)
			if w.Code < 400 || strings.Contains(w.Body.String(), "report") {
				t.Fatalf("%s %s returned %d", name, method, w.Code)
			}
		}
	}
	if w := webCall(t, h, "GET", feedbackPath, nil, func(r *http.Request) { viaDomain(r); r.Header.Set("Sec-Fetch-Site", "cross-site") }); w.Code < 400 {
		t.Fatal("cross-site read")
	}
	if w := webCall(t, h, "GET", feedbackPath, nil, func(r *http.Request) { viaDomain(r); r.Header.Del("Cookie") }); w.Code < 400 {
		t.Fatal("signed out read")
	}
	h = New(h.store, h.vault, h.cfg)
	get(true)
	before := rows(t, h, "SELECT count(*) FROM system_state")
	get(true)
	if rows(t, h, "SELECT count(*) FROM system_state") != before || rows(t, h, "SELECT count(*) FROM messages") != 0 || rows(t, h, "SELECT count(*) FROM outbox") != 0 {
		t.Fatal("viewing generated history")
	}
	set(false)
	get(false)
	if _, err := h.store.GetSystemState(ctx, "daily-enabled"); err == nil {
		t.Fatal("feedback state survived disabling")
	}
}

func TestDailyFeedbackReadsActualTurnsOnce(t *testing.T) {
	h, mac := ownerDesk(t)
	first := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "核对月报", "harness": "cc"}, viaDomain)
	mac.done(mac.dispatched(1))
	for i, text := range []string{"核对去年月报", "核对本月月报"} {
		tell(t, h, first.ThreadID, text, nil)
		mac.done(mac.dispatched(2 + i))
	}
	settled(t, h, first.ThreadID)
	day := time.Now().Local().Add(time.Second)
	h.SetClock(func() time.Time { return day })
	if w := webCall(t, h, "PUT", feedbackPath, map[string]bool{"enabled": true}, viaDomain); w.Code != 200 {
		t.Fatalf("%d: %s", w.Code, w.Body)
	}
	get := func() {
		t.Helper()
		w := webCall(t, h, "GET", feedbackPath, nil, viaDomain)
		var data struct {
			Report struct {
				Recent, Repeated []struct {
					Title   string
					Records []struct {
						Thread  domain.ThreadID
						Message domain.MessageID
					}
				}
			}
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &data) != nil || len(data.Report.Recent) != 1 || len(data.Report.Repeated) != 1 || len(data.Report.Repeated[0].Records) != 3 {
			t.Fatalf("%d: %s", w.Code, w.Body)
		}
		for _, record := range data.Report.Repeated[0].Records {
			if record.Thread != first.ThreadID || record.Message == "" {
				t.Fatalf("missing source %+v", record)
			}
		}
	}
	get()
	get()
	for _, route := range []string{"/api/v1/telemetry", "/api/v1/telemetry/usage", "/api/v1/progress", "/api/v1/settings", "/api/v1/search?q=daily-enabled"} {
		w := webCall(t, h, "GET", route, nil, viaDomain)
		if strings.Contains(w.Body.String(), `"repeated"`) || strings.Contains(w.Body.String(), `"inactive"`) || strings.Contains(w.Body.String(), "daily-enabled") {
			t.Fatalf("private report on %s", route)
		}
	}
	mac.noMore(3)
}
