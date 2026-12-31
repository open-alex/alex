package node

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/coder/websocket"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// What one look at the changes may cost and carry.
const (
	maxChangedFiles = 300
	maxDiffBytes    = 400 << 10
	changesTime     = 20 * time.Second
	settleTime      = 10 * time.Second
	enterTime       = 10 * time.Second
	enterPause      = 200 * time.Millisecond
	changesRef      = "refs/alex/changes/"
)

// A row holds the two snapshots around the last turn that changed something in
// the checkout itself. running is the one from before a turn that has not ended.
const changesSchema = `
CREATE TABLE IF NOT EXISTS turn_changes (
	session_id TEXT PRIMARY KEY,
	root TEXT NOT NULL,
	before_commit TEXT NOT NULL DEFAULT '',
	after_commit TEXT NOT NULL DEFAULT '',
	running TEXT NOT NULL DEFAULT ''
);`

type turnChanges struct{ root, before, after, running string }

func (j *Journal) changes(ctx context.Context, sid domain.SessionID) (c turnChanges, err error) {
	err = j.db.QueryRowContext(ctx, `SELECT root, before_commit, after_commit, running FROM turn_changes WHERE session_id=?`, string(sid)).
		Scan(&c.root, &c.before, &c.after, &c.running)
	return c, err
}

func (j *Journal) worktree(ctx context.Context, sid domain.SessionID) (rec WorktreeRecord, err error) {
	err = j.db.QueryRowContext(ctx, `SELECT worktree_path, repo_root, session_id FROM active_worktrees WHERE session_id=? ORDER BY created_at DESC LIMIT 1`, string(sid)).
		Scan(&rec.WorktreePath, &rec.RepoRoot, &rec.SessionID)
	return rec, err
}

// enter finds the first of some directories that is there, and keeps it from
// being undone, merged or cleaned up while a turn takes down what it begins
// with. It fails if somebody is at that already.
func enter(ctx context.Context, dirs ...string) (string, func(), error) {
	for _, dir := range dirs {
		if !isOwnDir(dir) {
			continue
		}
		release, err := gitDir{root: dir}.hold(ctx, syscall.LOCK_SH)
		switch {
		case err == nil && isOwnDir(dir):
			return dir, release, nil
		case err == nil: // it went just now
			release()
		case say.Ours(err):
			return "", nil, err
		default: // nobody else can lock it either
			return dir, func() {}, nil
		}
	}
	return "", func() {}, nil
}

// changesBegin remembers what the checkout looked like before a turn.
func (d *Daemon) changesBegin(ctx context.Context, sid domain.SessionID, root string) error {
	return d.beginWithPreview(ctx, sid, root, "")
}

func (d *Daemon) beginWithPreview(ctx context.Context, sid domain.SessionID, root, preview string, theirs ...Change) error {
	began := time.Now()
	if err := d.arrive(ctx, sid, root); err != nil {
		return err
	}
	g, n := asTheyAre(ctx, root)
	n.PreviewRepo = preview
	n.Why, n.Theirs = cmp.Or(n.Why, g.unfinished(ctx)), theirs
	g.index = d.turnIndex(sid)
	if err := os.MkdirAll(filepath.Dir(g.index), 0o700); err != nil {
		return err
	}
	_, _ = os.Remove(g.index), os.Remove(g.index+".lock")
	n.At = g.head(ctx)
	if n.Exact != "" {
		g.recall(ctx)
	}
	onto, err := g.staged(ctx, n.At)
	if err != nil {
		onto, n.Why = n.At, cmp.Or(n.Why, whyUnmerged)
	}
	if _, n.Of, err = g.snapshot(ctx, string(sid), 0, onto); err != nil {
		return err
	}
	if n.Why == "" {
		if changed, err := n.look(ctx, g); err != nil {
			Log.Printf("%q cannot offer to undo this turn of %s: %v", d.cfg.NodeName, sid, err)
			n.Why = whyUnknown
		} else {
			g.remember(ctx, began, changed)
		}
	}
	return d.journal.began(ctx, sid, root, n)
}

func (d *Daemon) turnIndex(sid domain.SessionID) string {
	return filepath.Join(d.cfg.NodeDir, "turn-index", sanitizeRefSegment(string(sid)))
}

