package sag2

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/open-alex/alex/internal/domain"
)

func TestArchivesCannotDisplaceCurrentMatches(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	idx, err := Open(ctx, filepath.Join(dir, "index.db"), filepath.Join(dir, "knowledge"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = idx.Close() }()
	idx.SetScorer(LocalEvidenceScore)
	for i := 0; i <= 80; i++ {
		d := Document{AgentID: "primary", Kind: "archive", ID: fmt.Sprintf("archive_%d", i), Title: "invoice", Body: "invoice", VisibilityRank: domain.VisibilityPrivate}
		if i == 80 {
			d.Kind = "doc"
			d.Title = "current"
			d.ID = "current"
			d.Body = "The current policy mentions invoice in a longer passage"
		}
		if _, _, e := idx.WriteDoc(ctx, d, 1); e != nil {
			t.Fatal(e)
		}
	}
	for _, archives := range []bool{true, false} {
		r, e := idx.Search(ctx, SearchRequest{AgentID: "primary", Query: "invoice", MaxVisibilityRank: domain.VisibilityPrivate, IncludeArchive: archives, Limit: 2})
		if e != nil || len(r.Hits) == 0 || r.Hits[0].DocID != "current" || (len(r.Hits) > 1) != archives {
			t.Fatalf("archives=%t: %+v %v", archives, r.Hits, e)
		}
	}
}

func TestArchiveSearchAfterSourceRemoval(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	idx, e := Open(ctx, filepath.Join(dir, "index.db"), filepath.Join(dir, "knowledge"))
	if e != nil {
		t.Fatal(e)
	}
	defer func() { _ = idx.Close() }()
	d, _, e := idx.WriteDoc(ctx, Document{AgentID: "primary", Kind: "archive", ID: "archive_test", Title: "invoice", Body: "invoice verified", VisibilityRank: domain.VisibilityPrivate}, 1)
	if e != nil {
		t.Fatal(e)
	}
	req := SearchRequest{AgentID: "primary", Query: "invoice", MaxVisibilityRank: domain.VisibilityPrivate, IncludeArchive: true}
	if r, e := idx.Search(ctx, req); e != nil || len(r.Hits) != 1 {
		t.Fatal(e, r)
	}
	if e := os.Remove(filepath.Join(idx.KnowledgeDir(), d.Path)); e != nil {
		t.Fatal(e)
	}
	if r, e := idx.Search(ctx, req); e != nil || len(r.Hits) != 0 {
		t.Fatal("removed source still visible", e, r)
	}
}
