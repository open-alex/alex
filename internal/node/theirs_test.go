package node

import (
	"cmp"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/protocol"
)

// Both have changed the same place. The owner asks the conversation to put the two
// together and then puts the copy back; his directory changes by that and nothing else.
func TestWhatIsPutTogetherGoesBack(t *testing.T) {
	t.Parallel()
	const his, its, joined = "口径三\n", "口径二\n", "口径二加三\n"
	const together, says = "test $(cat THEIRS/now/账单.md) = 口径三; echo 口径二加三 > 账单.md", "; echo 账单.md > THEIRS/merged"
	for name, c := range map[string]struct {
		repo       string // his part, before the turn that is to put them together
		turn, then string // that one, and one more
		meanwhile  string // his part after all of them
		left       string // what does not go, and why
		merged     bool
		want       string // of the file in the end, if he agrees
	}{
		"the two put together":                   {turn: together + says, merged: true, want: joined},
		"and it goes on from there":              {turn: together + says, then: "echo 又一行 >> 账单.md", merged: true, want: joined + "又一行\n"},
		"as the copy has it":                     {turn: "true" + says, merged: true, want: its},
		"as he has it":                           {turn: "cp THEIRS/now/账单.md 账单.md" + says, want: his},
		"changed for something else":             {turn: "echo 口径四 > 账单.md", left: "同一处也改过了", want: his},
		"with a dot before the name":             {turn: together + "; echo ./账单.md > THEIRS/merged", merged: true, want: joined},
		"by its whole path":                      {turn: together + "; echo $PWD/账单.md > THEIRS/merged", merged: true, want: joined},
		"by the path of what it was shown":       {turn: together + "; echo THEIRS/now/账单.md > THEIRS/merged", merged: true, want: joined},
		"another name written down":              {turn: together + "; echo 账单 > THEIRS/merged", left: "同一处也改过了", want: his},
		"and he goes on in the same place":       {turn: together + says, meanwhile: "echo 口径五 > 账单.md", left: "同一处也改过了", want: "口径五\n"},
		"and he goes back to how it was":         {turn: together + says, meanwhile: "git checkout -q 账单.md", left: "同一处也改过了", want: "口径一\n"},
		"and then the copy has it as it was":     {turn: together + says, then: "git checkout -q 账单.md", want: his},
		"he has none any more":                   {repo: "rm 账单.md", turn: "test ! -e THEIRS/now/账单.md" + says, merged: true, want: its},
		"he has none, and nobody is asked":       {repo: "rm 账单.md", turn: "true", left: "没有这个文件了"},
		"and nobody has asked for it in between": {turn: "true", then: together + says, merged: true, want: joined},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, git, ear := newCopyRig(t)
			dir := filepath.Join(r.d.cfg.NodeDir, "theirs", "ses")
			turn := func(script string, how ...func(*protocol.DispatchCommandParams)) {
				t.Helper()
				r.turn("set -e; "+strings.ReplaceAll(script, "THEIRS", dir), how...)
			}
			turn("echo 口径二 > 账单.md; echo x > new.txt", auto)
			if told := ear.wants(t, r.own(), "不要动用户的目录"); strings.Contains(told, "放不回去") || strings.Contains(told, "写进两边") {
				t.Fatalf("was told %s", told)
			}
			sh(t, r.repo, cmp.Or(c.repo, "echo 口径三 > 账单.md"))
			before := git("status", "--porcelain")
			beforeFiles := look(t, r.repo)
			for _, script := range []string{c.turn, c.then} {
				if script == "" {
					continue
				}
				if turn(script, resumed); script == c.turn {
					ear.wants(t, r.own(), "现在放不回去：账单.md。", filepath.Join(dir, "now"), filepath.Join(dir, "merged"))
				}
				// Inspect before asking for a diff: that read can finish a pending snapshot.
				after := git("status", "--porcelain")
				sameFiles, left := maps.Equal(look(t, r.repo), beforeFiles), isDir(dir)
				if after != before || !sameFiles || left {
					state, err := r.d.journal.changes(t.Context(), "ses")
					t.Fatalf("owner git before=%q after=%q; owner files unchanged=%v; theirs left=%v; journal running=%q err=%v",
						before, after, sameFiles, left, state.running, err)
				}
			}
			sh(t, r.repo, cmp.Or(c.meanwhile, "true"))

			diff, _ := r.ask()
			var merged, clash []string
			if c.merged {
				merged = []string{"账单.md"}
			}
			if c.left != "" {
				clash = []string{"账单.md"}
			}
			if !slices.Equal(diff.Merged, merged) || !slices.Equal(diff.Clash, clash) || !strings.Contains(diff.Why["账单.md"], c.left) {
				t.Fatalf("announces %q as put together, and %q %v", diff.Merged, diff.Clash, diff.Why)
			}
			if _, refused := r.calls(protocol.MethodPutBack, protocol.TurnUndoRequest{}); c.merged != strings.Contains(refused, "账单.md 会换成这条对话处理好的版本") {
				t.Fatalf("does it without a word: %q", refused)
			}
			for _, f := range diff.Files { // for him it is not another version if he has none
				if f.Path == "账单.md" && c.merged && (f.Status == "added") != (c.repo == "rm 账单.md") {
					t.Fatalf("it is %s for him", f.Status)
				}
			}
			if c.merged {
				res, refused := r.calls(protocol.MethodPutBack, protocol.TurnUndoRequest{Agreed: diff.Key})
				if refused != "" || !slices.Equal(res.Merged, merged) || !slices.Contains(res.Files, "账单.md") || !res.Cleaned {
					t.Fatalf("%+v %s", res, refused)
				}
				if kept, err := os.ReadFile(filepath.Join(res.Aside, "账单.md")); c.repo == "" && (err != nil || string(kept) != his) {
					t.Fatalf("keeps %q of his: %v", kept, err)
				}
			}
			if c.want != "" {
				r.wantText("账单.md", c.want)
			}
			r.wantText("new.txt", "x\n")
		})
	}
}

