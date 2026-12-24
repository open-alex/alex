package node

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const farOut = sparse + "; echo z > z; " // the owner has in/ checked out, and Git has far/ as well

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

// What the conversation has done to files that are not checked out goes along or is
// named, whichever way it was done, and never both or neither.
func TestPutBackSaysWhatIsOutsideOfASparseCheckout(t *testing.T) {
	t.Parallel()
	const have = "git checkout -q --ignore-skip-worktree-bits HEAD -- far; git status >/dev/null; " // until then Git does not know that they are there, or gone
	const all = "git sparse-checkout disable"
	const more = "mkdir in far; echo x > in/x; echo old > far/plan.md; echo two > far/two; for f in c1 c2 c3 gone moved moving run; do echo $f > far/$f; done; git add -A; git commit -qm start; git sparse-checkout set in; echo z > z; "
	named := func(reason string, names ...string) map[string]string {
		why := map[string]string{}
		for _, name := range names {
			why[name] = reason
		}
		return why
	}
	for name, c := range map[string]struct {
		first, own, repo string
		files, less      []string
		stays            map[string]string
		mine, his        string   // what is done about those that stay
		then             []string // and which go after that
		older            bool     // the same goes for a copy of an older version
	}{
		"each in its own way": {
			first: more,
			own: have + `rm far/gone; mv far/moved far/moved2; mv far/moving in/moving
echo work | tee far/c1 far/c2 > far/n1; echo n > far/n2; git add --sparse far/c1 far/c2 far/n1 far/n2; git rm -q --sparse far/c3; git commit -qm work
rm far/c1 far/n1; mv far/c2 far/c22; echo more >> far/n2
echo work > far/plan.md; git add --sparse far/plan.md; echo more >> far/plan.md
chmod +x far/run; ln -s ../in/x far/link; ln -s ../in far/dir; echo more >> in/x; rm z`,
			files: []string{"far/c22", "far/dir", "far/link", "far/moved2", "far/n2", "far/plan.md", "far/run", "in/moving", "in/x", "z"}, less: []string{"z"},
			stays: named(leftOut, "far/c1", "far/c2", "far/c3", "far/gone", "far/moved", "far/moving"),
			mine:  all, then: []string{"far/c1", "far/c2", "far/c3", "far/gone", "far/moved", "far/moving"}, older: true,
		},
		"only in Git": {
			own: `mkdir far; echo work > far/plan.md; echo n > far/n; git add --sparse far; git commit -qm work; git sparse-checkout reapply; test ! -e far; echo y > in/y
git update-index --cacheinfo 100644,$(echo work | git hash-object -w --stdin),far/two; git update-index --skip-worktree far/two`,
			files: []string{"in/y"}, stays: named(onlyInGit, "far/n", "far/plan.md", "far/two"),
			his: "git checkout -q --ignore-skip-worktree-bits -- far", then: []string{"far/n", "far/plan.md", "far/two"}, older: true,
		},
		"he has gone on in Git": {
			first: more, own: have + "echo work > far/plan.md; echo theirs > far/n; echo same | tee far/two > far/new; rm far/gone",
			repo:  "mkdir far; echo mine | tee far/plan.md far/n > far/gone; echo same | tee far/two > far/new; git add --sparse far; git commit -qm mine; git sparse-checkout reapply; test ! -e far",
			files: []string{"far/new", "far/two"}, stays: map[string]string{"far/plan.md": ahead, "far/n": ahead, "far/gone": leftOut}, older: true,
		},
		"he has it all checked out": {
			first: more, own: have + "rm far/gone; mv far/moved far/moved2; rm far/two; mkdir far/two; echo a > far/two/a; echo work > far/plan.md; git add --sparse far; echo more >> far/plan.md", repo: all,
			files: []string{"far/gone", "far/moved", "far/moved2", "far/plan.md", "far/two", "far/two/a"}, less: []string{"far/gone", "far/moved（改名为 far/moved2）", "far/two"}, older: true,
		},
		"he has it, and Git has not noticed": {
			first: farOut + "git checkout -q --ignore-skip-worktree-bits HEAD -- far; ", own: "rm far/plan.md; mv far/two far/2",
			files: []string{"far/2", "far/plan.md", "far/two"}, less: []string{"far/plan.md", "far/two（改名为 far/2）"},
		},
		"all of it removed":                {own: have + "echo y > in/y; rm -r far", files: []string{"in/y"}, stays: named(leftOut, "far/plan.md", "far/two"), mine: all, then: []string{"far/plan.md", "far/two"}},
		"a file in the place of all":       {own: "echo x > far", files: []string{"far"}, stays: named(leftOut, "far/plan.md", "far/two")},
		"in the place of what he has":      {own: "echo x > far", repo: all, files: []string{"far", "far/plan.md", "far/two"}, less: []string{"far/plan.md", "far/two"}},
		"something of his is in the way":   {own: "mkdir far; echo work > far/plan.md", repo: "echo mine > far", stays: named(elsewhere, "far/plan.md")},
		"expected outside of the patterns": {first: farOut + "git config sparse.expectFilesOutsideOfPatterns true; ", own: "mkdir far; echo work > far/plan.md; echo n > far/n", files: []string{"far/n", "far/plan.md"}},
		"a sparse index":                   {first: farOut + "git sparse-checkout set --sparse-index in; ", own: have + "echo work > far/plan.md; echo n > far/n; rm far/two", files: []string{"far/n", "far/plan.md"}, stays: named(leftOut, "far/two")},
		"by pattern":                       {first: sparse + "; git sparse-checkout set --no-cone '/in/*' /z; echo z > z; ", own: have + "echo work > far/plan.md; mv far/two far/three", files: []string{"far/plan.md", "far/three"}, stays: named(leftOut, "far/two")},
		"names that need care":             {own: "mkdir far 'a b'; printf x > 'far/ä \"q\" [x]*.md'; printf y > \"a b/$(printf 'new\\nline')\"; echo m > ':(top)x'", files: []string{":(top)x", "a b/new\nline", "far/ä \"q\" [x]*.md"}},
	} {
		for _, how := range []string{"", ", in a copy of an older version"} {
			if how != "" && !c.older {
				continue
			}
			t.Run(name+how, func(t *testing.T) {
				t.Parallel()
				o := newOwnDir(t, cmp.Or(c.first, farOut))
				if how == "" {
					o = o.asGiven()
				}
				o.own("set -e; " + c.own)
				if c.repo != "" {
					o.repo("set -e; " + c.repo)
				}
				before, want := files(t, o.RepoRoot), files(t, o.WorktreePath)
				diff, res := o.putsBack()
				if left := slices.Sorted(maps.Keys(c.stays)); !slices.Equal(diff.Less, c.less) || !slices.Equal(res.Files, c.files) || !slices.Equal(res.Left, left) || !slices.Equal(diff.Clash, left) || res.Cleaned != (len(left) == 0) || isDir(o.WorktreePath) != (len(left) > 0) {
					t.Fatalf("announces %+v, and then %+v", diff, res)
				}
				for name, why := range c.stays {
					if res.Why[name] != reasons[why] || diff.Why[name] != reasons[why] {
						t.Errorf("says of %s: %q, and then %q", name, diff.Why[name], res.Why[name])
					}
				}
				wantOnly(t, want, before, files(t, o.RepoRoot), c.files)
				for _, name := range c.files {
					if _, there := want[name]; !there { // Git takes it for gone as well, and not for one that was never there
						o.repo("! git ls-files -t -- " + name + " | grep '^S'")
					}
				}
				if c.then == nil {
					return
				}
				o.repo(c.mine)
				o.own(c.his)
				before, want = files(t, o.RepoRoot), files(t, o.WorktreePath)
				if _, res := o.putsBack(); !slices.Equal(res.Files, c.then) || !res.Cleaned {
					t.Fatalf("once it is checked out: %+v", res)
				}
				wantOnly(t, want, before, files(t, o.RepoRoot), c.then)
			})
		}
	}
}

