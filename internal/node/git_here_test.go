package node

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/testprog"
)

func repoAt(t *testing.T, dir string, dirty ...string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "first"}} {
		if out, err := exec.CommandContext(t.Context(), "git", SafeGitArgs(append([]string{"-C", dir}, args...)...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	for _, name := range dirty {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// An executor that begins outside of any repository is told of those below and of
// the one it has just changed a file in, and again only when something is new.
func TestTurnIsToldWhichRepositoryItsFilesAreIn(t *testing.T) {
	// Not in a repository itself, wherever the tests are run.
	t.Setenv("GIT_CEILING_DIRECTORIES", os.TempDir())
	base, d := t.TempDir(), &Daemon{}
	cwd := filepath.Join(base, "work")
	repoAt(t, filepath.Join(cwd, "todo-cli"), "说明.md", "main.js")
	repoAt(t, filepath.Join(cwd, "tools", "notes"))
	repoAt(t, filepath.Join(cwd, "node_modules", "left-pad"))
	repoAt(t, filepath.Join(cwd, ".cache", "copy"))
	other := repoAt(t, filepath.Join(base, "elsewhere"), "a.go")
	first, on := protocol.DispatchCommandParams{SessionID: "ses"}, protocol.DispatchCommandParams{SessionID: "ses", ResumeRef: "native"}

	want := "[Git] 当前目录本身不在 Git 仓库里。这些是 Git 仓库：todo-cli；" + filepath.Join("tools", "notes") + "。说到提交"
	got := d.gitHere(t.Context(), first, cwd)
	if !strings.HasPrefix(got, want) {
		t.Fatalf("told\n%s\nwant\n%s", got, want)
	}
	if again := d.gitHere(t.Context(), on, cwd); again != "" {
		t.Fatalf("told again: %s", again)
	}
	if fresh := d.gitHere(t.Context(), first, cwd); fresh != got {
		t.Fatalf("one that begins anew is told %q", fresh)
	}

	file := func(kind, name, target, status string) {
		d.git.edits(protocol.AdapterEvent{SessionID: "ses", Kind: kind, ToolCallID: "1", ToolKind: "file", ToolName: name, ToolTarget: target, ToolStatus: status})
	}
	file("tool_started", "Read", filepath.Join(other, "a.go"), "running")
	file("tool_completed", "Read", "", "ok")
	file("tool_started", "Edit", filepath.Join(other, "a.go"), "running")
	file("tool_completed", "Edit", "", "error")
	if got = d.gitHere(t.Context(), on, cwd); got != "" {
		t.Fatalf("it has changed nothing, and is told %s", got)
	}
	file("tool_started", "Edit", filepath.Join(other, "a.go"), "running") // Claude names the file only here
	file("tool_completed", "Edit", "", "ok")
	if got = d.gitHere(t.Context(), on, cwd); !strings.Contains(got, "这些是 Git 仓库："+other+"（你在这条对话里改过它里面的文件）（分支 main，没提交的改动：a.go）；todo-cli；") {
		t.Fatalf("told %s", got)
	}

	if got = d.gitHere(t.Context(), protocol.DispatchCommandParams{SessionID: "in"}, filepath.Join(cwd, "todo-cli")); got != "" {
		t.Fatalf("it begins in the repository, and is told %s", got)
	}
	if got = d.gitHere(t.Context(), protocol.DispatchCommandParams{SessionID: "empty"}, t.TempDir()); got != "" {
		t.Fatalf("there is none, and it is told %s", got)
	}
}

// With many repositories below, only the one it has changed something in is looked
// at, and that does not hold a turn up for long.
func TestOnlyTheRepositoryItChangedIsLookedAt(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	cwd, bin, d := t.TempDir(), t.TempDir(), &Daemon{}
	for _, name := range []string{"a", "b", "c", "d", "e"} {
		repoAt(t, filepath.Join(cwd, name), "new.go")
	}
	d.git.edits(protocol.AdapterEvent{SessionID: "ses", Kind: "tool_completed", ToolCallID: "1", ToolKind: "file", ToolName: "Edit", ToolTarget: filepath.Join(cwd, "c", "new.go"), ToolStatus: "ok"})
	stands := func(ctx context.Context, does string) (string, int) {
		t.Helper()
		log := filepath.Join(bin, "log")
		_ = os.Remove(log)
		if err := testprog.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\ncase \"$*\" in *status*) echo looked >> "+log+"; "+does+";; esac\nexec "+git+" \"$@\"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		got := d.gitHere(ctx, protocol.DispatchCommandParams{SessionID: "ses"}, cwd)
		looked, _ := os.ReadFile(log)
		return got, strings.Count(string(looked), "looked")
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if got, n := stands(t.Context(), ":"); n != 1 || !strings.Contains(got, "c（你在这条对话里改过它里面的文件）（分支 main，没提交的改动：new.go）；a；b；d；e。") {
		t.Fatalf("looked at %d, and it is told %s", n, got)
	}
	soon, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	began := time.Now()
	if got, _ := stands(soon, "exec sleep 30"); !strings.Contains(got, "c（你在这条对话里改过它里面的文件）；a；b；d；e。") {
		t.Fatalf("told %s", got)
	}
	if took := time.Since(began); took > 20*time.Second {
		t.Fatalf("the turn began %s later", took)
	}
}

// A home folder is not gone through.
func TestHomeIsNotSearchedForRepositories(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	repoAt(t, filepath.Join(home, "code"))
	if got := reposBelow(t.Context(), home); len(got) != 0 {
		t.Fatal(got)
	}
	if got := reposBelow(t.Context(), filepath.Dir(home)); len(got) != 0 {
		t.Fatal(got)
	}
}
