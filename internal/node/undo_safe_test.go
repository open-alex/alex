package node

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// look is every file below dir as it is: what kind, who may read it, what it holds.
func look(t *testing.T, dir string) map[string]string {
	t.Helper()
	all := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err == nil && e.Name() == ".git" {
			if e.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if err == nil && e.IsDir() {
			if in, e := os.ReadDir(path); e != nil || len(in) > 0 {
				return e
			}
			name, _ := filepath.Rel(dir, path)
			all[name] = "empty directory"
			return nil
		}
		if err != nil {
			return err
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		name, _ := filepath.Rel(dir, path)
		if info.Mode()&fs.ModeSymlink != 0 {
			to, err := os.Readlink(path)
			all[name] = "-> " + to
			return err
		}
		b, err := os.ReadFile(path)
		text := string(b)
		if len(text) > 60 {
			text = fmt.Sprintf("%d bytes %x", len(b), sha256.Sum256(b))
		}
		all[name] = info.Mode().String() + " " + text
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return all
}

// wantOnly checks what an undo left: the files it names are as they were before
// the turn, all others as they were right before the undo.
func wantOnly(t *testing.T, before, since, now map[string]string, undone []string) {
	t.Helper()
	want := map[string]string{}
	for name, was := range since {
		want[name] = was
	}
	for _, name := range undone {
		delete(want, name)
		if was, ok := before[name]; ok {
			want[name] = was
		}
	}
	for name, was := range want {
		if now[name] != was {
			t.Errorf("%s: now %q, want %q", name, now[name], was)
		}
	}
	for name := range now {
		if _, ok := want[name]; !ok {
			t.Errorf("%s is new: %q", name, now[name])
		}
	}
}

type danger struct {
	first  string // the owner's doing before the turn
	script string // the turn
	since  string // what he does afterwards
	after  string // and once the undo has answered, so that the test can clean up
	says   string // why it is refused; empty when it goes through
	names  []string
	kept   []string // what the turn seems to have added, but is not its to take away
	index  string   // what is staged in the end, as git diff --cached --name-status
	only   string   // the one system it can be tried on
}

const conflict = `git config user.name t; git config user.email t@t; git checkout -qb theirs; echo theirs > 账单.md; git commit -qam theirs
git checkout -q -; echo ours > 账单.md; git commit -qam ours; `

var dangers = map[string]danger{
	"a directory nothing can be written to": {
		first:  "mkdir locked; echo a > a.txt; echo b > locked/b.txt; echo c > z.txt; git add -A; git -c user.name=t -c user.email=t@t commit -qm more",
		script: "echo a2 > a.txt; echo b2 > locked/b.txt; echo c2 > z.txt",
		since:  "chmod 555 locked", after: "chmod 755 locked", says: "locked/b.txt",
	},
	"a file nobody may change": {
		first:  "echo a > a.txt; echo b > b.txt; echo c > z.txt; git add -A; git -c user.name=t -c user.email=t@t commit -qm more",
		script: "echo a2 > a.txt; echo b2 > b.txt; echo c2 > z.txt",
		since:  "chflags uchg b.txt", after: "chflags nouchg b.txt", says: "b.txt", only: "darwin",
	},
	"a file became a directory that holds more": {
		first:  "echo '*.o' > .gitignore; echo old > lib; echo a > a.txt; git add -A; git -c user.name=t -c user.email=t@t commit -qm more",
		script: "rm lib; mkdir lib; echo x > lib/x.c; echo a2 > a.txt; echo built > lib/x.o",
		says:   "lib",
	},
	"a directory became a file": {
		first:  "mkdir d; echo 1 > d/1; git add -A; git -c user.name=t -c user.email=t@t commit -qm more",
		script: "rm -r d; echo file > d",
		says:   "d",
	},
	"ignored files that the turn stopped ignoring": {
		first:  "printf '.env\\ndata/\\n' > .gitignore; git add .gitignore; git -c user.name=t -c user.email=t@t commit -qm ignore; echo SECRET=1 > .env; mkdir data; echo rows > data/ledger.sqlite",
		script: "rm .gitignore; echo x > new.txt",
		names:  []string{".gitignore", "new.txt"}, kept: []string{".env", "data/ledger.sqlite"},
	},
	"files ignored by a rule of this checkout only, which the turn dropped": {
		first:  "echo .env >> .git/info/exclude; echo SECRET=1 > .env",
		script: ": > .git/info/exclude; echo x > new.txt",
		names:  []string{"new.txt"}, kept: []string{".env"},
	},
	"a secret the turn wrote where the rules had it ignored": {
		first:  "echo .env > .gitignore; git add .gitignore; git -c user.name=t -c user.email=t@t commit -qm ignore",
		script: "echo TOKEN=2 > .env; : > .gitignore",
		names:  []string{".gitignore"}, kept: []string{".env"},
	},
	"alike paragraphs, one of them changed again": {
		first:  "p() { printf \"[$1]\\nhost = a\\nport = 1\\nuser = b\\ntimeout = $2\\nretry = 3\\nlog = x\\nname = y\\n\\n\"; }; { p prod 20; p stage 10; } > app.ini; git add -A; git -c user.name=t -c user.email=t@t commit -qm ini",
		script: "sed 's/timeout = 10/timeout = 20/' app.ini > x; mv x app.ini",
		since:  "awk '/stage/{s=1} s{sub(/timeout = 20/,\"timeout = 30\")} 1' app.ini > x; mv x app.ini",
		says:   "app.ini",
	},
	"elsewhere in the same file by hand": {
		first:  "seq 1 30 > long.txt; git add -A; git -c user.name=t -c user.email=t@t commit -qm long",
		script: "sed s/^2$/two/ long.txt > x; mv x long.txt; echo x > new.txt",
		since:  "echo mine >> long.txt", says: "long.txt",
	},
	"put back by hand, and more done to it": {
		first:  "seq 1 30 > long.txt; git add -A; git -c user.name=t -c user.email=t@t commit -qm long",
		script: "sed s/^2$/two/ long.txt > x; mv x long.txt",
		since:  "sed s/^two$/2/ long.txt > x; mv x long.txt; echo mine >> long.txt", says: "long.txt",
	},
	"in the middle of a merge": {
		first: conflict + "git merge theirs >/dev/null 2>&1 || true", script: "echo both > 账单.md; git add 账单.md", says: "合并",
	},
	"in the middle of a rebase": {
		first: conflict + "git rebase theirs >/dev/null 2>&1 || true", script: "echo both > 账单.md; git add 账单.md", says: "变基",
	},
	"in the middle of a cherry-pick": {
		first: conflict + "git cherry-pick theirs >/dev/null 2>&1 || true", script: "echo both > 账单.md; git add 账单.md", says: "cherry-pick",
	},
	"with conflicts left by a stash": {
		first:  "git config user.name t; git config user.email t@t; echo mine > 账单.md; git stash -q; echo other > 账单.md; git commit -qam other; git stash pop >/dev/null 2>&1 || true",
		script: "echo both > 账单.md", says: "冲突",
	},
	"while another git holds the index": {
		script: "echo 口径二 > 账单.md; git add 账单.md", since: ": > .git/index.lock", after: "rm .git/index.lock",
		says: "占", index: "M\t账单.md",
	},
	"staged by the turn": {
		script: "echo 口径二 > 账单.md; echo x > new.txt; git add -A", since: "echo two >> mine.txt; git add mine.txt",
		names: []string{"new.txt", "账单.md"}, index: "M\tmine.txt",
	},
	"staged by the turn and again by the owner": {
		script: "echo 口径二 > 账单.md; git add 账单.md", since: "echo 口径三 > 账单.md; git add 账单.md; echo 口径二 > 账单.md",
		says: "暂存", index: "M\t账单.md",
	},
	"half of it staged by the owner before the turn": {
		first: "echo 一半 > 账单.md; git add 账单.md; echo 另一半 >> 账单.md", script: "echo 口径二 > 账单.md; git add -A",
		names: []string{"账单.md"}, index: "M\t账单.md",
	},
	"a secret only its owner may read": {
		first: "echo k1 > key; chmod 600 key; echo k > gone; chmod 640 gone; git add -A; git -c user.name=t -c user.email=t@t commit -qm key", script: "echo k2 > key; rm gone",
		names: []string{"gone", "key"},
	},
	"opened up to others since": {
		first: "echo k1 > key; chmod 600 key; git add -A; git -c user.name=t -c user.email=t@t commit -qm key", script: "echo k2 > key",
		since: "chmod 644 key", says: "key",
	},
	"a second name for the same file": {
		script: "echo 口径二 > 账单.md", since: "ln 账单.md also.md", says: "账单.md",
	},
	"lines that merge by themselves": {
		first: "echo '*.log merge=union' > .gitattributes; printf 'a\\nb\\n' > x.log; git add -A; git -c user.name=t -c user.email=t@t commit -qm union", script: "printf 'a\\nc\\n' > x.log",
		since: "printf 'a\\nd\\n' > x.log", says: "x.log",
	},
	"line ends the owner has Git change": {
		first:  "git config core.autocrlf input; printf 'a\\r\\nb\\r\\n' > crlf.txt; printf '* text=auto\\n' > .gitattributes; git add -A 2>/dev/null; git -c user.name=t -c user.email=t@t commit -qm crlf",
		script: "printf 'a\\r\\nc\\r\\n' > crlf.txt", names: []string{"crlf.txt"},
	},
	"only the line ends changed since": {
		first: "git config core.autocrlf input", script: "printf 'a\\nb\\n' > 账单.md", since: "printf 'a\\r\\nb\\r\\n' > 账单.md", says: "账单.md",
	},
	"a diff without prefixes and context": {
		first: "git config diff.noprefix true; git config diff.context 0; git config diff.mnemonicPrefix true; seq 1 30 > long.txt; git add -A; git -c user.name=t -c user.email=t@t commit -qm long", script: "sed s/^2$/two/ long.txt > x; mv x long.txt",
		names: []string{"long.txt"},
	},
	"links": {
		first: "ln -s mine.txt link; git add -A; git -c user.name=t -c user.email=t@t commit -qm link", script: "rm link; ln -s nowhere link; ln -s mine.txt other",
		names: []string{"link", "other"},
	},
	"an empty directory of the owner": {
		first: "mkdir -p logs/old", script: "echo x > logs/x; mkdir -p made/here; echo y > made/here/y", names: []string{"logs/x", "made/here/y"},
	},
	"a repository inside": {
		first:  `git init -q sub; (cd sub; echo s > s; git add s; git -c user.name=t -c user.email=t@t commit -qm s); git add sub 2>/dev/null; git -c user.name=t -c user.email=t@t commit -qm sub`,
		script: "cd sub; echo s2 > s; git -c user.name=t -c user.email=t@t commit -qam s2; cd ..; echo x > new.txt", says: "子模块",
	},
	"only the case of a name changed": {
		first:  "git config core.ignoreCase false; echo 合同 > Foo.txt; git add -A; git -c user.name=t -c user.email=t@t commit -qm more",
		script: "mv Foo.txt foo.txt; echo x > new.txt", names: []string{"new.txt"}, only: "darwin",
	},
	"only the case of a name changed, and Git was never told": {
		first:  "git config --unset core.ignoreCase; echo 合同 > Foo.txt; git add -A; git -c user.name=t -c user.email=t@t commit -qm more",
		script: "mv Foo.txt foo.txt; echo x > new.txt", names: []string{"new.txt"}, only: "darwin",
	},
	"only the case of a directory changed": {
		first:  "git config core.ignoreCase false; mkdir -p Docs/deep; echo 合同 > Docs/a; echo b > Docs/deep/b; git add -A; git -c user.name=t -c user.email=t@t commit -qm more",
		script: "mv Docs docs; echo x > new.txt", names: []string{"new.txt"}, only: "darwin",
	},
	"only the case of a name changed, that Git ignores": {
		first:  "git config core.ignoreCase false; echo .env > .gitignore; echo SECRET=1 > .env; git add -A; git -c user.name=t -c user.email=t@t commit -qm more",
		script: "mv .env .ENV; : > .gitignore", names: []string{".gitignore"}, kept: []string{".ENV"}, only: "darwin",
	},
	"only the way an accent is written changed": {
		first:  `git config core.precomposeUnicode false; echo 合同 > "$(printf 'caf\303\251')"; git add -A; git -c user.name=t -c user.email=t@t commit -qm more`,
		script: `mv "$(printf 'caf\303\251')" "$(printf 'cafe\314\201')"; echo x > new.txt`, names: []string{"new.txt"}, only: "darwin",
	},
	"the case of a name changed, and what it holds": {
		first:  "git config core.ignoreCase false; echo 合同 > Foo.txt; git add -A; git -c user.name=t -c user.email=t@t commit -qm more",
		script: "mv Foo.txt foo.txt; echo 第二条 >> foo.txt; git add -A", says: "Foo.txt", only: "darwin",
	},
	"the case of a directory changed, and what is in it": {
		first:  "mkdir Docs; echo 合同 > Docs/a; echo b > Docs/b; git add -A; git -c user.name=t -c user.email=t@t commit -qm more",
		script: "mv Docs docs; echo 第二条 >> docs/a; rm docs/b", says: "Docs/a", only: "darwin",
	},
	"a second name the turn made for a file of the owner's": {
		script: "ln mine.txt also.txt; echo x > new.txt", says: "also.txt",
	},
	"the owner has begun a merge since": {
		first: conflict, script: "echo x > new.txt", since: "git merge theirs >/dev/null 2>&1 || true", says: "合并",
	},
	"a directory of the turn's with more in it than Git sees": {
		first:  "echo '*.o' > .gitignore; git add -A; git -c user.name=t -c user.email=t@t commit -qm ignore",
		script: "mkdir -p fresh/deep; echo m > fresh/m; echo n > fresh/deep/n; echo built > fresh/m.o", names: []string{"fresh/deep/n", "fresh/m"},
	},
	"a directory became a link to where it is now": {
		first:  "mkdir d; echo 1 > d/1; git add -A; git -c user.name=t -c user.email=t@t commit -qm more",
		script: "echo 2 > d/1; echo n > d/n", since: "mv d real; ln -s real d", says: "所在的目录",
	},
	"committed by the turn, and staged anew": {
		script: "echo 口径二 > 账单.md; echo x > new.txt; git add -A; git -c user.name=t -c user.email=t@t commit -qm done; echo 口径三 > 账单.md; git add 账单.md",
		names:  []string{"new.txt", "账单.md"},
	},
	"files edited inside a repository inside": {
		first:  `git init -q sub; (cd sub; echo s > s; git add s; git -c user.name=t -c user.email=t@t commit -qm s); git add sub 2>/dev/null; git -c user.name=t -c user.email=t@t commit -qm sub`,
		script: "echo s2 > sub/s; echo x > new.txt", says: "子模块",
	},
}

func TestUndoTouchesOnlyWhatTheTurnLeft(t *testing.T) {
	t.Parallel()
	for name, c := range dangers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if c.only != "" && c.only != runtime.GOOS {
				t.Skip("only on " + c.only)
			}
			r, git := newChangesRig(t)
			git("config", "core.quotepath", "off")
			sh(t, r.repo, c.first)
			before := look(t, r.repo)
			r.turn(c.script)
			sh(t, r.repo, c.since)
			since, staged := look(t, r.repo), git("ls-files", "-s", "-z")
			plan, _ := r.askUndo("")
			undone, refused := r.tryUndo()
			if c.says == "" {
				staged = ""
			}
			if !slices.Equal(plan.Kept, c.kept) {
				t.Errorf("says it keeps %q, want %q", plan.Kept, c.kept)
			}
			now, stagedNow := look(t, r.repo), git("ls-files", "-s", "-z")
			sh(t, r.repo, c.after)
			wantOnly(t, before, since, now, undone)
			if (refused == "") != (c.says == "") || !strings.Contains(refused, c.says) || !slices.Equal(undone, c.names) {
				t.Errorf("undid %q, refused with %q; want %q, %q", undone, refused, c.names, c.says)
			}
			if staged != "" && staged != stagedNow {
				t.Errorf("staged %q, was %q", stagedNow, staged)
			}
			if got := git("diff", "--cached", "--name-status"); c.index != "" && got != c.index || c.says == "" && got != c.index {
				t.Errorf("leaves staged %q, want %q", got, c.index)
			}
		})
	}
}

