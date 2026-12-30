package hub

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

func deskRows(t *testing.T, h *Hub) []deskMatter {
	t.Helper()
	w := webCall(t, h, "GET", "/api/v1/progress", nil, viaLocal)
	var p Progress
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil || p.Desk == nil {
		t.Fatalf("read desk: %d %v %s", w.Code, err, w.Body)
	}
	return p.Desk
}

func TestDeskProgressPerPartAndTopic(t *testing.T) {
	r := newDeskRig(t, domain.HarnessCodex)
	r.says("两份清单", nil)
	first := r.turn(1)
	e := eventAbout(t, first, "两份清单")
	a, b := r.starts(first, e, 1, "清单"), r.starts(first, e, 2, "清单")
	r.settles(first, "waiting", "内部记录", e)
	r.ends(first, "已经交付")
	r.mac.begins(r.work(a, 1))
	r.mac.begins(r.work(b, 1))
	if got := deskRows(t, r.h); len(got) != 2 || got[0].State != resultDoing || got[1].State != resultDoing {
		t.Fatalf("independent parts: %+v", got)
	}
	if _, err := r.h.store.FileThread(t.Context(), b, a); err != nil {
		t.Fatal(err)
	}
	if got := deskRows(t, r.h); len(got) != 1 || got[0].ID != string(a) {
		t.Fatalf("same topic: %+v", got)
	}
	work := r.work(a, 1)
	r.mac.event(work.SessionID, protocol.EventApprovalRequested, map[string]any{"approval_id": "apr_desk", "kind": "tool_perm", "payload": `{"kind":"command","command":"git push"}`})
	if got := deskRows(t, r.h); len(got) != 1 || got[0].State != resultOwner {
		t.Fatalf("approval: %+v", got)
	}
}

func TestDeskProgressProof(t *testing.T) {
	now := time.Now()
	for _, test := range []struct {
		item ProgressItem
		want string
	}{
		{ProgressItem{Outcome: "已提交并上线", changed: now}, "replied"},
		{ProgressItem{Outcome: "已上线"}, "replied"},
		{ProgressItem{Verified: true, Evidence: []store.CheckResult{{Passed: true}}}, "replied"},
		{ProgressItem{staged: true}, undelivered},
		{ProgressItem{integrated: true}, unverified},
		{ProgressItem{Live: liveNone, changed: now}, "replied"},
		{ProgressItem{Files: []string{"work.txt"}}, undelivered},
		{ProgressItem{Copy: "copy"}, undelivered},
		{ProgressItem{Live: liveNow, LiveAt: &now, changed: now.Add(time.Second)}, "replied"},
		{ProgressItem{Live: liveNow, LiveAt: &now, changed: now}, delivered},
		{ProgressItem{Live: liveQueued}, undelivered},
	} {
		if got := deskOutcome(test.item); got != test.want {
			t.Errorf("outcome %+v: %s", test.item, got)
		}
	}
	code := func(state string, known bool) store.Product {
		return store.Product{Kind: "code", Commit: "abcdef0", State: state, Known: known}
	}
	live := code(releaseLive, true)
	for _, test := range []struct {
		products []store.Product
		want     string
	}{
		{[]store.Product{live}, delivered},
		{[]store.Product{live, {Kind: "page", State: "draft"}}, delivered},
		{[]store.Product{{Kind: "page", State: "draft"}}, "replied"},
		{[]store.Product{code(releaseLive, false)}, unverified},
		{[]store.Product{live, code(store.ProductCommitted, true)}, unverified},
		{[]store.Product{live, code(store.ProductReplaced, true)}, delivered},
		{[]store.Product{live, code("queued", true)}, undelivered},
		{[]store.Product{code("checking", true)}, undelivered},
		{[]store.Product{code("staging", true)}, undelivered},
		{[]store.Product{{Kind: "code", State: store.ProductCommitted, Excluded: true}}, undelivered},
		{[]store.Product{live, code(releaseFailed, true)}, resultFailed},
	} {
		if got, _ := deskProducts(store.Result{Products: test.products}); got != test.want {
			t.Errorf("products %+v: %s", test.products, got)
		}
	}
}
