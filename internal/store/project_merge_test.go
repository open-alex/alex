package store

import (
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
)

func TestOneProjectGoesIntoAnother(t *testing.T) {
	ctx := t.Context()
	s, _ := openTestStore(t)
	if err := s.UpsertNode(ctx, domain.Node{ID: "nod_mac", Name: "mac"}); err != nil {
		t.Fatal(err)
	}
	git := func(path, repo string) ProjectFolder {
		return ProjectFolder{NodeID: "nod_mac", Path: path, GitRoot: path, VCS: "git", RepositoryID: repo}
	}
	save := func(p Project) string {
		t.Helper()
		id, err := s.SaveProject(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	drill := save(Project{Name: "演练", Folders: []ProjectFolder{git("/old/app", "aaaaaaaa"), git("/shared", "bbbbbbbb")}, Repositories: []RepositoryLink{{ID: "aaaaaaaa", Primary: true}, {ID: "bbbbbbbb", Alias: "kit"}}})
	alex := save(Project{Name: "Alex", Description: "留着", Folders: []ProjectFolder{git("/new/app", "cccccccc"), git("/shared", "bbbbbbbb")}, Repositories: []RepositoryLink{{ID: "cccccccc", Primary: true}, {ID: "bbbbbbbb", Alias: "own"}}})
	goal := func(project string, byDefault bool, at ProjectFolder) domain.MissionID {
		t.Helper()
		m, _, err := s.CreateMissionAt(ctx, domain.Mission{Title: "事", AgentID: "a"}, "做", nil, nil, project, byDefault, at)
		if err != nil {
			t.Fatal(err)
		}
		return m.ID
	}
	loose, unsaid, placed, own := goal(drill, false, ProjectFolder{}), goal(drill, true, ProjectFolder{}), goal(drill, false, ProjectFolder{NodeID: "nod_mac", Path: "/notes"}), goal(alex, false, ProjectFolder{})
	ch, err := s.UpsertChat(ctx, domain.Chat{Channel: "web", ExternalChatID: "main", AgentID: "a"})
	if err != nil {
		t.Fatal(err)
	}
	th, err := s.CreateThread(ctx, domain.Thread{ChatID: ch.ID, AgentID: "a"}, ByOwner)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.FileInProject(ctx, th.ID, Filed{Project: drill, By: ByOwner.By}); err != nil {
		t.Fatal(err)
	}
	task, err := s.CreateTrigger(ctx, domain.Trigger{AgentID: "a", Name: "巡检", Kind: "cron", ScheduleExpr: "0 9 * * *", ProjectID: drill, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}

	// Refused, it has changed nothing.
	if err = s.MergeProject(ctx, drill, alex); err == nil || !strings.Contains(err.Error(), "「巡检」") {
		t.Fatal("a scheduled task would run elsewhere:", err)
	}
	if err = s.MergeProject(ctx, alex, alex); err == nil {
		t.Fatal("merged into itself")
	}
	if err = s.MergeProject(ctx, drill, "prj_none"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if all, err := s.ListProjects(ctx); err != nil || len(all) != 2 || len(all[0].Folders) != 2 {
		t.Fatalf("%+v %v", all, err)
	}

	task.Enabled = false
	if err = s.UpdateTrigger(ctx, task); err != nil {
		t.Fatal(err)
	}
	if err = s.MergeProject(ctx, drill, alex); err != nil {
		t.Fatal(err)
	}
	all, err := s.ListProjects(ctx)
	if err != nil || len(all) != 1 {
		t.Fatalf("%+v %v", all, err)
	}
	p := all[0]
	var paths, primary, aliases []string
	for _, f := range p.Folders {
		paths = append(paths, f.Path)
	}
	for _, r := range p.Repositories {
		if aliases = append(aliases, r.Alias); r.Primary {
			primary = append(primary, r.ID)
		}
	}
	if p.ID != alex || p.Name != "Alex" || p.Description != "留着" || len(p.MissionIDs) != 4 || !slices.Equal(paths, []string{"/new/app", "/shared", "/old/app"}) ||
		!slices.Equal(primary, []string{"cccccccc"}) || !slices.Equal(aliases, []string{"app-aaaaaa", "own", "app"}) {
		t.Fatalf("%+v", p)
	}
	for id, dir := range map[domain.MissionID]string{loose: "/old/app", unsaid: "/old/app", placed: "/notes", own: ""} {
		if w, err := s.MissionWorkspace(ctx, id, 1); err != nil || w.ProjectID != alex || w.CWD != dir || (w.Node != "") != (dir != "") {
			t.Errorf("%q: %+v %v", dir, w, err)
		}
	}
	if by, err := s.InDefaultProject(ctx); err != nil || !by[unsaid] || by[loose] {
		t.Errorf("%v %v", by, err)
	}
	if at, err := s.FiledThreads(ctx, []domain.ThreadID{th.ID}); err != nil || at[th.ID] != (Filed{Project: alex, By: ByOwner.By}) {
		t.Errorf("%+v %v", at, err)
	}
	if tr, err := s.GetTrigger(ctx, task.ID); err != nil || tr.ProjectID != alex {
		t.Errorf("%+v %v", tr, err)
	}
	if err = s.MergeProject(ctx, drill, alex); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("twice:", err)
	}
}

// What is new in a project is done where it was before.
func TestAMergeDoesNotMoveNewWork(t *testing.T) {
	ctx := t.Context()
	s, _ := openTestStore(t)
	if err := s.UpsertNode(ctx, domain.Node{ID: "nod_mac", Name: "mac"}); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, p := range []Project{
		{Name: "笔记", Folders: []ProjectFolder{{NodeID: "nod_mac", Path: "/notes"}}},
		{Name: "程序", Folders: []ProjectFolder{{NodeID: "nod_mac", Path: "/app", GitRoot: "/app", VCS: "git", RepositoryID: "aaaaaaaa"}}},
		{Name: "空的"},
	} {
		id, err := s.SaveProject(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	notes, app, bare := ids[0], ids[1], ids[2]
	if err := s.MergeProject(ctx, app, notes); err == nil || !strings.Contains(err.Error(), "反过来") {
		t.Fatal(err)
	}
	if err := s.MergeProject(ctx, notes, app); err != nil {
		t.Fatal(err)
	}
	if err := s.MergeProject(ctx, app, bare); err != nil {
		t.Fatal(err)
	}
	all, err := s.ListProjects(ctx)
	if err != nil || len(all) != 1 || all[0].Name != "空的" {
		t.Fatalf("%+v %v", all, err)
	}
	if at, _ := all[0].mainFolder(); at.Path != "/app" || len(all[0].Folders) != 2 {
		t.Fatalf("%+v", all[0])
	}
}
