package node

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/say"
)

const (
	strips = `git config filter.strip.clean 'sed /^out:/d'; git config filter.strip.smudge cat; echo code > a.ipynb; `
	ruled  = strips + "echo '*.ipynb filter=strip' > .gitattributes; "
)

// asGiven makes the copy anew the way conversations get them, not as an older
// version did.
func (o ownDir) asGiven() ownDir {
	o.t.Helper()
	sh(o.t, o.RepoRoot, "git worktree remove --force '"+o.WorktreePath+"'")
	if err := newCopy(o.t.Context(), o.RepoRoot, o.WorktreePath); err != nil {
		o.t.Fatal(err)
	}
	return o
}

// putsBack does so with the owner having seen what it does.
func (o ownDir) putsBack() (WorktreeDiff, WorktreeMergeResult) {
	o.t.Helper()
	diff, err := DiffWorktree(o.t.Context(), o.WorktreeRecord)
	if err != nil {
		o.t.Fatal(err)
	}
	if len(diff.Less) > 0 { // not before he has
		res, err := MergeWorktree(o.t.Context(), o.WorktreeRecord, false, "")
		if err == nil || !strings.Contains(err.Error(), diff.Less[0]) || res.Cleaned || len(res.Files) > 0 {
			o.t.Fatalf("takes %q away unasked: %+v, %v", diff.Less, res, err)
		}
	}
	res, err := MergeWorktree(o.t.Context(), o.WorktreeRecord, false, diff.Key)
	if err != nil {
		o.t.Fatalf("%+v, %v", res, err)
	}
	slices.Sort(res.Files)
	return diff, res
}

// With some of the files not checked out, or a filter that may keep something from Git,
// the owner does it himself. He is told why and where, and the copy stays.
func TestPutBackLeavesWhatIsUnusualToTheOwner(t *testing.T) {
	t.Parallel()
	const printed = "printf 'more\\nout: 1\\n' >> a.ipynb; echo x > x"
	const hidden = "printf 'code\\nout: 1\\n' > a.ipynb; touch -t 200109090146 a.ipynb; git add a.ipynb; echo x > x" // from now on Git says that nothing has changed
	for name, c := range map[string]struct {
		first, own string
		why        string
		left       []string // the rest goes
		older      bool     // in a copy of an older version as well
	}{
		"a sparse checkout": {older: true, first: sparse + "; echo z > z; ", why: someOnly, left: []string{"far/new", "far/plan.md", "far/two", "in/x", "z"},
			own: "echo y >> in/x; rm z; mkdir far; echo work > far/plan.md; echo n > far/new; git rm -q --sparse far/two"},
		"and files are moved outside of it": {first: sparse + "; echo z > z; ", why: someOnly, left: []string{"far/plan.md", "far/two", "far/two2"},
			own: "git sparse-checkout add far; mv far/two far/two2; rm far/plan.md"},
		"and nothing but commits outside of it": {first: sparse + "; echo z > z; ", why: someOnly, own: "git rm -q --sparse far/two; git commit -qm gone"},
		"less of it is checked out in the copy": {first: "mkdir in far; echo x > in/x; echo y > far/y; ", why: someOnly, left: []string{"in/x"}, own: "git sparse-checkout set in; echo y >> in/x"},
		"a partial clone":                       {first: "git config remote.origin.promisor true; ", why: someOnly, left: []string{"x"}, own: "echo x > x"},
		"a filter of his own":                   {older: true, first: ruled, why: filtered, left: []string{"a.ipynb"}, own: printed},
		"and Git has seen the file":             {first: ruled, why: filtered, left: []string{"a.ipynb"}, own: hidden},
		"by a rule further down":                {first: strips + "mkdir in; mv a.ipynb in; echo '*.ipynb filter=strip' > in/.gitattributes; ", why: filtered, left: []string{"in/a.ipynb"}, own: "cd in; " + printed + "; mv x .."},
		"by a rule in no commit":                {first: strips + "echo '*.ipynb filter=strip' > .git/info/attributes; ", why: filtered, left: []string{"a.ipynb"}, own: printed},
		"by a rule only the copy has":           {first: strips, why: filtered, left: []string{"a.ipynb"}, own: "echo '*.ipynb filter=lfs' > .gitattributes; " + printed},
	} {
		for _, how := range []string{"", ", in a copy of an older version"} {
			if how != "" && !c.older {
				continue
			}
			t.Run(name+how, func(t *testing.T) {
				t.Parallel()
				o := newOwnDir(t, c.first)
				if how == "" {
					o = o.asGiven()
				}
				o.own(c.own)
				his, own := look(t, o.RepoRoot), look(t, o.WorktreePath)
				diff, res := o.putsBack()
				slices.Sort(diff.Clash)
				slices.Sort(res.Left)
				why := say.T(reasons[c.why], o.WorktreePath)
				if !slices.Equal(diff.Clash, c.left) || !slices.Equal(res.Left, c.left) || res.Cleaned {
					t.Fatalf("%+v, and then %+v", diff, res)
				}
				for _, name := range c.left {
					if diff.Why[name] != why || res.Why[name] != why {
						t.Errorf("%s: says %q, and then %q", name, diff.Why[name], res.Why[name])
					}
				}
				if len(c.left) == 0 && (diff.Stays != why || res.Problem != why) {
					t.Errorf("says %q, and then %q", diff.Stays, res.Problem)
				}
				if c.why == someOnly != (len(res.Files) == 0) {
					t.Errorf("puts back %q", res.Files)
				}
				wantOnly(t, own, his, look(t, o.RepoRoot), res.Files)
				wantOnly(t, nil, own, look(t, o.WorktreePath), nil)
				var all WorktreeDiff
				all.WorktreePath, all.RepoRoot = o.WorktreePath, o.RepoRoot
				err := all.AddLosses(t.Context())
				lost := strings.Join(all.Losses, "\n")
				for _, name := range c.left {
					if !strings.Contains(lost, name) {
						t.Errorf("%s is not among what would be lost: %q", name, all.Losses)
					}
				}
				if err != nil || lost == "" || CleanWorktree(t.Context(), o.WorktreeRecord, false, "") == nil {
					t.Errorf("goes without a word: %q, %v", all.Losses, err)
				}
				if c.why == filtered && diff.Stays == "" { // he has done it, and then there is nothing left in it
					sh(t, o.WorktreePath, "cp -p "+c.left[0]+" '"+filepath.Join(o.RepoRoot, c.left[0])+"'")
					if _, res := o.putsBack(); !res.Cleaned {
						t.Errorf("he has all of it: %+v", res)
					}
				} else if err := CleanWorktree(t.Context(), o.WorktreeRecord, true, all.LossesKey); err != nil || isDir(o.WorktreePath) {
					t.Errorf("he has agreed to it: %v", err)
				}
			})
		}
	}
	// Where Git does not say what a filter keeps from it, he hears that there may be something.
	for name, c := range map[string]struct{ first, own, where string }{
		"a copy of an older version": {ruled, hidden, "own"},
		"a rule in no commit":        {strips + "echo '*.ipynb filter=strip' > .git/info/attributes; ", hidden, "own"},
		"a repository inside": {withSub, "git -c protocol.file.allow=always submodule --quiet update --init; cd lib; " + strips +
			"rm a.ipynb; echo 'lib filter=strip' > $(git rev-parse --git-path info/attributes); echo out: 1 >> lib; git add lib", "lib"},
	} {
		o := newOwnDir(t, c.first)
		if name == "a rule in no commit" {
			o = o.asGiven()
		}
		o.own(c.own)
		if res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, ""); err != nil || res.Cleaned || !strings.Contains(res.Problem, c.where+" 用了 Git LFS 以外的过滤器") {
			t.Errorf("%s: %+v, %v", name, res, err)
		}
	}
}

