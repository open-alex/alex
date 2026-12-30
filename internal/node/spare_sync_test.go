package node

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/testprog"
)

const privateSpare = `{"full_name":"sample/todo","private":true,"visibility":"private","default_branch":"main","permissions":{"push":true}}`

// Redirect only transport commands to a temporary bare repository. Even a
// malformed URL cannot leave the test: the real git is restricted to file.
func sharedSpare(t *testing.T) (*Daemon, *Daemon, protocol.SpareRepoRequest, string, string, func(string, ...string) string) {
	t.Helper()
	a, b, repo, git := spareDevices(t)
	remote := filepath.Join(t.TempDir(), "shared.git")
	git(repo, "clone", "--bare", "--no-local", repo, remote)
	binary, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	tools := fakeGH(t)
	put(t, tools, "answer", privateSpare)
	t.Setenv("REAL_GIT", binary)
	t.Setenv("SHARED", remote)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	script := `#!/bin/sh
export GIT_ALLOW_PROTOCOL=file
case " $* " in
  *" push "*) echo push >> "$SHARED/calls"; [ ! -f "$SHARED/reject" ] || exit 1 ;;
  *" ls-remote --exit-code "*) if [ -f "$SHARED/wrong" ]; then printf '%040d\trefs/heads/alex/k1\n' 1; exit; fi ;;
  *" remote get-url "*) exec "$REAL_GIT" "$@" ;;
esac
exec "$REAL_GIT" -c "url.file://$SHARED.insteadOf=https://github.com/sample/todo.git" "$@"
`
	if err := testprog.WriteFile(filepath.Join(tools, "git"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	q := protocol.SpareRepoRequest{Step: protocol.SpareUpdate, Remote: "github.com/sample/todo", Name: "todo", Key: "k1"}
	q.ID = (protocol.RepositoryIdentity{Remote: q.Remote}).ID("")
	st := a.spareStep(t, q)
	q.Branch, q.Step = st.Branch, protocol.SpareOpen
	w := a.spareStep(t, q)
	q.Dir, q.Base, q.Branch, q.Step = w.Dir, w.Head, w.Branch, protocol.SpareSync
	git(w.Dir, "commit", "--allow-empty", "-qm", "work")
	return a, b, q, remote, tools, git
}

func TestSpareSharedHandoff(t *testing.T) {
	a, b, q, remote, _, git := sharedSpare(t)
	first := a.spareStep(t, q)
	if first.Verified == "" || first.Verified != first.Head || first.Head == q.Base || git(remote, "rev-parse", q.Branch) != first.Head {
		t.Fatalf("%+v", first)
	}
	q.Have = first.Verified
	git(q.Dir, "commit", "--allow-empty", "-qm", "more")
	second := a.spareStep(t, q)
	if second.Verified == "" || second.Verified == q.Have || git(remote, "rev-parse", "main") != q.Base {
		t.Fatalf("%+v", second)
	}
	if err := os.Rename(a.cfg.NodeDir, a.cfg.NodeDir+".offline"); err != nil {
		t.Fatal(err)
	}
	q.Dir, q.Step = "", protocol.SpareResume
	q.Have = second.Verified
	work := b.spareStep(t, q)
	stale := q
	stale.Have = first.Verified
	if _, err := b.spareRepo(t.Context(), stale); err == nil {
		t.Fatal("accepted stale handoff")
	}
	if git(work.Dir, "rev-parse", "HEAD") != q.Have || git(work.Dir, "branch", "--show-current") != q.Branch {
		t.Fatalf("%+v", work)
	}
	git(work.Dir, "commit", "--allow-empty", "-qm", "on B")
	if git(work.Dir, "rev-parse", "HEAD^") != q.Have {
		t.Fatal("wrong parent")
	}
	if _, err := b.spareRepo(t.Context(), q); err == nil {
		t.Fatal("ignored local HEAD mismatch")
	}
	git(remote, "update-ref", "-d", "refs/heads/"+q.Branch)
	if _, err := b.spareRepo(t.Context(), q); err == nil || !strings.Contains(err.Error(), "取得任务分支") {
		t.Fatalf("used cache after deletion: %v", err)
	}
}

func TestSparePushGuards(t *testing.T) {
	a, _, q, remote, tools, git := sharedSpare(t)
	for name, reply := range map[string]string{
		"public":    strings.ReplaceAll(privateSpare, `"private":true,"visibility":"private"`, `"private":false,"visibility":"public"`),
		"unknown":   "{}",
		"read only": strings.Replace(privateSpare, "push\":true", "push\":false", 1),
		"default":   strings.Replace(privateSpare, "main", q.Branch, 1),
	} {
		put(t, tools, "answer", reply)
		if got := a.spareStep(t, q); got.Verified != "" || got.Problem == "" {
			t.Fatalf("%s: %+v", name, got)
		}
	}
	put(t, tools, "answer", privateSpare)
	bad := q
	bad.Branch = "main"
	if _, err := a.spareRepo(t.Context(), bad); err == nil {
		t.Fatal("accepted non-task ref")
	}
	git(q.Dir, "switch", "-qc", "other")
	if _, err := a.spareRepo(t.Context(), q); err == nil {
		t.Fatal("pushed from wrong branch")
	}
	git(q.Dir, "switch", "-q", q.Branch)
	if _, err := os.Stat(filepath.Join(remote, "calls")); !os.IsNotExist(err) {
		t.Fatal("attempted a forbidden push")
	}
	put(t, remote, "reject", "")
	if got := a.spareStep(t, q); got.Verified != "" || !strings.Contains(got.Problem, "推送失败") {
		t.Fatalf("%+v", got)
	}
	if err := os.Remove(filepath.Join(remote, "reject")); err != nil {
		t.Fatal(err)
	}
	put(t, remote, "wrong", "")
	if got := a.spareStep(t, q); got.Verified != "" || !strings.Contains(got.Problem, "回读") {
		t.Fatalf("%+v", got)
	}
	if err := os.Remove(filepath.Join(remote, "wrong")); err != nil {
		t.Fatal(err)
	}
	// The acknowledgment was lost. Recover it without a second write.
	q.Have = a.spareStep(t, q).Verified
	if q.Have == "" {
		t.Fatal("could not reconcile")
	}
	git(q.Dir, "switch", "--detach", q.Base)
	git(q.Dir, "commit", "--allow-empty", "-qm", "other author")
	other := git(q.Dir, "rev-parse", "HEAD")
	git(q.Dir, "switch", "-q", q.Branch)
	git(q.Dir, "commit", "--allow-empty", "-qm", "another")
	git(remote, "fetch", q.Dir, other)
	git(remote, "update-ref", "refs/heads/"+q.Branch, other)
	if got := a.spareStep(t, q); got.Verified != "" || got.Problem == "" || git(remote, "rev-parse", q.Branch) != other {
		t.Fatalf("overwrote another author: %+v", got)
	}
	calls, err := os.ReadFile(filepath.Join(remote, "calls"))
	if err != nil || string(calls) != "push\npush\n" {
		t.Fatalf("unexpected pushes: %q %v", calls, err)
	}
}