// changesEnd keeps what a turn left behind, so that later work in the same
// checkout is not taken for its own. A turn that changed nothing leaves the
// changes of the one before it in view. When it is only made up for later,
// nobody knows who did the rest since.
func (d *Daemon) changesEnd(ctx context.Context, sid domain.SessionID, late bool) error {
	c, err := d.journal.changes(ctx, sid)
	if err != nil || c.running == "" {
		if errors.Is(err, sql.ErrNoRows) {
			err = nil
		}
		return err
	}
	n, err := d.journal.note(ctx, sid, c.running)
	if err != nil {
		return err
	}
	g := n.dir(c.root)
	g.index = d.turnIndex(sid)
	if _, err := os.Stat(g.index); err != nil {
		if _, err := g.run(ctx, "read-tree", c.running); err != nil {
			return err
		}
	}
	tree, err := g.now(ctx)
	if err != nil {
		return err
	}
	if n.Met, err = d.meets(ctx, sid, n.Theirs); err != nil {
		// The next look retries this turn. It still needs the executor's
		// list of files it combined with the owner's changes.
		return err
	}
	_ = os.RemoveAll(d.theirs(sid))
	was, err := g.run(ctx, "rev-parse", c.running+"^{tree}")
	if err != nil {
		return err
	}
	ended := c
	if ended.running = ""; was != tree {
		staged, err := g.staged(ctx, g.head(ctx))
		if err != nil {
			n.Why = cmp.Or(n.Why, whyUnmerged)
		}
		ended.before = c.running
		if ended.after, err = g.commit(ctx, tree, "alex changes session="+string(sid), c.running, staged); err != nil {
			return err
		}
		// Without a ref Git would throw the snapshot away some day.
		if _, err = g.run(ctx, "update-ref", changesRef+sanitizeRefSegment(string(sid)), ended.after); err != nil {
			return err
		}
		if late {
			n.Why = cmp.Or(n.Why, whyLate)
		}
		if n.Why = cmp.Or(n.Why, g.unfinished(ctx)); n.Why == "" {
			if err := n.leave(ctx, g, ended); err != nil {
				Log.Printf("%q cannot offer to undo this turn of %s: %v", d.cfg.NodeName, sid, err)
				n.Why = whyUnknown
			}
		}
		again, err := d.journal.note(ctx, sid, c.running) // one may have begun while this one was looked through
		if err != nil {
			return err
		} else if again.Why == whyShared {
			n.Why = cmp.Or(n.Why, whyShared)
		}
		n.Of = ended.after
		if err := d.widen(ctx, sid, n.dir(c.root), c, ended, n.Why == whyShared); err != nil {
			Log.Printf("%q can only show the last turn of %s: %v", d.cfg.NodeName, sid, err)
		}
	}
	if err := d.journal.ended(ctx, sid, c, ended, n); err != nil {
		return err
	}
	return os.Remove(g.index)
}

// lastTurn finds what is noted of a conversation's work on this device, and the
// directory of its own if it still has one.
func (d *Daemon) lastTurn(ctx context.Context, sid domain.SessionID) (turnChanges, WorktreeRecord, bool, error) {
	return d.lookupTurn(ctx, sid, nil, "")
}

