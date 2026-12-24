package node

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// taken locks a checkout the way another program at work there does.
func taken(t *testing.T, dir string, how int) (release func()) {
	t.Helper()
	at, err := gitRun(t.Context(), dir, "rev-parse", "--absolute-git-dir")
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(strings.TrimSpace(at))
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(f.Fd()), how); err != nil {
		t.Fatal(err)
	}
	return func() { // a program just being started may still have the file as well
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}
}

// Whatever is at work in either directory, a merge is not for then. That goes
// for a turn that is just beginning, too, which only shares its lock with others.
func TestMergeKeepsOutOfWhatIsLocked(t *testing.T) {
	t.Parallel()
	for _, how := range []int{syscall.LOCK_EX, syscall.LOCK_SH} {
		o := newOwnDir(t, "")
		o.own("echo x > new.txt; git add new.txt; git commit -qm new")
		before := look(t, o.RepoRoot)
		for _, dir := range []string{o.RepoRoot, o.WorktreePath} {
			release := taken(t, dir, how)
			if res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, ""); err == nil || !strings.Contains(err.Error(), dir+" 里正在撤销、合并、清理或开始新的一轮") || len(res.Files) > 0 || !isDir(o.WorktreePath) {
				t.Fatalf("%s: %+v %v", dir, res, err)
			}
			if err := CleanWorktree(t.Context(), o.WorktreeRecord, true, AnyIgnored); dir == o.WorktreePath && (err == nil || !isDir(dir)) {
				t.Fatalf("cleaned up: %v", err)
			} else if dir == o.RepoRoot {
				if err := CreateWorktree(t.Context(), o.RepoRoot, o.WorktreePath); err != nil { // again
					t.Fatal(err)
				}
				o.own("echo x > new.txt; git add new.txt; git commit -qm new")
			}
			release()
		}
		wantOnly(t, nil, before, look(t, o.RepoRoot), nil)
		if _, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, ""); err != nil {
			t.Fatal(err)
		}
	}
}

