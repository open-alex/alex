package node

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/release"
)

func TestRegisteredConditionProbe(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string {
		b, e := exec.CommandContext(t.Context(), "git", SafeGitArgs(append([]string{"-C", root}, args...)...)...).CombinedOutput()
		if e != nil {
			t.Fatalf("%v %s", e, b)
		}
		return strings.TrimSpace(string(b))
	}
	git("init", "-q", "-b", "main")
	git("-c", "user.email=qa@local", "-c", "user.name=QA", "commit", "--allow-empty", "-qm", "base")
	git("branch", "ready")
	git("-c", "user.email=qa@local", "-c", "user.name=QA", "commit", "--allow-empty", "-qm", "next")
	sha := git("rev-parse", "HEAD")
	d := &Daemon{grant: &protocol.WorkspaceGrant{Checkout: root, Scratch: t.TempDir(), Probes: map[string][]string{"ci": {"/usr/bin/true"}, "not-ready": {"/usr/bin/false"}}}}
	q := protocol.ProjectProbe{Kind: "git", Repository: root, Commit: sha, Branch: "refs/heads/ready"}
	if result, err := d.projectProbe(t.Context(), q); err != nil || result.Ready || result.Subject != "next" {
		t.Fatalf("premature check %+v %v", result, err)
	}
	git("branch", "-f", "ready", sha)
	if result, err := d.projectProbe(t.Context(), q); err != nil || !result.Ready || result.Subject != "next" {
		t.Fatalf("missed target %+v %v", result, err)
	}
	q.Commit = "--help"
	if _, err := d.projectProbe(t.Context(), q); err == nil {
		t.Fatal("option accepted")
	}
	q = protocol.ProjectProbe{Kind: "check", Repository: root, Name: "ci"}
	if result, err := d.projectProbe(t.Context(), q); err != nil || !result.Ready {
		t.Fatal(result, err)
	}
	q.Name = "not-ready"
	if result, err := d.projectProbe(t.Context(), q); err != nil || result.Ready {
		t.Fatal(result, err)
	}
	q.Name = "ci; pwd"
	if _, err := d.projectProbe(t.Context(), q); err == nil {
		t.Fatal("unregistered command accepted")
	}
	q.Name = "ci"
	q.Repository = filepath.Dir(root)
	if _, err := d.projectProbe(t.Context(), q); err == nil {
		t.Fatal("outside root accepted")
	}
}

func TestRegressionProbeNeedsMatchingVersionAndArtifact(t *testing.T) {
	d, repo := testCheckRepo(t)
	ctx := t.Context()
	q := protocol.ProjectProbe{Kind: "check", Name: "regression", Repository: repo}
	if _, err := d.projectProbe(ctx, q); err == nil {
		t.Fatal("an unregistered check was allowed")
	}
	d.grant.Verification = "regression"
	ready := func(want bool) {
		t.Helper()
		result, e := d.projectProbe(ctx, q)
		if e != nil || result.Ready != want {
			t.Fatalf("got %+v %v, want ready=%v", result, e, want)
		}
	}
	ready(false)
	head, e := rev(ctx, repo, "HEAD")
	if e != nil {
		t.Fatal(e)
	}
	for _, test := range []struct {
		commit, status string
		ready          bool
	}{{strings.Repeat("a", 40), "passed", false}, {head, "failed", false}, {head, "passed", true}} {
		id := domain.NewID("job")
		if err := os.MkdirAll(d.jobDir(id), 0700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(d.jobDir(id), "alex")
		if err := os.WriteFile(path, []byte("checked"), 0600); err != nil {
			t.Fatal(err)
		}
		hash, err := release.FileHash(path)
		if err != nil {
			t.Fatal(err)
		}
		data, _ := json.Marshal(protocol.ProjectResult{Status: test.status, Commit: test.commit, BinaryHash: hash})
		_, err = d.journal.db.ExecContext(ctx, `INSERT INTO inbound_commands(command_id,session_id,kind,status,result_json,received_at) VALUES(?,'test',?,'done',?,'')`, id+":check", protocol.MethodProjectJob, string(data))
		if err != nil {
			t.Fatal(err)
		}
		ready(test.ready)
		if err = os.WriteFile(path, []byte("changed"), 0600); err != nil {
			t.Fatal(err)
		}
		ready(false)
	}
}

func TestStageGitProbeReadsActualTarget(t *testing.T) {
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(parent, ".alex-staging")
	repo := filepath.Join(root, "work", "repo")
	if err = os.MkdirAll(repo, 0700); err != nil {
		t.Fatal(err)
	}
	bare := filepath.Join(root, "integration.git")
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.CommandContext(t.Context(), "git", SafeGitArgs(append([]string{"-C", repo}, args...)...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "main")
	git("init", "-q", "-b", "main", "--bare", bare)
	git("remote", "add", "origin", bare)
	git("-c", "user.name=Test", "-c", "user.email=qa@local", "commit", "--allow-empty", "-qm", "test")
	d := &Daemon{grant: &protocol.WorkspaceGrant{Checkout: repo, Work: filepath.Join(root, "work"), Scratch: filepath.Join(root, "scratch"), StagingRoot: root}}
	q := protocol.ProjectProbe{Kind: "git", Repository: repo, Commit: git("rev-parse", "HEAD"), Branch: "refs/remotes/origin/main"}
	git("update-ref", q.Branch, q.Commit)
	if got, e := d.projectProbe(t.Context(), q); e != nil || got.Ready {
		t.Fatalf("stale tracking ref accepted %+v %v", got, e)
	}
	git("push", bare, "HEAD:refs/heads/main")
	if got, e := d.projectProbe(t.Context(), q); e != nil || !got.Ready {
		t.Fatalf("didn't see real target %+v %v", got, e)
	}
}