// A preview is read-only. Undoing or putting changes back always goes
// through lastTurn, which requires the ordinary workspace grant.
func (d *Daemon) lookupTurn(ctx context.Context, sid domain.SessionID, preview *WorktreeDiff, copyPath string) (c turnChanges, own WorktreeRecord, running bool, err error) {
	var rec WorktreeRecord
	if preview != nil && copyPath != "" {
		// The previous turn's background diff and the page can ask about the
		// same copy under different session ids. Look up the recorded copy in
		// one read; moving it between sessions would make the other read miss it.
		err = d.journal.db.QueryRowContext(ctx, `SELECT worktree_path, repo_root, session_id
			FROM active_worktrees WHERE worktree_path=?`, copyPath).Scan(&rec.WorktreePath, &rec.RepoRoot, &rec.SessionID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return c, own, false, err
		}
	}
	// An obsolete path from the Hub must not hide the session's current copy.
	if rec.WorktreePath == "" || !isOwnDir(rec.WorktreePath) {
		rec, err = d.journal.worktree(ctx, sid)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return c, own, false, err
		}
		if err != nil || !isOwnDir(rec.WorktreePath) {
			rec = WorktreeRecord{}
		}
	}
	own = rec
	d.mu.Lock()
	_, running = d.activeCommands[sid]
	_, busy := d.activeCommands[domain.SessionID(own.SessionID)]
	d.mu.Unlock()
	owner := sid
	if own.WorktreePath != "" && own.SessionID != string(sid) {
		if busy {
			return c, own, true, inUseError{say.Errorf("这条对话还在做，先停下它")}
		}
		// Only the device's record of this copy can authorize its preview.
		owner = domain.SessionID(own.SessionID)
	}
	c, err = d.journal.changes(ctx, owner)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return c, own, running, err
	}
	if own.WorktreePath == "" && !isOwnDir(c.root) && protocol.IsWithinScopeRoots(c.root, []string{d.cfg.NodeDir}) {
		c = turnChanges{} // merged or cleaned away since
	}
	where := cmp.Or(own.RepoRoot, c.root)
	if where == "" {
		return c, own, running, nil
	}
	// The copy is the device's own. What of its disk may be looked at from outside
	// does not keep the owner from the work that was done for him there.
	if own.WorktreePath == "" || d.grant != nil {
		if err := d.mayShow(where); err != nil {
			if preview == nil {
				return c, own, running, err
			}
			if own.WorktreePath == "" && c.before == "" && c.running == "" {
				// Undo can leave earlier turns in the whole conversation.
				w, e := d.journal.whole(ctx, sid)
				if e != nil {
					return c, own, running, e
				}
				if w.root != c.root || w.before == "" {
					return turnChanges{}, own, running, nil
				}
			}
			if !d.canPreview(ctx, owner, c, where, own.WorktreePath) {
				return c, own, running, err
			}
			preview.ReadOnly = true
			preview.UndoNote = say.T("这个仓库只允许查看改动，不能从这里撤销")
		}
	}
	if owner != sid {
		// The caller may see the copy, never its holder's turn or undo plan.
		return turnChanges{}, own, running, nil
	}
	if preview != nil && preview.ReadOnly {
		// Read a leftover running snapshot live, without finalizing it on disk.
		return c, own, running, nil
	}
	if !running && c.running != "" { // the device lost power, or the turn left too much to look through
		if err := d.changesEnd(ctx, sid, true); err != nil {
			return c, own, running, err
		}
		c, err = d.journal.changes(ctx, sid)
		return c, own, running, err
	}
	return c, own, running, nil
}

// turnChanges is what the owner sees of a conversation's work on this device: of
// all its turns or of the last one, see protocol.TurnUndoRequest.
func (d *Daemon) turnChanges(ctx context.Context, sid domain.SessionID, of string) (WorktreeDiff, error) {
	return d.readTurnChanges(ctx, sid, of, "")
}

func (d *Daemon) readTurnChanges(ctx context.Context, sid domain.SessionID, of, copyPath string) (out WorktreeDiff, err error) {
	c, own, running, err := d.lookupTurn(ctx, sid, &out, copyPath)
	if err != nil {
		return out, err
	}
	if !running && c.before != "" && !out.ReadOnly {
		n, err := d.journal.note(ctx, sid, c.after)
		if err != nil {
			return out, err
		}
		defer func() {
			if why := n.refusal(); why != nil {
				out.UndoNote = why.Error()
			} else {
				out.CanUndo = true
			}
		}()
	}
	if own.WorktreePath != "" && of != protocol.LastTurn {
		diff, err := DiffWorktree(ctx, own)
		if err == nil {
			err = diff.AddLosses(ctx)
		}
		if out.ReadOnly {
			diff.ReadOnly = true
			diff.UndoNote = say.T("页面上放不回你的目录，要交付就到这条对话里说一声")
		}
		return diff, err
	}
	if out.SessionID, out.Whole = string(sid), of == protocol.AllTurns; c.root == "" {
		return out, nil
	}
	out.WorktreePath, out.RepoRoot, out.Branch = c.root, c.root, currentBranch(ctx, c.root)
	if of == protocol.AllTurns {
		if done, err := d.showWhole(ctx, sid, c, &out); done || err != nil {
			return out, err
		}
	}
	if c.running != "" {
		n, err := d.journal.note(ctx, sid, c.running)
		if err != nil {
			return out, err
		}
		live, done, err := n.dir(c.root).live(ctx, d.turnIndex(sid), c.running)
		if err != nil {
			return out, err
		}
		defer done()
		tree, err := live.now(ctx)
		if err != nil {
			return out, err
		}
		if out.Files, out.Diff, out.Clipped, err = live.between(ctx, c.running, tree); err != nil || len(out.Files) > 0 {
			return out, err
		}
	}
	if c.before != "" {
		out.Files, out.Diff, out.Clipped, err = gitDir{root: c.root}.between(ctx, c.before, c.after)
	}
	return out, err
}

