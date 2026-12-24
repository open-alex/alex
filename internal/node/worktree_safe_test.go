package node

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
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

// In the middle of something, or when more would go than he has been told, nothing
// moves, in the repository and in the directory of the conversation.
func TestMergeRefusesWhatWouldBeLost(t *testing.T) {
	t.Parallel()
	const work = "echo done > main.txt; git commit -qam work; "
	for name, c := range map[string]struct{ first, own, repo, says string }{
		"the repository is in the middle of a rebase":  {first: conflicts, own: work, repo: "git rebase theirs >/dev/null 2>&1; true", says: "变基"},
		"the repository is in the middle of a merge":   {first: conflicts, own: work, repo: "git merge theirs >/dev/null 2>&1; git checkout -q HEAD -- . ; true", says: "合并"},
		"the directory is in the middle of a rebase":   {first: conflicts, own: "git rebase theirs >/dev/null 2>&1; true", says: "变基"},
		"what Git ignored, and nobody was asked about": {own: work + "mkdir out; echo report > out/report.html", says: "out/"},
		"a file of the owner's is to go":               {first: "echo x > old.txt", own: work + "git rm -q old.txt", says: "old.txt"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := newOwnDir(t, c.first)
			o.own(c.own)
			o.repo(c.repo)
			repo, own := look(t, o.RepoRoot), look(t, o.WorktreePath)
			head, _ := gitRun(t.Context(), o.RepoRoot, "rev-parse", "HEAD")
			res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, "")
			if err == nil || !strings.Contains(err.Error(), c.says) || len(res.Files) > 0 || res.Cleaned {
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

// What does not go is named, with the reason. The rest goes, the owner's files are
// what they were, and the directory of the conversation stays as it is.
func TestMergeLeavesWhatDoesNotGo(t *testing.T) {
	t.Parallel()
	const work = "echo done > main.txt; git commit -qam work; "
	const main = "main.txt"
	for name, c := range map[string]struct{ first, own, repo, left, why, goes string }{
		"an ignored file of the owner's":                  {own: "echo TOKEN=theirs > .env; git add -f .env; git commit -qm env", repo: "echo TOKEN=mine > .env", left: ".env", why: "另外的文件"},
		"an ignored directory of the owner's":             {own: "echo x > out; git add -f out; git commit -qm out", repo: "mkdir out; echo mine > out/report", left: "out", why: "另外的文件或目录"},
		"a file where a directory is to be":               {own: "mkdir cache; echo x > cache/x; git add cache; git commit -qm cache", repo: "echo cache >> .git/info/exclude; echo mine > cache", left: "cache/x", why: "换成了别的"},
		"an ignored file, by one not committed":           {own: "echo '!.env' >> .gitignore; echo TOKEN=theirs > .env", repo: "echo TOKEN=mine > .env", left: ".env", why: "另外的文件", goes: ".gitignore"},
		"commits of a repository inside":                  {first: withSub, own: "git -c protocol.file.allow=always submodule --quiet update --init; cd lib; echo more > lib; git commit -qam more; cd ..; git add lib; git commit -qm lib; " + work, left: "lib", why: "另一个仓库", goes: main},
		"another repository made there":                   {own: "git init -q nested; cd nested; echo x > x; git add x; git commit -qm x; cd ..; " + work, left: "nested/", why: "另一个仓库", goes: main},
		"and it has no commit yet":                        {own: "git init -q nested; echo x > nested/x; " + work, left: "nested/", why: "另一个仓库", goes: main},
		"a directory of his is one by now":                {first: "mkdir d; echo a > d/a; ", own: "(cd d; git init -q; echo x >> a; git add a; git commit -qm x); " + work, left: "d/", why: "另一个仓库", goes: "d/a main.txt"},
		"and what he had there is gone":                   {first: "mkdir d; echo a > d/a; ", own: "cd d; git init -q; git add a; git commit -qm x; mv a .env; git add -A; git commit -qm y; cd ..; " + work, left: "d/", why: "另一个仓库", goes: "d/a main.txt"},
		"a file in the place of a repository inside":      {first: withSub, own: "echo x > lib/x; " + work, left: "lib/x", why: "另一个仓库", goes: main},
		"an edit of the owner's Git takes no notice of":   {own: work + "echo x > new.txt", repo: "git update-index --assume-unchanged main.txt; echo mine > main.txt", left: main, why: "同一处", goes: "new.txt"},
		"one he has Git leave out":                        {own: work + "echo x > new.txt", repo: "git update-index --skip-worktree main.txt; echo mine > main.txt", left: main, why: "同一处", goes: "new.txt"},
		"he has thrown it away":                           {own: work, repo: "git rm -q main.txt", left: main, why: "已经没有这个文件"},
		"he has changed what is to go":                    {own: "git rm -q main.txt; echo x > new.txt", repo: "echo mine > main.txt", left: main, why: "同一处", goes: "new.txt"},
		"the new name is taken":                           {own: "git mv main.txt second.txt; echo x > new.txt", repo: "echo mine > second.txt", left: "second.txt", why: "另外的文件", goes: "new.txt"},
		"a directory for a file, and the directory stays": {first: "mkdir d; echo a > d/a; echo b > d/b", own: "git rm -rq d; echo x > d; echo x > new.txt", repo: "echo mine > d/mine", left: "d", why: "另外的文件或目录", goes: "new.txt"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := newOwnDir(t, c.first)
			o.own(c.own)
			o.repo(c.repo)
			repo, own := look(t, o.RepoRoot), look(t, o.WorktreePath)
			head, _ := gitRun(t.Context(), o.RepoRoot, "rev-parse", "HEAD")
			diff, err := DiffWorktree(t.Context(), o.WorktreeRecord)
			if err != nil || !slices.Contains(diff.Clash, c.left) || !strings.Contains(diff.Why[c.left], c.why) {
				t.Errorf("announces %q %q, %v", diff.Clash, diff.Why, err)
			}
			res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, diff.Key)
			if err != nil || res.Cleaned || !slices.Equal(res.Left, diff.Clash) || strings.Join(res.Files, " ") != c.goes {
				t.Errorf("%+v, %v", res, err)
			}
			if c.goes != "" {
				now := look(t, o.RepoRoot)
				maps.DeleteFunc(now, func(name, is string) bool {
					return is == "empty directory" && isDir(filepath.Join(o.WorktreePath, name))
				})
				wantOnly(t, own, repo, now, strings.Fields(c.goes))
			} else {
				wantOnly(t, nil, repo, look(t, o.RepoRoot), nil)
			}
			wantOnly(t, nil, own, look(t, o.WorktreePath), nil)
			if now, _ := gitRun(t.Context(), o.RepoRoot, "rev-parse", "HEAD"); now != head {
				t.Error("the repository has moved on")
			}
		})
	}
	// All of it goes, and still something is nowhere else.
	for name, edit := range map[string]string{"an edit": "echo more > lib", "one Git takes no notice of": "git update-index --assume-unchanged lib; echo more > lib"} {
		t.Run(name+" in a repository inside", func(t *testing.T) {
			t.Parallel()
			o := newOwnDir(t, withSub)
			o.own("git -c protocol.file.allow=always submodule --quiet update --init; cd lib; " + edit + "; cd ..; " + work)
			own := look(t, o.WorktreePath)
			res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, "")
			if err != nil || res.Cleaned || len(res.Left) > 0 || !slices.Equal(res.Files, []string{main}) || !strings.Contains(res.Problem, "lib") {
				t.Errorf("%+v, %v", res, err)
			}
			wantOnly(t, nil, own, look(t, o.WorktreePath), nil)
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
		"what Git was told to take no notice of, and nobody changed": {own: "git update-index --assume-unchanged .gitignore; git update-index --skip-worktree new.txt; touch new.txt"},
		"what Git was told to take no notice of":                     {own: "git update-index --assume-unchanged .gitignore; git update-index --skip-worktree new.txt; echo '# more' >> .gitignore; echo more > new.txt"},
		"nobody would hold a commit":                                 {repo: "git checkout -q --detach"},
		"with something of the owner's not committed":                {repo: "echo more > more.txt; git config status.showUntrackedFiles no"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := newOwnDir(t, "seq 1 20 > long.txt; printf 'a\\0b' > data.bin")
			o.repo(c.repo)
			o.own(`echo x > new.txt; git add new.txt; git commit -qm new
sed s/^9$/nine/ long.txt > x; mv x long.txt; printf 'a\0c' > data.bin; rm main.txt
ln -s long.txt link; ln -s nowhere dangling; echo key > key; chmod 600 key; echo run > run; chmod +x run; mkdir -p 'a b'; echo 一 > 'a b/说明.md'` + "\n" + c.own)
			want := look(t, o.WorktreePath)
			log, _ := gitRun(t.Context(), o.RepoRoot, "log", "--format=%H")
			diff, err := DiffWorktree(t.Context(), o.WorktreeRecord)
			if err != nil || !slices.Equal(diff.Less, []string{"main.txt"}) || diff.AheadCommits != 1 {
				t.Fatalf("announces %q and %d commits, %v", diff.Less, diff.AheadCommits, err)
			}
			res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, diff.Key)
			if err != nil || !res.Cleaned || res.Problem != "" || res.Commits != 1 || !slices.Equal(res.Less, []string{"main.txt"}) {
				t.Fatalf("%+v, %v", res, err)
			}
			if b, err := os.ReadFile(filepath.Join(res.Aside, "main.txt")); string(b) != "base\n" {
				t.Errorf("what he had of it is not kept: %q %v", b, err)
			}
			got := look(t, o.RepoRoot)
			delete(got, "more.txt")
			wantOnly(t, nil, want, got, nil)
			staged, _ := gitRun(t.Context(), o.RepoRoot, "diff", "--cached", "--name-only")
			if now, _ := gitRun(t.Context(), o.RepoRoot, "log", "--format=%H"); now != log || staged != "" {
				t.Errorf("committed for him, or staged %q", staged)
			}
		})
	}
}