// The device died in the middle of a turn, and he worked on in the directory by hand.
func TestUndoIsNotOfferedAfterATurnThatWasCutOff(t *testing.T) {
	t.Parallel()
	r, _ := newChangesRig(t)
	r.turn("true")
	r.cutOff("echo half > half.txt")
	put(t, r.repo, "half.txt", "half\nand mine\n")
	put(t, r.repo, "mine.txt", "all mine\n")
	since := look(t, r.repo)
	undone, refused := r.tryUndo()
	wantOnly(t, nil, since, look(t, r.repo), undone)
	if len(undone) > 0 || !strings.Contains(refused, "断开") {
		t.Fatalf("undid %q, refused with %q", undone, refused)
	}
}

// Another conversation worked in the same directory meanwhile.
func TestUndoIsNotOfferedWhenAnotherWorkedThere(t *testing.T) {
	t.Parallel()
	r, git := newChangesRig(t)
	other := func(p *protocol.DispatchCommandParams) { p.SessionID = "ses_other" }
	hold := func(tag string) string {
		return "echo " + tag + " > " + tag + ".txt; while [ ! -e go-" + tag + " ]; do sleep .05; done; rm go-" + tag
	}
	begun := func(tag string) {
		for git("ls-files", "--others", tag+".txt") == "" {
			if t.Context().Err() != nil {
				t.Fatal("the turn never began")
			}
		}
	}
	r.begin(hold("ours"))
	begun("ours")
	r.begin(hold("theirs"), other)
	begun("theirs")
	put(t, r.repo, "go-theirs", "")
	r.event(protocol.EventSessionCompleted)
	put(t, r.repo, "go-ours", "")
	r.event(protocol.EventSessionCompleted)
	since := look(t, r.repo)
	undone, refused := r.tryUndo()
	wantOnly(t, nil, since, look(t, r.repo), undone)
	if len(undone) > 0 || !strings.Contains(refused, "别的对话") {
		t.Fatalf("undid %q, refused with %q", undone, refused)
	}
}

