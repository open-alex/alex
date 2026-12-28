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

// The Linux image and the hosted runner both need this capability. An
// ordinary add must normalize the fixture; an undo snapshot must not.
func TestUndoSnapshotUsesRawBytes(t *testing.T) {
	ctx := t.Context()
	repo, git := repository(t)
	version := git("version")
	put(t, repo, ".gitattributes", "*.txt text eol=lf\n")
	put(t, repo, "line.txt", "one\r\ntwo\r\n")
	raw := git("hash-object", "--no-filters", "line.txt")
	if git("-c", "core.safecrlf=false", "hash-object", "--path=line.txt", "line.txt") == raw {
		t.Fatalf("%s: fixture did not exercise CRLF conversion", version)
	}
	g, n := asTheyAre(ctx, repo)
	if n.Exact == "" {
		t.Fatalf("%s: undo requires git --attr-source and GIT_ATTR_SOURCE: %v", version, n.refusal())
	}
	g.index = filepath.Join(t.TempDir(), "index")
	_, commit, err := g.snapshot(ctx, "raw", 1, g.head(ctx))
	if err != nil {
		t.Fatal(err)
	}
	if got := git("rev-parse", commit+":line.txt"); got != raw {
		t.Fatalf("%s: undo snapshot changed line endings: %s, want %s", version, got, raw)
	}
	if got := git("ls-files", "--", "line.txt", ".gitattributes"); got != "" {
		t.Fatalf("changed the owner's index: %s", got)
	}
}
