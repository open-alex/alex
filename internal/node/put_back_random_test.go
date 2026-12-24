package node

import (
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/protocol"
)

// alike tells whether two files say the same. Who may read one of his is his own
// affair, as is a directory with nothing in it.
func alike(a, b string) bool {
	if len(a) > 10 && len(b) > 10 && a[0] == '-' && b[0] == '-' && a[3] == b[3] {
		return a[10:] == b[10:]
	}
	return a == b
}

// spelled tells how he writes the names of a list, and the one of a new file in a
// directory of his: where big and small letters are the same he may have changed
// them. One the conversation has changed has to come to him as it is.
func spelled(his, began map[string]string) func(name string) string {
	if runtime.GOOS != "darwin" {
		return func(name string) string { return name }
	}
	at, was := map[string]string{}, map[string]string{}
	for name := range his {
		for ; name != "."; name = filepath.Dir(name) {
			at[strings.ToLower(name)] = name
		}
	}
	for name := range began {
		was[strings.ToLower(name)] = name
	}
	return func(name string) string {
		if old, ok := was[strings.ToLower(name)]; ok && old != name {
			return name
		}
		for top := name; top != "."; top = filepath.Dir(top) {
			if its, ok := at[strings.ToLower(top)]; ok {
				return its + name[len(top):]
			}
		}
		return name
	}
}

// named has the names of a list, without what is said of them there.
func named(at func(string) string, names ...string) map[string]bool {
	all := map[string]bool{}
	for _, name := range names {
		name = strings.SplitN(name, "（", 2)[0]
		all[name], all[at(name)] = true, true
	}
	return all
}

// inOtherLetters tells whether a file of his is there under the name it was put back
// with, which is the old one in other letters.
func inOtherLetters(now map[string]string, name, old string) bool {
	_, there := now[name]
	return runtime.GOOS == "darwin" && there && name != old && strings.EqualFold(name, old)
}

// inSmallLetters is what is there but for how the names are written, where that is
// all the same, and for directories with nothing in them.
func inSmallLetters(files map[string]string) map[string]string {
	all := map[string]string{}
	for name, is := range files {
		if runtime.GOOS == "darwin" {
			name = strings.ToLower(name)
		}
		if is != "empty directory" {
			all[name] = is
		}
	}
	return all
}

// asMade tells whether a file has what the conversation has made of it: the text, if
// it has changed that, and the permissions, if it has changed those. The rest may be
// whatever the owner likes.
func asMade(was, is, now string) bool {
	for _, s := range []string{was, is, now} {
		if len(s) < 11 || s[0] != '-' {
			return false
		}
	}
	return (was[10:] == is[10:] || now[10:] == is[10:]) && (was[3] == is[3] || now[3] == is[3])
}

// removals are the files Git says are gone from a copy.
func removals(t *testing.T, own string) (names []string) {
	t.Helper()
	states, err := gitDir{root: own}.list(t.Context(), "status", "--porcelain", "-z", "--no-renames", "--untracked-files=no", "--ignore-submodules=all")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range states {
		if s[1] == 'D' || s[0] == 'D' {
			names = append(names, s[3:])
		}
	}
	return names
}

