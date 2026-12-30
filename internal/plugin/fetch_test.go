package plugin

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func link(t *testing.T, dir, name, target string) {
	t.Helper()
	if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
		t.Fatal(err)
	}
}

func git(t *testing.T, repo string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = repo
	b, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, b)
	}
	return strings.TrimSpace(string(b))
}

func repository(t *testing.T) (string, GitSource) {
	t.Helper()
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "gitconfig"))
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	t.Setenv("HOME", t.TempDir())
	dir := filepath.Join(t.TempDir(), "local repo")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "init", "--quiet", "--initial-branch=main", "--template=")
	git(t, dir, "config", "user.name", "Test")
	git(t, dir, "config", "user.email", "test@example.invalid")
	return dir, GitSource{URL: (&url.URL{Scheme: "file", Path: dir}).String()}
}

func commit(t *testing.T, repo string) string {
	t.Helper()
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "--quiet", "-m", "fixture")
	return git(t, repo, "rev-parse", "HEAD")
}

func TestFetch(t *testing.T) {
	repo, src := repository(t)
	cache := t.TempDir()
	write(t, repo, "outside", "not selected")
	write(t, repo, "pkg/plugin.json", "{\"name\":\"demo\"}")
	write(t, repo, "pkg/.gitattributes", "*.json filter=trap export-ignore\n")
	link(t, repo, "pkg/alias", "plugin.json")
	first := commit(t, repo)
	git(t, repo, "tag", "v1")
	write(t, repo, "pkg/new", "second")
	second := commit(t, repo)
	// A checkout would run the configured smudge filter and hook.
	traps := t.TempDir()
	marker := filepath.Join(traps, "ran")
	script := "touch '" + marker + "'"
	for _, hook := range []string{"post-checkout", "reference-transaction", "fsmonitor"} {
		write(t, traps, hook, "#!/bin/sh\n"+script+"\n")
		if err := os.Chmod(filepath.Join(traps, hook), 0700); err != nil {
			t.Fatal(err)
		}
	}
	git(t, repo, "config", "--global", "core.hooksPath", traps)
	git(t, repo, "config", "--global", "core.fsmonitor", filepath.Join(traps, "fsmonitor"))
	git(t, repo, "config", "--global", "filter.trap.smudge", script+"; cat")
	src.Subdir = "./pkg/"
	head, err := Fetch(t.Context(), src, cache)
	if err != nil || head.SHA != second {
		t.Fatalf("head %+v %v", head, err)
	}
	if again, err := Fetch(t.Context(), src, cache); err != nil || again != head {
		t.Fatalf("repeat fetch %+v %v", again, err)
	}
	src.Ref = "v1"
	v1, err := Fetch(t.Context(), src, cache)
	if err != nil || v1.SHA != first || v1.Dir == head.Dir {
		t.Fatalf("tag %+v %v", v1, err)
	}
	src.Ref = "main"
	src.SHA = first
	pinned, err := Fetch(t.Context(), src, cache)
	if err != nil || pinned != v1 {
		t.Fatalf("pin %+v %v", pinned, err)
	}
	for _, name := range []string{".git", "outside", "new"} {
		if _, err := os.Lstat(filepath.Join(v1.Dir, name)); !os.IsNotExist(err) {
			t.Fatalf("unexpected file %s: %v", name, err)
		}
	}
	if b, err := os.ReadFile(filepath.Join(v1.Dir, "alias")); err != nil || string(b) != "{\"name\":\"demo\"}" {
		t.Fatalf("blob %s: %v", b, err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("Git executed a hook or filter")
	}
	src.SHA = strings.Repeat("a", 40)
	if _, err := Fetch(t.Context(), src, cache); err == nil || !strings.Contains(err.Error(), src.SHA) {
		t.Fatalf("missing pin: %v", err)
	}
	src.SHA = ""
	src.Subdir = "pkg/absent"
	if _, err := Fetch(t.Context(), src, cache); err == nil {
		t.Fatal("missing subdir accepted")
	}
	if entries, err := os.ReadDir(cache); err != nil || len(entries) != 2 {
		t.Fatalf("cache: %v %v", entries, err)
	}
}

func TestPinMustBeTheCommitItself(t *testing.T) {
	repo, src := repository(t)
	write(t, repo, "file", "content")
	id := commit(t, repo)
	git(t, repo, "tag", "-a", "annotated", "-m", "tag object")
	src.SHA = git(t, repo, "rev-parse", "annotated")
	if _, err := Fetch(t.Context(), src, t.TempDir()); err == nil || !strings.Contains(err.Error(), id) || !strings.Contains(err.Error(), src.SHA) {
		t.Fatalf("expected a pin mismatch for tag object, got %v", err)
	}
}

func TestNonInteractiveGit(t *testing.T) {
	_, src := repository(t)
	t.Setenv("GIT_TERMINAL_PROMPT", "1")
	t.Setenv("GIT_ASKPASS", "unexpected")
	t.Setenv("GIT_SSH_COMMAND", "ssh -o BatchMode=no")
	g := gitRepo{t.Context(), t.TempDir()}
	env := map[string]string{}
	for _, pair := range g.command("fetch", src.URL).Env {
		k, v, _ := strings.Cut(pair, "=")
		env[k] = v
	}
	if env["GIT_TERMINAL_PROMPT"] != "0" || env["GIT_ASKPASS"] != "false" || !strings.Contains(env["GIT_SSH_COMMAND"], "BatchMode=yes") ||
		env["GIT_CONFIG_GLOBAL"] != os.Getenv("GIT_CONFIG_GLOBAL") || env["GIT_ALLOW_PROTOCOL"] != "https:ssh:file" {
		t.Fatal("Git must keep user config while suppressing prompts and restricting transport")
	}
}

func TestSubmoduleIgnored(t *testing.T) {
	repo, src := repository(t)
	write(t, repo, "file", "ok")
	id := commit(t, repo)
	write(t, repo, ".gitmodules", "[submodule \"nested\"]\n path = nested\n url = "+src.URL+"\n")
	git(t, repo, "add", ".gitmodules")
	git(t, repo, "update-index", "--add", "--cacheinfo", "160000,"+id+",nested")
	git(t, repo, "commit", "-qm", "gitlink")
	s, err := Fetch(t.Context(), src, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s.Dir, "nested")); !os.IsNotExist(err) {
		t.Fatal("submodule materialized")
	}
}

