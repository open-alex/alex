package node

import (
	"context"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/open-alex/alex/internal/domain"
)

func initTestBareAndClone(t *testing.T) (bareDir, cloneDir string) {
	t.Helper()
	ctx := context.Background()
	tmp := t.TempDir()
	bareDir = filepath.Join(tmp, "origin.git")
	cloneDir = filepath.Join(tmp, "work")
	if _, stderr, err := runGitNonInteractive(ctx, "", "init", "--bare", "-b", "main", bareDir); err != nil {
		t.Fatalf("git init bare: %v (%s)", err, stderr)
	}
	if _, stderr, err := runGitNonInteractive(ctx, "", "clone", bareDir, cloneDir); err != nil {
		t.Fatalf("git clone: %v (%s)", err, stderr)
	}
	for _, kv := range [][2]string{{"user.name", "Alex Test"}, {"user.email", "test@alex.local"}} {
		if _, stderr, err := runGitNonInteractive(ctx, "", "-C", cloneDir, "config", kv[0], kv[1]); err != nil {
			t.Fatalf("git config: %v (%s)", err, stderr)
		}
	}
	if err := os.WriteFile(filepath.Join(cloneDir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"-C", cloneDir, "add", "README.md"},
		{"-C", cloneDir, "commit", "-m", "init"},
		{"-C", cloneDir, "branch", "-M", "main"},
		{"-C", cloneDir, "push", "-u", "origin", "main"},
	} {
		if _, stderr, err := runGitNonInteractive(ctx, "", args...); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, stderr)
		}
	}
	if _, stderr, err := runGitNonInteractive(ctx, "", "--git-dir="+bareDir, "symbolic-ref", "HEAD", "refs/heads/main"); err != nil {
		t.Fatalf("symbolic-ref HEAD: %v (%s)", err, stderr)
	}
	return bareDir, cloneDir
}

func TestNormalizeGitRemoteAndSanitize(t *testing.T) {
	n1, err := domain.NormalizeGitRemote("git@github.com:Open-Alex/Alex.git")
	if err != nil {
		t.Fatalf("scp normalize: %v", err)
	}
	n2, err := domain.NormalizeGitRemote("https://GITHUB.COM/Open-Alex/Alex")
	if err != nil {
		t.Fatalf("https normalize: %v", err)
	}
	if n1 != n2 || n1 != "github.com/Open-Alex/Alex" {
		t.Fatalf("mismatch: %q vs %q", n1, n2)
	}
	for _, bad := range []string{
		"-uext::sh",
		"ext::sh -c id",
		"https://user:secret@github.com/org/repo.git",
		"ssh://user:pass@github.com/org/repo.git",
		"https://github.com/org/repo.git extra",
	} {
		if _, err := domain.NormalizeGitRemote(bad); err == nil {
			t.Fatalf("expected NormalizeGitRemote to reject %q", bad)
		}
	}
	sanitized := SanitizeGitStderr("fatal: failed https://alice:supersecret@example.com/a.git Authorization: Bearer tok123 ghp_abcdef123456")
	for _, leak := range []string{"supersecret", "tok123", "ghp_abcdef123456"} {
		if strings.Contains(sanitized, leak) {
			t.Fatalf("SanitizeGitStderr leaked %q in %q", leak, sanitized)
		}
	}
}

func TestApplyGitURLRewrites(t *testing.T) {
	t.Parallel()
	cfg := strings.Join([]string{
		"url.git@github.com:.insteadof https://github.com/",
		"url.ssh://git@github.com/org/.pushinsteadof https://github.com/org/",
	}, "\n")
	if got := applyGitURLRewrites("https://github.com/acme/repo.git", cfg); got != "git@github.com:acme/repo.git" {
		t.Fatalf("insteadOf rewrite = %q, want git@github.com:acme/repo.git", got)
	}
	if got := applyGitURLRewrites("https://github.com/org/repo.git", cfg); got != "ssh://git@github.com/org/repo.git" {
		t.Fatalf("pushInsteadOf precedence = %q, want ssh://git@github.com/org/repo.git", got)
	}
	if got := applyGitURLRewrites("https://gitlab.example.com/a/b.git", cfg); got != "https://gitlab.example.com/a/b.git" {
		t.Fatalf("unmatched URL changed to %q", got)
	}
}

