package node

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/protocol"
)

// town is a device that looks after one clone, while the work is done in a worktree of
// another one, whose remote is a different repository.
type town struct {
	*testing.T
	d                                *Daemon
	at, hosted, work, wt, bare, sha1 string
}

func (w *town) git(dir string, args ...string) string {
	w.Helper()
	full := append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)
	out, err := exec.CommandContext(w.Context(), "git", SafeGitArgs(full...)...).CombinedOutput()
	if err != nil {
		w.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func newTown(t *testing.T) *town {
	t.Helper()
	at := realTemp(t)
	w := &town{T: t, at: at, hosted: filepath.Join(at, "hosted"), work: filepath.Join(at, "work"), wt: filepath.Join(at, "wt", "one"), bare: filepath.Join(at, "origin.git")}
	for _, dir := range []string{w.hosted, w.work, filepath.Join(at, "node")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	w.git(at, "init", "-q", "-b", "main", "--bare", w.bare)
	for _, repo := range []string{w.hosted, w.work} {
		w.git(repo, "init", "-q", "-b", "main")
		w.git(repo, "commit", "--allow-empty", "-qm", "begin in "+filepath.Base(repo))
	}
	w.git(w.work, "remote", "add", "origin", w.bare)
	w.git(w.work, "push", "-q", "origin", "main")
	w.git(w.work, "worktree", "add", "-q", "-b", "one", w.wt)
	w.git(w.wt, "commit", "--allow-empty", "-qm", "the change")
	w.sha1 = w.git(w.wt, "rev-parse", "HEAD")
	w.d = &Daemon{cfg: DaemonConfig{NodeDir: filepath.Join(at, "node")}, grant: &protocol.WorkspaceGrant{Checkout: w.hosted, Work: w.hosted, Scratch: t.TempDir(), FullAccess: true}}
	return w
}

func (w *town) find(branch string, dirs ...string) (protocol.CommitPlace, error) {
	w.Helper()
	res, err := w.d.findCommit(w.Context())(protocol.CommitQuery{Dirs: dirs, Commit: w.sha1[:9], Branch: branch})
	place, _ := res.(protocol.CommitPlace)
	return place, err
}

func (w *town) probe(repo, branch string) protocol.ProbeResult {
	w.Helper()
	for _, look := range w.d.origins { // a minute later
		look.began = time.Time{}
	}
	got, err := w.d.projectProbe(w.Context(), protocol.ProjectProbe{Kind: "git", Repository: repo, Commit: w.sha1[:9], Branch: branch})
	if err != nil {
		w.Fatal(err)
	}
	return got
}

func TestACommitIsWaitedForWhereItWasMade(t *testing.T) {
	const preview = "refs/remotes/origin/release/preview"
	w := newTown(t)
	place, err := w.find(preview, w.wt, w.hosted)
	if err != nil || place.Repository != w.work || place.Subject != "the change" {
		t.Fatalf("%+v %v", place, err)
	}
	if got := w.probe(w.work, preview); got.Ready || got.Detail == "" {
		t.Fatalf("%+v", got)
	}
	// Somebody else merges it and pushes. No clone on this device hears of it, and the
	// worktree is cleared away.
	other := filepath.Join(w.at, "other")
	w.git(w.at, "clone", "-q", w.bare, other)
	w.git(other, "fetch", "-q", w.work, "one")
	w.git(other, "checkout", "-q", "-b", "release/preview")
	w.git(other, "commit", "--allow-empty", "-qm", "meanwhile")
	w.git(other, "push", "-q", "origin", "release/preview")
	if got := w.probe(w.work, preview); got.Ready {
		t.Fatalf("not merged yet: %+v", got)
	}
	w.git(other, "merge", "-q", "--no-edit", "FETCH_HEAD")
	w.git(other, "push", "-q", "origin", "release/preview")
	w.git(w.work, "worktree", "remove", w.wt)
	refs := w.git(w.work, "for-each-ref")
	for _, branch := range []string{preview, "refs/heads/release/preview"} {
		if got := w.probe(place.Repository, branch); !got.Ready || got.Detail != "" {
			t.Fatalf("%s: %+v", branch, got)
		}
	}
	if now := w.git(w.work, "for-each-ref"); now != refs {
		t.Fatalf("the owner's refs moved:\n%s\n%s", refs, now)
	}
	if _, err := os.Stat(filepath.Join(w.work, ".git", "FETCH_HEAD")); err == nil {
		t.Fatal("something was fetched into the owner's repository")
	}
}

func TestAShallowCloneIsToldOfItsRemote(t *testing.T) {
	w := newTown(t)
	shallow := filepath.Join(w.at, "shallow")
	w.git(w.wt, "push", "-q", "origin", "one")
	w.git(w.at, "clone", "-q", "--depth=1", "-b", "one", "file://"+w.bare, shallow)
	w.git(shallow, "commit", "--allow-empty", "-qm", "on top")
	w.sha1 = w.git(shallow, "rev-parse", "HEAD")
	if got := w.probe(shallow, "refs/remotes/origin/one"); got.Ready {
		t.Fatalf("%+v", got)
	}
	w.git(shallow, "push", "-q", "file://"+w.bare, "HEAD:one")
	if got := w.probe(shallow, "refs/remotes/origin/one"); !got.Ready {
		t.Fatalf("%+v", got)
	}
}

func TestACommitThatCannotArriveIsRefused(t *testing.T) {
	const origin = "refs/remotes/origin/main"
	w := newTown(t)
	plain := t.TempDir()
	refused := func(t *testing.T, want, branch string, dirs ...string) {
		t.Helper()
		if place, err := w.find(branch, dirs...); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%+v %v, want %q", place, err, want)
		}
	}
	refused(t, "不在 Git 仓库里", origin, plain)
	refused(t, "里没有提交", origin, plain, w.hosted)
	refused(t, "分支无效", "refs/remotes/origin/", w.wt)
	refused(t, "没有名为 upstream 的远端", "refs/remotes/upstream/main", w.wt)
	if _, err := w.find("refs/heads/one", w.wt); err != nil { // it is here
		t.Fatal(err)
	}
	w.git(w.work, "remote", "set-url", "origin", filepath.Join(w.at, "gone.git"))
	refused(t, "连不上远端", origin, w.wt)

	// What the repository is set up with is not run.
	ran := filepath.Join(w.at, "ran")
	w.git(w.work, "config", "core.sshCommand", "touch "+ran+"; false")
	w.git(w.work, "remote", "set-url", "origin", "ssh://127.0.0.1:1/x.git")
	refused(t, "连不上远端", origin, w.wt)
	w.git(w.work, "config", "protocol.ext.allow", "always")
	w.git(w.work, "remote", "set-url", "origin", "ext::touch "+ran)
	refused(t, "连不上远端", origin, w.wt)
	if _, err := os.Stat(ran); err == nil {
		t.Fatal("the repository had a program run")
	}

	// The owner opened only some directories.
	list, _ := json.Marshal([]string{w.hosted})
	writeBytes(t, filepath.Join(w.d.cfg.NodeDir, "project-roots.json"), list)
	refused(t, "超出该设备允许的目录范围", origin, w.wt)
	if _, err := w.d.projectProbe(t.Context(), protocol.ProjectProbe{Kind: "git", Repository: w.work, Commit: w.sha1, Branch: origin}); err == nil {
		t.Fatal("looked where it may not")
	}
}

// A grant without the network keeps the device off it too.
func TestALimitedDeviceDoesNotAskTheRemote(t *testing.T) {
	w := newTown(t)
	w.d.grant.FullAccess, w.d.grant.Work = false, w.at
	// It got there without this repository hearing of it. A push from here can be enough for that.
	w.git(w.bare, "fetch", "-q", w.work, "one:main")
	if got := w.probe(w.work, "refs/remotes/origin/main"); got.Ready || len(w.d.origins) != 0 {
		t.Fatalf("%+v", got)
	}
	w.git(w.work, "fetch", "-q", "origin")
	if got := w.probe(w.work, "refs/remotes/origin/main"); !got.Ready {
		t.Fatalf("%+v", got)
	}
}

// One look serves everybody who waits for that branch, and none of them waits long.
func TestASlowRemoteHoldsNobodyUp(t *testing.T) {
	w := newTown(t)
	key, done := "", make(chan struct{})
	if _, err := w.d.askRemote(w.Context(), w.work, w.bare, "main", 5*time.Second); err != nil {
		t.Fatal(err)
	}
	for key = range w.d.origins {
		w.d.origins[key] = &originLook{done: done}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	r, err := w.d.askRemote(ctx, w.work, w.bare, "main", time.Millisecond)
	if err != errStillAsking || !r.has(ctx, w.git(w.work, "rev-parse", "main")) {
		t.Fatalf("%+v %v", r, err)
	}
}

// A batch is pinned to its own commit even after the release branch moves.
func TestCommitInPublishedBatch(t *testing.T) {
	w := newTown(t)
	base := w.git(w.work, "rev-parse", "HEAD")
	w.git(w.work, "merge", "-q", "--no-ff", "-m", "batch", "one")
	batch := w.git(w.work, "rev-parse", "HEAD")
	w.git(w.work, "remote", "set-url", "origin", "https://example.org/team/site.git")
	ask := func(tip, remote string) (protocol.ProbeResult, error) {
		return w.d.projectProbe(t.Context(), protocol.ProjectProbe{Kind: "git", Repository: w.work, Commit: w.sha1[:9], Branch: tip, Name: remote})
	}
	const remote = "example.org/team/site"
	if got, err := ask(batch, remote); err != nil || !got.Ready {
		t.Fatalf("contained: %+v %v", got, err)
	}
	if got, err := ask(base, remote); err != nil || got.Ready || got.Detail != "" {
		t.Fatalf("not in earlier version: %+v %v", got, err)
	}
	if _, err := ask(batch, "example.org/other/site"); err == nil {
		t.Fatal("wrong repository accepted")
	}
	if _, err := ask(strings.Repeat("f", 40), remote); err == nil {
		t.Fatal("missing batch counted as a miss")
	}
	writeBytes(t, filepath.Join(w.work, ".git", "shallow"), []byte(batch+"\n"))
	if _, err := ask(batch, remote); err == nil {
		t.Fatal("shallow history counted as a miss")
	}
	if len(w.d.origins) > 0 {
		t.Fatal("a local ancestry check contacted a remote")
	}
}

func TestPublishedBatchPatch(t *testing.T) {
	w := newTown(t)
	change := func(dir, file, body string) string {
		t.Helper()
		writeBytes(t, filepath.Join(dir, file), []byte(body+"\n"))
		w.git(dir, "add", file)
		w.git(dir, "commit", "-qm", "same title")
		return w.git(dir, "rev-parse", "HEAD")
	}
	parent := change(w.wt, "a", "first")
	original := change(w.wt, "b", "second")
	other := change(w.work, "b", "sec ond")
	w.git(w.work, "cherry-pick", parent)
	partial := w.git(w.work, "rev-parse", "HEAD")
	w.git(w.work, "revert", "--no-edit", other)
	w.git(w.work, "cherry-pick", original)
	tip := w.git(w.work, "rev-parse", "HEAD")
	ask := func(commit, batch string) (protocol.ProbeResult, error) {
		return w.d.projectProbe(t.Context(), protocol.ProjectProbe{Kind: "git", Repository: w.work, Commit: commit, Branch: batch})
	}
	for _, tc := range []struct {
		name, commit, batch string
		want                bool
	}{
		{"same patch", original[:9], tip, true},
		{"whitespace changes contents", original, other, false},
		{"only parent shipped", original, partial, false},
		{"unrelated empty commits", w.sha1, tip, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := ask(tc.commit, tc.batch); err != nil || got.Ready != tc.want || !got.PatchChecked {
				t.Fatalf("probe: %+v %v", got, err)
			}
		})
	}
	writeBytes(t, filepath.Join(w.work, ".git", "shallow"), []byte(partial+"\n"))
	if got, err := ask(original, tip); err == nil || got.Ready {
		t.Fatalf("incomplete history: %+v %v", got, err)
	}
	if len(w.d.origins) != 0 {
		t.Fatal("patch comparison contacted a remote")
	}
}
