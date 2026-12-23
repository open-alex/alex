package node

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/protocol"
)

// held is what there is to lose in some directories: each content, and a file
// that has it. What an undo has taken out of the way counts, but not what it has
// written and not put in any place yet: Git has that.
func held(t *testing.T, repo string, others ...string) map[string]string {
	t.Helper()
	all := map[string]string{}
	for _, dir := range append(others, repo, filepath.Join(repo, ".git", "alex", "undone")) {
		err := filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
			switch {
			case err != nil:
				if os.IsNotExist(err) {
					return nil
				}
				return err
			case e.IsDir():
				if e.Name() == ".git" {
					return fs.SkipDir
				}
				return nil
			case e.Name() == ".git", strings.HasSuffix(dir, "undone") && strings.HasSuffix(filepath.Dir(path), ".new") && !strings.HasSuffix(path, ".seen"):
				return nil
			}
			if e.Type()&fs.ModeSymlink != 0 {
				to, err := os.Readlink(path)
				all["-> "+to] = path
				return err
			}
			b, err := os.ReadFile(path)
			text := string(b)
			if len(text) > 200 {
				text = fmt.Sprintf("%d bytes %x", len(b), sha256.Sum256(b))
			}
			all[text] = path
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return all
}

func wantHeld(t *testing.T, before, now map[string]string) {
	t.Helper()
	for text, name := range before {
		if _, ok := now[text]; !ok {
			t.Errorf("gone from the disk: %q, which was in %s", text, name)
		}
	}
}

const commitAll = "git add -A; git -c user.name=t -c user.email=t@t commit -qm more; "

// What the turn has brought in was somebody's before. Git never knew it, so
// that nothing else would have it once the undo had taken it away.
func TestUndoKeepsWhatWasThereBeforeTheTurn(t *testing.T) {
	t.Parallel()
	const sub = "git init -q sub; (cd sub; echo '*.key' > .gitignore; git add .gitignore; git -c user.name=t -c user.email=t@t commit -qm s); git add sub 2>/dev/null; git -c user.name=t -c user.email=t@t commit -qm sub; echo SUB > sub/a.key; "
	const ignoring = "printf '*.key\\n/data/\\nbuild/\\n' > .gitignore; " + commitAll
	for name, c := range map[string]struct {
		first, script string
		says          string // why it is refused; empty when it goes through
		elsewhere     bool   // the files come from another disk
	}{
		"a file from outside":                              {script: "mkdir docs; mv $OUT/report.pdf docs/", says: "docs/report.pdf"},
		"a directory from outside":                         {script: "mv $OUT/photos .", says: "photos/2019/a.jpg"},
		"a file Git ignored":                               {first: ignoring + "echo SECRET > prod.key", script: "mkdir conf; mv prod.key conf/key.txt", says: "conf/key.txt"},
		"a directory Git ignored":                          {first: ignoring + "mkdir -p data/deep; echo rows > data/ledger; echo more > data/deep/x", script: "mv data dataset", says: "dataset/ledger"},
		"one file out of a directory Git ignored":          {first: ignoring + "mkdir build; echo BIN > build/out.bin", script: "mkdir release; mv build/out.bin release/", says: "release/out.bin"},
		"a file Git ignored, copied and then removed":      {first: ignoring + "echo SECRET > prod.key", script: "cp prod.key key.txt; rm prod.key"},
		"a file from outside, copied and then removed":     {script: "cp $OUT/report.pdf .; rm $OUT/report.pdf"},
		"a file Git ignored in a repository inside":        {first: sub, script: "mv sub/a.key key.txt", says: "key.txt"},
		"a newer one from outside in place of a file":      {script: "mv $OUT/report.pdf 账单.md"},
		"a newer one of those Git ignored, in its place":   {first: ignoring + "echo SECRET > prod.key", script: "mv prod.key 账单.md; echo x > new.txt"},
		"files from another disk":                          {script: "mv $OUT/report.pdf $OUT/photos .", says: "photos/2019/a.jpg", elsewhere: true},
		"files from another disk, copied and then removed": {script: "cp -R $OUT/report.pdf $OUT/photos .; rm -r $OUT/report.pdf $OUT/photos", elsewhere: true},
		"another name for a file, and nothing else":        {first: "mkdir d; echo d > d/a; " + commitAll, script: "mv mine.txt yours.txt; mv d e"},
		"another name for a file, and more in it":          {script: "mv mine.txt yours.txt; echo two >> yours.txt"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if (c.elsewhere || c.says != "") && runtime.GOOS != "darwin" {
				t.Skip("needs another disk, or one that says when a file was made")
			}
			r, _ := newChangesRig(t)
			out := t.TempDir()
			if c.elsewhere {
				out = newDisk(t, "10m", "APFS")
			}
			sh(t, out, "echo REPORT > report.pdf; mkdir -p photos/2019; echo A > photos/2019/a.jpg; echo B > photos/b.jpg")
			sh(t, r.repo, c.first)
			r.turn("OUT='" + out + "'; " + c.script)
			before, since := held(t, r.repo, out), look(t, r.repo)
			if _, refused := r.tryUndo(); (refused == "") != (c.says == "") || !strings.Contains(refused, c.says) {
				t.Errorf("refused with %q, want %q", refused, c.says)
			} else if refused != "" {
				wantOnly(t, nil, since, look(t, r.repo), nil)
			} else {
				r.wantText("账单.md", "口径一\n")
				r.wantText("mine.txt", "one\n")
			}
			wantHeld(t, before, held(t, r.repo, out))
		})
	}
}