// What a merge brings to a directory where another conversation is at work would
// be that one's to undo.
func TestNothingIsMergedWhereAnotherIsAtWork(t *testing.T) {
	t.Parallel()
	r, _ := newChangesRig(t)
	own := filepath.Join(t.TempDir(), "own")
	if err := CreateWorktree(t.Context(), r.repo, own); err != nil {
		t.Fatal(err)
	}
	put(t, own, "theirs.txt", "x\n")
	rec := WorktreeRecord{SessionID: "ses_other", RepoRoot: r.repo, WorktreePath: own, JournalPath: r.journalPath()}
	refused := func(what, why string) {
		t.Helper()
		if res, err := MergeWorktree(t.Context(), rec, false, ""); said(err) != why || len(res.Files) > 0 {
			t.Errorf("%s: %+v %v", what, res, err)
		}
		r.wantText("theirs.txt", "")
		if !isDir(own) {
			t.Fatalf("%s: the directory is gone", what)
		}
	}
	const busy = "你的目录里还有另一条对话没做完，也可能在等你批准。等它做完或者停下它，再放回去"
	r.begin(until(".git/go") + "; rm .git/go; echo mine > new.txt")
	r.event(protocol.EventSessionStarted)
	refused("a turn", busy)
	put(t, r.repo, ".git/go", "")
	r.event(protocol.EventSessionCompleted)

	// The device has other names, and each its own journal.
	another := filepath.Join(filepath.Dir(r.d.cfg.NodeDir), "another", "journal.db")
	if err := os.MkdirAll(filepath.Dir(another), 0o700); err != nil {
		t.Fatal(err)
	}
	j, err := OpenJournal(t.Context(), another)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = j.Close() }()
	sub := filepath.Join(r.repo, "docs", "deep")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	gone := exec.Command("true")
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		sid, dir string
		pid      int
		says     string
	}{
		"further down":               {"ses_x", sub, os.Getpid(), busy},
		"around it":                  {"ses_x", filepath.Dir(r.repo), os.Getpid(), busy},
		"by another name":            {"ses_x", r.repo + "/../" + filepath.Base(r.repo), os.Getpid(), busy},
		"itself, in its own":         {"ses_other", own, os.Getpid(), "这条对话还在做，先停下它"},
		"another one in its own":     {"ses_x", own, os.Getpid(), "另一条对话正在这条对话的目录里做，等它做完再来"},
		"next to it":                 {"ses_x", t.TempDir(), os.Getpid(), ""},
		"in a program that has died": {"ses_x", r.repo, gone.Process.Pid, ""},
	} {
		for _, db := range []*Journal{r.d.journal, j} {
			if _, err := db.db.ExecContext(t.Context(), `INSERT INTO turn_places(session_id, dir, pid) VALUES(?, ?, ?)`, c.sid, c.dir, c.pid); err != nil {
				t.Fatal(err)
			}
			if c.dir == own {
				if err := CleanWorktree(t.Context(), rec, true, AnyIgnored); said(err) != c.says {
					t.Errorf("%s: cleaned up: %v", name, err)
				}
			}
			if c.says != "" {
				refused(name, c.says)
			} else if err := rec.quiet(t.Context(), r.repo, true); err != nil {
				t.Errorf("%s: %v", name, err)
			}
			if _, err := db.db.ExecContext(t.Context(), `DELETE FROM turn_places`); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := os.RemoveAll(filepath.Join(r.repo, "docs")); err != nil {
		t.Fatal(err)
	}

	// Once the turn is over the work may come, and is not in what it undoes.
	if _, err := gitRun(t.Context(), r.repo, "-c", "user.name=t", "-c", "user.email=t@t", "stash", "-u"); err != nil {
		t.Fatal(err)
	}
	if res, err := MergeWorktree(t.Context(), rec, false, ""); err != nil || !res.Cleaned {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := gitRun(t.Context(), r.repo, "stash", "pop"); err != nil {
		t.Fatal(err)
	}
	r.wantUndone("new.txt")
	r.wantText("theirs.txt", "x\n")
}

// While something has the checkout to itself no turn begins there.
func TestTurnDoesNotBeginInTheMiddleOfAMerge(t *testing.T) {
	t.Parallel()
	r, _ := newChangesRig(t)
	release := taken(t, r.repo, syscall.LOCK_EX)
	r.begin("echo x > new.txt")
	time.Sleep(time.Second)
	r.wantText("new.txt", "")
	release()
	r.event(protocol.EventSessionCompleted)
	r.wantText("new.txt", "x\n")

	release = taken(t, r.repo, syscall.LOCK_EX)
	r.begin("echo y > newer.txt")
	kind, end := r.event(protocol.EventSessionCompleted, protocol.EventSessionError)
	release()
	if kind != protocol.EventSessionError || !strings.Contains(fmt.Sprint(end["message"]), "正在撤销、合并、清理") {
		t.Fatalf("%s %v", kind, end)
	}
	r.wantText("newer.txt", "")
	r.turn("echo z > last.txt")
}

// A turn that waits for its checkout keeps nobody else waiting, and can be stopped.
func TestTurnThatWaitsHoldsUpNothing(t *testing.T) {
	t.Parallel()
	r, _ := newChangesRig(t)
	elsewhere, _ := repository(t)
	as := func(sid domain.SessionID, dir string) func(*protocol.DispatchCommandParams) {
		return func(p *protocol.DispatchCommandParams) { p.SessionID, p.CWD = sid, dir }
	}
	r.begin(onAndOn+"echo x >> out; sleep .05; done", as("ses_busy", elsewhere)) // cmd_1
	soon(t, "the turn never wrote", written(elsewhere, "out"))
	release := taken(t, r.repo, syscall.LOCK_EX)
	defer release()
	r.begin("echo x > new.txt")                             // cmd_2
	r.begin("echo x > second.txt", as("ses_waits", r.repo)) // cmd_3
	ends := map[any]map[string]any{}
	until := func(what string, there func(protocol.WireMessage) bool) (found protocol.WireMessage) {
		t.Helper()
		return r.wait(what, func(msg protocol.WireMessage) bool {
			var ev protocol.NodeEventParams
			var end map[string]any
			if json.Unmarshal(msg.Params, &ev) == nil && (ev.EventType == protocol.EventSessionError || ev.EventType == protocol.EventSessionCompleted) {
				if err := json.Unmarshal(ev.Payload, &end); err != nil {
					t.Error(err)
				}
				ends[end["command_id"]] = end
			}
			return there(msg)
		})
	}
	answer := func(id string) *protocol.WireError {
		t.Helper()
		began := time.Now()
		msg := until("an answer", func(msg protocol.WireMessage) bool { return msg.Method == "" && msg.ID == id })
		t.Logf("answered after %s", time.Since(began).Round(time.Millisecond))
		if ends["cmd_2"]["error_class"] != nil || ends["cmd_3"]["error_class"] != nil {
			t.Errorf("only once those that wait have given up: %v", ends)
		}
		return msg.Error
	}
	ended := func(command string) map[string]any {
		t.Helper()
		if ends[command] == nil {
			until("an end of "+command, func(protocol.WireMessage) bool { return ends[command] != nil })
		}
		return ends[command]
	}
	if err := answer(r.send(protocol.MethodResolveApproval, protocol.ResolveApprovalParams{SessionID: "ses_busy", ApprovalID: "apr"})); err != nil && err.Code == protocol.CodeNotRunning {
		t.Error(err)
	}
	if err := answer(r.stop("ses_busy")); err != nil {
		t.Fatal(err)
	}
	if err := answer(r.stop("ses")); err != nil {
		t.Fatal(err)
	}
	if end := ended("cmd_2"); end["stopped"] != true || end["unsent"] != true {
		t.Fatalf("%v", end)
	}
	if got := r.d.snapshotActiveSessions(); !slices.Contains(got, "ses_waits") || slices.Contains(got, "ses") {
		t.Errorf("the Hub would hear that %q are at work", got)
	}
	release()
	if end := ended("cmd_1"); end["stopped"] != true {
		t.Fatalf("%v", end)
	}
	if end := ended("cmd_3"); end["error_class"] != nil {
		t.Fatalf("%v", end)
	}
	r.wantText("second.txt", "x\n")
	r.wantText("new.txt", "")
	r.turn("echo y > new.txt")
	r.wantText("new.txt", "y\n")
}

// To look at a big checkout, or to make a copy of it, takes a while.
func TestBeginningATurnHoldsUpNothing(t *testing.T) {
	t.Parallel()
	for name, set := range map[string]func(*protocol.DispatchCommandParams){"there": func(*protocol.DispatchCommandParams) {}, "in a copy": auto} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, git := newChangesRig(t, func(d *Daemon) {
				d.cfg.Adapters[domain.HarnessCC] = &listens{HarnessAdapter: d.cfg.Adapters[domain.HarnessCC]}
			})
			git("config", "filter.slow.clean", "touch '"+r.repo+"/.git/adding'; "+until(r.repo+"/.git/on")+"; cat")
			put(t, r.repo, ".gitattributes", "*.slow filter=slow\n")
			put(t, r.repo, "a.slow", "x\n")
			r.begin("echo x > new.txt", set)
			for limit := time.Now().Add(time.Minute); ; time.Sleep(10 * time.Millisecond) {
				if _, err := os.Stat(filepath.Join(r.repo, ".git", "adding")); err == nil {
					break
				} else if time.Now().After(limit) {
					t.Fatal("the turn never began")
				}
			}
			if msg := r.reply(r.stop("another")); msg.Error == nil || msg.Error.Code != protocol.CodeNotRunning {
				t.Fatalf("%+v", msg)
			}
			said := r.send(protocol.MethodSteerTurn, protocol.SteerTurnParams{CommandID: "words", SessionID: "ses", Prompt: "顺便"})
			time.Sleep(300 * time.Millisecond)
			put(t, r.repo, ".git/on", "")
			if msg := r.reply(said); msg.Error != nil {
				t.Fatalf("not taken in by the turn that was about to begin: %+v", msg.Error)
			}
			if kind, end := r.event(protocol.EventSessionError, protocol.EventSessionCompleted); kind != protocol.EventSessionCompleted {
				t.Fatalf("%s %v", kind, end)
			}
		})
	}
}

