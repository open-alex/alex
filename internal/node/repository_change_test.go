package node

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/protocol"
)

// bench is a device with one repository that has a remote.
type bench struct {
	*testing.T
	d          *Daemon
	home, repo string
}

func newBench(t *testing.T) *bench {
	home := realTemp(t)
	t.Setenv("HOME", home)
	conf := filepath.Join(home, ".alex")
	if err := os.Mkdir(conf, 0700); err != nil {
		t.Fatal(err)
	}
	writeBytes(t, filepath.Join(conf, "project-roots.json"), []byte(`["/"]`))
	b := &bench{t, &Daemon{cfg: DaemonConfig{NodeDir: conf}}, home, filepath.Join(home, "work", "app")}
	far := filepath.Join(home, "far.git")
	b.git(home, "init", "-q", "--bare", "-b", "main", far)
	b.git(home, "init", "-q", "-b", "main", b.repo)
	b.git(b.repo, "config", "user.name", "fixture")
	b.git(b.repo, "config", "user.email", "fixture@example.invalid")
	writeBytes(t, filepath.Join(b.repo, "a"), []byte("one"))
	b.git(b.repo, "add", ".")
	b.git(b.repo, "commit", "-qm", "first")
	b.git(b.repo, "remote", "add", "origin", far)
	b.git(b.repo, "push", "-qu", "origin", "main")
	return b
}

