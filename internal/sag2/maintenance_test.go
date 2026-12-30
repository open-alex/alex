package sag2

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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

// Whoever still knows a forgotten entry must not pass it on. A correction takes
// nothing away, and a database from before this was kept cannot tell.
func TestForgettingIsNotCorrecting(t *testing.T) {
	ctx, root := t.Context(), t.TempDir()
	open := func() *Index {
		idx, err := Open(ctx, filepath.Join(root, "cache.db"), filepath.Join(root, "knowledge"))
		if err != nil {
			t.Fatal(err)
		}
		return idx
	}
	idx := open()
	defer func() { _ = idx.Close() }()
	moved := func(do func()) bool {
		t.Helper()
		before, err := idx.ForgottenAt(ctx)
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond)
		do()
		after, err := idx.ForgottenAt(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return after.After(before)
	}
	var d Document
	if moved(func() {
		var err error
		d, _, err = idx.WriteDoc(ctx, Document{ID: "mem_a", AgentID: "sample", Kind: "memory", TrustOrigin: domain.TrustDomainOwner, Title: "交付", Body: "周五交付", VisibilityRank: domain.VisibilityPrivate}, 1)
		if err != nil {
			t.Fatal(err)
		}
		e, err := idx.Correct(ctx, "sample", d.ID, revision(d), "周四交付")
		if err != nil {
			t.Fatal(err)
		}
		if d, err = idx.ReadDoc(ctx, e.ID, domain.VisibilityPrivate); err != nil {
			t.Fatal(err)
		}
	}) {
		t.Fatal("a correction counts as forgetting")
	}
	if !moved(func() {
		if err := idx.ForgetOwned(ctx, "sample", d.ID, revision(d)); err != nil {
			t.Fatal(err)
		}
	}) {
		t.Fatal("nobody can tell that it was forgotten")
	}
	reopen := func() {
		if err := idx.Close(); err != nil {
			t.Fatal(err)
		}
		idx = open()
	}
	if moved(reopen) {
		t.Fatal("a restart counts as forgetting")
	}
	if !moved(func() {
		if _, err := idx.writer.ExecContext(ctx, "DELETE FROM sag2_generation WHERE id=2"); err != nil {
			t.Fatal(err)
		}
		reopen()
	}) {
		t.Fatal("an upgraded database claims that nothing was forgotten before")
	}
}

// A conversation that goes on is told what holds now, and only of what it may have
// heard otherwise.
func TestWhatWasPutRightOrRanOutSince(t *testing.T) {
	ctx, root := t.Context(), t.TempDir()
	idx, err := Open(ctx, filepath.Join(root, "cache.db"), filepath.Join(root, "knowledge"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = idx.Close() }()
	began := time.Now().Add(-time.Hour)
	write := func(title, body, until string) Document {
		d, _, err := idx.WriteDoc(ctx, Document{AgentID: "sample", Kind: "memory", TrustOrigin: domain.TrustDomainOwner, Title: title, Body: body, VisibilityRank: domain.VisibilityPrivate, ValidUntil: until}, 1)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	write("新的", "刚记下的", "")
	write("出差", "在杭州", time.Now().Add(-time.Minute).Format(time.RFC3339))
	write("旧假期", "早就过了", began.Add(-time.Hour).Format(time.RFC3339))
	d := write("交付", "周五交付", "")
	if _, err = idx.Correct(ctx, "sample", d.ID, revision(d), "周四交付"); err != nil {
		t.Fatal(err)
	}
	got, err := idx.Revised(ctx, "sample", began)
	if want := []string{"交付：现在是 周四交付", "出差：已经过期，不再作数"}; err != nil || !slices.Equal(got, want) {
		t.Fatalf("got %q, %v", got, err)
	}
	if got, err = idx.Revised(ctx, "sample", time.Now()); err != nil || len(got) != 0 {
		t.Fatalf("told what it has heard: %q, %v", got, err)
	}
	if got, err = idx.Revised(ctx, "other", began); err != nil || len(got) != 0 {
		t.Fatalf("told somebody else: %q, %v", got, err)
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
	if err = idx.persistReplacement(d.Path, d, next); err != nil {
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

func TestGovernanceExpirationAndRestore(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "knowledge")
	idx, err := Open(ctx, filepath.Join(t.TempDir(), "cache.db"), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = idx.Close() }()
	d, _, err := idx.WriteDoc(ctx, Document{Title: "访问入口", Body: "地址A", Kind: "memory", AgentID: "a", VisibilityRank: 2}, 1)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := t.TempDir()
	raw, err := os.ReadFile(filepath.Join(dir, d.Path))
	if err != nil {
		t.Fatal(err)
	}
	if err = atomicWriteFile(filepath.Join(snapshot, d.Path), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err = ValidateRestore(dir, snapshot); err != nil {
		t.Fatal("current snapshot rejected", err)
	}
	past := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	next, err := idx.Revise(ctx, "a", d.ID, revision(d), d.Body, &past)
	if err != nil {
		t.Fatal(err)
	}
	if err = ValidateRestore(dir, snapshot); err == nil {
		t.Fatal("old snapshot allowed to overwrite correction")
	}
	if _, err = idx.Rebuild(ctx); err != nil {
		t.Fatal(err)
	}
	if hit, e := idx.OwnerMemories(ctx, "a", "访问入口"); e != nil || len(hit) > 0 {
		t.Fatal(hit, e)
	}
	if hit, e := idx.Search(ctx, SearchRequest{AgentID: "a", Query: "访问入口", MaxVisibilityRank: 2}); e != nil || len(hit.Hits) > 0 {
		t.Fatal(hit, e)
	}
	expired, err := idx.ReadDoc(ctx, next.ID, 2)
	if err != nil || expired.Status != "expired" {
		t.Fatal(err, expired.Status)
	}
	future := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	valid, err := idx.Revise(ctx, "a", expired.ID, revision(expired), "地址B", &future)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = idx.Forget(ctx, valid.ID); err != nil {
		t.Fatal(err)
	}
	if err = idx.PurgeForgotten(ctx, "other", valid.ID, revision(valid)); err == nil {
		t.Fatal("wrong owner")
	}
	if err = idx.PurgeForgotten(ctx, "a", valid.ID, revision(valid)); err != nil {
		t.Fatal(err)
	}
	if err = idx.Restore(ctx, "a", valid.ID); err == nil {
		t.Fatal("purged record restored")
	}
	log, err := exec.Command("git", "-C", ledgerPath(dir), "log", "-p", "--format=%s").Output()
	if err != nil || !strings.Contains(string(log), "knowledge: purge") || strings.Contains(string(log), "地址B") {
		t.Fatal("audit history missed or retained plaintext", err)
	}
}
