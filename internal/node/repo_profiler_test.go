package node

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

func initTestGitRepo(t *testing.T, dir string, files map[string]string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	run := func(args ...string) string {
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(nonInteractiveGitEnv(),
			"GIT_AUTHOR_NAME=Tester",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Tester",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-b", "main")
	for rel, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir parent %s: %v", full, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", full, err)
		}
	}
	run("add", ".")
	run("commit", "-m", "initial commit")
	return run("rev-parse", "HEAD")
}

func TestProfileManagedBareMirrorZeroCheckoutAndUnchangedSkip(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	originDir := filepath.Join(tmp, "origin")
	sha := initTestGitRepo(t, originDir, map[string]string{
		"README.md":        "# Demo Service\n\n## Architecture\nHandles payments and calls shared-proto.\n",
		"go.mod":           "module github.com/acme/demo-service\n\ngo 1.27\n\nrequire (\n\tgithub.com/acme/shared-proto v1.2.0\n)\n",
		"api/v1/svc.proto": "syntax = \"proto3\";\npackage acme.demo.v1;\nimport \"shared/common.proto\";\n",
		"cmd/app/main.go":  "package main\nfunc main() {}\n",
	})

	alexHome := filepath.Join(tmp, "alex-home")
	reposDir := filepath.Join(alexHome, "nodes", "n1", "hubs", "default", "repos")
	wsDir := filepath.Join(alexHome, "nodes", "n1", "hubs", "default", "workspaces")
	rm := NewRepoManager(alexHome, reposDir, wsDir, 1)

	ctx := context.Background()
	snap := rm.ProfileRepository(ctx, ProfileRepositoryRequest{
		MountMode:     domain.RepoMountManaged,
		VCSType:       string(domain.RepoVCSGit),
		RemoteURL:     "file://" + originDir,
		DefaultBranch: "main",
		TenantID:      "default",
		SpaceSlug:     "default",
		RepoSlug:      "demo-service",
		FetchRemote:   true,
		Timeout:       15 * time.Second,
	})
	if !snap.OK || !snap.Fetched || snap.RevisionKey != sha {
		t.Fatalf("unexpected managed snapshot: %+v (want sha=%s)", snap, sha)
	}
	if snap.Languages["go"] == 0 || !slices.Contains(snap.ModuleNames, "github.com/acme/demo-service") {
		t.Fatalf("expected go language and module name, got %+v", snap)
	}
	foundDep := false
	for _, d := range snap.RawDeps {
		if d.Kind == "go_mod" && d.Target == "github.com/acme/shared-proto" {
			foundDep = true
		}
	}
	if !foundDep {
		t.Fatalf("expected go.mod dep github.com/acme/shared-proto, got %+v", snap.RawDeps)
	}
	if len(snap.DocExcerpts) == 0 || snap.DocExcerpts[0].Path != "README.md" {
		t.Fatalf("expected README.md excerpt, got %+v", snap.DocExcerpts)
	}
	// Verify zero worktrees were created inside workspacesDir.
	if entries, err := os.ReadDir(wsDir); err == nil && len(entries) > 0 {
		t.Fatalf("managed bare mirror profiling must not create worktrees, found %v", entries)
	}

	// Second call with KnownRevision == sha skips heavy scanning.
	snap2 := rm.ProfileRepository(ctx, ProfileRepositoryRequest{
		MountMode:     domain.RepoMountManaged,
		VCSType:       string(domain.RepoVCSGit),
		RemoteURL:     "file://" + originDir,
		DefaultBranch: "main",
		TenantID:      "default",
		SpaceSlug:     "default",
		RepoSlug:      "demo-service",
		FetchRemote:   true,
		KnownRevision: sha,
		Timeout:       15 * time.Second,
	})
	if !snap2.OK || !snap2.Unchanged || snap2.RevisionKey != sha || len(snap2.RawDeps) != 0 {
		t.Fatalf("expected unchanged short-circuit snapshot, got %+v", snap2)
	}
}

