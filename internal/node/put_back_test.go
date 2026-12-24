package node

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// agrees puts a copy back once the owner has seen what that does.
func (r *changesRig) agrees() (WorktreeDiff, WorktreeMergeResult) {
	r.t.Helper()
	diff, problem := r.ask()
	if problem != nil {
		r.t.Fatal(problem.Message)
	}
	res, refused := r.calls(protocol.MethodPutBack, protocol.TurnUndoRequest{Agreed: diff.Key})
	if refused != "" {
		r.t.Fatalf("refused after %+v: %s", diff, refused)
	}
	return diff, res
}

// theirs is what the copy holds, once it is his: who may read a file of his is not
// changed by what is in it.
func (r *changesRig) theirs() map[string]string {
	r.t.Helper()
	his, own := look(r.t, r.repo), look(r.t, r.own())
	for name, was := range his {
		if is, ok := own[name]; ok && was[0] == '-' && is[0] == '-' && was[3] == is[3] {
			own[name] = was[:10] + is[10:]
		}
	}
	return own
}

// Git is told to ignore files of the owner's, or he keeps some it ignores. Neither
// means that the conversation has removed them.
func TestIgnoredMeanwhileIsNotRemoved(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		first, turn string
		files       []string
	}{
		"data the conversation has Git ignore": {first: "mkdir data; echo precious > data/x.csv; echo p2 > data/y.csv", turn: "echo 'data/' > .gitignore", files: []string{".gitignore"}},
		"and commits that":                     {first: "mkdir data; echo precious > data/x.csv", turn: "echo 'data/' > .gitignore; git add .gitignore; " + identity + "git commit -qm ignore", files: []string{".gitignore"}},
		"staged by force, and not touched":     {first: "echo '*.log' > .gitignore; echo forced > keep.log; git add -f keep.log", turn: "echo 2 > 账单.md", files: []string{"账单.md"}},
		"and edited":                           {first: "mkdir data; echo precious > data/x.csv; echo p2 > data/y.csv", turn: "echo 'data/' > .gitignore; echo more >> data/x.csv", files: []string{".gitignore", "data/x.csv"}},
		"added by the conversation, by force":  {first: "echo '*.log' > .gitignore", turn: "echo forced > new.log; git add -f new.log", files: []string{"new.log"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, _, _ := newCopyRig(t)
			sh(t, r.repo, c.first)
			r.turn(c.turn, auto)
			before, want := look(t, r.repo), r.theirs()
			diff, _ := r.ask()
			if len(diff.Less)+len(diff.Ignored) > 0 {
				t.Errorf("announces that %q go, and %q with the copy", diff.Less, diff.Ignored)
			}
			res := r.wantBack(c.files...) // one press is enough
			if !res.Cleaned || len(res.Less) > 0 {
				t.Errorf("%+v", res)
			}
			wantOnly(t, want, before, look(t, r.repo), c.files)
		})
	}
	// What is new in there only the copy has.
	r, _, _ := newCopyRig(t)
	sh(t, r.repo, "mkdir data; echo precious > data/x.csv")
	r.turn("echo 'data/' > .gitignore; echo new > data/new.csv", auto)
	if _, refused := r.calls(protocol.MethodPutBack, protocol.TurnUndoRequest{}); !strings.Contains(refused, "data/new.csv") || strings.Contains(refused, "x.csv") {
		t.Fatalf("refused with %q", refused)
	}
	if diff, res := r.agrees(); !slices.Equal(diff.Ignored, []string{"data/new.csv"}) || !res.Cleaned {
		t.Fatalf("%+v %+v", diff, res)
	}
	r.wantText("data/x.csv", "precious\n")
}

