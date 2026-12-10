package node_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/node"
)

func initTestGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(context.Background(), "git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=AlexTest",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=AlexTest",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v (%s)", args, err, string(out))
		}
	}
	run("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "app.txt"), []byte("v1\n"), 0o600); err != nil {
		t.Fatalf("write app.txt: %v", err)
	}
	run("add", "app.txt")
	run("commit", "-m", "init")
	return dir
}

func TestWorktreeHiddenCheckpointRollbackAndRebase(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTestGitRepo(t)
	wsRoot := t.TempDir()

	wm := node.NewWorktreeManager(wsRoot, "default").WithMinDiskBytes(0)
	lease, err := wm.Create(ctx, repo, "default", "owner", "matter-1", "main")
	if err != nil {
		t.Fatalf("Create worktree: %v", err)
	}
	defer func() { _ = wm.Release(ctx, repo, lease.Path) }()

	// Edit a file + add an untracked file in the worktree, then take hidden checkpoint.
	appPath := filepath.Join(lease.Path, "app.txt")
	extraPath := filepath.Join(lease.Path, "notes.txt")
	if err := os.WriteFile(appPath, []byte("v2-good\n"), 0o600); err != nil {
		t.Fatalf("write app.txt: %v", err)
	}
	if err := os.WriteFile(extraPath, []byte("untracked-good\n"), 0o600); err != nil {
		t.Fatalf("write notes.txt: %v", err)
	}

	cpRef, err := wm.CreateCheckpoint(ctx, lease.Path, "run-1", 1)
	if err != nil {
		t.Fatalf("CreateCheckpoint: %v", err)
	}
	if cpRef != "refs/alex/checkpoints/run-1/1" {
		t.Fatalf("unexpected checkpoint ref: %q", cpRef)
	}

	// Verify user's branch commit count stayed 1 (zero branch pollution!).
	cntOut, err := exec.CommandContext(ctx, "git", "-C", lease.Path, "rev-list", "--count", "HEAD").Output()
	if err != nil || strings.TrimSpace(string(cntOut)) != "1" {
		t.Fatalf("expected branch commit count 1, got %q err=%v", string(cntOut), err)
	}

	// Simulate bad autonomous turn corrupting app.txt and adding junk.txt.
	if err := os.WriteFile(appPath, []byte("BROKEN\n"), 0o600); err != nil {
		t.Fatalf("corrupt app.txt: %v", err)
	}
	junkPath := filepath.Join(lease.Path, "junk.txt")
	if err := os.WriteFile(junkPath, []byte("junk\n"), 0o600); err != nil {
		t.Fatalf("write junk.txt: %v", err)
	}

	// 1-click rollback to hidden checkpoint must restore v2-good + notes.txt and remove junk.txt!
	if err := wm.RollbackToCheckpoint(ctx, lease.Path, cpRef); err != nil {
		t.Fatalf("RollbackToCheckpoint: %v", err)
	}
	gotApp, _ := os.ReadFile(appPath)
	gotExtra, _ := os.ReadFile(extraPath)
	if string(gotApp) != "v2-good\n" || string(gotExtra) != "untracked-good\n" {
		t.Fatalf("rollback mismatch: app=%q extra=%q", string(gotApp), string(gotExtra))
	}
	if _, err := os.Stat(junkPath); !os.IsNotExist(err) {
		t.Fatalf("expected junk.txt to be removed on rollback")
	}

	// Verify AutoRebase conflict detection against diverging main commit.
	commitIn := func(dir, content, msg string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "app.txt"), []byte(content), 0o600); err != nil {
			t.Fatalf("write: %v", err)
		}
		for _, args := range [][]string{{"add", "app.txt"}, {"commit", "-m", msg}} {
			cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
			cmd.Env = append(os.Environ(),
				"GIT_AUTHOR_NAME=AlexTest",
				"GIT_AUTHOR_EMAIL=test@example.com",
				"GIT_COMMITTER_NAME=AlexTest",
				"GIT_COMMITTER_EMAIL=test@example.com",
			)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v (%s)", args, err, string(out))
			}
		}
	}
	commitIn(lease.Path, "branch-change\n", "branch edit")
	commitIn(repo, "main-conflicting-change\n", "main edit")

	res, err := wm.AutoRebase(ctx, lease.Path, "main", true)
	if err != nil {
		t.Fatalf("AutoRebase: %v", err)
	}
	if res.Clean || len(res.ConflictFiles) != 1 || res.ConflictFiles[0] != "app.txt" {
		t.Fatalf("expected conflict on app.txt, got %+v", res)
	}
}

func TestWorktreeMergeBranchCleansUpWorktreeAndTempBranch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTestGitRepo(t)
	wsRoot := t.TempDir()

	wm := node.NewWorktreeManager(wsRoot, "default").WithMinDiskBytes(0)
	lease, err := wm.Create(ctx, repo, "default", "owner", "matter-merge-clean", "main")
	if err != nil {
		t.Fatalf("Create worktree: %v", err)
	}

	if err := os.WriteFile(filepath.Join(lease.Path, "feature.txt"), []byte("done\n"), 0o600); err != nil {
		t.Fatalf("write feature.txt: %v", err)
	}
	for _, args := range [][]string{{"add", "feature.txt"}, {"commit", "-m", "feat: add feature"}} {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", lease.Path}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=AlexTest",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=AlexTest",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, string(out))
		}
	}
	headOut, err := exec.CommandContext(ctx, "git", "-C", lease.Path, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatalf("rev-parse HEAD: %v", err)
	}
	headSHA := strings.TrimSpace(string(headOut))

	res, err := wm.MergeBranch(ctx, repo, lease.Path, "main", headSHA, false)
	if err != nil {
		t.Fatalf("MergeBranch: %v", err)
	}
	if !res.Cleaned || res.MergedSHA != headSHA {
		t.Fatalf("expected Cleaned=true and MergedSHA=%s, got %+v", headSHA, res)
	}
	if _, err := os.Stat(lease.Path); !os.IsNotExist(err) {
		t.Fatalf("expected merged worktree directory %s to be removed", lease.Path)
	}
	if out, err := exec.CommandContext(ctx, "git", "-C", repo, "rev-parse", "--verify", "refs/heads/alex/matter-merge-clean").CombinedOutput(); err == nil {
		t.Fatalf("expected temporary alex/* branch to be deleted after merge, still exists: %s", string(out))
	}
}
