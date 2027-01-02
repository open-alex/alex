package node

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/testprog"
)

func TestNextProtoBackoffProgression(t *testing.T) {
	want := []time.Duration{
		1 * time.Second,
		2 * time.Second,
		4 * time.Second,
		8 * time.Second,
		16 * time.Second,
		30 * time.Second,
		30 * time.Second,
	}
	var cur time.Duration
	for i, w := range want {
		cur = nextProtoBackoff(cur)
		if cur != w {
			t.Fatalf("step %d: got %s, want %s", i, cur, w)
		}
	}
}

func TestScopedFSReadWriteAndSymlinkRejection(t *testing.T) {
	scope := t.TempDir()
	sibling := scope + "2"
	if err := os.MkdirAll(sibling, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sibling) })
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "secret.txt")
	writeBytes(t, outsideFile, []byte("TOP_SECRET"))

	// Normal write + read inside scope.
	inScope := filepath.Join(scope, "sub", "note.txt")
	wRes, err := WriteFileScoped(inScope, strings.Repeat("a", 50), []string{scope})
	if err != nil || wRes.BytesWritten != 50 {
		t.Fatalf("WriteFileScoped: %+v err=%v", wRes, err)
	}
	rRes, err := ReadFileScoped(inScope, []string{scope}, 16)
	if err != nil || !rRes.Truncated || !strings.HasPrefix(rRes.Content, strings.Repeat("a", 16)) {
		t.Fatalf("ReadFileScoped truncation failed: %+v err=%v", rRes, err)
	}

	// Sibling prefix confusion (/tmp/xxx vs /tmp/xxx2) MUST fail.
	sibFile := filepath.Join(sibling, "oops.txt")
	if _, err := WriteFileScoped(sibFile, "bad", []string{scope}); err == nil {
		t.Fatal("expected sibling prefix write rejected")
	}

	// Symlink file escape on read MUST fail.
	linkFile := filepath.Join(scope, "sym.txt")
	if err := os.Symlink(outsideFile, linkFile); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadFileScoped(linkFile, []string{scope}, 64); err == nil {
		t.Fatal("expected symlink read escape rejected")
	}

	// Symlink parent dir escape on write to non-existent file MUST fail.
	linkDir := filepath.Join(scope, "linkdir")
	if err := os.Symlink(outsideDir, linkDir); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteFileScoped(filepath.Join(linkDir, "pwn.txt"), "evil", []string{scope}); err == nil {
		t.Fatal("expected symlink parent write escape rejected")
	}

	// IntersectScopeRoots prevents caller from widening node-recorded session scope.
	if err := IntersectScopeRoots(outsideFile, []string{outsideDir}, []string{scope}); err == nil {
		t.Fatal("expected IntersectScopeRoots to reject widened scope")
	}
}

func TestWorktreeDiffMergeAndClean(t *testing.T) {
	ctx := context.Background()
	repo := t.TempDir()
	runGit := func(dir string, args ...string) {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, string(out))
		}
	}
	runGit(repo, "init")
	runGit(repo, "config", "user.email", "test@alex.local")
	runGit(repo, "config", "user.name", "Alex")
	_ = os.WriteFile(filepath.Join(repo, "main.txt"), []byte("base\n"), 0o644)
	runGit(repo, "add", ".")
	runGit(repo, "commit", "-m", "init")

	j, err := OpenJournal(ctx, filepath.Join(t.TempDir(), "journal.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = j.Close() }()

	// Case 1: Committed change + untracked file merge.
	wt1 := filepath.Join(t.TempDir(), "wt1")
	if err := CreateWorktree(ctx, repo, wt1); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(wt1, "committed.txt"), []byte("from commit\n"), 0o644)
	runGit(wt1, "add", "committed.txt")
	runGit(wt1, "commit", "-m", "wt1 commit")
	_ = os.WriteFile(filepath.Join(wt1, "untracked.txt"), []byte("new file\n"), 0o644)

	rec1 := WorktreeRecord{SessionID: "ses_1", WorktreePath: wt1, RepoRoot: repo}
	diff1, err := DiffWorktree(ctx, rec1)
	if err != nil || !diff1.Dirty || diff1.AheadCommits != 1 || len(diff1.Files) != 2 {
		t.Fatalf("unexpected diff1: %+v err=%v", diff1, err)
	}

	// What the owner has not committed yet stays as it is.
	_ = os.WriteFile(filepath.Join(repo, "main.txt"), []byte("dirty repo\n"), 0o644)

	mRes, err := MergeWorktree(ctx, rec1, false, "")
	if err != nil || len(mRes.Files) != 2 || mRes.Commits != 1 || !mRes.Cleaned {
		t.Fatalf("unexpected merge result: %+v err=%v", mRes, err)
	}
	if b, _ := os.ReadFile(filepath.Join(repo, "main.txt")); string(b) != "dirty repo\n" {
		t.Fatalf("the owner's own change is gone: %q", b)
	}
	_ = os.WriteFile(filepath.Join(repo, "main.txt"), []byte("base\n"), 0o644)
	if _, err := os.Stat(filepath.Join(repo, "committed.txt")); err != nil {
		t.Fatalf("missing committed.txt after merge: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repo, "untracked.txt")); err != nil {
		t.Fatalf("missing untracked.txt after merge: %v", err)
	}

	// Case 2: Clean refuses dirty worktree unless force=true.
	wt2 := filepath.Join(t.TempDir(), "wt2")
	if err := CreateWorktree(ctx, repo, wt2); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(wt2, "main.txt"), []byte("dirty wt2\n"), 0o644)
	rec2 := WorktreeRecord{SessionID: "ses_2", WorktreePath: wt2, RepoRoot: repo}
	if err := CleanWorktree(ctx, rec2, false, ""); err == nil {
		t.Fatal("expected CleanWorktree to refuse dirty worktree without force")
	}
	if err := CleanWorktree(ctx, rec2, true, AnyIgnored); err != nil {
		t.Fatalf("expected CleanWorktree force success: %v", err)
	}
}