// A filter may keep something from Git, such as what a notebook has printed. It
// comes along with a file that has changed for Git too, and otherwise it is told
// of and the directory stays.
const strips = `git config filter.strip.clean 'sed /^out:/d'; git config filter.strip.smudge cat; `

func TestMergeKeepsWhatAFilterTakesOut(t *testing.T) {
	t.Parallel()
	const tracked = strips + "echo '*.ipynb filter=strip' > .gitattributes; echo code > a.ipynb; "
	for name, c := range map[string]struct{ first, own, file, merged string }{
		"nothing else has changed": {own: "echo out: 1 >> a.ipynb", merged: "code\n"},
		"and Git has seen it":      {own: "echo out: 1 >> a.ipynb; git add a.ipynb", merged: "code\n"},
		"the code has changed too": {own: "printf 'more\nout: 1\n' >> a.ipynb", merged: "code\nmore\nout: 1\n"},
		"it is committed":          {own: "printf 'more\nout: 1\n' >> a.ipynb; git commit -qam more", merged: "code\nmore\nout: 1\n"},
		"the file is new":          {own: "mkdir 'a b'; printf 'new\nout: 1\n' > 'a b/新.ipynb'", file: "a b/新.ipynb", merged: "new\nout: 1\n"},
		"the rule is not in a commit": {first: strips + "echo '*.ipynb filter=strip' > .git/info/attributes; echo code > a.ipynb; ",
			own: "echo out: 1 >> a.ipynb; git add a.ipynb", merged: "code\n"},
		"in a repository inside": {first: withSub, own: "git -c protocol.file.allow=always submodule --quiet update --init; cd lib; " + strips +
			"echo 'lib filter=strip' > $(git rev-parse --git-path info/attributes); echo out: 1 >> lib; git add lib", file: "lib/lib", merged: "lib\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o, file := newOwnDir(t, cmp.Or(c.first, tracked)), cmp.Or(c.file, "a.ipynb")
			o.own(c.own)
			own := look(t, o.WorktreePath)
			text, _ := os.ReadFile(filepath.Join(o.WorktreePath, file))
			all := string(text) == c.merged
			res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, "")
			if err != nil || res.Cleaned != all || strings.Contains(res.Problem, file) == all {
				t.Errorf("%+v, %v", res, err)
			}
			if got, _ := os.ReadFile(filepath.Join(o.RepoRoot, file)); string(got) != c.merged {
				t.Errorf("the repository has %q", got)
			}
			if all {
				return
			}
			err = CleanWorktree(t.Context(), o.WorktreeRecord, false, "")
			if err == nil || !strings.Contains(err.Error(), file) {
				t.Errorf("a clean-up says %q", said(err))
			}
			if !isDir(o.WorktreePath) {
				t.Fatal("the directory is gone")
			}
			wantOnly(t, nil, own, look(t, o.WorktreePath), nil)
			var diff WorktreeDiff
			diff.WorktreePath, diff.RepoRoot = o.WorktreePath, o.RepoRoot
			if err := diff.AddLosses(t.Context()); err != nil || !strings.Contains(strings.Join(diff.Losses, "\n"), file) {
				t.Errorf("lists %q, %v", diff.Losses, err)
			}
			at := filepath.Join(o.WorktreePath, file)
			sh(t, filepath.Dir(at), "echo out: 2 >> "+filepath.Base(at)+"; git add "+filepath.Base(at))
			if err := CleanWorktree(t.Context(), o.WorktreeRecord, true, diff.LossesKey); err == nil || !isDir(o.WorktreePath) {
				t.Error("more has come since he was shown the list, and went with it")
			}
			if err := errors.Join(diff.AddLosses(t.Context()), CleanWorktree(t.Context(), o.WorktreeRecord, true, diff.LossesKey)); err != nil || isDir(o.WorktreePath) {
				t.Errorf("by force: %v", err)
			}
		})
	}
}

