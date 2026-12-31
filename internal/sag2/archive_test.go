package sag2

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/testprog"
)

// A detached maintenance process can recreate objects/pack after an
// archive has finished and its temporary ledger is being removed.
func TestLedgerWaitsForGitMaintenance(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "knowledge")
	probe := `#!/bin/sh
printf '%s\n' "$*" >> "$HOME/commands"
`
	if err := testprog.WriteFile(filepath.Join(root, "git"), []byte(probe), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", root)
	if err := recordChange(t.Context(), dir, "write", change{"sample", "digest"}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(ledgerPath(dir), "commands"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), " commit ") {
		t.Fatalf("missing commit: %s", raw)
	}
	for line := range strings.Lines(string(raw)) {
		if !strings.Contains(line, "-c maintenance.autoDetach=false ") || !strings.Contains(line, "-c gc.autoDetach=false ") {
			t.Fatalf("ledger command can outlive its caller: %s", line)
		}
	}
}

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

func TestArchiveRepairsMissingIndexWithoutResurrectingForgotten(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	idx, err := Open(ctx, filepath.Join(dir, "index.db"), filepath.Join(dir, "knowledge"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = idx.Close() }()
	d := Document{ID: "arch_one", AgentID: "owner", Kind: "archive", Title: "核验项目", Body: "按时间验收", SourceRef: "mission:one#1", VisibilityRank: domain.VisibilityPrivate, TrustOrigin: domain.TrustDomainOwner}
	if ok, err := idx.ArchiveOnce(ctx, d); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if _, err = idx.writer.ExecContext(ctx, "DELETE FROM sag2_docs WHERE id=?", d.ID); err != nil {
		t.Fatal(err)
	}
	if ok, e := idx.ArchiveOnce(ctx, d); e != nil || ok {
		t.Fatal(ok, e)
	}
	list, err := idx.Inventory(ctx, d.AgentID)
	if err != nil || len(list) != 1 || list[0].Content != d.Body {
		t.Fatalf("index recovery %v %+v", err, list)
	}
	if err = idx.ForgetOwned(ctx, d.AgentID, d.ID, list[0].Version); err != nil {
		t.Fatal(err)
	}
	if ok, e := idx.ArchiveOnce(ctx, d); e != nil || ok {
		t.Fatal(ok, e)
	}
	list, err = idx.Inventory(ctx, d.AgentID)
	if err != nil || len(list) != 1 || list[0].Status != "forgotten" {
		t.Fatal("resurrected", list, err)
	}
}