// A completed turn need not have a completed snapshot. Block exactly the
// device's end-of-turn index update, leaving the owner's index untouched.
func TestPutTogetherRecoversOnFirstRead(t *testing.T) {
	t.Parallel()
	r, git, _ := newCopyRig(t)
	r.turn("echo 口径二 > 账单.md; echo x > new.txt", auto)
	put(t, r.repo, "账单.md", "口径三\n")
	before, beforeFiles := git("status", "--porcelain"), look(t, r.repo)
	untouched := func() {
		t.Helper()
		if after := git("status", "--porcelain"); after != before {
			t.Fatalf("owner git before=%q after=%q", before, after)
		}
		if !maps.Equal(look(t, r.repo), beforeFiles) {
			t.Fatal("owner files changed before put-back")
		}
	}

	dir, lock := r.d.theirs("ses"), r.d.turnIndex("ses")+".lock"
	// Create the lock inside the turn, after beginWithPreview has prepared
	// the private index. mkdir fails if the test does not own the lock.
	r.turn(`set -e; echo 口径二加三 > 账单.md; echo 账单.md > "`+dir+`/merged"; mkdir "`+lock+`"`, resumed)
	untouched()
	if state, err := r.d.journal.changes(t.Context(), "ses"); err != nil || state.running == "" || !isDir(lock) {
		t.Fatalf("expected a pending snapshot under the test lock: running=%q err=%v", state.running, err)
	}
	for path, want := range map[string]string{"merged": "账单.md\n", "now/账单.md": "口径三\n"} {
		if got, err := os.ReadFile(filepath.Join(dir, path)); err != nil || string(got) != want {
			t.Fatalf("missing merge evidence %s: got %q err=%v", path, got, err)
		}
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	diff, refused := r.ask()
	if refused != nil || diff.Key == "" || len(diff.Clash) != 0 || !slices.Equal(diff.Merged, []string{"账单.md"}) {
		t.Fatalf("after recovery: refused=%v merged=%q clash=%q", refused, diff.Merged, diff.Clash)
	}
	if state, err := r.d.journal.changes(t.Context(), "ses"); err != nil || state.running != "" {
		t.Fatalf("snapshot still pending: running=%q err=%v", state.running, err)
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Fatalf("merge evidence left after recovery: %v", err)
	}
	untouched()
	res, why := r.calls(protocol.MethodPutBack, protocol.TurnUndoRequest{Agreed: diff.Key})
	if why != "" || !res.Cleaned || !slices.Equal(res.Merged, diff.Merged) {
		t.Fatalf("put-back after recovery: %+v %s", res, why)
	}
	r.wantText("账单.md", "口径二加三\n")
	r.wantText("new.txt", "x\n")
	r.wantText("mine.txt", "one\n2\n3\n4\n5\n6\n7\nlast\n")
	r.wantText("draft.txt", "half done\n")
}

// To put them together it may need more of what he has done. That stays his, however he
// goes on; and what Git is told to ignore is nobody's business.
func TestWhatItNeedsOfHisStaysHis(t *testing.T) {
	t.Parallel()
	r, _, ear := newCopyRig(t)
	put(t, r.repo, ".gitignore", "secret\n")
	r.turn("echo 口径二 > 账单.md; printf '' > .gitignore; echo its > secret", auto)
	put(t, r.repo, "账单.md", "口径三\n")
	put(t, r.repo, "说明 一.txt", "his\n")
	put(t, r.repo, "mine.txt", "one\r\n")
	put(t, r.repo, "secret", "key\n")
	dir := filepath.Join(r.d.cfg.NodeDir, "theirs", "ses")
	r.turn("find "+dir+" -type f | LC_ALL=C sort > seen; cp "+dir+"/now/*.txt .; echo 口径二加三 > 账单.md; printf '账单.md\n说明 一.txt\n mine.txt \n' > "+dir+"/merged", resumed)
	if told := ear.wants(t, r.own(), "现在放不回去：账单.md。"); strings.Contains(told, "secret") {
		t.Fatalf("hears of what is none of its business: %s", told)
	}
	if got, err := os.ReadFile(filepath.Join(r.own(), "seen")); err != nil || string(got) != dir+"/now/mine.txt\n"+dir+"/now/说明 一.txt\n"+dir+"/now/账单.md\n" {
		t.Fatalf("is shown %s %v", got, err)
	}
	put(t, r.repo, "说明 一.txt", "his, and on\n")
	diff, _ := r.ask()
	if !slices.Equal(diff.Clash, []string{"secret"}) || !slices.Equal(diff.Merged, []string{"账单.md"}) || len(diff.Both) > 0 {
		t.Fatalf("announces %q, %q and %v", diff.Merged, diff.Both, diff.Why)
	}
	if res, refused := r.calls(protocol.MethodPutBack, protocol.TurnUndoRequest{Agreed: diff.Key}); refused != "" || slices.Contains(res.Files, "说明 一.txt") {
		t.Fatalf("%+v %s", res, refused)
	}
	r.wantText("账单.md", "口径二加三\n")
	r.wantText("说明 一.txt", "his, and on\n")
	r.wantText("mine.txt", "one\r\n")
	r.wantText("secret", "key\n")
}

// One place is put together, and he has changed another one since.
func TestWhatIsPutTogetherAndChangedElsewhere(t *testing.T) {
	t.Parallel()
	r, _, _ := newCopyRig(t)
	dir := filepath.Join(r.d.cfg.NodeDir, "theirs", "ses")
	r.turn("sed s/one/eins/ mine.txt > x; mv x mine.txt", auto)
	put(t, r.repo, "mine.txt", "uno\n2\n3\n4\n5\n6\n7\nlast\n")
	r.turn("sed 's/eins/eins uno/' mine.txt > x; mv x mine.txt; echo mine.txt > "+dir+"/merged", resumed)
	put(t, r.repo, "mine.txt", "uno\n2\n3\n4\n5\n6\n7\nLAST\n")
	if res := r.wantBack("mine.txt"); !slices.Equal(res.Both, []string{"mine.txt"}) || len(res.Merged) > 0 {
		t.Fatalf("does not say so: %+v", res)
	}
	r.wantText("mine.txt", "eins uno\n2\n3\n4\n5\n6\n7\nLAST\n")
}

// Undone, the copy has nothing of his again and must not go over it. What is undone in
// his directory can go there once more, and once he has it the two are not apart.
func TestWhatIsPutTogetherAndUndone(t *testing.T) {
	t.Parallel()
	r, _, _ := newCopyRig(t)
	joins := "echo 口径二加三 > 账单.md; echo 账单.md > " + filepath.Join(r.d.cfg.NodeDir, "theirs", "ses", "merged")
	stands := func(merged, clash int) (key string) {
		t.Helper()
		diff, _ := r.ask()
		if len(diff.Merged) != merged || len(diff.Clash) != clash {
			t.Fatalf("announces %q as put together, and %v", diff.Merged, diff.Why)
		}
		return diff.Key
	}
	r.turn("echo 口径二 > 账单.md", auto)
	put(t, r.repo, "账单.md", "口径三\n")
	r.turn(joins, resumed)
	stands(1, 0)
	r.turn("echo y > more.txt", resumed) // undone, it is still put together
	r.wantUndone("more.txt")
	stands(1, 0)

	put(t, r.repo, "账单.md", "口径四\n")
	stands(0, 1)
	r.turn(joins+"; echo 又一行 >> 账单.md", resumed)
	stands(1, 0)
	r.wantUndone("账单.md")
	stands(0, 1)
	r.wantText("账单.md", "口径四\n")

	r.turn(joins, resumed)
	res, refused := r.calls(protocol.MethodPutBack, protocol.TurnUndoRequest{Keep: true, Agreed: stands(1, 0)})
	if refused != "" || res.Cleaned || !slices.Equal(res.Merged, []string{"账单.md"}) {
		t.Fatalf("%+v %s", res, refused)
	}
	stands(0, 0)
	r.wantUndone("账单.md")
	r.wantText("账单.md", "口径四\n")

	if _, refused = r.calls(protocol.MethodPutBack, protocol.TurnUndoRequest{Keep: true, Agreed: stands(1, 0)}); refused != "" {
		t.Fatal(refused)
	}
	r.turn("echo 再一行 >> 账单.md", resumed) // he has it now, and this is the copy's alone
	stands(0, 0)
	if res = r.wantBack("账单.md"); len(res.Merged) > 0 {
		t.Fatalf("puts together what is not apart: %+v", res)
	}
	r.wantText("账单.md", "口径二加三\n再一行\n")
}

// The device puts together by itself what both have changed in different places. What
// the executor writes down besides does not take the place of that.
func TestWhatWouldGoAnywayKeepsBothChanges(t *testing.T) {
	t.Parallel()
	const last = "sed s/last/LAST/ mine.txt > x; mv x mine.txt"
	for name, c := range map[string]struct{ first, then string }{
		"it has changed it before":    {first: last},
		"and does so only after that": {then: last},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, _, _ := newCopyRig(t)
			dir := filepath.Join(r.d.cfg.NodeDir, "theirs", "ses")
			r.turn("echo 口径二 > 账单.md; "+cmp.Or(c.first, "true"), auto)
			put(t, r.repo, "账单.md", "口径三\n")
			put(t, r.repo, "mine.txt", "ONE\n2\n3\n4\n5\n6\n7\nlast\n")
			r.turn("echo 口径二加三 > 账单.md; ls "+dir+"/now > "+dir+"/merged", resumed)
			if c.then != "" {
				r.turn(c.then, resumed)
			}
			diff, _ := r.ask()
			if !slices.Equal(diff.Merged, []string{"账单.md"}) || !slices.Equal(diff.Both, []string{"mine.txt"}) {
				t.Fatalf("announces %q and %q", diff.Merged, diff.Both)
			}
			if _, refused := r.calls(protocol.MethodPutBack, protocol.TurnUndoRequest{Agreed: diff.Key}); refused != "" {
				t.Fatal(refused)
			}
			r.wantText("mine.txt", "ONE\n2\n3\n4\n5\n6\n7\nLAST\n")
			r.wantText("账单.md", "口径二加三\n")
		})
	}
}

