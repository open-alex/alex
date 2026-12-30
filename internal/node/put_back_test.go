package node

import (
	"cmp"
	"database/sql"
	"errors"
	"fmt"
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

// The program is told to end while files go back to the owner. It sees that through: a
// copy that is half gone, and still in the books, is of no use to anybody.
func TestPutBackIsSeenThroughWhenTheProgramEnds(t *testing.T) {
	r, _, _ := newCopyRig(t)
	r.turn("echo new > new.txt", auto)
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	slow := "#!/bin/sh\ncase \" $* \" in *' worktree remove '*|*' worktree prune '*|*' update-ref -d '*) mkdir '" + bin + "/at' 2>/dev/null && sleep 1;; esac\nexec '" + git + "' \"$@\"\n"
	if err := testprog.WriteFile(filepath.Join(bin, "git"), []byte(slow), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	r.send(protocol.MethodPutBack, protocol.TurnUndoRequest{SessionID: "ses"})
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(bin, "at")); err == nil {
			break
		} else if time.Now().After(end) {
			t.Fatal("the copy is not being removed")
		}
	}
	if err := r.d.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	r.wantText("new.txt", "new\n")
	books, err := OpenJournal(t.Context(), r.journalPath())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = books.Close() }()
	if left, err := books.worktree(t.Context(), "ses"); !errors.Is(err, sql.ErrNoRows) || isDir(r.own()) {
		t.Fatalf("left halfway: %+v %v", left, err)
	}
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

