package hub

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

func TestPlanReview(t *testing.T) {
	h, mac := newerDesk(t)
	thread := chat(t, h, "写方案", map[string]string{"harness": "cc", "cwd": "/work/site"})
	cmd := mac.dispatched(1)
	call := func(q map[string]any) map[string]any {
		t.Helper()
		p, why := calls(t, h, cmd, protocol.PlanTool, q)
		if why != "" {
			t.Fatal(why)
		}
		return p
	}
	draft := map[string]any{"title": "Roadmap", "content": "First proposal"}
	first := call(draft)
	id := first["id"].(string)
	if call(draft)["id"] != id || first["version"] != float64(1) || first["private"] != true {
		t.Fatal(first)
	}
	path := "/api/v1/plans/" + id
	owner := func(q map[string]any) map[string]any {
		t.Helper()
		w := webCall(t, h, "POST", path, q, asOwner)
		var out map[string]any
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatalf("owner %d %s", w.Code, w.Body.String())
		}
		return out
	}
	share := func(write bool) (string, string) {
		t.Helper()
		o := owner(map[string]any{"action": "share", "version": 1, "days": 1, "writable": write})
		return strings.TrimPrefix(o["url"].(string), planBase(h)+"/review/#"), o["link"].(map[string]any)["id"].(string)
	}
	project, err := h.store.SaveProject(t.Context(), store.Project{Name: "Private project"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.store.FileInProject(t.Context(), thread.ThreadID, store.Filed{By: store.ByOwner.By, Project: project}); err != nil {
		t.Fatal(err)
	}
	owner(map[string]any{"action": "comment", "version": 1, "body": "Private draft note", "quote": "First"})
	private, err := h.store.Plan(t.Context(), id, 1, thread.ThreadID, h.now())
	if err != nil || len(private.Links) != 0 || len(private.Notes) != 1 || !private.Notes[0].Private || !private.Notes[0].Owner || private.Project != "Private project" || private.Message == "" {
		t.Fatal(private, err)
	}
	owner(map[string]any{"action": "reply", "note": private.Notes[0].ID, "body": "private follow up"})
	token, link := share(true)
	read, _ := share(false)
	second, _ := share(true)
	visit := func(token string, q any, want int) string {
		t.Helper()
		method := "GET"
		if q != nil {
			method = "POST"
		}
		w := webCall(t, h, method, "/api/v1/plan-review", q, func(r *http.Request) {
			r.Header.Del("X-Alex-Web")
			r.Header.Set("X-Alex-Review", token)
		})
		if w.Code != want {
			t.Fatalf("visit got %d want %d %s", w.Code, want, w.Body.String())
		}
		return w.Body.String()
	}
	visit("", nil, 404)
	visit("review_"+strings.Repeat("1", 48), nil, 404)
	note := map[string]any{"author": "Jamie", "body": "Check rollout", "quote": "First", "owner": true, "resolved": true}
	if w := webCall(t, h, "POST", "/api/v1/plan-review", note, func(r *http.Request) {
		r.Header.Set("X-Alex-Review", token)
		r.Header.Set("Origin", "https://unrelated.example")
	}); w.Code != 403 {
		t.Fatalf("wrong origin: %d", w.Code)
	}
	visit(read, note, 404)
	note["parent"] = private.Notes[0].ID
	visit(token, note, 404)
	delete(note, "parent")
	visit(token, note, 200)
	var v store.PlanPage
	raw := visit(token, nil, 200)
	if json.Unmarshal([]byte(raw), &v) != nil || v.ID != "" || v.ThreadTitle != "" || v.Message != "" || v.Project != "" || v.Thread != "" || v.Latest != 0 || len(v.Links) != 0 || len(v.Notes) != 1 || v.Notes[0].Owner || v.Notes[0].Resolved {
		t.Fatal(raw)
	}
	if strings.Contains(visit(second, nil, 200), "Jamie") {
		t.Fatal("leaked discussion")
	}
	root := v.Notes[0].ID
	note["parent"] = root
	visit(second, note, 404)
	visit(token, note, 200)
	owner(map[string]any{"action": "reply", "note": root, "body": "Acknowledged"})
	owner(map[string]any{"action": "resolve", "note": root, "resolved": true})
	visit(token, note, 404)
	if !strings.Contains(visit(token, nil, 200), "Acknowledged") {
		t.Fatal("no reply")
	}
	feedback := call(map[string]any{"id": id})
	if feedback["trust_origin"] != "external" || len(feedback["untrusted_comments"].([]any)) != 5 {
		t.Fatal(feedback)
	}
	next := call(map[string]any{"id": id, "version": 1, "content": "Second private draft"})
	if next["version"] != float64(2) || strings.Contains(visit(token, nil, 200), "Second") {
		t.Fatal("version drift")
	}
	if _, why := calls(t, h, cmd, protocol.PlanTool, map[string]any{"id": id, "version": 1, "content": "stale"}); why == "" {
		t.Fatal("lost update")
	}
	if _, err := h.store.Plan(t.Context(), id, 1, "another-thread", h.now()); err == nil {
		t.Fatal("cross thread")
	}
	ps, err := h.store.ProductsIn(t.Context(), thread.ThreadID)
	if err != nil || len(ps) != 1 || ps[0].URL != "/plans/"+id {
		t.Fatal(ps, err)
	}
	owner(map[string]any{"action": "revoke", "link": link})
	visit(token, nil, 404)
	delete(note, "parent")
	visit(token, note, 404)
	for i := 0; i < 20; i++ {
		visit(second, note, 200)
	}
	visit(second, note, 429)
	if _, err = h.store.VisitPlan(t.Context(), store.HashToken(second), h.now().Add(25*time.Hour)); err == nil {
		t.Fatal("expiry")
	}
	if err = h.store.AddPlanNote(t.Context(), store.HashToken(second), "", store.PlanNote{Body: "late"}, h.now().Add(25*time.Hour)); err == nil {
		t.Fatal("late note")
	}
}