// Git goes by the time of a file it has read, so nothing shows any more what
// the filter took out, once there is no filter.
func TestMergeKeepsWhatAFilterTookOutBefore(t *testing.T) {
	t.Parallel()
	for change, c := range map[string]struct{ file, text string }{
		"what it printed":          {file: "a.ipynb", text: "code\nout: 1\n"},
		"the code and what it did": {file: "a.ipynb", text: "code\nmore\nout: 1\n"},
		"a new file":               {file: "新.ipynb", text: "new\nout: 1\n"},
	} {
		for seen, add := range map[string]string{"staged": "git add -A; ", "committed": "git add -A; git commit -q --allow-empty -m work; "} {
			for off, without := range map[string]string{"the filter is off": "git config --remove-section filter.strip", "the rule is gone": "echo > .gitattributes; git add .gitattributes; git commit -qm rule"} {
				for next, merge := range map[string]bool{"merged again": true, "cleaned up": false} {
					t.Run(strings.Join([]string{change, seen, off, next}, ", "), func(t *testing.T) {
						t.Parallel()
						o := newOwnDir(t, strips+"echo '*.ipynb filter=strip' > .gitattributes; echo code > a.ipynb; ")
						o.own("printf '" + c.text + "' > " + c.file + "; sleep 1.2; " + add)
						if res, err := MergeWorktree(t.Context(), o.WorktreeRecord, true, ""); err != nil || len(res.Left) > 0 {
							t.Fatalf("%+v, %v", res, err)
						}
						o.repo("git add -A; git commit -q --allow-empty -m merged; rm *.ipynb; git checkout -q .") // what it printed is not there any more
						o.own(without)
						res, err := WorktreeMergeResult{}, error(nil)
						if merge {
							res, err = MergeWorktree(t.Context(), o.WorktreeRecord, false, "")
						} else {
							err = CleanWorktree(t.Context(), o.WorktreeRecord, false, "")
						}
						got, _ := os.ReadFile(filepath.Join(o.WorktreePath, c.file))
						if string(got) != c.text {
							t.Errorf("%+v, %v; what is left is %q", res, err, got)
						} else if !strings.Contains(res.Problem+said(err)+strings.Join(res.Left, " "), c.file) {
							t.Errorf("%+v, %v; does not say what it is about", res, err)
						}
					})
				}
			}
		}
	}
}

