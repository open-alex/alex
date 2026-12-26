package hub

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/sag2"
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
	if e = h.writeSettings(t.Context(), personalSettings{On: true, Preferences: "手填偏好"}); e != nil {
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
	if e != nil || len(state.Suggestions) != 0 {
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
	if e = h.writeSettings(t.Context(), personalSettings{}); e != nil || profile(webOwner) != "" {
		t.Fatal("disabled profile used", e)
	}
	if e = h.writeSettings(t.Context(), p); e != nil {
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
	if e != nil || len(state.Suggestions) != 0 || len(state.Reviews) > 0 {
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

// noteRig is the settings page over a knowledge base with no classifier.
type noteRig struct {
	*testing.T
	h     *Hub
	agent domain.Agent
}

func newNoteRig(t *testing.T) noteRig {
	t.Helper()
	h := newTestHub(t)
	h.cfg.HomeDir = t.TempDir()
	agent, _, err := h.EnsureDefaults(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.gateway.sag2().Close() })
	if err = h.writeSettings(t.Context(), personalSettings{On: true}); err != nil {
		t.Fatal(err)
	}
	return noteRig{t, h, agent}
}

func (r noteRig) add(title, content string) sag2.Entry {
	r.Helper()
	if w := webCall(r.T, r.h, "POST", "/api/v1/settings/memories", map[string]string{"title": title, "content": content}, nil); w.Code != 200 {
		r.Fatal(w.Body.String())
	}
	return r.note(content)
}

func (r noteRig) note(content string) sag2.Entry {
	r.Helper()
	all, err := r.h.gateway.sag2().Inventory(r.Context(), string(r.agent.ID))
	if err != nil {
		r.Fatal(err)
	}
	for _, d := range all {
		if d.Content == content && d.Status == "active" {
			return d
		}
	}
	r.Fatalf("没有这条记忆 %q", content)
	return sag2.Entry{}
}

func (r noteRig) patrol() knowledgePatrol {
	r.Helper()
	s, err := r.h.patrolKnowledge(r.Context(), true)
	if err != nil {
		r.Fatal(err)
	}
	return s
}

func (r noteRig) decide(action string, d sag2.Entry, want int) {
	r.Helper()
	s, err := r.h.patrolState(r.Context(), r.agent.ID)
	if err != nil {
		r.Fatal(err)
	}
	w := webCall(r.T, r.h, "PATCH", "/api/v1/settings/knowledge/patrol", reviewRequest{ID: d.ID, Revision: d.Version, Action: action, Expected: s.ReviewVersion}, nil)
	if w.Code != want {
		r.Fatal(action, w.Code, w.Body.String())
	}
}

func (r noteRig) profile() string {
	return r.h.ownerTurnData(r.Context(), webOwner, r.agent, "其他话题").Profile
}

// A title says what a note is about, not whether the owner wants to be treated
// that way.
func TestNoNoteIsSuggestedForItsTitle(t *testing.T) {
	r := newNoteRig(t)
	r.add("回答风格", "上周读到一篇讲这个的文章")
	r.add("记录一次关于协作偏好的争论", "两边都没说服对方")
	if s := r.patrol(); len(s.Suggestions) != 0 {
		t.Fatal("suggested by title", s.Suggestions)
	}
}

func TestTheOwnerPutsANoteInHisProfileHimself(t *testing.T) {
	r := newNoteRig(t)
	d := r.add("写东西的习惯", "周报先写结论")
	r.decide("dismiss", d, 409)
	r.decide("accept", d, 200)
	if !strings.Contains(r.profile(), "周报先写结论") {
		t.Fatal("not used")
	}
	r.decide("revoke", d, 200)
	if strings.Contains(r.profile(), "周报先写结论") {
		t.Fatal("still used")
	}
}

// What the owner accepted stays until he takes it back or changes the note,
// whatever anyone thinks of the note later.
func TestAnAcceptedNoteOutlivesTheSuggestion(t *testing.T) {
	r := newNoteRig(t)
	d := r.add("沟通偏好", "结论放在最前面")
	// As 3.0 left it: suggested for the title, then accepted.
	old := patrolState{Versions: map[string]string{d.ID: d.Version}}
	old.Suggestions = []string{d.ID}
	old.ProfileVersion = "pref_old"
	old.Reviews = map[string]preferenceReview{d.ID: {Revision: d.Version, Action: "accept", At: time.Now()}}
	if err := r.h.savePatrol(t.Context(), r.agent.ID, old); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if s := r.patrol(); s.ProfileVersion != "pref_old" || len(s.Suggestions) != 1 || !strings.Contains(r.profile(), "结论放在最前面") {
			t.Fatal("lost", s, r.profile())
		}
	}
	// A note that contradicts it holds it back only for as long as it is there.
	other := r.add("沟通偏好", "先讲来龙去脉")
	r.patrol()
	if strings.Contains(r.profile(), "结论放在最前面") {
		t.Fatal("used in spite of the conflict")
	}
	if err := r.h.gateway.sag2().ForgetOwned(t.Context(), string(r.agent.ID), other.ID, other.Version); err != nil {
		t.Fatal(err)
	}
	r.patrol()
	if !strings.Contains(r.profile(), "结论放在最前面") {
		t.Fatal("lost to a conflict that is over")
	}
}

func TestADismissedNoteStaysDismissed(t *testing.T) {
	r := newNoteRig(t)
	d := r.add("沟通偏好", "结论放在最前面")
	old := patrolState{Versions: map[string]string{d.ID: d.Version}}
	old.Suggestions = []string{d.ID}
	old.Reviews = map[string]preferenceReview{d.ID: {Revision: d.Version, Action: "dismiss", At: time.Now()}}
	if err := r.h.savePatrol(t.Context(), r.agent.ID, old); err != nil {
		t.Fatal(err)
	}
	if s := r.patrol(); s.Reviews[d.ID].Action != "dismiss" {
		t.Fatal("the decision was dropped", s)
	}
}
