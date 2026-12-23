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
	"slices"
	"strings"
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

// changesBegin remembers what the checkout looked like before a turn.
func (d *Daemon) changesBegin(ctx context.Context, sid domain.SessionID, root, commit string) error {
	_, err := d.journal.db.ExecContext(ctx, `INSERT INTO turn_changes(session_id, root, running) VALUES(?, ?, ?)
		ON CONFLICT(session_id) DO UPDATE SET running=excluded.running, root=excluded.root,
		 before_commit=CASE WHEN root=excluded.root THEN before_commit ELSE '' END`, string(sid), root, commit)
	return err
}

func (d *Daemon) turnIndex(sid domain.SessionID) string {
	return filepath.Join(d.cfg.NodeDir, "turn-index", sanitizeRefSegment(string(sid)))
}

// changesEnd keeps what a turn left behind, so that later work in the same
// checkout is not taken for its own. A turn that changed nothing leaves the
// changes of the one before it in view.
func (d *Daemon) changesEnd(ctx context.Context, sid domain.SessionID) error {
	c, err := d.journal.changes(ctx, sid)
	if err != nil || c.running == "" {
		if errors.Is(err, sql.ErrNoRows) {
			err = nil
		}
		return err
	}
	g := gitDir{root: c.root, index: d.turnIndex(sid)}
	if _, err := os.Stat(g.index); err != nil {
		if _, err := g.run(ctx, "read-tree", c.running); err != nil {
			return err
		}
	}
	tree, err := g.now(ctx)
	if err != nil {
		return err
	}
	before, after := c.before, c.after
	if was, err := g.run(ctx, "rev-parse", c.running+"^{tree}"); err != nil {
		return err
	} else if was != tree {
		before = c.running
		if after, err = g.run(ctx, "commit-tree", tree, "-p", before, "-m", "alex changes session="+string(sid)); err != nil {
			return err
		}
		// Without a ref Git would throw the snapshot away some day.
		if _, err = g.run(ctx, "update-ref", changesRef+sanitizeRefSegment(string(sid)), after); err != nil {
			return err
		}
	}
	// The next turn may have begun meanwhile, and what it noted stays.
	_, err = d.journal.db.ExecContext(ctx, `UPDATE turn_changes SET before_commit=?, after_commit=?, running='' WHERE session_id=? AND running=?`, before, after, string(sid), c.running)
	_ = os.Remove(g.index)
	return err
}

// lastTurn finds what is noted of a conversation's work on this device, and the
// directory of its own if it still has one.
func (d *Daemon) lastTurn(ctx context.Context, sid domain.SessionID) (c turnChanges, own WorktreeRecord, running bool, err error) {
	if rec, err := d.journal.worktree(ctx, sid); err == nil && isDir(rec.WorktreePath) {
		own = rec
	}
	d.mu.Lock()
	_, running = d.activeCommands[sid]
	d.mu.Unlock()
	c, err = d.journal.changes(ctx, sid)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return c, own, running, err
	}
	if own.WorktreePath == "" && !isDir(c.root) && protocol.IsWithinScopeRoots(c.root, []string{d.cfg.NodeDir}) {
		c = turnChanges{} // merged or cleaned away since
	}
	where := cmp.Or(own.RepoRoot, c.root)
	if where == "" {
		return c, own, running, nil
	}
	if err := d.mayShow(where); err != nil {
		return c, own, running, err
	}
	if !running && c.running != "" { // the device lost power, or the turn left too much to look through
		if err := d.changesEnd(ctx, sid); err != nil {
			return c, own, running, err
		}
		c, err = d.journal.changes(ctx, sid)
		return c, own, running, err
	}
	return c, own, running, nil
}