// A look at a big checkout takes a while, and concerns nobody but the conversation
// that begins there: words for another one that is at work are taken in meanwhile,
// and a third one begins.
func TestBeginningATurnHoldsUpNoOther(t *testing.T) {
	t.Parallel()
	r, git := newChangesRig(t, func(d *Daemon) {
		d.cfg.Adapters[domain.HarnessCC] = &listens{HarnessAdapter: d.cfg.Adapters[domain.HarnessCC]}
	})
	in := func(sid domain.SessionID, dir string) func(*protocol.DispatchCommandParams) {
		return func(p *protocol.DispatchCommandParams) { p.SessionID, p.CWD = sid, dir }
	}
	elsewhere := t.TempDir()
	r.begin(until("go"), in("ses_running", elsewhere))
	r.event(protocol.EventSessionStarted)
	git("config", "filter.slow.clean", "touch '"+r.repo+"/.git/adding'; "+until(r.repo+"/.git/on")+"; cat")
	put(t, r.repo, ".gitattributes", "*.slow filter=slow\n")
	put(t, r.repo, "a.slow", "x\n")
	r.begin("echo x > new.txt", auto)
	soon(t, "the turn never began", func() bool { _, err := os.Stat(filepath.Join(r.repo, ".git", "adding")); return err == nil })

	if msg := r.reply(r.send(protocol.MethodSteerTurn, protocol.SteerTurnParams{CommandID: "words", SessionID: "ses_running", Prompt: "顺便"})); msg.Error != nil {
		t.Fatalf("not taken in: %+v", msg.Error)
	}
	third := t.TempDir()
	r.begin("echo x > third.txt", in("ses_third", third))
	soon(t, "another conversation has to wait", written(third, "third.txt"))
	put(t, r.repo, ".git/on", "")
	put(t, elsewhere, "go", "")
	soon(t, "the turn that took so long did nothing", written(r.own(), "new.txt"))
}