// One that works around the checkout, outside of any repository, may have touched it too.
func TestUndoIsNotOfferedWhenOneWorkedAroundIt(t *testing.T) {
	t.Parallel()
	r, git := newChangesRig(t)
	r.begin("while [ ! -e go-around ]; do sleep .05; done; rm go-around", func(p *protocol.DispatchCommandParams) {
		p.SessionID, p.CWD = "ses_around", filepath.Dir(r.repo)
	})
	r.event(protocol.EventSessionStarted)
	r.turn("echo x > new.txt")
	put(t, filepath.Dir(r.repo), "go-around", "")
	r.event(protocol.EventSessionCompleted)
	if undone, refused := r.tryUndo(); len(undone) > 0 || !strings.Contains(refused, "别的对话") {
		t.Fatalf("undid %q, refused with %q", undone, refused)
	}
	// One that may only read has not.
	r.begin("while [ ! -e go-read ]; do sleep .05; done", func(p *protocol.DispatchCommandParams) {
		p.SessionID, p.PermissionMode = "ses_read", domain.PermPlan
	})
	r.event(protocol.EventSessionStarted)
	r.turn("echo y > newer.txt")
	put(t, r.repo, ".git/unused", "")
	r.wantUndone("newer.txt")
	put(t, r.repo, "go-read", "")
	r.event(protocol.EventSessionCompleted)
	if got := git("status", "--porcelain", "newer.txt"); got != "" {
		t.Fatalf("leaves %q", got)
	}
}