func TestRejectSource(t *testing.T) {
	for _, address := range []string{"ext::helper", "file::foo", "git://host/repo", "http://host/repo", "--upload-pack=cmd", "-ssh://host", "ssh://-oProxyCommand/repo", "ssh://-o@host/repo", "file://remote/foo", "../repo", ""} {
		if err := (GitSource{URL: address}).validate(); err == nil {
			t.Errorf("accepted URL %q", address)
		}
	}
	for _, ref := range []string{"-p", "--upload-pack=cmd", "main:refs/heads/other", "+main", "main\nnext", "../x", "a*", "^x"} {
		if err := (GitSource{URL: "file:///repo", Ref: ref}).validate(); err == nil {
			t.Errorf("accepted ref %q", ref)
		}
	}
	for _, name := range []string{"../x", "a/../x", "./../x", "/abs", "C:/abs", "a\\b", ".git/config"} {
		if err := (GitSource{URL: "file:///repo", Subdir: name}).validate(); err == nil {
			t.Errorf("accepted path %q", name)
		}
	}
	if err := (GitSource{URL: "file:///repo", SHA: "123abc"}).validate(); err == nil {
		t.Error("accepted short SHA")
	}
	for _, address := range []string{"https://example.invalid/a", "ssh://git@example.invalid:22/a", "git@example.invalid:team/repo.git"} {
		if err := (GitSource{URL: address}).validate(); err != nil {
			t.Errorf("%s: %v", address, err)
		}
	}
}

func TestRejectLinks(t *testing.T) {
	for _, target := range []string{"../outside", "/absolute", "cycle"} {
		repo, src := repository(t)
		write(t, repo, "outside", "other plugin")
		write(t, repo, "pkg/file", "x")
		link(t, repo, "pkg/cycle", target)
		commit(t, repo)
		src.Subdir = "pkg"
		cache := t.TempDir()
		if _, err := Fetch(t.Context(), src, cache); err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("link to %q: %v", target, err)
		}
		if files, _ := os.ReadDir(cache); len(files) != 0 {
			t.Fatalf("partial cache: %v", files)
		}
	}
}

func TestFetchLimits(t *testing.T) {
	repo, src := repository(t)
	// Reuse a blob through the index, without making thousands of files.
	write(t, repo, "small", "x")
	write(t, repo, "large", strings.Repeat("x", 1<<20))
	git(t, repo, "add", "small", "large")
	var index strings.Builder
	for _, f := range []struct {
		file string
		n    int
	}{{"small", MaxFiles + 1}, {"large", MaxBytes/(1<<20) + 1}} {
		id := git(t, repo, "rev-parse", ":"+f.file)
		for i := range f.n {
			fmt.Fprintf(&index, "100644 %s\t%s-tree/%d\n", id, f.file, i)
		}
	}
	cmd := exec.Command("git", "update-index", "--index-info")
	cmd.Dir = repo
	cmd.Stdin = strings.NewReader(index.String())
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "commit", "-qm", "limits")
	for dir, want := range map[string]string{"small-tree": "file count", "large-tree": "size exceeds"} {
		src.Subdir = dir
		if _, err := Fetch(t.Context(), src, t.TempDir()); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: %v", dir, err)
		}
	}
}

func TestCancellation(t *testing.T) {
	_, src := repository(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Fetch(ctx, src, t.TempDir()); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	bin := t.TempDir()
	write(t, bin, "git", "#!/bin/sh\nsleep 30\n")
	if err := os.Chmod(filepath.Join(bin, "git"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	ctx, stop := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer stop()
	start := time.Now()
	if _, err := Fetch(ctx, src, t.TempDir()); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 3*time.Second {
		t.Fatalf("deadline: %v", err)
	}
}