// Files of the owner's go only once he has seen which.
func TestPutBackRemovesOnlyWhatHeHasSeen(t *testing.T) {
	t.Parallel()
	r, git, _ := newCopyRig(t)
	sh(t, r.repo, "mkdir old; echo a > old/a; echo b > old/b; echo long enough to be found again > name; chmod 600 old/a")
	git("add", "old/a")
	r.turn("rm -r old; mv name other; echo 2 > 账单.md", auto)
	before := look(t, r.repo)
	_, refused := r.calls(protocol.MethodPutBack, protocol.TurnUndoRequest{})
	for _, s := range []string{"会从你的目录里删掉", "old/a", "old/b", "name（改名为 other）", "看过再确认"} {
		if !strings.Contains(refused, s) {
			t.Errorf("does not say %q: %q", s, refused)
		}
	}
	wantOnly(t, nil, before, look(t, r.repo), nil)
	diff, _ := r.ask()
	less := []string{"name（改名为 other）", "old/a", "old/b"}
	if !slices.Equal(diff.Less, less) {
		t.Fatalf("announces %q", diff.Less)
	}

	// One more is to go, or one of them has changed, and he has not seen that.
	put(t, r.repo, "old/b", "the owner went on\n")
	before = look(t, r.repo)
	if _, refused := r.calls(protocol.MethodPutBack, protocol.TurnUndoRequest{Agreed: diff.Key}); !strings.Contains(refused, "和刚才列出的不一样了") || !strings.Contains(refused, "old/a") || strings.Contains(refused, "old/b") {
		t.Fatalf("refused with %q", refused)
	}
	wantOnly(t, nil, before, look(t, r.repo), nil)
	diff, res := r.agrees()
	if want := []string{less[0], less[1]}; !slices.Equal(diff.Less, want) || !slices.Equal(res.Less, want) || !slices.Equal(res.Left, []string{"old/b"}) || res.Cleaned {
		t.Fatalf("announces %q, %+v", diff.Less, res)
	}
	r.wantText("old/b", "the owner went on\n")
	r.wantText("old/a", "")
	kept := look(t, res.Aside)
	if kept["old/a"] != before["old/a"] || kept["name"] != before["name"] || len(kept) != 3 {
		t.Fatalf("keeps %q", kept)
	}
	put(t, r.repo, "old/b", "b\n")
	if _, res := r.agrees(); !res.Cleaned || isDir(filepath.Join(r.repo, "old")) {
		t.Fatalf("%+v", res)
	}
}

// A file becomes a directory, a directory a file, and a link either.
func TestPutBackOfOneThingInThePlaceOfAnother(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		first, turn, repo string
		left              []string
	}{
		"a file becomes a directory":       {turn: "rm draft.txt; mkdir -p draft.txt/deep; echo in > draft.txt/a; echo in > draft.txt/deep/b"},
		"a directory becomes a file":       {first: "mkdir -p lib/deep; echo a > lib/a; echo b > lib/deep/b; chmod 700 lib", turn: "rm -r lib; echo one > lib"},
		"a link becomes a directory":       {first: "mkdir real; echo r > real/f; ln -s real linkdir", turn: "rm linkdir; mkdir linkdir; echo q > linkdir/f"},
		"a link to elsewhere does":         {first: "ln -s \"$OUT\" outside", turn: "rm outside; mkdir outside; echo x > outside/f"},
		"a directory becomes a link":       {first: "mkdir lib; echo a > lib/a", turn: "rm -r lib; ln -s mine.txt lib"},
		"a link leads elsewhere":           {first: "ln -s mine.txt l", turn: "ln -sf draft.txt l"},
		"his directory has more in it":     {first: "echo '*.log' > .gitignore; mkdir lib; echo a > lib/a; echo b > lib/b.log", turn: "rm -r lib; echo one > lib; echo 2 > 账单.md", left: []string{"lib", "lib/a"}},
		"or an empty one":                  {first: "mkdir -p lib/empty; echo a > lib/a", turn: "rm -r lib; echo one > lib", left: []string{"lib", "lib/a"}},
		"and he has gone on in it":         {first: "mkdir lib; echo a > lib/a", turn: "rm -r lib; echo one > lib; echo 2 > 账单.md", repo: "echo a2 > lib/a", left: []string{"lib", "lib/a"}},
		"he has gone on with the file":     {turn: "rm draft.txt; mkdir draft.txt; echo in > draft.txt/a", repo: "echo more >> draft.txt", left: []string{"draft.txt", "draft.txt/a"}},
		"his is a link to elsewhere now":   {first: "mkdir lib; echo a > lib/a", turn: "echo a2 > lib/a", repo: "mv lib \"$OUT/lib\"; ln -s \"$OUT/lib\" lib", left: []string{"lib/a"}},
		"and what is in it was to be gone": {first: "mkdir lib; echo a > lib/a", turn: "rm lib/a; echo 2 > 账单.md", repo: "mv lib \"$OUT/lib\"; ln -s \"$OUT/lib\" lib"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, _, _ := newCopyRig(t)
			out := t.TempDir()
			put(t, out, "f", "of somebody else\n")
			env := "OUT='" + out + "'; "
			sh(t, r.repo, env+c.first)
			r.turn(c.turn, auto)
			sh(t, r.repo, env+c.repo)
			before, want, outside := look(t, r.repo), r.theirs(), look(t, out)
			diff, res := r.agrees()
			if slices.Sort(res.Left); !slices.Equal(res.Left, c.left) || res.Cleaned != (len(c.left) == 0) || res.Problem != "" {
				t.Fatalf("announces %+v, %+v", diff, res)
			}
			got := look(t, r.repo)
			for _, name := range c.left { // as it was, whatever else came
				if got[name] != before[name] {
					t.Errorf("%s: now %q, was %q", name, got[name], before[name])
				}
			}
			if len(c.left) == 0 && c.repo == "" {
				wantOnly(t, nil, want, got, nil)
			}
			wantOnly(t, nil, outside, look(t, out), nil)
		})
	}
}