// newDiskAt makes a disk of its own, and has it at a place in the directory tree.
func newDiskAt(t *testing.T, place, size, kind string) string {
	t.Helper()
	image := filepath.Join(t.TempDir(), "disk.dmg")
	run := func(name string, args ...string) {
		t.Helper()
		if out, err := exec.CommandContext(t.Context(), name, args...).CombinedOutput(); err != nil {
			t.Fatalf("%s %v: %v: %s", name, args, err, out)
		}
	}
	run("hdiutil", "create", "-quiet", "-size", size, "-fs", kind, "-volname", "alex-test", image)
	run("hdiutil", "attach", "-quiet", "-nobrowse", "-mountpoint", place, image)
	t.Cleanup(func() { _ = exec.Command("hdiutil", "detach", "-quiet", "-force", place).Run() })
	real, err := filepath.EvalSymlinks(place)
	if err != nil {
		t.Fatal(err)
	}
	return real
}

// onDisk moves the repository to a disk of its own.
func (r *changesRig) onDisk(size, kind, script string) {
	r.t.Helper()
	r.repo = newDisk(r.t, size, kind)
	sh(r.t, r.repo, "git init -q; "+script+"; git add -A; git -c user.name=t -c user.email=t@t commit -qm start")
}

// On this one two names that differ by case are two files, though the settings
// came along from another where they are not.
func TestUndoWhereCaseMakesAnotherFile(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("needs a disk of another kind")
	}
	t.Parallel()
	r, _ := newChangesRig(t)
	r.onDisk("20m", "Case-sensitive APFS", "git config core.ignoreCase true; echo 合同 > Foo.txt; echo b > bar.txt")
	before := look(t, r.repo)
	r.turn("echo 草稿 > foo.txt; mv bar.txt Bar.txt; echo b2 >> Bar.txt")
	since := look(t, r.repo)
	undone, refused := r.tryUndo()
	wantOnly(t, before, since, look(t, r.repo), undone)
	if !slices.Equal(undone, []string{"Bar.txt", "bar.txt", "foo.txt"}) {
		t.Fatalf("undid %q, refused with %q", undone, refused)
	}
}

// The disk has no room left for what is to be written.
func TestUndoOnAFullDisk(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("needs a small disk")
	}
	t.Parallel()
	r, _ := newChangesRig(t)
	r.onDisk("12m", "HFS+", `echo a > a.txt; head -c 1500000 /dev/urandom > b.bin; echo c > z.txt`)
	r.turn("echo a2 > a.txt; echo small > b.bin; echo c2 > z.txt")
	sh(t, r.repo, "dd if=/dev/zero of=.git/fill bs=65536 2>/dev/null || true; dd if=/dev/zero of=.git/fill2 bs=512 2>/dev/null || true")
	since := look(t, r.repo)
	undone, refused := r.tryUndo()
	wantOnly(t, nil, since, look(t, r.repo), nil)
	if len(undone) > 0 || refused == "" {
		t.Fatalf("undid %q, refused with %q", undone, refused)
	}
}

func (r *changesRig) tryUndo() (files []string, refused string) {
	r.t.Helper()
	done, refused := r.undo()
	return undone(done), refused
}

// cutOff leaves a turn the way a device does that lost power in it.
func (r *changesRig) cutOff(script string) {
	r.t.Helper()
	if err := r.d.changesBegin(r.t.Context(), "ses", r.repo); err != nil {
		r.t.Fatal(err)
	}
	sh(r.t, r.repo, script)
}

