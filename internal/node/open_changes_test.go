package node

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/open-alex/alex/internal/protocol"
)

// What other worktrees have and no remote branch does is told, however it got there. It is
// no longer once it is in, and new files alone are no change.
func TestChangesInOtherWorktrees(t *testing.T) {
	dir, git := repository(t)
	line := git("symbolic-ref", "--short", "HEAD")
	beside := filepath.Join(realTemp(t), "fix")
	git("worktree", "add", "-q", "-b", "fix/total", beside)
	in := func(args ...string) string { return git(append([]string{"-C", beside}, args...)...) }
	look := func(from string) []protocol.OpenChange {
		t.Helper()
		got, err := lookAtDir(t.Context())(protocol.WorkdirInfo{Dir: from, Beside: true})
		if err != nil {
			t.Fatal(err)
		}
		return got.(protocol.WorkdirInfo).Open
	}
	none := func(why string) {
		t.Helper()
		if got := look(dir); len(got) != 0 {
			t.Fatalf("%s: %+v", why, got)
		}
	}
	is := func(commits int, files ...string) protocol.OpenChange {
		t.Helper()
		got := look(dir)
		if len(got) != 1 || got[0].Dir != beside || got[0].Branch != "fix/total" || got[0].Commits != commits || got[0].Total != len(files) {
			t.Fatalf("want %d commits with %v: %+v", commits, files, got)
		}
		for _, f := range files {
			if !slices.Contains(got[0].Files, f) {
				t.Fatalf("%s is missing: %+v", f, got[0])
			}
		}
		return got[0]
	}
	none("nothing was changed")
	put(t, beside, "sketch.txt", "x")
	none("there is only a new file")
	put(t, beside, "账单.md", "口径二\n")
	is(0, "账单.md", "sketch.txt")
	in("add", "账单.md")
	in("commit", "-qm", "改口径")
	if c := is(1, "账单.md", "sketch.txt"); c.Subject != "改口径" {
		t.Fatalf("%+v", c)
	}
	if got := look(beside); len(got) != 0 {
		t.Fatalf("it hears of itself: %+v", got)
	}

	// With a remote, being pushed for review does not count as being in.
	remote := filepath.Join(realTemp(t), "remote.git")
	git("init", "-q", "--bare", remote)
	git("remote", "add", "origin", remote)
	git("push", "-q", "origin", line, "fix/total")
	is(1, "账单.md", "sketch.txt")
	git("merge", "-q", "--no-ff", "-m", "merge", "fix/total")
	is(1, "账单.md", "sketch.txt")
	git("push", "-q", "origin", line)
	none("it is in")
}
