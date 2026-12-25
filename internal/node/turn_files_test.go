package node

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/protocol"
)

// done waits for a turn to end and returns the files it reports.
func (r *changesRig) done(kind string) string {
	r.t.Helper()
	got, end := r.event(protocol.EventSessionCompleted, protocol.EventSessionError)
	if got != kind {
		r.t.Fatalf("the turn ended with %s %v", got, end)
	}
	raw, _ := json.Marshal(end["files"])
	var files []protocol.TurnFile
	if err := json.Unmarshal(raw, &files); err != nil {
		r.t.Fatal(err)
	}
	var out []string
	for _, f := range files {
		out = append(out, fmt.Sprintf("%s +%d -%d", f.Path, f.Added, f.Removed))
	}
	return strings.Join(out, ", ")
}

// Whatever changed the files, a turn tells at its end which ones it left different.
func TestATurnTellsWhichFilesItChanged(t *testing.T) {
	t.Parallel()
	r, git := newChangesRig(t)
	put(t, r.repo, "mine.txt", "one\ntwo\n") // the owner's own, before it began
	for _, c := range []struct{ does, want string }{
		{does: `echo 口径二 > 账单.md; echo '<p>' > report.html; git add 账单.md; git -c user.name=t -c user.email=t@t commit -qm done`, want: "report.html +1 -0, 账单.md +1 -1"},
		{does: "true", want: ""},
		{does: `echo x > gone; rm gone; rm report.html; printf 'a\0b' > 图.png`, want: "report.html +0 -1, 图.png +0 -0"},
	} {
		r.begin(c.does)
		if got := r.done(protocol.EventSessionCompleted); got != c.want {
			t.Errorf("%s: tells %q, want %q", c.does, got, c.want)
		}
	}
	put(t, r.repo, "later.txt", "by hand\n")
	git("add", "-A")
	r.begin("echo half > half.txt; kill -9 $PPID")
	if got := r.done(protocol.EventSessionError); got != "half.txt +1 -0" {
		t.Errorf("a turn that broke off tells %q", got)
	}
	r.begin(`i=0; while [ $i -lt 320 ]; do echo $i > f$i; i=$((i+1)); done`)
	if got := strings.Count(r.done(protocol.EventSessionCompleted), "+1 -0"); got != maxChangedFiles {
		t.Errorf("tells %d files", got)
	}
	plain := t.TempDir()
	r.begin("echo x > new.txt", func(p *protocol.DispatchCommandParams) { p.CWD = plain })
	if got := r.done(protocol.EventSessionCompleted); got != "" || fileSize(filepath.Join(plain, "new.txt")) == 0 {
		t.Errorf("without Git it tells %q", got)
	}
}

// Two conversations at work in one directory: nobody knows whose change it is.
func TestATurnDoesNotTellWhatAnotherMayHaveChanged(t *testing.T) {
	t.Parallel()
	r, _ := newChangesRig(t)
	r.begin("echo a > a.txt; " + until("go"))
	soon(t, "the first never wrote", written(r.repo, "a.txt"))
	r.begin("echo b > b.txt; "+until("on"), func(p *protocol.DispatchCommandParams) { p.SessionID = "other" })
	soon(t, "the second never wrote", written(r.repo, "b.txt"))
	put(t, r.repo, "go", "")
	if got := r.done(protocol.EventSessionCompleted); got != "" {
		t.Errorf("the first tells %q", got)
	}
	put(t, r.repo, "on", "")
	if got := r.done(protocol.EventSessionCompleted); got != "" {
		t.Errorf("the second tells %q", got)
	}
	if err := os.Remove(filepath.Join(r.repo, "a.txt")); err != nil {
		t.Fatal(err)
	}
	r.begin("echo c > c.txt")
	if got := r.done(protocol.EventSessionCompleted); got != "c.txt +1 -0" {
		t.Errorf("one by itself tells %q", got)
	}
}