// He has got a file of the copy and has gone on with it. That is his, whatever is written
// down.
func TestWhatHeHasGotAndGoneOnWithStaysHis(t *testing.T) {
	t.Parallel()
	r, _, _ := newCopyRig(t)
	dir := filepath.Join(r.d.cfg.NodeDir, "theirs", "ses")
	r.turn("sed s/last/LAST/ mine.txt > x; mv x mine.txt", auto)
	if _, refused := r.calls(protocol.MethodPutBack, protocol.TurnUndoRequest{Keep: true}); refused != "" {
		t.Fatal(refused)
	}
	const his = "one\n2\n3\n4\n5\n6\n7\nLAST, he says\n"
	put(t, r.repo, "mine.txt", his)
	put(t, r.repo, "账单.md", "口径三\n")
	r.turn("echo 口径二 > 账单.md", resumed)
	r.turn("echo 口径二加三 > 账单.md; ls "+dir+"/now > "+dir+"/merged", resumed)
	diff, _ := r.ask()
	if _, refused := r.calls(protocol.MethodPutBack, protocol.TurnUndoRequest{Agreed: diff.Key}); refused != "" || !slices.Equal(diff.Merged, []string{"账单.md"}) {
		t.Fatalf("announces %q %s", diff.Merged, refused)
	}
	r.wantText("mine.txt", his)
	r.wantText("账单.md", "口径二加三\n")
}