// Nobody can tell the files he made during the turn from those of the turn.
func TestUndoKeepsWhatTheOwnerMadeMeanwhile(t *testing.T) {
	t.Parallel()
	r, _ := newChangesRig(t)
	r.begin("echo x > new.txt; while [ ! -e notes/go ]; do sleep .05; done; rm notes/go")
	for fileSize(filepath.Join(r.repo, "new.txt")) == 0 {
		if t.Context().Err() != nil {
			t.Fatal("the turn never wrote")
		}
	}
	sh(t, r.repo, "mkdir notes; echo 手写的 > notes/会议.md; echo 手改的 > mine.txt; : > notes/go")
	r.event(protocol.EventSessionCompleted)
	before := held(t, r.repo)
	r.wantUndone("mine.txt", "new.txt", "notes/会议.md")
	wantHeld(t, before, held(t, r.repo))
	r.wantText("notes/会议.md", "")
}

// A program has one of the files open, and writes to it whenever it likes.
func TestUndoKeepsWhatIsWrittenToAnOpenFile(t *testing.T) {
	t.Parallel()
	for _, at := range []string{"move 0", "place 0", "move 1", "index 0", "after"} {
		t.Run(at, func(t *testing.T) {
			t.Parallel()
			r, _ := newChangesRig(t)
			r.turn("echo 口径二 > 账单.md; echo x > run.log")
			var open []*os.File
			for _, name := range []string{"账单.md", "run.log"} {
				f, err := os.OpenFile(filepath.Join(r.repo, name), os.O_APPEND|os.O_WRONLY, 0)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = f.Close() }()
				open = append(open, f)
			}
			write := func() {
				for i, f := range open {
					if _, err := fmt.Fprintln(f, "late", i); err != nil {
						t.Error(err)
					}
				}
			}
			r.d.onUndo = func(step string, i int) error {
				if fmt.Sprint(step, " ", i) == at {
					write()
				}
				return nil
			}
			plan, _ := r.askUndo("")
			_, refused := r.askUndo(plan.Turn)
			if at == "after" {
				write()
			}
			if goes := at == "index 0" || at == "after"; goes != (refused == "") {
				t.Errorf("refused with %q", refused)
			}
			now := held(t, r.repo)
			for _, want := range []string{"口径二\nlate 0\n", "x\nlate 1\n"} {
				if _, ok := now[want]; !ok {
					t.Errorf("%q is nowhere in %q", want, slices.Collect(maps.Keys(now)))
				}
			}
		})
	}
}

// He has opened the file as it was before the turn, in the moment it was there.
func TestUndoKeepsWhatItTakesBack(t *testing.T) {
	t.Parallel()
	r, _ := newChangesRig(t)
	r.turn("echo one more > mine.txt; echo 口径二 > 账单.md")
	since := look(t, r.repo)
	var open *os.File
	r.d.onUndo = func(step string, i int) (err error) {
		if step == "move" && i == 1 {
			if open, err = os.OpenFile(filepath.Join(r.repo, "mine.txt"), os.O_APPEND|os.O_WRONLY, 0); err == nil {
				err = errors.New("no more")
			}
		}
		return err
	}
	plan, _ := r.askUndo("")
	if _, err := r.d.undoTurn(t.Context(), protocol.TurnUndoRequest{SessionID: "ses", Turn: plan.Turn}); err == nil || !strings.Contains(err.Error(), "no more。一个文件都没有动") {
		t.Fatalf("says %v", err)
	}
	if _, err := fmt.Fprintln(open, "late"); err != nil {
		t.Fatal(err)
	}
	_ = open.Close()
	wantOnly(t, nil, since, look(t, r.repo), nil)
	if _, ok := held(t, r.repo)["one\nlate\n"]; !ok {
		t.Fatal("what he wrote is nowhere")
	}
}