// The rules are not checked out, and Git goes by the ones in its index then.
const (
	rulesAway = "mkdir in; echo code > in/a.ipynb; git add -A; git commit -qm start; git sparse-checkout set --no-cone '/in/*'; echo x > in/x; "
	outputIn  = "test ! -e .gitattributes; echo out: 1 >> in/a.ipynb; "
	stage     = `git update-index --cacheinfo "100644,$(printf '%s\n' "$rules" | git hash-object -w --stdin),.gitattributes"; git update-index --skip-worktree .gitattributes; `
)

func TestFiltersWithTheirRulesNotCheckedOut(t *testing.T) {
	t.Parallel()
	const outputLost = "被仓库的过滤器去掉、没存进 Git 的内容：in/a.ipynb"
	for name, c := range map[string]struct{ first, own, says, only string }{
		"output, and nothing else":        {first: strips + "echo '*.ipynb filter=strip' > .gitattributes; " + rulesAway, own: outputIn, says: outputLost},
		"the code has changed too":        {first: strips + "echo '*.ipynb filter=strip' > .gitattributes; " + rulesAway, own: outputIn + "echo more >> in/a.ipynb"},
		"Git has seen it":                 {first: strips + "echo '*.ipynb filter=strip' > .gitattributes; " + rulesAway, own: outputIn + "git add in/a.ipynb", says: outputLost},
		"what the filter gives back":      {first: lfs + rulesAway, own: "test ! -e .gitattributes; printf 'a\\0c' > in/a.bin; git add in/a.bin; git commit -qm more; printf 'b\\0d' > in/b.bin"},
		"new rules, staged only":          {first: strips + "echo '*.txt -text' > .gitattributes; " + rulesAway, own: "rules='*.ipynb filter=strip'; " + stage + outputIn, only: ".gitattributes"},
		"new rules, further down":         {first: strips + "echo '*.txt -text' > .gitattributes; " + rulesAway, own: "echo '*.ipynb filter=strip' > in/.gitattributes; " + outputIn, says: outputLost},
		"rules further down that lift it": {first: strips + "echo '*.ipynb filter=strip' > .gitattributes; " + rulesAway, own: "echo '*.ipynb -filter' > in/.gitattributes; " + outputIn},
		"the rules cannot be read": {first: strips + "echo '*.ipynb filter=strip' > .gitattributes; " + rulesAway,
			own: outputIn + `rules=$(git rev-parse :.gitattributes); rm -f "$(git rev-parse --git-path objects)/$(echo $rules | cut -c1-2)/$(echo $rules | cut -c3-)"`, says: "可能还有别的，没能看全（.gitattributes 读不到，看不出过滤器去掉了什么）"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := newOwnDir(t, c.first)
			o.own("set -e; " + c.own)
			diff := WorktreeDiff{WorktreePath: o.WorktreePath, RepoRoot: o.RepoRoot}
			err := diff.AddLosses(t.Context())
			if said := strings.Join(slices.DeleteFunc(diff.Losses, func(s string) bool { return !strings.Contains(s, "过滤器") }), "\n"); err != nil || said != c.says {
				t.Errorf("lists %q, %v", said, err)
			}
			want := look(t, filepath.Join(o.WorktreePath, "in"))
			res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, "")
			if stays := c.says != ""; c.only != "" {
				if err != nil || res.Cleaned || !slices.Equal(res.Left, []string{c.only}) || res.Why[c.only] != reasons[onlyInGit] {
					t.Errorf("%+v, %v", res, err)
				}
			} else if res.Cleaned == stays || isDir(o.WorktreePath) != stays || (err != nil || res.Problem != "") != stays {
				t.Errorf("%+v, %v", res, err)
			}
			if c.says == "" {
				wantOnly(t, nil, want, look(t, filepath.Join(o.RepoRoot, "in")), nil)
			}
		})
	}
}

// Rules that are not checked out, on either side, make nothing else of a file.
func TestMergeWithRulesNotCheckedOut(t *testing.T) {
	t.Parallel()
	const file, commit, unruled = "printf 'b\\0d' > in/b.bin; ", "git add -A; git commit -qm more; ", "rm .gitattributes a.bin b.bin; "
	const directories = "mkdir in far; echo x > in/x; echo '*.bin filter=lfs -text' > far/.gitattributes; git add -A; git commit -qm start; git sparse-checkout set in; echo x > x; "
	for name, c := range map[string]struct{ first, own, repo, file string }{
		"by a pattern":                {first: lfs + rulesAway, own: file},
		"by directory":                {first: lfs + unruled + directories, own: "git sparse-checkout add far; printf 'b\\0d' > far/b.bin", file: "far/b.bin"},
		"by hand":                     {first: lfs + "mkdir in; ", own: "mkdir in; " + file, repo: "git update-index --skip-worktree .gitattributes; rm .gitattributes"},
		"there are commits as well":   {first: lfs + rulesAway, own: "echo x > in/more; " + commit + file},
		"the commits bring them":      {first: lfs + unruled + rulesAway, own: "echo '*.bin filter=lfs -text' > .gitattributes; git add --sparse .gitattributes; git commit -qm rules; " + file},
		"they are for something else": {first: "mkdir far; echo '*.bin filter=lfs' > far/.gitattributes; " + rulesAway, own: file},
		"nothing but commits":         {first: lfs + rulesAway, own: file + commit},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := newOwnDir(t, c.first)
			o.own("set -e; " + c.own)
			o.repo(c.repo)
			want := look(t, o.WorktreePath)
			res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, "")
			if err != nil || !res.Cleaned {
				t.Fatalf("%+v, %v", res, err)
			}
			if name := cmp.Or(c.file, "in/b.bin"); want[name] == "" || look(t, o.RepoRoot)[name] != want[name] {
				t.Fatalf("the owner has %q of %q", look(t, o.RepoRoot)[name], want[name])
			}
		})
	}
}

