package hub

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

// projectJudge answers which project a conversation is about by a word in it.
type projectJudge struct {
	mu    sync.Mutex
	sure  float64
	word  string
	name  string
	asked []string
}

func (j *projectJudge) serve(t *testing.T, h *Hub) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			State     string
			Questions map[string]any
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Questions["project"] == nil {
			_, _ = w.Write([]byte(`{"answers":{}}`))
			return
		}
		var state struct {
			Current  map[string]string
			Projects []struct{ ID, Name string }
		}
		_ = json.Unmarshal([]byte(req.State), &state)
		j.mu.Lock()
		defer j.mu.Unlock()
		j.asked = append(j.asked, req.State)
		choice := "none"
		for _, p := range state.Projects {
			if p.Name == j.name && strings.Contains(state.Current["first"]+state.Current["answer"], j.word) {
				choice = p.ID
			}
		}
		_, _ = fmt.Fprintf(w, `{"answers":{"project":{"choice":%q,"confidence":%v}}}`, choice, j.sure)
	}))
	t.Cleanup(srv.Close)
	c := map[string]any{"endpoint": srv.URL + "/v1/systemone", "model": "test-model"}
	if w := webCall(t, h, "PUT", "/api/v1/classifier", map[string]any{"on": true, "candidates": []any{c}}, viaDomain); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
}

func (j *projectJudge) count() int {
	j.mu.Lock()
	defer j.mu.Unlock()
	return len(j.asked)
}

func (j *projectJudge) says(sure float64) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.sure = sure
}

func listedIn(t *testing.T, h *Hub, id domain.ThreadID) string {
	t.Helper()
	w := webCall(t, h, "GET", "/api/v1/threads?limit=200", nil, viaDomain)
	var page struct{ Threads []threadListItem }
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	for _, th := range page.Threads {
		if th.ID == id && th.Project != nil {
			return th.Project.Name + ":" + th.Project.By
		}
	}
	return ""
}

func soonIn(t *testing.T, h *Hub, id domain.ThreadID, want string) {
	t.Helper()
	for range 300 {
		if listedIn(t, h, id) == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("it is in %q, not in %q", listedIn(t, h, id), want)
}

// What he says is enough to list a conversation in its project, before anything is
// answered. It moves in the list and nowhere else. What he says about it himself stays.
func TestConversationIsListedInTheProjectItIsAbout(t *testing.T) {
	h, mac := ownerDesk(t)
	kite, err := h.store.SaveProject(t.Context(), store.Project{Name: "Kite"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.store.SaveProject(t.Context(), store.Project{Name: "Redis"}); err != nil {
		t.Fatal(err)
	}
	judge := &projectJudge{sure: 0.99, word: "风筝", name: "Kite"}
	judge.serve(t, h)

	id := chat(t, h, "风筝的侧栏标签太长了", withCC(nil)).ThreadID
	soonIn(t, h, id, "Kite:alex")
	first := mac.dispatched(1)
	before, _ := h.store.GetThread(t.Context(), id)
	was, err := h.store.GetLatestSessionByThread(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	mac.answers(first, "改短了。")
	go chat(t, h, "再短一点", withCC(map[string]string{"thread_id": string(id)}))
	mac.dispatched(2)
	now, err := h.store.GetLatestSessionByThread(t.Context(), id)
	if err != nil || now.ID != was.ID || now.CWD != was.CWD {
		t.Errorf("another session or directory: %+v, %+v, %v", was, now, err)
	}
	if after, _ := h.store.GetThread(t.Context(), id); after.MissionID != before.MissionID {
		t.Error("it got a goal by being listed")
	}

	put := func(project string, want int, edit func(*http.Request)) {
		t.Helper()
		if w := webCall(t, h, "PUT", "/api/v1/threads/"+string(id)+"/project", map[string]any{"project": project}, edit); w.Code != want {
			t.Fatal(w.Code, w.Body)
		}
	}
	put("", 401, func(r *http.Request) { r.Header.Del("X-Alex-Web"); r.RemoteAddr = "192.0.2.2:5000" })
	put("prj_none", 404, viaDomain)
	soonIn(t, h, id, "Kite:alex")
	put("", 200, viaDomain)
	asked := judge.count()
	considerProject(t.Context(), h, id)
	considerRecent(t.Context(), h)
	if got := listedIn(t, h, id); got != "" || judge.count() != asked {
		t.Errorf("taken out by him, it is in %q again, asked %d more times", got, judge.count()-asked)
	}
	put(kite, 200, viaDomain)
	if got := listedIn(t, h, id); got != "Kite:" {
		t.Errorf("he put it in Kite, it is in %q", got)
	}
}

// Unsure is not enough. The answer may tell, and so may a project that comes later.
func TestWhatIsNotSureStaysInNoProject(t *testing.T) {
	h, mac := ownerDesk(t)
	if _, err := h.store.SaveProject(t.Context(), store.Project{Name: "Kite"}); err != nil {
		t.Fatal(err)
	}
	judge := &projectJudge{sure: 0.97, word: "风筝", name: "Kite"}
	judge.serve(t, h)
	id := chat(t, h, "这个地方的标签太长", withCC(nil)).ThreadID
	mac.answers(mac.dispatched(1), "风筝侧栏的标签改短了。")
	for range 300 {
		if judge.count() >= 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := listedIn(t, h, id); got != "" || judge.count() != 2 {
		t.Fatalf("at 0.97 it is in %q after %d questions", got, judge.count())
	}
	considerProject(t.Context(), h, id)
	if judge.count() != 2 {
		t.Error("asked twice about the same words")
	}
	judge.says(0.99)
	if w := webCall(t, h, "POST", "/api/v1/projects", map[string]any{"name": "Redis", "folders": []any{}}, viaDomain); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	soonIn(t, h, id, "Kite:alex")
}
