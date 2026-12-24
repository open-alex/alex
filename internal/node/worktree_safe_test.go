package node

import (
	"cmp"
	"errors"
	"fmt"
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
		"an edit Git was told to take no notice of":       {own: "echo x > new.txt; git add new.txt; git commit -qm new; git update-index --assume-unchanged main.txt; echo done > main.txt", says: "main.txt"},
		"an edit Git was told to leave out":               {own: "echo x > new.txt; git add new.txt; git commit -qm new; git update-index --skip-worktree main.txt; echo done > main.txt", says: "main.txt"},
		"such an edit of the owner's, to be written over": {own: work, repo: "git update-index --assume-unchanged main.txt; echo mine > main.txt", says: "main.txt"},
		"one he has Git leave out":                        {own: work, repo: "git update-index --skip-worktree main.txt; echo mine > main.txt", says: "main.txt"},
		"such an edit in a repository inside":             {first: withSub, own: "git -c protocol.file.allow=always submodule --quiet update --init; cd lib; git update-index --assume-unchanged lib; echo more > lib; cd ..; " + work, says: "lib"},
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
		"what Git was told to take no notice of, and nobody changed": {own: "git update-index --assume-unchanged .gitignore; git update-index --skip-worktree new.txt; touch new.txt"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := newOwnDir(t, "seq 1 20 > long.txt; printf 'a\\0b' > data.bin")
			o.repo(c.repo)
			o.own(`echo x > new.txt; git add new.txt; git commit -qm new
sed s/^9$/nine/ long.txt > x; mv x long.txt; printf 'a\0c' > data.bin; rm main.txt
ln -s long.txt link; ln -s nowhere dangling; echo key > key; chmod 600 key; echo run > run; chmod +x run; mkdir -p 'a b'; echo 一 > 'a b/说明.md'` + "\n" + c.own)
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

// A filter may keep something from Git, such as what a notebook has printed. It
// comes along with no merge.
const strips = `git config filter.strip.clean 'sed /^out:/d'; git config filter.strip.smudge cat; `

func TestMergeKeepsWhatAFilterTakesOut(t *testing.T) {
	t.Parallel()
	const tracked = strips + "echo '*.ipynb filter=strip' > .gitattributes; echo code > a.ipynb; "
	for name, c := range map[string]struct{ first, own, file, merged string }{
		"nothing else has changed": {own: "echo out: 1 >> a.ipynb", merged: "code\n"},
		"and Git has seen it":      {own: "echo out: 1 >> a.ipynb; git add a.ipynb", merged: "code\n"},
		"the code has changed too": {own: "printf 'more\nout: 1\n' >> a.ipynb", merged: "code\nmore\n"},
		"it is committed":          {own: "printf 'more\nout: 1\n' >> a.ipynb; git commit -qam more", merged: "code\nmore\n"},
		"the file is new":          {own: "mkdir 'a b'; printf 'new\nout: 1\n' > 'a b/新.ipynb'", file: "a b/新.ipynb", merged: "new\n"},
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
			res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, "")
			if err != nil || res.Cleaned || !strings.Contains(res.Problem, file) {
				t.Errorf("%+v, %v", res, err)
			}
			if got, _ := os.ReadFile(filepath.Join(o.RepoRoot, file)); string(got) != c.merged {
				t.Errorf("the repository has %q", got)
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
						if res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, ""); err != nil || res.Cleaned || !strings.Contains(res.Problem, c.file) {
							t.Fatalf("%+v, %v", res, err)
						}
						o.repo("git add -A; git commit -q --allow-empty -m merged")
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
						} else if !strings.Contains(res.Problem+said(err), c.file) {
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

const commitFirst = "先在对话的目录里提交"

func TestFiltersWithTheirRulesNotCheckedOut(t *testing.T) {
	t.Parallel()
	const outputLost = "被仓库的过滤器去掉、没存进 Git 的内容：in/a.ipynb"
	for name, c := range map[string]struct {
		first, own, says string
		loose            bool // and refused before it is committed
	}{
		"output, and nothing else":        {first: strips + "echo '*.ipynb filter=strip' > .gitattributes; " + rulesAway, own: outputIn, says: outputLost},
		"the code has changed too":        {first: strips + "echo '*.ipynb filter=strip' > .gitattributes; " + rulesAway, own: outputIn + "echo more >> in/a.ipynb", says: outputLost, loose: true},
		"Git has seen it":                 {first: strips + "echo '*.ipynb filter=strip' > .gitattributes; " + rulesAway, own: outputIn + "git add in/a.ipynb", says: outputLost},
		"what the filter gives back":      {first: lfs + rulesAway, own: "test ! -e .gitattributes; printf 'a\\0c' > in/a.bin; git add in/a.bin; git commit -qm more; printf 'b\\0d' > in/b.bin", loose: true},
		"new rules, staged only":          {first: strips + "echo '*.txt -text' > .gitattributes; " + rulesAway, own: "rules='*.ipynb filter=strip'; " + stage + outputIn, says: outputLost, loose: true},
		"new rules, further down":         {first: strips + "echo '*.txt -text' > .gitattributes; " + rulesAway, own: "echo '*.ipynb filter=strip' > in/.gitattributes; " + outputIn, says: outputLost},
		"rules further down that lift it": {first: strips + "echo '*.ipynb filter=strip' > .gitattributes; " + rulesAway, own: "echo '*.ipynb -filter' > in/.gitattributes; " + outputIn, loose: true},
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
			res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, "")
			if c.loose {
				if err == nil || !strings.Contains(err.Error(), commitFirst) {
					t.Fatalf("%+v, %v", res, err)
				}
				o.own("git add --sparse -A; git commit -qm 'rules and files'")
				res, err = MergeWorktree(t.Context(), o.WorktreeRecord, false, "")
			}
			if stays := c.says != ""; res.Cleaned == stays || isDir(o.WorktreePath) != stays || (err != nil || res.Problem != "") != stays {
				t.Errorf("%+v, %v", res, err)
			}
		})
	}
}

