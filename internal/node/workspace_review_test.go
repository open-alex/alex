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
