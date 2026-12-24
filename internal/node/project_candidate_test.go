package node

import (
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
)

// everyFile is all there is in a checkout, byte for byte.
func everyFile(t *testing.T, repo string) map[string]string {
	t.Helper()
	all := map[string]string{}
	if err := filepath.WalkDir(repo, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.Name() == ".git" {
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		text := info.Mode().String() + " " + info.ModTime().String()
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			to, _ := os.Readlink(path)
			text += to
		case !d.IsDir():
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			text += string(raw)
		}
		all[strings.TrimPrefix(path, repo)] = text
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return all
}

// The owner is in the middle of something in the same checkout. Alex commits what
// it changed, and nothing of his is any different afterwards: no file, no
// permission, nothing that he has staged, and only half of what he has.
func TestACommitLeavesEverythingElseAsItIs(t *testing.T) {
	d, repo := testCheckRepo(t)
	d.grant.AcceptanceTests = ""
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", repo, "--no-optional-locks", "-c", "user.name=t", "-c", "user.email=t@t", "-c", "core.quotepath=off", "-c", "protocol.file.allow=always"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
		return strings.TrimRight(string(out), "\n")
	}
	at := func(name string) string { return filepath.Join(repo, name) }
	do := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	sub, subGit := repository(t)
	do(os.Mkdir(at("目录"), 0o700))
	do(os.Mkdir(at("box"), 0o700))
	for _, name := range []string{"box/own.txt", "half.txt", "gone.txt", "gone staged.txt", "old.txt", "run.sh", "目录/稿子.txt", "own.go", "own gone.go", "own.sh", "both.txt"} {
		text := "one\ntwo\nthree\n"
		if strings.HasSuffix(name, ".go") {
			text = "package check\n"
		}
		put(t, repo, name, text)
	}
	do(os.Symlink("half.txt", at("link")))
	git("submodule", "--quiet", "add", sub, "sub")
	git("add", "-A")
	git("commit", "-qm", "more")

	// What the owner is doing.
	put(t, repo, "half.txt", "ONE\ntwo\nthree\n")
	git("add", "half.txt")
	put(t, repo, "half.txt", "ONE\ntwo\nTHREE\n")
	do(os.Remove(at("gone.txt")))
	git("rm", "-q", "gone staged.txt")
	git("mv", "old.txt", "new name.txt")
	do(os.Chmod(at("run.sh"), 0o755))
	put(t, repo, "目录/稿子.txt", "写到一半\n")
	put(t, repo, "目录/没跟踪.txt", "\x00\x01二进制\n")
	put(t, repo, "later.txt", "later\n")
	git("add", "-N", "later.txt")
	do(os.Remove(at("link")))
	do(os.Symlink("run.sh", at("link")))
	put(t, sub, "mine.txt", "two\n")
	subGit("commit", "-qam", "newer")
	git("-C", at("sub"), "pull", "-q", "origin", "HEAD")
	put(t, repo, "sub/账单.md", "没提交\n")

	// What the goal changed.
	own := []string{"both.txt", "box", "box/own.txt", "own gone.go", "own new.go", "own.go", "own.sh"}
	put(t, repo, "own.go", "package check\n\n// changed\n")
	put(t, repo, "own new.go", "package check\n")
	do(os.Remove(at("own gone.go")))
	do(os.Chmod(at("own.sh"), 0o755))
	do(os.RemoveAll(at("box")))
	put(t, repo, "box", "a file now\n")
	put(t, repo, "both.txt", "1\n")
	git("add", "both.txt") // he has staged all of it himself

	of := func(text string) []string {
		return slices.DeleteFunc(strings.Split(text, "\n"), func(line string) bool {
			return slices.ContainsFunc(own, func(name string) bool { return strings.HasSuffix(strings.Trim(line, `"`), name) })
		})
	}
	state := func() map[string][]string {
		return map[string][]string{
			"index":  of(git("ls-files", "--stage", "-v")),
			"staged": of(git("diff", "--cached", "--raw", "--no-renames", "--no-abbrev")),
			"status": of(git("status", "--porcelain=v1", "--untracked-files=all")),
			"text":   strings.Split(git("diff", "--", "half.txt", "run.sh", "sub", "later.txt")+git("diff", "--cached", "--", "half.txt"), "\n"),
		}
	}
	base, files, was := git("rev-parse", "HEAD"), everyFile(t, repo), state()
	if len(was["status"]) != 10 {
		t.Fatalf("the owner has less under way than was meant: %q", was["status"])
	}

	q := changeNow(t, d, repo, "own gone.go", "box/own.txt")
	q.Paths = own
	if r := jobEnds(t, d, q); r.Status != "passed" {
		t.Fatalf("%+v", r)
	}
	q.Step = "integrate"
	r := jobEnds(t, d, q)
	if r.Status != "passed" || git("rev-parse", "HEAD") != r.Commit || git("rev-parse", "HEAD^") != base || !strings.Contains(r.Summary, "另外 11 个没提交的文件没有动") {
		t.Fatalf("%+v", r)
	}
	if got := strings.Split(git("diff", "--name-only", "--no-renames", base, "HEAD"), "\n"); !slices.Equal(got, own) {
		t.Errorf("committed %q", got)
	}
	if now := everyFile(t, repo); !maps.Equal(now, files) {
		t.Error("a file is not as it was")
	}
	for name, want := range was {
		if got := state()[name]; !slices.Equal(got, want) {
			t.Errorf("%s:\n%s\nwas\n%s", name, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	}
	if left := git(append([]string{"diff", "HEAD", "--name-only", "--"}, own...)...) + git(append([]string{"diff", "--cached", "--name-only", "--"}, own...)...); left != "" {
		t.Errorf("not all of the change is committed: %s", left)
	}
}

// What was changed may use a file that somebody else has not committed. No repair
// helps with that, so the file is named. A credential is neither tried nor named.
func TestACheckThatNeedsAnotherFileNamesIt(t *testing.T) {
	d, repo := testCheckRepo(t)
	d.grant.AcceptanceTests = ""
	put(t, repo, "use.go", "package check\n\nvar used = helper()\n")
	put(t, repo, "helper.go", "package check\n\nfunc helper() int { return 1 }\n")
	put(t, repo, ".env", "TOKEN=x\n")
	q := changeNow(t, d, repo)
	q.Paths = []string{"use.go"}
	r := jobEnds(t, d, q)
	if r.Status != "review" || !slices.Equal(r.Ask, []string{"helper.go"}) {
		t.Fatalf("%+v", r)
	}
	q.ID, q.Agreed = domain.NewID("job"), r.Ask
	if r = jobEnds(t, d, q); r.Status != "passed" {
		t.Fatalf("%+v", r)
	}
	q.Step = "integrate"
	if r = jobEnds(t, d, q); r.Status != "passed" {
		t.Fatalf("%+v", r)
	}
	if f, err := statusOf(t.Context(), repo); err != nil || !slices.Equal(f.Left, []string{".env"}) {
		t.Fatalf("%+v %v", f, err)
	}

	// Broken by itself: that is for the model to repair.
	put(t, repo, "use.go", "package check\n\nvar used = nothing()\n")
	put(t, repo, "notes.txt", "by the owner\n")
	q = changeNow(t, d, repo)
	q.Paths = []string{"use.go"}
	if r = jobEnds(t, d, q); r.Status != "failed" || !strings.Contains(r.Summary, "nothing") {
		t.Fatalf("%+v", r)
	}
}

// The index cannot take the change in, for another program is writing to it or
// for what the owner has staged. Nothing has been committed then, nor staged.
func TestACommitWaitsForTheIndex(t *testing.T) {
	d, repo := testCheckRepo(t)
	d.grant.AcceptanceTests = ""
	put(t, repo, "more.go", "package check\n")
	q := changeNow(t, d, repo)
	if r := jobEnds(t, d, q); r.Status != "passed" {
		t.Fatalf("%+v", r)
	}
	put(t, repo, ".git/index.lock", "")
	refused := func() {
		t.Helper()
		if r := jobEnds(t, d, q); r.Status != "review" || !strings.Contains(r.Summary, "还没有提交") {
			t.Fatalf("%+v", r)
		}
		if head, err := rev(t.Context(), repo, "HEAD"); err != nil || head != q.Change.Base {
			t.Fatalf("%s %v", head, err)
		}
	}
	q.Step = "integrate"
	refused()
	if err := os.Remove(filepath.Join(repo, ".git/index.lock")); err != nil {
		t.Fatal(err)
	}

	// He staged a file in a directory that the goal has made a file of.
	if err := os.RemoveAll(filepath.Join(repo, "more.go")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(repo, "more"), 0o700); err != nil {
		t.Fatal(err)
	}
	put(t, repo, "more/his.txt", "his\n")
	if _, err := gitRun(t.Context(), repo, "add", "more/his.txt"); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(repo, "more")); err != nil {
		t.Fatal(err)
	}
	put(t, repo, "more", "a file\n")
	was, err := gitRun(t.Context(), repo, "ls-files", "--stage")
	if err != nil {
		t.Fatal(err)
	}
	q = changeNow(t, d, repo)
	q.Paths = []string{"more"}
	if r := jobEnds(t, d, q); r.Status != "passed" {
		t.Fatalf("%+v", r)
	}
	q.Step = "integrate"
	refused()
	if now, err := gitRun(t.Context(), repo, "ls-files", "--stage"); err != nil || now != was {
		t.Fatalf("%s\nwas\n%s %v", now, was, err)
	}
}

// Something else holds the branch at the very moment the commit is to become its
// tip. The index is byte for byte what it was, so the owner's next commit has
// only what he has staged himself.
func TestACommitThatCannotMoveTheBranchLeavesTheIndex(t *testing.T) {
	d, repo := testCheckRepo(t)
	d.grant.AcceptanceTests = ""
	git := func(args ...string) string {
		t.Helper()
		out, err := gitRun(t.Context(), repo, append([]string{"-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(out)
	}
	put(t, repo, "notes.txt", "his\n")
	git("add", "notes.txt")
	put(t, repo, "later.txt", "his\n")
	git("add", "-N", "later.txt")
	put(t, repo, "more.go", "package check\n")
	git("add", "-N", "more.go")
	q := changeNow(t, d, repo)
	q.Paths = []string{"more.go"}
	if r := jobEnds(t, d, q); r.Status != "passed" {
		t.Fatalf("%+v", r)
	}
	index := func() string {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(repo, ".git/index"))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	was, held := index(), filepath.Join(repo, ".git/refs/heads/main.lock")
	put(t, repo, ".git/refs/heads/main.lock", "")
	q.Step = "integrate"
	if r := jobEnds(t, d, q); r.Status != "review" || !strings.Contains(r.Summary, "无法快进目标分支") {
		t.Fatalf("%+v", r)
	}
	if index() != was {
		t.Errorf("the index is another one now: %s", git("status", "--porcelain"))
	}
	if _, err := os.Stat(filepath.Join(repo, ".git/index.lock")); !os.IsNotExist(err) {
		t.Errorf("the index stays locked: %v", err)
	}
	if err := os.Remove(held); err != nil {
		t.Fatal(err)
	}
	q.ID, q.Step = domain.NewID("job"), "check"
	if r := jobEnds(t, d, q); r.Status != "passed" {
		t.Fatalf("%+v", r)
	}
	q.Step = "integrate"
	if r := jobEnds(t, d, q); r.Status != "passed" || git("show", "--name-only", "--format=", "HEAD") != "more.go" {
		t.Fatalf("%+v", r)
	}
	git("commit", "-qm", "his own")
	if got := git("show", "--name-only", "--format=", "HEAD"); got != "notes.txt" {
		t.Errorf("he committed %q", got)
	}
}