// git apply knows nothing of rules that are not checked out, whatever keeps them
// away. A merge does.
func TestMergeWithRulesNotCheckedOut(t *testing.T) {
	t.Parallel()
	const file, commit, unruled = "printf 'b\\0d' > in/b.bin; ", "git add -A; git commit -qm more; ", "rm .gitattributes a.bin b.bin; "
	const directories = "mkdir in far; echo x > in/x; echo '*.bin filter=lfs -text' > far/.gitattributes; git add -A; git commit -qm start; git sparse-checkout set in; echo x > x; "
	for name, c := range map[string]struct {
		first, own, repo, file string
		refused                bool
	}{
		"by a pattern":                {first: lfs + rulesAway, own: file, refused: true},
		"by directory":                {first: lfs + unruled + directories, own: "git sparse-checkout add far; printf 'b\\0d' > far/b.bin", file: "far/b.bin", refused: true},
		"by hand":                     {first: lfs + "mkdir in; ", own: "mkdir in; " + file, repo: "git update-index --skip-worktree .gitattributes; rm .gitattributes", refused: true},
		"there are commits as well":   {first: lfs + rulesAway, own: "echo x > in/more; " + commit + file, refused: true},
		"the commits bring them":      {first: lfs + unruled + rulesAway, own: "echo '*.bin filter=lfs -text' > .gitattributes; git add --sparse .gitattributes; git commit -qm rules; " + file, refused: true},
		"they are for something else": {first: "mkdir far; echo '*.bin filter=lfs' > far/.gitattributes; " + rulesAway, own: file},
		"nothing but commits":         {first: lfs + rulesAway, own: file + commit},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := newOwnDir(t, c.first)
			o.own("set -e; " + c.own)
			o.repo(c.repo)
			before := look(t, o.RepoRoot)
			res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, "")
			if c.refused {
				if err == nil || !strings.Contains(err.Error(), commitFirst) || res.MergedCommit || !isDir(o.WorktreePath) {
					t.Fatalf("%+v, %v", res, err)
				}
				wantOnly(t, nil, before, look(t, o.RepoRoot), nil)
				o.own("set -e; " + commit)
				res, err = MergeWorktree(t.Context(), o.WorktreeRecord, false, "")
			}
			if err != nil || !res.Cleaned {
				t.Fatalf("%+v, %v", res, err)
			}
			if c.file != "" {
				o.repo("git sparse-checkout disable")
			}
			got, err := os.ReadFile(filepath.Join(o.RepoRoot, cmp.Or(c.file, "in/b.bin"))) // #nosec G304 -- of the test
			if string(got) != "b\x00d" {
				t.Fatalf("the owner has %q, %v", got, err)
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
	for name, c := range map[string]struct{ first, own, merge string }{
		"output":                     {strips + "echo '*.ipynb filter=strip' > .gitattributes; " + rulesAway, outputIn, tooOld},
		"what the filter gives back": {lfs + rulesAway, "printf 'b\\0d' > in/b.bin", commitFirst},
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
			if res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, ""); res.Cleaned || !strings.Contains(res.Problem+said(err), c.merge) {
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
			if err := diff.AddLosses(t.Context()); err != nil || !slices.Contains(diff.Losses, "被仓库的过滤器去掉、没存进 Git 的内容：a.ipynb") {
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
		"line ends, and no filter":             {first: "echo '* text=auto' > .gitattributes; printf 'a\\r\\nb\\r\\n' > a.txt; ", own: "printf 'a\\r\\nc\\r\\n' > a.txt; printf 'n\\r\\n' > 'n \"n.txt'; sleep 1.2; git add -A 2>/dev/null; git commit -qm more", repo: "true"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := newOwnDir(t, c.first)
			o.own(c.own)
			o.repo(c.repo)
			want := look(t, o.WorktreePath)
			res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, "")
			if err != nil || !res.Cleaned || res.Problem != "" || isDir(o.WorktreePath) {
				t.Fatalf("%+v, %v", res, err)
			}
			if got := look(t, o.RepoRoot); c.repo == "" {
				wantOnly(t, nil, want, got, nil)
			}
		})
	}
}

