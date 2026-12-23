package node

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitTurnSnapshot(t *testing.T) {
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
}
