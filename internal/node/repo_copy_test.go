package node

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/protocol"
)

func TestRepoCopy(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo, dest, trap := filepath.Join(root, "repo"), filepath.Join(root, "room", "copy"), filepath.Join(root, "ran")
	put := func(name, text string) {
		t.Helper()
		file := filepath.Join(repo, name)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", repo, "-c", "user.name=a", "-c", "user.email=a@example.com"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	put("main.go", "package main\n")
	put("deep/er/note.txt", "committed\n")
	put(".gitignore", "secret.env\n")
	put(".gitattributes", "*.go filter=trap\n")
	put("gone.txt", "MARK-HISTORY\n")
	put("../outside.txt", "MARK-OUTSIDE\n")
	for link, target := range map[string]string{"abs": filepath.Join(root, "outside.txt"), "up": "../outside.txt", "dir": "..", "inside": "main.go"} {
		if err := os.Symlink(target, filepath.Join(repo, link)); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "--quiet", "--initial-branch=main")
	git("add", "-A")
	git("commit", "--quiet", "-m", "one")
	git("rm", "--quiet", "gone.txt")
	git("commit", "--quiet", "-m", "two")
	git("remote", "add", "origin", "https://user:MARK-REMOTE@example.com/repo.git")
	git("checkout", "--quiet", "-b", "other")
	put("branch.txt", "MARK-BRANCH\n")
	git("add", "branch.txt")
	git("commit", "--quiet", "-m", "three")
	git("checkout", "--quiet", "main")
	// From here on git runs a program of the owner's on every file it writes out.
	git("config", "filter.trap.smudge", "touch "+trap+"; cat")
	put(".git/hooks/post-checkout", "#!/bin/sh\ntouch "+trap+"\n")
	put(".git/hooks/post-index-change", "#!/bin/sh\ntouch "+trap+"\n")
	for _, hook := range []string{"post-checkout", "post-index-change"} {
		if err := os.Chmod(filepath.Join(repo, ".git/hooks", hook), 0700); err != nil {
			t.Fatal(err)
		}
	}
	put("secret.env", "MARK-IGNORED\n")
	put("draft.txt", "MARK-UNTRACKED\n")
	put("main.go", "package main // MARK-UNCOMMITTED\n")
	put("staged.txt", "MARK-STAGED\n")
	git("add", "staged.txt")
	before := git("status", "--porcelain")

	if err := os.Mkdir(filepath.Dir(dest), 0700); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(trap) // the hooks also ran for the commands above
	got, err := copyRepo(t.Context(), repo, "HEAD", dest, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(trap); err == nil {
		t.Error("a program of the owner's ran")
	}
	var names []string
	var all strings.Builder
	err = filepath.WalkDir(dest, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if info, _ := e.Info(); info.Mode().Perm()&0222 != 0 {
			t.Errorf("%s can be written to", path)
		}
		if e.IsDir() {
			return nil
		}
		if !e.Type().IsRegular() {
			t.Errorf("%s is not a plain file", path)
		}
		b, err := os.ReadFile(path)
		all.Write(b)
		rel, _ := filepath.Rel(dest, path)
		names = append(names, rel)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{".gitattributes", ".gitignore", "abs", "deep/er/note.txt", "dir", "inside", "main.go", "up"}; !slices.Equal(names, want) {
		t.Errorf("the copy has %v", names)
	}
	if strings.Contains(all.String(), "MARK-") || got.Files != 8 || got.Commit != git("rev-parse", "HEAD") {
		t.Errorf("%+v with %s", got, all.String())
	}
	if after := git("status", "--porcelain"); after != before {
		t.Errorf("the repository changed from %q to %q", before, after)
	}
	if left, _ := filepath.Glob(filepath.Join(root, "room", ".copy-*")); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
	if ls := git("ls-files", "-s", "abs"); !strings.HasPrefix(ls, "120000") {
		t.Fatalf("the links were not committed as such: %s", ls)
	}

	// The copy of a worktree, whose .git is only a pointer.
	tree := filepath.Join(root, "tree")
	_ = os.Remove(trap)
	git("worktree", "add", "--quiet", tree, "other")
	if _, err := os.Stat(trap); err != nil {
		t.Fatal("the trap does not go off for git itself either")
	}
	second := filepath.Join(root, "room", "second")
	if _, err := copyRepo(t.Context(), tree, "HEAD", second, nil); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(second, "branch.txt")); err != nil || string(b) != "MARK-BRANCH\n" {
		t.Errorf("%q %v", b, err)
	}
	if _, err := os.Lstat(filepath.Join(second, ".git")); err == nil {
		t.Error("the copy points back at the repository")
	}
	for _, dir := range []string{dest, second, second} { // twice is fine
		if err := removeCopy(dir); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(dir); err == nil {
			t.Errorf("%s is still there", dir)
		}
	}
}

func TestRepoCopyThatFails(t *testing.T) {
	room := t.TempDir()
	dest := filepath.Join(room, "copy")
	for _, rev := range []string{"HEAD", "--output=x", "nothing"} {
		if _, err := copyRepo(t.Context(), t.TempDir(), rev, dest, nil); err == nil {
			t.Errorf("%s came from a directory without a repository", rev)
		}
	}
	repo := t.TempDir()
	for _, args := range [][]string{{"init", "--quiet"}, {"commit", "--quiet", "--allow-empty", "-m", "a"}} {
		if out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", repo, "-c", "user.name=a", "-c", "user.email=a@example.com"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	for _, rev := range []string{"--output=x", "nothing", "-h"} {
		if _, err := copyRepo(t.Context(), repo, rev, dest, nil); err == nil {
			t.Errorf("%s was taken for a commit", rev)
		}
	}
	if left, _ := os.ReadDir(room); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
	if got, err := copyRepo(t.Context(), repo, "HEAD", dest, nil); err != nil || got.Files != 0 {
		t.Errorf("an empty commit: %+v %v", got, err)
	}
	// What is there already stays as it is.
	if _, err := copyRepo(t.Context(), repo, "HEAD", dest, nil); err == nil {
		t.Error("wrote over another copy")
	}
	if _, err := os.Stat(dest); err != nil {
		t.Error("took another copy away")
	}
}

// Where a repository is does not say where its files are.
func TestRepoCopyStaysWithin(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	granted, node := filepath.Join(root, "可以看"), filepath.Join(root, "node")
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.CommandContext(t.Context(), "git", append([]string{"-c", "user.name=a", "-c", "user.email=a@example.com"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	write := func(name, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	app, private, whole := filepath.Join(granted, "app"), filepath.Join(root, "private"), filepath.Join(granted, "whole")
	for _, repo := range []string{app, private, whole} {
		write(filepath.Join(repo, "part/file.txt"), filepath.Base(repo))
		git("init", "--quiet", repo)
		git("-C", repo, "add", "-A")
		git("-C", repo, "commit", "--quiet", "-m", "one")
	}
	link := func(target, name string) string {
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, name); err != nil {
			t.Fatal(err)
		}
		return name
	}
	in := func(name string) string { return filepath.Join(granted, name) }
	git("clone", "--quiet", "--shared", app, in("lent"))
	git("clone", "--quiet", "--shared", private, in("borrows"))
	git("clone", "--quiet", "--shared", in("borrows"), in("borrows in turn"))
	git("-C", app, "worktree", "add", "--quiet", "--detach", in("tree"))
	git("-C", app, "worktree", "add", "--quiet", "--detach", filepath.Join(node, "worktrees/ses_1"))
	git("-C", private, "worktree", "add", "--quiet", "--detach", in("tree of another"))
	git("-C", private, "worktree", "add", "--quiet", "--detach", filepath.Join(node, "worktrees/ses_2"))
	git("-C", app, "worktree", "add", "--quiet", "--detach", filepath.Join(root, "tree outside"))
	write(in("leads away/.git"), "gitdir: "+filepath.Join(private, ".git")+"\n")
	link(filepath.Join(private, ".git"), in("linked away/.git"))
	git("init", "--quiet", in("other tree"))
	git("-C", in("other tree"), "config", "core.worktree", private)
	for repo, files := range map[string]string{in("other files"): private, filepath.Join(root, "outside"): app} {
		git("init", "--quiet", repo)
		if err := os.RemoveAll(filepath.Join(repo, ".git/objects")); err != nil {
			t.Fatal(err)
		}
		link(filepath.Join(files, ".git/objects"), filepath.Join(repo, ".git/objects"))
		write(filepath.Join(repo, ".git/HEAD"), revision(t, files)+"\n")
	}
	write(in("only files/.git"), "gitdir: "+filepath.Join(root, "outside/.git")+"\n")
	link(app, filepath.Join(root, "by another name"))

	for _, c := range []struct {
		repo         string
		here, hosted bool // on a device without a grant, and on one with
	}{
		{app, true, true},
		{filepath.Join(root, "by another name"), true, true},
		{in("lent"), true, true},
		{in("tree"), true, true},
		{filepath.Join(node, "worktrees/ses_1"), true, true}, // Alex made it
		{filepath.Join(root, "tree outside"), true, false},
		{private, true, false},
		{in("tree of another"), true, false},
		{filepath.Join(node, "worktrees/ses_2"), true, false},
		{in("borrows"), true, false},
		{in("borrows in turn"), true, false},
		{in("leads away"), true, false}, // there the owner can only have meant it
		{in("linked away"), true, false},
		{in("other files"), true, false},
		{in("only files"), true, false},
		{filepath.Join(app, "part"), false, false},
		{filepath.Join(app, ".git"), false, false},
		{in("other tree"), false, false},
		{granted, false, false},
	} {
		for _, hosted := range []bool{false, true} {
			d, want := &Daemon{cfg: DaemonConfig{NodeDir: node}}, c.here
			if hosted {
				d.grant, want = &protocol.WorkspaceGrant{Work: granted, Scratch: filepath.Join(root, "scratch")}, c.hosted
			}
			dest := filepath.Join(root, "copy")
			_, err := d.boundaryFor(protocol.DispatchCommandParams{Harness: "cc", ThreadID: "a"}, protocol.Asked{By: "outsider", Repos: []string{c.repo}}, false, nil)
			if err == nil {
				_, err = copyRepo(t.Context(), c.repo, "HEAD", dest, d.grantRoots())
			}
			if (err == nil) != want {
				t.Errorf("%s with a grant %t: %v", strings.TrimPrefix(c.repo, root), hosted, err)
			}
			if _, stat := os.Stat(dest); (stat == nil) != (err == nil) {
				t.Errorf("%s with a grant %t: %v, but %v", strings.TrimPrefix(c.repo, root), hosted, err, stat)
			}
			if err := removeCopy(dest); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func revision(t *testing.T, repo string) string {
	t.Helper()
	text, err := gitRun(t.Context(), repo, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(text)
}

// ALEX_COPY_REPO=/path/to/checkout tells how long a real one takes.
func TestLiveRepoCopyTime(t *testing.T) {
	repo := os.Getenv("ALEX_COPY_REPO")
	if repo == "" {
		t.Skip("needs a repository")
	}
	for range 3 {
		dest := filepath.Join(t.TempDir(), "copy")
		from := time.Now()
		got, err := copyRepo(t.Context(), repo, "HEAD", dest, nil)
		if err != nil {
			t.Fatal(err)
		}
		made := time.Since(from)
		out, _ := exec.CommandContext(t.Context(), "du", "-sk", dest).Output()
		from = time.Now()
		if err := removeCopy(dest); err != nil {
			t.Fatal(err)
		}
		t.Logf("%d files, %d MB, %s KB on disk, made in %s, gone in %s", got.Files, got.Bytes>>20, strings.Fields(string(out))[0], made.Round(time.Millisecond), time.Since(from).Round(time.Millisecond))
	}
}
