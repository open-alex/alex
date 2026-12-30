package hub

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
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
	startFiling(t.Context(), h, kite)
	filingEnds(t, h)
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

func filingNow(t *testing.T, h *Hub) (f filing) {
	t.Helper()
	w := webCall(t, h, "GET", "/api/v1/projects/filing", nil, viaDomain)
	if err := json.Unmarshal(w.Body.Bytes(), &f); w.Code != 200 || err != nil {
		t.Fatal(w.Code, w.Body, err)
	}
	return f
}

func filingEnds(t *testing.T, h *Hub) filing {
	t.Helper()
	for range 300 {
		if f := filingNow(t, h); !f.Running {
			return f
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("it still looks at the recent conversations")
	return filing{}
}

func newProject(t *testing.T, h *Hub, name string) string {
	t.Helper()
	w := webCall(t, h, "POST", "/api/v1/projects", map[string]any{"name": name, "folders": []any{}}, viaDomain)
	var made struct{ ID string }
	if err := json.Unmarshal(w.Body.Bytes(), &made); w.Code != 200 || err != nil {
		t.Fatal(w.Code, w.Body, err)
	}
	return made.ID
}

// The page that shows a new project shows at once that the recent conversations are being
// looked at, how many of how many, and in the end what came of it. What he takes back stays
// out, also of the look after the next project, and what he has moved meanwhile stays there.
func TestFilingSaysHowFarItIsAndCanBeTakenBack(t *testing.T) {
	h, mac := ownerDesk(t)
	var ids []domain.ThreadID
	for i, said := range []string{"风筝的标签太长", "风筝的颜色太深", "今天吃什么"} {
		ids = append(ids, chat(t, h, said, withCC(nil)).ThreadID)
		mac.answers(mac.dispatched(i+1), "好了。")
	}
	judge := &projectJudge{sure: 0.99, word: "风筝", name: "Kite"}
	judge.serve(t, h)
	judge.mu.Lock() // the classifier takes its time
	kite := newProject(t, h, "Kite")
	if f := filingNow(t, h); !f.Running || !slices.Equal(f.For, []string{kite}) || len(f.Moved) != 0 {
		t.Errorf("right after it was made: %+v", f)
	}
	if w := webCall(t, h, "POST", "/api/v1/projects/filing", map[string]any{"project": kite}, viaDomain); w.Code != 409 {
		t.Errorf("taken back halfway: %d %s", w.Code, w.Body)
	}
	judge.mu.Unlock()
	f := filingEnds(t, h)
	if f.Seen != 3 || f.Of != 3 || f.Mute != 0 || len(f.Moved) != 2 || f.Moved[0].To != kite {
		t.Fatalf("in the end: %+v", f)
	}
	if w := webCall(t, h, "PUT", "/api/v1/threads/"+string(ids[1])+"/project", map[string]any{"project": kite}, viaDomain); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	w := webCall(t, h, "POST", "/api/v1/projects/filing", map[string]any{"project": kite, "back": ids}, viaDomain)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"back":1`) {
		t.Fatal(w.Code, w.Body)
	}
	if f = filingNow(t, h); len(f.For)+len(f.Moved) != 0 {
		t.Errorf("it still says %+v", f)
	}
	redis := newProject(t, h, "Redis")
	if f = filingEnds(t, h); !slices.Equal(f.For, []string{redis}) || f.Of != 1 || len(f.Moved) != 0 {
		t.Errorf("nothing belongs to the next one: %+v", f)
	}
	if a, b := listedIn(t, h, ids[0]), listedIn(t, h, ids[1]); a != "" || b != "Kite:" {
		t.Errorf("taken back, it is in %q. Put there by him, it is in %q", a, b)
	}
}

// A restart in the middle does not leave the page waiting.
func TestFilingGoesOnAfterARestart(t *testing.T) {
	h, mac := ownerDesk(t)
	id := chat(t, h, "风筝的标签太长", withCC(nil)).ThreadID
	mac.answers(mac.dispatched(1), "好了。")
	kite, err := h.store.SaveProject(t.Context(), store.Project{Name: "Kite"})
	if err != nil {
		t.Fatal(err)
	}
	(&projectJudge{sure: 0.99, word: "风筝", name: "Kite"}).serve(t, h)
	if err = h.store.SetSystemState(t.Context(), filingKey, `{"for":["`+kite+`"],"running":true,"seen":0,"of":1}`); err != nil {
		t.Fatal(err)
	}
	goOnFiling(t.Context(), h)
	if f := filingEnds(t, h); len(f.Moved) != 1 || listedIn(t, h, id) != "Kite:alex" {
		t.Errorf("after the restart: %+v", f)
	}
}

// Without a project there is nothing less than before: the conversation that runs goes on
// in its session, the goal is there with its directory, and only a scheduled task has to be
// put elsewhere first.
func TestDeletingAProjectKeepsWhatIsInIt(t *testing.T) {
	h, mac := ownerDesk(t)
	kite, err := h.store.SaveProject(t.Context(), store.Project{Name: "Kite", Folders: []store.ProjectFolder{{NodeID: mac.id, Path: hostedRepo, VCS: "git"}}})
	if err != nil {
		t.Fatal(err)
	}
	id := chat(t, h, "标签太长", withCC(nil)).ThreadID
	turn := mac.dispatched(1)
	if w := webCall(t, h, "PUT", "/api/v1/threads/"+string(id)+"/project", map[string]any{"project": kite}, viaDomain); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	th, err := h.store.GetThread(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	goal, _, err := h.store.CreateLinkedMission(t.Context(), domain.Mission{Title: "改标签", AgentID: th.AgentID}, "标签改短", nil, nil, "owner", kite, "")
	if err != nil {
		t.Fatal(err)
	}
	task, err := h.store.CreateTrigger(t.Context(), domain.Trigger{AgentID: th.AgentID, Name: "每日巡检", Kind: "cron", ScheduleExpr: "0 9 * * *", ProjectID: kite, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	remove := func(want int, edit func(*http.Request)) string {
		t.Helper()
		w := webCall(t, h, "DELETE", "/api/v1/projects?id="+kite, nil, edit)
		if w.Code != want {
			t.Fatal(w.Code, w.Body)
		}
		return w.Body.String()
	}
	remove(401, func(r *http.Request) { r.Header.Del("X-Alex-Web"); r.RemoteAddr = "192.0.2.2:5000" })
	if why := remove(409, viaDomain); !strings.Contains(why, "「每日巡检」") {
		t.Error(why)
	}
	if got := listedIn(t, h, id); got != "Kite:" {
		t.Errorf("not deleted, and it is in %q", got)
	}
	task.Enabled = false
	if err = h.store.UpdateTrigger(t.Context(), task); err != nil {
		t.Fatal(err)
	}
	remove(200, viaDomain)
	remove(404, viaDomain)
	if projects, err := h.store.ListProjects(t.Context()); err != nil || len(projects) != 0 {
		t.Errorf("%v, %v", projects, err)
	}
	if got := listedIn(t, h, id); got != "" {
		t.Errorf("it is in %q", got)
	}
	if at, err := h.store.MissionWorkspace(t.Context(), goal.ID, 1); err != nil || at.ProjectID != "" || at.Node != mac.id || at.CWD != hostedRepo {
		t.Errorf("the goal is done at %+v, %v", at, err)
	}
	mac.answers(turn, "改短了。")
	if sess, err := h.store.GetLatestSessionByThread(t.Context(), id); err != nil || sess.ID != turn.SessionID {
		t.Errorf("another session: %+v, %v", sess, err)
	}
}

// What is at work goes on where it was, and is listed in the other project at once.
func TestAProjectIsMergedWhileItIsAtWork(t *testing.T) {
	h, mac := ownerDesk(t)
	ids := map[string]string{}
	for name, folders := range map[string][]store.ProjectFolder{"Drill": {{NodeID: mac.id, Path: hostedRepo, VCS: "git"}}, "Alex": nil} {
		id, err := h.store.SaveProject(t.Context(), store.Project{Name: name, Folders: folders})
		if err != nil {
			t.Fatal(err)
		}
		ids[name] = id
	}
	id := chat(t, h, "标签太长", withCC(nil)).ThreadID
	turn := mac.dispatched(1)
	if w := webCall(t, h, "PUT", "/api/v1/threads/"+string(id)+"/project", map[string]any{"project": ids["Drill"]}, viaDomain); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	merge := func(want int, from, into string, edit func(*http.Request)) {
		t.Helper()
		if w := webCall(t, h, "POST", "/api/v1/projects/merge", map[string]any{"from": from, "into": into}, edit); w.Code != want {
			t.Fatal(w.Code, w.Body)
		}
	}
	merge(401, ids["Drill"], ids["Alex"], func(r *http.Request) { r.Header.Del("X-Alex-Web"); r.RemoteAddr = "192.0.2.2:5000" })
	merge(400, ids["Drill"], "", viaDomain)
	merge(409, ids["Drill"], ids["Drill"], viaDomain)
	merge(200, ids["Drill"], ids["Alex"], viaDomain)
	merge(404, ids["Drill"], ids["Alex"], viaDomain)
	if got := listedIn(t, h, id); got != "Alex:" {
		t.Errorf("it is in %q", got)
	}
	mac.answers(turn, "改短了。")
	if sess, err := h.store.GetLatestSessionByThread(t.Context(), id); err != nil || sess.ID != turn.SessionID {
		t.Errorf("another session: %+v, %v", sess, err)
	}
}

// Those about one matter go together, and taking it back puts each where it was, not all
// in one place.
func TestFilingAMatterCanBeTakenBack(t *testing.T) {
	h, mac := ownerDesk(t)
	ids := map[string]string{}
	for _, name := range []string{"Kite", "Redis"} {
		id, err := h.store.SaveProject(t.Context(), store.Project{Name: name})
		if err != nil {
			t.Fatal(err)
		}
		ids[name] = id
	}
	first := chat(t, h, "风筝的说明书", withCC(nil)).ThreadID
	mac.answers(mac.dispatched(1), "写好了。")
	second := chat(t, h, "说明书加一页", withCC(nil)).ThreadID
	mac.answers(mac.dispatched(2), "加了。")
	if _, err := h.store.FileInProject(t.Context(), first, store.Filed{Project: ids["Kite"], By: store.FiledByAlex}); err != nil {
		t.Fatal(err)
	}
	puts(t, h, "PUT", "threads/"+string(second)+"/topic", map[string]any{"with": first})
	put := func(body map[string]any, want int) (out struct{ Was []store.WasFiled }) {
		t.Helper()
		w := webCall(t, h, "PUT", "/api/v1/threads/"+string(second)+"/project", body, viaDomain)
		if w.Code != want {
			t.Fatal(w.Code, w.Body)
		}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return out
	}
	was := put(map[string]any{"project": ids["Redis"]}, 200).Was
	if a, b := listedIn(t, h, first), listedIn(t, h, second); a != "Redis:" || b != "Redis:" || len(was) != 2 {
		t.Fatalf("one is in %q, the other in %q, moved %v", a, b, was)
	}
	put(map[string]any{"back": []map[string]string{{"id": string(first), "project": "prj_none", "by": "owner"}}}, 404)
	put(map[string]any{"back": []map[string]string{{"id": string(first), "by": "someone"}}}, 400)
	put(map[string]any{}, 400)
	put(map[string]any{"back": was}, 200)
	if a, b := listedIn(t, h, first), listedIn(t, h, second); a != "Kite:alex" || b != "" {
		t.Errorf("taken back, one is in %q, the other in %q", a, b)
	}
}

// A goal that is put off where nobody said where to work is done in the default project.
// That says nothing about what it is on: not when it is written down, and not once the
// conversation has gone on in that project's directory. A project he chooses does.
func TestDefaultProjectIsNotWhatAConversationIsAbout(t *testing.T) {
	h, mac := ownerDesk(t)
	kite, err := h.store.SaveProject(t.Context(), store.Project{Name: "Kite"})
	if err != nil {
		t.Fatal(err)
	}
	judge := &projectJudge{sure: 0.5, word: "风筝", name: "Kite"}
	judge.serve(t, h)
	about := chat(t, h, "风筝的侧栏标签太长了", withCC(nil))
	first := mac.dispatched(1)
	other := chat(t, h, "这个地方的颜色太深", withCC(nil))
	second := mac.dispatched(2)
	home, err := h.store.SaveProject(t.Context(), store.Project{Name: "app", Folders: []store.ProjectFolder{{NodeID: mac.id, Path: hostedRepo, VCS: "git"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err = h.store.SetProjectPolicy(t.Context(), home, &store.ProjectPolicy{NodeID: mac.id, Repository: hostedRepo, Check: "regression", Finish: "commit", Branch: "main", Default: true}); err != nil {
		t.Fatal(err)
	}
	wait := map[string]any{"action": "wait", "until": "time", "seconds": 3600, "then": "核对上线了没有"}
	asks(t, h, first, wait)
	asks(t, h, second, wait)
	asks(t, h, second, map[string]any{"action": "later", "goal": "把颜色改浅"})

	byDefault, err := h.store.InDefaultProject(t.Context())
	if err != nil || len(byDefault) != 3 {
		t.Fatalf("by default: %v, %v", byDefault, err)
	}
	for mid := range byDefault { // the work is still done there
		if w, err := h.store.MissionWorkspace(t.Context(), mid, 1); err != nil || w.ProjectID != home {
			t.Errorf("%s is in %q, %v", mid, w.ProjectID, err)
		}
	}
	if _, err = h.store.Writer().ExecContext(t.Context(), `UPDATE sessions SET cwd=?`, hostedRepo); err != nil {
		t.Fatal(err)
	}
	for _, id := range []domain.ThreadID{about.ThreadID, other.ThreadID} {
		if got := listedIn(t, h, id); got != "" {
			t.Errorf("listed in %q because it waits", got)
		}
	}
	judge.says(0.99)
	if w := webCall(t, h, "POST", "/api/v1/projects", map[string]any{"name": "Redis", "folders": []any{}}, viaDomain); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	soonIn(t, h, about.ThreadID, "Kite:alex")
	if got := listedIn(t, h, other.ThreadID); got != "" {
		t.Errorf("what is about nothing known is in %q", got)
	}

	th, err := h.store.GetThread(t.Context(), other.ThreadID)
	if err != nil {
		t.Fatal(err)
	}
	for _, to := range []struct{ id, name string }{{kite, "Kite:"}, {home, "app:"}} {
		if err = h.store.ChangeMission(t.Context(), th.MissionID, store.MissionChange{Revision: 1, ProjectID: &to.id}); err != nil {
			t.Fatal(err)
		}
		if got := listedIn(t, h, other.ThreadID); got != to.name {
			t.Errorf("he put the goal in %s, it is listed in %q", to.name, got)
		}
	}
}

// What he files himself, here or on a device, tells about the next one, and of that what is
// most like it. What Alex only guessed tells nothing.
func TestWhatHeFiledTellsAboutTheNextOne(t *testing.T) {
	h, mac := ownerDesk(t)
	oncall, err := h.store.SaveProject(t.Context(), store.Project{Name: "值班"})
	if err != nil {
		t.Fatal(err)
	}
	found := protocol.DeviceSessions{Sources: []protocol.SessionSource{{Source: "codex"}}}
	var filed []store.SessionInProject
	for i, title := range []string{"磁盘扩容", "整理周报", "群申请", "热点排查", "接口超时", "慢任务", "网络抖动"} {
		id := fmt.Sprintf("s%d", i)
		found.Sessions = append(found.Sessions, protocol.DeviceSession{Source: "codex", ID: id, Title: title, Updated: time.Now().Add(time.Duration(i) * time.Hour)})
		filed = append(filed, store.SessionInProject{Source: "codex", ID: id, Project: oncall})
	}
	if err = h.store.SaveDeviceSessions(t.Context(), mac.id, found, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err = h.store.FileDeviceSessions(t.Context(), mac.id, filed, store.ByOwner.By); err != nil {
		t.Fatal(err)
	}
	guessed := chat(t, h, "磁盘坏了一块", withCC(nil)).ThreadID
	if _, err = h.store.FileInProject(t.Context(), guessed, store.Filed{Project: oncall, By: store.FiledByAlex}); err != nil {
		t.Fatal(err)
	}
	hints, err := projectHints(t.Context(), h, []store.Project{{ID: oncall, Name: "值班"}}, "", decide.Matter{First: "磁盘使用率超过 85%"})
	if err != nil {
		t.Fatal(err)
	}
	if got := hints[0].Recent; len(got) != likeTitles || got[0] != "磁盘扩容" || slices.Contains(got, "磁盘坏了一块") {
		t.Errorf("it goes by %q", got)
	}
}

// Not sure enough, it offers the likeliest, even if it would rather say that there is none.
// It offers nothing any more once he chose, also if he chose none.
func TestUnsureItOffersTheLikeliest(t *testing.T) {
	projects := []store.Project{{ID: "a"}, {ID: "b"}, {ID: "c"}, {ID: "d"}, {ID: "e"}}
	odds := map[string]float64{"none": 0.9, "P1": 0.001, "P2": 0.05, "P4": 0.03, "P5": 0.002}
	if got := likeliest(projects, decide.Answer{Choice: "none", Sure: 0.9, Odds: odds}); !slices.Equal(got, []string{"b", "d", "e"}) {
		t.Errorf("it offers %q", got)
	}
	h, _ := ownerDesk(t)
	kite, err := h.store.SaveProject(t.Context(), store.Project{Name: "Kite"})
	if err != nil {
		t.Fatal(err)
	}
	(&projectJudge{sure: 0.6, word: "风筝", name: "Kite"}).serve(t, h)
	id := chat(t, h, "风筝的标签太长", withCC(nil)).ThreadID
	offered := func() string {
		w := webCall(t, h, "GET", "/api/v1/threads/"+string(id), nil, viaDomain)
		var page struct {
			Guesses []whichProject `json:"project_guesses"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &page); w.Code != 200 || err != nil {
			t.Fatal(w.Code, w.Body, err)
		}
		var names []string
		for _, one := range page.Guesses {
			names = append(names, one.Name)
		}
		return strings.Join(names, ",")
	}
	for range 300 {
		if offered() != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := offered(); got != "Kite" || listedIn(t, h, id) != "" {
		t.Fatalf("it offers %q and is in %q", got, listedIn(t, h, id))
	}
	for _, to := range []string{kite, ""} {
		if w := webCall(t, h, "PUT", "/api/v1/threads/"+string(id)+"/project", map[string]any{"project": to}, viaDomain); w.Code != 200 {
			t.Fatal(w.Code, w.Body)
		}
		if got := offered(); got != "" {
			t.Errorf("he chose %q and is offered %q", to, got)
		}
	}
}
