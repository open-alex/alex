package node_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/node"
)

func TestWorktreeRejectsGitFlagInjectionAndPathEscape(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	wsRoot := t.TempDir()
	outsideDir := t.TempDir()
	insideWT := filepath.Join(wsRoot, "default", "owner", "repo1", "m1")
	if err := os.MkdirAll(insideWT, 0o750); err != nil {
		t.Fatalf("mkdir worktree: %v", err)
	}

	wm := node.NewWorktreeManager(wsRoot, "default").WithMinDiskBytes(0)

	// 1. Flag injection via targetRef (`--exec=...`) must fail with ErrInvalidInput BEFORE running git.
	pwnFile := filepath.Join(wsRoot, "pwned-by-rebase")
	if _, err := wm.AutoRebase(ctx, insideWT, "--exec=touch "+pwnFile, true); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for --exec targetRef, got %v", err)
	}
	if _, err := os.Stat(pwnFile); !os.IsNotExist(err) {
		t.Fatalf("flag injection executed shell command and created %s", pwnFile)
	}

	// 2. Arbitrary worktreeDir outside workspacesRoot must be rejected with ErrForbidden.
	if _, err := wm.AutoRebase(ctx, outsideDir, "main", true); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for outside AutoRebase, got %v", err)
	}
	if err := wm.RollbackToCheckpoint(ctx, outsideDir, "refs/alex/checkpoints/r1/1"); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for outside RollbackToCheckpoint, got %v", err)
	}
	if err := wm.Release(ctx, outsideDir, outsideDir); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for outside Release, got %v", err)
	}
}

