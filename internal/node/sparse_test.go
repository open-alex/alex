package node

import (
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
	const committed = "mkdir -p far; echo work > far/plan.md; git add --sparse far; git commit -qm work; "
	const all, away = "git sparse-checkout disable", "; git add --sparse far; git commit -qm mine; git sparse-checkout reapply"
	for name, c := range map[string]struct {
		first, own, repo string
		files, less      []string
		stays            map[string]string
		mine, his        string   // what is done about those that stay
		then             []string // and which go after that
	}{
		"removed":                               {own: have + "rm far/plan.md", stays: map[string]string{"far/plan.md": leftOut}, mine: all, then: []string{"far/plan.md"}},
		"all of it removed":                     {own: have + "echo y > in/y; rm -r far", files: []string{"in/y"}, stays: map[string]string{"far/plan.md": leftOut, "far/two": leftOut}, mine: all, then: []string{"far/plan.md", "far/two"}},
		"renamed":                               {own: have + "mv far/plan.md far/plan2.md", files: []string{"far/plan2.md"}, stays: map[string]string{"far/plan.md": leftOut}, mine: all, then: []string{"far/plan.md"}},
		"renamed into what is checked out":      {own: have + "mv far/plan.md in/plan.md", files: []string{"in/plan.md"}, stays: map[string]string{"far/plan.md": leftOut}, mine: all, then: []string{"far/plan.md"}},
		"committed, then removed":               {own: committed + "git status >/dev/null; rm far/plan.md", stays: map[string]string{"far/plan.md": leftOut}, mine: all, then: []string{"far/plan.md"}},
		"committed, then renamed":               {own: committed + "git status >/dev/null; mv far/plan.md far/plan2.md", files: []string{"far/plan2.md"}, stays: map[string]string{"far/plan.md": leftOut}, mine: all, then: []string{"far/plan.md"}},
		"the removal committed":                 {own: have + "git rm -q --sparse far/plan.md; git commit -qm less", stays: map[string]string{"far/plan.md": leftOut}, mine: all, then: []string{"far/plan.md"}},
		"new, committed and removed":            {own: "mkdir far; echo n > far/n; git add --sparse far; git commit -qm n; rm far/n"},
		"removed, and he has it":                {own: have + "rm far/plan.md", repo: all, files: []string{"far/plan.md"}, less: []string{"far/plan.md"}},
		"renamed, and he has it":                {own: have + "mv far/plan.md far/plan2.md", repo: all, files: []string{"far/plan.md", "far/plan2.md"}, less: []string{"far/plan.md（改名为 far/plan2.md）"}},
		"a file in the place of all":            {own: "echo x > far", files: []string{"far"}, stays: map[string]string{"far/plan.md": leftOut, "far/two": leftOut}},
		"a file for a directory he has":         {own: "echo x > far", repo: all, files: []string{"far", "far/plan.md", "far/two"}, less: []string{"far/plan.md", "far/two"}},
		"a directory for a file he has":         {own: "mkdir -p far/plan.md; echo a > far/plan.md/a", repo: all, files: []string{"far/plan.md", "far/plan.md/a"}, less: []string{"far/plan.md"}},
		"only in a commit":                      {own: committed + "git sparse-checkout reapply; test ! -e far", stays: map[string]string{"far/plan.md": onlyInGit}, his: all, then: []string{"far/plan.md"}},
		"only staged":                           {own: "git update-index --cacheinfo 100644,$(echo work | git hash-object -w --stdin),far/plan.md; git update-index --skip-worktree far/plan.md", stays: map[string]string{"far/plan.md": onlyInGit}, his: "git checkout -q --ignore-skip-worktree-bits -- far", then: []string{"far/plan.md"}},
		"a new one only in a commit":            {own: "mkdir far; echo n > far/n; git add --sparse far; git commit -qm n; echo y > in/y; git sparse-checkout reapply; test ! -e far", files: []string{"in/y"}, stays: map[string]string{"far/n": onlyInGit}, his: all, then: []string{"far/n"}},
		"he has gone on with it in Git":         {own: "mkdir far; echo work > far/plan.md", repo: "mkdir far; echo mine > far/plan.md" + away, stays: map[string]string{"far/plan.md": ahead}},
		"he has made one of that name in Git":   {own: "mkdir far; echo theirs > far/n", repo: "mkdir far; echo mine > far/n" + away, stays: map[string]string{"far/n": ahead}},
		"he has made just the same in Git":      {own: "mkdir far; echo work > far/plan.md; echo n > far/n", repo: "mkdir far; echo work > far/plan.md; echo n > far/n" + away, files: []string{"far/n", "far/plan.md"}},
		"he has gone on, and it is removed":     {own: have + "rm far/plan.md", repo: "mkdir far; echo mine > far/plan.md" + away, stays: map[string]string{"far/plan.md": leftOut}},
		"new, and gone on with after a commit":  {own: "mkdir far; echo n > far/n; git add --sparse far; git commit -qm n; echo more >> far/n", files: []string{"far/n"}},
		"staged, and gone on with":              {own: "mkdir far; echo work > far/plan.md; git add --sparse -A; echo more >> far/plan.md", repo: all, files: []string{"far/plan.md"}},
		"who may run it":                        {own: have + "chmod +x far/plan.md", files: []string{"far/plan.md"}},
		"links":                                 {own: "mkdir far; ln -s ../in/x far/link; ln -s ../in far/dir", files: []string{"far/dir", "far/link"}},
		"expected outside of the patterns":      {first: farOut + "git config sparse.expectFilesOutsideOfPatterns true; ", own: "mkdir far; echo work > far/plan.md; echo n > far/n", files: []string{"far/n", "far/plan.md"}},
		"a sparse index":                        {first: farOut + "git sparse-checkout set --sparse-index in; ", own: have + "echo work > far/plan.md; echo n > far/n; rm far/two", files: []string{"far/n", "far/plan.md"}, stays: map[string]string{"far/two": leftOut}, mine: all, then: []string{"far/two"}},
		"by pattern":                            {first: sparse + "; git sparse-checkout set --no-cone '/in/*' /z; echo z > z; ", own: have + "echo work > far/plan.md; mv far/two far/three", files: []string{"far/plan.md", "far/three"}, stays: map[string]string{"far/two": leftOut}, mine: all, then: []string{"far/two"}},
		"names that need care":                  {own: "mkdir far 'a b'; printf x > 'far/ä \"q\" [x]*.md'; printf y > \"a b/$(printf 'new\\nline')\"; echo m > ':(top)x'", files: []string{":(top)x", "a b/new\nline", "far/ä \"q\" [x]*.md"}},
		"all sorts, in it and outside":          {own: have + "echo work > far/plan.md; rm far/two; echo n > far/n; echo more >> in/x; rm z; echo y > in/y", files: []string{"far/n", "far/plan.md", "in/x", "in/y", "z"}, less: []string{"z"}, stays: map[string]string{"far/two": leftOut}, mine: all, then: []string{"far/two"}},
		"something of his is where it is to go": {own: "mkdir far; echo work > far/plan.md", repo: "echo mine > far", stays: map[string]string{"far/plan.md": elsewhere}},
	} {
		for _, how := range []string{"", ", in a copy of an older version"} {
			t.Run(name+how, func(t *testing.T) {
				t.Parallel()
				if c.first == "" {
					c.first = farOut
				}
				o := newOwnDir(t, c.first)
				if how == "" {
					o = o.asGiven()
				}
				o.own("set -e; " + c.own)
				if c.repo != "" {
					o.repo("set -e; " + c.repo)
				}
				before, want := files(t, o.RepoRoot), files(t, o.WorktreePath)
				diff, res := o.putsBack()
				var left []string
				why := map[string]string{}
				for name, reason := range c.stays {
					left, why[name] = append(left, name), reasons[reason]
				}
				if slices.Sort(left); !slices.Equal(diff.Less, c.less) || !slices.Equal(res.Files, c.files) || !slices.Equal(res.Left, left) || res.Cleaned != (len(left) == 0) || isDir(o.WorktreePath) != (len(left) > 0) {
					t.Fatalf("announces %+v, and then %+v", diff, res)
				}
				for name, reason := range why {
					if res.Why[name] != reason || diff.Clash == nil {
						t.Errorf("says of %s: %q", name, res.Why[name])
					}
				}
				wantOnly(t, want, before, files(t, o.RepoRoot), c.files)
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
		mine, script string
		changes      []string
	}{
		"an edit of his is removed":          {edited, "rm far/plan.md", []string{"deleted far/plan.md +0 -1"}},
		"his file is removed":                {"mkdir far; echo 'hours of work' > far/mine.md", "rm far/mine.md", []string{"deleted far/mine.md +0 -1"}},
		"an edit of his is renamed":          {edited, "mv far/plan.md far/plan2.md", []string{"added far/plan2.md +1 -0", "deleted far/plan.md +0 -1"}},
		"it is renamed into the checkout":    {edited, "mv far/plan.md in/plan.md", []string{"added in/plan.md +1 -0", "deleted far/plan.md +0 -1"}},
		"an edit of his is put back":         {edited, "git checkout -q --ignore-skip-worktree-bits HEAD -- far/plan.md", []string{"modified far/plan.md +1 -1"}},
		"all of it is tidied away":           {edited, "rm -rf far", []string{"deleted far/plan.md +0 -1"}},
		"Git tidies it away":                 {edited, "rm -rf far; git sparse-checkout reapply", []string{"deleted far/plan.md +0 -1"}},
		"it is edited once more":             {edited, "echo more >> far/plan.md", []string{"modified far/plan.md +1 -0"}},
		"one that was not there is edited":   {"true", "mkdir far; echo work > far/plan.md", []string{"modified far/plan.md +1 -1"}},
		"all is checked out, and one edited": {"true", "git sparse-checkout disable; echo work > far/plan.md", []string{"modified far/plan.md +1 -1"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, git := newChangesRig(t)
			sh(t, r.repo, identity+farOut+c.mine)
			before, status := files(t, r.repo), git("status", "--porcelain")
			if name == "one that was not there is edited" || strings.Contains(c.script, "disable") { // as Git has it
				before["far/plan.md"] = "-rw-r--r-- old\n"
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
				now := files(t, r.repo)
				if strings.Contains(c.script, "disable") { // that has brought it
					delete(now, "far/two")
				}
				wantOnly(t, nil, before, now, nil)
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
		"another text":        {"echo pointer > new.bin", []string{"new.bin"}},
		"gone":                {"rm new.bin", []string{"new.bin"}},
		"not to be run":       {"chmod -x run", []string{"run"}},
		"another link":        {"ln -sf nowhere link", []string{"link"}},
		"one is back":         {"echo back > old.txt", []string{"old.txt"}},
		"both changes":        {"echo other >> both.txt", []string{"both.txt"}},
		"several":             {"rm link; echo pointer > new.bin", []string{"link", "new.bin"}},
		"nothing":             {"true", nil},
		"what was not in it":  {"echo more >> main.txt", nil},
		"cannot be looked at": {"rm new.bin; mkdir new.bin; echo x > new.bin/x", []string{"new.bin"}},
	} {
		for _, how := range []string{"", ", in a copy of an older version"} {
			t.Run(name+how, func(t *testing.T) {
				t.Parallel()
				o := newOwnDir(t, "echo o > old.txt; printf '1\\n2\\n3\\n4\\n5\\n6\\n7\\n' > both.txt; echo r > run; ")
				if how == "" {
					o = o.asGiven()
				}
				o.own("printf 'big\\0one' > new.bin; ln -s main.txt link; rm old.txt; sed s/1/one/ both.txt > x; mv x both.txt; chmod +x run")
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
