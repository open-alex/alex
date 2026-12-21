package node

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitTurnSnapshotAndUndoRef(t *testing.T) {
	ctx := context.Background()
	repo := t.TempDir()
	runGit := func(args ...string) string {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", repo}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}
	runGit("init")
	runGit("config", "user.email", "test@alex.local")
	runGit("config", "user.name", "Alex")
	_ = os.WriteFile(filepath.Join(repo, "app.go"), []byte("v1\n"), 0o644)
	runGit("add", ".")
	runGit("commit", "-m", "init")

	// Snapshot turn 1 (clean v1).
	ref1, _, err := SnapshotTurnRef(ctx, repo, "ses_undo", 1)
	if err != nil || ref1 != "refs/alex/turns/ses_undo/1" {
		t.Fatalf("SnapshotTurnRef 1 failed: ref=%q err=%v", ref1, err)
	}

	// Turn 2 edits app.go and adds temp.txt.
	_ = os.WriteFile(filepath.Join(repo, "app.go"), []byte("v2\n"), 0o644)
	_ = os.WriteFile(filepath.Join(repo, "temp.txt"), []byte("turn2\n"), 0o644)
	ref2, _, err := SnapshotTurnRef(ctx, repo, "ses_undo", 2)
	if err != nil || ref2 != "refs/alex/turns/ses_undo/2" {
		t.Fatalf("SnapshotTurnRef 2 failed: ref=%q err=%v", ref2, err)
	}

	// Verify git stash was NEVER touched.
	if st := runGit("stash", "list"); st != "" {
		t.Fatalf("SnapshotTurnRef must never touch git stash, got: %s", st)
	}

	refs, err := ListTurnRefs(ctx, repo, "ses_undo")
	if err != nil || len(refs) != 2 || refs[0] != ref2 || refs[1] != ref1 {
		t.Fatalf("unexpected ListTurnRefs order: %v err=%v", refs, err)
	}

	// Undo WITHOUT force while working tree is dirty MUST refuse with ErrUndoDirtyWorktree.
	if _, err := UndoTurn(ctx, repo, "ses_undo", ref1, false); !errors.Is(err, ErrUndoDirtyWorktree) {
		t.Fatalf("expected ErrUndoDirtyWorktree without force, got %v", err)
	}

	// Undo WITH force restores v1 and removes post-snapshot temp.txt.
	res, err := UndoTurn(ctx, repo, "ses_undo", ref1, true)
	if err != nil || res.RestoredRef != ref1 || res.TurnIndex != 1 {
		t.Fatalf("UndoTurn force failed: %+v err=%v", res, err)
	}
	got, _ := os.ReadFile(filepath.Join(repo, "app.go"))
	if string(got) != "v1\n" {
		t.Fatalf("expected app.go restored to v1, got %q", string(got))
	}
	if _, err := os.Stat(filepath.Join(repo, "temp.txt")); !os.IsNotExist(err) {
		t.Fatalf("expected temp.txt removed after forced undo to turn 1")
	}

	// Undo to turn 2 (from clean v1 tree) works WITHOUT force!
	if _, err := UndoTurn(ctx, repo, "ses_undo", ref2, false); err != nil {
		t.Fatalf("UndoTurn to ref2 from clean tree failed: %v", err)
	}
	got2, _ := os.ReadFile(filepath.Join(repo, "app.go"))
	if string(got2) != "v2\n" {
		t.Fatalf("expected app.go restored to v2, got %q", string(got2))
	}
}