// anotherGit has every call of Git go through a script first.
func anotherGit(t *testing.T, first string) {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\n"+first+"\nexec "+git+" \"$@\"\n"), 0o755); err != nil { // #nosec G306 -- a program
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
}

// A Git that cannot be told of rules that are not checked out does not know what is lost.
func TestGitTooOldForRulesNotCheckedOut(t *testing.T) {
	anotherGit(t, `case " $* " in *" --attr-source="*) echo "unknown option: --attr-source" >&2; exit 129 ;; esac`)
	const tooOld = ".gitattributes 没有检出，要 Git 2.41 以上才看得出过滤器去掉了什么"
	for name, c := range map[string]struct{ first, own string }{
		"output":                     {strips + "echo '*.ipynb filter=strip' > .gitattributes; " + rulesAway, outputIn},
		"what the filter gives back": {lfs + rulesAway, "printf 'b\\0d' > in/b.bin"},
	} {
		t.Run(name, func(t *testing.T) {
			o := newOwnDir(t, c.first)
			o.own(c.own)
			diff := WorktreeDiff{WorktreePath: o.WorktreePath, RepoRoot: o.RepoRoot}
			if err := diff.AddLosses(t.Context()); err != nil || !slices.Contains(diff.Losses, "可能还有别的，没能看全（"+tooOld+"）") {
				t.Errorf("lists %q, %v", diff.Losses, err)
			}
			before := look(t, o.WorktreePath)
			if err := CleanWorktree(t.Context(), o.WorktreeRecord, false, ""); err == nil || !strings.Contains(err.Error(), tooOld) {
				t.Errorf("cleans up: %v", err)
			}
			if res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, ""); res.Cleaned || !strings.Contains(res.Problem+said(err), tooOld) {
				t.Errorf("%+v, %v", res, err)
			}
			wantOnly(t, nil, before, look(t, o.WorktreePath), nil)
		})
	}
}

// partialClone has only the files that are checked out, and tells which Git could
// still fetch.
func partialClone(t *testing.T) (o ownDir, away func() []string) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sh(t, dir, identity+`git init -q -b main origin; cd origin; git config uploadpack.allowFilter true; git config uploadpack.allowAnySHA1InWant true
echo base > main.txt; mkdir far; for i in 1 2 3 4 5 6; do echo $i > far/$i; done; git add -A; git commit -qm base; cd ..
git clone -q --filter=blob:none --sparse "file://$PWD/origin" repo; git -C repo config user.name t; git -C repo config user.email t@t`)
	o = ownDir{t, WorktreeRecord{SessionID: "ses", RepoRoot: filepath.Join(dir, "repo"), WorktreePath: filepath.Join(dir, "own")}}
	return o, func() (names []string) {
		t.Helper()
		list, err := gitRun(t.Context(), o.RepoRoot, "rev-list", "--objects", "--all", "--missing=print")
		if err != nil {
			t.Fatal(err)
		}
		for line := range strings.Lines(list) {
			if strings.HasPrefix(line, "?") {
				names = append(names, strings.TrimSpace(line))
			}
		}
		return names
	}
}

// In a partial clone Git has only the files that are checked out, and fetches the
// others one by one as soon as it is asked about them.
func TestFilesThatWereNeverFetchedStayAway(t *testing.T) {
	t.Parallel()
	for _, reachable := range []bool{true, false} {
		t.Run(fmt.Sprintf("the remote can be reached: %v", reachable), func(t *testing.T) {
			t.Parallel()
			o, away := partialClone(t)
			dir := filepath.Dir(o.RepoRoot)
			for _, merge := range []bool{true, false} {
				if err := CreateWorktree(t.Context(), o.RepoRoot, o.WorktreePath); err != nil {
					t.Fatal(err)
				}
				if !reachable {
					sh(t, dir, "mv origin gone")
				}
				diff := WorktreeDiff{WorktreePath: o.WorktreePath, RepoRoot: o.RepoRoot}
				if err := diff.AddLosses(t.Context()); err != nil || len(diff.Losses) > 0 {
					t.Errorf("lists %q, %v", diff.Losses, err)
				}
				if merge {
					o.own("echo done > main.txt; git commit -qam done; echo x > new.txt")
					if res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, ""); err != nil || !res.Cleaned || res.Problem != "" {
						t.Errorf("%+v, %v", res, err)
					}
				} else if err := CleanWorktree(t.Context(), o.WorktreeRecord, false, ""); err != nil {
					t.Error(err)
				}
				if got := away(); len(got) != 6 {
					t.Errorf("only %d of 6 are still away", len(got))
				}
				if !reachable {
					sh(t, dir, "mv gone origin")
				}
			}
			// What Git had of a file is not there either, so nobody can tell what is missing from it.
			if err := CreateWorktree(t.Context(), o.RepoRoot, o.WorktreePath); err != nil {
				t.Fatal(err)
			}
			o.own(strips + `echo '*.ipynb filter=strip' > $(git rev-parse --git-path info/attributes); printf 'code\nout: 1\n' > a.ipynb; git add a.ipynb
blob=$(git rev-parse :a.ipynb); rm -f "$(git rev-parse --git-path objects)/$(echo $blob | cut -c1-2)/$(echo $blob | cut -c3-)"`)
			diff := WorktreeDiff{WorktreePath: o.WorktreePath, RepoRoot: o.RepoRoot}
			if err := diff.AddLosses(t.Context()); err != nil || !slices.Contains(diff.Losses, "还没放回的改动：a.ipynb") {
				t.Errorf("lists %q, %v", diff.Losses, err)
			}
		})
	}
}

