package node

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type ownDir struct {
	t *testing.T
	WorktreeRecord
}

func (o ownDir) repo(script string) { o.t.Helper(); sh(o.t, o.RepoRoot, identity+script) }
func (o ownDir) own(script string)  { o.t.Helper(); sh(o.t, o.WorktreePath, identity+script) }

const identity = "export GIT_AUTHOR_NAME=t GIT_AUTHOR_EMAIL=t@t GIT_COMMITTER_NAME=t GIT_COMMITTER_EMAIL=t@t GIT_ALLOW_PROTOCOL=file; "

func newOwnDir(t *testing.T, first string) ownDir {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	o := ownDir{t, WorktreeRecord{SessionID: "ses", RepoRoot: filepath.Join(dir, "repo"), WorktreePath: filepath.Join(dir, "own")}}
	sh(t, dir, "git init -q -b main repo; git -C repo config user.name t; git -C repo config user.email t@t")
	o.repo("echo base > main.txt; printf '.env\\nout/\\n' > .gitignore; " + first + "\ngit add -A; git commit -qm base")
	if err := CreateWorktree(t.Context(), o.RepoRoot, o.WorktreePath); err != nil {
		t.Fatal(err)
	}
	return o
}

func said(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

const withSub = `git init -q -b main ../lib; (cd ../lib; echo lib > lib; git add lib; git commit -qm lib); git -c protocol.file.allow=always submodule --quiet add ../lib lib; `

// Whatever would be lost or left half done is refused before anything moves,
// in the repository and in the directory of the conversation.
func TestMergeRefusesWhatWouldBeLost(t *testing.T) {
	t.Parallel()
	const work = "echo done > main.txt; git commit -qam work; "
	for name, c := range map[string]struct{ first, own, repo, says string }{
		"an ignored file of the owner's":                  {own: "echo TOKEN=theirs > .env; git add -f .env; git commit -qm env", repo: "echo TOKEN=mine > .env", says: ".env"},
		"an ignored directory of the owner's":             {own: "echo x > out; git add -f out; git commit -qm out", repo: "mkdir out; echo mine > out/report", says: "out"},
		"a file where a directory is to be":               {own: "mkdir cache; echo x > cache/x; git add cache; git commit -qm cache", repo: "echo cache >> .git/info/exclude; echo mine > cache", says: "cache"},
		"an ignored file, by one not committed":           {own: "echo '!.env' >> .gitignore; echo TOKEN=theirs > .env", repo: "echo TOKEN=mine > .env", says: ".env"},
		"nobody would hold the commit":                    {own: work, repo: "git checkout -q --detach", says: "分支"},
		"the repository is in the middle of a rebase":     {first: conflicts, own: work, repo: "git rebase theirs >/dev/null 2>&1; true", says: "变基"},
		"the repository is in the middle of a merge":      {first: conflicts, own: work, repo: "git merge theirs >/dev/null 2>&1; git checkout -q HEAD -- . ; true", says: "合并"},
		"the directory is in the middle of a rebase":      {first: conflicts, own: "git rebase theirs >/dev/null 2>&1; true", says: "变基"},
		"commits of a repository inside":                  {first: withSub, own: "git -c protocol.file.allow=always submodule --quiet update --init; cd lib; echo more > lib; git commit -qam more; cd ..; git add lib; git commit -qm lib", says: "lib"},
		"edits in a repository inside":                    {first: withSub, own: "git -c protocol.file.allow=always submodule --quiet update --init; echo more > lib/lib; " + work, says: "lib"},
		"another repository made there":                   {own: "git init -q nested; cd nested; echo x > x; git add x; git commit -qm x", says: "nested"},
		"the owner has not committed yet, and hides that": {own: work, repo: "git config status.showUntrackedFiles no; echo mine > mine.txt", says: "没提交"},
		"what Git ignored, and nobody was asked about":    {own: work + "mkdir out; echo report > out/report.html", says: "out/"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := newOwnDir(t, c.first)
			o.own(c.own)
			o.repo(c.repo)
			repo, own := look(t, o.RepoRoot), look(t, o.WorktreePath)
			head, _ := gitRun(t.Context(), o.RepoRoot, "rev-parse", "HEAD")
			res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, "")
			if err == nil || !strings.Contains(err.Error(), c.says) || res.MergedCommit || res.Cleaned {
				t.Errorf("%+v, says %q, want %q", res, said(err), c.says)
			}
			wantOnly(t, nil, repo, look(t, o.RepoRoot), nil)
			if isDir(o.WorktreePath) {
				wantOnly(t, nil, own, look(t, o.WorktreePath), nil)
			} else {
				t.Error("the directory is gone")
			}
			if now, _ := gitRun(t.Context(), o.RepoRoot, "rev-parse", "HEAD"); now != head {
				t.Error("the repository has moved on")
			}
		})
	}
}

const conflicts = `git add -A; git commit -qm start; git checkout -qb theirs; echo theirs > main.txt; git commit -qam theirs; git checkout -q main; echo ours > main.txt; `