func TestRepoManagerVerifyMirrorWorkspaceAndCleanup(t *testing.T) {
	ctx := context.Background()
	bare1, clone1 := initTestBareAndClone(t)
	bare2, _ := initTestBareAndClone(t)
	alexHome := filepath.Join(t.TempDir(), "alex-home")
	hubScope := filepath.Join(alexHome, "nodes", "n1", "hubs", "default")
	rm := NewRepoManager(alexHome, filepath.Join(hubScope, "repos"), filepath.Join(hubScope, "workspaces"), 1024)

	// 1. Verify attached happy path & remote mismatch & sensitive path denial.
	res := rm.VerifyRepoAccess(ctx, VerifyRepoAccessRequest{
		MountMode:  domain.RepoMountAttached,
		LocalPath:  clone1,
		RemoteURL:  "file://" + bare1,
		AccessMode: domain.RepoAccessReadWrite,
	})
	if !res.OK || res.VerifyStatus != domain.RepoVerifyOKRW || res.ResolvedDefaultBranch != "main" {
		t.Fatalf("unexpected attached verify result: %+v", res)
	}
	mismatch := rm.VerifyRepoAccess(ctx, VerifyRepoAccessRequest{
		MountMode:  domain.RepoMountAttached,
		LocalPath:  clone1,
		RemoteURL:  "file://" + bare2,
		AccessMode: domain.RepoAccessReadWrite,
	})
	if mismatch.OK || mismatch.ErrorCode != "remote_mismatch" {
		t.Fatalf("expected remote_mismatch, got %+v", mismatch)
	}
	sens := rm.VerifyRepoAccess(ctx, VerifyRepoAccessRequest{
		MountMode:  domain.RepoMountAttached,
		LocalPath:  alexHome,
		AccessMode: domain.RepoAccessReadOnly,
	})
	if sens.OK || sens.ErrorCode != "sensitive_path_denied" {
		t.Fatalf("expected sensitive_path_denied, got %+v", sens)
	}

	// 2. Verify managed file:// probe.
	mRes := rm.VerifyRepoAccess(ctx, VerifyRepoAccessRequest{
		MountMode:  domain.RepoMountManaged,
		RemoteURL:  "file://" + bare2,
		AccessMode: domain.RepoAccessReadWrite,
	})
	if !mRes.OK || mRes.VerifyStatus != domain.RepoVerifyOKRW || mRes.ResolvedDefaultBranch != "main" {
		t.Fatalf("unexpected managed verify result: %+v", mRes)
	}

	// 3. Concurrent EnsureBareMirror must serialize and preserve local refs/heads/alex/*.
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := rm.EnsureBareMirror(ctx, "default", "core", "api", "file://"+bare2)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent EnsureBareMirror failed: %v", err)
		}
	}
	mirrorPath := filepath.Join(hubScope, "repos", "default", "core", "api.git")
	if _, stderr, err := runGitNonInteractive(ctx, "", "--git-dir="+mirrorPath, "branch", "alex/keep-me", "refs/remotes/origin/main"); err != nil {
		t.Fatalf("create alex branch: %v (%s)", err, stderr)
	}
	if _, err := rm.EnsureBareMirror(ctx, "default", "core", "api", "file://"+bare2); err != nil {
		t.Fatalf("refetch EnsureBareMirror: %v", err)
	}
	if !gitRefExists(ctx, mirrorPath, "refs/heads/alex/keep-me") {
		t.Fatalf("EnsureBareMirror pruned local refs/heads/alex/keep-me")
	}

	// 4. ListCachedRepoKeys reports core/api.
	keys := rm.ListCachedRepoKeys("default")
	if len(keys) != 1 || keys[0] != "core/api" {
		t.Fatalf("unexpected cached repo keys: %v", keys)
	}

	// 5. Multi-repo PrepareRunWorkspace writes readonly 0444 .alex-workspace.json with remote hints.
	prep, err := rm.PrepareRunWorkspace(ctx, PrepareWorkspaceRequest{
		TenantID:    "default",
		UserID:      "owner",
		SpaceSlug:   "core",
		ProjectSlug: "platform",
		ScopeID:     "matter-1234567890",
		ReadOnly:    false,
		Mounts: []domain.MountedRepoSpec{
			{RepositoryID: "r1", Slug: "web", Alias: "web", MountMode: domain.RepoMountAttached, LocalPath: clone1, DefaultBranch: "main"},
			{RepositoryID: "r2", Slug: "api", Alias: "api", MountMode: domain.RepoMountManaged, RemoteURL: "file://" + bare2, DefaultBranch: "main"},
		},
		RemoteRepos: []domain.RemoteRepoHint{
			{RepositoryID: "r3", Alias: "ml", HostNodeIDs: []string{"gpu-node"}},
		},
	})
	if err != nil {
		t.Fatalf("PrepareRunWorkspace: %v", err)
	}
	if len(prep.ExtraWritePaths) != 2 {
		t.Fatalf("expected 2 extra write paths, got %d", len(prep.ExtraWritePaths))
	}
	st, err := os.Stat(prep.ManifestPath)
	if err != nil {
		t.Fatalf("stat manifest: %v", err)
	}
	if st.Mode().Perm() != 0o444 {
		t.Fatalf("expected manifest mode 0444, got %o", st.Mode().Perm())
	}
	raw, err := os.ReadFile(prep.ManifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var mf workspaceManifest
	if err := json.Unmarshal(raw, &mf); err != nil {
		t.Fatalf("unmarshal manifest: %v", err)
	}
	if len(mf.MountedRepos) != 2 || len(mf.RemoteRepos) != 1 || mf.RemoteRepos[0].Alias != "ml" {
		t.Fatalf("unexpected manifest contents: %+v", mf)
	}

	// 6. CleanupWorkspace removes managed mirror and leaves attached clone untouched.
	relMirror := "repos/default/core/api.git"
	cRes := rm.CleanupWorkspace(ctx, CleanupWorkspaceRequest{
		Kind:             "repo_mirror",
		TargetRelPath:    relMirror,
		AttachedRepoPath: clone1,
	})
	if !cRes.OK || !cRes.Removed || !cRes.Pruned {
		t.Fatalf("unexpected cleanup result: %+v", cRes)
	}
	if _, err := os.Stat(mirrorPath); !os.IsNotExist(err) {
		t.Fatalf("expected mirrorPath to be removed")
	}
	if _, err := os.Stat(filepath.Join(clone1, "README.md")); err != nil {
		t.Fatalf("attached repository was damaged: %v", err)
	}
	// Reject path traversal outside repos/ or workspaces/.
	badClean := rm.CleanupWorkspace(ctx, CleanupWorkspaceRequest{
		Kind:          "repo_mirror",
		TargetRelPath: "creds/token",
	})
	if badClean.OK {
		t.Fatalf("expected CleanupWorkspace to reject creds/token")
	}
}
