package sag2

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

func TestCorrectedKnowledgeSurvivesRebuild(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	db, dir := filepath.Join(root, "cache.db"), filepath.Join(root, "knowledge")
	idx, err := Open(ctx, db, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = idx.Close() }()
	var original, current string
	for _, day := range []string{"Friday", "Monday"} {
		d, old, e := idx.WriteDoc(ctx, Document{AgentID: "sample", Kind: "memory", TrustOrigin: domain.TrustDomainOwner, Title: "Weekly project review schedule", Body: "The project planning meeting for the whole team takes place every " + day, VisibilityRank: domain.VisibilityPrivate}, 0.72)
		if e != nil {
			t.Fatal(e)
		}
		if original == "" {
			original = d.ID
		} else if old != original {
			t.Fatal("missing replacement")
		}
		current = d.ID
	}
	check := func() {
		t.Helper()
		got, e := idx.OwnerMemories(ctx, "sample", "project planning")
		if e != nil || len(got) != 1 || !strings.Contains(got[0], "Monday") {
			t.Fatalf("stale memory: %v %v", got, e)
		}
		d, e := idx.ReadDoc(ctx, original, domain.VisibilityPrivate)
		if e != nil || d.Status != "superseded" || d.SupersededBy != current {
			t.Fatalf("missing history %v %v", d, e)
		}
	}
	check()
	if err = idx.Close(); err != nil {
		t.Fatal(err)
	}
	idx, err = Open(ctx, filepath.Join(root, "fresh.db"), dir)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err = idx.Rebuild(ctx); err != nil {
			t.Fatal(err)
		}
		check()
	}
}

func TestKnowledgeUndoAndScope(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	idx, err := Open(ctx, filepath.Join(t.TempDir(), "cache.db"), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = idx.Close() }()
	d, _, err := idx.WriteDoc(ctx, Document{AgentID: "sample", Kind: "memory", TrustOrigin: domain.TrustDomainOwner, Title: "每周例会", Body: "每周五开会", VisibilityRank: domain.VisibilityPrivate}, 1)
	if err != nil {
		t.Fatal(err)
	}
	version := revision(d)
	if _, err = idx.Correct(ctx, "other", d.ID, version, "越权"); err == nil {
		t.Fatal("cross-agent edit")
	}
	if _, err = idx.Correct(ctx, "sample", d.ID, "stale", "冲突"); err == nil {
		t.Fatal("stale edit")
	}
	next, err := idx.Correct(ctx, "sample", d.ID, version, "每周一开会")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = idx.Correct(ctx, "sample", d.ID, version, "覆盖"); err == nil {
		t.Fatal("superseded revision reused")
	}
	gen, err := idx.Generation(ctx)
	if gen == "" || err != nil {
		t.Fatal("no revocation epoch")
	}
	if err = idx.ForgetOwned(ctx, "sample", next.ID, revision(next)); err != nil {
		t.Fatal(err)
	}
	after, err := idx.Generation(ctx)
	if err != nil || after == gen {
		t.Fatal("forget did not invalidate transcript")
	}
	if _, err = idx.ReadDoc(ctx, next.ID, 2); err == nil {
		t.Fatal("forgotten doc visible")
	}
	if err = idx.Restore(ctx, "other", next.ID); err == nil {
		t.Fatal("cross-agent undo")
	}
	if err = idx.Restore(ctx, "sample", next.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = idx.Rebuild(ctx); err != nil {
		t.Fatal(err)
	}
	check, err := idx.OwnerMemories(ctx, "sample", "例会")
	if err != nil || len(check) != 1 || check[0] != "每周一开会" {
		t.Fatalf("%v %v", check, err)
	}
	trash, err := idx.Forget(ctx, next.ID)
	if err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().Add(-24 * time.Hour)
	if err = os.Chtimes(trash, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	if err = idx.Restore(ctx, "sample", next.ID); err == nil {
		t.Fatal("restored after deadline")
	}
}

func TestRecoverInterruptedCorrection(t *testing.T) {
	ctx := t.Context()
	dir, db := t.TempDir(), filepath.Join(t.TempDir(), "cache.db")
	idx, err := Open(ctx, db, dir)
	if err != nil {
		t.Fatal(err)
	}
	d, _, err := idx.WriteDoc(ctx, Document{AgentID: "a", Title: "会议", Body: "周五", Kind: "memory", VisibilityRank: 2}, 1)
	if err != nil {
		t.Fatal(err)
	}
	next := d
	next.ID = "new"
	next.Path = docPath(next)
	next.Body = "周一"
	if err = idx.persistReplacement(d, next); err != nil {
		t.Fatal(err)
	}
	if _, err = idx.OwnerMemories(ctx, "a", "会议"); err == nil {
		t.Fatal("must not serve stale memory during recovery")
	}
	if err = idx.Close(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		idx, err = Open(ctx, db, dir)
		if err != nil {
			t.Fatal(err)
		}
		hits, err := idx.OwnerMemories(ctx, "a", "会议")
		if err != nil || len(hits) != 1 || hits[0] != "周一" {
			t.Fatal(hits, err)
		}
		if err = idx.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
