package node

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNextProtoBackoffProgression(t *testing.T) {
	want := []time.Duration{
		1 * time.Second,
		2 * time.Second,
		4 * time.Second,
		8 * time.Second,
		16 * time.Second,
		30 * time.Second,
		30 * time.Second,
	}
	var cur time.Duration
	for i, w := range want {
		cur = nextProtoBackoff(cur)
		if cur != w {
			t.Fatalf("step %d: got %s, want %s", i, cur, w)
		}
	}
}

func TestScopedFSReadWriteAndSymlinkRejection(t *testing.T) {
	scope := t.TempDir()
	sibling := scope + "2"
	if err := os.MkdirAll(sibling, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sibling) })
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("TOP_SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Normal write + read inside scope.
	inScope := filepath.Join(scope, "sub", "note.txt")
	wRes, err := WriteFileScoped(inScope, strings.Repeat("a", 50), []string{scope})
	if err != nil || wRes.BytesWritten != 50 {
		t.Fatalf("WriteFileScoped: %+v err=%v", wRes, err)
	}
	rRes, err := ReadFileScoped(inScope, []string{scope}, 16)
	if err != nil || !rRes.Truncated || !strings.HasPrefix(rRes.Content, strings.Repeat("a", 16)) {
		t.Fatalf("ReadFileScoped truncation failed: %+v err=%v", rRes, err)
	}

	// Sibling prefix confusion (/tmp/xxx vs /tmp/xxx2) MUST fail.
	sibFile := filepath.Join(sibling, "oops.txt")
	if _, err := WriteFileScoped(sibFile, "bad", []string{scope}); err == nil {
		t.Fatal("expected sibling prefix write rejected")
	}

	// Symlink file escape on read MUST fail.
	linkFile := filepath.Join(scope, "sym.txt")
	if err := os.Symlink(outsideFile, linkFile); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadFileScoped(linkFile, []string{scope}, 64); err == nil {
		t.Fatal("expected symlink read escape rejected")
	}

	// Symlink parent dir escape on write to non-existent file MUST fail.
	linkDir := filepath.Join(scope, "linkdir")
	if err := os.Symlink(outsideDir, linkDir); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteFileScoped(filepath.Join(linkDir, "pwn.txt"), "evil", []string{scope}); err == nil {
		t.Fatal("expected symlink parent write escape rejected")
	}

	// IntersectScopeRoots prevents caller from widening node-recorded session scope.
	if err := IntersectScopeRoots(outsideFile, []string{outsideDir}, []string{scope}); err == nil {
		t.Fatal("expected IntersectScopeRoots to reject widened scope")
	}
}

func TestWorktreeDiffMergeAndClean(t *testing.T) {
	ctx := context.Background()
	repo := t.TempDir()
	runGit := func(dir string, args ...string) string {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, string(out))
		}
		return string(out)
	}
	runGit(repo, "init")
	runGit(repo, "config", "user.email", "test@alex.local")
	runGit(repo, "config", "user.name", "Alex")
	_ = os.WriteFile(filepath.Join(repo, "main.txt"), []byte("base\n"), 0o644)
	runGit(repo, "add", ".")
	runGit(repo, "commit", "-m", "init")

	j, err := OpenJournal(ctx, filepath.Join(t.TempDir(), "journal.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = j.Close() }()

	// Case 1: Committed change + untracked file merge.
	wt1 := filepath.Join(t.TempDir(), "wt1")
	if err := CreateWorktree(ctx, repo, wt1); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(wt1, "committed.txt"), []byte("from commit\n"), 0o644)
	runGit(wt1, "add", "committed.txt")
	runGit(wt1, "commit", "-m", "wt1 commit")
	_ = os.WriteFile(filepath.Join(wt1, "untracked.txt"), []byte("new file\n"), 0o644)

	rec1 := WorktreeRecord{SessionID: "ses_1", WorktreePath: wt1, RepoRoot: repo}
	diff1, err := DiffWorktree(ctx, rec1)
	if err != nil || !diff1.Dirty || diff1.AheadCommits != 1 || len(diff1.Untracked) != 1 {
		t.Fatalf("unexpected diff1: %+v err=%v", diff1, err)
	}

	// Refuse merge when repo_root is dirty.
	_ = os.WriteFile(filepath.Join(repo, "main.txt"), []byte("dirty repo\n"), 0o644)
	if _, err := MergeWorktree(ctx, rec1, false); err == nil {
		t.Fatal("expected merge refused when repo_root is dirty")
	}
	_ = os.WriteFile(filepath.Join(repo, "main.txt"), []byte("base\n"), 0o644)

	mRes, err := MergeWorktree(ctx, rec1, false)
	if err != nil || !mRes.MergedCommit || len(mRes.CopiedFiles) != 1 || !mRes.Cleaned {
		t.Fatalf("unexpected merge result: %+v err=%v", mRes, err)
	}
	if _, err := os.Stat(filepath.Join(repo, "committed.txt")); err != nil {
		t.Fatalf("missing committed.txt after merge: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repo, "untracked.txt")); err != nil {
		t.Fatalf("missing untracked.txt after merge: %v", err)
	}

	// Case 2: Clean refuses dirty worktree unless force=true.
	wt2 := filepath.Join(t.TempDir(), "wt2")
	if err := CreateWorktree(ctx, repo, wt2); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(wt2, "main.txt"), []byte("dirty wt2\n"), 0o644)
	rec2 := WorktreeRecord{SessionID: "ses_2", WorktreePath: wt2, RepoRoot: repo}
	if err := CleanWorktree(ctx, rec2, false); err == nil {
		t.Fatal("expected CleanWorktree to refuse dirty worktree without force")
	}
	if err := CleanWorktree(ctx, rec2, true); err != nil {
		t.Fatalf("expected CleanWorktree force success: %v", err)
	}
}