// A repository somewhere in his directory is nothing the conversation has changed,
// unless it has.
func TestPutBackPastAnotherRepository(t *testing.T) {
	t.Parallel()
	const inner = "git init -q inner; (cd inner; echo z > z; git add -A; " + identity + "git commit -qm in)"
	sub := t.TempDir()
	sh(t, sub, "git init -q sub; cd sub; echo 1 > s; git add -A; "+identity+"git commit -qm one; echo 2 > s; git commit -qam two")
	withSub := "git -c protocol.file.allow=always submodule --quiet add '" + sub + "/sub' sub; " + identity + "git commit -qm sub -- .gitmodules sub; "
	for name, c := range map[string]struct {
		first, turn string
		left        []string
	}{
		"one that is not a submodule":             {first: inner, turn: "ls inner"},
		"and its place is gone":                   {first: inner, turn: "rmdir inner"},
		"one with no commit yet":                  {first: "git init -q inner; echo z > inner/z"},
		"a worktree of an executor":               {first: "git worktree add -q --detach .claude/worktrees/a HEAD"},
		"a submodule at another commit":           {first: withSub + "cd sub; git checkout -q HEAD^"},
		"the conversation writes in its place":    {first: inner, turn: "echo x > inner/x", left: []string{"inner/x"}},
		"it makes one":                            {turn: "git init -q nest; cd nest; echo x > x; git add x; " + identity + "git commit -qm x; cd ..", left: []string{"nest/"}},
		"it makes one, and commits nothing there": {turn: "mkdir deep; git init -q deep/nest; echo x > deep/nest/x", left: []string{"deep/nest/"}},
		"it moves the submodule on":               {first: withSub + "cd sub; git checkout -q HEAD^", turn: "git -c protocol.file.allow=always submodule --quiet update --init", left: []string{"sub"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, _, _ := newCopyRig(t)
			sh(t, r.repo, c.first)
			r.turn(c.turn+"\necho 2 > 账单.md", auto)
			before, want, own := look(t, r.repo), r.theirs(), look(t, r.own())
			diff, _ := r.ask()
			res := r.wantBack("账单.md")
			if !slices.Equal(diff.Clash, c.left) || !slices.Equal(res.Left, c.left) || res.Cleaned != (len(c.left) == 0) {
				t.Errorf("announces %q, %+v", diff.Clash, res)
			}
			for _, name := range c.left {
				if !strings.Contains(diff.Why[name], "另一个仓库") {
					t.Errorf("says of %s: %q", name, diff.Why[name])
				}
			}
			wantOnly(t, want, before, look(t, r.repo), []string{"账单.md"})
			if len(c.left) > 0 {
				wantOnly(t, nil, own, look(t, r.own()), nil)
			}
		})
	}
}

// Two names that differ in big and small letters only are one file here. Neither
// may take the other along.
func TestPutBackOfANameInOtherLetters(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "darwin" {
		t.Skip("names differ by case")
	}
	for name, turn := range map[string]string{
		"moved":              "mv README.md readme.md",
		"moved in Git":       "git mv README.md readme.md",
		"and edited":         "git mv README.md readme.md; echo more >> readme.md",
		"and committed":      "git mv README.md readme.md; echo more >> readme.md; " + identity + "git commit -qam name",
		"with its directory": "mv Docs docs; mv README.md docs/readme.md; echo n > docs/new",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, git, _ := newCopyRig(t)
			sh(t, r.repo, "echo hello, this is what it is about > README.md; mkdir -p Docs/Deep; echo a > Docs/a; echo b > Docs/Deep/b")
			git("add", "README.md", "Docs")
			git("-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "readme")
			r.turn(turn, auto)
			want := r.theirs()
			diff, res := r.agrees()
			if !res.Cleaned || len(diff.Files) == 0 {
				t.Fatalf("%+v %+v", diff, res)
			}
			wantOnly(t, nil, want, look(t, r.repo), nil)
		})
	}
	// He has a file by the new name already, or has given it himself.
	r, _, _ := newCopyRig(t)
	sh(t, r.repo, "echo a > A.txt; echo b > B.txt")
	r.turn("mv A.txt a.txt; echo more >> a.txt; mv B.txt b.txt", auto)
	sh(t, r.repo, "mv A.txt x; mv x a.txt; echo mine >> B.txt")
	res := r.wantBack("a.txt", "b.txt")
	if !res.Cleaned {
		t.Fatalf("%+v", res)
	}
	names := []string{}
	for name := range look(t, r.repo) {
		names = append(names, name)
	}
	if !slices.Contains(names, "a.txt") || !slices.Contains(names, "b.txt") || len(names) != 5 {
		t.Fatalf("has %q", names)
	}
	r.wantText("a.txt", "a\nmore\n")
	r.wantText("b.txt", "b\nmine\n")
}