// listens takes words in from the moment its turn has begun.
type listens struct {
	protocol.HarnessAdapter
	begun atomic.Bool
}

func (l *listens) StartOrResume(ctx context.Context, req protocol.AdapterStartRequest) error {
	defer l.begun.Store(true)
	return l.HarnessAdapter.StartOrResume(ctx, req)
}

func (l *listens) Steer(context.Context, domain.SessionID, string) error {
	if !l.begun.Load() {
		return errNotRunning
	}
	return nil
}

// waits comes back once a turn has found its checkout taken.
func (r *changesRig) waits() {
	r.t.Helper()
	for limit := time.Now().Add(time.Minute); ; time.Sleep(10 * time.Millisecond) {
		r.d.mu.Lock()
		waits := r.d.access["ses"].roots != nil
		r.d.mu.Unlock()
		if waits {
			return
		} else if time.Now().After(limit) {
			r.t.Fatal("the turn does not wait")
		}
	}
}

// startsSlowly lets a test in when an executor is about to be started.
type startsSlowly struct {
	protocol.HarnessAdapter
	begun, on chan struct{}
}

func (s startsSlowly) StartOrResume(ctx context.Context, p protocol.AdapterStartRequest) error {
	s.begun <- struct{}{}
	<-s.on
	return s.HarnessAdapter.StartOrResume(ctx, p)
}

