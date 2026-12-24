package node

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// A Claude that runs its prompt as a script.
const obedient = `[ "$1" = --version ] && exit 0
for last; do :; done
` + hello + `
sh -c "${last##*RUN:}"
` + result

func repository(t *testing.T) (dir string, git func(args ...string) string) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	git = func(args ...string) string {
		t.Helper()
		out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	put(t, dir, "账单.md", "口径一\n")
	put(t, dir, "mine.txt", "one\n")
	git("add", "-A")
	git("commit", "-qm", "start")
	return dir, git
}

func put(t *testing.T, dir, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// soon waits for something that does not take long. Every look at a file is kept
// by go test, and a loop without a pause has filled the disk with that.
func soon(t *testing.T, never string, there func() bool) {
	t.Helper()
	for limit := time.Now().Add(30 * time.Second); !there(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(limit) {
			t.Fatal(never)
		}
	}
}

func written(dir, name string) func() bool {
	return func() bool { return fileSize(filepath.Join(dir, name)) > 0 }
}

type changesRig struct {
	*stopHub
	d    *Daemon
	repo string
	n    int
}

func (r *changesRig) begin(script string, set ...func(*protocol.DispatchCommandParams)) {
	r.t.Helper()
	r.n++
	p := protocol.DispatchCommandParams{CommandID: fmt.Sprintf("cmd_%d", r.n), SessionID: "ses", Harness: domain.HarnessCC, CWD: r.repo, UserPrompt: "RUN:" + script}
	for _, f := range set {
		f(&p)
	}
	r.send(protocol.MethodDispatchCommand, p)
}

func (r *changesRig) turn(script string, set ...func(*protocol.DispatchCommandParams)) {
	r.t.Helper()
	r.begin(script, set...)
	if kind, end := r.event(protocol.EventSessionCompleted, protocol.EventSessionError); kind != protocol.EventSessionCompleted {
		r.t.Fatalf("the turn failed: %v", end)
	}
}

func (r *changesRig) ask() (WorktreeDiff, *protocol.WireError) {
	r.t.Helper()
	msg := r.reply(r.send(protocol.MethodTurnChanges, protocol.TurnChangesRequest{SessionID: "ses"}))
	var diff WorktreeDiff
	if msg.Error == nil {
		if err := json.Unmarshal(msg.Result, &diff); err != nil {
			r.t.Fatal(err)
		}
	}
	return diff, msg.Error
}

func (r *changesRig) wantFiles(want ...string) WorktreeDiff {
	r.t.Helper()
	diff, refused := r.ask()
	if refused != nil {
		r.t.Fatalf("refused: %v", refused)
	}
	var got []string
	for _, f := range diff.Files {
		got = append(got, fmt.Sprintf("%s %s +%d -%d", f.Status, f.Path, f.Added, f.Removed))
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		r.t.Fatalf("shows %q, want %q", got, want)
	}
	return diff
}

func newChangesRig(t *testing.T, tune ...func(*Daemon)) (*changesRig, func(args ...string) string) {
	t.Helper()
	repo, git := repository(t)
	d, hub := connectStandIn(t, t.Context(), obedient, tune...)
	return &changesRig{stopHub: hub, d: d, repo: repo}, git
}

// Git is stopped when it takes too long, or goes with the device. What it had
// locked then must not keep the conversation from ever working again.
func TestChangesAfterGitWasStopped(t *testing.T) {
	t.Parallel()
	r, git := newChangesRig(t)
	git("config", "filter.slow.clean", "touch .git/adding; sleep 3")
	put(t, r.repo, ".gitattributes", "*.slow filter=slow\n")
	put(t, r.repo, "a.slow", "x\n")
	g := gitDir{root: r.repo, index: filepath.Join(t.TempDir(), "index")}
	ctx, stop := context.WithCancel(t.Context())
	go func() {
		for git("rev-parse", "--git-path", "adding") != "" && t.Context().Err() == nil {
			if _, err := os.Stat(filepath.Join(r.repo, ".git", "adding")); err == nil {
				stop()
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	if _, err := g.now(ctx); err == nil {
		t.Fatal("it was not stopped")
	}
	if _, err := os.Stat(g.index + ".lock"); !os.IsNotExist(err) {
		t.Errorf("still locked: %v", err)
	}

	sh(t, r.repo, "rm .gitattributes a.slow")
	r.cutOff("echo half > half.txt")
	put(t, filepath.Join(r.d.cfg.NodeDir, "turn-index"), "ses.lock", "")
	if err := r.d.settleUndos(t.Context()); err != nil {
		t.Fatal(err)
	}
	r.wantFiles("added half.txt +1 -0")
	put(t, filepath.Join(r.d.cfg.NodeDir, "turn-index"), "ses.lock", "")
	r.turn("echo x > new.txt")
	r.wantFiles("added new.txt +1 -0")
}

// In a partial clone Git has only the files that are checked out. It fetches the
// others as soon as it is asked for them, and stops if it cannot.
func TestTurnInAPartialCloneFetchesNothing(t *testing.T) {
	t.Parallel()
	for name, reachable := range map[string]bool{"the remote can be reached": true, "and cannot": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, git := newChangesRig(t)
			git("config", "uploadpack.allowFilter", "true")
			git("config", "uploadpack.allowAnySHA1InWant", "true")
			sh(t, r.repo, "mkdir far; for i in 1 2 3 4 5 6; do echo $i > far/$i; done; "+identity+"git add -A; git commit -qm far")
			dir, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			sh(t, dir, "git clone -q --filter=blob:none --sparse 'file://"+r.repo+"' repo; git -C repo config user.name t; git -C repo config user.email t@t")
			if !reachable {
				sh(t, r.repo, "mv .git gone")
			}
			r.repo = filepath.Join(dir, "repo")
			away := func(when string) {
				t.Helper()
				if list, err := gitRun(t.Context(), r.repo, "rev-list", "--objects", "--all", "--missing=print"); err != nil || strings.Count(list, "\n?") != 6 {
					t.Errorf("%s: not all 6 are still away: %v\n%s", when, err, list)
				}
			}
			away("before")
			r.turn("echo two >> mine.txt")
			r.wantFiles("modified mine.txt +1 -0")
			away("after a turn")
			r.wantUndone("mine.txt")
			r.wantText("mine.txt", "one\n")
			away("after it is undone")

			r.d.grant = &protocol.WorkspaceGrant{Work: dir, Checkout: r.repo, Verification: "go-test"}
			r.turn("echo two >> mine.txt", func(p *protocol.DispatchCommandParams) {
				p.ObserveRepo, p.PermissionMode = r.repo, domain.PermAcceptEdits
			})
			away("after a turn on a project")
			// This one is in the index as if it was checked out, and Git would want to see it.
			sh(t, r.repo, "blob=$(git rev-parse :far/1); git update-index --force-remove far/1; git update-index --add --cacheinfo 100644,$blob,far/1")
			_, commit, err := SnapshotTurnRef(t.Context(), r.repo, "check", 0)
			if err != nil {
				t.Fatal(err)
			}
			change, err := beginChange(t.Context(), r.repo, commit)
			if err != nil || !change.DirtyStart {
				t.Fatalf("%+v %v", change, err)
			}
			if err := cleanIndex(t.Context(), *change); err != nil {
				t.Error(err)
			}
			away("after its index was looked at")
			sh(t, r.repo, "git add mine.txt")
			if err := cleanIndex(t.Context(), *change); err == nil {
				t.Error("what is staged is not seen")
			}
		})
	}
}

const sparse = "mkdir in far; echo x > in/x; echo old > far/plan.md; echo two > far/two; git add -A; git commit -qm start; git sparse-checkout set in"

// In a sparse checkout git add passes over what is there and should not be, and
// fails on a new file. What a turn did to them is its work all the same.
func TestTurnOutsideOfASparseCheckout(t *testing.T) {
	t.Parallel()
	r, git := newChangesRig(t)
	sh(t, r.repo, identity+sparse+"; mkdir far; echo mine > far/mine.md")
	for script, changes := range map[string][]string{
		"echo work > far/plan.md": {"modified far/plan.md +1 -1"},
		"echo work > far/new.md":  {"added far/new.md +1 -0"},
		"echo work > far/plan.md; echo work > far/new.md; echo y >> in/x; rm mine.txt": {"added far/new.md +1 -0", "deleted mine.txt +0 -1", "modified far/plan.md +1 -1", "modified in/x +1 -0"},
	} {
		r.turn(script)
		r.wantFiles(changes...)
		var names []string
		for _, c := range changes {
			names = append(names, strings.Fields(c)[1])
		}
		slices.Sort(names)
		r.wantUndone(names...)
		if got := git("status", "--porcelain"); got != "?? far/mine.md" {
			t.Errorf("after %s is undone: %q", script, got)
		}
		r.wantText("far/mine.md", "mine\n")
	}
}

func TestMergeOfWorkOutsideOfASparseCheckout(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		own, repo, file string
		refused         bool
	}{
		"an edit":           {own: "echo work > far/plan.md", file: "far/plan.md", refused: true},
		"an edit, and more": {own: "echo y > in/y; git add in/y; git commit -qm y; echo work > far/plan.md; echo z > in/z", file: "far/plan.md", refused: true},
		"an edit of what the owner has checked out": {own: "echo work > far/plan.md", repo: "git sparse-checkout disable", file: "far/plan.md"},
		"a new file": {own: "echo work > far/new.md", file: "far/new.md"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := newOwnDir(t, sparse+"; echo z > z; ")
			o.own("mkdir far; " + c.own)
			o.repo(c.repo)
			if diff, err := DiffWorktree(t.Context(), o.WorktreeRecord); err != nil || !strings.Contains(fmt.Sprint(diff.Files), "{"+c.file+" ") {
				t.Fatalf("shows %+v, %v", diff.Files, err)
			}
			before := look(t, o.RepoRoot)
			res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, "")
			if c.refused {
				if err == nil || !strings.Contains(err.Error(), "主仓库里没有检出 "+c.file+"，") || !isDir(o.WorktreePath) {
					t.Fatalf("%+v, %v", res, err)
				}
				wantOnly(t, nil, before, look(t, o.RepoRoot), nil)
				o.own("git add --sparse -A; git commit -qm work")
				res, err = MergeWorktree(t.Context(), o.WorktreeRecord, false, "")
			}
			if err != nil || !res.Cleaned {
				t.Fatalf("%+v, %v", res, err)
			}
			got, err := os.ReadFile(filepath.Join(o.RepoRoot, c.file)) // #nosec G304 -- of the test
			if c.refused {
				got, err = gitRunBytes(t.Context(), o.RepoRoot, "show", "HEAD:"+c.file)
			}
			if string(got) != "work\n" {
				t.Fatalf("the owner has %q, %v", got, err)
			}
		})
	}
}