// Where one side has a file and the other a directory, or he has a link to somewhere
// else, it is left to him. The others go.
func TestPutBackOfOneThingInThePlaceOfAnother(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		first, turn, repo string
		left              []string
	}{
		"a file becomes a directory":       {turn: "rm draft.txt; mkdir -p draft.txt/deep; echo in > draft.txt/a; echo in > draft.txt/deep/b", left: []string{"draft.txt", "draft.txt/a", "draft.txt/deep/b"}},
		"one that he had taken away":       {first: "rm mine.txt", turn: "mkdir mine.txt; echo in > mine.txt/a"},
		"a directory becomes a file":       {first: "mkdir -p lib/deep; echo a > lib/a; echo b > lib/deep/b; chmod 700 lib", turn: "rm -r lib; echo one > lib", left: []string{"lib", "lib/a", "lib/deep/b"}},
		"a link leads elsewhere":           {first: "ln -s mine.txt l", turn: "ln -sf draft.txt l"},
		"he has gone on with the file":     {turn: "rm draft.txt; mkdir draft.txt; echo in > draft.txt/a", repo: "echo more >> draft.txt", left: []string{"draft.txt", "draft.txt/a"}},
		"his is a link to elsewhere now":   {first: "mkdir lib; echo a > lib/a", turn: "echo a2 > lib/a", repo: "mv lib \"$OUT/lib\"; ln -s \"$OUT/lib\" lib", left: []string{"lib/a"}},
		"and what is in it was to be gone": {first: "mkdir lib; echo a > lib/a", turn: "rm lib/a", repo: "mv lib \"$OUT/lib\"; ln -s \"$OUT/lib\" lib"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, _, _ := newCopyRig(t)
			out := t.TempDir()
			put(t, out, "f", "of somebody else\n")
			env := "OUT='" + out + "'; "
			sh(t, r.repo, env+c.first)
			r.turn(c.turn+"; echo 2 > 账单.md", auto)
			sh(t, r.repo, env+c.repo)
			before, want, outside := look(t, r.repo), r.theirs(), look(t, out)
			diff, res := r.agrees()
			if slices.Sort(res.Left); !slices.Equal(res.Left, c.left) || res.Cleaned != (len(c.left) == 0) || res.Problem != "" {
				t.Fatalf("announces %+v, %+v", diff, res)
			}
			r.wantText("账单.md", "2\n")
			got := look(t, r.repo)
			for _, name := range c.left { // as it was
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
	withSub := "git -c protocol.file.allow=always submodule --quiet add '" + sub + "/sub' sub; " + identity + "git commit -qm sub -- .gitmodules sub; git submodule --quiet deinit -f sub; "
	for name, c := range map[string]struct {
		first, turn string
		left        []string
	}{
		"one that is not a submodule":             {first: inner, turn: "ls inner"},
		"and its place is gone":                   {first: inner, turn: "rmdir inner"},
		"one with no commit yet":                  {first: "git init -q inner; echo z > inner/z"},
		"a worktree of an executor":               {first: "git worktree add -q --detach .claude/worktrees/a HEAD"},
		"a submodule that is not checked out":     {first: withSub, turn: "ls sub"},
		"the conversation checks it out":          {first: withSub, turn: "git -c protocol.file.allow=always submodule --quiet update --init", left: []string{"sub/"}},
		"the conversation writes in its place":    {first: inner, turn: "echo x > inner/x", left: []string{"inner/"}},
		"it makes one":                            {turn: "git init -q nest; cd nest; echo x > x; git add x; " + identity + "git commit -qm x; cd ..", left: []string{"nest/"}},
		"it makes one, and commits nothing there": {turn: "mkdir deep; git init -q deep/nest; echo x > deep/nest/x", left: []string{"deep/nest/"}},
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

// Two names that differ in big and small letters only are one file here. It is left
// to him, and he hears why; the others go.
func TestPutBackOfANameInOtherLetters(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "darwin" {
		t.Skip("only on darwin: elsewhere they are two files")
	}
	const other, whole = "mv README.md readme.md; ", "mv Docs docs; echo n > docs/new; "
	for name, c := range map[string]struct {
		turn, repo string
		left       []string
	}{
		"moved":              {turn: other, left: []string{"README.md"}},
		"moved in Git":       {turn: "git mv README.md readme.md; ", left: []string{"README.md"}},
		"and edited":         {turn: other + "echo more >> readme.md; ", left: []string{"README.md"}},
		"and committed":      {turn: other + "git add -A; " + identity + "git commit -qm name; ", left: []string{"README.md"}},
		"with its directory": {turn: whole, left: []string{"Docs/new", "Docs/Deep/b", "Docs/a"}},
		"he has moved it":    {turn: "echo more >> README.md; ", repo: other, left: []string{"README.md"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, git, _ := newCopyRig(t)
			sh(t, r.repo, "echo hello, this is what it is about > README.md; mkdir -p Docs/Deep; echo a > Docs/a; echo b > Docs/Deep/b")
			git("add", "README.md", "Docs")
			git("-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "readme")
			r.turn(c.turn+"echo 2 > 账单.md", auto)
			sh(t, r.repo, c.repo)
			before, own := look(t, r.repo), look(t, r.own())
			diff, res := r.agrees()
			if !slices.Equal(diff.Clash, c.left) || !slices.Equal(res.Left, c.left) || !slices.Equal(res.Files, []string{"账单.md"}) || len(res.Less) > 0 || res.Cleaned {
				t.Fatalf("%+v %+v", diff, res)
			}
			for _, name := range c.left {
				if !strings.Contains(diff.Why[name], "大小写") {
					t.Errorf("says of %s: %q", name, diff.Why[name])
				}
			}
			r.wantText("账单.md", "2\n")
			now := look(t, r.repo)
			now["账单.md"] = before["账单.md"]
			wantOnly(t, nil, before, now, nil)
			wantOnly(t, nil, own, look(t, r.own()), nil)
		})
	}
}

// Something goes wrong at every step there is. The owner has nothing of it, the copy
// stays, and the next time it goes through.
func TestPutBackThatBreaksOff(t *testing.T) {
	t.Parallel()
	const first = "mkdir -p lib old; echo a > lib/a; echo o > old/o; chmod 700 lib; printf 'one\\n2\\n3\\n4\\n5\\n6\\nseven\\n' > both.txt; "
	const turn = "rm -r old; echo a2 > lib/a; rm draft.txt; sed s/one/ONE/ both.txt > x; mv x both.txt; mkdir -p new/deep; echo n > new/deep/n; echo 2 > 账单.md"
	const lanes = 4 // each takes every fourth step, all the way
	for lane := 1; lane <= lanes; lane++ {
		t.Run(fmt.Sprint("every fourth from ", lane), func(t *testing.T) {
			t.Parallel()
			r, _, _ := newCopyRig(t)
			sh(t, r.repo, first)
			r.turn(turn, auto)
			sh(t, r.repo, "sed s/seven/SEVEN/ both.txt > x; mv x both.txt")
			want, before, own := r.theirs(), look(t, r.repo), look(t, r.own())
			diff, _ := r.ask()
			for at := lane; ; at += lanes {
				if at > 60 {
					t.Fatal("it never gets through")
				}
				steps := 0
				r.d.onUndo = func(step string, _ int) error {
					if step == "compare" { // he has all of it by then
						return nil
					}
					if steps++; steps == at {
						return errors.New("no more")
					}
					return nil
				}
				res, err := r.d.putBack(t.Context(), protocol.TurnUndoRequest{SessionID: "ses", Agreed: diff.Key})
				r.d.onUndo = nil
				if err == nil {
					if !res.Cleaned || steps >= at || at < 15 {
						t.Fatalf("after %d of %d: %+v", at, steps, res)
					}
					break
				}
				if !strings.HasSuffix(said(err), "一个文件都没有动") {
					t.Fatalf("%d: %v", at, err)
				}
				wantOnly(t, nil, own, look(t, r.own()), nil)
				wantOnly(t, nil, before, look(t, r.repo), nil)
			}
			want["both.txt"] = strings.Replace(before["both.txt"], "one", "ONE", 1)
			wantOnly(t, nil, want, look(t, r.repo), nil)
		})
	}
}

// The device program dies while files are moved. What it had replaced is where he is
// told, by the names it had. He is told by what comes next there, once, and then goes on.
func TestWhatDiedHalfWayIsSaid(t *testing.T) {
	t.Parallel()
	for what, was := range map[string]string{"undo": "went on\n", "put back": "half done\n"} {
		for _, next := range []string{"a turn", "the same"} {
			t.Run(what+", then "+next, func(t *testing.T) {
				t.Parallel()
				r, _, _ := newCopyRig(t)
				dies := func(at string) (gone any) {
					defer func() { gone, r.d.onUndo = recover(), nil }()
					q := protocol.TurnUndoRequest{SessionID: "ses"}
					if what == "undo" {
						plan, _ := r.askUndo("")
						q.Turn = plan.Turn
					}
					r.d.onUndo = func(step string, i int) error {
						if err := (gitDir{root: r.repo}).brokeOff(t.Context()); err != nil {
							t.Errorf("is said while it is at work: %v", err)
						}
						if fmt.Sprint(step, " ", i) == at {
							panic("the device is gone")
						}
						return nil
					}
					_, _ = map[string]func() (any, error){
						"undo":     func() (any, error) { return r.d.undoTurn(t.Context(), q) },
						"put back": func() (any, error) { return r.d.putBack(t.Context(), q) },
					}[what]()
					return nil
				}
				begins := func() (told []string) {
					r.begin("true", func(p *protocol.DispatchCommandParams) { p.SessionID = "ses_2" })
					for {
						kind, about := r.event(protocol.EventSessionStarted, protocol.EventSessionCompleted, protocol.EventSessionError)
						if notice, _ := about["notice"].(string); notice != "" {
							told = append(told, notice)
						}
						switch kind {
						case protocol.EventSessionError:
							t.Fatalf("it is in the way: %v", about)
						case protocol.EventSessionCompleted:
							return told
						}
					}
				}
				mode := auto
				if what == "undo" {
					mode = func(*protocol.DispatchCommandParams) {}
				}
				r.turn("echo went on > draft.txt; echo 口径二 > 账单.md", mode)
				for _, at := range []string{"write 1", "move 1"} { // nothing has been replaced at the first
					if dies(at) == nil {
						t.Fatalf("did not get to %s", at)
					}
				}
				var told string
				if next == "a turn" {
					told = strings.Join(begins(), " and ")
				} else if what == "undo" {
					_, told = r.tryUndo()
				} else {
					_, told = r.calls(protocol.MethodPutBack, protocol.TurnUndoRequest{})
				}
				aside, _ := filepath.Glob(filepath.Join(r.repo, ".git", "alex", "undone", "*"))
				if len(aside) != 1 || told != "上次在 "+r.repo+" 里撤销或放回时，设备程序停在了一半，有的文件已经换掉。它们原来的内容在 "+aside[0]+" 里，按原来的路径放着，要拿回来就从那里复制" {
					t.Fatalf("says %q, leaves %q", told, aside)
				}
				if got, err := os.ReadFile(filepath.Join(aside[0], "draft.txt")); err != nil || string(got) != was {
					t.Fatalf("kept %q %v", got, err)
				}
				if again := begins(); len(again) > 0 {
					t.Fatalf("says again %q", again)
				}
				if what == "put back" {
					r.wantBack("账单.md")
					r.wantText("draft.txt", "went on\n")
					return
				}
				r.wantRefused("draft.txt 已经是这一轮之前的样子")
				sh(t, r.repo, "cp -p '"+aside[0]+"/draft.txt' draft.txt")
				r.wantUndone("draft.txt", "账单.md")
			})
		}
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

// The disk is full before all of it is written. Nothing has moved then, and with
// room again it goes.
func TestPutBackOnAFullDisk(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("only on darwin: needs a small disk")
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

// Git goes by the time of a file it has read. What a conversation has staged may
// not be what the file holds, and Git says that nothing has changed.
func TestPutBackOfWhatGitTakesForTheSame(t *testing.T) {
	t.Parallel()
	o := newOwnDir(t, "git config core.autocrlf input; ").asGiven()
	o.own("printf 'base\\r\\n' > main.txt; touch -t 200109090146 main.txt; git add main.txt")
	want := look(t, o.WorktreePath)
	if diff, res := o.putsBack(); len(diff.Files) != 1 || !res.Cleaned || !slices.Equal(res.Files, []string{"main.txt"}) {
		t.Fatalf("announces %+v, %+v", diff, res)
	}
	wantOnly(t, nil, want, look(t, o.RepoRoot), nil)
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

// Some of it has gone to the owner, and the conversation goes on in its copy. What it
// has changed since goes to him the next time, be it back to how it began. What he has
// got already is his, whatever he makes of it.
func TestPutBackOnceMore(t *testing.T) {
	t.Parallel()
	const first = "printf '1\\n2\\n3\\n4\\n5\\n6\\n7\\n' > t; echo old > old; echo 100 > price; echo one > clash; "
	const work = "sed s/1/one/ t > x; mv x t; echo new > new; mkdir in; printf 'a\\0b' > in/bin; rm old; echo 200 > price"
	const clash = "; echo its > clash" // he has changed it too
	for name, c := range map[string]struct {
		own, repo         string // before the first time
		then, meanwhile   string // and what the two do after it
		files, both, less []string
		left              string
		want              string // of his directory in the end
		older             bool   // in a copy of an older version as well
	}{
		"goes on in all of it": {older: true, own: work, then: "sed s/7/seven/ t > x; mv x t; echo newer > new; printf 'c\\0d' > in/bin; chmod +x in/bin; echo back > old; echo 300 > price",
			files: []string{"in/bin", "new", "old", "price", "t"}, want: "test -x in/bin; test $(cat new) = newer; test $(cat old) = back; test $(cat price) = 300; grep -q one t; grep -q seven t"},
		"with one that does not go": {own: work + clash, repo: "echo his > clash", then: "echo newer > new; echo his > clash",
			files: []string{"new"}, want: "test $(cat new) = newer; test $(cat clash) = his"},
		"has it as it was again": {older: true, own: work, then: "echo 100 > price; echo old > old; git checkout -q t; rm -r new in",
			files: []string{"in/bin", "new", "old", "price", "t"}, less: []string{"in/bin", "new"}, want: "test $(cat price) = 100; test $(cat old) = old; test ! -e new; test ! -e in; grep -q 1 t"},
		"with one that has never gone": {own: work + clash, repo: "echo his > clash", then: "echo 100 > price; rm new",
			files: []string{"new", "price"}, less: []string{"new"}, left: "clash", want: "test $(cat price) = 100; test ! -e new; test $(cat clash) = his"},
		"gives one another name": {own: work, then: "mv new newer; mv in/bin in/tool", files: []string{"in/bin", "in/tool", "new", "newer"},
			less: []string{"in/bin（改名为 in/tool）", "new（改名为 newer）"}, want: "test ! -e new; test ! -e in/bin; test -e in/tool; test $(cat newer) = new"},
		"has Git ignore one": {own: work, then: "echo new > .gitignore; echo /in >> .gitignore; echo more >> new",
			files: []string{".gitignore", "new"}, want: "grep -q more new; test -e in/bin"},
		"he has gone on in it": {own: work, meanwhile: "echo mine > price; printf 'e\\0f' > in/bin; echo mine > old; sed s/7/his/ t > x; mv x t",
			want: "test $(cat price) = mine; test $(cat old) = mine; grep -q one t; grep -q his t"},
		"and both have": {own: work, then: "sed s/4/four/ t > x; mv x t; echo newer > new", meanwhile: "sed s/7/his/ t > x; mv x t",
			files: []string{"new", "t"}, both: []string{"t"}, want: "grep -q one t; grep -q four t; grep -q his t"},
		"and both have in the same place": {own: work, then: "echo 300 > price; echo newer > new", meanwhile: "echo 400 > price",
			files: []string{"new"}, left: "price", want: "test $(cat price) = 400"},
		"he had made something of it the first time": {older: true, own: work, repo: "sed s/7/his/ t > x; mv x t", then: "sed s/4/four/ t > x; mv x t",
			files: []string{"t"}, both: []string{"t"}, want: "grep -q one t; grep -q four t; grep -q his t"},
		"and it takes its own back": {own: work, repo: "sed s/7/his/ t > x; mv x t", then: "git checkout -q t",
			files: []string{"t"}, both: []string{"t"}, want: "grep -q 1 t; grep -q his t; ! grep -q one t"},
		"he has it as it was again": {own: work, then: "echo x > x", meanwhile: "git checkout -q price t; rm new",
			files: []string{"new", "price", "t", "x"}, want: "test $(cat price) = 200; test -e new; grep -q one t"},
		"nobody has done anything": {own: work, want: "test $(cat price) = 200"},
	} {
		for _, how := range []string{"", ", in a copy of an older version"} {
			if how != "" && !c.older {
				continue
			}
			t.Run(name+how, func(t *testing.T) {
				t.Parallel()
				o := newOwnDir(t, first)
				if how == "" {
					o = o.asGiven()
				}
				o.own(c.own)
				o.repo(cmp.Or(c.repo, "true"))
				diff, err := DiffWorktree(t.Context(), o.WorktreeRecord)
				if err != nil {
					t.Fatal(err)
				}
				if res, err := MergeWorktree(t.Context(), o.WorktreeRecord, true, diff.Key); err != nil || res.Cleaned || len(res.Files) < 5 {
					t.Fatalf("%+v, %v", res, err)
				}
				if diff, err := DiffWorktree(t.Context(), o.WorktreeRecord); err != nil || diff.Dirty != (len(diff.Clash) > 0) || len(diff.Files) != len(diff.Clash) {
					t.Fatalf("still to go: %+v, %v", diff, err)
				}
				o.own(cmp.Or(c.then, "true"))
				o.repo(cmp.Or(c.meanwhile, "true"))
				before, shown := look(t, o.RepoRoot), slices.Clone(c.files)
				if c.left != "" {
					shown = append(shown, c.left)
				}
				slices.Sort(shown)
				diff, res := o.putsBack()
				var names []string
				for _, f := range diff.Files {
					names = append(names, f.Path)
				}
				if !slices.Equal(names, shown) || strings.Join(res.Left, " ") != c.left || !slices.Equal(res.Files, c.files) || !slices.Equal(res.Both, c.both) || !slices.Equal(res.Less, c.less) || res.Cleaned != (c.left == "") {
					t.Errorf("shows %q, and then %+v", names, res)
				}
				wantOnly(t, look(t, o.RepoRoot), before, look(t, o.RepoRoot), append(c.files, "in", "new"))
				o.repo("set -e; " + c.want)
			})
		}
	}
}

// The path has gone back before, but a newer version exists only in
// the copy's index. Removing it from disk must not discard that version.
func TestPutBackProtectsRestagedFile(t *testing.T) {
	t.Parallel()
	r, _ := newChangesRig(t)
	r.turn("echo first > staged; git add staged", auto)
	if res, refused := r.calls(protocol.MethodPutBack, protocol.TurnUndoRequest{Keep: true}); refused != "" || !slices.Equal(res.Files, []string{"staged"}) {
		t.Fatalf("%+v %s", res, refused)
	}
	r.turn("echo second > staged; git add staged; rm staged", resumed)
	diff, err := r.ask()
	if err != nil || !slices.Equal(diff.Clash, []string{"staged"}) || diff.Goes != 0 {
		t.Fatalf("overlooked a new staged version: %+v %v", diff, err)
	}
	if _, refused := r.calls(protocol.MethodDropCopy, protocol.TurnUndoRequest{}); !strings.Contains(refused, "staged") {
		t.Fatalf("would discard a new staged version: %q", refused)
	}
	r.wantText("staged", "first\n")
	if r.inCopy("git show :staged") != "second\n" {
		t.Fatal("lost the staged version")
	}
}

// Once it is undone he has not got it, however he goes on. The copy has all of it, and
// nobody tells the executor otherwise.
func TestPutBackOnceMoreAfterAnUndo(t *testing.T) {
	t.Parallel()
	r, _, ear := newCopyRig(t)
	keeps := func(files ...string) {
		t.Helper()
		diff, _ := r.ask()
		if res, refused := r.calls(protocol.MethodPutBack, protocol.TurnUndoRequest{Keep: true, Agreed: diff.Key}); refused != "" || res.Cleaned || !slices.Equal(res.Files, files) {
			t.Fatalf("%+v %s", res, refused)
		}
	}
	put(t, r.repo, ".gitignore", "*.log\n") // no undo touches those
	r.turn("sed s/one/eins/ mine.txt > x; mv x mine.txt; echo a > new.txt; echo x > run.log; git add -f run.log", auto)
	put(t, r.repo, "mine.txt", "one\n2\n3\n4\n5\n6\n7\nhis\n")
	keeps("mine.txt", "new.txt", "run.log")
	r.wantUndone("mine.txt", "new.txt")
	put(t, r.repo, "mine.txt", "one\n2\n3\nvier\n5\n6\n7\nhis\n")
	r.turn("rm run.log", resumed)
	keeps("mine.txt", "new.txt", "run.log")
	r.wantText("mine.txt", "eins\n2\n3\nvier\n5\n6\n7\nhis\n")

	// Only what went last is undone.
	r.turn("sed s/6/sechs/ mine.txt > x; mv x mine.txt; echo b >> new.txt; echo c > more.txt", resumed)
	keeps("mine.txt", "more.txt", "new.txt")
	r.wantUndone("mine.txt", "more.txt", "new.txt")
	r.wantText("mine.txt", "eins\n2\n3\nvier\n5\n6\n7\nhis\n")
	r.wantText("new.txt", "a\n")
	r.turn("rm more.txt", resumed)
	if told := ear.wants(t, r.own(), "你在一份副本里"); strings.Contains(told, "撤销") {
		t.Errorf("was told %s", told)
	}
	if res := r.wantBack("mine.txt", "new.txt"); !res.Cleaned {
		t.Fatalf("%+v", res)
	}
	r.wantText("mine.txt", "eins\n2\n3\nvier\n5\nsechs\n7\nhis\n")
	r.wantText("new.txt", "a\nb\n")
}