// Either of these alone keeps the files away.
func TestNothingIsAskedOfFilesNeverFetched(t *testing.T) {
	for name, c := range map[string]struct{ git, own string }{
		"a Git before 2.45 fetches whatever it is asked about": {git: "unset GIT_NO_LAZY_FETCH"},
		"a file here is like one of them":                      {own: `echo 1 > one; git add one; blob=$(git rev-parse :one); rm -f "$(git rev-parse --git-path objects)/$(echo $blob | cut -c1-2)/$(echo $blob | cut -c3-)"`},
	} {
		t.Run(name, func(t *testing.T) {
			anotherGit(t, c.git)
			o, away := partialClone(t)
			if err := CreateWorktree(t.Context(), o.RepoRoot, o.WorktreePath); err != nil {
				t.Fatal(err)
			}
			o.own(c.own)
			if only, err := (gitDir{root: o.WorktreePath}).stripped(t.Context(), o.RepoRoot); err != nil || len(only) > 0 {
				t.Errorf("finds %q, %v", only, err)
			}
			if got := away(); len(got) != 6 {
				t.Errorf("only %d of 6 are still away", len(got))
			}
		})
	}
}

// Looking at a file must not touch what Git has in there, or it would seem that
// somebody else did.
func TestCleanByForceWithOutputInARepositoryInside(t *testing.T) {
	t.Parallel()
	o := newOwnDir(t, withSub)
	o.own("git -c protocol.file.allow=always submodule --quiet update --init; cd lib; " + strips + "echo 'lib filter=strip' > $(git rev-parse --git-path info/attributes); echo out: 1 >> lib")
	diff := WorktreeDiff{WorktreePath: o.WorktreePath, RepoRoot: o.RepoRoot}
	if err := errors.Join(diff.AddLosses(t.Context()), CleanWorktree(t.Context(), o.WorktreeRecord, true, diff.LossesKey)); err != nil || isDir(o.WorktreePath) {
		t.Errorf("lists %q, %v", diff.Losses, err)
	}
	if !strings.Contains(strings.Join(diff.Losses, "\n"), "lib/lib") {
		t.Errorf("lists %q", diff.Losses)
	}
}

// lfs keeps what a file holds in a place of its own, as Git LFS does.
const lfs = `mkdir ../store; at=$(cd ../store; pwd)
cat > ../clean <<END
#!/bin/sh
cat > "$at/new.\$\$"
if [ "\$(head -c 8 "$at/new.\$\$")" = "pointer " ]; then cat "$at/new.\$\$"; exit; fi
h=\$(git hash-object --no-filters "$at/new.\$\$"); mv "$at/new.\$\$" "$at/\$h"; echo pointer \$h
END
printf '#!/bin/sh\nread -r _ h; cat "%s/$h"\n' "$at" > ../smudge; chmod +x ../clean ../smudge
git config filter.lfs.clean "$at/../clean"; git config filter.lfs.smudge "$at/../smudge"; git config filter.lfs.required true
echo '*.bin filter=lfs -text' > .gitattributes; printf 'a\0b' > a.bin; printf 'b\0b' > b.bin; `

// Others give it all back, as Git LFS does, or have nothing to take out.
func TestMergeLetsGoOfWhatAFilterGivesBack(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ first, own, repo string }{
		"stored elsewhere":                     {first: lfs, own: "printf 'a\\0c' > a.bin; git commit -qam more; printf 'b\\0c' > b.bin; printf 'c\\0c' > 'c c.bin'; ln -s a.bin l.bin"},
		"and the owner has another one by now": {first: lfs, own: "echo more > main.txt", repo: "printf 'a\\0d' > a.bin; git commit -qam mine"},
		"and only the pointer was fetched":     {first: lfs, own: "git config filter.lfs.smudge false; git show :a.bin > a.bin; git add a.bin; echo more > main.txt", repo: "printf 'a\\0d' > a.bin; git commit -qam mine"},
		"nothing to take out":                  {first: strips + "echo '*.ipynb filter=strip' > .gitattributes; echo code > a.ipynb; echo code > gone.ipynb; ", own: "echo more >> a.ipynb; echo code > b.ipynb; rm gone.ipynb"},
		"the owner has the same":               {first: strips + "echo '*.ipynb filter=strip' > .gitattributes; echo code > a.ipynb; ", own: "echo out: 1 >> a.ipynb; git add a.ipynb; echo more > main.txt", repo: "echo out: 1 >> a.ipynb; git add a.ipynb"},
		"a filter nobody has set up":           {first: "echo '*.ipynb filter=other' > .gitattributes; echo code > a.ipynb; ", own: "echo out: 1 >> a.ipynb"},
		"line ends, and no filter":             {first: "echo '* text=auto' > .gitattributes; printf 'a\\r\\nb\\r\\n' > a.txt; ", own: "printf 'a\\r\\nc\\r\\n' > a.txt; printf 'n\\r\\n' > 'n \"n.txt'; sleep 1.2; git add -A 2>/dev/null; git commit -qm more"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := newOwnDir(t, c.first)
			o.own(c.own)
			o.repo(c.repo)
			want := look(t, o.WorktreePath)
			diff, err := DiffWorktree(t.Context(), o.WorktreeRecord)
			if err != nil {
				t.Fatal(err)
			}
			res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, diff.Key)
			if err != nil || !res.Cleaned || res.Problem != "" || isDir(o.WorktreePath) {
				t.Fatalf("%+v, %v", res, err)
			}
			if got := look(t, o.RepoRoot); c.repo == "" {
				wantOnly(t, nil, want, got, nil)
			}
		})
	}
}