// Merging removes the worktree, and cleaning removes it for sure: what neither
// brought over is gone. So they say no, or say exactly what is where.
func TestWorktreeKeepsWhatNothingElseHas(t *testing.T) {
	git := func(t *testing.T, dir string, args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.email=t@t", "-c", "user.name=t"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(t *testing.T, dir, name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	setup := func(t *testing.T) WorktreeRecord {
		t.Helper()
		rec := WorktreeRecord{SessionID: "ses", RepoRoot: t.TempDir(), WorktreePath: filepath.Join(t.TempDir(), "own")}
		git(t, rec.RepoRoot, "init", "-q", "-b", "main")
		git(t, rec.RepoRoot, "config", "user.email", "t@t")
		git(t, rec.RepoRoot, "config", "user.name", "t")
		write(t, rec.RepoRoot, "main.txt", "base\n")
		git(t, rec.RepoRoot, "add", ".")
		git(t, rec.RepoRoot, "commit", "-qm", "base")
		if err := CreateWorktree(t.Context(), rec.RepoRoot, rec.WorktreePath); err != nil {
			t.Fatal(err)
		}
		return rec
	}

	// Git tidies its index when asked for the state of the files and locks it
	// meanwhile. A commit the owner makes at that moment would fail.
	t.Run("looking does not touch the index", func(t *testing.T) {
		rec := setup(t)
		index := git(t, rec.WorktreePath, "rev-parse", "--path-format=absolute", "--git-path", "index")
		long := time.Now().Add(-time.Hour)
		if err := os.Chtimes(filepath.Join(rec.WorktreePath, "main.txt"), long, long); err != nil {
			t.Fatal(err)
		}
		before, err := os.ReadFile(index)
		if err != nil {
			t.Fatal(err)
		}
		if dirty, err := isGitDirty(t.Context(), rec.WorktreePath); err != nil || dirty {
			t.Fatalf("%v, %v", dirty, err)
		}
		if after, err := os.ReadFile(index); err != nil || !bytes.Equal(before, after) {
			t.Fatalf("the index was written: %v", err)
		}
	})
	t.Run("a new file with a Chinese name", func(t *testing.T) {
		rec := setup(t)
		write(t, rec.WorktreePath, "说明 一.md", "一\n")
		if diff, err := DiffWorktree(t.Context(), rec); err != nil || len(diff.Files) != 1 || diff.Files[0].Path != "说明 一.md" {
			t.Fatalf("sees %+v, %v", diff.Files, err)
		}
		if res, err := MergeWorktree(t.Context(), rec, false, ""); err != nil || !slices.Equal(res.Files, []string{"说明 一.md"}) {
			t.Fatalf("%+v, %v", res, err)
		}
		if b, _ := os.ReadFile(filepath.Join(rec.RepoRoot, "说明 一.md")); string(b) != "一\n" {
			t.Fatalf("holds %q", b)
		}
	})
	t.Run("commits nothing else holds", func(t *testing.T) {
		rec := setup(t)
		write(t, rec.WorktreePath, "main.txt", "done\n")
		git(t, rec.WorktreePath, "commit", "-qam", "work")
		if err := CleanWorktree(t.Context(), rec, false, ""); err == nil || !strings.Contains(err.Error(), "1 个提交") {
			t.Fatalf("cleaned away: %v", err)
		}
		git(t, rec.WorktreePath, "branch", "kept")
		if err := CleanWorktree(t.Context(), rec, false, ""); err != nil {
			t.Fatalf("a branch holds the commit: %v", err)
		}
	})
	t.Run("commits that cannot be counted", func(t *testing.T) {
		rec := setup(t)
		git(t, rec.WorktreePath, "commit", "-q", "--allow-empty", "-m", "one")
		one := git(t, rec.WorktreePath, "rev-parse", "HEAD")
		write(t, rec.WorktreePath, "main.txt", "done\n")
		git(t, rec.WorktreePath, "commit", "-qam", "two")
		object := filepath.Join(rec.RepoRoot, ".git", "objects", one[:2], one[2:])
		if err := os.Rename(object, object+".away"); err != nil {
			t.Fatal(err)
		}
		if res, err := MergeWorktree(t.Context(), rec, false, ""); err == nil || res.Cleaned || !isDir(rec.WorktreePath) {
			t.Fatalf("%+v, %v", res, err)
		}
	})
	t.Run("some go in, the rest does not fit", func(t *testing.T) {
		rec := setup(t)
		write(t, rec.WorktreePath, "new.txt", "new\n")
		git(t, rec.WorktreePath, "add", ".")
		git(t, rec.WorktreePath, "commit", "-qm", "work")
		write(t, rec.WorktreePath, "main.txt", "mine\n")
		write(t, rec.RepoRoot, "main.txt", "theirs\n")
		git(t, rec.RepoRoot, "commit", "-qam", "theirs")
		res, err := MergeWorktree(t.Context(), rec, false, "")
		if err != nil || !slices.Equal(res.Files, []string{"new.txt"}) || !slices.Equal(res.Left, []string{"main.txt"}) || res.Cleaned || !isDir(rec.WorktreePath) {
			t.Fatalf("%+v, %v", res, err)
		}
	})
	t.Run("all goes in, the directory stays", func(t *testing.T) {
		rec := setup(t)
		write(t, rec.WorktreePath, "main.txt", "done\n")
		git(t, rec.RepoRoot, "worktree", "lock", rec.WorktreePath)
		res, err := MergeWorktree(t.Context(), rec, false, "")
		if err != nil || !slices.Equal(res.Files, []string{"main.txt"}) || !strings.Contains(res.Problem, "git worktree lock") || res.Cleaned {
			t.Fatalf("%+v, %v", res, err)
		}
	})
}

