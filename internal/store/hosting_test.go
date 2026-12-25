package store

import (
	"testing"

	"github.com/open-alex/alex/internal/domain"
)

func TestProjectPolicyRequiresRegisteredRepoAndRejectsAmbiguity(t *testing.T) {
	ctx := t.Context()
	s, _ := openTestStore(t)
	if err := s.UpsertNode(ctx, domain.Node{ID: "node1", Name: "local", Status: domain.NodeOnline}); err != nil {
		t.Fatal(err)
	}
	repo := ProjectFolder{Path: "/work/repo", GitRoot: "/work/repo", NodeID: "node1", VCS: "git"}
	id, e := s.SaveProject(ctx, Project{Name: "lab", Folders: []ProjectFolder{repo}})
	if e != nil {
		t.Fatal(e)
	}
	p := ProjectPolicy{NodeID: "node1", Repository: "/work", Check: "regression", Finish: "verify", Default: true}
	if e = s.SetProjectPolicy(ctx, id, &p); e == nil {
		t.Fatal("unregistered checkout accepted")
	}
	p.Repository = repo.Path
	if e = s.SetProjectPolicy(ctx, id, &p); e != nil {
		t.Fatal(e)
	}
	own := p
	own.Check = "npm ci\nnpm test"
	if e = s.SetProjectPolicy(ctx, id, &own); e == nil {
		t.Fatal("more than one line accepted")
	}
	own.Check = "npm ci && npm test"
	if e = s.SetProjectPolicy(ctx, id, &own); e != nil {
		t.Fatal(e)
	}
	if saved, e := s.HostedProjects(ctx); e != nil || len(saved) != 1 || saved[0].Check != own.Check {
		t.Fatalf("%+v %v", saved, e)
	}
	if e = s.SetProjectPolicy(ctx, id, &p); e != nil {
		t.Fatal(e)
	}
	all, e := s.HostedProjects(ctx)
	if e != nil || len(all) != 1 {
		t.Fatalf("%+v %v", all, e)
	}
	inner := all[0]
	inner.ID = "nested"
	inner.Repository += "/tools"
	inner.Default = false
	all = append(all, inner)
	for _, tc := range []struct {
		node  domain.NodeID
		paths []string
		want  string
	}{
		{"node1", []string{"/work/repo/tools/bin"}, "nested"},
		{"node1", []string{"/work/repo/toolset"}, id},
		{"node1", []string{"/work/repo2"}, ""},
		{"other", []string{"/work/repo"}, ""},
		{"", nil, id},
	} {
		pick, ok := MatchProject(all, tc.node, tc.paths)
		if ok != (tc.want != "") || (ok && pick.ID != tc.want) {
			t.Errorf("matched %+v => %s %v", tc, pick.ID, ok)
		}
	}
	clone := inner
	clone.ID = "other"
	all = append(all, clone)
	if _, ok := MatchProject(all, "node1", []string{inner.Repository}); ok {
		t.Fatal("ambiguous project picked")
	}
	if _, e = s.SaveProject(ctx, Project{ID: id, Name: "lab"}); e != nil {
		t.Fatal(e)
	}
	if all, e = s.HostedProjects(ctx); e != nil || len(all) != 0 {
		t.Fatalf("removed folder kept grant %+v %v", all, e)
	}
}

func TestRevisedGoalNeverReplaysOldRepair(t *testing.T) {
	s, _ := openTestStore(t)
	ctx := t.Context()
	m, _, e := s.CreateMission(ctx, domain.Mission{Title: "test", AgentID: "a"}, "old", nil, nil, "owner")
	if e != nil {
		t.Fatal(e)
	}
	next := MissionMailboxItem{AuthorID: "coordinator", Instruction: "返修旧工作"}
	if _, e = s.ChangeControl(ctx, m.ID, ControlChange{State: MissionControl{Revision: 1, Phase: "repairing"}, Enqueue: &next, Now: m.CreatedAt}); e != nil {
		t.Fatal(e)
	}
	if _, _, e = s.ReviseMission(ctx, m.ID, "new", nil, nil, "owner", "调整范围"); e != nil {
		t.Fatal(e)
	}
	claimed, e := s.ClaimNextMissionMailboxItem(ctx, m.ID)
	if e != nil || claimed != nil {
		t.Fatalf("stale work claimed: %+v %v", claimed, e)
	}
	trace, e := s.ListMissionMailbox(ctx, m.ID)
	if e != nil || len(trace) != 1 || trace[0].ID != next.ID || trace[0].Status != "cancelled" {
		t.Fatalf("missing superseded entry %+v %v", trace, e)
	}
}