// The wait is over, and the turn is just about to begin when the stop comes.
func TestStopReachesATurnThatHasJustStoppedWaiting(t *testing.T) {
	t.Parallel()
	slow := startsSlowly{begun: make(chan struct{}, 9), on: make(chan struct{})}
	r, git := newChangesRig(t, func(d *Daemon) {
		slow.HarnessAdapter = d.cfg.Adapters[domain.HarnessCC]
		d.cfg.Adapters[domain.HarnessCC] = slow
	})
	stopped := func(unsent any, when func()) {
		t.Helper()
		release := taken(t, r.repo, syscall.LOCK_EX)
		r.begin("echo x > new.txt; sleep 30; echo x > late.txt")
		r.waits()
		release()
		when()
		if msg := r.reply(r.stop("ses")); msg.Error != nil {
			t.Fatal(msg.Error)
		}
		if unsent == nil {
			slow.on <- struct{}{}
		}
		if _, end := r.event(protocol.EventSessionError, protocol.EventSessionCompleted); end["stopped"] != true || end["unsent"] != unsent {
			t.Fatalf("%v", end)
		}
		r.wantText("late.txt", "")
	}
	stopped(nil, func() { <-slow.begun })

	git("config", "filter.slow.clean", "touch .git/adding; sleep 3")
	put(t, r.repo, ".gitattributes", "*.slow filter=slow\n")
	put(t, r.repo, "a.slow", "x\n")
	sh(t, r.repo, "rm -f new.txt .git/adding")
	stopped(true, func() {
		for limit := time.Now().Add(time.Minute); fileSize(filepath.Join(r.repo, ".git", "adding")) == 0; time.Sleep(10 * time.Millisecond) {
			if _, err := os.Stat(filepath.Join(r.repo, ".git", "adding")); err == nil {
				return
			} else if time.Now().After(limit) {
				t.Fatal("the turn never began")
			}
		}
	})
	r.wantText("new.txt", "")
	if c, err := r.d.journal.changes(t.Context(), "ses"); err != nil || c.running != "" {
		t.Fatalf("what comes next is taken for its work: %+v %v", c, err)
	}
}

// The stop comes while it tries once more.
func TestStopReachesATurnThatTriesAgain(t *testing.T) {
	happens := meddle(t, "rev-parse --absolute-git-dir")
	r, _ := newChangesRig(t)
	release := taken(t, r.repo, syscall.LOCK_EX)
	defer release()
	r.begin("echo x > new.txt")
	r.waits()
	trying := filepath.Join(t.TempDir(), "trying")
	happens("echo x > '" + trying + "'; sleep 1")
	for limit := time.Now().Add(time.Minute); fileSize(trying) == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(limit) {
			t.Fatal("it does not try again")
		}
	}
	if msg := r.reply(r.stop("ses")); msg.Error != nil {
		t.Fatal(msg.Error)
	}
	if _, end := r.event(protocol.EventSessionError, protocol.EventSessionCompleted); end["stopped"] != true || end["unsent"] != true {
		t.Fatalf("%v", end)
	}
}

// meddle has something happen as soon as Git is told to do a certain thing.
func meddle(t *testing.T, when string) (happens func(script string)) {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	fake := fmt.Sprintf(`#!/bin/sh
case " $* " in *' %[3]s '*) [ -e %[1]s/do ] && { mv %[1]s/do %[1]s/done; /bin/sh %[1]s/done; } ;; esac
exec %[2]s "$@"
`, bin, git, when)
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(fake), 0o755); err != nil { // #nosec G306 -- a program
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	return func(script string) { put(t, bin, "do", script) }
}