// git apply writes files by the rules the owner has checked out. By others they
// would come out as something else, such as the line that points to them.
func TestMergeWithOtherRules(t *testing.T) {
	t.Parallel()
	const first = "git config filter.rot.clean 'tr a-z n-za-m'; git config filter.rot.smudge 'tr a-z n-za-m'; git config filter.rot.required true; echo b > b.bin; "
	const rule, file = "echo '*.bin filter=rot' > .gitattributes; ", "echo c > c.bin; "
	for name, c := range map[string]struct {
		first, own, repo, names string
		merged, pointer         bool
	}{
		"both are new":               {first: first, own: rule + file, names: "c.bin"},
		"both are staged":            {first: first, own: rule + file + "git add .gitattributes c.bin", names: "c.bin"},
		"one more rule":              {first: first + rule, own: "echo '*.psd filter=rot' >> .gitattributes; echo c > c.psd", names: "c.psd"},
		"rules further down":         {first: first, own: "mkdir in; cd in; " + rule + file, names: "in/c.bin"},
		"only the file is left":      {first: first, own: rule + "git add .gitattributes; git commit -qm rule; " + file, names: "c.bin"},
		"the rules are gone":         {first: first + rule, own: "rm .gitattributes; echo d > b.bin; " + file, names: "b.bin、c.bin"},
		"gone since the last commit": {first: first, own: rule + "git add .gitattributes; git commit -qm rule; true > .gitattributes; " + file, names: "c.bin", merged: true},
		"the owner's are gone":       {first: first + rule, own: file, repo: "git rm -q .gitattributes; rm b.bin; git checkout -q b.bin; git commit -qm gone", names: "c.bin", pointer: true},
		"other line ends":            {first: "printf 'a\\r\\n' > a.bat; ", own: "echo '*.bat text eol=crlf' > .gitattributes; printf 'a\\r\\nb\\r\\n' > a.bat; printf 'n\\r\\n' > n.bat", names: "a.bat、n.bat"},
		"a rule for something else":  {first: first, own: "echo '*.psd filter=rot' > .gitattributes; " + file},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := newOwnDir(t, c.first)
			o.own(c.own)
			o.repo(c.repo)
			before, want := look(t, o.RepoRoot), look(t, o.WorktreePath)
			res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, "")
			if c.names != "" {
				if err == nil || !strings.Contains(err.Error(), c.names+" 在主仓库里的过滤或换行规则") || res.MergedCommit != c.merged || res.AppliedPatch {
					t.Fatalf("%+v, %v", res, err)
				}
				if !c.merged {
					wantOnly(t, nil, before, look(t, o.RepoRoot), nil)
				}
				o.own("git add -A; git commit -qm 'rules and files'") // as it says
				res, err = MergeWorktree(t.Context(), o.WorktreeRecord, false, "")
			}
			if c.pointer {
				if err != nil || res.Cleaned || !strings.Contains(res.Problem, "主仓库里没有 "+c.names+" 的过滤规则") {
					t.Fatalf("%+v, %v", res, err)
				}
				o.repo(rule + "git add .gitattributes; git commit -qm back; rm *.bin; git checkout -q .")
				err = CleanWorktree(t.Context(), o.WorktreeRecord, false, "")
				res.Cleaned = true
			}
			if err != nil || !res.Cleaned || isDir(o.WorktreePath) {
				t.Fatalf("%+v, %v", res, err)
			}
			wantOnly(t, nil, want, look(t, o.RepoRoot), nil)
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
	wantTold(t, o, err)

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

// The program was stopped while it wrote, and nobody could say so at the time.
func TestMergeAfterOneThatBrokeOff(t *testing.T) {
	t.Parallel()
	o := newOwnDir(t, "")
	o.own("echo work > main.txt; echo new > new.txt")
	want := look(t, o.WorktreePath)
	o.repo("echo new > new.txt")
	res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, "")
	_, away, _ := strings.Cut(said(err), "是上次合并到一半断了留下的，先用 ")
	if away, _, _ = strings.Cut(away, " 收起来"); away == "" || !strings.Contains(err.Error(), "new.txt") {
		t.Fatalf("%+v, %v", res, err)
	}
	o.own(away)
	if res, err = MergeWorktree(t.Context(), o.WorktreeRecord, false, ""); err != nil || !res.Cleaned {
		t.Fatalf("%+v, %v", res, err)
	}
	wantOnly(t, nil, want, look(t, o.RepoRoot), nil)
}

