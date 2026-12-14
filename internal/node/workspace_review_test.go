package node

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/open-alex/alex/api/gen/nodepb"
	"github.com/open-alex/alex/internal/domain"
)

func TestReviewBoundaries(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"../draft", "/etc/passwd", "./draft", ".git/config", "a/.env.example", "private.key", "a/.ssh/id_rsa", "a\x00b", "broken\nrecord", "a\\b"} {
		if reviewPath(name) {
			t.Errorf("unexpected visible path %q", name)
		}
	}
	if !reviewPath("文档/阶段 1.md") {
		t.Fatal("regular path was rejected")
	}
	if visibleBranch("alex/other", "alex/here") {
		t.Fatal("sibling branch must be private")
	}
	b := reviewBuffer{limit: 2}
	if _, err := b.Write([]byte("abc")); !errors.Is(err, errReviewLarge) || b.buf.Len() > 0 {
		t.Error("unbounded output")
	}
}

func TestMountedWorkspaceReview(t *testing.T) {
	t.Parallel()
	_, clone := initTestBareAndClone(t)
	ctx := t.Context()
	ws := t.TempDir()
	manager := NewRepoManager(t.TempDir(), t.TempDir(), ws, 1)
	prepared, err := manager.PrepareRunWorkspace(ctx, PrepareWorkspaceRequest{
		TenantID: "tenant", UserID: "owner", SpaceSlug: "demo", ScopeID: "session-a", ProjectSlug: "project",
		Mounts: []domain.MountedRepoSpec{{RepositoryID: "r", Slug: "repo", Alias: "repo", VCSType: "git", MountMode: domain.RepoMountAttached, LocalPath: clone, DefaultBranch: "main"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if prepared.Release != nil {
		defer prepared.Release()
	}
	wm := NewWorktreeManager(ws, "hub")
	dir := prepared.WorktreePath
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close() // temporary fixture
	if err := root.WriteFile("earlier.md", []byte("prior work"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := wm.CreateCheckpoint(ctx, dir, "run-a", 0); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile("new.md", []byte("draft"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile("large.txt", []byte(strings.Repeat("x", reviewMaxBytes+1)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := root.Symlink("earlier.md", "link"); err != nil {
		t.Fatal(err)
	}
	cp, err := wm.CreateCheckpoint(ctx, dir, "run-a", 1)
	if err != nil {
		t.Fatal(err)
	}
	cmd := &nodepb.ReviewWorkspaceCommand{TenantId: "tenant", UserId: "owner", RunId: "run-a", ScopeId: "session-a", WorktreePath: dir, Checkpoint: cp, View: "changes"}
	result, err := wm.review(ctx, cmd)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) != 3 {
		t.Fatalf("invalid change count %v", result.Entries)
	}
	cmd.View = "file"
	cmd.Path = "large.txt"
	if _, err := wm.review(ctx, cmd); !errors.Is(err, errReviewLarge) {
		t.Fatal("unbounded read", err)
	}
	cmd.Path = "link"
	if _, err := wm.review(ctx, cmd); !errors.Is(err, errReviewDenied) {
		t.Fatal("followed symlink", err)
	}
	cmd.Path = "new.md"
	cmd.ScopeId = "session-b"
	if _, err := wm.review(ctx, cmd); !errors.Is(err, errReviewDenied) {
		t.Fatal("changed scope", err)
	}
	cmd.ScopeId = "session-a"
	cmd.UserId = "another"
	if _, err := wm.review(ctx, cmd); !errors.Is(err, errReviewDenied) {
		t.Fatal("changed owner", err)
	}
	cmd.UserId = "owner"
	cmd.Checkpoint = "refs/alex/checkpoints/run-b/1"
	if _, err := wm.review(ctx, cmd); !errors.Is(err, errReviewDenied) {
		t.Fatal("changed checkpoint", err)
	}
}

func TestReadOnlySingleRepoAndMultiRepoWorkspaceReview(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	t.Run("readonly_single_attached_repo_retains_snapshot_and_baseline", func(t *testing.T) {
		t.Parallel()
		_, clone := initTestBareAndClone(t)
		ws := t.TempDir()
		rm := NewRepoManager(t.TempDir(), t.TempDir(), ws, 1)
		prep, err := rm.PrepareRunWorkspace(ctx, PrepareWorkspaceRequest{
			TenantID: "tenant", UserID: "owner", SpaceSlug: "demo", ProjectSlug: "proj", ScopeID: "thread-ro",
			ReadOnly: true, Ephemeral: false,
			Mounts: []domain.MountedRepoSpec{{
				RepositoryID: "r1", Slug: "app", Alias: "app", VCSType: "git",
				MountMode: domain.RepoMountAttached, LocalPath: clone, DefaultBranch: "main",
			}},
		})
		if err != nil {
			t.Fatalf("PrepareRunWorkspace ro: %v", err)
		}
		defer prep.Release()
		if prep.WorktreePath == "" {
			t.Fatalf("expected single read-only attached repo to populate WorktreePath for review")
		}
		if len(prep.Ephemeral) != 0 {
			t.Fatalf("expected non-ephemeral read-only worktree retained post-run, got ephemeral=%+v", prep.Ephemeral)
		}
		wm := NewWorktreeManager(ws, "hub")
		if _, err := wm.CreateCheckpoint(ctx, prep.WorktreePath, "run-ro", 0); err != nil {
			t.Fatalf("baseline /0: %v", err)
		}
		cp, err := wm.CreateCheckpoint(ctx, prep.WorktreePath, "run-ro", 1)
		if err != nil {
			t.Fatalf("checkpoint /1: %v", err)
		}
		res, err := wm.review(ctx, &nodepb.ReviewWorkspaceCommand{
			TenantId: "tenant", UserId: "owner", ScopeId: "thread-ro", RunId: "run-ro",
			WorktreePath: prep.WorktreePath, Checkpoint: cp, View: "changes",
		})
		if err != nil {
			t.Fatalf("review changes on read-only repo failed: %v", err)
		}
		if res.Base == "" || len(res.Entries) != 0 {
			t.Fatalf("expected valid /0 baseline and 0 changes, got %+v", res)
		}
	})

	t.Run("multi_repo_aggregates_changes_tree_branches_history_and_file", func(t *testing.T) {
		t.Parallel()
		_, clone1 := initTestBareAndClone(t)
		_, clone2 := initTestBareAndClone(t)
		ws := t.TempDir()
		rm := NewRepoManager(t.TempDir(), t.TempDir(), ws, 1)
		prep, err := rm.PrepareRunWorkspace(ctx, PrepareWorkspaceRequest{
			TenantID: "tenant", UserID: "owner", SpaceSlug: "demo", ProjectSlug: "proj", ScopeID: "matter-multi",
			ReadOnly: false,
			Mounts: []domain.MountedRepoSpec{
				{RepositoryID: "r1", Slug: "web", Alias: "web", VCSType: "git", MountMode: domain.RepoMountAttached, LocalPath: clone1, DefaultBranch: "main"},
				{RepositoryID: "r2", Slug: "api", Alias: "api", VCSType: "git", MountMode: domain.RepoMountAttached, LocalPath: clone2, DefaultBranch: "main"},
			},
		})
		if err != nil {
			t.Fatalf("PrepareRunWorkspace multi: %v", err)
		}
		defer prep.Release()

		wm := NewWorktreeManager(ws, "hub")
		if _, err := wm.CreateCheckpoint(ctx, prep.WorktreePath, "run-m1", 0); err != nil {
			t.Fatalf("multi baseline /0: %v", err)
		}
		root, err := os.OpenRoot(prep.WorktreePath)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()
		if err := root.WriteFile("web/ui.ts", []byte("export const x = 1;\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := root.WriteFile("api/handler.go", []byte("package api\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		cp, err := wm.CreateCheckpoint(ctx, prep.WorktreePath, "run-m1", 1)
		if err != nil {
			t.Fatalf("multi checkpoint /1: %v", err)
		}

		changed := wm.ChangedFiles(ctx, prep.WorktreePath, "")
		if len(changed) != 2 {
			t.Fatalf("expected 2 prefixed changed files, got %v", changed)
		}
		makeCmd := func(view, path string) *nodepb.ReviewWorkspaceCommand {
			return &nodepb.ReviewWorkspaceCommand{
				TenantId: "tenant", UserId: "owner", ScopeId: "matter-multi", RunId: "run-m1",
				WorktreePath: prep.WorktreePath, Checkpoint: cp, View: view, Path: path,
			}
		}
		changesRes, err := wm.review(ctx, makeCmd("changes", ""))
		if err != nil || len(changesRes.Entries) != 2 {
			t.Fatalf("multi review changes: res=%+v err=%v", changesRes, err)
		}
		branchesRes, err := wm.review(ctx, makeCmd("branches", ""))
		if err != nil || len(branchesRes.Entries) < 2 {
			t.Fatalf("multi review branches: res=%+v err=%v", branchesRes, err)
		}
		fileRes, err := wm.review(ctx, makeCmd("file", "api/handler.go"))
		if err != nil || !strings.Contains(fileRes.Content, "package api") {
			t.Fatalf("multi review file: res=%+v err=%v", fileRes, err)
		}
	})
}
