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
	if err = os.WriteFile(filepath.Join(g.Work, "probe"), b, 0700); err != nil {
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
	// Asking first, it can read there and not write, on its own.
	req.AskFirst = true
	args = append([]string{"sandbox", "-P", codexWorkspace, "-C", g.Work}, codexGrantArgs(req)...)
	cmd = exec.CommandContext(t.Context(), "codex", append(args, "--", "/bin/sh", "-c", `cat inside; if echo no >first; then exit 4; fi; if echo no >"$TMPDIR/first"; then exit 5; fi; echo read only`)...)
	cmd.Env = append(req.CleanEnv, "TMPDIR="+g.Scratch)
	cmd.Dir = g.Work
	cmd.Stdin = strings.NewReader("")
	if data, e := cmd.CombinedOutput(); e != nil || !strings.HasPrefix(string(data), "ok") || !strings.HasSuffix(strings.TrimSpace(string(data)), "read only") {
		t.Fatalf("asking first, native workspace %v: %s", e, data)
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