// wantTold checks that the owner is told what a merge that failed has left in
// his repository, and that he can put it away as it says.
func wantTold(t *testing.T, o ownDir, err error) {
	t.Helper()
	left, e := gitRun(t.Context(), o.RepoRoot, "status", "--porcelain", "--no-renames", "--untracked-files=all")
	if e != nil {
		t.Fatal(e)
	}
	if left == "" {
		if !strings.Contains(err.Error(), "主仓库没有动") {
			t.Errorf("does not say that nothing has moved: %v", err)
		}
		return
	}
	for line := range strings.Lines(left) {
		if name := strings.TrimSpace(line[3:]); !strings.Contains(err.Error(), name) {
			t.Errorf("%s is not named in %v", name, err)
		}
	}
	const away = " stash -u"
	if says := err.Error(); strings.Contains(says, "没有动") || !strings.Contains(says, "git -C '"+o.RepoRoot+"'"+away) {
		t.Errorf("says %v", err)
	}
	o.repo("git" + away)
	if left, _ := gitRun(t.Context(), o.RepoRoot, "status", "--porcelain"); left != "" {
		t.Errorf("that leaves %q", left)
	}
}

// Git writes some of the files, and then cannot go on.
func TestMergeSaysWhatItLeftBehind(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ own, repo string }{
		"a merge forward":   {},
		"a merge of two":    {repo: "echo more > more.txt; git add more.txt; git commit -qm more"},
		"nothing committed": {own: "git reset -q --soft HEAD^; git reset -q"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := newOwnDir(t, "mkdir locked; echo a > locked/a; echo b > b")
			o.own("echo x > new.txt; echo b2 > b; echo n > locked/new; git add -A; git commit -qm work;" + c.own)
			o.repo(c.repo)
			head, _ := gitRun(t.Context(), o.RepoRoot, "rev-parse", "HEAD")
			o.repo("chmod 555 locked")
			locked := filepath.Join(o.RepoRoot, "locked")
			t.Cleanup(func() { _ = os.Chmod(locked, 0o755) }) // #nosec G302 -- to remove it
			res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, "")
			if err == nil || res.MergedCommit || res.Cleaned || !isDir(o.WorktreePath) {
				t.Fatalf("%+v, %v", res, err)
			}
			if now, _ := gitRun(t.Context(), o.RepoRoot, "rev-parse", "HEAD"); now != head {
				t.Error("the repository has moved on")
			}
			wantTold(t, o, err)
		})
	}
}