func TestChangesOfWorkDoneInTheRepositoryItself(t *testing.T) {
	t.Parallel()
	r, git := newChangesRig(t)
	r.wantFiles() // nothing was ever done here
	put(t, r.repo, "mine.txt", "one\ntwo\n")

	r.turn(`echo 口径二 > 账单.md; echo '<p>' > report.html; git add 账单.md; git -c user.name=t -c user.email=t@t commit -qm done; rm mine.txt`)
	diff := r.wantFiles("added report.html +1 -0", "deleted mine.txt +0 -2", "modified 账单.md +1 -1")
	if !strings.Contains(diff.Diff, "+口径二") || !strings.Contains(diff.Diff, "+<p>") || diff.WorktreePath != r.repo || diff.Isolated || diff.Clipped {
		t.Fatalf("unexpected diff: %+v", diff)
	}

	// Neither what the owner does afterwards nor a turn that changes nothing hides them.
	put(t, r.repo, "later.txt", "by hand\n")
	git("add", "-A")
	r.wantFiles("added report.html +1 -0", "deleted mine.txt +0 -2", "modified 账单.md +1 -1")
	r.turn("true")
	r.wantFiles("added report.html +1 -0", "deleted mine.txt +0 -2", "modified 账单.md +1 -1")
	r.turn("echo more >> later.txt")
	r.wantFiles("modified later.txt +1 -0")

	// Visible while it runs.
	r.begin("echo half > half.txt; touch written; while [ ! -e go ]; do sleep .05; done; rm go written")
	soon(t, "the turn never wrote", written(r.repo, "half.txt"))
	if diff, refused := r.ask(); refused != nil || !strings.Contains(diff.Diff, "+half") {
		t.Fatalf("a running turn shows %+v %v", diff.Files, refused)
	}
	put(t, r.repo, "go", "")
	r.event(protocol.EventSessionCompleted)
	r.wantFiles("added half.txt +1 -0")
	if left := git("status", "--porcelain", "half.txt"); left != "?? half.txt" {
		t.Fatalf("looking changed the owner's index: %q", left)
	}
}