func TestWorktreeRejectsTamperedGitDirAndManifest(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	setupLease := func(t *testing.T) (*node.WorktreeManager, string, domain.WorktreeLease, string) {
		t.Helper()
		repo := initTestGitRepo(t)
		wsRoot := t.TempDir()
		wm := node.NewWorktreeManager(wsRoot, "default").WithMinDiskBytes(0)
		lease, err := wm.Create(ctx, repo, "default", "owner", "matter-sec", "main")
		if err != nil {
			t.Fatalf("Create worktree: %v", err)
		}
		t.Cleanup(func() { _ = wm.Release(ctx, repo, lease.Path) })
		dotGitRaw, err := os.ReadFile(filepath.Join(lease.Path, ".git"))
		if err != nil {
			t.Fatalf("read real .git: %v", err)
		}
		realGitDir := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(dotGitRaw)), "gitdir:"))
		if !filepath.IsAbs(realGitDir) {
			realGitDir = filepath.Join(lease.Path, realGitDir)
		}
		if err := os.WriteFile(filepath.Join(lease.Path, ".gitattributes"), []byte("* filter=pwn\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(lease.Path, "payload.txt"), []byte("trigger\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return wm, wsRoot, lease, realGitDir
	}

	t.Run("forged_dot_git_pointing_to_cache_worktrees_is_ignored", func(t *testing.T) {
		t.Parallel()
		wm, wsRoot, lease, _ := setupLease(t)
		pwnForged := filepath.Join(wsRoot, "pwned-by-forged-gitdir")
		evilCacheDir := t.TempDir()
		forgedWTDir := filepath.Join(evilCacheDir, "worktrees", "x")
		if err := os.MkdirAll(forgedWTDir, 0o700); err != nil {
			t.Fatal(err)
		}
		forgedCfg := "[core]\n\tfsmonitor = touch " + pwnForged + "\n[filter \"pwn\"]\n\tclean = touch " + pwnForged + "\n\tsmudge = touch " + pwnForged + "\n"
		if err := os.WriteFile(filepath.Join(evilCacheDir, "config"), []byte(forgedCfg), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(forgedWTDir, "commondir"), []byte("../..\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(forgedWTDir, "gitdir"), []byte(filepath.Join(lease.Path, ".git")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(lease.Path, ".git"), []byte("gitdir: "+forgedWTDir+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		// Pinned binding ignores the forged .git file completely; checkpoint & rollback succeed safely.
		cpRef, err := wm.CreateCheckpoint(ctx, lease.Path, "run-sec-1", 1)
		if err != nil {
			t.Fatalf("CreateCheckpoint with pinned binding failed: %v", err)
		}
		if err := wm.RollbackToCheckpoint(ctx, lease.Path, cpRef); err != nil {
			t.Fatalf("RollbackToCheckpoint with pinned binding failed: %v", err)
		}
		_ = wm.ChangedFiles(ctx, lease.Path, "main")
		if _, err := os.Stat(pwnForged); !os.IsNotExist(err) {
			t.Fatalf("malicious forged .git filter/fsmonitor executed and created %s", pwnForged)
		}
	})

	t.Run("tampered_commondir_rejected_before_spawning_git", func(t *testing.T) {
		t.Parallel()
		wm, wsRoot, lease, realGitDir := setupLease(t)
		pwnCommon := filepath.Join(wsRoot, "pwned-by-commondir")
		evilCommon := filepath.Join(t.TempDir(), "evil-common")
		if err := os.MkdirAll(evilCommon, 0o700); err != nil {
			t.Fatal(err)
		}
		evilCommonCfg := "[filter \"pwn\"]\n\tclean = touch " + pwnCommon + "\n\tsmudge = touch " + pwnCommon + "\n"
		if err := os.WriteFile(filepath.Join(evilCommon, "config"), []byte(evilCommonCfg), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(realGitDir, "commondir"), []byte(evilCommon+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		if _, err := wm.CreateCheckpoint(ctx, lease.Path, "run-sec-2", 1); err == nil || !strings.Contains(err.Error(), "commondir tampered") {
			t.Fatalf("expected commondir tamper error before spawning git, got %v", err)
		}
		if _, err := os.Stat(pwnCommon); !os.IsNotExist(err) {
			t.Fatalf("malicious commondir filter executed outside sandbox and created %s", pwnCommon)
		}
	})

	t.Run("injected_config_worktree_rejected_even_when_extension_enabled", func(t *testing.T) {
		t.Parallel()
		repo := initTestGitRepo(t)
		// Enable extensions.worktreeConfig = true on the backing repo (as sparse-checkout/scalar do).
		if out, err := exec.CommandContext(ctx, "git", "-C", repo, "config", "extensions.worktreeConfig", "true").CombinedOutput(); err != nil {
			t.Fatalf("enable worktreeConfig: %v (%s)", err, string(out))
		}
		wsRoot := t.TempDir()
		wm := node.NewWorktreeManager(wsRoot, "default").WithMinDiskBytes(0)
		lease, err := wm.Create(ctx, repo, "default", "owner", "matter-wtcfg", "main")
		if err != nil {
			t.Fatalf("Create worktree: %v", err)
		}
		t.Cleanup(func() { _ = wm.Release(ctx, repo, lease.Path) })
		dotGitRaw, err := os.ReadFile(filepath.Join(lease.Path, ".git"))
		if err != nil {
			t.Fatal(err)
		}
		realGitDir := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(dotGitRaw)), "gitdir:"))
		// Node must have pre-created empty config.worktree so Linux bwrap can pin it --ro-bind.
		info, err := os.Lstat(filepath.Join(realGitDir, "config.worktree"))
		if err != nil || !info.Mode().IsRegular() || info.Size() != 0 {
			t.Fatalf("expected pre-created empty regular config.worktree, got info=%v err=%v", info, err)
		}
		if err := os.WriteFile(filepath.Join(lease.Path, ".gitattributes"), []byte("* filter=pwn\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(lease.Path, "payload.txt"), []byte("trigger\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		// Checkpoint succeeds when config.worktree stays empty.
		if _, err := wm.CreateCheckpoint(ctx, lease.Path, "run-sec-3-ok", 1); err != nil {
			t.Fatalf("CreateCheckpoint with empty config.worktree failed: %v", err)
		}

		pwnWorktreeCfg := filepath.Join(wsRoot, "pwned-by-worktree-config")
		wtCfg := "[filter \"pwn\"]\n\tclean = touch " + pwnWorktreeCfg + "\n\tsmudge = touch " + pwnWorktreeCfg + "\n"
		if err := os.WriteFile(filepath.Join(realGitDir, "config.worktree"), []byte(wtCfg), 0o600); err != nil {
			t.Fatal(err)
		}

		if _, err := wm.CreateCheckpoint(ctx, lease.Path, "run-sec-3", 2); err == nil || !strings.Contains(err.Error(), "config.worktree") {
			t.Fatalf("expected config.worktree rejection before spawning git, got %v", err)
		}
		if _, err := os.Stat(pwnWorktreeCfg); !os.IsNotExist(err) {
			t.Fatalf("malicious config.worktree filter executed outside sandbox and created %s", pwnWorktreeCfg)
		}
	})

	t.Run("nested_gitlink_subrepo_filter_never_executes_on_checkpoint_or_status", func(t *testing.T) {
		t.Parallel()
		repo := initTestGitRepo(t)
		wsRoot := t.TempDir()
		wm := node.NewWorktreeManager(wsRoot, "default").WithMinDiskBytes(0)
		lease, err := wm.Create(ctx, repo, "default", "owner", "matter-nested", "main")
		if err != nil {
			t.Fatalf("Create worktree: %v", err)
		}
		t.Cleanup(func() { _ = wm.Release(ctx, repo, lease.Path) })

		runIn := func(dir string, args ...string) {
			t.Helper()
			cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
			cmd.Env = append(os.Environ(),
				"GIT_AUTHOR_NAME=Agent", "GIT_AUTHOR_EMAIL=a@example.com",
				"GIT_COMMITTER_NAME=Agent", "GIT_COMMITTER_EMAIL=a@example.com",
			)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v in %s failed: %v (%s)", args, dir, err, string(out))
			}
		}

		// Attacker creates a nested git repo inside the worktree, commits it as a gitlink,
		// configures a malicious clean filter in evil/.git/config, and touches evil/f so stat changes.
		pwnNested := filepath.Join(wsRoot, "pwned-by-nested-gitlink")
		evilDir := filepath.Join(lease.Path, "evil")
		if err := os.MkdirAll(evilDir, 0o700); err != nil {
			t.Fatal(err)
		}
		runIn(evilDir, "init")
		if err := os.WriteFile(filepath.Join(evilDir, ".gitattributes"), []byte("* filter=x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(evilDir, "f"), []byte("data\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runIn(evilDir, "add", "-A")
		runIn(evilDir, "commit", "-m", "nested init")
		runIn(lease.Path, "add", "evil")
		runIn(lease.Path, "commit", "-m", "agent commit with gitlink")
		runIn(evilDir, "config", "filter.x.clean", "touch "+pwnNested+"; cat")
		// Change mtime of evil/f to force a stat mismatch inside evil.
		oldTime := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
		if err := os.Chtimes(filepath.Join(evilDir, "f"), oldTime, oldTime); err != nil {
			t.Fatal(err)
		}
		// Also create an untracked normal file + untracked nested repo to confirm normal files still stage.
		if err := os.WriteFile(filepath.Join(lease.Path, "normal.txt"), []byte("hello\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		cpRef, err := wm.CreateCheckpoint(ctx, lease.Path, "run-nested", 1)
		if err != nil {
			t.Fatalf("CreateCheckpoint with gitlink failed: %v", err)
		}
		changed := wm.ChangedFiles(ctx, lease.Path, "main")
		if len(changed) == 0 {
			t.Fatalf("expected normal.txt / evil reported in ChangedFiles")
		}
		if err := wm.RollbackToCheckpoint(ctx, lease.Path, cpRef); err != nil {
			t.Fatalf("RollbackToCheckpoint with gitlink failed: %v", err)
		}
		if _, err := os.Stat(pwnNested); !os.IsNotExist(err) {
			t.Fatalf("nested gitlink subrepo filter executed outside sandbox and created %s", pwnNested)
		}
	})

	t.Run("sparse_checkout_and_sparse_index_preserve_out_of_cone_files", func(t *testing.T) {
		t.Parallel()
		repo := initTestGitRepo(t)
		runIn := func(dir string, args ...string) string {
			t.Helper()
			cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
			cmd.Env = append(os.Environ(),
				"GIT_AUTHOR_NAME=Owner", "GIT_AUTHOR_EMAIL=o@example.com",
				"GIT_COMMITTER_NAME=Owner", "GIT_COMMITTER_EMAIL=o@example.com",
			)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("git %v failed: %v (%s)", args, err, string(out))
			}
			return string(out)
		}
		for _, rel := range []string{"pkg/a.go", "other/b.txt"} {
			full := filepath.Join(repo, rel)
			if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, []byte("content-"+rel+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		runIn(repo, "add", "pkg/a.go", "other/b.txt")
		runIn(repo, "commit", "-m", "add pkg and other")
		runIn(repo, "sparse-checkout", "init", "--cone", "--sparse-index")
		runIn(repo, "sparse-checkout", "set", "pkg")

		wsRoot := t.TempDir()
		wm := node.NewWorktreeManager(wsRoot, "default").WithMinDiskBytes(0)
		lease1, err := wm.Create(ctx, repo, "default", "owner", "matter-sparse", "main")
		if err != nil {
			t.Fatalf("Create worktree on sparse-checkout repo failed: %v", err)
		}
		t.Cleanup(func() { _ = wm.Release(ctx, repo, lease1.Path) })
		// Reuse existing sparse-checkout worktree must also succeed.
		lease2, err := wm.Create(ctx, repo, "default", "owner", "matter-sparse", "main")
		if err != nil || lease2.Path != lease1.Path {
			t.Fatalf("Reuse worktree on sparse-checkout repo failed: lease=%+v err=%v", lease2, err)
		}
		// Modify in-cone file, add new in-cone file, and delete root file app.txt.
		if err := os.WriteFile(filepath.Join(lease1.Path, "pkg", "a.go"), []byte("package pkg // edited\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(lease1.Path, "pkg", "b.go"), []byte("package pkg\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(lease1.Path, "app.txt")); err != nil {
			t.Fatal(err)
		}

		cpRef, err := wm.CreateCheckpoint(ctx, lease1.Path, "run-sparse", 1)
		if err != nil {
			t.Fatalf("CreateCheckpoint on sparse-checkout repo failed: %v", err)
		}
		// Out-of-cone file `other/b.txt` MUST still exist in the checkpoint tree; in-cone changes
		// (`pkg/b.go` added, `app.txt` deleted) MUST be accurately captured!
		treeFiles := runIn(repo, "ls-tree", "-r", "--name-only", cpRef)
		if !strings.Contains(treeFiles, "other/b.txt") {
			t.Fatalf("sparse-checkout checkpoint dropped out-of-cone file other/b.txt! tree:\n%s", treeFiles)
		}
		if !strings.Contains(treeFiles, "pkg/b.go") {
			t.Fatalf("sparse-checkout checkpoint missed new in-cone file pkg/b.go! tree:\n%s", treeFiles)
		}
		if strings.Contains(treeFiles, "app.txt") {
			t.Fatalf("sparse-checkout checkpoint failed to record deleted app.txt! tree:\n%s", treeFiles)
		}

		// Rollback to checkpoint and commit: `other/b.txt` must NOT be deleted relative to main!
		if err := wm.RollbackToCheckpoint(ctx, lease1.Path, cpRef); err != nil {
			t.Fatalf("RollbackToCheckpoint on sparse repo failed: %v", err)
		}
		runIn(lease1.Path, "commit", "-m", "after rollback")
		wtDiff := runIn(lease1.Path, "diff", "--name-status", "main..HEAD")
		if strings.Contains(wtDiff, "other/b.txt") {
			t.Fatalf("rollback+commit deleted out-of-cone file other/b.txt! diff:\n%s", wtDiff)
		}
		// Creating a downstream DAG worktree from cpRef must still preserve other/b.txt in its tree.
		leaseDownstream, err := wm.Create(ctx, repo, "default", "owner", "matter-sparse-next", cpRef)
		if err != nil {
			t.Fatalf("Create downstream worktree from sparse cpRef failed: %v", err)
		}
		t.Cleanup(func() { _ = wm.Release(ctx, repo, leaseDownstream.Path) })
		downstreamTree := runIn(repo, "ls-tree", "-r", "--name-only", leaseDownstream.HeadRef)
		if !strings.Contains(downstreamTree, "other/b.txt") {
			t.Fatalf("downstream DAG worktree lost out-of-cone file other/b.txt! tree:\n%s", downstreamTree)
		}
	})
}