// Should a change be overlooked for whatever reason, Git still tells of it. It is
// named, and the copy stays. Here one comes while the others are being worked out.
func TestPutBackNamesWhatGitTellsOfBesides(t *testing.T) {
	for _, how := range []string{"", "an older version"} {
		o := newOwnDir(t, "")
		if how == "" {
			o = o.asGiven()
		}
		o.own("echo x > x")
		late := filepath.Join(o.WorktreePath, "late.txt")
		anotherGit(t, `case " $* " in *" -C `+o.WorktreePath+` "*" status --porcelain "*) [ -e '`+late+`' ] || echo late > '`+late+`' ;; esac`)
		diff, err := DiffWorktree(t.Context(), o.WorktreeRecord)
		if err != nil || !slices.Equal(diff.Clash, []string{"late.txt"}) || diff.Why["late.txt"] != reasons[unaccounted] {
			t.Fatalf("%+v, %v", diff, err)
		}
		sh(t, o.WorktreePath, "rm late.txt")
		res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, "")
		if err != nil || res.Cleaned || !slices.Equal(res.Left, []string{"late.txt"}) || res.Why["late.txt"] != reasons[unaccounted] || !slices.Equal(res.Files, []string{"x"}) {
			t.Fatalf("%+v, %v", res, err)
		}
		if res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, ""); err != nil || !res.Cleaned || !slices.Equal(res.Files, []string{"late.txt"}) {
			t.Fatalf("the next time: %+v, %v", res, err)
		}
	}
}

