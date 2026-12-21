package main

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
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