// Alex asks a device for a directory before it sends work there. Sent anyway,
// the work ends with the reason and not as a broken executor.
func TestDeviceSaysWhetherADirectoryIsThere(t *testing.T) {
	_, h := connectStandIn(t, t.Context(), "exit 0")
	here := t.TempDir()
	file := filepath.Join(here, "notes.md")
	writeBytes(t, file, []byte("x"))
	for dir, want := range map[string]bool{here: true, file: false, filepath.Join(here, "gone"): false} {
		var got struct {
			Exists *bool `json:"exists"`
		}
		msg := h.reply(h.send(protocol.MethodNodeWorkdirInfo, map[string]string{"dir": dir}))
		if err := json.Unmarshal(msg.Result, &got); err != nil || got.Exists == nil || *got.Exists != want {
			t.Errorf("%s: %s %v", dir, msg.Result, err)
		}
	}
	t.Setenv("HOME", here)
	if err := os.Mkdir(filepath.Join(here, "app"), 0o700); err != nil {
		t.Fatal(err)
	}
	var home protocol.WorkdirInfo
	if err := json.Unmarshal(h.reply(h.send(protocol.MethodNodeWorkdirInfo, map[string]string{"dir": "~/app"})).Result, &home); err != nil || home.Missing() || !strings.HasSuffix(home.Dir, filepath.Join(filepath.Base(here), "app")) {
		t.Errorf("%+v %v", home, err)
	}
	h.send(protocol.MethodDispatchCommand, protocol.DispatchCommandParams{CommandID: "cmd_gone", SessionID: "ses", Harness: domain.HarnessCC, UserPrompt: "干活", CWD: filepath.Join(here, "gone")})
	end := h.wait("the end of the turn", func(m protocol.WireMessage) bool {
		return strings.Contains(string(m.Params), protocol.EventSessionError)
	})
	if got := string(end.Params); !strings.Contains(got, `"no_workdir"`) || !strings.Contains(got, "没有这个目录："+filepath.Join(here, "gone")) {
		t.Error(got)
	}
	h.send(protocol.MethodDispatchCommand, protocol.DispatchCommandParams{CommandID: "cmd_apart", SessionID: "ses-apart", Harness: domain.HarnessCC, UserPrompt: "干活", CWD: here, WorktreeMode: "auto"})
	end = h.wait("the end of the turn", func(m protocol.WireMessage) bool {
		return strings.Contains(string(m.Params), protocol.EventSessionError) && strings.Contains(string(m.Params), "ses-apart")
	})
	if got := string(end.Params); !strings.Contains(got, `"not_ready"`) || !strings.Contains(got, "这个目录不在 Git 里") {
		t.Error(got)
	}
}

