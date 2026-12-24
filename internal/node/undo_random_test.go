package node

import (
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/protocol"
)

// chaos is somebody who does whatever comes to his mind to the files of a
// repository, a directory next to it and a repository inside.
type chaos struct {
	*rand.Rand
	t         *testing.T
	repo, out string
	n, more   int  // how much else there is to do
	prints    bool // what a filter keeps from Git
	sparse    bool // some directories are not checked out
	did       []string
}

func (c *chaos) file(places ...string) string { return places[c.IntN(len(places))] }

// name is one that may be there or not.
func (c *chaos) name() string {
	top := c.file(c.repo, c.repo, c.repo, c.repo, c.out)
	return filepath.Join(top, c.file("", "d", "d/e", "data", "neu"), c.file("a", "b", "c.key", "d.key", "neu", "说明 1"))
}

// there is a file or a directory that is there.
func (c *chaos) there() string {
	var all []string
	for _, dir := range []string{c.repo, c.out} {
		_ = filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
			if e.Name() == ".git" {
				if e.IsDir() {
					return fs.SkipDir
				}
				return nil // the one of a copy is a file, and the rest of the directory is wanted
			}
			if err == nil && path != dir && path != c.repo+"/sub" && path != c.repo+"/sub/a" && path != c.repo+"/sub/.gitignore" {
				all = append(all, path)
			}
			return nil
		})
	}
	if len(all) == 0 {
		return filepath.Join(c.repo, "a")
	}
	return c.file(all...)
}

func (c *chaos) text() []byte {
	c.n++
	return fmt.Appendf(nil, "%d %s", c.n, strings.Repeat("x", c.IntN(3)*40))
}

func appendTo(name string, text []byte) error {
	f, err := os.OpenFile(name, os.O_APPEND|os.O_WRONLY, 0) // #nosec G304 -- of a test
	if err != nil {
		return err
	}
	_, err = f.Write(text)
	return errors.Join(err, f.Close())
}

// act does one thing. That it may not work out is part of it.
func (c *chaos) act() {
	from, to := c.there(), c.name()
	if c.IntN(4) == 0 {
		to = c.there()
	}
	_ = os.MkdirAll(filepath.Dir(to), 0o755) // #nosec G301 -- of a test
	run := func(name string, args ...string) error {
		out, err := exec.CommandContext(c.t.Context(), name, args...).CombinedOutput()
		if err != nil {
			return fmt.Errorf("%w %s", err, out)
		}
		return nil
	}
	var what string
	var err error
	kind := c.IntN(16 + c.more)
	if c.prints && c.IntN(4) == 0 {
		kind = 21
	}
	if c.sparse && c.IntN(5) == 0 {
		kind = 22 + c.IntN(3)
	}
	switch kind {
	case 0, 1, 2:
		what, err = "write", os.WriteFile(to, c.text(), 0o644) // #nosec G306 -- of a test
	case 3:
		what, err = "write to a new one of the same name", os.WriteFile(to+"~", c.text(), 0o600)
		if err == nil {
			err = os.Rename(to+"~", to)
		}
	case 4, 5, 6, 7:
		what, err = "move", os.Rename(from, to)
	case 8:
		what, err = "copy and remove", run("cp", "-R", from, to)
		if err == nil {
			err = os.RemoveAll(from)
		}
	case 9:
		what, err = "copy and keep the times", run("cp", "-Rp", from, to)
	case 10:
		what, err = "remove", os.RemoveAll(from)
	case 11:
		what, err = "link", os.Symlink(c.file("a", "d", "nowhere"), to)
	case 12:
		what, err = "second name", os.Link(from, to)
	case 13:
		modes := []os.FileMode{0o600, 0o644, 0o755}
		if isDir(from) {
			modes = []os.FileMode{0o700, 0o750, 0o755}
		}
		what, err = "permissions", os.Chmod(from, modes[c.IntN(3)])
	case 14:
		rules := []string{"*.key\n/data/\n", "*.key\n", "/data/\n", ""}
		what, err = "ignore", os.WriteFile(filepath.Join(c.repo, ".gitignore"), []byte(c.file(rules...)), 0o644) // #nosec G306 -- of a test
	case 15:
		what, err = "commit", run("sh", "-c", "cd '"+c.repo+"' && "+commitAll)
	case 16:
		if base := filepath.Base(from); base != ".gitignore" {
			to = filepath.Join(filepath.Dir(from), strings.ToUpper(base[:1])+base[1:])
		}
		what, err = "in other letters", os.Rename(from, to)
	case 17:
		what, err = "add by force", run("git", "-C", c.repo, "add", "-f", "--", from)
	case 18:
		what, err = "append", appendTo(from, c.text())
	case 19:
		what, err = "take the place of what is there", os.RemoveAll(from)
		if err == nil && isDir(filepath.Dir(from)) {
			if err = os.Mkdir(from, 0o755); err == nil { // #nosec G301 -- of a test
				err = os.WriteFile(filepath.Join(from, "in"), c.text(), 0o644) // #nosec G306 -- of a test
			}
		}
	case 20:
		if to = filepath.Join(c.repo, c.file("d", "nest")); isDir(to) {
			what, err = "a repository", run("sh", "-c", "cd '"+to+"' && git init -q && "+commitAll)
		} else {
			what, err = "a new repository", run("sh", "-c", "git init -q '"+to+"' && echo n > '"+to+"/n'")
		}
	case 21:
		for range 30 {
			if info, e := os.Lstat(from); e == nil && info.Mode().IsRegular() && strings.HasPrefix(from, c.repo) {
				break
			}
			from = c.there()
		}
		what, err = "print", run("sh", "-c", `[ -f "$1" ] && printf out:$2 >> "$1" && touch -t 200109090146 "$1" && cd "$3" && git add -- "$1"`, "sh", from, strconv.Itoa(c.IntN(1000)), c.repo)
	case 22: // until then Git does not know that they are there, or gone
		what, err = "check out the others", run("sh", "-c", "cd '"+c.repo+"' && git checkout --ignore-skip-worktree-bits HEAD -- d && git status")
	case 23:
		what, err = "tidy the others away", run("sh", "-c", "cd '"+c.repo+"' && git status && git sparse-checkout reapply")
	case 24:
		what, err = "commit the others as well", run("sh", "-c", "cd '"+c.repo+"' && git add --sparse -A && git "+asMe+"commit -qm others")
	}
	short := strings.NewReplacer(c.repo, "REPO", c.out, "OUT")
	c.did = append(c.did, short.Replace(fmt.Sprintf("%s %s -> %s: %v", what, from, to, err)))
}