// The directory is not what it was when it was looked at. It stays, with all that is in it.
func TestDirectoryThatChangesAtTheLastMomentStays(t *testing.T) {
	const late = "目录里刚刚又有了新的改动"
	for name, does := range map[string]string{
		"a new file":                "echo late > late.txt",
		"one more that Git ignores": "echo late > out/late",
		"more in one of those":      "echo late >> out/report",
		"an edit":                   "echo late > main.txt",
		"an empty directory":        "mkdir late",
		"something is staged":       "echo late > late.txt; git add late.txt; rm late.txt",
		"a commit":                  "git commit -q --allow-empty -m late",
	} {
		for _, merge := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, merge %v", name, merge), func(t *testing.T) {
				when := "rev-list --count HEAD --not --branches --tags --remotes" // once the list of files is made
				if merge {
					when = "update-ref " + keptRef + "own" // all of it is in by then
				}
				happens := meddle(t, when)
				o := newOwnDir(t, "")
				o.own("mkdir out; echo report > out/report; echo new > new.txt; git add new.txt; git commit -qm new")
				happens(identity + "cd '" + o.WorktreePath + "'; " + does)
				var problem string
				if merge {
					res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, AnyIgnored)
					if problem = res.Problem; err != nil || len(res.Files) != 1 || res.Cleaned {
						t.Fatalf("%+v %v", res, err)
					}
				} else {
					problem = said(CleanWorktree(t.Context(), o.WorktreeRecord, true, AnyIgnored))
				}
				if problem != late {
					t.Fatalf("says %q", problem)
				}
				if left, _ := filepath.Glob(o.WorktreePath + "-gone-*"); len(left) > 0 {
					t.Fatalf("leaves %q", left)
				}
				want := newOwnDir(t, "")
				want.own("mkdir out; echo report > out/report; echo new > new.txt; git add new.txt; git commit -qm new; " + does)
				wantOnly(t, nil, look(t, want.WorktreePath), look(t, o.WorktreePath), nil)
				if _, err := gitRun(t.Context(), o.WorktreePath, "status"); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

// A program writes there all the while. All it could write is somewhere.
func TestMergeLosesNothingThatIsBeingWritten(t *testing.T) {
	t.Parallel()
	for range 6 {
		o := newOwnDir(t, "echo late/ >> .gitignore")
		o.own("mkdir late; echo new > new.txt; git add new.txt; git commit -qm new")
		stop, wrote := make(chan struct{}), make(chan []string)
		go func() {
			var names []string
			for i := 0; ; i++ {
				select {
				case <-stop:
					wrote <- names
					return
				default:
				}
				name := fmt.Sprintf("late-%d", i)
				if i%2 == 0 {
					name = "late/" + name
				}
				if os.WriteFile(filepath.Join(o.WorktreePath, name), []byte(name), 0o600) == nil {
					names = append(names, name)
				}
				time.Sleep(time.Millisecond)
			}
		}()
		res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, AnyIgnored)
		close(stop)
		names := <-wrote
		if err != nil || len(names) == 0 {
			t.Fatalf("%+v %v, %d written", res, err, len(names))
		}
		for _, name := range names {
			if fileSize(filepath.Join(o.WorktreePath, name))+fileSize(filepath.Join(o.RepoRoot, name)) == 0 {
				t.Errorf("%s of %d is gone: %+v", name, len(names), res)
			}
		}
	}
}

// He saves something while the directory is looked through for the last time,
// which is not in time for that look, and must not go with the rest.
func TestNothingIsSavedIntoWhatIsGoing(t *testing.T) {
	t.Parallel()
	for i := range 12 {
		o := newOwnDir(t, "")
		o.own("mkdir out; cd out; mkdir $(seq 1000)") // there is something to look through
		own := gitDir{root: o.WorktreePath}
		itsGit, err := own.run(t.Context(), "rev-parse", "--absolute-git-dir")
		if err != nil {
			t.Fatal(err)
		}
		began := time.Now()
		seen := own.asSeen(itsGit)
		took, saved := time.Since(began), make(chan bool)
		go func() {
			time.Sleep(took * time.Duration(i) / 10)
			saved <- os.WriteFile(filepath.Join(own.root, "late"), []byte("late"), 0o600) == nil
		}()
		err = discard(t.Context(), o.WorktreeRecord, itsGit, seen)
		if <-saved && fileSize(filepath.Join(whereIs(own.root), "late")) == 0 {
			t.Errorf("%d: what he saved is gone: %v", i, err)
		}
	}
}