// A full-access turn can work elsewhere while another repository is
// managed. A readback requires its own local record, the current grant and
// an explicitly browsable directory. A Hub-supplied path is never enough.
func (d *Daemon) canPreview(ctx context.Context, sid domain.SessionID, c turnChanges, root, copyPath string) bool {
	if d.grant == nil || !d.grant.FullAccess || root == "" {
		return false
	}
	if copyPath != "" {
		// The copy is compared live. Even a turn that left no snapshot pair
		// has a local start note tied to this checkout.
		if c.root != copyPath || !d.journal.previewedCopy(ctx, sid, root) {
			return false
		}
	}
	if key := cmp.Or(c.running, c.after); key != "" || copyPath == "" {
		n, err := d.journal.note(ctx, sid, key)
		if err != nil || n.PreviewRepo != root {
			return false
		}
	}
	path, err := filepath.EvalSymlinks(root)
	if err != nil || path != root {
		return false
	}
	roots, err := projectRoots(d.cfg.NodeDir)
	return err == nil && withinProjectRoot(roots, path) != ""
}

// mayShow keeps a look at changes within the directories this device was opened for.
func (d *Daemon) mayShow(root string) error {
	path, err := filepath.EvalSymlinks(root)
	if err != nil {
		return directoryError(err)
	}
	if d.grant != nil && withinProjectRoot([]string{d.grant.Work, d.grant.Scratch}, path) == "" && !d.inOpenRoots(path) {
		return errNotOpened
	}
	return d.opened(path)
}

// opened tells whether a directory is one of those the owner can browse here, if he has
// named any.
func (d *Daemon) opened(path string) error {
	if _, err := os.Stat(filepath.Join(d.cfg.NodeDir, "project-roots.json")); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	roots, err := projectRoots(d.cfg.NodeDir)
	if err != nil {
		return err
	}
	if withinProjectRoot(roots, path) == "" {
		return errNotOpened
	}
	return nil
}

func (d *Daemon) serveChanges(ctx context.Context, c *websocket.Conn, msg protocol.WireMessage) {
	var q protocol.TurnUndoRequest
	var result any
	err := json.Unmarshal(msg.Params, &q)
	// Nobody is shown the changes while they are being taken back or put back.
	lock, _ := d.moving.LoadOrStore(q.SessionID, &sync.RWMutex{})
	if moving := lock.(*sync.RWMutex); q.Turn != "" || msg.Method == protocol.MethodPutBack || msg.Method == protocol.MethodDropCopy {
		moving.Lock()
		defer moving.Unlock()
	} else {
		moving.RLock()
		defer moving.RUnlock()
	}
	ctx, cancel := context.WithTimeout(ctx, changesTime)
	defer cancel()
	switch {
	case err != nil || q.SessionID == "":
		err = errors.New("invalid params")
	case q.Copy != "" && q.Of != protocol.LastTurn && (msg.Method == protocol.MethodPutBack || msg.Method == protocol.MethodDropCopy):
		err = d.finds(ctx, q.SessionID, q.Copy)
	}
	switch {
	case err != nil:
	case msg.Method == protocol.MethodTurnUndo:
		result, err = d.undoTurn(ctx, q)
	case msg.Method == protocol.MethodPutBack:
		result, err = d.putBack(ctx, q)
	case msg.Method == protocol.MethodDropCopy:
		result, err = d.dropCopy(ctx, q)
	case q.Copy != "" && q.Of != protocol.LastTurn:
		result, err = d.readTurnChanges(ctx, q.SessionID, q.Of, q.Copy)
	default:
		result, err = d.turnChanges(ctx, q.SessionID, q.Of)
	}
	reply := protocol.WireMessage{ID: msg.ID}
	if err != nil {
		if ctx.Err() != nil && q.Turn == "" && !say.Ours(err) { // an undo goes on for longer, and says itself how it went
			err = say.Errorf("改动太多，设备没来得及算完")
		}
		code := -32003
		if errors.As(err, new(inUseError)) {
			code = protocol.CodeInUse
		}
		reply.Error = wireError(code, err)
	} else {
		reply.Result, _ = json.Marshal(result)
	}
	_ = d.writeWire(ctx, c, reply)
}