// Once they are put together, his part of it goes: he takes it back, or the other
// conversation it was from is undone. Then the executor hears of it once more.
func TestWhatIsPutTogetherAndNoLongerHis(t *testing.T) {
	t.Parallel()
	const early = "he takes it back before the device finishes"
	takeBack := func(r *changesRig) { sh(r.t, r.repo, "git checkout -q -- 账单.md") }
	for name, goes := range map[string]func(r *changesRig){
		"he takes it back": takeBack,
		early:              takeBack,
		"the other conversation is undone": func(r *changesRig) {
			var u protocol.TurnUndone
			for range 2 {
				msg := r.reply(r.send(protocol.MethodTurnUndo, protocol.TurnUndoRequest{SessionID: "ses_two", Turn: u.Turn}))
				if err := json.Unmarshal(msg.Result, &u); err != nil {
					r.t.Fatal(err, msg.Error)
				}
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, _, ear := newCopyRig(t)
			dir := filepath.Join(r.d.cfg.NodeDir, "theirs", "ses")
			r.turn("echo 口径二 > 账单.md", auto)
			r.turn("echo 口径三 > 账单.md", func(p *protocol.DispatchCommandParams) { p.SessionID = "ses_two" })
			join := "echo 口径二加三 > 账单.md; echo 账单.md > " + dir + "/merged"
			if name == early {
				r.begin(join+"; "+until(filepath.Join(dir, "go")), resumed)
				soon(t, "the executor did not combine the files", written(dir, "merged"))
				goes(r)
				put(t, dir, "go", "go")
				if kind, end := r.event(protocol.EventSessionCompleted, protocol.EventSessionError); kind != protocol.EventSessionCompleted {
					t.Fatalf("the turn failed: %v", end)
				}
			} else {
				r.turn(join, resumed)
				goes(r)
			}
			r.wantText("账单.md", "口径一\n")
			diff, why := r.ask()
			if why != nil {
				t.Fatalf("reading the copy failed: %+v", why)
			}
			if !slices.Equal(diff.Clash, []string{"账单.md"}) {
				t.Fatalf("brings his change back without a word: %+v", diff)
			}
			if name == early {
				if res, refused := r.calls(protocol.MethodPutBack, protocol.TurnUndoRequest{}); refused != "" || !slices.Equal(res.Left, diff.Clash) || len(res.Files) != 0 {
					t.Fatalf("put back despite the conflict: %+v %s", res, refused)
				}
				r.wantText("账单.md", "口径一\n")
			}
			r.turn("test $(cat "+dir+"/now/账单.md) = 口径一 && echo 口径二 > 账单.md && echo 账单.md > "+dir+"/merged", resumed)
			ear.wants(t, r.own(), "现在放不回去：账单.md。")
			r.wantBack("账单.md")
			r.wantText("账单.md", "口径二\n")
		})
	}
}