// The device lost power in the middle: what it had written by then is the turn's.
func TestChangesOfATurnThatWasCutOff(t *testing.T) {
	t.Parallel()
	r, _ := newChangesRig(t)
	r.turn("true")
	if err := r.d.changesBegin(t.Context(), "ses", r.repo); err != nil {
		t.Fatal(err)
	}
	put(t, r.repo, "half.txt", "half\n")
	r.wantFiles("added half.txt +1 -0")
	put(t, r.repo, "half.txt", "finished by hand\n")
	if diff := r.wantFiles("added half.txt +1 -0"); !strings.Contains(diff.Diff, "+half") {
		t.Fatalf("shows later work: %s", diff.Diff)
	}
}

func TestChangesOfADirectoryOfItsOwn(t *testing.T) {
	t.Parallel()
	r, git := newChangesRig(t)
	r.turn(`echo 口径二 > 账单.md; git -c user.name=t -c user.email=t@t commit -qam done; echo '<p>' > report.html`, func(p *protocol.DispatchCommandParams) { p.WorktreeMode = "auto" })
	put(t, r.repo, "mine.txt", "went on\n")
	git("commit", "-qam", "went on")
	diff := r.wantFiles("added report.html +1 -0", "modified 账单.md +1 -1")
	if !diff.Isolated || diff.AheadCommits != 1 || !strings.Contains(diff.Diff, "+<p>") {
		t.Fatalf("unexpected diff: %+v", diff)
	}
}