func (b *bench) git(dir string, args ...string) string {
	b.Helper()
	cmd := exec.CommandContext(b.Context(), "git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		b.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (b *bench) ask(q protocol.RepositoryChange) (protocol.RepositoryStanding, error) {
	res, err := b.d.changeRepository(b.Context())(q)
	out, _ := res.(protocol.RepositoryStanding)
	return out, err
}

func (b *bench) look(path string) protocol.RepositoryStanding {
	b.Helper()
	out, err := b.ask(protocol.RepositoryChange{Do: protocol.RepositoryLook, Path: path})
	if err != nil {
		b.Fatal(err)
	}
	return out
}

func (b *bench) remove(path string) (protocol.RepositoryStanding, error) {
	b.Helper()
	return b.ask(protocol.RepositoryChange{Do: protocol.RepositoryDelete, Path: path, Seen: b.look(path).Seen})
}

func TestDeletedRepositoryCanBeTakenBack(t *testing.T) {
	b := newBench(t)
	clean, dirty, apart := filepath.Join(b.home, "wt", "clean"), filepath.Join(b.home, "wt", "dirty"), filepath.Join(b.home, "wt", "apart")
	b.git(b.repo, "worktree", "add", "-q", "-b", "one", clean)
	b.git(b.repo, "worktree", "add", "-q", "-b", "two", dirty)
	b.git(b.repo, "worktree", "add", "-q", "--detach", apart)
	writeBytes(t, filepath.Join(dirty, "draft"), []byte("mine"))
	b.git(apart, "commit", "-q", "--allow-empty", "-m", "only here")
	only := b.git(apart, "rev-parse", "HEAD")

	if now := b.look(b.repo); len(now.Worktrees) != 3 || now.Changed != 0 || now.Unpushed != 0 {
		t.Fatalf("%+v", now)
	}
	if _, err := b.remove(b.repo); err == nil || !strings.Contains(err.Error(), "3 个工作树") {
		t.Fatal("its worktrees would be left without it", err)
	}
	if gone, err := b.remove(clean); err != nil || gone.Trash != "" || isDir(clean) {
		t.Fatalf("%+v %v", gone, err)
	}
	// What he was shown has to hold still.
	seen := b.look(dirty).Seen
	writeBytes(t, filepath.Join(dirty, "another"), []byte("new"))
	if _, err := b.ask(protocol.RepositoryChange{Do: protocol.RepositoryDelete, Path: dirty, Seen: seen}); err == nil || !isDir(dirty) {
		t.Fatal("deleted more than he agreed to", err)
	}
	gone, err := b.remove(dirty)
	if err != nil || isDir(dirty) {
		t.Fatal(err)
	}
	if text, err := os.ReadFile(filepath.Join(gone.Trash, "draft")); err != nil || string(text) != "mine" {
		t.Fatal(gone.Trash, err)
	}
	if gone, err = b.remove(apart); err != nil || gone.Kept != "kept/apart" || b.git(b.repo, "rev-parse", gone.Kept) != only {
		t.Fatalf("%+v %v", gone, err)
	}
	if left := b.git(b.repo, "worktree", "list", "--porcelain"); strings.Count(left, "worktree ") != 1 {
		t.Fatal(left)
	}
	writeBytes(t, filepath.Join(b.repo, "b"), []byte("x"))
	b.git(b.repo, "stash", "-u", "-q")
	b.git(b.repo, "commit", "-q", "--allow-empty", "-m", "not pushed")
	if now := b.look(b.repo); now.Stashes != 1 || now.Unpushed != 2 || now.Ahead != 1 { // and the one that was kept
		t.Fatalf("%+v", now)
	}
	if gone, err = b.remove(b.repo); err != nil || isDir(b.repo) || b.git(gone.Trash, "stash", "list") == "" {
		t.Fatalf("%+v %v", gone, err)
	}
	// Another one of that name goes beside it.
	b.git(b.home, "clone", "-q", "far.git", b.repo)
	if again, err := b.remove(b.repo); err != nil || again.Trash == gone.Trash || !isDir(gone.Trash) {
		t.Fatalf("%+v %v", again, err)
	}
}

func TestRepositoryKeepsItsWorktreesWhenItMoves(t *testing.T) {
	b := newBench(t)
	apart, within := filepath.Join(b.home, "apart"), filepath.Join(b.repo, "trees", "within")
	b.git(b.repo, "worktree", "add", "-q", "-b", "one", apart)
	b.git(b.repo, "worktree", "add", "-q", "-b", "two", within)
	move := func(from, to string) (protocol.RepositoryStanding, error) {
		return b.ask(protocol.RepositoryChange{Do: protocol.RepositoryMove, Path: from, To: to})
	}
	for _, to := range []string{"", "a\nb", apart, filepath.Join(b.repo, "x"), filepath.Join(b.home, "nowhere", "x"), filepath.Join(b.home, ".alex", "x")} {
		if _, err := move(b.repo, to); err == nil || !isDir(b.repo) {
			t.Fatal("moved to", to, err)
		}
	}
	got, err := move(b.repo, "renamed")
	to := filepath.Join(b.home, "work", "renamed")
	if err != nil || got.Path != to || got.Main != to || isDir(b.repo) {
		t.Fatalf("%+v %v", got, err)
	}
	within = filepath.Join(to, "trees", "within")
	for _, tree := range []string{apart, within} {
		if now := b.look(tree); now.Main != to {
			t.Fatalf("%+v", now)
		}
	}
	if got, err = move(apart, "~/elsewhere"); err != nil || got.Path != filepath.Join(b.home, "elsewhere") || got.Main != to || got.Branch != "one" {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestBranchAndPull(t *testing.T) {
	b := newBench(t)
	other := filepath.Join(b.home, "other")
	b.git(b.home, "clone", "-q", "far.git", other)
	b.git(other, "-c", "user.name=f", "-c", "user.email=f@example.invalid", "commit", "-q", "--allow-empty", "-m", "second")
	b.git(other, "push", "-q", "origin", "main", "main:feature")
	got, err := b.ask(protocol.RepositoryChange{Do: protocol.RepositoryPull, Path: b.repo})
	if err != nil || got.Behind != 0 || b.git(b.repo, "rev-parse", "main") != b.git(other, "rev-parse", "main") {
		t.Fatalf("%+v %v", got, err)
	}
	if got, err = b.ask(protocol.RepositoryChange{Do: protocol.RepositoryBranches, Path: b.repo}); err != nil || !slices.Equal(got.Branches, []string{"main", "feature"}) {
		t.Fatal(got.Branches, err)
	}
	if got, err = b.ask(protocol.RepositoryChange{Do: protocol.RepositoryBranch, Path: b.repo, To: "feature"}); err != nil || got.Branch != "feature" || got.Upstream != "origin/feature" {
		t.Fatalf("%+v %v", got, err)
	}
	for _, to := range []string{"absent", "--orphan", ""} {
		if _, err = b.ask(protocol.RepositoryChange{Do: protocol.RepositoryBranch, Path: b.repo, To: to}); err == nil {
			t.Fatal("switched to", to)
		}
	}
	// What Git says against it is for him to read.
	b.git(b.repo, "switch", "-q", "-c", "own", "main")
	writeBytes(t, filepath.Join(b.repo, "a"), []byte("two"))
	b.git(b.repo, "commit", "-qam", "own")
	writeBytes(t, filepath.Join(b.repo, "a"), []byte("three"))
	if _, err = b.ask(protocol.RepositoryChange{Do: protocol.RepositoryBranch, Path: b.repo, To: "main"}); err == nil || !strings.Contains(err.Error(), "Git 没有照做：") || strings.Contains(err.Error(), "exit status") {
		t.Fatal(err)
	}
}

func TestWhatIsNotChangedFromThePage(t *testing.T) {
	b := newBench(t)
	own := filepath.Join(b.home, ".alex", "worktrees", "ses")
	b.git(b.repo, "worktree", "add", "-q", "--detach", own)
	plain, link := filepath.Join(b.home, "plain"), filepath.Join(b.home, "link")
	if err := os.Mkdir(plain, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(b.repo, link); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{own, plain, link, b.home, "/", "work/app", b.repo + "/../app", filepath.Join(b.home, "absent")} {
		if _, err := b.ask(protocol.RepositoryChange{Do: protocol.RepositoryLook, Path: path}); err == nil {
			t.Fatal("went to", path)
		}
	}
	// His home can be a repository. It is not to be thrown away.
	b.git(b.home, "init", "-q")
	if now := b.look(b.home); !slices.Contains(now.Inside, b.repo) {
		t.Fatalf("%+v", now)
	}
	if _, err := b.remove(b.home); err == nil || !isDir(b.repo) {
		t.Fatal("home is gone", err)
	}
	// A device that is held to one directory.
	held := filepath.Join(b.home, "held")
	b.d.grant = &protocol.WorkspaceGrant{Work: held}
	if _, err := b.ask(protocol.RepositoryChange{Do: protocol.RepositoryLook, Path: b.repo}); err == nil {
		t.Fatal("went past the grant")
	}
	b.d.grant = nil
	roots, _ := json.Marshal([]string{b.repo})
	writeBytes(t, filepath.Join(b.home, ".alex", "project-roots.json"), roots)
	b.git(b.repo, "worktree", "remove", "--force", own)
	if _, err := b.remove(b.repo); err == nil || !isDir(b.repo) {
		t.Fatal("the directory he gave the device is gone", err)
	}
}
