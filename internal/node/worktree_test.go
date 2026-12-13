package node_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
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

func TestWorktreeManagedBareMirrorRebaseAndMergePush(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tmp := t.TempDir()

	// 1. Create a bare upstream "origin" repository seeded with an initial commit on main.
	originBare := filepath.Join(tmp, "origin.git")
	seedWork := filepath.Join(tmp, "seed")
	run := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, "git", args...)
		if dir != "" {
			cmd.Dir = dir
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v (dir=%s): %v (%s)", args, dir, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}
	run("", "init", "--bare", "-b", "main", originBare)
	run("", "clone", originBare, seedWork)
	run(seedWork, "config", "user.name", "Alex Test")
	run(seedWork, "config", "user.email", "alex@example.com")
	if err := os.WriteFile(filepath.Join(seedWork, "base.txt"), []byte("v1\n"), 0o600); err != nil {
		t.Fatalf("write base: %v", err)
	}
	run(seedWork, "add", "base.txt")
	run(seedWork, "commit", "-m", "init")
	run(seedWork, "push", "-u", "origin", "main")

	// 2. Create an Alex-managed bare mirror via RepoManager + a writable worktree for matter-1.
	reposDir := filepath.Join(tmp, "repos")
	wsDir := filepath.Join(tmp, "workspaces")
	rm := node.NewRepoManager(tmp, reposDir, wsDir, 0)
	prep, err := rm.PrepareRunWorkspace(ctx, node.PrepareWorkspaceRequest{
		TenantID:  "default",
		UserID:    "owner",
		SpaceSlug: "work",
		ScopeID:   "matter-managed-1",
		Mounts: []domain.MountedRepoSpec{
			{
				RepositoryID:  "repo-1",
				Slug:          "alex",
				Alias:         "alex",
				VCSType:       string(domain.RepoVCSGit),
				MountMode:     domain.RepoMountManaged,
				RemoteURL:     "file://" + originBare,
				DefaultBranch: "main",
			},
		},
	})
	if err != nil {
		t.Fatalf("PrepareRunWorkspace: %v", err)
	}
	defer prep.Release()

	// Make a feature commit inside the managed worktree.
	run(prep.WorktreePath, "config", "user.name", "Alex Test")
	run(prep.WorktreePath, "config", "user.email", "alex@example.com")
	if err := os.WriteFile(filepath.Join(prep.WorktreePath, "feature.txt"), []byte("new feature\n"), 0o600); err != nil {
		t.Fatalf("write feature: %v", err)
	}
	run(prep.WorktreePath, "add", "feature.txt")
	run(prep.WorktreePath, "commit", "-m", "feat: add feature")

	// Advance upstream origin/main with a non-conflicting commit so AutoRebase must fetch & rebase onto origin/main.
	if err := os.WriteFile(filepath.Join(seedWork, "upstream.txt"), []byte("upstream\n"), 0o600); err != nil {
		t.Fatalf("write upstream: %v", err)
	}
	run(seedWork, "add", "upstream.txt")
	run(seedWork, "commit", "-m", "chore: upstream advance")
	upstreamSHA := run(seedWork, "rev-parse", "HEAD")
	run(seedWork, "push", "origin", "main")

	// 3. AutoRebase must fetch origin/main and cleanly rebase the managed worktree onto upstreamSHA.
	wm := node.NewWorktreeManager(wsDir, "default")
	reb, err := wm.AutoRebase(ctx, prep.WorktreePath, "main", false)
	if err != nil || !reb.Clean {
		t.Fatalf("AutoRebase on managed mirror failed: res=%+v err=%v", reb, err)
	}
	if _, ancErr := exec.CommandContext(ctx, "git", "-C", prep.WorktreePath, "merge-base", "--is-ancestor", upstreamSHA, reb.HeadSHA).CombinedOutput(); ancErr != nil {
		t.Fatalf("expected rebased HEAD %s to include upstream %s: %v", reb.HeadSHA, upstreamSHA, ancErr)
	}

	// 4. MergeBranch with virtual key "managed:work/alex" and push=true must update the bare mirror AND push to origin!
	mRes, err := wm.MergeBranch(ctx, "managed:work/alex", prep.WorktreePath, "main", reb.HeadSHA, true)
	if err != nil {
		t.Fatalf("MergeBranch on managed bare mirror: %v", err)
	}
	if !mRes.Pushed || mRes.MergedSHA != reb.HeadSHA {
		t.Fatalf("unexpected MergeResult: %+v", mRes)
	}
	originMain := run(originBare, "rev-parse", "refs/heads/main")
	if originMain != reb.HeadSHA {
		t.Fatalf("expected origin main=%s after push, got %s", reb.HeadSHA, originMain)
	}
}

func TestGoalThreadReopensDirtyWorkspace(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	repo, root := initTestGitRepo(t), t.TempDir()
	open := func() domain.WorktreeLease {
		t.Helper()
		lease, err := node.NewWorktreeManager(root, "default").WithMinDiskBytes(0).Create(ctx, repo, "default", "owner", "thread-check", "main")
		if err != nil {
			t.Fatal(err)
		}
		return lease
	}
	first := open()
	for _, file := range []string{"app.txt", "untracked.md"} {
		if err := os.WriteFile(filepath.Join(first.Path, file), []byte("preserved"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		resumed := open()
		if resumed.Path != first.Path || resumed.HeadRef != first.HeadRef {
			t.Fatal("workspace changed")
		}
		for _, file := range []string{"app.txt", "untracked.md"} {
			data, err := os.ReadFile(filepath.Join(resumed.Path, file))
			if err != nil || string(data) != "preserved" {
				t.Fatal(file, err)
			}
		}
	}
}