const (
	asMe   = "-c user.name=t -c user.email=t@t "
	noMore = "; git sparse-checkout set --no-cone '/*' '!/d/'" // is checked out
)

// Files come from anywhere and go anywhere, before the turn, in it and after
// it, while the undo is at work and after it broke off. Whatever it does, all
// that was on the disk before is there afterwards, in its place or aside.
func TestUndoLosesNothing(t *testing.T) {
	t.Parallel()
	rounds, first := 24, 1
	if n, err := strconv.Atoi(os.Getenv("ALEX_UNDO_ROUNDS")); err == nil {
		rounds = n
		first = int(time.Now().Unix()) // #nosec G115 -- a seed
	}
	for seed := first; seed < first+rounds; seed++ {
		t.Run(fmt.Sprint("seed ", seed), func(t *testing.T) {
			t.Parallel()
			repo, git := repository(t)
			c := &chaos{Rand: rand.New(rand.NewPCG(uint64(seed), 0)), t: t, repo: repo, out: t.TempDir()} // #nosec G115 G404 -- to be had again
			defer func() {
				if t.Failed() || testing.Verbose() {
					t.Logf("%s", strings.Join(c.did, "\n"))
				}
			}()
			git("init", "-q", "sub")
			sh(t, repo, "mkdir -p d/e data; echo a > a; echo b > b; echo da > d/a; echo de > d/e/a; echo SECRET > c.key; echo rows > data/a; printf '*.key\\n/data/\\n' > .gitignore; echo s > sub/a; echo K > sub/c.key; echo '*.key' > sub/.gitignore")
			sh(t, repo, "(cd sub; "+commitAll+"); git add -A 2>/dev/null; "+commitAll)
			if c.sparse = seed%4 == 1; c.sparse {
				sh(t, repo, "true"+noMore)
			}
			sh(t, c.out, "mkdir d; echo OUT > a; echo OUTD > d/a; echo OUTK > c.key")
			nodeDir := t.TempDir()
			start := func() *Daemon {
				d, err := NewDaemon(t.Context(), DaemonConfig{NodeName: "chaos", NodeDir: nodeDir})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = d.Close(t.Context()) })
				return d
			}
			all := func() map[string]string { return held(t, repo, c.out) }
			acts := func(who string, n int) {
				c.did = append(c.did, who)
				for range n {
					c.act()
				}
			}
			d := start()
			acts("before", c.IntN(4))
			if err := d.changesBegin(t.Context(), "ses", repo); err != nil {
				t.Skip("no turn begins like this: ", err)
			}
			acts("the turn", 2+c.IntN(7))
			if err := d.changesEnd(t.Context(), "ses", false); err != nil {
				t.Fatal(err)
			}
			d.leaves(t.Context(), "ses")
			if c.IntN(3) == 0 {
				acts("the owner", 1)
			}
			for try := range 6 {
				before, since := all(), look(t, repo)
				at, what := 1+c.IntN(8), c.IntN(6)
				d.onUndo = func(step string, i int) error {
					if at--; at != 0 {
						return nil
					}
					c.did = append(c.did, fmt.Sprintf("at %s %d", step, i))
					switch what {
					case 0:
						return errors.New("no more")
					case 1, 2, 3:
						panic("the device is gone")
					case 4: // what he does away with himself is not lost
						was := all()
						acts("the owner", 1)
						is := all()
						for text := range was {
							if _, ok := is[text]; !ok {
								delete(before, text)
							}
						}
						for text, name := range is {
							before[text] = name
						}
					}
					return nil
				}
				ask := protocol.TurnUndoRequest{SessionID: "ses"}
				died := true
				var done protocol.TurnUndone
				var err error
				func() {
					defer func() { _ = recover() }()
					if done, err = d.undoTurn(t.Context(), ask); err == nil {
						ask.Turn, ask.Leave = done.Turn, len(done.Stuck) > 0 && c.IntN(2) == 0
						done, err = d.undoTurn(t.Context(), ask)
					}
					died = false
				}()
				c.did = append(c.did, fmt.Sprintf("undo %d: died %v, %+v, %v", try, died, done, err))
				wantHeld(t, before, all())
				if err != nil && what != 4 && strings.HasSuffix(err.Error(), "一个文件都没有动") {
					wantOnly(t, nil, since, look(t, repo), nil)
				}
				if t.Failed() || done.Done && !ask.Leave || err != nil && strings.HasPrefix(err.Error(), "没有可以撤销") {
					return
				}
				if died {
					if c.IntN(2) == 0 {
						acts("the owner", 1)
					}
					before, d = all(), start()
					c.did = append(c.did, fmt.Sprintf("the device is back: %v", d.settleUndos(t.Context())))
					wantHeld(t, before, all())
				} else if c.IntN(3) == 0 {
					acts("the owner", 1)
				}
			}
		})
	}
}