func (r *changesRig) journalPath() string { return filepath.Join(r.d.cfg.NodeDir, "journal.db") }

// newDisk makes a disk of its own, of the kind asked for.
func newDisk(t *testing.T, size, kind string) string {
	t.Helper()
	return newDiskAt(t, filepath.Join(t.TempDir(), "disk"), size, kind)
}

// Each undo has a place of its own for what it has taken away, and Git a name for it.
func TestUndoKeepsWhatEarlierOnesTookAway(t *testing.T) {
	t.Parallel()
	r, git := newChangesRig(t)
	var places []string
	for _, text := range []string{"口径二\n", "口径三\n"} {
		r.turn("echo " + strings.TrimSpace(text) + " > 账单.md")
		plan, _ := r.askUndo("")
		if plan.Aside != filepath.Join(r.repo, ".git", "alex", "undone") || plan.AsideFiles != 1 || plan.AsideBytes != int64(len(text)) {
			t.Fatalf("announces %+v", plan)
		}
		done := r.wantUndone("账单.md")
		if done.AsideFiles != 1 || done.AsideBytes != int64(len(text)) {
			t.Fatalf("says %+v", done)
		}
		places = append(places, done.Aside)
	}
	for i, want := range []string{"口径二\n", "口径三\n"} {
		if got, err := os.ReadFile(filepath.Join(places[i], "账单.md")); err != nil || string(got) != want {
			t.Errorf("%s holds %q %v", places[i], got, err)
		}
	}
	if refs := strings.Fields(git("for-each-ref", "--format=%(refname)", "refs/alex/undone")); len(refs) != 2 {
		t.Errorf("Git has %q", refs)
	}
	if got := git("status", "--porcelain"); got != "" {
		t.Errorf("Git sees %q", got)
	}
}

// It is stuck, and he does not want the old one back: both stay where they are.
func TestUndoThatIsLeftAsItIs(t *testing.T) {
	t.Parallel()
	r, _ := newChangesRig(t)
	r.turn("echo one more > mine.txt; echo 口径二 > 账单.md")
	plan, _ := r.askUndo("")
	r.d.onUndo = func(at string, i int) error {
		if at == "move" && i == 1 {
			put(t, r.repo, "mine.txt", "saved over it\n")
		}
		return nil
	}
	if _, refused := r.askUndo(plan.Turn); !strings.Contains(refused, "撤到一半停下了") {
		t.Fatalf("says %q", refused)
	}
	r.d.onUndo = nil
	before := held(t, r.repo)
	leave := func(turn string) (out protocol.TurnUndone, err error) {
		return r.d.undoTurn(t.Context(), protocol.TurnUndoRequest{SessionID: "ses", Turn: turn, Leave: true})
	}
	if out, err := leave("some other turn"); err == nil || out.Done {
		t.Fatalf("%+v %v", out, err)
	}
	out, err := leave(plan.Turn)
	if err != nil || !out.Done || !slices.Equal(out.Stuck, []string{"mine.txt"}) {
		t.Fatalf("%+v %v", out, err)
	}
	if got, err := os.ReadFile(filepath.Join(out.Aside, "mine.txt")); err != nil || string(got) != "one more\n" {
		t.Fatalf("kept %q %v", got, err)
	}
	r.wantText("mine.txt", "saved over it\n")
	r.wantText("账单.md", "口径二\n")
	wantHeld(t, before, held(t, r.repo))
	if err := (WorktreeRecord{SessionID: "ses_other", JournalPath: r.journalPath()}).quiet(t.Context(), r.repo, true); err != nil {
		t.Fatalf("still in the way: %v", err)
	}
	r.wantRefused("mine.txt 在这一轮之后又改过")
}