// It breaks off at every step there is, because the device is gone or something
// goes wrong. The owner has all or nothing of it, the copy stays until he has all,
// and the next time it goes through.
func TestPutBackThatBreaksOff(t *testing.T) {
	t.Parallel()
	const first = "mkdir -p lib/deep old; echo a > lib/a; echo b > lib/deep/b; echo o > old/o; chmod 700 lib; printf 'one\\n2\\n3\\n4\\n5\\n6\\nseven\\n' > both.txt; echo x > Big.txt; "
	const turn = "rm -r lib old; echo one > lib; rm draft.txt; mkdir draft.txt; echo in > draft.txt/a; sed s/one/ONE/ both.txt > x; mv x both.txt; mv Big.txt big.txt; mkdir new; echo n > new/n; echo 2 > 账单.md"
	const lanes = 4 // each takes every fourth step, all the way
	for _, how := range []string{"the device is gone", "something goes wrong"} {
		for lane := 1; lane <= lanes; lane++ {
			t.Run(fmt.Sprintf("%s %d", how, lane), func(t *testing.T) {
				t.Parallel()
				r, _, _ := newCopyRig(t)
				sh(t, r.repo, first)
				r.turn(turn, auto)
				sh(t, r.repo, "sed s/seven/SEVEN/ both.txt > x; mv x both.txt")
				want, before, own := r.theirs(), look(t, r.repo), look(t, r.own())
				key := ""
				for at := lane; ; at += lanes {
					if at > 60 {
						t.Fatal("it never gets through")
					}
					if key == "" { // nothing has changed otherwise, and he need not look again
						diff, _ := r.ask()
						key = diff.Key
					}
					steps := 0
					r.d.onUndo = func(step string, _ int) error {
						if step == "compare" { // he has all of it by then
							return nil
						}
						if steps++; steps != at {
							return nil
						}
						if how == "the device is gone" {
							panic(how)
						}
						return errors.New("no more")
					}
					var res WorktreeMergeResult
					var err error
					died := true
					func() {
						defer func() { _ = recover() }()
						res, err = r.d.putBack(t.Context(), protocol.TurnUndoRequest{SessionID: "ses", Agreed: key})
						died = false
					}()
					r.d.onUndo = nil
					if !died && err == nil {
						if !res.Cleaned || steps >= at || at < 15 {
							t.Fatalf("after %d of %d: %+v", at, steps, res)
						}
						break
					}
					wantOnly(t, nil, own, look(t, r.own()), nil)
					if died {
						r.d.leaves(t.Context(), "") // as at the start of the device
						switch at / lanes % 3 {
						case 0:
							if err := r.d.settleUndos(t.Context()); err != nil {
								t.Fatalf("%d: %v", at, err)
							}
							wantOnly(t, nil, before, look(t, r.repo), nil)
						case 1: // or he looks at once, without one
							key = ""
						case 2: // or goes on right away
						}
					} else {
						if !strings.HasSuffix(said(err), "一个文件都没有动") {
							t.Fatalf("%d: %v", at, err)
						}
						wantOnly(t, nil, before, look(t, r.repo), nil)
					}
				}
				want["both.txt"] = strings.Replace(before["both.txt"], "one", "ONE", 1)
				wantOnly(t, nil, want, look(t, r.repo), nil)
				if notes, _ := os.ReadDir(filepath.Join(r.repo, ".git", "alex", "putting-back")); len(notes) > 0 {
					t.Errorf("leaves notes: %v", notes)
				}
			})
		}
	}
}

// The owner goes on with a file while it is half done. What he has made stays, he
// is told where the other one is, and after that it goes on.
func TestPutBackThatBrokeOffAndHeWentOn(t *testing.T) {
	t.Parallel()
	r, _, _ := newCopyRig(t)
	r.turn("echo done >> draft.txt; echo 2 > 账单.md", auto)
	r.d.onUndo = func(step string, i int) error {
		if step == "move" && i == 1 {
			panic("the device is gone")
		}
		return nil
	}
	func() {
		defer func() { _ = recover() }()
		_, _ = r.d.putBack(t.Context(), protocol.TurnUndoRequest{SessionID: "ses"})
	}()
	r.d.onUndo = nil
	r.d.leaves(t.Context(), "")
	put(t, r.repo, "draft.txt", "what he writes now\n")
	if err := r.d.settleUndos(t.Context()); err == nil {
		t.Fatal("nobody has a word to say")
	}
	if _, refused := r.calls(protocol.MethodDropCopy, protocol.TurnUndoRequest{Force: true, Agreed: AnyIgnored}); !strings.Contains(refused, "draft.txt") || !isDir(r.own()) {
		t.Fatalf("lets the copy go: %q", refused)
	}
	r.wantText("draft.txt", "what he writes now\n")
	r.wantText("账单.md", "口径一\n")
	diff, _ := r.ask()
	res, refused := r.calls(protocol.MethodPutBack, protocol.TurnUndoRequest{Agreed: diff.Key})
	if refused != "" || !slices.Equal(res.Files, []string{"账单.md"}) || !slices.Equal(res.Left, []string{"draft.txt"}) {
		t.Fatalf("%+v %q", res, refused)
	}
	found := false
	_ = filepath.WalkDir(filepath.Join(r.repo, ".git", "alex", "undone"), func(name string, _ os.DirEntry, _ error) error {
		b, _ := os.ReadFile(name)
		found = found || string(b) == "half done\n"
		return nil
	})
	if !found {
		t.Error("what he had before is gone")
	}
}

