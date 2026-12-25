//go:build nativeworkspace

package adapter

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/testprog"
)

// No provider or credentials, only the native CLI, temporary roots and TCP loopback.
// Run separately because macOS sandbox profiles cannot be nested.
func TestNativeCodexWorkspace(t *testing.T) {
	short, err := os.MkdirTemp("", "ct-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(short) })
	root, err := filepath.EvalSymlinks(short)
	if err != nil {
		t.Fatal(err)
	}
	dir := func(s string) string {
		p := filepath.Join(root, s)
		if e := os.Mkdir(p, 0700); e != nil {
			t.Fatal(e)
		}
		return p
	}
	g := &protocol.WorkspaceGrant{Work: dir("work"), Scratch: dir("scratch"), Loopback: true}
	home := dir("cli")
	if err = os.WriteFile(filepath.Join(root, "blocked"), []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	if err = testprog.WriteFile(filepath.Join(g.Work, "probe"), b, 0700); err != nil {
		t.Fatal(err)
	}
	req := protocol.AdapterStartRequest{Grant: g, CWD: g.Work, CleanEnv: []string{"HOME=" + home, "CODEX_HOME=" + home, "PATH=" + os.Getenv("PATH")}}
	args := append([]string{"sandbox", "-P", codexWorkspace, "-C", g.Work}, codexGrantArgs(req)...)
	cmd := exec.CommandContext(t.Context(), "codex", append(args, "--", "/bin/sh", "-c", `set -e; echo ok >inside; echo ok >"$TMPDIR/result"; if cat ../blocked || touch ../outside; then exit 4; fi; ./probe -test.run=^TestWorkspaceLoopback$`)...)
	cmd.Env = append(req.CleanEnv, "TMPDIR="+g.Scratch)
	cmd.Dir = g.Work
	cmd.Stdin = strings.NewReader("")
	if data, e := cmd.CombinedOutput(); e != nil {
		t.Fatalf("native workspace %v: %s", e, data)
	}
	for _, p := range []string{filepath.Join(g.Work, "inside"), filepath.Join(g.Scratch, "result")} {
		if _, e := os.Stat(p); e != nil {
			t.Fatal(e)
		}
	}
}

// In a copy, what Codex may do is settled by several rules that lie in one another: his
// checkout is in the open directory, and the index of the copy is in his checkout.
func TestNativeCodexInACopy(t *testing.T) {
	short, err := os.MkdirTemp("", "ct-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(short) })
	root, err := filepath.EvalSymlinks(short)
	if err != nil {
		t.Fatal(err)
	}
	repo, own, theirs := filepath.Join(root, "work", "repo"), filepath.Join(root, "node", "worktrees", "ses"), filepath.Join(root, "node", "theirs", "ses")
	g := &protocol.WorkspaceGrant{Work: filepath.Join(root, "work"), Scratch: filepath.Join(root, "scratch"), ReadOnly: []string{"/Library/Developer/CommandLineTools", "/opt/homebrew"}}
	home := filepath.Join(root, "cli")
	for _, dir := range []string{repo, theirs, g.Scratch, home} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	env := []string{"HOME=" + home, "CODEX_HOME=" + home, "PATH=/Library/Developer/CommandLineTools/usr/bin:" + os.Getenv("PATH"), "TMPDIR=" + g.Scratch,
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t"}
	run := func(dir, name string, args ...string) (string, error) {
		cmd := exec.CommandContext(t.Context(), name, args...)
		cmd.Dir, cmd.Env, cmd.Stdin = dir, env, strings.NewReader("")
		said, err := cmd.CombinedOutput()
		return string(said), err
	}
	if said, err := run(repo, "/bin/sh", "-c", "git init -q && echo one > a.txt && git add . && git commit -qm one && git worktree add -q --detach "+own); err != nil {
		t.Fatal(said, err)
	}
	itsGit := filepath.Join(repo, ".git", "worktrees", "ses")
	req := protocol.AdapterStartRequest{Grant: g, CWD: own, ScopeRoots: []string{own, theirs}, Copy: &protocol.OwnCopy{Dir: own, Of: repo, Index: filepath.Join(itsGit, "index")}}
	for _, c := range []struct {
		does string
		may  bool
	}{
		{"echo x > " + repo + "/new.txt", false},
		{"echo x >> " + repo + "/a.txt", false},
		{"rm " + repo + "/a.txt", false},
		{"echo x > " + repo + "/.git/hooks/pre-commit", false},
		{"echo x > " + repo + "/.git/index.lock", false},
		{"echo x > " + itsGit + "/commondir", false}, // it leads to the configuration, which can name programs
		{"echo x > " + itsGit + "/config.worktree", false},
		{"grep -q one " + repo + "/a.txt", true},
		{"echo x > new.txt", true},
		{"echo a.txt > " + theirs + "/merged", true},
		{"git status --short && git diff && git log --oneline", true},
		{"echo two > a.txt && git checkout -- a.txt && grep -q one a.txt", true},
		{"echo two > a.txt && git restore a.txt && grep -q one a.txt", true},
		{"rm a.txt && git checkout HEAD -- a.txt && grep -q one a.txt", true},
		// They need the objects, and those are the owner's as well.
		{"echo two > a.txt && git add a.txt", false},
		{"echo two > a.txt && git stash", false},
	} {
		args := append([]string{"sandbox", "-P", codexWorkspace, "-C", own}, codexGrantArgs(req)...)
		said, err := run(own, "codex", append(args, "--", "/bin/sh", "-c", c.does)...)
		does := strings.ReplaceAll(c.does, root, "~")
		if refused := strings.Contains(said, "Operation not permitted"); c.may && err != nil || !c.may && (err == nil || !refused) {
			t.Errorf("may do %q: %v, but %v %s", does, c.may, err, said)
		}
		t.Logf("%-70s %v %s", does, err, strings.ReplaceAll(strings.TrimSpace(said), root, "~"))
	}
	if said, err := run(repo, "git", "status", "--porcelain"); err != nil || said != "" {
		t.Errorf("the owner's checkout has changed: %v %s", err, said)
	}
}

func TestWorkspaceLoopback(t *testing.T) {
	sock := filepath.Join(os.TempDir(), fmt.Sprintf("alex-%d.sock", os.Getpid()))
	u, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	test, err := net.DialTimeout("unix", sock, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_ = test.Close()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	c, err := net.DialTimeout("tcp4", l.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_ = c.Close()
}