func TestMergeBringsOverAllThereIs(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ own, repo string }{
		"":                             {},
		"whatever a diff is like":      {repo: "git config diff.noprefix true; git config diff.context 0; git config status.showUntrackedFiles no"},
		"after the repository went on": {repo: "echo more > more.txt; git add more.txt; git commit -qm more"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := newOwnDir(t, "seq 1 20 > long.txt; printf 'a\\0b' > data.bin")
			o.repo(c.repo)
			o.own(`echo x > new.txt; git add new.txt; git commit -qm new
sed s/^9$/nine/ long.txt > x; mv x long.txt; printf 'a\0c' > data.bin; rm main.txt
ln -s long.txt link; ln -s nowhere dangling; echo key > key; chmod 600 key; echo run > run; chmod +x run; mkdir -p 'a b'; echo 一 > 'a b/说明.md'`)
			want := look(t, o.WorktreePath)
			res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, "")
			if err != nil || !res.MergedCommit || !res.AppliedPatch || !res.Cleaned || res.Problem != "" {
				t.Fatalf("%+v, %v", res, err)
			}
			got := look(t, o.RepoRoot)
			delete(got, "more.txt")
			wantOnly(t, nil, want, got, nil)
		})
	}
}

func TestMergeSaysHowFarItGot(t *testing.T) {
	t.Parallel()
	o := newOwnDir(t, "mkdir locked; echo a > locked/a; echo b > b")
	o.own("echo x > new.txt; git add new.txt; git commit -qm new; echo a2 > locked/a; echo b2 > b")
	o.repo("chmod 555 locked")
	locked := filepath.Join(o.RepoRoot, "locked")
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) }) // #nosec G302 -- to remove it
	res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, "")
	if err == nil || !res.MergedCommit || res.Cleaned || !strings.Contains(err.Error(), "提交已经合入") || !isDir(o.WorktreePath) {
		t.Fatalf("%+v, %v", res, err)
	}

	// Two that do not go together leave the repository as it was.
	o = newOwnDir(t, "")
	o.own("echo theirs > main.txt; git commit -qam theirs")
	o.repo("echo ours > main.txt; git commit -qam ours")
	before := look(t, o.RepoRoot)
	res, err = MergeWorktree(t.Context(), o.WorktreeRecord, false, "")
	if err == nil || res.MergedCommit || !strings.Contains(err.Error(), "主仓库没有动") {
		t.Fatalf("%+v, %v", res, err)
	}
	wantOnly(t, nil, before, look(t, o.RepoRoot), nil)
}

// What Git ignores goes with the directory only once the owner has seen the list.
func TestIgnoredFilesGoOnlyWhenAgreed(t *testing.T) {
	t.Parallel()
	for _, merge := range []bool{true, false} {
		o := newOwnDir(t, "")
		o.own("mkdir out; echo report > out/report.html; echo K=1 > .env")
		drop := func(agreed string) error {
			if merge {
				_, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, agreed)
				return err
			}
			return CleanWorktree(t.Context(), o.WorktreeRecord, false, agreed)
		}
		if err := drop(""); err == nil || !strings.Contains(err.Error(), "out/") || !strings.Contains(err.Error(), ".env") {
			t.Fatalf("merge %v: %v", merge, err)
		}
		diff := WorktreeDiff{WorktreePath: o.WorktreePath}
		if err := diff.AddIgnored(t.Context()); err != nil || !slices.Equal(diff.Ignored, []string{".env", "out/"}) || diff.IgnoredKey == "" {
			t.Fatalf("lists %q %q %v", diff.Ignored, diff.IgnoredKey, err)
		}
		o.own("mkdir out2; echo /out2 >> $(git rev-parse --git-path info/exclude); echo x > out2/x")
		if err := drop(diff.IgnoredKey); err == nil || !strings.Contains(err.Error(), "out2") || !isDir(o.WorktreePath) {
			t.Fatalf("merge %v: %v", merge, err)
		}
		if merge { // or keep the directory
			if res, err := MergeWorktree(t.Context(), o.WorktreeRecord, true, ""); err != nil || res.Cleaned || !isDir(o.WorktreePath) {
				t.Fatalf("%+v %v", res, err)
			}
		}
		if err := diff.AddIgnored(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := drop(diff.IgnoredKey); err != nil || isDir(o.WorktreePath) {
			t.Fatalf("merge %v: %v", merge, err)
		}
	}
}

func TestCleanRefusesWhatWouldBeLost(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ first, own, says string }{
		"a new file the owner has Git not show": {own: "git config status.showUntrackedFiles no; echo x > new.txt", says: "没提交"},
		"a rebase half done":                    {first: conflicts, own: "git rebase theirs >/dev/null 2>&1; git checkout -q HEAD -- .; true", says: "变基"},
		"commits of a repository inside":        {first: withSub, own: "git -c protocol.file.allow=always submodule --quiet update --init; cd lib; git switch -qc mine; echo more > lib; git commit -qam more; git checkout -q --detach HEAD^", says: "lib"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := newOwnDir(t, c.first)
			o.own(c.own)
			if err := CleanWorktree(t.Context(), o.WorktreeRecord, false, ""); err == nil || !strings.Contains(err.Error(), c.says) || !isDir(o.WorktreePath) {
				t.Fatalf("says %q, want %q", said(err), c.says)
			}
			if err := CleanWorktree(t.Context(), o.WorktreeRecord, true, ""); err != nil {
				t.Fatal(err)
			}
		})
	}
	// Commits that are elsewhere too keep nothing back.
	o := newOwnDir(t, withSub)
	o.own("git -c protocol.file.allow=always submodule --quiet update --init")
	if err := CleanWorktree(t.Context(), o.WorktreeRecord, false, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(o.WorktreePath); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}