// Right before a copy goes, all that was not committed there is compared with what
// the owner has. Should they differ, for whatever reason, it does not go.
func TestCopyStaysUnlessTheOwnerHasAllOfIt(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		meanwhile string
		names     []string
	}{
		"each in another way": {"echo pointer > new.bin; echo back > old.txt; echo other >> both.txt; ln -sf nowhere link; chmod -x run; rm gone; rm dir; mkdir dir; echo x > dir/x", []string{"both.txt", "dir", "gone", "link", "new.bin", "old.txt", "run"}},
		"nothing of it":       {"echo more >> main.txt; echo x > x", nil},
	} {
		for _, how := range []string{"", ", in a copy of an older version"} {
			t.Run(name+how, func(t *testing.T) {
				t.Parallel()
				o := newOwnDir(t, "echo o > old.txt; printf '1\\n2\\n3\\n4\\n5\\n6\\n7\\n' > both.txt; echo r > run; ")
				if how == "" {
					o = o.asGiven()
				}
				o.own("printf 'big\\0one' > new.bin; echo x > gone; echo x > dir; ln -s main.txt link; rm old.txt; sed s/1/one/ both.txt > x; mv x both.txt; chmod +x run")
				o.repo("sed s/7/seven/ both.txt > x; mv x both.txt")
				own := look(t, o.WorktreePath)
				diff, err := DiffWorktree(t.Context(), o.WorktreeRecord)
				if err != nil {
					t.Fatal(err)
				}
				o.hook = func(step string, _ int) error {
					if step == "compare" {
						sh(t, o.RepoRoot, c.meanwhile)
					}
					return nil
				}
				res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, diff.Key)
				if err != nil || res.Cleaned != (len(c.names) == 0) {
					t.Fatalf("%+v, %v", res, err)
				}
				if res.Cleaned {
					return
				}
				if want := "放好以后又逐个比了一遍，" + strings.Join(c.names, "、") + " 在你的目录里和副本里不一样"; !strings.Contains(res.Problem, want) {
					t.Errorf("says %q", res.Problem)
				}
				wantOnly(t, nil, own, look(t, o.WorktreePath), nil)
			})
		}
	}
	// The device is gone at that very moment: he has it all, and the next time the copy goes.
	o := newOwnDir(t, "").asGiven()
	o.own("echo x > x")
	o.hook = func(step string, _ int) error {
		if step == "compare" {
			panic("the device is gone")
		}
		return nil
	}
	func() {
		defer func() { _ = recover() }()
		_, _ = MergeWorktree(t.Context(), o.WorktreeRecord, false, "")
	}()
	o.hook = nil
	if res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, ""); err != nil || !res.Cleaned || len(res.Files) > 0 {
		t.Errorf("%+v, %v", res, err)
	}
}

// Another Git was killed and has left its lock behind. That of an index is in
// nobody's way, and it is not touched; nor is a file of his that Git is told to
// ignore. Where one is in the way, he hears what to do about it first.
func TestPutBackPastALockLeftBehind(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		lock string // from the repository
		way  bool
	}{
		"of the owner's index":       {lock: ".git/index.lock"},
		"of the copy's index":        {lock: ".git/worktrees/own/index.lock"},
		"where its commits are kept": {lock: ".git/refs/alex/kept/own.lock", way: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := newOwnDir(t, "").asGiven()
			o.repo("echo TOKEN=mine > .env; mkdir out; echo report > out/report; echo staged > s; git add s; mkdir -p .git/refs/alex/kept")
			o.own("echo x > x; git add x; git commit -qm x; echo y > y; echo more >> .gitignore")
			lock := filepath.Join(o.RepoRoot, c.lock)
			if err := os.WriteFile(lock, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			staged, _ := os.ReadFile(filepath.Join(o.RepoRoot, ".git/index"))
			res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, "")
			if slices.Sort(res.Files); err != nil || !slices.Equal(res.Files, []string{".gitignore", "x", "y"}) || res.Cleaned == c.way {
				t.Fatalf("%+v, %v", res, err)
			}
			if c.way {
				if want := "Git 的锁文件 " + lock + " 还在"; !strings.HasPrefix(res.Problem, want) || !strings.Contains(res.Problem, "删掉这个文件再来") || !isDir(o.WorktreePath) {
					t.Errorf("says %q", res.Problem)
				}
				if err := os.Remove(lock); err != nil {
					t.Fatal(err)
				}
				if res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, ""); err != nil || !res.Cleaned || res.Commits != 1 {
					t.Errorf("once the lock is gone: %+v, %v", res, err)
				}
			} else if _, err := os.Lstat(lock); err != nil && c.lock == ".git/index.lock" {
				t.Errorf("the lock of another one: %v", err)
			}
			if now, _ := os.ReadFile(filepath.Join(o.RepoRoot, ".git/index")); string(now) != string(staged) {
				t.Error("his index has changed")
			}
			his := look(t, o.RepoRoot)
			for name, want := range map[string]string{".env": "TOKEN=mine\n", "out/report": "report\n", "s": "staged\n"} {
				if !strings.HasSuffix(his[name], " "+want) {
					t.Errorf("%s: %q", name, his[name])
				}
			}
		})
	}
	// Whatever else asks Git says the same, and still what went wrong.
	o := newOwnDir(t, "")
	o.repo(": > .git/index.lock")
	_, err := gitRun(t.Context(), o.RepoRoot, "add", "main.txt")
	if _, e := (gitDir{root: o.RepoRoot}).run(t.Context(), "add", "main.txt"); said(e) != said(err) || !strings.HasPrefix(said(err), "Git 的锁文件 ") {
		t.Errorf("%v; %v", err, e)
	}
	var exit interface{ ExitCode() int }
	if !errors.As(err, &exit) || exit.ExitCode() != 128 {
		t.Error(fmt.Errorf("the cause is lost: %w", err))
	}
}