// Where a file cannot be moved and still be known for the same, nothing is offered.
func TestUndoIsNotOfferedOnSomeDisks(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("needs a disk of another kind")
	}
	t.Parallel()
	for _, kind := range []string{"ExFAT", "MS-DOS FAT32"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			r, _ := newChangesRig(t)
			r.onDisk("40m", kind, "echo a > a.txt")
			r.turn("echo b > a.txt; : > empty.txt")
			since := look(t, r.repo)
			if diff, _ := r.ask(); diff.CanUndo {
				t.Error("offers to undo")
			}
			r.wantRefused("没法放心地给文件改名")
			wantOnly(t, nil, since, look(t, r.repo), nil)
		})
	}
}

// What is on another disk than the repository cannot be set aside by a new name.
func TestUndoLeavesWhatIsOnAnotherDisk(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("needs another disk")
	}
	t.Parallel()
	r, _ := newChangesRig(t)
	if err := os.Mkdir(filepath.Join(r.repo, "big"), 0o700); err != nil {
		t.Fatal(err)
	}
	newDiskAt(t, filepath.Join(r.repo, "big"), "10m", "APFS")
	sh(t, r.repo, "echo '.*' > big/.gitignore")
	r.turn("echo x > big/x; echo y > y.txt")
	since := look(t, filepath.Join(r.repo, "big"))
	r.wantRefused("big/x 在另一块盘上")
	wantOnly(t, nil, since, look(t, filepath.Join(r.repo, "big")), nil)
	r.wantText("y.txt", "y\n")
}

// A turn that has come to an end since he looked is not what he agreed to.
func TestUndoOfWhatHeHasNotSeen(t *testing.T) {
	t.Parallel()
	r, _ := newChangesRig(t)
	r.turn("echo x > new.txt")
	plan, _ := r.askUndo("")
	r.turn("echo y > newer.txt")
	since := look(t, r.repo)
	if done, refused := r.askUndo(plan.Turn); done.Done || !strings.Contains(refused, "又改了别的") {
		t.Fatalf("%+v %s", done, refused)
	}
	wantOnly(t, nil, since, look(t, r.repo), nil)
	r.wantUndone("newer.txt")
}

func TestUndoTouchesNoFileOfAnotherUser(t *testing.T) {
	t.Parallel()
	info, err := os.Lstat("/etc/hosts")
	if err != nil || os.Geteuid() == 0 {
		t.Skip("needs a file of another user")
	}
	if why := (&undoFile{info: info}).owned(); why != foreign {
		t.Fatalf("says %q", why)
	}
}

// Not every disk takes down what it is told. That is found out before anything moves.
func TestUndoChecksWhatItHasWritten(t *testing.T) {
	t.Parallel()
	repo, git := repository(t)
	contents, err := gitDir{root: repo}.blobs(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer contents.close()
	f := undoFile{Change: Change{Was: entry{"100755", git("rev-parse", "HEAD:mine.txt")}}, WasMode: 0o644}
	if err := f.write(contents, filepath.Join(t.TempDir(), "0"), repo); err == nil || err.Error() != "写出来的和记下的不一样" {
		t.Fatalf("says %v", err)
	}
}

// A turn that would begin in the middle of an undo waits, or else it takes for
// its own what the undo does.
func TestTurnWaitsForAnUndo(t *testing.T) {
	t.Parallel()
	r, _ := newChangesRig(t)
	r.turn("echo 口径二 > 账单.md; echo x > new.txt")
	plan, _ := r.askUndo("")
	r.d.onUndo = func(at string, i int) error {
		if at == "move" && i == 1 {
			r.begin("cat 账单.md > seen.txt", func(p *protocol.DispatchCommandParams) { p.SessionID = "ses_other" })
			time.Sleep(time.Second)
			r.wantText("seen.txt", "")
		}
		return nil
	}
	if done, err := r.d.undoTurn(t.Context(), protocol.TurnUndoRequest{SessionID: "ses", Turn: plan.Turn}); err != nil || !done.Done {
		t.Fatalf("%+v %v", done, err)
	}
	r.event(protocol.EventSessionCompleted)
	r.wantText("seen.txt", "口径一\n")
	c, err := r.d.journal.changes(t.Context(), "ses_other")
	if err != nil {
		t.Fatal(err)
	}
	if files, err := (gitDir{root: r.repo}).changed(t.Context(), c.before, c.after); err != nil || len(files) != 1 || files[0].Path != "seen.txt" {
		t.Fatalf("takes for its own %+v %v", files, err)
	}
}