// Files Git was told to take no notice of, and those outside of what is checked out.
func TestPutBackOfWhatGitLeavesOut(t *testing.T) {
	t.Parallel()
	const lines = "a\nb\nc\nd\ne\nf\ng\n"
	for _, flag := range []string{"--skip-worktree", "--assume-unchanged"} {
		t.Run(flag, func(t *testing.T) {
			t.Parallel()
			r, git, _ := newCopyRig(t)
			put(t, r.repo, "conf.json", lines)
			git("add", "conf.json")
			git("-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "conf")
			git("update-index", flag, "conf.json")
			put(t, r.repo, "conf.json", strings.Replace(lines, "g", "LOCAL", 1))
			r.turn("cat conf.json > seen; sed s/a/A/ conf.json > x; mv x conf.json", auto)
			res := r.wantBack("conf.json", "seen")
			if !res.Cleaned || len(res.Both) > 0 {
				t.Fatalf("%+v", res)
			}
			r.wantText("seen", "a\nb\nc\nd\ne\nf\nLOCAL\n") // the copy begins with what he has, not with what Git has
			r.wantText("conf.json", "A\nb\nc\nd\ne\nf\nLOCAL\n")
			if state := git("ls-files", "-v", "conf.json"); strings.HasPrefix(state, "H") {
				t.Fatalf("Git takes notice of it now: %s", state)
			}
		})
	}
}

// A turn that only looks goes by the copy too, whichever session it is.
func TestATurnThatOnlyLooksKeepsTheCopy(t *testing.T) {
	t.Parallel()
	r, _, ear := newCopyRig(t)
	r.turn("echo x > new.txt", auto, func(p *protocol.DispatchCommandParams) { p.SessionID = "ses_first" })
	own := filepath.Join(r.d.cfg.NodeDir, "worktrees", "ses_first")
	r.turn("cat new.txt", func(p *protocol.DispatchCommandParams) {
		p.SessionID, p.Follows, p.PermissionMode = "ses_look", "ses_first", domain.PermPlan
	})
	ear.wants(t, own, "你在一份副本里")
	r.turn("cat new.txt > again.txt", func(p *protocol.DispatchCommandParams) { p.Follows = "ses_look" })
	ear.wants(t, own, "你在一份副本里")
	r.wantFiles("added again.txt +1 -0", "added new.txt +1 -0")
	r.wantBack("again.txt", "new.txt")
}

// Where a file cannot be replaced without risk there is no copy in the first
// place: its work would never come back.
func TestNoCopyWhereNothingCanBePutBack(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("needs a disk of another kind")
	}
	t.Parallel()
	for name, elsewhere := range map[string]bool{"a disk that cannot": false, "the repository is on another one": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, _, _ := newCopyRig(t)
			if elsewhere {
				disk := newDisk(t, "20m", "APFS")
				sh(t, r.repo, "cp -R .git '"+disk+"/repo.git'; rm -r .git; echo 'gitdir: "+disk+"/repo.git' > .git")
			} else {
				r.onDisk("40m", "ExFAT", "echo a > a.txt")
			}
			before := look(t, r.repo)
			r.begin("echo x > new.txt", auto)
			kind, end := r.event(protocol.EventSessionCompleted, protocol.EventSessionError)
			if said, _ := end["message"].(string); kind != protocol.EventSessionError || !strings.Contains(said, "放不回来，所以没有另开副本") {
				t.Fatalf("ends with %s %v", kind, end)
			}
			if isDir(r.own()) {
				t.Fatal("there is one all the same")
			}
			wantOnly(t, nil, before, look(t, r.repo), nil)
		})
	}
}