// whereIs finds a directory that may have been left with its other name.
func whereIs(dir string) string {
	if gone, _ := filepath.Glob(dir + "-gone-*"); len(gone) > 0 {
		return gone[0]
	}
	return dir
}

// A program that is in the directory saves there once it has been looked through
// for the last time, and before it goes.
func TestWhatIsSavedAtTheLastMomentIsLeft(t *testing.T) {
	t.Parallel()
	for says, c := range map[string]struct{ name, text string }{
		"another file":       {"late.txt", "late"},
		"one that was there": {"main.txt", "late"},
		"as long as it was":  {"main.txt", "late\n"},
	} {
		t.Run(says, func(t *testing.T) {
			t.Parallel()
			for range 20 {
				o := newOwnDir(t, "")
				own := gitDir{root: o.WorktreePath}
				itsGit, err := own.run(t.Context(), "rev-parse", "--absolute-git-dir")
				if err != nil {
					t.Fatal(err)
				}
				sh(t, itsGit, "mkdir x; cd x; mkdir $(seq 1000)") // this is looked through after the directory
				program, err := os.OpenRoot(own.root)
				if err != nil {
					t.Fatal(err)
				}
				own.asSeen(itsGit)
				began := time.Now()
				seen := own.asSeen(itsGit)
				took, saved := time.Since(began), make(chan bool)
				over, end := context.WithCancel(t.Context())
				go func() {
					for isDir(own.root) && over.Err() == nil {
						time.Sleep(100 * time.Microsecond)
					}
					time.Sleep(took / 2)
					saved <- program.WriteFile(c.name, []byte(c.text), 0o600) == nil
				}()
				err = discard(t.Context(), o.WorktreeRecord, itsGit, seen)
				end()
				there := <-saved
				_ = program.Close()
				if !there || isDir(own.root) {
					continue // too late, or too early, and he is told of either
				}
				at := whereIs(own.root)
				if got, e := os.ReadFile(filepath.Join(at, c.name)); string(got) != c.text || err == nil || !strings.Contains(err.Error(), at) { // #nosec G304 -- of the test
					t.Fatalf("what he saved is gone, or nobody says where it is: %v, %v", err, e)
				}
				return
			}
			t.Fatal("it was never at that moment")
		})
	}
}

// What has changed keeps the directory where it was. If there is something else by
// then, he is told where to look.
func TestADirectoryThatCannotComeBackIsNamed(t *testing.T) {
	t.Parallel()
	for range 20 {
		o := newOwnDir(t, "")
		itsGit, err := (gitDir{root: o.WorktreePath}).run(t.Context(), "rev-parse", "--absolute-git-dir")
		if err != nil {
			t.Fatal(err)
		}
		sh(t, itsGit, "mkdir x; cd x; mkdir $(seq 1000)")
		over, end := context.WithCancel(t.Context())
		saved := make(chan bool)
		go func() {
			for isDir(o.WorktreePath) && over.Err() == nil {
				time.Sleep(100 * time.Microsecond)
			}
			saved <- os.Mkdir(o.WorktreePath, 0o700) == nil && os.WriteFile(filepath.Join(o.WorktreePath, "late"), []byte("late"), 0o600) == nil
		}()
		err = discard(t.Context(), o.WorktreeRecord, itsGit, "what it was before")
		end()
		at := whereIs(o.WorktreePath)
		if there := <-saved; !there || at == o.WorktreePath {
			continue // it was back already
		}
		if err == nil || !strings.Contains(err.Error(), "它现在在 "+at) || fileSize(filepath.Join(at, "main.txt")) == 0 || fileSize(filepath.Join(o.WorktreePath, "late")) == 0 {
			t.Fatalf("something is gone, or nobody says where it is: %v", err)
		}
		return
	}
	t.Fatal("it always came back")
}

