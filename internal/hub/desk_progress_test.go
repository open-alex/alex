package hub

import (
	"encoding/json"
	"strings"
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
		{ProgressItem{Copy: "copy"}, "replied"},
		{ProgressItem{Copy: "copy", Live: liveNow, LiveAt: &now}, delivered},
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

func TestDeskProgressUnsentSharesApproval(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	ctx := t.Context()
	if err := switchDesk(ctx, h, true); err != nil {
		t.Fatal(err)
	}
	tid := chat(t, h, "检查清单", nil).ThreadID
	cmd := mac.dispatched(1)
	mac.begins(cmd)
	mac.event(cmd.SessionID, protocol.EventApprovalRequested, map[string]any{"approval_id": "apr_list", "kind": "tool_perm", "payload": `{"kind":"command","command":"git push"}`})
	// Deliberately identical notes. Only the recorded decision matters.
	for _, id := range []string{"old", "stopped"} {
		f := store.Followup{ID: id, ThreadID: tid, Message: domain.MessageID("msg_" + id), Text: "补上最后一项", At: h.now().Add(-48 * time.Hour),
			Status: store.FollowupUnsent, OwnerStopped: id == "stopped", Why: "你让它停了", Request: pack(SendRequest{ThreadID: tid, ownerBinding: webOwner})}
		if err := h.store.AddFollowup(ctx, f); err != nil {
			t.Fatal(err)
		}
	}
	read := func() Progress {
		t.Helper()
		w := webCall(t, h, "GET", "/api/v1/progress", nil, viaLocal)
		var p Progress
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &p) != nil || len(p.Desk) != 1 || p.Desk[0].State != resultOwner ||
			len(p.Owner) != 1 || p.Owner[0].Matter != p.Desk[0].ID || p.Owner[0].Approval != "apr_list" {
			t.Fatalf("expected one approval: %d %s", w.Code, w.Body)
		}
		return p
	}
	if u := read().Owner[0].Unsent; u == nil || len(u.Words) != 1 || u.Words[0].ID != "old" {
		t.Fatalf("wrong messages on approval: %+v", u)
	}
	w := webCall(t, h, "GET", "/api/v1/progress", nil, notThePage)
	if strings.Contains(w.Body.String(), "补上最后一项") || strings.Contains(w.Body.String(), `"unsent"`) {
		t.Fatal("unsent message outside the owner's workspace")
	}
	if err := drop(ctx, h, "old", webOwner); err != nil {
		t.Fatal(err)
	}
	if read().Owner[0].Unsent != nil {
		t.Fatal("deleted message still on the approval")
	}
	mac.noMore(1)
}

func TestDeskResultTimes(t *testing.T) {
	registered := time.Date(2026, 1, 3, 10, 0, 0, 0, time.UTC)
	published := registered.Add(time.Hour)
	noticed := published.Add(time.Minute)
	code := store.Product{Kind: "code", Commit: "abcdef0", State: releaseLive, Known: true, At: registered, Changed: noticed}
	result := store.Result{Summary: "已上线", At: registered, Changed: noticed, Products: []store.Product{code}}
	releases := map[string]time.Time{code.Commit: published}
	reply, live := resultTimes(result, releases)
	if !reply.Equal(registered) || !live.Equal(published) {
		t.Fatalf("registration and publication: %v %v", reply, live)
	}
	if _, at := resultTimes(result, nil); !at.Equal(noticed) {
		t.Fatalf("direct receipt: %v", at)
	}
	result.Products[0].Changed = registered
	if _, at := resultTimes(result, nil); !at.IsZero() {
		t.Fatalf("no publication timestamp: %v", at)
	}
	result.Products = []store.Product{{Kind: "finding", Known: true, State: "ready", At: registered, Changed: noticed}}
	if _, at := resultTimes(result, releases); !at.IsZero() {
		t.Fatalf("non-code delivery: %v", at)
	}
}