// Two names that differ by case only are one file here, and it is tracked.
func TestMergeOfANameInAnotherCase(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "darwin" {
		t.Skip("names differ by case")
	}
	const first = "echo 合同 > Foo.txt; mkdir Docs; echo a > Docs/a; "
	for name, set := range map[string]string{"": "", "Git was told otherwise": "git config core.ignoreCase false"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := newOwnDir(t, first)
			o.repo(set)
			o.own("git mv Foo.txt Foo2.txt; git mv Foo2.txt foo.txt; git mv Docs Docs2; git mv Docs2 docs; git commit -qm names; echo x > new.txt; echo 第二条 >> foo.txt")
			want := look(t, o.WorktreePath)
			if res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, ""); err != nil || !res.MergedCommit || !res.Cleaned {
				t.Fatalf("%+v, %v", res, err)
			}
			wantOnly(t, nil, want, look(t, o.RepoRoot), nil)
			if left, _ := gitRun(t.Context(), o.RepoRoot, "status", "--porcelain"); left != " M foo.txt\n?? new.txt\n" {
				t.Fatalf("leaves %q", left)
			}
		})
	}
	// Before it is committed, there is no patch for it.
	o := newOwnDir(t, first)
	o.own("echo x > new.txt; git add new.txt; git commit -qm new; git mv Foo.txt foo.txt")
	repo := look(t, o.RepoRoot)
	if res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, ""); err == nil || res.MergedCommit || !strings.Contains(err.Error(), "foo.txt") || !strings.Contains(err.Error(), "提交") {
		t.Fatalf("%+v, %v", res, err)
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
				diff := WorktreeDiff{WorktreePath: o.WorktreePath, RepoRoot: o.RepoRoot}
				if err := diff.AddLosses(t.Context()); err != nil {
					t.Fatal(err)
				}
				o.own(since)
				err := CleanWorktree(t.Context(), o.WorktreeRecord, false, diff.IgnoredKey)
				if merge {
					_, err = MergeWorktree(t.Context(), o.WorktreeRecord, false, diff.IgnoredKey)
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
		diff := WorktreeDiff{WorktreePath: o.WorktreePath, RepoRoot: o.RepoRoot}
		if err := diff.AddLosses(t.Context()); err != nil || !slices.Equal(diff.Ignored, []string{".env", "out/"}) || diff.IgnoredKey == "" {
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
		if err := diff.AddLosses(t.Context()); err != nil {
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