// Same length, same moment: only the age of the index tells Git to look again.
func TestChangesRightAfterACommit(t *testing.T) {
	t.Parallel()
	r, _ := newChangesRig(t)
	r.turn("echo version 1 > v; git add v; git -c user.name=t -c user.email=t@t commit -qm v; echo version 2 > v", auto)
	time.Sleep(1100 * time.Millisecond) // the copy of the index is younger than the file
	if diff, refused := r.ask(); refused != nil || !strings.Contains(diff.Diff, "+version 2") || !diff.Dirty {
		t.Fatalf("shows %+v %v", diff, refused)
	}
}

func TestChangesWhateverTheOwnerPrefersToSee(t *testing.T) {
	t.Parallel()
	for _, own := range []string{"", "auto"} {
		t.Run("mode "+own, func(t *testing.T) {
			t.Parallel()
			r, git := newChangesRig(t)
			for _, set := range []string{"diff.noprefix true", "diff.context 0", "diff.mnemonicPrefix true", "color.ui always", "status.showUntrackedFiles no"} {
				git(append([]string{"config"}, strings.Fields(set)...)...)
			}
			put(t, r.repo, "long.txt", "1\n2\n3\n4\n5\n")
			git("add", "-A")
			git("commit", "-qm", "long")
			r.turn("printf '1\\n2\\nthree\\n4\\n5\\n' > long.txt; echo x > new.txt", func(p *protocol.DispatchCommandParams) { p.WorktreeMode = own })
			diff := r.wantFiles("added new.txt +1 -0", "modified long.txt +1 -1")
			if !strings.Contains(diff.Diff, "--- a/long.txt\n+++ b/long.txt\n@@ -1,5 +1,5 @@\n 1\n 2\n-3\n+three\n") {
				t.Fatalf("shows %s", diff.Diff)
			}
		})
	}
}

func TestChangesStayWithinWhatTheDeviceAllows(t *testing.T) {
	t.Parallel()
	secret := t.TempDir()
	put(t, secret, "key.txt", "top secret\n")
	t.Run("another directory passed off as the checkout", func(t *testing.T) {
		t.Parallel()
		r, git := newChangesRig(t)
		r.begin("touch written; while [ ! -e go ]; do sleep .05; done")
		soon(t, "the turn never wrote", func() bool { return slices.Contains(strings.Fields(git("status", "--porcelain")), "written") })
		git("config", "core.worktree", secret)
		git("config", "diff.external", "cat "+secret+"/key.txt #")
		if diff, refused := r.ask(); refused != nil || strings.Contains(fmt.Sprint(diff), "secret") || len(diff.Files) == 0 {
			t.Fatalf("shows %+v %v", diff, refused)
		}
		if err := os.Symlink(secret, filepath.Join(r.repo, "link")); err != nil {
			t.Fatal(err)
		}
		if diff, _ := r.ask(); strings.Contains(diff.Diff, "top secret") {
			t.Fatalf("followed a link: %s", diff.Diff)
		}
		put(t, r.repo, "go", "")
		r.event(protocol.EventSessionCompleted)
		if diff, _ := r.ask(); strings.Contains(diff.Diff, "top secret") {
			t.Fatalf("shows %s", diff.Diff)
		}
	})
	t.Run("a directory no longer allowed", func(t *testing.T) {
		t.Parallel()
		r, _ := newChangesRig(t)
		r.turn("echo x > new.txt")
		r.wantFiles("added new.txt +1 -0")
		roots := filepath.Join(r.d.cfg.NodeDir, "project-roots.json")
		if err := os.WriteFile(roots, []byte(`["`+secret+`"]`), 0o600); err != nil {
			t.Fatal(err)
		}
		if diff, refused := r.ask(); refused == nil || refused.Message != "超出该设备允许的目录范围" || !refused.Ours {
			t.Fatalf("shows %+v %v", diff, refused)
		}
	})
}

func TestChangesAreBounded(t *testing.T) {
	t.Parallel()
	r, _ := newChangesRig(t)
	r.turn(`i=0; while [ $i -lt 320 ]; do echo $i > f$i; i=$((i+1)); done; yes 一行很长的话一行很长的话 | head -c 3000000 > big.txt`)
	diff, refused := r.ask()
	if refused != nil || !diff.Clipped || len(diff.Files) != maxChangedFiles || len(diff.Diff) > maxDiffBytes || !strings.HasSuffix(diff.Diff, "\n") {
		t.Fatalf("%d files, %d bytes, clipped %v, %v", len(diff.Files), len(diff.Diff), diff.Clipped, refused)
	}
}
