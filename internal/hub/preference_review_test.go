package hub

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestPreferenceReviewScopeAndRevocation(t *testing.T) {
	h := newTestHub(t)
	h.cfg.HomeDir = t.TempDir()
	ctx := t.Context()
	agent, _, e := h.EnsureDefaults(ctx)
	if e != nil {
		t.Fatal(e)
	}
	idx := h.gateway.sag2()
	defer func() { _ = idx.Close() }()
	const path = "/api/v1/settings/knowledge/patrol"
	const value = "优先列出对应证据"
	if e = h.writeSettings(personalSettings{Web: true, Preferences: "手填偏好"}); e != nil {
		t.Fatal(e)
	}
	add := func(body string) {
		w := webCall(t, h, "POST", "/api/v1/settings/memories", map[string]string{"title": "沟通偏好", "content": body}, nil)
		if w.Code != 200 {
			t.Fatal(w.Body.String())
		}
	}
	add(value)
	state, e := h.patrolKnowledge(ctx, true)
	if e != nil || len(state.Suggestions) != 1 {
		t.Fatal(state, e)
	}
	entries, e := idx.Inventory(ctx, string(agent.ID))
	if e != nil || len(entries) != 1 {
		t.Fatal(e)
	}
	current := entries[0]
	act := func(q reviewRequest, want int) knowledgePatrol {
		t.Helper()
		w := webCall(t, h, "PATCH", path, q, nil)
		if w.Code != want {
			t.Fatal(q.Action, w.Code, w.Body.String())
		}
		var s knowledgePatrol
		if want == 200 && json.Unmarshal(w.Body.Bytes(), &s) != nil {
			t.Fatal("bad review state")
		}
		return s
	}
	profile := func(binding string) string { return h.ownerTurnData(ctx, binding, agent, "其他话题").Profile }
	before, e := h.knowledgeGeneration(ctx)
	if e != nil || strings.Contains(profile(webOwner), value) {
		t.Fatal("draft applied", e)
	}
	q := reviewRequest{ID: current.ID, Revision: current.Version, Action: "accept"}
	if w := webCall(t, h, "PATCH", path, q, func(r *http.Request) { r.Header.Set("Origin", "https://elsewhere.invalid") }); w.Code != 403 {
		t.Fatal("wrong origin", w.Code)
	}
	saved := act(q, 200)
	if saved.Reviews[current.ID].Next == nil || saved.Reviews[current.ID].Next.Sub(saved.Reviews[current.ID].At) != 7*24*time.Hour {
		t.Fatal("missing review time")
	}
	act(q, 409)
	after, e := h.knowledgeGeneration(ctx)
	if e != nil || before == after {
		t.Fatal("stale session could be resumed", e)
	}
	if !strings.Contains(profile(webOwner), value) || !strings.Contains(profile(webOwner), "手填偏好") || profile("wrong") != "" || profile("") != "" {
		t.Fatal("bad profile scope")
	}
	raw, _ := h.store.GetSystemState(ctx, patrolKey+string(agent.ID))
	p, _ := h.readSettings()
	if strings.Contains(raw, value) || p.Preferences != "手填偏好" {
		t.Fatal("copied memory body")
	}
	if e = h.writeSettings(personalSettings{}); e != nil || profile(webOwner) != "" {
		t.Fatal("disabled profile used", e)
	}
	if e = h.writeSettings(p); e != nil {
		t.Fatal(e)
	}
	q.Action = "revoke"
	q.Expected = saved.ReviewVersion
	if !forgets(t, h, func() { act(q, 200) }) {
		t.Fatal("old sessions may still pass it on")
	}
	if strings.Contains(profile(webOwner), value) {
		t.Fatal("withdrawn preference used")
	}
	q.Action = "accept"
	q.Expected++
	if forgets(t, h, func() { act(q, 200) }) {
		t.Fatal("confirming it took something away")
	}
	next, e := idx.Correct(ctx, string(agent.ID), current.ID, current.Version, "新偏好")
	if e != nil || strings.Contains(profile(webOwner), value) || strings.Contains(profile(webOwner), "新偏好") {
		t.Fatal("correction inherited confirmation", e)
	}
	state, e = h.patrolKnowledge(ctx, true)
	if e != nil || len(state.Suggestions) != 1 || state.Suggestions[0] != next.ID || len(state.Reviews) > 0 {
		t.Fatal(state, e)
	}
	q.Expected = state.ReviewVersion
	act(q, 409)
	entries, e = idx.Inventory(ctx, string(agent.ID))
	if e != nil {
		t.Fatal(e)
	}
	for _, d := range entries {
		if d.ID == next.ID {
			q.ID = d.ID
			q.Revision = d.Version
		}
	}
	act(q, 200)
	add("冲突偏好")
	if strings.Contains(profile(webOwner), "新偏好") {
		t.Fatal("conflict remained effective")
	}
	q.Expected++
	act(q, 409)
	if e = idx.ForgetOwned(ctx, string(agent.ID), q.ID, q.Revision); e != nil {
		t.Fatal(e)
	}
	if strings.Contains(profile(webOwner), "新偏好") {
		t.Fatal("forgotten source still in profile")
	}
}
