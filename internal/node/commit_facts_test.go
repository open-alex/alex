package node

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/protocol"
)

func TestCommitFacts(t *testing.T) {
	w := newTown(t)
	if err := os.WriteFile(filepath.Join(w.wt, "名字 a.txt"), []byte("1\n2\n3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.git(w.wt, "add", ".")
	w.git(w.wt, "commit", "-qm", "three lines")
	one := w.git(w.wt, "rev-parse", "HEAD")
	w.git(w.work, "commit", "--allow-empty", "-qm", "meanwhile")
	w.git(w.work, "merge", "-q", "--no-ff", "-m", "Merge one", "one")
	merge := w.git(w.work, "rev-parse", "HEAD")
	for _, id := range []string{one, merge} {
		res, err := w.d.commitFacts(t.Context())(protocol.CommitAsk{Dirs: []string{w.hosted, w.wt}, Commit: id[:9]})
		got, _ := res.(protocol.CommitFacts)
		if err != nil || got.Commit != id || got.Count != 1 || got.Added != 3 || got.Files[0].Path != "名字 a.txt" {
			t.Errorf("%s: %+v %v", id, got, err)
		}
	}
	if _, err := w.d.commitFacts(t.Context())(protocol.CommitAsk{Dirs: []string{w.wt}, Commit: "abcdef1"}); err == nil || !strings.Contains(err.Error(), "没有提交") {
		t.Errorf("a commit that is not there: %v", err)
	}
}
