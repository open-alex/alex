package store

import (
	"github.com/open-alex/alex/internal/domain"
	"testing"
)

func TestRepositoryImportIdempotence(t *testing.T) {
	ctx := t.Context()
	s, _ := openTestStore(t)
	if e := s.UpsertNode(ctx, domain.Node{ID: "node", Name: "node", Status: domain.NodeOnline}); e != nil {
		t.Fatal(e)
	}
	paths := []string{"/a/service", "/b/service", "/a/service"}
	if _, e := s.ImportRepositories(ctx, "node", []string{"/before/fail", "relative"}); e == nil {
		t.Fatal("non-absolute directory")
	}
	for _, want := range []int{2, 0} {
		n, e := s.ImportRepositories(ctx, "node", paths)
		if e != nil || n != want {
			t.Fatal(n, e)
		}
	}
	p, e := s.ListProjects(ctx)
	if e != nil || len(p) != 2 || p[0].Name != "service" || p[1].Name != "service (2)" || p[0].Folders[0].WorkdirID == p[1].Folders[0].WorkdirID {
		t.Fatal(p, e)
	}
}