// It breaks off at every step there is, first with an error and then for good.
func TestUndoThatBreaksOff(t *testing.T) {
	t.Parallel()
	const first = "mkdir -p sub/deep; echo a > sub/deep/a; echo b > b; echo c > c; ln -s b l; chmod 600 c; git add -A; git -c user.name=t -c user.email=t@t commit -qm more; echo draft > draft; chmod 700 sub"
	const script = "echo b2 > b; echo c2 > c; rm -r sub; ln -sf c l; echo n > n; mkdir fresh; echo m > fresh/m; echo draft2 > draft"
	files := []string{"b", "c", "draft", "fresh/m", "l", "n", "sub/deep/a"}
	for _, dies := range []bool{false, true} {
		for _, at := range []string{"write 0", "write 3", "move 0", "move 2", "move 4", "move 5", "move 6"} {
			t.Run(fmt.Sprintf("%s dies %v", at, dies), func(t *testing.T) {
				t.Parallel()
				r, git := newChangesRig(t)
				sh(t, r.repo, first)
				before := look(t, r.repo)
				r.turn(script)
				since, status := look(t, r.repo), git("status", "--porcelain")
				stop := func(step string, i int) error {
					if fmt.Sprint(step, " ", i) != at {
						return nil
					}
					if dies {
						panic("the device is gone")
					}
					return errors.New("no more")
				}
				ask := protocol.TurnUndoRequest{SessionID: "ses"}
				plan, err := r.d.undoTurn(t.Context(), ask)
				if err != nil {
					t.Fatal(err)
				}
				ask.Turn, r.d.onUndo = plan.Turn, stop
				func() {
					defer func() { _ = recover() }()
					_, err = r.d.undoTurn(t.Context(), ask)
				}()
				r.d.onUndo = nil
				if dies {
					if err := r.d.settleUndos(t.Context()); err != nil {
						t.Fatal(err)
					}
				} else if err == nil || !strings.Contains(err.Error(), "no more") || !strings.HasSuffix(err.Error(), "一个文件都没有动") {
					t.Fatalf("says %v", err)
				}
				wantOnly(t, nil, since, look(t, r.repo), nil)
				if now := git("status", "--porcelain"); now != status {
					t.Fatalf("leaves %q, was %q", now, status)
				}
				// Nothing is in the way of the next one.
				r.wantUndone(files...)
				wantOnly(t, before, since, look(t, r.repo), files)
			})
		}
	}
}

func TestUndoThatFinishesTheIndexLater(t *testing.T) {
	t.Parallel()
	for _, dies := range []bool{false, true} {
		t.Run(fmt.Sprint("dies ", dies), func(t *testing.T) {
			t.Parallel()
			r, git := newChangesRig(t)
			r.turn("echo 口径二 > 账单.md; echo x > new.txt; echo y > other.txt; git add -A")
			r.d.onUndo = func(step string, _ int) error {
				if step != "index" {
					return nil
				}
				if dies {
					panic("the device is gone")
				}
				put(t, r.repo, ".git/index.lock", "")
				return nil
			}
			plan, _ := r.askUndo("")
			var err error
			func() {
				defer func() { _ = recover() }()
				_, err = r.d.undoTurn(t.Context(), protocol.TurnUndoRequest{SessionID: "ses", Turn: plan.Turn})
			}()
			r.d.onUndo = nil
			r.wantText("账单.md", "口径一\n")
			if !dies {
				if err == nil || !strings.Contains(err.Error(), "文件都已经改回来") {
					t.Fatalf("says %v", err)
				}
				if err := os.Remove(filepath.Join(r.repo, ".git/index.lock")); err != nil {
					t.Fatal(err)
				}
			}
			// Meanwhile the owner goes on, and stages something of his own.
			put(t, r.repo, "账单.md", "口径三\n")
			put(t, r.repo, "other.txt", "mine\n")
			git("add", "other.txt")
			plan, refused := r.askUndo("")
			if refused != "" || !plan.Index || !slices.Equal(undone(plan), []string{"new.txt", "other.txt", "账单.md"}) {
				t.Fatalf("offers %+v %s", plan, refused)
			}
			if done, refused := r.askUndo(plan.Turn); refused != "" || !done.Done {
				t.Fatalf("%+v %s", done, refused)
			}
			r.wantText("账单.md", "口径三\n")
			if got := git("diff", "--cached", "--name-only"); got != "other.txt" {
				t.Fatalf("leaves staged %q", got)
			}
			r.wantRefused("没有可以撤销的改动")
		})
	}
}

// Somebody saves the file at the very moment.
func TestUndoWhileTheFileIsSaved(t *testing.T) {
	t.Parallel()
	for step, c := range map[string]struct {
		does, holds string
		stuck       bool // both are kept, his where the file was and the old one aside
	}{
		"move 0":  {"echo 手写的 > 账单.md", "手写的\n", false},
		"move 1":  {"echo 手写的 > 账单.md", "手写的\n", false},
		"move 1 ": {"rm 账单.md", "", false},
		"place 1": {"echo 手写的 > 账单.md", "手写的\n", true},
		"verify":  {"echo 手写的 > 账单.md", "手写的\n", true},
	} {
		t.Run(step+" "+c.does, func(t *testing.T) {
			t.Parallel()
			r, _ := newChangesRig(t)
			r.turn("echo two > mine.txt; echo 口径二 > 账单.md; echo n > z.txt")
			plan, _ := r.askUndo("")
			r.d.onUndo = func(at string, i int) error {
				if at = fmt.Sprint(at, " ", i); at == strings.TrimSpace(step) || at == "move 2" && step == "verify" {
					sh(t, r.repo, c.does)
				}
				return nil
			}
			_, err := r.d.undoTurn(t.Context(), protocol.TurnUndoRequest{SessionID: "ses", Turn: plan.Turn})
			says := "账单.md 刚刚又变了。一个文件都没有动"
			if c.stuck {
				says = "账单.md 刚刚又变了。撤到一半停下了，这些文件没能恢复成撤销前的样子：账单.md。"
			}
			if err == nil || !strings.Contains(err.Error(), says) {
				t.Fatalf("says %v", err)
			}
			r.wantText("账单.md", c.holds)
			r.wantText("mine.txt", "two\n")
			r.wantText("z.txt", "n\n")
			if _, kept := held(t, r.repo)["口径二\n"]; kept != c.stuck {
				t.Fatalf("the one the turn left is kept: %v", kept)
			}
		})
	}
}