// turnChanges is what the owner sees of a conversation's work on this device.
func (d *Daemon) turnChanges(ctx context.Context, sid domain.SessionID) (WorktreeDiff, error) {
	c, own, running, err := d.lastTurn(ctx, sid)
	if err != nil {
		return WorktreeDiff{}, err
	}
	canUndo := !running && c.before != ""
	if own.WorktreePath != "" {
		out, err := DiffWorktree(ctx, own)
		out.CanUndo = canUndo
		return out, err
	}
	if c.root == "" {
		return WorktreeDiff{SessionID: string(sid)}, nil
	}
	out := WorktreeDiff{SessionID: string(sid), WorktreePath: c.root, RepoRoot: c.root, Branch: currentBranch(ctx, c.root), CanUndo: canUndo}
	if c.running != "" {
		live, done, err := liveDir(ctx, c.root, d.turnIndex(sid), c.running)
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

// mayShow keeps a look at changes within the directories this device was opened for.
func (d *Daemon) mayShow(root string) error {
	path, err := filepath.EvalSymlinks(root)
	if err != nil {
		return directoryError(err)
	}
	outside := say.Errorf("超出该设备允许的目录范围")
	if d.grant != nil && withinProjectRoot([]string{d.grant.Work, d.grant.Scratch}, path) == "" {
		return outside
	}
	if _, err := os.Stat(filepath.Join(d.cfg.NodeDir, "project-roots.json")); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	roots, err := projectRoots(d.cfg.NodeDir)
	if err != nil {
		return err
	}
	if withinProjectRoot(roots, path) == "" {
		return outside
	}
	return nil
}

func (d *Daemon) serveChanges(ctx context.Context, c *websocket.Conn, msg protocol.WireMessage) {
	ctx, cancel := context.WithTimeout(ctx, changesTime)
	defer cancel()
	var q protocol.TurnChangesRequest
	var result any
	err := json.Unmarshal(msg.Params, &q)
	switch {
	case err != nil || q.SessionID == "":
		err = errors.New("invalid params")
	case msg.Method == protocol.MethodTurnUndo:
		result, err = d.undoTurn(ctx, q.SessionID)
	default:
		result, err = d.turnChanges(ctx, q.SessionID)
	}
	reply := protocol.WireMessage{ID: msg.ID}
	if err != nil {
		if ctx.Err() != nil {
			err = say.Errorf("改动太多，设备没来得及算完")
		}
		reply.Error = wireError(-32003, err)
	} else {
		reply.Result, _ = json.Marshal(result)
	}
	_ = d.writeWire(ctx, c, reply)
}

// gitDir runs Git on one checkout. A repository can name another directory as
// its own, or programs to show its files with; neither is followed here.
type gitDir struct {
	root, index string
	env         []string
}

func (g gitDir) command(ctx context.Context, args ...string) *exec.Cmd {
	full := SafeGitArgs(append([]string{"-c", "core.quotepath=off", "-C", g.root, "--work-tree=" + g.root}, args...)...)
	cmd := exec.CommandContext(ctx, "git", full...)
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
		return nil, false, fmt.Errorf("git %s: %w: %s", args[0], e, strings.TrimSpace(stderr.String()))
	}
	return out, false, err
}

// now writes the files as they are into the index and returns their tree.
func (g gitDir) now(ctx context.Context) (string, error) {
	if _, err := g.run(ctx, "add", "-A"); err != nil {
		return "", err
	}
	return g.run(ctx, "write-tree")
}

// liveDir looks at a checkout without leaving anything in its repository. An
// index knows which files are unchanged, which spares reading them all.
func liveDir(ctx context.Context, root, index, commit string) (g gitDir, done func(), err error) {
	g.root = root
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
	g.env = []string{"GIT_OBJECT_DIRECTORY=" + filepath.Join(tmp, "objects"), "GIT_ALTERNATE_OBJECT_DIRECTORIES=" + objects}
	if err = os.Mkdir(filepath.Join(tmp, "objects"), 0o700); err == nil {
		if b, e := os.ReadFile(index); e == nil {
			err = os.WriteFile(g.index, b, 0o600)
		} else {
			_, err = g.run(ctx, "read-tree", commit)
		}
	}
	if err != nil {
		done()
	}
	return g, done, err
}

var plainDiff = []string{"diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--no-color"}

// names lists the files that differ, of the given ones or of all. A tree can
// also be compared with the index: "--cached" goes first then.
func (g gitDir) names(ctx context.Context, from, to string, files ...string) ([]string, error) {
	out, _, err := g.read(ctx, 4<<20, diffOf(files, from, to, "--name-only", "-z")...)
	if err != nil || len(out) == 0 {
		return nil, err
	}
	return strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00"), nil
}

// patch leads from one tree to another, whatever the files hold.
func (g gitDir) patch(ctx context.Context, from, to string, files ...string) ([]byte, bool, error) {
	return g.read(ctx, maxUndoBytes, diffOf(files, from, to, "--binary", "--full-index")...)
}

func diffOf(files []string, from, to string, flags ...string) []string {
	return slices.Concat([]string{"--literal-pathspecs"}, plainDiff, flags, []string{from, to, "--"}, files)
}

// apply changes all the files a patch names, or none.
func (g gitDir) apply(ctx context.Context, patch []byte, flags ...string) error {
	cmd := g.command(ctx, append([]string{"-c", "apply.whitespace=nowarn", "-c", "apply.ignoreWhitespace=no", "apply"}, flags...)...)
	cmd.Stdin = bytes.NewReader(patch)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("git apply: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// between lists what differs from one tree to another.
func (g gitDir) between(ctx context.Context, from, to string) (files []WorktreeFileStat, diff string, clipped bool, err error) {
	flags := slices.Clip(plainDiff)
	states, _, err := g.read(ctx, 4<<20, append(flags, "--name-status", "-z", from, to)...)
	if err != nil {
		return nil, "", false, err
	}
	counts, _, err := g.read(ctx, 4<<20, append(flags, "--numstat", "-z", from, to)...)
	if err != nil {
		return nil, "", false, err
	}
	state := map[string]string{}
	for pair := range slices.Chunk(strings.Split(string(states), "\x00"), 2) {
		if len(pair) == 2 {
			state[pair[1]] = map[string]string{"A": "added", "D": "deleted"}[pair[0]]
		}
	}
	files = parseNumstat(strings.ReplaceAll(string(counts), "\x00", "\n"))
	for i := range files {
		if s := state[files[i].Path]; s != "" {
			files[i].Status = s
		}
	}
	if clipped = len(files) > maxChangedFiles; clipped {
		files = files[:maxChangedFiles]
	}
	text, cut, err := g.read(ctx, maxDiffBytes, append(flags, from, to)...)
	if cut {
		text = text[:bytes.LastIndexByte(text, '\n')+1]
	}
	return files, strings.ToValidUTF8(string(text), "\uFFFD"), clipped || cut, err
}
