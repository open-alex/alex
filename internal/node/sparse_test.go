package node

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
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

// One of each kind. Nothing is undone in such a repository and no copy is made of it;
// where there is a copy from before, nothing comes out of it. He is told the same
// everywhere, and no file is touched.
func TestSpecialRepositories(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		first string
		why   why
	}{
		"a sparse checkout":   {sparse, whyPartly},
		"a partial clone":     {"git config remote.origin.promisor true", whyPartly},
		"Git LFS":             {"git config filter.lfs.clean cat; echo '*.bin filter=lfs' > .gitattributes; echo x > a.bin", whyRewrites},
		"a filter of his own": {"git config filter.strip.clean 'sed /^out:/d'; mkdir in; echo '*.ipynb filter=strip' > in/.gitattributes; echo code > in/a.ipynb; git add -A; " + identity + "git commit -qm rule", whyRewrites},
		"a rule in no commit": {"echo '*.ipynb filter=strip' > .git/info/attributes", whyRewrites},
		"a submodule":         {withSub, whyInside},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, git := newChangesRig(t)
			const work = "echo 口径二 > 账单.md; echo x > new.txt; rm mine.txt"
			old := ownDir{t, WorktreeRecord{SessionID: "ses_old", RepoRoot: r.repo, WorktreePath: filepath.Join(t.TempDir(), "old")}}
			if err := newCopy(t.Context(), r.repo, old.WorktreePath); err != nil {
				t.Fatal(err)
			}
			old.own(work)
			old.repo(c.first)
			why := "这个仓库" + say.T(special[c.why])

			// In his own directory.
			r.turn(work)
			his, copied, copies := look(t, r.repo), look(t, old.WorktreePath), git("worktree", "list")
			r.wantRefused(why + "，撤不了，请自己用 git")
			if diff, refused := r.ask(); refused != nil || diff.CanUndo || diff.UndoNote != why+"，撤不了，请自己用 git" || len(diff.Files) != 3 {
				t.Errorf("shows %+v, %v", diff, refused)
			}

			// In a new copy.
			r.begin("echo y > other.txt", auto)
			if kind, end := r.event(protocol.EventSessionCompleted, protocol.EventSessionError); kind != protocol.EventSessionError || !strings.HasPrefix(fmt.Sprint(end["message"]), r.repo+" "+why+"，副本里的改动会放不回来，所以没有另开副本") || isDir(r.own()) {
				t.Errorf("%s: %v", kind, end)
			}

			// In the one from before.
			says := why + "，副本里的改动放不回去。请到副本 " + old.WorktreePath + " 里看，自己合过来"
			if _, err := DiffWorktree(t.Context(), old.WorktreeRecord); said(err) != says {
				t.Errorf("shows: %v", err)
			}
			if res, err := MergeWorktree(t.Context(), old.WorktreeRecord, false, AnyIgnored); said(err) != says || len(res.Files) > 0 {
				t.Errorf("%+v, %v", res, err)
			}
			if err := CleanWorktree(t.Context(), old.WorktreeRecord, false, AnyIgnored); !strings.Contains(said(err), says) {
				t.Errorf("goes without a word: %v", err)
			}
			wantOnly(t, nil, his, look(t, r.repo), nil)
			wantOnly(t, nil, copied, look(t, old.WorktreePath), nil)
			if now := git("worktree", "list"); now != copies {
				t.Errorf("there is %q, was %q", now, copies)
			}
		})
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