// All of it goes, or nothing. Some of the files cannot be written, and others had
// been by then.
func TestMergeIsAllOrNothing(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ own, repo string }{
		"committed":                    {own: "git add -A; git commit -qm work"},
		"nothing committed":            {},
		"the owner went on":            {repo: "echo more > more.txt; git add more.txt; git commit -qm more"},
		"in the middle of his changes": {repo: "echo half > half.txt; seq 1 9 > b; echo b > b"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := newOwnDir(t, "mkdir locked; echo a > locked/a; echo b > b")
			o.own("echo x > a-new.txt; echo b2 > b; mkdir deep; echo d > deep/er; echo a2 > locked/a; echo n > locked/new; " + c.own)
			o.repo(c.repo + "\nchmod 555 locked")
			locked := filepath.Join(o.RepoRoot, "locked")
			t.Cleanup(func() { _ = os.Chmod(locked, 0o755) }) // #nosec G302 -- to remove it
			repo, own := look(t, o.RepoRoot), look(t, o.WorktreePath)
			res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, "")
			if err == nil || res.Cleaned || len(res.Files) > 0 || !strings.Contains(err.Error(), "locked/") || !strings.Contains(err.Error(), "没有写入权限") || !strings.Contains(err.Error(), "一个文件都没有动") {
				t.Fatalf("%+v, %v", res, err)
			}
			wantOnly(t, nil, repo, look(t, o.RepoRoot), nil)
			wantOnly(t, nil, own, look(t, o.WorktreePath), nil)
			o.repo("chmod 755 locked")
			if res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, ""); err != nil || !res.Cleaned || len(res.Files) != 5 {
				t.Fatalf("%+v, %v", res, err)
			}
		})
	}
}

// Two names that differ by case only are one file here.
func TestMergeOfANameInAnotherCase(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "darwin" {
		t.Skip("names differ by case")
	}
	const first = "echo 合同 > Foo.txt; mkdir Docs; echo a > Docs/a; mkdir Docs/deep; echo d > Docs/deep/er; echo same > Same.txt; "
	const names = "git mv Foo.txt Foo2.txt; git mv Foo2.txt foo.txt; git mv Docs Docs2; git mv Docs2 docs; "
	for name, c := range map[string]struct{ repo, own string }{
		"committed":               {own: names + "git commit -qm names; "},
		"staged":                  {own: names},
		"Git knows nothing of it": {own: "mv Foo.txt foo.txt; mv Docs docs; "},
		"Git was told otherwise":  {repo: "git config core.ignoreCase false", own: names + "git commit -qm names; "},
		"and nothing of it":       {repo: "git config core.ignoreCase false", own: "mv Foo.txt foo.txt; mv Docs docs; "},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := newOwnDir(t, first)
			o.repo(c.repo)
			o.own(c.own + "mv Same.txt same.txt; echo x > new.txt; echo n > docs/new; echo 第二条 >> foo.txt")
			want := look(t, o.WorktreePath)
			res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, "")
			if err != nil || !res.Cleaned || len(res.Less) > 0 {
				t.Fatalf("%+v, %v", res, err)
			}
			wantOnly(t, nil, want, look(t, o.RepoRoot), nil)
		})
	}
	// Something else of his is in the directory, or he has given the file another name, or edited it.
	o := newOwnDir(t, first+"echo '*.log' >> .gitignore; echo one > Edited.txt")
	o.own("mv Docs docs; mv Foo.txt foo.txt; mv Same.txt same.txt; mv Edited.txt edited.txt; echo a2 > docs/a")
	o.repo("echo mine > Docs/his.log; mv Same.txt x; mv x same.txt; echo two >> Edited.txt")
	repo := look(t, o.RepoRoot)
	res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, "")
	if err != nil || res.Cleaned || !slices.Equal(res.Left, []string{"docs/a", "docs/deep/er"}) || !slices.Equal(res.Files, []string{"edited.txt", "foo.txt"}) || !strings.Contains(res.Why["docs/a"], "大小写") {
		t.Fatalf("%+v, %v", res, err)
	}
	for from, to := range map[string]string{"Foo.txt": "foo.txt", "Edited.txt": "edited.txt"} {
		repo[to] = repo[from]
		delete(repo, from)
	}
	wantOnly(t, nil, repo, look(t, o.RepoRoot), nil)
}