// gitDir runs Git on one checkout. A repository can name another directory as
// its own, or programs to show its files with; neither is followed here.
type gitDir struct {
	root, index string
	flags, env  []string
	places      map[string]string // see placed
}

func (g gitDir) command(ctx context.Context, args ...string) *exec.Cmd {
	full := SafeGitArgs(slices.Concat([]string{"-c", "core.quotepath=off", "-C", g.root, "--work-tree=" + g.root}, g.flags, args)...)
	cmd := gitCommand(ctx, full...)
	cmd.Cancel, cmd.WaitDelay = func() error { return cmd.Process.Signal(syscall.SIGTERM) }, 2*time.Second // it takes its locks along
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Alex", "GIT_AUTHOR_EMAIL=alex@local", "GIT_COMMITTER_NAME=Alex", "GIT_COMMITTER_EMAIL=alex@local")
	if g.index != "" {
		cmd.Env = append(cmd.Env, "GIT_INDEX_FILE="+g.index)
	}
	cmd.Env = append(cmd.Env, g.env...)
	return cmd
}

func (g gitDir) run(ctx context.Context, args ...string) (string, error) {
	out, _, err := g.read(ctx, 1<<20, args...)
	return strings.TrimSpace(string(out)), err
}

// list asks for all of something that ends with a zero each, and takes no part for the whole.
func (g gitDir) list(ctx context.Context, args ...string) ([]string, error) {
	out, clipped, err := g.read(ctx, 256<<20, args...)
	if err == nil && clipped {
		err = say.Errorf("这个目录里的文件太多")
	}
	if err != nil || len(out) == 0 {
		return nil, err
	}
	return strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00"), nil
}

func (g gitDir) head(ctx context.Context) string {
	commit, _ := g.run(ctx, "rev-parse", "--verify", "-q", "HEAD")
	return commit
}

func (g gitDir) commit(ctx context.Context, tree, message string, onto ...string) (string, error) {
	args := []string{"commit-tree", tree, "-m", message}
	for _, parent := range onto {
		if parent != "" {
			args = append(args, "-p", parent)
		}
	}
	return g.run(ctx, args...)
}

