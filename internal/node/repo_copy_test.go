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
	got, err := copyRepo(t.Context(), repo, "HEAD", dest)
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
	if _, err := copyRepo(t.Context(), tree, "HEAD", second); err != nil {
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
		if _, err := copyRepo(t.Context(), t.TempDir(), rev, dest); err == nil {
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
		if _, err := copyRepo(t.Context(), repo, rev, dest); err == nil {
			t.Errorf("%s was taken for a commit", rev)
		}
	}
	if left, _ := os.ReadDir(room); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
	if got, err := copyRepo(t.Context(), repo, "HEAD", dest); err != nil || got.Files != 0 {
		t.Errorf("an empty commit: %+v %v", got, err)
	}
	// What is there already stays as it is.
	if _, err := copyRepo(t.Context(), repo, "HEAD", dest); err == nil {
		t.Error("wrote over another copy")
	}
	if _, err := os.Stat(dest); err != nil {
		t.Error("took another copy away")
	}
}

// ALEX_COPY_REPO=/path/to/checkout tells how long a real one takes.
func TestRepoCopyTime(t *testing.T) {
	repo := os.Getenv("ALEX_COPY_REPO")
	if repo == "" {
		t.Skip("needs a repository")
	}
	for range 3 {
		dest := filepath.Join(t.TempDir(), "copy")
		from := time.Now()
		got, err := copyRepo(t.Context(), repo, "HEAD", dest)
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
