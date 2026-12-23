package hub

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

func TestPreferenceModelBudget(t *testing.T) {
	h := newTestHub(t)
	h.cfg.HomeDir = t.TempDir()
	ctx := t.Context()
	now := time.Now().UTC()
	h.SetClock(func() time.Time { return now })
	ag, _, e := h.EnsureDefaults(ctx)
	if e != nil {
		t.Fatal(e)
	}
	idx := h.gateway.sag2()
	defer func() { _ = idx.Close() }()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "" {
			t.Error("unexpected endpoint or credentials")
		}
		if calls.Add(1) == 3 {
			http.Error(w, "failed", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"choice\":\"yes\",\"sure\":0.9}"}}],"usage":{"prompt_tokens":50,"completion_tokens":1,"prompt_tokens_details":{"cached_tokens":20}}}`))
	}))
	defer srv.Close()
	configure := func(url, model string) {
		one := ClassifierCandidate{ModelCandidate: domain.ModelCandidate{Model: model}, Endpoint: url + "/chat/completions"}
		if _, e := saveClassifier(ctx, h, Classifier{On: true, Candidates: []ClassifierCandidate{one}}, nil); e != nil {
			t.Fatal(e)
		}
	}
	const path = "/api/v1/settings/knowledge/patrol"
	add := func(title string) {
		w := webCall(t, h, "POST", "/api/v1/settings/memories", map[string]string{"title": title, "content": "例子 " + title}, nil)
		if w.Code != 200 {
			t.Fatal(w.Body.String())
		}
	}
	run := func() knowledgePatrol {
		t.Helper()
		r, e := h.patrolKnowledge(ctx, true)
		if e != nil {
			t.Fatal(e)
		}
		return r
	}
	limit := func(n int, pin string, want int) {
		t.Helper()
		w := webCall(t, h, "PUT", path, map[string]any{"daily_calls": n, "pin": pin}, nil)
		if w.Code != want {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	add("工作方式")
	add("排版")
	configure("https://example.invalid/v1", "test")
	if onThisMachine(ctx, h) != nil {
		t.Fatal("external model allowed")
	}
	limit(1, "", 400)
	configure(srv.URL+"/v1", "test")
	pin := onThisMachine(ctx, h).Pin
	if run().Meter.Used != 0 || calls.Load() != 0 {
		t.Fatal("no consent")
	}
	limit(6, pin, 400)
	limit(1, pin, 200)
	a := run()
	if a.Meter.Used != 1 || a.Meter.Pending != 1 || a.Meter.Input != 50 || a.Meter.Cached != 20 || a.Meter.Output != 1 || len(a.Suggestions) != 1 {
		t.Fatal(a)
	}
	limit(0, "", 200)
	limit(1, pin, 200)
	if run().Meter.Used != 1 || calls.Load() != 1 {
		t.Fatal("quota reset by toggling")
	}
	if len(h.confirmedPreferences(ctx, ag.ID, idx)) != 0 {
		t.Fatal("automatically accepted model inference")
	}
	now = now.Add(24 * time.Hour)
	configure(srv.URL+"/v1", "changed")
	if run().Meter.Issue == "" || calls.Load() != 1 {
		t.Fatal("changed model retained authority")
	}
	limit(1, pin, 400)
	pin = onThisMachine(ctx, h).Pin
	limit(3, pin, 200)
	if len(run().Suggestions) != 2 || calls.Load() != 2 {
		t.Fatal("pending work not resumed")
	}
	if run().Meter.Used != 1 || calls.Load() != 2 {
		t.Fatal("unchanged sources repeated")
	}
	add("隐私")
	add("通知")
	b := run()
	if b.Meter.Issue == "" || b.Meter.Pending != 1 || calls.Load() != 3 || len(b.Suggestions) != 2 {
		t.Fatal("asked on after a failure", b)
	}
	if run().Meter.Used != 2 || calls.Load() != 3 {
		t.Fatal("retry after unknown outcome")
	}
	raw, _ := h.store.GetSystemState(ctx, patrolKey+string(ag.ID))
	if strings.Contains(raw, "例子") {
		t.Fatal("persisted model input")
	}
}
