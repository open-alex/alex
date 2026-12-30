package store

import (
	"github.com/open-alex/alex/internal/domain"
	"path/filepath"
	"testing"
)

func TestProjectLinkAndAcceptance(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "work.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	p, err := s.SaveProject(ctx, Project{Name: "收件箱"})
	if err != nil {
		t.Fatal(err)
	}
	ch, err := s.UpsertChat(ctx, domain.Chat{Channel: "web", ExternalChatID: "main", AgentID: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	th, err := s.CreateThread(ctx, domain.Thread{ChatID: ch.ID, AgentID: "agent"}, ByOwner)
	if err != nil {
		t.Fatal(err)
	}
	create := func() (domain.Mission, error) {
		m, _, err := s.CreateLinkedMission(ctx, domain.Mission{AgentID: "agent", Title: "整理"}, "分类", nil, []string{"已验收"}, "owner", p, th.ID)
		return m, err
	}
	m, err := create()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := create(); err == nil {
		t.Fatal("duplicate link accepted")
	}
	if list, err := s.ListMissions(ctx, 30); err != nil || len(list) != 1 {
		t.Fatal("creation did not roll back")
	}
	checks := []int{}
	change := MissionChange{Revision: 1, Action: "complete", Checked: &checks}
	if s.ChangeMission(ctx, m.ID, change) == nil {
		t.Fatal("accepted incomplete work")
	}
	checks = []int{0}
	if err := s.ChangeMission(ctx, m.ID, change); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	s = reopened
	w, err := s.MissionWorkspace(ctx, m.ID, 1)
	if err != nil || w.ProjectID != p || len(w.Checked) != 1 {
		t.Fatalf("lost workspace: %+v %v", w, err)
	}
	if got, _, err := s.GetMission(ctx, m.ID); err != nil || got.Status != domain.MissionCompleted {
		t.Fatal("completion lost")
	}
	if err := s.ChangeMission(ctx, m.ID, MissionChange{Revision: 1, Action: "reopen"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ReviseMission(ctx, m.ID, "新目标", nil, nil, "owner", "调整"); err != nil {
		t.Fatal(err)
	}
	if s.ChangeMission(ctx, m.ID, change) == nil {
		t.Fatal("stale acceptance")
	}
	if w, err := s.MissionWorkspace(ctx, m.ID, 2); err != nil || len(w.Checked) != 0 || w.ProjectID != p {
		t.Fatal("revision did not reset checks")
	}
}

// A goal is done where it was written down, until he gives it to another project.
func TestAGoalIsDoneWhereItWasWrittenDown(t *testing.T) {
	ctx := t.Context()
	s, _ := openTestStore(t)
	if err := s.UpsertNode(ctx, domain.Node{ID: "nod_mac", Name: "mac"}); err != nil {
		t.Fatal(err)
	}
	p, err := s.SaveProject(ctx, Project{Name: "日历", Folders: []ProjectFolder{{NodeID: "nod_mac", Path: "/work/calendar"}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, project := range []string{"", p} {
		m, _, err := s.CreateMissionAt(ctx, domain.Mission{Title: "month", AgentID: "a"}, "month 加 --json", nil, nil, project, false, ProjectFolder{NodeID: "nod_mac", Path: "/work/notes"})
		if err != nil {
			t.Fatal(err)
		}
		if w, err := s.MissionWorkspace(ctx, m.ID, 1); err != nil || w.ProjectID != project || w.Node != "nod_mac" || w.CWD != "/work/notes" {
			t.Fatalf("%+v %v", w, err)
		}
		for _, to := range []string{p, project} { // to the one it has already is no change
			if err = s.ChangeMission(ctx, m.ID, MissionChange{Revision: 1, ProjectID: &to}); err != nil {
				t.Fatal(err)
			}
			w, err := s.MissionWorkspace(ctx, m.ID, 1)
			if stays := to == project && project == p; err != nil || w.ProjectID != to || (w.CWD != "") != stays || (w.Node != "") != stays {
				t.Fatalf("%+v %v", w, err)
			}
		}
	}
}

func TestRestoredMissionQueueRequiresReview(t *testing.T) {
	ctx := t.Context()
	s, _ := openTestStore(t)
	m, _, err := s.CreateMission(ctx, domain.Mission{Title: "restore", AgentID: "a"}, "goal", nil, nil, "owner")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"executing", "queued"} {
		if _, _, err := s.EnqueueMissionMailbox(ctx, m.ID, MissionMailboxItem{Instruction: name}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.ClaimNextMissionMailboxItem(ctx, m.ID); err != nil {
		t.Fatal(err)
	}
	snap := filepath.Join(t.TempDir(), "state.db")
	if err := s.Backup(ctx, snap); err != nil {
		t.Fatal(err)
	}
	dst, err := Restore(ctx, snap, filepath.Join(t.TempDir(), "restored.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dst.Close() }()
	items, err := dst.ListMissionMailbox(ctx, m.ID)
	if err != nil || len(items) != 2 {
		t.Fatal("lost instructions")
	}
	for _, it := range items {
		if it.Status != "needs_review" || !it.Restored {
			t.Fatal("restored command not quarantined")
		}
		if _, err := dst.ClaimNextMissionMailboxItem(ctx, m.ID); err != ErrMissionReview {
			t.Fatal("replayed restored work")
		}
		if err := dst.ReviewMissionRun(ctx, m.ID, it.ID); err != nil {
			t.Fatal(err)
		}
		if err := dst.ReviewMissionRun(ctx, m.ID, it.ID); err == nil {
			t.Fatal("duplicate review succeeded")
		}
	}
	if next, err := dst.ClaimNextMissionMailboxItem(ctx, m.ID); next != nil || err != nil {
		t.Fatal("review repeated work")
	}
}

func TestProjectSharedRepositories(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "work.db")
	s, e := Open(ctx, path)
	if e != nil {
		t.Fatal(e)
	}
	if e = s.UpsertNode(ctx, domain.Node{ID: "n", Name: "local"}); e != nil {
		t.Fatal(e)
	}
	for _, name := range []string{"Atlas", "Travel"} {
		p := Project{Name: name, Folders: []ProjectFolder{{NodeID: "n", Path: "/ui", VCS: "git", GitRoot: "/ui", RepositoryID: "ui"}, {NodeID: "n", Path: "/shared", VCS: "git", GitRoot: "/shared", RepositoryID: "kit"}}, Repositories: []RepositoryLink{{ID: "kit", Alias: "shared-" + name, Primary: true, Reason: "manifest"}, {ID: "ui", Alias: "front"}}}
		if _, e = s.SaveProject(ctx, p); e != nil {
			t.Fatal(e)
		}
	}
	if e = s.Close(); e != nil {
		t.Fatal(e)
	}
	s, e = Open(ctx, path)
	if e != nil {
		t.Fatal(e)
	}
	defer func() { _ = s.Close() }()
	projects, e := s.ListProjects(ctx)
	if e != nil || len(projects) != 2 {
		t.Fatal("project read", e)
	}
	for _, p := range projects {
		if len(p.Repositories) != 2 || !p.Repositories[0].Primary || p.Repositories[0].Alias != "shared-"+p.Name || p.Repositories[0].Reason != "manifest" {
			t.Fatal("lost alias", p.Repositories)
		}
	}
	p := projects[0]
	p.Repositories[0].Alias = "FRONT"
	if _, e = s.SaveProject(ctx, p); e == nil {
		t.Fatal("duplicate alias")
	}
	p.Repositories = p.Repositories[1:]
	p.Folders = p.Folders[:1]
	if _, e = s.SaveProject(ctx, p); e != nil {
		t.Fatal(e)
	}
	projects, e = s.ListProjects(ctx)
	if e != nil || len(projects[0].Repositories) != 1 || len(projects[1].Repositories) != 2 {
		t.Fatal("unlink changed shared project")
	}
	old := projects[0]
	edit := Project{ID: old.ID, Revision: old.Revision, Name: "Atlas 2", Description: "changed",
		Folders: []ProjectFolder{{Path: "/ignored"}}, Repositories: []RepositoryLink{{ID: "ignored"}}}
	if _, e = s.EditProject(ctx, Project{ID: old.ID, Name: "without revision"}); e == nil {
		t.Fatal("accepted edit without revision")
	}
	if _, e = s.EditProject(ctx, edit); e != nil {
		t.Fatal(e)
	}
	if _, e = s.EditProject(ctx, edit); e == nil {
		t.Fatal("stale edit")
	}
	projects, e = s.ListProjects(ctx)
	old.Name, old.Description = edit.Name, edit.Description
	if e != nil || projects[0].Revision != old.RevisionID() {
		t.Fatalf("name edit changed associations: %+v %v", projects, e)
	}
}