// The disk is full before all of it is written. Nothing has moved then, and with
// room again it goes.
func TestPutBackOnAFullDisk(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("needs a small disk")
	}
	t.Parallel()
	r, _, _ := newCopyRig(t)
	r.onDisk("30m", "APFS", "echo base > a.txt; echo zebra > zebra.txt")
	put(t, r.repo, "draft.txt", "nowhere else\n")
	r.turn("echo more >> draft.txt; echo more >> a.txt; head -c 9000000 /dev/urandom > big.bin; echo more >> zebra.txt", auto)
	put(t, r.repo, "a.txt", "the owner's now\nbase\n")
	sh(t, r.repo, "i=0; while head -c 1000000 /dev/zero > .git/fill$i 2>/dev/null; do i=$((i+1)); done; rm .git/fill$i .git/fill0 .git/fill1")
	before, own := look(t, r.repo), look(t, r.own())
	res, refused := r.calls(protocol.MethodPutBack, protocol.TurnUndoRequest{})
	if !strings.Contains(refused, "磁盘满了") || !strings.HasSuffix(refused, "一个文件都没有动") {
		t.Fatalf("%+v %q", res, refused)
	}
	wantOnly(t, nil, before, look(t, r.repo), nil)
	wantOnly(t, nil, own, look(t, r.own()), nil)
	sh(t, r.repo, "rm .git/fill*")
	if res := r.wantBack("a.txt", "big.bin", "draft.txt", "zebra.txt"); !res.Cleaned || !slices.Equal(res.Both, []string{"a.txt"}) {
		t.Fatalf("%+v", res)
	}
	r.wantText("a.txt", "the owner's now\nbase\nmore\n")
}

// What he has not checked out he gets as a file. It is what the conversation has
// made of it, and nothing of his is there.
func TestPutBackOutsideOfASparseCheckout(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		own, repo string
		files     []string
	}{
		"an edit":           {own: "echo work > far/plan.md", files: []string{"far/plan.md"}},
		"an edit, and more": {own: "echo y > in/y; git add in/y; git commit -qm y; echo work > far/plan.md; echo z > in/z", files: []string{"far/plan.md", "in/y", "in/z"}},
		"an edit of what the owner has checked out": {own: "echo work > far/plan.md", repo: "git sparse-checkout disable", files: []string{"far/plan.md"}},
		"a new file":    {own: "echo work > far/new.md", files: []string{"far/new.md"}},
		"a link":        {own: "ln -s ../in/x far/plan.md", files: []string{"far/plan.md"}},
		"and committed": {own: "echo work > far/plan.md; git add --sparse far; git commit -qm work", files: []string{"far/plan.md"}},
	} {
		for _, how := range []string{"", ", in a copy of an older version"} {
			t.Run(name+how, func(t *testing.T) {
				t.Parallel()
				o := newOwnDir(t, sparse+"; echo z > z; ")
				if how == "" {
					sh(t, o.RepoRoot, "git worktree remove --force '"+o.WorktreePath+"'")
					if err := newCopy(t.Context(), o.RepoRoot, o.WorktreePath); err != nil {
						t.Fatal(err)
					}
				}
				o.own("mkdir -p far; " + c.own)
				o.repo(c.repo)
				diff, err := DiffWorktree(t.Context(), o.WorktreeRecord)
				if err != nil || len(diff.Files) != len(c.files) || len(diff.Clash)+len(diff.Less) > 0 {
					t.Fatalf("announces %+v, %v", diff, err)
				}
				before, want := look(t, o.RepoRoot), look(t, o.WorktreePath)
				res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, "")
				if slices.Sort(res.Files); err != nil || !res.Cleaned || !slices.Equal(res.Files, c.files) {
					t.Fatalf("%+v, %v", res, err)
				}
				wantOnly(t, want, before, look(t, o.RepoRoot), c.files)
			})
		}
	}
}

