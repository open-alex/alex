package hub

import (
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

func TestARepositoryBringsOneCopyPerDevice(t *testing.T) {
	at := func(path, main string, sessions int) protocol.RepositoryIdentity {
		return protocol.RepositoryIdentity{Path: path, Main: main, Remote: "example.com/team/app", Sessions: sessions}
	}
	closed := at("/closed", "/closed", 99)
	closed.DiscoveryOnly = true
	s := repositoryState{Nodes: []repositoryNode{
		{Node: "a", Data: protocol.RepositoryInventory{Copies: []protocol.RepositoryIdentity{at("/wt/one", "/app", 9), closed, at("/app", "/app", 1), at("/clone", "/clone", 0)}}},
		{Node: "b", Data: protocol.RepositoryInventory{Copies: []protocol.RepositoryIdentity{at("/wt/x", "/app", 1), at("/wt/y", "/app", 4)}}},
	}}
	id := s.groups()[0].ID
	paths := func(manual ...store.ProjectFolder) string {
		t.Helper()
		got, err := expandSelection(s, []string{id}, manual)
		if err != nil {
			t.Fatal(err)
		}
		out := ""
		for _, f := range got {
			out += string(f.NodeID) + f.Path + " "
		}
		return out
	}
	if got := paths(); got != "a/app b/wt/y " {
		t.Error(got)
	}
	if got := paths(store.ProjectFolder{NodeID: "a", Path: "/wt/one", RepositoryID: id}); got != "a/wt/one b/wt/y " {
		t.Error("he had chosen another one there: " + got)
	}

	// A conversation in a worktree is still one of the project.
	h := newTestHub(t)
	if err := h.saveRepoState(t.Context(), &s); err != nil {
		t.Fatal(err)
	}
	app := store.Project{ID: "app", Folders: []store.ProjectFolder{{NodeID: "a", Path: "/app", RepositoryID: id}}}
	docs := store.Project{ID: "docs", Folders: []store.ProjectFolder{{NodeID: "a", Path: "/clone"}}}
	dirs := dirsOf(t.Context(), h, []store.Project{app, docs})
	for path, want := range map[string]string{"/wt/one/web": "app", "/app": "app", "/clone": "docs", "/closed": "", "/elsewhere": ""} {
		if got, _ := store.MatchProject(dirs, domain.NodeID("a"), []string{path}); got.ID != want {
			t.Errorf("%s is in %q, not %q", path, got.ID, want)
		}
	}
}