// By force everything goes, but only what he was shown.
func TestCleanByForceListsWhatGoes(t *testing.T) {
	t.Parallel()
	o := newOwnDir(t, withSub)
	o.own("git -c protocol.file.allow=always submodule --quiet update --init; cd lib; git switch -qc mine; echo more > lib; git commit -qam more; cd ..; git add lib; git commit -qm one; echo b > b.txt; git add b.txt; git commit -qm two")
	o.own("echo edited > main.txt; echo n > 新的.txt; echo K=1 > .env")
	see := func() WorktreeDiff {
		t.Helper()
		diff := WorktreeDiff{WorktreePath: o.WorktreePath, RepoRoot: o.RepoRoot}
		if err := diff.AddLosses(t.Context()); err != nil {
			t.Fatal(err)
		}
		return diff
	}
	diff := see()
	if want := []string{"还没放回的改动：b.txt、lib、main.txt、新的.txt", "2 个提交还没有合并", "子模块 lib 里 1 个别处都没有的提交"}; !slices.Equal(diff.Losses, want) {
		t.Fatalf("lists %q, want %q", diff.Losses, want)
	}
	refused := func(agreed string, names ...string) {
		t.Helper()
		err := CleanWorktree(t.Context(), o.WorktreeRecord, true, agreed)
		for _, name := range names {
			if err == nil || !strings.Contains(err.Error(), name) || !strings.Contains(err.Error(), "重新看过") || !isDir(o.WorktreePath) {
				t.Fatalf("%s is not named in %v", name, err)
			}
		}
	}
	refused("", append(diff.Losses, ".env")...)
	refused(diff.IgnoredKey, diff.Losses...)
	for _, does := range []string{"echo edited again > main.txt", "echo K=22 > .env", "git add main.txt; git commit -qm three", "git commit -q --amend -m another", "cd lib; echo x > x; git add x; git commit -qm x"} {
		key := see().LossesKey
		o.own(does)
		refused(key, "提交")
	}
	if err := CleanWorktree(t.Context(), o.WorktreeRecord, true, see().LossesKey); err != nil || isDir(o.WorktreePath) {
		t.Fatal(err)
	}
	if left, _ := gitRun(t.Context(), o.RepoRoot, "worktree", "list", "--porcelain"); strings.Count(left, "worktree ") != 1 {
		t.Fatalf("Git still has %s", left)
	}
}

func TestCleanLeavesWhatIsLocked(t *testing.T) {
	t.Parallel()
	o := newOwnDir(t, "")
	o.repo("git worktree lock '" + o.WorktreePath + "'")
	if err := CleanWorktree(t.Context(), o.WorktreeRecord, true, AnyIgnored); !strings.Contains(said(err), "git worktree lock") || !isDir(o.WorktreePath) {
		t.Fatal(err)
	}
}

// Some of it cannot be deleted. It says where that is.
func TestCleanSaysWhatIsLeft(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "darwin" {
		t.Skip("needs a file nobody may delete")
	}
	o := newOwnDir(t, "")
	o.own("chflags uchg main.txt")
	t.Cleanup(func() {
		_ = filepath.WalkDir(filepath.Dir(o.WorktreePath), func(name string, _ fs.DirEntry, _ error) error {
			return exec.Command("chflags", "-h", "nouchg", name).Run() // #nosec G204 -- a file of this test
		})
	})
	err := CleanWorktree(t.Context(), o.WorktreeRecord, true, AnyIgnored)
	left, _ := filepath.Glob(o.WorktreePath + "-gone-*")
	if err == nil || len(left) != 1 || !strings.Contains(err.Error(), left[0]) {
		t.Fatalf("%v, leaves %q", err, left)
	}
}