// The rules that turn a file into what Git keeps, and back, may be new, gone or not
// the same on both sides. His files are what the copy has, byte for byte.
func TestPutBackWithOtherRules(t *testing.T) {
	t.Parallel()
	const first = "git config filter.rot.clean 'tr a-z n-za-m'; git config filter.rot.smudge 'tr a-z n-za-m'; git config filter.rot.required true; echo b > b.bin; "
	const rule, file = "echo '*.bin filter=rot' > .gitattributes; ", "echo c > c.bin; "
	// Below, a file of rules in a directory changes together with what goes by it, and with one that does not.
	const below = first + "mkdir art; echo '*.bin filter=rot' > art/.gitattributes; echo a > art/a.bin; echo z > z.txt; echo r > README.md; "
	const more, hello = "echo '# note' >> art/.gitattributes; ", "echo hello > art/c.bin; "
	for name, c := range map[string]struct{ first, own, repo string }{
		"below, and a new file":           {first: below, own: more + hello},
		"below, and one after it":         {first: below, own: "echo '*.psd binary' >> art/.gitattributes; " + hello + "echo more >> z.txt"},
		"below, and one before it":        {first: below, own: more + hello + "echo more >> README.md"},
		"below, and a new one before it":  {first: below, own: more + hello + "echo more > NEW.md"},
		"below, and a new one after it":   {first: below, own: more + hello + "echo more > zz.md"},
		"below, and one that goes":        {first: below, own: more + hello + "rm z.txt"},
		"below, and an edit":              {first: below, own: more + "echo hello >> art/a.bin; echo more >> z.txt"},
		"below, and one to be run":        {first: below, own: more + "chmod +x art/a.bin; echo more >> README.md"},
		"below, and the rules to be run":  {first: below, own: "chmod +x art/.gitattributes; " + hello + "echo more >> README.md"},
		"below, and one further down":     {first: below, own: more + "mkdir art/deep; echo hello > art/deep/c.bin; echo more >> z.txt"},
		"below, and there are commits":    {first: below, own: "echo hi > hi; git add hi; git commit -qm hi; " + more + hello + "echo more >> z.txt"},
		"below, and all of it is staged":  {first: below, own: more + hello + "echo more >> z.txt; git add -A"},
		"below, and they move up":         {first: below, own: "mv art/.gitattributes .gitattributes; " + hello + "echo more >> README.md"},
		"and they move down":              {first: first + rule + "mkdir art; echo a > art/a.bin; echo r > README.md; ", own: "mv .gitattributes art/.gitattributes; " + hello + "echo more >> README.md"},
		"on top, and names to care about": {first: first + rule + "echo z > z.txt; ", own: "echo '*.psd binary' >> .gitattributes; " + file + "mkdir d; echo hello > d/c.bin; echo more >> z.txt; echo hello > '(1).bin'"},
		"below, with line ends":           {first: "mkdir win; echo '*.bat text eol=crlf' > win/.gitattributes; printf 'a\\r\\n' > win/a.bat; echo z > z.txt; ", own: "echo '# note' >> win/.gitattributes; printf 'b\\r\\n' > win/b.bat; echo more >> z.txt"},
		"staged and gone from the disk":   {first: first + rule, own: "echo '*.psd filter=rot' >> .gitattributes; git add -A; echo c > c.psd; git add -A; git checkout -q HEAD -- .gitattributes"},
		"both are new":                    {first: first, own: rule + file},
		"both are staged":                 {first: first, own: rule + file + "git add .gitattributes c.bin"},
		"one more rule":                   {first: first + rule, own: "echo '*.psd filter=rot' >> .gitattributes; echo c > c.psd"},
		"rules further down":              {first: first, own: "mkdir in; cd in; " + rule + file},
		"only the file is left":           {first: first, own: rule + "git add .gitattributes; git commit -qm rule; " + file},
		"the rules are gone":              {first: first + rule, own: "rm .gitattributes; echo d > b.bin; " + file},
		"gone since the last commit":      {first: first, own: rule + "git add .gitattributes; git commit -qm rule; true > .gitattributes; " + file},
		"the owner's are gone":            {first: first + rule, own: file, repo: "git rm -q .gitattributes; rm b.bin; git checkout -q b.bin; git commit -qm gone"},
		"other line ends":                 {first: "printf 'a\\r\\n' > a.bat; ", own: "echo '*.bat text eol=crlf' > .gitattributes; printf 'a\\r\\nb\\r\\n' > a.bat; printf 'n\\r\\n' > n.bat"},
		"a rule for something else":       {first: first, own: "echo '*.psd filter=rot' > .gitattributes; " + file},
		"a program that is not here":      {first: first, own: "echo '*.bin filter=rot' > .gitattributes; git add .gitattributes; git commit -qm rule; " + file, repo: "git config filter.rot.smudge false"},
	} {
		for _, how := range []string{"", ", in a copy of an older version"} {
			t.Run(name+how, func(t *testing.T) {
				t.Parallel()
				o := newOwnDir(t, c.first)
				if how == "" {
					sh(t, o.RepoRoot, "git worktree remove --force '"+o.WorktreePath+"'")
					if err := newCopy(t.Context(), o.RepoRoot, o.WorktreePath); err != nil {
						t.Fatal(err)
					}
				}
				began := look(t, o.WorktreePath)
				o.own(c.own)
				o.repo(c.repo)
				want, own := look(t, o.RepoRoot), look(t, o.WorktreePath)
				for name, is := range own {
					if is != began[name] {
						want[name] = is
					}
				}
				for name := range began {
					if _, ok := own[name]; !ok {
						delete(want, name)
					}
				}
				diff, err := DiffWorktree(t.Context(), o.WorktreeRecord)
				if err != nil {
					t.Fatal(err)
				}
				res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, diff.Key)
				if err != nil || !res.Cleaned || isDir(o.WorktreePath) {
					t.Fatalf("%+v, %v", res, err)
				}
				wantOnly(t, nil, want, look(t, o.RepoRoot), nil)
			})
		}
	}
}