// read stops Git once it has said more than limit.
func (g gitDir) read(ctx context.Context, limit int64, args ...string) (out []byte, clipped bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := g.command(ctx, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	if err := cmd.Start(); err != nil {
		return nil, false, err
	}
	out, err = io.ReadAll(io.LimitReader(pipe, limit+1))
	if int64(len(out)) > limit {
		cancel()
		_ = cmd.Wait()
		return out[:limit], true, nil
	}
	if e := cmd.Wait(); e != nil {
		return nil, false, failed(args[0], e, stderr.Bytes())
	}
	return out, false, err
}

var lockName = regexp.MustCompile(`['‘]([^'’\n]+\.lock)['’]`)

var lockLeft = say.Later("Git 的锁文件 %s 还在：别的 Git 命令正在用，或者是上次中断时留下的。等它做完再来；确认没有 Git 在运行，就删掉这个文件再来")

// failed tells what a call of Git ended with. One that found a lock does not go on by
// itself if the program that held it was killed, so the owner hears what to do.
func failed(call string, err error, said []byte) error {
	text := strings.TrimSpace(string(said))
	if m := lockName.FindStringSubmatch(text); m != nil {
		if _, e := os.Lstat(m[1]); e == nil {
			return &locked{say.Errorf(lockLeft, m[1]), err}
		}
	}
	return fmt.Errorf("git %s: %w: %s", call, err, text)
}

type locked struct {
	error
	cause error
}

func (l *locked) Unwrap() []error { return []error{l.error, l.cause} }

// now writes the files as they are into the index and returns their tree. Some
// may be left out. Of a sparse checkout it is what is to be there: git add passes over
// the rest, and fails for a new file once it has done all else.
func (g gitDir) now(ctx context.Context, but ...string) (string, error) {
	args := []string{"add", "-A", "--", "."}
	for _, name := range but {
		args = append(args, ":(exclude,literal)"+strings.TrimSuffix(name, "/"))
	}
	_, err := g.run(ctx, args...)
	if exit := (*exec.ExitError)(nil); errors.As(err, &exit) && exit.ExitCode() == 1 && g.partly(ctx) {
		err = nil
	}
	if err != nil {
		if empty := g.unborn(ctx); len(but) == 0 && len(empty) > 0 {
			return g.now(ctx, empty...)
		}
		return "", err
	}
	return g.run(ctx, "write-tree", "--missing-ok") // a partial clone does not have them all
}

// entries reads what ls-files or ls-tree say of files.
func (g gitDir) entries(ctx context.Context, args ...string) (map[string]entry, error) {
	lines, err := g.list(ctx, args...)
	files := make(map[string]entry, len(lines))
	for _, line := range lines {
		about, name, _ := strings.Cut(line, "\t")
		if f := strings.Fields(about); f[1] == "blob" || f[1] == "commit" { // with its kind
			files[name] = entry{f[0], f[2]}
		} else {
			files[name] = entry{f[0], f[1]}
		}
	}
	return files, err
}

// unborn finds repositories further down with no commit yet. Git has no way to
// tell of them, and takes nothing else either.
func (g gitDir) unborn(ctx context.Context) []string {
	names, _ := g.list(ctx, "ls-files", "-o", "--exclude-standard", "-z")
	return slices.DeleteFunc(names, func(name string) bool {
		return !strings.HasSuffix(name, "/") || gitDir{root: filepath.Join(g.root, name)}.head(ctx) != ""
	})
}

// live looks at a checkout without leaving anything in its repository. An
// index knows which files are unchanged, which spares reading them all.
func (g gitDir) live(ctx context.Context, index, commit string) (_ gitDir, done func(), err error) {
	objects, err := g.run(ctx, "rev-parse", "--path-format=absolute", "--git-path", "objects")
	if err != nil {
		return g, nil, err
	}
	tmp, err := os.MkdirTemp("", "alex-changes-*")
	if err != nil {
		return g, nil, err
	}
	done = func() { _ = os.RemoveAll(tmp) }
	g.index = filepath.Join(tmp, "index")
	g.env = append(slices.Clip(g.env), "GIT_OBJECT_DIRECTORY="+filepath.Join(tmp, "objects"), "GIT_ALTERNATE_OBJECT_DIRECTORIES="+objects)
	if err = os.Mkdir(filepath.Join(tmp, "objects"), 0o700); err == nil {
		if err = copyIndex(index, g.index); errors.Is(err, os.ErrNotExist) {
			if err = nil; commit != "" {
				_, err = g.run(ctx, "read-tree", commit)
			}
		}
	}
	if err != nil {
		done()
	}
	return g, done, err
}

// copyIndex keeps the time of the original. Git trusts an index only about
// files that are older than itself.
func copyIndex(from, to string) error {
	f, err := os.Open(from)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return err
	}
	if err := os.WriteFile(to, b, 0o600); err != nil {
		return err
	}
	return os.Chtimes(to, info.ModTime(), info.ModTime())
}

// plainDiff shows a change the same way whatever the owner prefers to see.
var plainDiff = []string{"diff-tree", "-r", "--no-ext-diff", "--no-textconv", "--no-renames", "--no-color"}

// counts lists the files that differ from one tree to another, and in how many lines.
func (g gitDir) counts(ctx context.Context, from, to string) ([]WorktreeFileStat, error) {
	raw, _, err := g.read(ctx, 4<<20, append(slices.Clip(plainDiff), "--numstat", "-z", from, to)...)
	return parseNumstat(strings.ReplaceAll(string(raw), "\x00", "\n")), err
}

// between lists what differs from one tree to another.
func (g gitDir) between(ctx context.Context, from, to string) (files []WorktreeFileStat, diff string, clipped bool, err error) {
	flags := slices.Clip(plainDiff)
	states, _, err := g.read(ctx, 4<<20, append(flags, "--name-status", "-z", from, to)...)
	if err != nil {
		return nil, "", false, err
	}
	if files, err = g.counts(ctx, from, to); err != nil {
		return nil, "", false, err
	}
	state := map[string]string{}
	for pair := range slices.Chunk(strings.Split(string(states), "\x00"), 2) {
		if len(pair) == 2 {
			state[pair[1]] = map[string]string{"A": "added", "D": "deleted"}[pair[0]]
		}
	}
	for i := range files {
		if s := state[files[i].Path]; s != "" {
			files[i].Status = s
		}
	}
	if clipped = len(files) > maxChangedFiles; clipped {
		files = files[:maxChangedFiles]
	}
	text, cut, err := g.read(ctx, maxDiffBytes, append(flags, "-p", from, to)...)
	if cut {
		text = text[:bytes.LastIndexByte(text, '\n')+1]
	}
	return files, strings.ToValidUTF8(string(text), "\uFFFD"), clipped || cut, err
}