func TestProfileAttachedRepoLeavesDirtyWorkingTreeUntouched(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	originDir := filepath.Join(tmp, "origin")
	initTestGitRepo(t, originDir, map[string]string{
		"README.md":    "# Attached Repo\n",
		"package.json": `{"name":"@acme/web","dependencies":{"react":"^19.0.0","@acme/sdk":"1.0.0"}}`,
	})
	attachedDir := filepath.Join(tmp, "local-dev")
	if out, err := exec.CommandContext(t.Context(), "git", "clone", "file://"+originDir, attachedDir).CombinedOutput(); err != nil {
		t.Fatalf("clone: %v\n%s", err, string(out))
	}
	// Create uncommitted dirty change and untracked file in user's local checkout.
	dirtyFile := filepath.Join(attachedDir, "README.md")
	if err := os.WriteFile(dirtyFile, []byte("# LOCAL UNCOMMITTED EDIT\n"), 0o644); err != nil {
		t.Fatalf("write dirty: %v", err)
	}
	untracked := filepath.Join(attachedDir, "scratch.tmp")
	if err := os.WriteFile(untracked, []byte("keep me"), 0o644); err != nil {
		t.Fatalf("write untracked: %v", err)
	}

	// Add a new commit on origin so fetch actually pulls new refs.
	newFile := filepath.Join(originDir, "CHANGELOG.md")
	if err := os.WriteFile(newFile, []byte("# v2\n"), 0o644); err != nil {
		t.Fatalf("write origin update: %v", err)
	}
	cmd := exec.CommandContext(t.Context(), "git", "-C", originDir, "add", ".")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git add origin: %v %s", err, string(out))
	}
	commitCmd := exec.CommandContext(t.Context(), "git", "-C", originDir, "commit", "-m", "remote update")
	commitCmd.Env = append(nonInteractiveGitEnv(),
		"GIT_AUTHOR_NAME=Tester", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Tester", "GIT_COMMITTER_EMAIL=test@example.com",
	)
	if out, err := commitCmd.CombinedOutput(); err != nil {
		t.Fatalf("git commit origin: %v %s", err, string(out))
	}
	remoteHeadOut, err := exec.CommandContext(t.Context(), "git", "-C", originDir, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatalf("rev-parse origin: %v", err)
	}
	remoteHead := strings.TrimSpace(string(remoteHeadOut))

	rm := NewRepoManager(filepath.Join(tmp, "alex-home"), filepath.Join(tmp, "repos"), filepath.Join(tmp, "ws"), 1)
	snap := rm.ProfileRepository(context.Background(), ProfileRepositoryRequest{
		MountMode:     domain.RepoMountAttached,
		VCSType:       string(domain.RepoVCSGit),
		LocalPath:     attachedDir,
		DefaultBranch: "main",
		FetchRemote:   true,
	})
	if !snap.OK || !snap.Fetched || snap.RevisionKey != remoteHead {
		t.Fatalf("expected attached fetch to observe new origin SHA %s, got %+v", remoteHead, snap)
	}
	// Verify local dirty file & untracked file are 100% untouched!
	gotDirty, err := os.ReadFile(dirtyFile)
	if err != nil || string(gotDirty) != "# LOCAL UNCOMMITTED EDIT\n" {
		t.Fatalf("attached working tree was unexpectedly modified: err=%v content=%q", err, string(gotDirty))
	}
	if _, err := os.Stat(untracked); err != nil {
		t.Fatalf("attached untracked file was unexpectedly removed: %v", err)
	}
}

func TestProfilePlainDirectorySkipsGitFetchAndTracksHash(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	notesDir := filepath.Join(tmp, "research-notes")
	if err := os.MkdirAll(filepath.Join(notesDir, "sub"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(notesDir, "README.md"), []byte("# Notes\n\n## Goals\nTrack experiments.\n"), 0o644); err != nil {
		t.Fatalf("write readme: %v", err)
	}
	if err := os.WriteFile(filepath.Join(notesDir, "sub", "data.py"), []byte("print('hi')\n"), 0o644); err != nil {
		t.Fatalf("write py: %v", err)
	}

	rm := NewRepoManager(filepath.Join(tmp, "alex-home"), filepath.Join(tmp, "repos"), filepath.Join(tmp, "ws"), 1)
	snap := rm.ProfileRepository(context.Background(), ProfileRepositoryRequest{
		MountMode:   domain.RepoMountAttached,
		VCSType:     string(domain.RepoVCSDirectory),
		LocalPath:   notesDir,
		FetchRemote: true, // MUST be skipped for plain directory
	})
	if !snap.OK || snap.Fetched || snap.VCSType != string(domain.RepoVCSDirectory) {
		t.Fatalf("unexpected directory snapshot: %+v", snap)
	}
	if !strings.HasPrefix(snap.RevisionKey, "dir-") || snap.Languages["python"] != 1 || len(snap.DocExcerpts) == 0 {
		t.Fatalf("expected dir hash, python file count, and README excerpt, got %+v", snap)
	}
	snap2 := rm.ProfileRepository(context.Background(), ProfileRepositoryRequest{
		MountMode:     domain.RepoMountAttached,
		VCSType:       string(domain.RepoVCSDirectory),
		LocalPath:     notesDir,
		KnownRevision: snap.RevisionKey,
	})
	if !snap2.OK || !snap2.Unchanged {
		t.Fatalf("expected unchanged directory snapshot, got %+v", snap2)
	}
}