// Git goes by the time of a file it has read. What a conversation has staged may
// not be what the file holds, and Git says that nothing has changed.
func TestPutBackOfWhatGitTakesForTheSame(t *testing.T) {
	t.Parallel()
	const strip = strips + "echo '*.ipynb filter=strip' > .gitattributes; echo code > a.ipynb; "
	const printed = "printf 'code\\nout: 1\\n' > a.ipynb; touch -t 200109090146 a.ipynb; git add a.ipynb; "
	for name, c := range map[string]struct{ first, own, file string }{
		"what a filter leaves out":       {first: strip, own: printed, file: "a.ipynb"},
		"and it is committed":            {first: strip, own: printed + "git commit -q --allow-empty -m work", file: "a.ipynb"},
		"and Git is to look away":        {first: strip, own: printed + "git update-index --assume-unchanged a.ipynb", file: "a.ipynb"},
		"line ends":                      {first: "git config core.autocrlf input; ", own: "printf 'base\\r\\n' > main.txt; touch -t 200109090146 main.txt; git add main.txt", file: "main.txt"},
		"in the part he has checked out": {first: strip + "mkdir in far; echo x > in/x; echo y > far/y; git add -A; git commit -qm start; git sparse-checkout set in; echo z > z; ", own: printed, file: "a.ipynb"},
		"and there is less checked out":  {first: strip + "mkdir in far; echo x > in/x; echo y > far/y; ", own: printed + "git sparse-checkout set in", file: "a.ipynb"},
		"and one is not checked out":     {first: strip + "echo big > big; ", own: printed + "git update-index --skip-worktree big; rm big", file: "a.ipynb"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := newOwnDir(t, c.first)
			sh(t, o.RepoRoot, "git worktree remove --force '"+o.WorktreePath+"'")
			if err := newCopy(t.Context(), o.RepoRoot, o.WorktreePath); err != nil {
				t.Fatal(err)
			}
			o.own(c.own)
			diff, err := DiffWorktree(t.Context(), o.WorktreeRecord)
			if err != nil || len(diff.Files) != 1 || diff.Files[0].Path != c.file || len(diff.Clash)+len(diff.Less) > 0 {
				t.Fatalf("announces %+v, %v", diff, err)
			}
			before, want := look(t, o.RepoRoot), look(t, o.WorktreePath)
			res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, "")
			if err != nil || !res.Cleaned || res.Problem != "" || !slices.Equal(res.Files, []string{c.file}) {
				t.Fatalf("%+v, %v", res, err)
			}
			wantOnly(t, want, before, look(t, o.RepoRoot), []string{c.file})
		})
	}
	// A copy of an older version has no record of its own. It says so, and stays.
	t.Run("in a copy of an older version", func(t *testing.T) {
		t.Parallel()
		o := newOwnDir(t, strip)
		o.own(printed + "echo more > more.txt")
		diff, err := DiffWorktree(t.Context(), o.WorktreeRecord)
		if err != nil || !strings.Contains(diff.Stays, "a.ipynb") {
			t.Fatalf("announces %+v, %v", diff, err)
		}
		res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, diff.Key)
		if err != nil || res.Cleaned || res.Problem != diff.Stays || !slices.Equal(res.Files, []string{"more.txt"}) || !isDir(o.WorktreePath) {
			t.Fatalf("%+v, %v", res, err)
		}
	})
}

// A device that is only to work in one place shows, puts back and drops nothing of
// another. Which directories count as projects is no reason to keep his own work
// from him.
func TestPutBackWithinWhatTheDeviceIsFor(t *testing.T) {
	t.Parallel()
	r, _, _ := newCopyRig(t)
	r.turn("echo x > new.txt", auto)
	elsewhere, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	before, own := look(t, r.repo), look(t, r.own())
	r.d.grant = &protocol.WorkspaceGrant{Work: elsewhere, Checkout: elsewhere, Scratch: elsewhere}
	const outside = "超出该设备允许的目录范围"
	if _, refused := r.ask(); refused == nil || refused.Message != outside {
		t.Fatalf("shows it: %v", refused)
	}
	for _, method := range []string{protocol.MethodPutBack, protocol.MethodDropCopy} {
		if res, refused := r.calls(method, protocol.TurnUndoRequest{Force: true, Agreed: AnyIgnored}); refused != outside {
			t.Fatalf("%s: %+v %q", method, res, refused)
		}
	}
	wantOnly(t, nil, before, look(t, r.repo), nil)
	wantOnly(t, nil, own, look(t, r.own()), nil)

	r.d.grant = nil
	put(t, r.d.cfg.NodeDir, "project-roots.json", `["`+elsewhere+`"]`)
	r.wantFiles("added new.txt +1 -0")
	r.wantBack("new.txt")
}
