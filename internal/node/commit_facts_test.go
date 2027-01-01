package node

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/protocol"
)

func TestCommitFacts(t *testing.T) {
	w := newTown(t)
	writeBytes(t, filepath.Join(w.wt, "名字 a.txt"), []byte("1\n2\n3\n"))
	w.git(w.wt, "add", ".")
	w.git(w.wt, "commit", "-qm", "three lines")
	one := w.git(w.wt, "rev-parse", "HEAD")
	w.git(w.work, "commit", "--allow-empty", "-qm", "meanwhile")
	w.git(w.work, "merge", "-q", "--no-ff", "-m", "Merge one", "one")
	merge := w.git(w.work, "rev-parse", "HEAD")
	for _, id := range []string{one, merge} {
		res, err := w.d.commitFacts(t.Context())(protocol.CommitAsk{Dirs: []string{w.hosted, w.wt}, Commit: id[:9]})
		got, _ := res.(protocol.CommitFacts)
		if err != nil || got.Repository != w.work || got.Diff != "" || got.Commit != id || got.Count != 1 || got.Added != 3 || got.Files[0].Path != "名字 a.txt" {
			t.Errorf("%s: %+v %v", id, got, err)
		}
	}
	facts := func(id string, dir string) protocol.CommitFacts {
		t.Helper()
		res, err := w.d.commitFacts(t.Context())(protocol.CommitAsk{Dirs: []string{dir}, Commit: id})
		if err != nil {
			t.Fatal(err)
		}
		return res.(protocol.CommitFacts)
	}
	if !facts(one, w.wt).Unpushed {
		t.Error("nobody pushed it, and that is not said")
	}
	w.git(w.wt, "push", "-q", "origin", "one")
	if facts(one, w.wt).Unpushed || !facts(merge, w.work).Unpushed {
		t.Error("the branch is pushed, the merge is not")
	}
	if facts(w.git(w.hosted, "rev-parse", "HEAD"), w.hosted).Unpushed {
		t.Error("a repository without a remote has nowhere to push to")
	}
	res, err := w.d.commitFacts(t.Context())(protocol.CommitAsk{Dirs: []string{w.hosted, w.hosted, w.wt}, Commit: merge[:9], File: "名字 a.txt"})
	if got, ok := res.(protocol.CommitFacts); err != nil || !ok || got.Commit != merge || !strings.Contains(got.Diff, "+3") {
		t.Errorf("merge diff: %+v %v", res, err)
	}
	if _, err := w.d.commitFacts(t.Context())(protocol.CommitAsk{Dirs: []string{w.wt}, Commit: "abcdef1"}); err == nil || !strings.Contains(err.Error(), "没有提交") {
		t.Errorf("a commit that is not there: %v", err)
	}
	if _, err := w.d.commitFacts(t.Context())(protocol.CommitAsk{Dirs: []string{w.wt}, Commit: "HEAD"}); err == nil {
		t.Error("accepted a symbolic ref")
	}
	w.d.grant.FullAccess = false
	if _, err := w.d.commitFacts(t.Context())(protocol.CommitAsk{Dirs: []string{w.wt}, Commit: one}); !errors.Is(err, errNotOpened) {
		t.Errorf("read outside the grant: %v", err)
	}
}