// Both sides do whatever comes to their minds, in the same directory and in a copy
// of it, and go on while it is put back or after that broke off. Every file the
// owner had is then in its place as it was, or on the list he agreed to; what was
// in it is still on the disk; and what the conversation did is with him or, with a
// reason, in the copy. That goes for what it does after some of it went to him as well,
// be it to take that back, and for all of it once he has undone that.
func TestPutBackLosesNothing(t *testing.T) {
	t.Parallel()
	rounds, first := 4, 1
	if n, err := strconv.Atoi(os.Getenv("ALEX_UNDO_ROUNDS")); err == nil {
		rounds = n
		first = int(time.Now().Unix()) // #nosec G115 -- a seed
	}
	if n, err := strconv.Atoi(os.Getenv("ALEX_UNDO_SEED")); err == nil {
		first = n
	}
	for seed := first; seed < first+rounds; seed++ {
		t.Run(fmt.Sprint("seed ", seed), func(t *testing.T) {
			t.Parallel()
			repo, git := repository(t)
			nodeDir := t.TempDir()
			own := filepath.Join(nodeDir, "worktrees", "ses")
			random := rand.New(rand.NewPCG(uint64(seed), 1)) // #nosec G115 G404 -- to be had again
			owner := &chaos{Rand: random, t: t, repo: repo, out: t.TempDir(), more: 3}
			it := &chaos{Rand: random, t: t, repo: own, out: t.TempDir(), more: 5, n: 1000}
			var did []string
			acts := func(who string, c *chaos, n int) {
				c.did = nil
				for range n {
					c.act()
				}
				did = append(append(did, who), c.did...)
			}
			defer func() {
				if t.Failed() || testing.Verbose() {
					t.Logf("%s", strings.Join(did, "\n"))
				}
			}()
			git("init", "-q", "sub")
			git("config", "maintenance.auto", "false") // it goes on by itself, and into a directory that is to be removed
			sh(t, repo, "mkdir -p d/e data; echo a > a; echo b > b; echo da > d/a; echo de > d/e/a; echo SECRET > c.key; echo rows > data/a; printf '*.key\\n/data/\\n' > .gitignore; echo s > sub/a; echo K > sub/c.key; echo '*.key' > sub/.gitignore")
			sh(t, repo, "(cd sub; "+commitAll+"); git add -A 2>/dev/null; "+commitAll)
			sh(t, owner.out, "mkdir d; echo OUT > a; echo OUTD > d/a; echo OUTK > c.key")
			sh(t, it.out, "mkdir d; echo ITS > a; echo ITSD > d/a; echo ITSK > c.key")
			start := func() *Daemon {
				d, err := NewDaemon(t.Context(), DaemonConfig{NodeName: "chaos", NodeDir: nodeDir})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = d.Close(t.Context()) })
				return d
			}
			all := func() map[string]string { return held(t, repo, owner.out) }
			d := start()
			acts("before", owner, owner.IntN(5))
			if err := newCopy(t.Context(), repo, own); err != nil {
				t.Skip("no copy begins like this: ", err)
			}
			if err := d.journal.RecordWorktree(t.Context(), own, repo, "ses"); err != nil {
				t.Fatal(err)
			}
			began, old := look(t, own), filepath.Join(t.TempDir(), "old")
			sh(t, own, "cp -Rp . '"+old+"'")
			acts("the conversation", it, 2+it.IntN(7))
			acts("the owner", owner, max(0, owner.IntN(5)-2))
			mixed := map[string]bool{}  // of both, and nothing more is to be done about them
			came := map[string]string{} // what he has once had as the conversation made it is his to go on with
			went := map[string]bool{}   // and this was brought to him last, with a file of that name or without
			for try := range 8 {
				diff, err := d.turnChanges(t.Context(), "ses", "")
				if err != nil {
					t.Fatalf("cannot be shown: %v", err)
				}
				if owner.IntN(6) == 0 { // after he has looked
					acts("the owner, late", owner, 1)
				}
				before, since, theirs := all(), look(t, repo), look(t, own)
				removed := removals(t, own)
				at, what := 1+owner.IntN(12), owner.IntN(6)
				meddled, allIn := false, false
				d.onUndo = func(step string, i int) error {
					if at--; at != 0 {
						return nil
					}
					allIn = step == "compare" // and there is nothing to go back to
					did = append(did, fmt.Sprintf("at %s %d", step, i))
					switch what {
					case 0:
						return errors.New("no more")
					case 1, 2:
						panic("the device is gone")
					case 3: // what he does away with himself is not lost
						meddled = true
						was := all()
						acts("the owner, meanwhile", owner, 1)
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
				died, keep := true, owner.IntN(2) == 0
				var res WorktreeMergeResult
				func() {
					defer func() { _ = recover() }()
					res, err = d.putBack(t.Context(), protocol.TurnUndoRequest{SessionID: "ses", Keep: keep, Agreed: diff.Key})
					died = false
				}()
				d.onUndo = nil
				maps.Copy(mixed, named(spelled(since, began), res.Both...))
				did = append(did, fmt.Sprintf("put back %d: died %v, %+v, %v", try, died, res, err))
				now := look(t, repo)
				wantHeld(t, before, all())
				if !res.Cleaned {
					wantOnly(t, nil, theirs, look(t, own), nil)
				}
				switch {
				case died:
					if owner.IntN(2) == 0 {
						meddled = true
						acts("the owner, before it is back", owner, 1)
					}
					before, d = all(), start()
					did = append(did, fmt.Sprintf("the device is back: %v", d.settleUndos(t.Context())))
					wantHeld(t, before, all())
					if !meddled && !allIn && isDir(own) {
						wantOnly(t, nil, since, look(t, repo), nil)
					}
				case err != nil && !meddled:
					wantOnly(t, nil, since, now, nil)
				case err == nil && !meddled:
					var names []string
					for _, f := range diff.Files {
						names = append(names, f.Path)
					}
					his := spelled(since, began)
					seen, less, left, ignored := named(his, slices.Concat(names, diff.Less)...), named(his, diff.Less...), named(his, res.Left...), diff.Ignored
					for name, was := range since {
						is, there := now[name]
						for dir := range now {
							there = there || strings.HasPrefix(dir, name+"/") && was == "empty directory"
						}
						if is == was || there && was == "empty directory" {
							continue
						}
						if !seen[name] {
							t.Errorf("%s was %q, is %q, and he was not told: %+v", name, was, is, diff.Files)
						}
						if !there && !less[name] && was != "empty directory" && !slices.ContainsFunc(names, func(other string) bool { return inOtherLetters(now, other, name) }) {
							t.Errorf("%s is gone, and he was not told: %q", name, diff.Less)
						}
					}
					for name, is := range theirs {
						base, had := came[name]
						if !had {
							base = began[name]
						}
						if alike(is, base) || is == "empty directory" || mixed[name] || left[name] || slices.ContainsFunc(ignored, func(i string) bool { return i == name || strings.HasSuffix(i, "/") && strings.HasPrefix(name, i) }) ||
							slices.ContainsFunc(res.Left, func(l string) bool { return strings.HasSuffix(l, "/") && strings.HasPrefix(name, l) }) {
							continue
						}
						if !alike(now[name], is) && !alike(now[his(name)], is) && !slices.ContainsFunc(slices.Collect(maps.Keys(began)), func(was string) bool {
							return (was == name || inOtherLetters(theirs, name, was)) && asMade(began[was], is, now[name])
						}) && !asMade(base, is, now[name]) {
							t.Errorf("%s of the conversation is %q, he has %q", name, is, now[his(name)])
						}
					}
					for name, was := range went {
						is, has := now[name]
						if _, there := theirs[name]; was && !there && has && is != "empty directory" && !mixed[name] && !left[name] && !inOtherLetters(theirs, spelled(theirs, nil)(name), name) {
							t.Errorf("the conversation has taken %s back, he still has %q, and nothing says why", name, is)
						}
					}
					for _, name := range removed {
						if _, there := theirs[name]; there || left[name] || left[strings.ToLower(name)] {
							continue
						}
						if is, has := now[name]; has && alike(is, began[name]) && !inOtherLetters(theirs, spelled(theirs, nil)(name), name) {
							t.Errorf("the conversation has removed %s, he still has it, and nothing says why", name)
						} else if git("ls-files", "-t", "--", name) == "S "+name {
							t.Errorf("the conversation has removed %s, he has it in Git, and nothing says why", name)
						}
					}
					if !slices.Equal(diff.Clash, res.Left) || !slices.Equal(diff.Less, res.Less) || !slices.Equal(diff.Both, res.Both) || res.Cleaned != (!keep && len(res.Left)+len(res.Problem) == 0) {
						t.Errorf("not what was announced: %+v", diff)
					}
					for _, name := range res.Left {
						if res.Why[name] == "" {
							t.Errorf("%s has not gone, and nothing says why", name)
						}
					}
					if notes, _ := os.ReadDir(filepath.Join(repo, ".git", "alex", "putting-back")); len(notes) > 0 {
						t.Errorf("leaves notes: %v", notes)
					}
				}
				if t.Failed() || res.Cleaned || !isDir(own) {
					return
				}
				had, brought := maps.Clone(came), maps.Clone(went)
				if !died && err == nil {
					for name, is := range theirs {
						if alike(now[name], is) {
							came[name] = is
						}
					}
					for _, name := range res.Files {
						came[name] = theirs[name]
						_, went[name] = theirs[name]
					}
				}
				if !died && !meddled && err == nil && len(res.Files) > 0 && owner.IntN(3) == 0 {
					plan, no := d.undoTurn(t.Context(), protocol.TurnUndoRequest{SessionID: "ses"})
					if no == nil {
						plan, no = d.undoTurn(t.Context(), protocol.TurnUndoRequest{SessionID: "ses", Turn: plan.Turn})
					}
					did = append(did, fmt.Sprintf("undone: %+v, %v", plan, no))
					// What Git sees no change in, as other letters, leaves the one before to be undone.
					names := func(list []string) string {
						return strings.ToLower(strings.Join(slices.Sorted(slices.Values(list)), "\n"))
					}
					if plan.Done && names(slices.Concat(plan.Back, plan.Removed, plan.Kept)) == names(res.Files) {
						came, went = had, brought
						if len(plan.Kept) == 0 {
							wantOnly(t, nil, inSmallLetters(since), inSmallLetters(look(t, repo)), nil)
						}
					}
				}
				acts("the owner, again", owner, owner.IntN(2))
				acts("the conversation, again", it, it.IntN(3))
				for _, name := range slices.Sorted(maps.Keys(look(t, own))) {
					if name != ".git" && !strings.HasPrefix(name, "sub") && it.IntN(8) == 0 {
						did = append(did, "as it began: "+name)
						sh(t, own, "rm -rf '"+name+"'; [ ! -e '"+old+"/"+name+"' ] || cp -Rp '"+old+"/"+name+"' '"+name+"'")
					}
				}
			}
		})
	}
}
