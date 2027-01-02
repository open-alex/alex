package node

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/protocol"
)

func spareDevices(t *testing.T) (home, far *Daemon, repo string, git func(dir string, args ...string) string) {
	t.Helper()
	// Git tidies up by itself in the background after a commit or a fetch: that would
	// still write while the directory of the test is being removed.
	quiet := filepath.Join(t.TempDir(), "gitconfig")
	write(t, quiet, "[gc]\n\tauto = 0\n[maintenance]\n\tauto = false\n")
	for k, v := range map[string]string{"GIT_CONFIG_GLOBAL": quiet, "GIT_AUTHOR_NAME": "a", "GIT_AUTHOR_EMAIL": "a@example.com", "GIT_COMMITTER_NAME": "a", "GIT_COMMITTER_EMAIL": "a@example.com"} {
		t.Setenv(k, v)
	}
	git = func(dir string, args ...string) string {
		t.Helper()
		out, err := spareGit(t.Context(), dir, args...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	repo = filepath.Join(t.TempDir(), "todo")
	git(filepath.Dir(repo), "init", "-q", "-b", "main", repo)
	write(t, filepath.Join(repo, "a.txt"), "one\n")
	git(repo, "add", ".")
	git(repo, "commit", "-qm", "one")
	home, far = &Daemon{}, &Daemon{}
	home.cfg.NodeDir, far.cfg.NodeDir = t.TempDir(), t.TempDir()
	return home, far, repo, git
}

func write(t *testing.T, path, text string) {
	t.Helper()
	writeBytes(t, path, []byte(text))
}

func (d *Daemon) spareStep(t *testing.T, q protocol.SpareRepoRequest) protocol.SpareRepoResult {
	t.Helper()
	res, err := d.spareRepo(t.Context(), q)
	if err != nil {
		t.Fatalf("%s: %v", q.Step, err)
	}
	return res
}

func carryPack(t *testing.T, from, to *Daemon, p protocol.SpareRepoResult) {
	t.Helper()
	for at := int64(0); at < p.Size; {
		piece := from.spareStep(t, protocol.SpareRepoRequest{Step: protocol.SpareRead, Token: p.Token, Offset: at})
		to.spareStep(t, protocol.SpareRepoRequest{Step: protocol.SpareWrite, Token: p.Token, Offset: at, Data: piece.Data})
		at += int64(len(piece.Data))
	}
}

// The repository has no remote at all: everything goes from device to device.
func TestSpareRepositoryThereAndBack(t *testing.T) {
	home, far, repo, git := spareDevices(t)
	write(t, filepath.Join(repo, "mine.txt"), "not committed\n")
	tip := home.spareStep(t, protocol.SpareRepoRequest{Step: protocol.SparePack, Dir: repo, Tip: true})
	if tip.Branch != "main" || tip.Commits != 1 {
		t.Fatalf("%+v", tip)
	}
	carryPack(t, home, far, tip)
	got := far.spareStep(t, protocol.SpareRepoRequest{Step: protocol.SpareUpdate, ID: "r1", Branch: tip.Branch, Token: tip.Token, Ref: tip.Ref})
	if got.Head != tip.Head {
		t.Fatalf("%+v", got)
	}
	// Two conversations do not see each other's files.
	one := far.spareStep(t, protocol.SpareRepoRequest{Step: protocol.SpareOpen, ID: "r1", Name: "todo", Branch: "main", Key: "k1"})
	two := far.spareStep(t, protocol.SpareRepoRequest{Step: protocol.SpareOpen, ID: "r1", Name: "todo", Branch: "main", Key: "k2"})
	write(t, filepath.Join(one.Dir, "a.txt"), "two\n")
	if b, _ := os.ReadFile(filepath.Join(two.Dir, "a.txt")); string(b) != "one\n" {
		t.Fatalf("%q", b)
	}
	if p := far.spareStep(t, protocol.SpareRepoRequest{Step: protocol.SparePack, Dir: one.Dir}); p.Commits != 0 || p.Dirty != 1 {
		t.Fatalf("%+v", p)
	}
	if c := far.spareStep(t, protocol.SpareRepoRequest{Step: protocol.SpareClose, Dir: one.Dir}); !c.Kept {
		t.Fatal("work that is not committed was thrown away")
	}
	git(one.Dir, "commit", "-qam", "two")
	send := func(have string) protocol.SpareRepoResult {
		p := far.spareStep(t, protocol.SpareRepoRequest{Step: protocol.SparePack, Dir: one.Dir, Have: have})
		carryPack(t, far, home, p)
		took := home.spareStep(t, protocol.SpareRepoRequest{Step: protocol.SpareTake, Dir: repo, Token: p.Token, Ref: p.Ref, Have: p.Head, Branch: "alex/k1"})
		if git(repo, "rev-parse", took.Branch) != p.Head {
			t.Fatalf("%+v", took)
		}
		return took
	}
	first := send("")
	if first.Branch != "alex/k1" {
		t.Fatal(first.Branch)
	}
	// What is checked out at home, and what lies there, stays as it is.
	if git(repo, "rev-parse", "--abbrev-ref", "HEAD") != "main" || git(repo, "status", "--porcelain") != "?? mine.txt" {
		t.Fatal(git(repo, "status"))
	}
	if refs := git(repo, "for-each-ref", "refs/alex"); refs != "" {
		t.Fatal(refs)
	}
	write(t, filepath.Join(one.Dir, "a.txt"), "three\n")
	git(one.Dir, "commit", "-qam", "three")
	if c := far.spareStep(t, protocol.SpareRepoRequest{Step: protocol.SpareClose, Dir: one.Dir, Have: first.Head}); !c.Kept {
		t.Fatal("a commit that is nowhere else was thrown away")
	}
	send(first.Head)
	// It was rewritten: what is at home already is not lost.
	git(one.Dir, "commit", "-q", "--amend", "-m", "three, again")
	last := send("")
	if last.Branch == "alex/k1" || !strings.HasPrefix(last.Branch, "alex/k1-") {
		t.Fatal(last.Branch)
	}
	if c := far.spareStep(t, protocol.SpareRepoRequest{Step: protocol.SpareClose, Dir: one.Dir, Have: last.Head}); c.Kept || isDir(one.Dir) || !isDir(two.Dir) {
		t.Fatalf("%+v", c)
	}
}

func TestSpareRepositoryRefuses(t *testing.T) {
	_, far, repo, _ := spareDevices(t)
	far.grant = &protocol.WorkspaceGrant{Work: t.TempDir()}
	for name, q := range map[string]protocol.SpareRepoRequest{
		"a directory it is not opened for": {Step: protocol.SparePack, Dir: repo},
		"to remove what is the owner's":    {Step: protocol.SpareClose, Dir: far.grant.Work},
		"a path as a key":                  {Step: protocol.SpareOpen, ID: "r", Name: "x", Branch: "main", Key: "../x"},
		"an option as a branch":            {Step: protocol.SpareUpdate, ID: "r", Remote: "example.com/a/b", Branch: "--upload-pack=x"},
		"a remote that is a command":       {Step: protocol.SpareUpdate, ID: "r", Remote: "ext::sh -c x/y"},
		"a pack from elsewhere":            {Step: protocol.SpareRead, Token: "../journal.db"},
		"a branch of the owner's":          {Step: protocol.SpareTake, Dir: far.grant.Work, Token: "p", Ref: "refs/alex/pack/p", Have: strings.Repeat("a", 40), Branch: "main"},
	} {
		if _, err := far.spareRepo(t.Context(), q); err == nil {
			t.Errorf("it takes %s", name)
		}
	}
}

func TestLoadAverageIsRead(t *testing.T) {
	if n := loadAverage(); n < 0 || n > 10000 {
		t.Fatal(n)
	}
}
