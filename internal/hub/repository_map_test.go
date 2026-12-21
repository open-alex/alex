package hub

import (
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
	"testing"
)

func TestRepositoryMapMultipleNodes(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	s := repositoryState{}
	var folders []store.ProjectFolder
	for _, id := range []domain.NodeID{"n1", "n2"} {
		if e := h.store.UpsertNode(ctx, domain.Node{ID: id, Name: string(id), Status: domain.NodeOnline}); e != nil {
			t.Fatal(e)
		}
		c := protocol.RepositoryIdentity{Path: "/a/app", Main: "/a/app", Remote: "example.invalid/team/app"}
		local := protocol.RepositoryIdentity{Path: "/b/app", Main: "/b/app"}
		s.Nodes = append(s.Nodes, repositoryNode{Node: id, Data: protocol.RepositoryInventory{Copies: []protocol.RepositoryIdentity{c, local}}})
		folders = append(folders, store.ProjectFolder{NodeID: id, VCS: "git", Path: c.Path, GitRoot: c.Path})
	}
	groups := s.groups()
	if len(groups) != 3 {
		t.Fatal("unrelated checkouts merged")
	}
	for _, g := range groups {
		if g.Remote != "" && len(g.Locations) != 2 {
			t.Fatal("split remote")
		}
	}
	id, e := h.store.LinkRepositoryFolders(ctx, "", "product", folders)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = h.store.LinkRepositoryFolders(ctx, id, "", folders); e != nil {
		t.Fatal(e)
	}
	projects, e := h.store.ListProjects(ctx)
	if e != nil || len(projects) != 1 || len(projects[0].Folders) != 2 {
		t.Fatal("duplicate association", e)
	}
}