// The copy has a file no more, and he wants it so. It is named once: as gone.
func TestWhatIsGoneInTheCopyAndChangedByHim(t *testing.T) {
	t.Parallel()
	r, _, _ := newCopyRig(t)
	r.turn("rm 账单.md", auto)
	put(t, r.repo, "账单.md", "口径三\n")
	r.turn("echo 账单.md > "+filepath.Join(r.d.cfg.NodeDir, "theirs", "ses", "merged"), resumed)
	diff, _ := r.ask()
	if !slices.Equal(diff.Less, []string{"账单.md"}) || len(diff.Merged)+len(diff.Clash) > 0 {
		t.Fatalf("announces %q, %q and %v", diff.Less, diff.Merged, diff.Why)
	}
	if _, refused := r.calls(protocol.MethodPutBack, protocol.TurnUndoRequest{}); !strings.Contains(refused, "删掉 账单.md") || strings.Contains(refused, "换成") {
		t.Fatalf("says %q", refused)
	}
	if res, refused := r.calls(protocol.MethodPutBack, protocol.TurnUndoRequest{Agreed: diff.Key}); refused != "" || !slices.Equal(res.Less, []string{"账单.md"}) {
		t.Fatalf("%+v %s", res, refused)
	}
}

// It takes some of his files along as they are, to put the others together. They are his
// still: what he does to them later stays, whether it wrote them down or not.
func TestWhatItTakesAlongStaysHis(t *testing.T) {
	t.Parallel()
	const mine, ONE = "one\n2\n3\n4\n5\n6\n7\nlast\n", "ONE\n2\n3\n4\n5\n6\n7\nlast\n"
	const joins = "echo 口径二加三 > 账单.md; cp THEIRS/now/*.txt .; "
	for name, c := range map[string]struct{ takes, meanwhile, his, mine string }{
		"he removes one, puts one back":  {joins + "echo 账单.md > THEIRS/merged", "rm his.txt; printf '" + strings.ReplaceAll(mine, "\n", "\\n") + "' > mine.txt", "", mine},
		"the same, with all of them":     {joins + "ls THEIRS/now > THEIRS/merged", "rm his.txt; printf '" + strings.ReplaceAll(mine, "\n", "\\n") + "' > mine.txt", "", mine},
		"with none of them":              {joins, "rm his.txt; git checkout -q -- 账单.md", "", ONE},
		"he goes on with them":           {joins + "echo 账单.md > THEIRS/merged", "echo 2 > his.txt; echo uno > mine.txt", "2\n", "uno\n"},
		"he removes one during the turn": {joins + "echo 账单.md > THEIRS/merged; rm REPO/his.txt", "true", "", ONE},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, git, _ := newCopyRig(t)
			git("add", "mine.txt")
			git("commit", "-qm", "mine")
			dir := filepath.Join(r.d.cfg.NodeDir, "theirs", "ses")
			r.turn("echo 口径二 > 账单.md", auto)
			put(t, r.repo, "账单.md", "口径三\n")
			put(t, r.repo, "his.txt", "1\n")
			put(t, r.repo, "mine.txt", ONE)
			r.turn("set -e; "+strings.NewReplacer("THEIRS", dir, "REPO", r.repo).Replace(c.takes), resumed)
			sh(t, r.repo, c.meanwhile)
			diff, _ := r.ask()
			res, refused := r.calls(protocol.MethodPutBack, protocol.TurnUndoRequest{Agreed: diff.Key})
			if refused != "" || slices.Contains(res.Files, "his.txt") || slices.Contains(res.Files, "mine.txt") || slices.Contains(res.Left, "his.txt") {
				t.Fatalf("%+v %s", res, refused)
			}
			r.wantText("mine.txt", c.mine)
			if got, err := os.ReadFile(filepath.Join(r.repo, "his.txt")); string(got) != c.his || c.his == "" && err == nil {
				t.Fatalf("his.txt is %q %v", got, err)
			}
		})
	}
}

// Both have made the same of a file, each on its own. He takes his back, and it still is
// the work of the conversation.
func TestWhatBothHaveMadeAlikeIsNotTakenAlong(t *testing.T) {
	t.Parallel()
	r, _, _ := newCopyRig(t)
	r.turn("echo 口径二 > 账单.md; echo same > new.txt", auto)
	put(t, r.repo, "账单.md", "口径三\n")
	put(t, r.repo, "new.txt", "same\n")
	r.turn("echo 口径二加三 > 账单.md; echo 账单.md > "+filepath.Join(r.d.cfg.NodeDir, "theirs", "ses", "merged"), resumed)
	sh(t, r.repo, "rm new.txt")
	diff, _ := r.ask()
	if res, refused := r.calls(protocol.MethodPutBack, protocol.TurnUndoRequest{Agreed: diff.Key}); refused != "" || !slices.Contains(res.Files, "new.txt") {
		t.Fatalf("%+v %s", res, refused)
	}
	r.wantText("new.txt", "same\n")
}