// files is look without the directories that have nothing in them.
func files(t *testing.T, dir string) map[string]string {
	t.Helper()
	all := look(t, dir)
	maps.DeleteFunc(all, func(_, is string) bool { return is == "empty directory" })
	return all
}

// A repository within this one has gone on, or has something of its own.
func TestPutBackOfARepositoryOutsideOfASparseCheckout(t *testing.T) {
	t.Parallel()
	const first = `git init -q -b main ../lib; (cd ../lib; echo one > lib; git add lib; git commit -qm one; echo two > lib; git commit -qam two)
git -c protocol.file.allow=always submodule --quiet add ../lib far/lib; mkdir in; echo x > in/x; echo y > far/y; git add -A; git commit -qm start; git sparse-checkout set in; echo z > z; `
	const get = "git -c protocol.file.allow=always submodule --quiet update --init --checkout far/lib; "
	for name, c := range map[string]struct{ own, left, says string }{
		"another commit":                 {own: get + "git -C far/lib checkout -q HEAD~1", left: "far/lib"},
		"another commit, checked out":    {own: "git sparse-checkout add far; " + get + "git -C far/lib checkout -q HEAD~1; git sparse-checkout set in", left: "far/lib"},
		"another commit, and that added": {own: get + "git -C far/lib checkout -q HEAD~1; git add --sparse far/lib", left: "far/lib"},
		"an edit":                        {own: get + "echo more >> far/lib/lib", says: "子模块 far/lib 里没提交的改动：lib"},
	} {
		for _, how := range []string{"", ", in a copy of an older version"} {
			if how != "" && name != "another commit" {
				continue
			}
			t.Run(name+how, func(t *testing.T) {
				t.Parallel()
				o := newOwnDir(t, first)
				if how == "" {
					o = o.asGiven()
				}
				o.own("set -e; " + c.own)
				before, own := look(t, o.RepoRoot), look(t, o.WorktreePath)
				res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, "")
				if err != nil || res.Cleaned || len(res.Files) > 0 || strings.Join(res.Left, " ") != c.left || !strings.Contains(res.Problem+res.Why[c.left], c.says) || res.Problem+res.Why[c.left] == "" {
					t.Errorf("%+v, %v", res, err)
				}
				wantOnly(t, nil, before, look(t, o.RepoRoot), nil)
				wantOnly(t, nil, own, look(t, o.WorktreePath), nil)
			})
		}
	}
}