// What cannot be brought back is said, with where to find it.
func TestUndoThatCannotGoBack(t *testing.T) {
	t.Parallel()
	r, git := newChangesRig(t)
	r.turn("echo one more > mine.txt; echo 口径二 > 账单.md")
	plan, _ := r.askUndo("")
	r.d.onUndo = func(at string, i int) error {
		if at == "move" && i == 1 {
			put(t, r.repo, "mine.txt", "saved over it\n")
			return errors.New("no more")
		}
		return nil
	}
	ask := protocol.TurnUndoRequest{SessionID: "ses", Turn: plan.Turn}
	_, err := r.d.undoTurn(t.Context(), ask)
	stuck, refused := r.askUndo("")
	if err == nil || refused != "" || !slices.Equal(stuck.Stuck, []string{"mine.txt"}) || !strings.HasPrefix(stuck.Aside, filepath.Join(r.repo, ".git", "alex", "undone")+"/") {
		t.Fatalf("offers %+v %s, says %v", stuck, refused, err)
	}
	if !strings.Contains(err.Error(), "撤销前的样子：mine.txt。") || !strings.Contains(err.Error(), stuck.Aside+" ") || strings.Contains(err.Error(), "没有动") {
		t.Fatalf("says %v", err)
	}
	if got := git("status", "--porcelain"); got != "M mine.txt\n M 账单.md" && got != "M mine.txt\n M \"\\350\\264\\246\\345\\215\\225.md\"" {
		t.Fatalf("Git sees %q", got)
	}
	r.wantText("mine.txt", "saved over it\n")
	r.wantText("账单.md", "口径二\n")
	if got, err := os.ReadFile(filepath.Join(stuck.Aside, "mine.txt")); err != nil || string(got) != "one more\n" {
		t.Fatalf("kept %q %v", got, err)
	}
	// Once he has moved his own out of the way, the old one gets its place again,
	// unless he has fetched it himself.
	r.d.onUndo = nil
	if err := os.Remove(filepath.Join(r.repo, "mine.txt")); err != nil {
		t.Fatal(err)
	}
	sh(t, r.repo, "cp -p '"+stuck.Aside+"/mine.txt' mine.txt")
	if again, refused := r.askUndo(""); refused != "" || len(again.Stuck) > 0 {
		t.Fatalf("still stuck: %+v %s", again, refused)
	}
	r.wantUndone("mine.txt", "账单.md")
	r.wantText("mine.txt", "one\n")
}

