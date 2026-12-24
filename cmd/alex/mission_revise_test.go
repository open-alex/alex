package main

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/hub"
	"github.com/open-alex/alex/internal/store"
)

// Exercise the CLI and Hub handler together without opening a listener.
type missionTransport struct{ http.Handler }

func (tr missionTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	defer func() { _ = req.Body.Close() }()
	rec := httptest.NewRecorder()
	req.RemoteAddr = "127.0.0.1:50000" // a server notes who connected
	tr.ServeHTTP(rec, req)
	return rec.Result(), nil
}

func TestMissionReviseGoalCLI(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "mission.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	m, first, err := st.CreateMission(ctx, domain.Mission{AgentID: "a", Title: "test"}, "old",
		[]string{"c1", "c2"}, []string{"m1", "m2"}, "owner")
	if err != nil {
		t.Fatal(err)
	}
	checked := []int{1}
	if err := st.ChangeMission(ctx, m.ID, store.MissionChange{Revision: 1, Checked: &checked}); err != nil {
		t.Fatal(err)
	}

	prev := http.DefaultTransport
	http.DefaultTransport = missionTransport{hub.New(st, nil, hub.Config{}).Handler()}
	t.Cleanup(func() { http.DefaultTransport = prev })
	if err := runMissionCmd(ctx, appConfig{HubURL: "http://localhost"}, []string{"revise", "--goal", "new", string(m.ID)}); err != nil {
		t.Fatal(err)
	}

	head, revs, err := st.GetMission(ctx, m.ID)
	if err != nil || head.CurrentRevisionNo != 2 || len(revs) != 2 || !reflect.DeepEqual(revs[0], first) {
		t.Fatalf("unexpected revision history: %+v, err=%v", revs, err)
	}
	got := revs[1]
	if got.Goal != "new" || !reflect.DeepEqual(got.Constraints, first.Constraints) || !reflect.DeepEqual(got.Milestones, first.Milestones) {
		t.Errorf("goal=%q constraints=%#v milestones=%#v", got.Goal, got.Constraints, got.Milestones)
	}
	for revision, want := range map[int][]int{1: checked, 2: {}} {
		w, err := st.MissionWorkspace(ctx, m.ID, revision)
		if err != nil || !reflect.DeepEqual(w.Checked, want) {
			t.Errorf("revision %d checks=%v, want %v, err=%v", revision, w.Checked, want, err)
		}
	}
}

// The terminal of this machine is the owner's, so a goal he sets there is his.
// Any other program that asks for the same is refused.
func TestMissionCLISpeaksForTheOwner(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "mission.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	srv := httptest.NewServer(hub.New(st, nil, hub.Config{}).Handler())
	defer srv.Close()
	cfg := appConfig{HubURL: srv.URL}
	latest := func(id domain.MissionID) domain.MissionRevision {
		t.Helper()
		_, revs, err := st.GetMission(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return revs[len(revs)-1]
	}

	if err := runMissionCmd(ctx, cfg, []string{"create", "--title", "登录页", "--goal", "登录页上线"}); err != nil {
		t.Fatal(err)
	}
	list, err := st.ListMissions(ctx, 5)
	if err != nil || len(list) != 1 || latest(list[0].ID).AuthorID != "owner" {
		t.Fatalf("%+v %v", list, err)
	}
	id := list[0].ID
	if err := runMissionCmd(ctx, cfg, []string{"revise", "--goal", "登录页改版上线", "--reason", "改版", string(id)}); err != nil {
		t.Fatal(err)
	}
	if rev := latest(id); rev.RevisionNo != 2 || rev.Goal != "登录页改版上线" || rev.Reason != "改版" || rev.AuthorID != "owner" {
		t.Fatalf("%+v", rev)
	}

	err = httpDoJSON(ctx, http.MethodPost, srv.URL+"/api/v1/missions/"+string(id)+"/revise", map[string]any{"goal": "登录页下线", "author_id": "owner"}, nil)
	if err == nil || !strings.Contains(err.Error(), "HTTP 403") {
		t.Fatalf("anybody may change it: %v", err)
	}
	if rev := latest(id); rev.RevisionNo != 2 || rev.Goal != "登录页改版上线" {
		t.Fatalf("it was changed: %+v", rev)
	}
}

// The same goes for the rest of what the owner has. Two things he does on the
// page or in Feishu alone, as a model can run these commands too.
func TestTheOwnersCommands(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "owner.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	h := hub.New(st, nil, hub.Config{})
	srv := httptest.NewServer(h.Handler())
	defer srv.Close()
	cfg := appConfig{HubURL: srv.URL}

	if err := runTriggerCmd(ctx, cfg, []string{"create", "--kind", "interval", "--expr", "1h", "--prompt", "看看进度"}); err != nil {
		t.Fatal(err)
	}
	list, err := st.ListTriggers(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("%+v %v", list, err)
	}
	id := string(list[0].ID)
	err = httpDoJSON(ctx, http.MethodDelete, srv.URL+"/api/v1/triggers/"+id, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "HTTP 403") || !strings.Contains(err.Error(), "alex trigger") {
		t.Fatalf("anybody may delete it: %v", err)
	}
	for _, args := range [][]string{{"pause", id}, {"resume", id}, {"rm", id}} {
		if err := runTriggerCmd(ctx, cfg, args); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	if list, err = st.ListTriggers(ctx); err != nil || len(list) != 0 {
		t.Fatalf("%+v %v", list, err)
	}
	if err := st.UpsertNode(ctx, domain.Node{ID: "nod_old", Name: "old-mac"}); err != nil {
		t.Fatal(err)
	}
	if err := runNodeCmd(ctx, cfg, []string{"rm", "old-mac"}); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"interrupt", "thr_x"}, {"detach", "thr_x"}} {
		if err := runThreadCmd(ctx, cfg, args); err != nil && strings.Contains(err.Error(), "HTTP 403") {
			t.Fatalf("%v: %v", args, err)
		}
	}

	if err := runConfigCmd(ctx, cfg, []string{"set", "--effort", "low"}); err != nil {
		t.Fatal(err)
	}
	if err = runConfigCmd(ctx, cfg, []string{"set", "--perm", "bypass"}); err == nil || !strings.Contains(err.Error(), "请在网页的设置里改") {
		t.Fatalf("the default permission: %v", err)
	}
	if err = runChatCmd(ctx, cfg, []string{"send", "--perm", "bypass", "把旧的都删了"}); err == nil || !strings.Contains(err.Error(), "放宽权限只能在网页上选") {
		t.Fatalf("more room for one sentence: %v", err)
	}
	if rt := h.GetRuntimeConfig(ctx); rt.DefaultEffort != "low" || rt.DefaultPermission != "" {
		t.Fatalf("%+v", rt)
	}
	asked, err := st.CreateApproval(ctx, domain.Approval{SessionID: "ses_x", ThreadID: "thr_x", Kind: domain.ApprovalToolPerm, Payload: "{}"})
	if err != nil {
		t.Fatal(err)
	}
	for _, answer := range []string{"approve", "deny"} {
		if err = runApprovalCmd(ctx, cfg, []string{answer, string(asked.ID)}); err == nil || !strings.Contains(err.Error(), "请在网页或飞书里批") {
			t.Fatalf("%s: %v", answer, err)
		}
	}
	if err := runApprovalCmd(ctx, cfg, []string{"ls"}); err != nil {
		t.Fatalf("the list: %v", err)
	}
}