// Two worktrees are one repository, which the root of each does not tell.
func TestDeviceSaysWhichWorktreesBelongTogether(t *testing.T) {
	repo, other := filepath.Join(t.TempDir(), "repo"), filepath.Join(t.TempDir(), "other")
	for _, args := range [][]string{{"init", "-q", repo}, {"-C", repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "x"}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	if err := CreateWorktree(t.Context(), repo, other); err != nil {
		t.Fatal(err)
	}
	look := func(dir string) protocol.WorkdirInfo {
		t.Helper()
		got, err := lookAtDir(t.Context())(protocol.WorkdirInfo{Dir: dir})
		if err != nil {
			t.Fatal(err)
		}
		return got.(protocol.WorkdirInfo)
	}
	a, b := look(repo), look(other)
	if a.Repository == "" || a.Repository != b.Repository || a.GitRoot == b.GitRoot {
		t.Fatalf("%+v %+v", a, b)
	}
	if _, err := gitRun(t.Context(), repo, "remote", "add", "origin", "https://example.org/team/app.git"); err != nil {
		t.Fatal(err)
	}
	writeBytes(t, filepath.Join(repo, "untracked"), []byte("local"))
	got, err := lookAtDir(t.Context())(protocol.WorkdirInfo{Dir: repo, Compare: true})
	if err != nil {
		t.Fatal(err)
	}
	state := got.(protocol.WorkdirInfo).Checkout
	if a.Checkout != nil || state == nil || state.Remote != "example.org/team/app" || !state.Dirty || state.Branch == "" || state.Head == "" {
		t.Fatalf("%+v", state)
	}
	if none := look(t.TempDir()); none.Repository != "" {
		t.Fatalf("%+v", none)
	}
}

// git status rewrites the index when files were only touched, and holds its lock
// for that. A commit made in the same moment then fails.
func TestLookingAtARepositoryDoesNotLockIt(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"commit", "-q", "--allow-empty", "-m", "base"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	file, index := filepath.Join(dir, "a"), filepath.Join(dir, ".git", "index")
	writeBytes(t, file, []byte("a"))
	if _, err := gitRun(t.Context(), dir, "add", "a"); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(file, time.Unix(1e9, 0), time.Unix(1e9, 0)); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(index)
	if err != nil {
		t.Fatal(err)
	}
	if dirty, err := isGitDirty(t.Context(), dir); err != nil || !dirty {
		t.Fatal(dirty, err)
	}
	if after, err := os.ReadFile(index); err != nil || !bytes.Equal(before, after) {
		t.Errorf("wrote to the repository: %v", err)
	}
}

func TestGitIsNotLookedUpEachTime(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("only on darwin: there another program stands in its place")
	}
	real := filepath.Join(t.TempDir(), "git")
	if err := testprog.WriteFile(real, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	was := appleGit
	t.Cleanup(func() { appleGit = was })
	appleGit = func() string { return real }
	is := func(want string) {
		t.Helper()
		if got := gitCommand(t.Context(), "version").Path; got != want {
			t.Errorf("runs %s, want %s", got, want)
		}
	}
	t.Setenv("PATH", "/usr/bin")
	is(real)
	_ = os.Remove(real) // the developer tools have moved
	is("/usr/bin/git")
	if out, err := exec.CommandContext(t.Context(), "/usr/bin/xcrun", "-f", "git").Output(); err == nil {
		appleGit = was
		is(strings.TrimSpace(string(out)))
	}
	mine := t.TempDir()
	if err := testprog.WriteFile(filepath.Join(mine, "git"), nil, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", mine+":/usr/bin") // the owner has one of his own
	is(filepath.Join(mine, "git"))
}