func TestUndoThatIsStuckGoesOnOnceThereIsRoom(t *testing.T) {
	t.Parallel()
	r, _ := newChangesRig(t)
	r.turn("echo one more > mine.txt; echo 口径二 > 账单.md", auto)
	own := filepath.Join(r.d.cfg.NodeDir, "worktrees", "ses")
	plan, _ := r.askUndo("")
	r.d.onUndo = func(at string, i int) error {
		if at == "move" && i == 1 {
			put(t, own, "mine.txt", "saved over it\n")
			return errors.New("no more")
		}
		return nil
	}
	if _, refused := r.askUndo(plan.Turn); !strings.Contains(refused, "mine.txt") {
		t.Fatalf("says %q", refused)
	}
	r.d.onUndo = nil
	if err := r.d.settleUndos(t.Context()); err == nil || !strings.Contains(err.Error(), "撤到一半停下了") {
		t.Fatalf("says %v", err)
	}
	sh(t, own, "mv mine.txt saved.txt")
	if again, refused := r.askUndo(""); refused != "" || len(again.Stuck) > 0 || !slices.Equal(undone(again), []string{"mine.txt", "账单.md"}) {
		t.Fatalf("still stuck: %+v %s", again, refused)
	}
	if got, err := os.ReadFile(filepath.Join(own, "mine.txt")); err != nil || string(got) != "one more\n" {
		t.Fatalf("%q %v", got, err)
	}

	// Nor is there anything to do about it once the directory is gone.
	r.d.onUndo = func(string, int) error { panic("the device is gone") }
	func() {
		defer func() { _ = recover() }()
		_, _ = r.d.undoTurn(t.Context(), protocol.TurnUndoRequest{SessionID: "ses", Turn: plan.Turn})
	}()
	if err := os.RemoveAll(own); err != nil {
		t.Fatal(err)
	}
	if err := r.d.settleUndos(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(own); !os.IsNotExist(err) {
		t.Fatalf("is there again: %v", err)
	}
}

// Git goes away in the middle of it.
func TestUndoWithGitKilled(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	fake := fmt.Sprintf("#!/bin/sh\ncase \" $* \" in *' cat-file --batch '*) [ -e %[1]s/kill ] && { dd bs=1 count=9000 2>/dev/null | %[2]s \"$@\"; kill -9 $$; } ;; esac\nexec %[2]s \"$@\"\n", bin, git)
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(fake), 0o755); err != nil { // #nosec G306 -- a program
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	r, _ := newChangesRig(t)
	sh(t, r.repo, "for i in $(seq 1 800); do echo old $i > f$i; done; git add -A; git -c user.name=t -c user.email=t@t commit -qm many")
	r.turn("for i in $(seq 1 800); do echo new $i > f$i; done")
	since := look(t, r.repo)
	put(t, bin, "kill", "")
	undone, refused := r.tryUndo()
	wantOnly(t, nil, since, look(t, r.repo), undone)
	if len(undone) > 0 || !strings.HasSuffix(refused, "一个文件都没有动") {
		t.Fatalf("undid %d, refused with %q", len(undone), refused)
	}
	if err := os.Remove(filepath.Join(bin, "kill")); err != nil {
		t.Fatal(err)
	}
	if undone, refused := r.tryUndo(); len(undone) != 800 {
		t.Fatalf("undid %d, refused with %q", len(undone), refused)
	}
}

// Every one of them is named, however many there are.
func TestUndoNamesAllThatCannotGoBack(t *testing.T) {
	t.Parallel()
	r, _ := newChangesRig(t)
	sh(t, r.repo, "for i in $(seq 10 40); do echo old > f$i; done; git add -A; git -c user.name=t -c user.email=t@t commit -qm many")
	r.turn("for i in $(seq 10 40); do echo new > f$i; done")
	plan, _ := r.askUndo("")
	r.d.onUndo = func(at string, i int) error {
		if at != "move" || i < 30 {
			return nil
		}
		sh(t, r.repo, "for i in $(seq 10 39); do echo saved > f$i; done")
		return errors.New("no more")
	}
	_, err := r.d.undoTurn(t.Context(), protocol.TurnUndoRequest{SessionID: "ses", Turn: plan.Turn})
	for i := 10; i < 40; i++ {
		if err == nil || !strings.Contains(err.Error(), fmt.Sprint("f", i)) {
			t.Fatalf("f%d is missing in %v", i, err)
		}
	}
}

// The device died in the middle, and before it is back the owner helps himself.
func TestUndoLeavesWhatTheOwnerBroughtBackHimself(t *testing.T) {
	t.Parallel()
	for _, at := range []string{"write 0", "write 1", "move 0", "move 1"} {
		t.Run(at, func(t *testing.T) {
			t.Parallel()
			r, git := newChangesRig(t)
			sh(t, r.repo, "echo a > a.txt; git add -A; git -c user.name=t -c user.email=t@t commit -qm more; chmod 644 *")
			r.turn("echo a2 > a.txt; rm mine.txt; echo 口径二 > 账单.md")
			plan, _ := r.askUndo("")
			r.d.onUndo = func(step string, i int) error {
				if fmt.Sprint(step, " ", i) == at {
					panic("the device is gone")
				}
				return nil
			}
			func() {
				defer func() { _ = recover() }()
				_, _ = r.d.undoTurn(t.Context(), protocol.TurnUndoRequest{SessionID: "ses", Turn: plan.Turn})
			}()
			r.d.onUndo = nil
			sh(t, r.repo, "git checkout -- .")
			err := r.d.settleUndos(t.Context())
			r.wantText("a.txt", "a\n")
			r.wantText("mine.txt", "one\n")
			r.wantText("账单.md", "口径一\n")
			if at == "move 1" { // what the turn had left there is still around, for him to choose
				if err == nil || !strings.Contains(err.Error(), "撤销前的样子：a.txt。") {
					t.Fatalf("says %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			r.wantRefused("这些文件已经是这一轮之前的样子")
			if got := git("status", "--porcelain"); got != "" {
				t.Fatalf("leaves %q", got)
			}
		})
	}
}

// It took longer than it may. What it says is over must be.
func TestUndoThatRanOutOfTime(t *testing.T) {
	t.Parallel()
	r, _ := newChangesRig(t)
	r.turn("rm mine.txt; echo 口径二 > 账单.md")
	since := look(t, r.repo)
	c, err := r.d.journal.changes(t.Context(), "ses")
	if err != nil {
		t.Fatal(err)
	}
	n, err := r.d.journal.note(t.Context(), "ses", c.after)
	if err != nil {
		t.Fatal(err)
	}
	u := undo{Daemon: r.d, sid: "ses", c: c, n: n, g: n.dir(c.root)}
	if _, err := u.plan(t.Context()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r.d.onUndo = func(step string, i int) error {
		if step == "move" && i == 1 {
			cancel()
		}
		return nil
	}
	if err := u.files(ctx); err == nil || !strings.HasSuffix(err.Error(), "一个文件都没有动") {
		t.Fatalf("says %v", err)
	}
	r.d.onUndo = nil
	wantOnly(t, nil, since, look(t, r.repo), nil)
	var undoing int
	if err := r.d.journal.db.QueryRowContext(t.Context(), `SELECT count(*) FROM turn_notes WHERE undoing`).Scan(&undoing); err != nil || undoing != 0 {
		t.Fatalf("still under way: %d %v", undoing, err)
	}
	sh(t, r.repo, "git checkout -- mine.txt")
	if err := r.d.settleUndos(t.Context()); err != nil {
		t.Fatal(err)
	}
	r.wantText("mine.txt", "one\n")
}

// Nobody waits for the answer any longer, but what went wrong is still what is said.
func TestUndoSaysWhatWentWrongHoweverLongItTook(t *testing.T) {
	t.Parallel()
	r, _ := newChangesRig(t)
	r.turn("echo one more > mine.txt; echo 口径二 > 账单.md")
	plan, _ := r.askUndo("")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r.d.onUndo = func(at string, i int) error {
		if at == "move" && i == 1 {
			cancel()
			put(t, r.repo, "mine.txt", "saved over it\n")
			return errors.New("no more")
		}
		return nil
	}
	params, _ := json.Marshal(protocol.TurnUndoRequest{SessionID: "ses", Turn: plan.Turn})
	r.d.mu.Lock()
	conn := r.d.conn
	r.d.mu.Unlock()
	r.d.serveChanges(ctx, conn, protocol.WireMessage{ID: "late", Method: protocol.MethodTurnUndo, Params: params})
	if msg := r.reply("late"); msg.Error == nil || !strings.Contains(msg.Error.Message, "mine.txt") || !strings.Contains(msg.Error.Message, "/.git/alex/undone/") {
		t.Fatalf("says %+v", msg.Error)
	}
}

// Of two that are at work together both know, even if one is done before the
// other has begun, or begins only while the first is being looked through.
func TestUndoIsNotOfferedToEitherOfTwo(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	fake := fmt.Sprintf(`#!/bin/sh
case "$GIT_INDEX_FILE $* " in */turn-index/ses_slow*' add -A ') [ -e %[1]s/hold ] && { : > %[1]s/held; while [ -e %[1]s/hold ]; do sleep .05; done; } ;; esac
exec %[2]s "$@"
`, bin, git)
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(fake), 0o755); err != nil { // #nosec G306 -- a program
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	held := func() {
		t.Helper()
		for {
			if _, err := os.Stat(filepath.Join(bin, "held")); err == nil {
				return
			}
			if t.Context().Err() != nil {
				t.Fatal("nobody waits")
			}
		}
	}
	as := func(sid domain.SessionID) func(*protocol.DispatchCommandParams) {
		return func(p *protocol.DispatchCommandParams) { p.SessionID = sid }
	}
	refused := func(r *changesRig, sid domain.SessionID) {
		t.Helper()
		if out, err := r.d.undoTurn(t.Context(), protocol.TurnUndoRequest{SessionID: sid}); err == nil || !strings.Contains(err.Error(), "别的对话") {
			t.Errorf("offers %s to undo %+v, says %v", sid, out, err)
		}
	}
	t.Run("one is done before the other has begun", func(t *testing.T) {
		r, _ := newChangesRig(t)
		r.begin("echo first > first.txt; while [ ! -e "+bin+"/go ]; do sleep .05; done; echo more >> first.txt", as("ses_quick"))
		r.event(protocol.EventSessionStarted)
		put(t, bin, "hold", "")
		r.begin("echo second > second.txt", as("ses_slow"))
		held()
		put(t, bin, "go", "")
		r.event(protocol.EventSessionCompleted)
		sh(t, bin, "rm hold held")
		r.event(protocol.EventSessionCompleted)
		refused(r, "ses_quick")
		refused(r, "ses_slow")
	})
	t.Run("one begins while the other is looked through", func(t *testing.T) {
		r, _ := newChangesRig(t)
		r.begin("echo first > first.txt; while [ ! -e "+bin+"/on ]; do sleep .05; done", as("ses_slow"))
		r.event(protocol.EventSessionStarted)
		put(t, bin, "hold", "")
		put(t, bin, "on", "")
		held()
		r.begin("echo second > second.txt; while [ ! -e "+bin+"/off ]; do sleep .05; done", as("ses_quick"))
		for fileSize(filepath.Join(r.repo, "second.txt")) == 0 {
			if t.Context().Err() != nil {
				t.Fatal("the turn never wrote")
			}
		}
		sh(t, bin, "rm hold held")
		r.event(protocol.EventSessionCompleted)
		put(t, bin, "off", "")
		r.event(protocol.EventSessionCompleted)
		refused(r, "ses_slow")
		refused(r, "ses_quick")
	})
}

// A merge would bring over what is half undone, and a clean-up take it away.
func TestUndoAndMergeKeepOutOfEachOthersWay(t *testing.T) {
	t.Parallel()
	r, git := newChangesRig(t)
	git("config", "user.name", "t")
	git("config", "user.email", "t@t")
	git("add", "-A")
	r.turn("echo 口径二 > 账单.md; echo x > new.txt", auto)
	rec := WorktreeRecord{SessionID: "ses", RepoRoot: r.repo, WorktreePath: filepath.Join(r.d.cfg.NodeDir, "worktrees", "ses"), JournalPath: r.journalPath()}
	merge := func() error { _, err := MergeWorktree(t.Context(), rec, false, ""); return err }
	clean := func(force bool) error { return CleanWorktree(t.Context(), rec, force, "") }
	stays := func(what, why string, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), why) || !isDir(rec.WorktreePath) {
			t.Errorf("%s: %v", what, err)
		}
		if got := git("status", "--porcelain"); got != "" {
			t.Fatalf("%s left %q", what, got)
		}
	}
	plan, _ := r.askUndo("")
	r.d.onUndo = func(at string, i int) error {
		if at == "move" && i == 1 {
			stays("merge", "撤销", merge())
			stays("clean", "撤销", clean(false))
			stays("clean by force", "撤销", clean(true))
			panic("the device is gone")
		}
		return nil
	}
	func() {
		defer func() { _ = recover() }()
		_, _ = r.d.undoTurn(t.Context(), protocol.TurnUndoRequest{SessionID: "ses", Turn: plan.Turn})
	}()
	r.d.onUndo = nil
	stays("merge of half of it", "撤销", merge())
	stays("clean of half of it", "撤销", clean(false))

	// The other way round.
	dir, err := gitRun(t.Context(), rec.WorktreePath, "rev-parse", "--absolute-git-dir")
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(strings.TrimSpace(dir))
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	half := look(t, rec.WorktreePath)
	if out, refused := r.askUndo(plan.Turn); !strings.Contains(refused, "合并") {
		t.Fatalf("%+v %s", out, refused)
	}
	if err := r.d.settleUndos(t.Context()); err == nil || !strings.Contains(err.Error(), "合并") {
		t.Fatalf("cleaned up in the middle of it: %v", err)
	}
	wantOnly(t, nil, half, look(t, rec.WorktreePath), nil)
	_ = f.Close()
	r.wantUndone("new.txt", "账单.md")
	if err := merge(); err != nil || isDir(rec.WorktreePath) {
		t.Fatal(err)
	}
	if got := git("status", "--porcelain"); got != "" {
		t.Fatalf("leaves %q", got)
	}
}

// Nor is the repository merged into while something is undone there.
func TestNothingIsMergedIntoWhatIsBeingUndone(t *testing.T) {
	t.Parallel()
	r, git := newChangesRig(t)
	own := filepath.Join(t.TempDir(), "own")
	if err := CreateWorktree(t.Context(), r.repo, own); err != nil {
		t.Fatal(err)
	}
	put(t, own, "theirs.txt", "x\n")
	rec := WorktreeRecord{SessionID: "ses_other", RepoRoot: r.repo, WorktreePath: own, JournalPath: r.journalPath()}
	r.turn("echo 口径二 > 账单.md; git -c user.name=t -c user.email=t@t commit -qam done")
	plan, _ := r.askUndo("")
	for _, dies := range []string{"place", "write"} {
		r.d.onUndo = func(at string, _ int) error {
			if at == "write" { // the repository is still clean
				if res, err := MergeWorktree(t.Context(), rec, true, ""); err == nil || !strings.Contains(err.Error(), "撤销") {
					t.Errorf("%+v %v", res, err)
				}
			}
			if at == dies {
				panic("the device is gone")
			}
			return nil
		}
		func() {
			defer func() { _ = recover() }()
			_, _ = r.d.undoTurn(t.Context(), protocol.TurnUndoRequest{SessionID: "ses", Turn: plan.Turn})
		}()
		if dies == "write" {
			break
		}
		if res, err := MergeWorktree(t.Context(), rec, true, ""); err == nil || !strings.Contains(err.Error(), "停在一半") {
			t.Errorf("%+v %v", res, err)
		}
		if got := git("ls-files", "--others", "theirs.txt"); got != "" {
			t.Fatalf("brought over %q", got)
		}
		if err := r.d.settleUndos(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	// One that broke off before it had touched anything is in nobody's way.
	if res, err := MergeWorktree(t.Context(), rec, true, ""); err != nil || !res.AppliedPatch {
		t.Errorf("%+v %v", res, err)
	}
	r.d.onUndo = nil
	r.wantUndone("账单.md")
	r.wantText("theirs.txt", "x\n")
}