// What the owner has agreed to is what he has seen, not whatever has the same name.
func TestIgnoredFilesThatAreNotTheOnesHeSaw(t *testing.T) {
	t.Parallel()
	for name, since := range map[string]string{
		"one more in a directory":  "echo late > out/late.html",
		"one more, further down":   "echo late > out/deep/late.html",
		"another secret":           "echo K=2 > .env",
		"the same length, just so": "echo K=2 > .env2; touch -r .env .env2; sleep 1; echo K=2 > .env; rm .env2",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for _, merge := range []bool{true, false} {
				o := newOwnDir(t, "echo .env2 >> .gitignore")
				o.own("mkdir -p out/deep; echo report > out/deep/report.html; echo K=1 > .env")
				diff, err := DiffWorktree(t.Context(), o.WorktreeRecord)
				if err != nil {
					t.Fatal(err)
				}
				o.own(since)
				if merge {
					_, err = MergeWorktree(t.Context(), o.WorktreeRecord, false, diff.Key)
				} else {
					err = CleanWorktree(t.Context(), o.WorktreeRecord, false, diff.IgnoredKey)
				}
				if err == nil || !strings.Contains(err.Error(), "重新看过") || !isDir(o.WorktreePath) {
					t.Errorf("merge %v: %v", merge, err)
				}
			}
		})
	}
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
		see := func() (diff WorktreeDiff, key string) {
			t.Helper()
			diff, err := DiffWorktree(t.Context(), o.WorktreeRecord)
			if err != nil {
				t.Fatal(err)
			}
			if merge {
				return diff, diff.Key
			}
			return diff, diff.IgnoredKey
		}
		diff, key := see()
		if !slices.Equal(diff.Ignored, []string{".env", "out/"}) || key == "" {
			t.Fatalf("lists %q %q", diff.Ignored, key)
		}
		o.own("mkdir out2; echo /out2 >> $(git rev-parse --git-path info/exclude); echo x > out2/x")
		if err := drop(key); err == nil || !strings.Contains(err.Error(), "out2") || !isDir(o.WorktreePath) {
			t.Fatalf("merge %v: %v", merge, err)
		}
		if merge { // or keep the directory
			if res, err := MergeWorktree(t.Context(), o.WorktreeRecord, true, ""); err != nil || res.Cleaned || !isDir(o.WorktreePath) {
				t.Fatalf("%+v %v", res, err)
			}
		}
		_, key = see()
		if err := drop(key); err != nil || isDir(o.WorktreePath) {
			t.Fatalf("merge %v: %v", merge, err)
		}
	}
}

func TestCleanRefusesWhatWouldBeLost(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ first, own, says string }{
		"a new file the owner has Git not show": {own: "git config status.showUntrackedFiles no; echo x > new.txt", says: "new.txt"},
		"an edit Git takes no notice of":        {own: "git update-index --assume-unchanged main.txt; echo mine and more > main.txt", says: "main.txt"},
		"an edit Git leaves out":                {own: "git update-index --skip-worktree main.txt; echo mine and more > main.txt", says: "main.txt"},
		"a rebase half done":                    {first: conflicts, own: "git rebase theirs >/dev/null 2>&1; git checkout -q HEAD -- .; true", says: "变基"},
		"commits of a repository inside":        {first: withSub, own: "git -c protocol.file.allow=always submodule --quiet update --init; cd lib; git switch -qc mine; echo more > lib; git commit -qam more; git checkout -q --detach HEAD^", says: "lib"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := newOwnDir(t, c.first)
			o.own(c.own)
			if err := CleanWorktree(t.Context(), o.WorktreeRecord, false, ""); err == nil || !strings.Contains(err.Error(), c.says) || strings.Contains(err.Error(), "过滤器") || !isDir(o.WorktreePath) {
				t.Fatalf("says %q, want %q", said(err), c.says)
			}
			if err := CleanWorktree(t.Context(), o.WorktreeRecord, true, AnyIgnored); err != nil {
				t.Fatal(err)
			}
		})
	}
	// Commits that are elsewhere too keep nothing back, nor do files that are not checked out.
	o := newOwnDir(t, withSub+"mkdir -p big; echo a > big/a; ")
	o.own("git -c protocol.file.allow=always submodule --quiet update --init; git update-index --skip-worktree big/a; rm -r big; git update-index --assume-unchanged main.txt; touch main.txt")
	if err := CleanWorktree(t.Context(), o.WorktreeRecord, false, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(o.WorktreePath); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

// A program about to start has, for a moment, all that is open here open too.
// What was locked must not stay so because of that.
func TestWhatIsLetGoCanBeTakenAtOnce(t *testing.T) {
	t.Parallel()
	repo, _ := repository(t)
	g := gitDir{root: repo}
	release, err := g.hold(t.Context(), syscall.LOCK_EX)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.Stat(filepath.Join(repo, ".git"))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for fd := range 1024 {
		var st syscall.Stat_t
		if syscall.Fstat(fd, &st) != nil || st.Ino != dir.Sys().(*syscall.Stat_t).Ino || st.Dev != dir.Sys().(*syscall.Stat_t).Dev {
			continue
		}
		if flags, _, _ := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), syscall.F_GETFD, 0); flags&syscall.FD_CLOEXEC == 0 {
			t.Error("programs keep it open once they have started")
		}
		again, err := syscall.Dup(fd)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = syscall.Close(again) }()
		found = true
		break
	}
	if !found {
		t.Fatal("nothing is locked")
	}
	release()
	if release, err = g.hold(t.Context(), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	release()
}
