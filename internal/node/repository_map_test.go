package node

import (
	"encoding/json"
	"github.com/open-alex/alex/internal/collab"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRepositoryIdentityWorktreeAndNativeUsage(t *testing.T) {
	ctx := t.Context()
	base, _ := filepath.EvalSymlinks(t.TempDir())
	dir := filepath.Join(base, "authorized")
	conf := t.TempDir()
	home := filepath.Join(base, "user")
	if e := os.Mkdir(home, 0700); e != nil {
		t.Fatal(e)
	}
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	repo := filepath.Join(dir, "one")
	if e := os.MkdirAll(repo, 0700); e != nil {
		t.Fatal(e)
	}
	git := func(args ...string) {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = repo
		if s, e := cmd.CombinedOutput(); e != nil {
			t.Fatalf("git %v %s", e, s)
		}
	}
	git("init", "-q", "-b", "main")
	git("-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "commit", "--allow-empty", "-qm", "first")
	git("remote", "add", "origin", "git@github.com:ORG/MyRepo.git")
	git("worktree", "add", "-q", "-b", "release", filepath.Join(dir, "other"))
	grant, _ := json.Marshal([]string{dir})
	if e := os.WriteFile(filepath.Join(conf, "project-roots.json"), grant, 0600); e != nil {
		t.Fatal(e)
	}
	baseCC, e := collab.Location("cc")
	if e != nil {
		t.Fatal(e)
	}
	sub := filepath.Join(baseCC, "unit")
	if e := os.MkdirAll(sub, 0700); e != nil {
		t.Fatal(e)
	}
	record := map[string]any{"type": "user", "sessionId": "12345678-aaaa-bbbb-cccc-123456789123", "cwd": repo, "timestamp": time.Now().UTC().Format(time.RFC3339), "entrypoint": "cli", "message": map[string]string{"role": "user", "content": "fake"}}
	payload, _ := json.Marshal(record)
	if e := os.WriteFile(filepath.Join(sub, "test.jsonl"), payload, 0600); e != nil {
		t.Fatal(e)
	}
	q := collab.Query{Source: "cc", Days: 90}
	inv := collab.Read(ctx, baseCC, "", q, time.Now())
	q.Account = inv.Account
	q.Projects = []string{collab.ID(repo)}
	r := repositoryMap(ctx, conf, []collab.Query{q})
	if len(r.Copies) != 2 || r.Copies[0].Sessions != 1 || r.Copies[1].Main != repo || r.Copies[1].Branch != "release" {
		t.Fatal(r)
	}
	if r.Copies[0].Remote != "github.com/org/myrepo" || r.Copies[1].Remote != r.Copies[0].Remote {
		t.Fatal("remote identity mismatch")
	}
	for _, raw := range []string{"https://user:secret@host/org/r.git", "https://host/org/r?secret=1", "file:///tmp/r", "/tmp/local", "https://host/a/../b"} {
		if remoteIdentity(raw) != "" {
			t.Fatal("unsafe identity returned")
		}
	}
	if remoteIdentity("ssh://git@github.com:22/org/MyRepo.git") != remoteIdentity("https://github.com/org/myrepo/") {
		t.Fatal("same remote split")
	}
	git("remote", "set-url", "origin", "https://user:secret@host/org/r.git")
	b, _ := json.Marshal(repositoryMap(ctx, conf, nil))
	if strings.Contains(string(b), "secret") {
		t.Fatal("credentials leaked")
	}
}