// The conversation works where the owner does, on what he has there although it is
// not to be checked out, and has not committed. All of it comes back, and the next
// turn is told of as if nothing had been.
func TestUndoOutsideOfASparseCheckout(t *testing.T) {
	t.Parallel()
	const edited = "mkdir far; echo 'hours of work' > far/plan.md"
	for name, c := range map[string]struct {
		first, mine, script string
		changes             []string
		brings              []string // which stay checked out, as Git has them
	}{
		"each in its own way": {
			first:   "mkdir in far; echo x > in/x; for f in back into more moved plan; do echo old > far/$f; done; git add -A; git commit -qm start; git sparse-checkout set in; ",
			mine:    "mkdir far; for f in back into mine more moved plan; do echo \"hours of work on $f\" > far/$f; done",
			script:  "rm far/plan far/mine; mv far/moved far/moved2; mv far/into in/into; git checkout -q --ignore-skip-worktree-bits HEAD -- far/back; echo more >> far/more",
			changes: []string{"added far/moved2 +1 -0", "added in/into +1 -0", "deleted far/into +0 -1", "deleted far/mine +0 -1", "deleted far/moved +0 -1", "deleted far/plan +0 -1", "modified far/back +1 -1", "modified far/more +1 -0"},
		},
		"all of it is tidied away":           {mine: edited, script: "rm -rf far", changes: []string{"deleted far/plan.md +0 -1"}},
		"Git tidies it away":                 {mine: edited, script: "rm -rf far; git sparse-checkout reapply", changes: []string{"deleted far/plan.md +0 -1"}},
		"one that was not there is edited":   {mine: "true", script: "mkdir far; echo work > far/plan.md", changes: []string{"modified far/plan.md +1 -1"}, brings: []string{"far/plan.md"}},
		"all is checked out, and one edited": {mine: "true", script: "git sparse-checkout disable; echo work > far/plan.md", changes: []string{"modified far/plan.md +1 -1"}, brings: []string{"far/plan.md", "far/two"}},
		"all is checked out, and one gone":   {mine: "true", script: "git sparse-checkout disable; rm far/two", changes: []string{"deleted far/two +0 -1"}, brings: []string{"far/plan.md", "far/two"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, git := newChangesRig(t)
			sh(t, r.repo, identity+cmp.Or(c.first, farOut)+c.mine)
			before, status := files(t, r.repo), git("status", "--porcelain")
			for _, name := range c.brings {
				before[name] = "-rw-r--r-- " + git("show", "HEAD:"+name) + "\n"
			}
			for range 2 { // the first undo leaves nothing behind that changes how the second turn is told of
				r.turn(c.script)
				r.wantFiles(c.changes...)
				var names []string
				for _, change := range c.changes {
					names = append(names, strings.Fields(change)[1])
				}
				slices.Sort(names)
				r.wantUndone(names...)
				wantOnly(t, nil, before, files(t, r.repo), nil)
				if got := git("status", "--porcelain"); got != status {
					t.Errorf("Git had %q to say before, and now %q", status, got)
				}
			}
		})
	}
}

// What the owner has outside of what he has checked out is in a new copy too, so
// that the conversation goes on from there.
func TestCopyHasWhatIsOutsideOfASparseCheckout(t *testing.T) {
	t.Parallel()
	o := newOwnDir(t, farOut)
	o.repo("git checkout -q --ignore-skip-worktree-bits HEAD -- far/two; echo 'hours of work' > far/plan.md; echo mine > far/mine.md; echo '*[1]' > 'far/[1]*.md'")
	o.asGiven()
	want, got := look(t, o.RepoRoot), look(t, o.WorktreePath)
	wantOnly(t, nil, want, got, nil)
	if diff, err := DiffWorktree(t.Context(), o.WorktreeRecord); err != nil || len(diff.Files) > 0 {
		t.Errorf("%+v, %v", diff.Files, err)
	}
	o.own("echo more >> far/plan.md; rm far/mine.md far/two")
	if diff, res := o.putsBack(); !slices.Equal(res.Files, []string{"far/mine.md", "far/plan.md", "far/two"}) || !slices.Equal(diff.Less, []string{"far/mine.md", "far/two"}) || !res.Cleaned {
		t.Fatalf("%+v %+v", diff, res)
	}
	delete(want, "far/mine.md")
	delete(want, "far/two")
	want["far/plan.md"] += "more\n"
	wantOnly(t, nil, want, look(t, o.RepoRoot), nil)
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
