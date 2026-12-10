package node

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

func TestListNodeDirShallowGitHiddenEscapeAndCap(t *testing.T) {
	root := t.TempDir()
	alexHome := filepath.Join(root, ".alex")
	base := filepath.Join(root, "work")
	if err := os.MkdirAll(alexHome, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(base, "beta-repo", ".git"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(base, "alpha-dir"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(base, "wt-repo"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "wt-repo", ".git"), []byte("gitdir: /tmp/x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(base, ".secret-dir"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "README.md"), []byte("hi"), 0o600); err != nil {
		t.Fatal(err)
	}
	escapeLink := filepath.Join(base, "escape-alex")
	if err := os.Symlink(alexHome, escapeLink); err != nil {
		t.Fatal(err)
	}

	rm := NewRepoManager(alexHome, filepath.Join(alexHome, "repos"), filepath.Join(alexHome, "ws"), 1)

	res := rm.ListNodeDir(ListNodeDirRequest{Path: base})
	if !res.OK {
		t.Fatalf("expected OK, got %+v", res)
	}
	if len(res.Entries) != 3 {
		t.Fatalf("expected 3 visible safe dirs, got %+v", res.Entries)
	}
	if res.Entries[0].Name != "alpha-dir" || res.Entries[0].IsGit {
		t.Fatalf("unexpected entry[0]: %+v", res.Entries[0])
	}
	if res.Entries[1].Name != "beta-repo" || !res.Entries[1].IsGit {
		t.Fatalf("unexpected entry[1]: %+v", res.Entries[1])
	}
	if res.Entries[2].Name != "wt-repo" || !res.Entries[2].IsGit {
		t.Fatalf("unexpected entry[2]: %+v", res.Entries[2])
	}

	// Include hidden directories.
	withHidden := rm.ListNodeDir(ListNodeDirRequest{Path: base, IncludeHidden: true})
	if len(withHidden.Entries) != 4 || withHidden.Entries[0].Name != ".secret-dir" {
		t.Fatalf("expected .secret-dir first, got %+v", withHidden.Entries)
	}

	// Truncation cap.
	capped := rm.ListNodeDir(ListNodeDirRequest{Path: base, MaxEntries: 2})
	if !capped.OK || len(capped.Entries) != 2 || !capped.More {
		t.Fatalf("expected capped 2 entries with More=true, got %+v", capped)
	}

	// Direct and symlink-escaped access into alexHome must be denied.
	for _, forbidden := range []string{alexHome, escapeLink} {
		denied := rm.ListNodeDir(ListNodeDirRequest{Path: forbidden})
		if denied.OK || denied.ErrorCode != "sensitive_path_denied" {
			t.Fatalf("expected sensitive_path_denied for %s, got %+v", forbidden, denied)
		}
	}
}

func TestListNodeDirAllowsHomeAndRootTraversalWhileFilteringSensitive(t *testing.T) {
	parent := t.TempDir()
	fakeHome := filepath.Join(parent, "userhome")
	alexHome := filepath.Join(fakeHome, ".alex")
	for _, d := range []string{
		filepath.Join(fakeHome, "work"),
		filepath.Join(fakeHome, ".ssh"),
		filepath.Join(fakeHome, ".config"),
		alexHome,
	} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", fakeHome)
	rm := NewRepoManager(alexHome, filepath.Join(alexHome, "repos"), filepath.Join(alexHome, "ws"), 1)

	// Default empty path opens HOME, shows safe subdirs, and strips .ssh and .alex even with IncludeHidden.
	homeRes := rm.ListNodeDir(ListNodeDirRequest{IncludeHidden: true})
	if !homeRes.OK {
		t.Fatalf("expected default home browse OK, got %+v", homeRes)
	}
	seen := map[string]bool{}
	for _, e := range homeRes.Entries {
		seen[e.Name] = true
	}
	if !seen["work"] {
		t.Fatalf("expected work directory under home, got %+v", homeRes.Entries)
	}
	for _, hidden := range []string{".ssh", ".alex"} {
		if seen[hidden] {
			t.Fatalf("expected sensitive child %s to be filtered out, got %+v", hidden, homeRes.Entries)
		}
	}

	// Navigating HOME's parent directory still shows the user's home entry.
	parentRes := rm.ListNodeDir(ListNodeDirRequest{Path: parent})
	if !parentRes.OK || len(parentRes.Entries) != 1 || parentRes.Entries[0].Name != "userhome" {
		t.Fatalf("expected userhome entry visible from parent, got %+v", parentRes)
	}

	// Navigating "/" works and strips "/etc".
	rootRes := rm.ListNodeDir(ListNodeDirRequest{Path: string(filepath.Separator)})
	if !rootRes.OK {
		t.Fatalf("expected root browse OK, got %+v", rootRes)
	}
	for _, e := range rootRes.Entries {
		if e.Name == "etc" {
			t.Fatalf("expected /etc to be filtered from root listing")
		}
	}

	// Direct browse of sensitive subdirs and mounting HOME itself remain denied.
	for _, deniedPath := range []string{"~/.ssh", alexHome, "/etc"} {
		res := rm.ListNodeDir(ListNodeDirRequest{Path: deniedPath})
		if res.OK || res.ErrorCode != "sensitive_path_denied" {
			t.Fatalf("expected sensitive_path_denied browsing %s, got %+v", deniedPath, res)
		}
	}
	mountHome := rm.VerifyRepoAccess(context.Background(), VerifyRepoAccessRequest{
		MountMode:  domain.RepoMountAttached,
		LocalPath:  fakeHome,
		AccessMode: domain.RepoAccessReadWrite,
	})
	if mountHome.OK || mountHome.ErrorCode != "sensitive_path_denied" {
		t.Fatalf("expected VerifyRepoAccess on HOME to remain denied, got %+v", mountHome)
	}
}

func TestPathRWLockConcurrentReadsFIFOExclusiveWriteAndCancel(t *testing.T) {
	locks := newPathRWLock()
	ctx := context.Background()
	target := filepath.Join(t.TempDir(), "notes")

	r1, err := locks.Acquire(ctx, target, false)
	if err != nil {
		t.Fatal(err)
	}
	r2, err := locks.Acquire(ctx, target, false)
	if err != nil {
		t.Fatal(err)
	}

	var writerAcquired atomic.Bool
	writerDone := make(chan func(), 1)
	go func() {
		rel, wErr := locks.Acquire(ctx, target, true)
		if wErr != nil {
			t.Errorf("writer acquire failed: %v", wErr)
			return
		}
		writerAcquired.Store(true)
		writerDone <- rel
	}()

	time.Sleep(30 * time.Millisecond)
	if writerAcquired.Load() {
		t.Fatal("writer must block while readers hold lock")
	}

	// A canceled waiter behind the writer must not wedge the queue.
	cctx, cancel := context.WithTimeout(ctx, 25*time.Millisecond)
	defer cancel()
	if _, cErr := locks.Acquire(cctx, target, true); cErr == nil {
		t.Fatal("expected deadline exceeded for queued canceled writer")
	}

	r1()
	time.Sleep(20 * time.Millisecond)
	if writerAcquired.Load() {
		t.Fatal("writer must wait for final reader")
	}
	r2()

	select {
	case relW := <-writerDone:
		relW()
	case <-time.After(2 * time.Second):
		t.Fatal("writer timed out waiting after readers released")
	}
}

func TestVerifyAttachedAutoDetectsDirectoryLocalGitAndShareableGit(t *testing.T) {
	root := t.TempDir()
	alexHome := filepath.Join(root, ".alex")
	plainDir := filepath.Join(root, "plain")
	gitDir := filepath.Join(root, "repo")
	for _, d := range []string{alexHome, plainDir, gitDir} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	rm := NewRepoManager(alexHome, filepath.Join(alexHome, "repos"), filepath.Join(alexHome, "ws"), 1)
	ctx := context.Background()

	// 1. Plain directory auto-detected when VCSType is empty.
	dRes := rm.VerifyRepoAccess(ctx, VerifyRepoAccessRequest{
		MountMode:  domain.RepoMountAttached,
		LocalPath:  plainDir,
		AccessMode: domain.RepoAccessReadWrite,
	})
	if !dRes.OK || dRes.VCSType != string(domain.RepoVCSDirectory) || dRes.Shareable {
		t.Fatalf("expected plain directory ok, got %+v", dRes)
	}

	// Explicit git requirement still rejects plain directory.
	strictRes := rm.VerifyRepoAccess(ctx, VerifyRepoAccessRequest{
		MountMode:  domain.RepoMountAttached,
		VCSType:    string(domain.RepoVCSGit),
		LocalPath:  plainDir,
		AccessMode: domain.RepoAccessReadWrite,
	})
	if strictRes.OK || strictRes.ErrorCode != "not_a_git_repo" {
		t.Fatalf("expected not_a_git_repo under explicit git, got %+v", strictRes)
	}

	// 2. Local-only Git repo (no origin) is detected as git with Shareable=false.
	cmd := exec.CommandContext(ctx, "git", "init", "-b", "main", gitDir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init failed: %v %s", err, out)
	}
	localGit := rm.VerifyRepoAccess(ctx, VerifyRepoAccessRequest{
		MountMode:  domain.RepoMountAttached,
		LocalPath:  gitDir,
		AccessMode: domain.RepoAccessReadWrite,
	})
	if !localGit.OK || localGit.VCSType != string(domain.RepoVCSGit) || localGit.Shareable {
		t.Fatalf("expected non-shareable local git, got %+v", localGit)
	}

	// 3. Adding an HTTPS origin flips Shareable=true and populates DetectedRemoteURL.
	addOrigin := exec.CommandContext(ctx, "git", "-C", gitDir, "remote", "add", "origin", "https://github.com/open-alex/example.git")
	if out, err := addOrigin.CombinedOutput(); err != nil {
		t.Fatalf("git remote add failed: %v %s", err, out)
	}
	shareGit := rm.VerifyRepoAccess(ctx, VerifyRepoAccessRequest{
		MountMode:  domain.RepoMountAttached,
		LocalPath:  gitDir,
		AccessMode: domain.RepoAccessReadWrite,
	})
	if !shareGit.OK || shareGit.VCSType != string(domain.RepoVCSGit) || !shareGit.Shareable || shareGit.DetectedRemoteURL == "" {
		t.Fatalf("expected shareable git with detected origin, got %+v", shareGit)
	}

	// Plain directory workspace executes directly in place and returns a Release handle.
	prep, err := rm.PrepareRunWorkspace(ctx, PrepareWorkspaceRequest{
		SpaceSlug: "dev",
		ScopeID:   "run-1",
		Mounts: []domain.MountedRepoSpec{{
			RepositoryID: "r1",
			Slug:         "plain",
			Alias:        "plain",
			VCSType:      string(domain.RepoVCSDirectory),
			MountMode:    domain.RepoMountAttached,
			LocalPath:    plainDir,
		}},
	})
	if err != nil {
		t.Fatalf("PrepareRunWorkspace plain dir failed: %v", err)
	}
	if prep.WorktreePath != "" || prep.Release == nil {
		t.Fatalf("expected in-place workdir with Release handle, got %+v", prep)
	}
	prep.Release()
}
