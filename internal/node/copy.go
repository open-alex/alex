package node

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// copyRef keeps what the owner's directory held when a conversation got a copy
// of it, uncommitted edits included. All that differs from it since is the work
// of the conversation. keptRef keeps commits that only a copy had.
const (
	copyRef = "refs/alex/copies/"
	keptRef = "refs/alex/kept/"
)

func refOfCopy(dir string) string { return copyRef + sanitizeRefSegment(filepath.Base(dir)) }

// What became of the files of a conversation since its last turn. The executor
// hears of it with the next one.
const copySchema = `
CREATE TABLE IF NOT EXISTS files_since (
	session_id TEXT PRIMARY KEY,
	what TEXT NOT NULL
);`

const (
	copyBack    = "back"    // all of its copy went to the owner's directory
	copyDropped = "dropped" // the copy was not wanted
	turnUndone  = "undone"
)

// newCopy gives a conversation a directory of its own that begins as the owner's
// is right now, not as it was last committed.
func newCopy(ctx context.Context, root, dir string) error {
	look := lookAt(ctx, root)
	g := look.dir(root)
	head := g.head(ctx)
	if head == "" {
		return say.Errorf("%s 还没有提交过，没法另开一份副本来改。先提交一次，或者等这个目录里的另一件做完再说", root)
	}
	if err := g.fit(ctx); err != nil {
		Log.Printf("%s is not fit to put anything back into: %v", root, err)
		return say.Errorf("%s 所在的盘（例如 ExFAT、FAT，或者 .git 在另一块盘上）没法稳妥地替换文件，副本里的改动会放不回来，所以没有另开副本。不勾「在副本里改」，或者等这个目录里的另一件做完再说", root)
	}
	tmp, err := os.MkdirTemp("", "alex-copy-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	own, err := g.run(ctx, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return err
	}
	g.index = filepath.Join(tmp, "index")
	if err = copyIndex(own, g.index); err == nil {
		err = g.unmark(ctx)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	tree, err := g.now(ctx)
	message := "alex copy"
	if look.Exact != "" && err == nil {
		message = exactCopy
		// Not what Git made of the files when they were staged. With a filter that
		// may be a few words in the place of many gigabytes, and has to do.
		var filters bool
		if filters, err = (gitDir{root: root}).filters(ctx); err == nil && !filters {
			if _, err = g.run(ctx, "add", "--renormalize", "--", "."); err == nil {
				tree, err = g.run(ctx, "write-tree")
			}
		}
	}
	if err != nil {
		return err
	}
	start, err := g.commit(ctx, tree, message, head)
	if err != nil {
		return err
	}
	if _, err := g.run(ctx, "update-ref", refOfCopy(dir), start); err != nil {
		return err
	}
	if err = CreateWorktree(ctx, root, dir); err == nil {
		err = look.dir(dir).uncommit(ctx, head, start)
	}
	if err == nil {
		err = begun(ctx, look.dir(dir), tree, start, message)
	}
	if err != nil {
		err = errors.Join(err, RemoveWorktree(ctx, root, dir))
	}
	return err
}

// uncommit brings what the owner has not committed. It is not staged and not committed
// there either, so that it looks the same. The rest stays as Git has checked it out.
func (g gitDir) uncommit(ctx context.Context, head, start string) error {
	changes, err := g.changed(ctx, head, start)
	if err != nil || len(changes) == 0 {
		return err
	}
	var names strings.Builder
	for _, c := range changes {
		names.WriteString(c.Path + "\x00")
	}
	g.flags = append(slices.Clip(g.flags), "--literal-pathspecs")
	_, err = g.ask(ctx, names.String(), "restore", "--source="+start, "--worktree", "--ignore-skip-worktree-bits", "--pathspec-from-file=-", "--pathspec-file-nul")
	return err
}

// What the snapshot of a copy says of itself. One of an older version has none, until
// some of it has gone to the owner.
const (
	exactCopy = "alex copy, byte for byte"
	olderCopy = "alex older copy"
	givenSome = ", some of it given to the owner"
)

// begun looks at a new copy the way it is looked at later. Should it not hold all
// that it was to hold, as with two names that are one file here, then what it
// holds is the start: the conversation has not changed the rest.
func begun(ctx context.Context, own gitDir, tree, start, message string) error {
	index, err := own.run(ctx, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "alex-copy-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	own.index = filepath.Join(tmp, "index")
	if err := copyIndex(index, own.index); err != nil {
		return err
	}
	here, err := own.since(ctx, start, start, "")
	if err != nil {
		return err
	}
	if message == exactCopy {
		known, err := own.known(ctx)
		if err == nil {
			err = copyIndex(own.index, known)
		}
		if err != nil {
			return err
		}
	}
	if here.tree == tree {
		return nil
	}
	if start, err = own.commit(ctx, here.tree, message, own.head(ctx)); err == nil {
		_, err = own.run(ctx, "update-ref", refOfCopy(own.root), start)
	}
	return err
}

// fit fails where a file cannot get another name without risk, or has to be
// copied to where the replaced ones are kept.
func (g gitDir) fit(ctx context.Context) error {
	common, err := g.run(ctx, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return err
	}
	if disk(common) != disk(g.root) {
		return errors.New("the repository is on another disk")
	}
	return gitDir{root: g.root}.steady(ctx)
}

// ruled tells whether the repository has rules for files that are in none of them, or
// that this cannot be told. Git goes by those whatever else it is told.
func (g gitDir) ruled(ctx context.Context) bool {
	name, err := g.run(ctx, "rev-parse", "--path-format=absolute", "--git-path", "info/attributes")
	rules, _ := os.ReadFile(name)
	return err != nil || len(bytes.TrimSpace(rules)) > 0
}

// lookAt is how to read a checkout byte for byte, whatever Git is told to make of
// the files on their way in and out. An old Git cannot.
func lookAt(ctx context.Context, root string) turnNote {
	g := gitDir{root: root}
	empty, err := g.run(ctx, "hash-object", "-t", "tree", "/dev/null")
	if err != nil {
		return turnNote{}
	}
	if _, err := g.run(ctx, "--attr-source="+empty, "version"); err != nil || g.ruled(ctx) {
		return turnNote{}
	}
	names, _ := g.names(ctx)
	return turnNote{Exact: empty, Names: names}
}

// filters tells whether Git is told to pass any of the files through a filter besides
// those.
func (g gitDir) filters(ctx context.Context, besides ...string) (bool, error) {
	args := []string{"ls-files", "-co", "--exclude-standard", "--", ":(exclude,attr:!filter)", ":(exclude,attr:-filter)"}
	for _, name := range besides {
		args = append(args, ":(exclude,attr:filter="+name+")")
	}
	some, _, err := g.read(ctx, 1, args...)
	return len(some) > 0, err
}

// beginning is what the owner and the conversation have in common. The repository
// keeps it under one name for as long as there is the copy.
type beginning struct {
	kind   string
	start  string // the snapshot the copy was made from
	given  string // the same with what the owner has got since, just as the copy had it then
	before string // that before he got something the last time
}

func (rec WorktreeRecord) beginning(ctx context.Context) (b beginning, err error) {
	repo := gitDir{root: rec.RepoRoot}
	said, _ := repo.run(ctx, "log", "-1", "--format=%H%n%s%n%P", refOfCopy(rec.WorktreePath), "--")
	if said == "" {
		b.kind = olderCopy
		b.start, err = gitDir{root: rec.WorktreePath}.run(ctx, "merge-base", cmp.Or(repo.head(ctx), "HEAD"), "HEAD")
		b.given = b.start
		return b, err
	}
	of := strings.SplitN(said+"\n\n", "\n", 3)
	b.start, b.given, b.kind = of[0], of[0], of[1]
	if kind, some := strings.CutSuffix(b.kind, givenSome); some {
		onto := append(strings.Fields(of[2]), "")
		b.kind, b.start, b.before = kind, onto[0], onto[1]
	}
	return b, nil
}

// gives has the repository keep that the owner has got something of a copy: a tree of
// from, which may have it outside of the repository so far.
func (rec WorktreeRecord) gives(ctx context.Context, b beginning, from gitDir, tree, before string) error {
	given, err := from.commit(ctx, tree, b.kind+givenSome, b.start, before)
	if err != nil {
		return err
	}
	repo := gitDir{root: rec.RepoRoot}
	give, keep := from.command(ctx, "pack-objects", "--revs", "--stdout", "-q"), repo.command(ctx, "index-pack", "--stdin")
	give.Stdin = strings.NewReader(given + "\n^" + b.given + "\n^" + b.start + "\n")
	if keep.Stdin, err = give.StdoutPipe(); err == nil {
		err = give.Start()
	}
	if err == nil {
		err = errors.Join(keep.Run(), give.Wait())
	}
	if err == nil {
		_, err = repo.run(ctx, "update-ref", refOfCopy(rec.WorktreePath), given)
	}
	return err
}

// takesBack is for when some files are again as before he got something last. The rest
// he still has: Git does not show an undo what it is told to ignore.
func (rec WorktreeRecord) takesBack(ctx context.Context, files []undoFile) (some bool, err error) {
	b, err := rec.beginning(ctx)
	if err != nil || b.given == b.start {
		return false, err
	}
	repo, undone := gitDir{root: rec.RepoRoot}, map[string]bool{}
	for _, f := range files {
		undone[strings.ToLower(f.Path)] = true // he may write it in other letters
	}
	before, err := repo.changed(ctx, b.given, cmp.Or(b.before, b.start))
	if err != nil {
		return true, err
	}
	tree, err := repo.with(ctx, b.given, slices.DeleteFunc(before, func(c Change) bool { return !undone[strings.ToLower(c.Path)] }), is)
	if err != nil {
		return true, err
	}
	return true, rec.gives(ctx, b, repo, tree, "")
}

// exactly puts what files hold, byte for byte, in the place of what Git takes
// them to hold. It goes by the age of a file it knows, and a filter may have left
// out part of it on the way in.
func (g gitDir) exactly(ctx context.Context, files []Change, are []entry) error {
	var names strings.Builder
	var at []int
	for i, c := range files {
		if defaultModes[are[i].Mode] != 0 && !strings.Contains(c.Path, "\n") {
			names.WriteString(c.Path + "\n")
			at = append(at, i)
		}
	}
	if len(at) == 0 {
		return nil
	}
	cmd := g.command(ctx, "hash-object", "-w", "--no-filters", "--stdin-paths")
	cmd.Stdin = strings.NewReader(names.String())
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("git hash-object: %w: %s", err, bytes.TrimSpace(stderr.Bytes()))
	}
	blobs := strings.Fields(string(out))
	if len(blobs) != len(at) {
		return fmt.Errorf("git hash-object read %d of %d files", len(blobs), len(at))
	}
	for k, i := range at {
		are[i].Blob = blobs[k]
	}
	return nil
}

// with is a tree in which some files are as one side of the changes has them.
func (g gitDir) with(ctx context.Context, tree string, changes []Change, side func(Change) entry) (string, error) {
	tmp, err := os.MkdirTemp("", "alex-tree-*")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	g.index = filepath.Join(tmp, "index")
	if _, err := g.run(ctx, "read-tree", cmp.Or(tree, "--empty")); err != nil {
		return "", err
	}
	if err := g.put(ctx, changes, side); err != nil {
		return "", err
	}
	return g.run(ctx, "write-tree", "--missing-ok")
}

// put has some files in an index be as one side of the changes has them. What there
// is no room for with them, a directory where one of them is a file now, goes away.
func (g gitDir) put(ctx context.Context, changes []Change, side func(Change) entry) error {
	var gone, there bytes.Buffer
	for _, c := range changes {
		if e := side(c); c.Was.Blob+c.Is.Blob == "" {
			continue // nobody knows what became of it
		} else if e.Blob == "" {
			_, _ = fmt.Fprintf(&gone, "0 %s\t%s\x00", strings.Repeat("0", len(c.Was.Blob+c.Is.Blob)), c.Path)
		} else {
			_, _ = fmt.Fprintf(&there, "%s %s\t%s\x00", e.Mode, e.Blob, c.Path)
		}
	}
	cmd := g.command(ctx, "update-index", "--add", "--replace", "-z", "--index-info")
	cmd.Stdin = &gone
	_, _ = gone.Write(there.Bytes())
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git update-index: %w: %s", err, bytes.TrimSpace(out))
	}
	return nil
}

func was(c Change) entry { return c.Was }
func is(c Change) entry  { return c.Is }

// showCopy lists what the owner's directory does not have yet, and what putting it
// back does.
func (s *standing) showCopy(ctx context.Context, out *WorktreeDiff) error {
	work := s.work(func(p *piece) bool { return !p.in })
	out.Whole, out.Dirty = true, len(s.left()) > 0
	out.Clash, out.Why = s.clash()
	all, both, less := s.going()
	out.Goes, out.Both, out.Less = len(all), both, less
	out.Stays, out.Key = s.stays, s.key()
	out.Ignored, out.IgnoredKey = s.ignored, s.own.keyOf(s.ignored)
	from, err := s.start, error(nil)
	if s.given != s.start {
		from, err = s.own.with(ctx, from, work, was)
	}
	if err != nil {
		return err
	}
	tree, err := s.own.with(ctx, from, work, is)
	if err == nil {
		out.Files, out.Diff, out.Clipped, err = s.own.between(ctx, from, tree)
	}
	return err
}

// work is what the conversation has made of some files, as Git has them.
func (s *standing) work(of func(*piece) bool) (work []Change) {
	for _, p := range s.pieces {
		c := Change{Path: p.Path, Was: p.Was, Is: p.shown}
		if !of(p) {
			continue
		} else if p.from != "" {
			work = append(work, Change{Path: p.from, Was: p.Was})
			c.Was = entry{}
		}
		work = append(work, c)
	}
	return work
}

// committed counts the commits made in a copy that the owner's branch has not.
func (rec WorktreeRecord) committed(ctx context.Context, start string) (int, error) {
	repo := gitDir{root: rec.RepoRoot}
	n, err := gitDir{root: rec.WorktreePath}.run(ctx, "rev-list", "--count", "HEAD", "--not", start, repo.head(ctx))
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(n)
}

func (rec WorktreeRecord) note(ctx context.Context) (ended func(), err error) {
	if rec.noted == nil {
		return func() {}, nil
	}
	return rec.noted(ctx)
}

// putBack brings what a conversation did in its copy to the owner's directory, as
// work of the conversation, so that it can be undone there.
func (d *Daemon) putBack(ctx context.Context, q protocol.TurnUndoRequest) (res WorktreeMergeResult, err error) {
	rec, err := d.copyAtRest(ctx, q.SessionID)
	if err != nil {
		return res, err
	}
	rec.noted = func(ctx context.Context) (func(), error) {
		if err := d.changesBegin(ctx, q.SessionID, rec.RepoRoot); err != nil {
			d.leaves(ctx, q.SessionID)
			return nil, err
		}
		return func() {
			if err := d.changesEnd(ctx, q.SessionID, false); err != nil {
				Log.Printf("%q has not kept what %s put back: %v", d.cfg.NodeName, q.SessionID, err)
			}
			d.leaves(ctx, q.SessionID)
		}, nil
	}
	rec.hook = d.onUndo
	return MergeWorktree(ctx, rec, q.Keep, q.Agreed)
}

func (d *Daemon) dropCopy(ctx context.Context, q protocol.TurnUndoRequest) (res WorktreeMergeResult, err error) {
	rec, err := d.copyAtRest(ctx, q.SessionID)
	if err == nil {
		err = CleanWorktree(ctx, rec, q.Force, q.Agreed)
	}
	res.SessionID, res.WorktreePath, res.RepoRoot, res.Cleaned = rec.SessionID, rec.WorktreePath, rec.RepoRoot, err == nil
	return res, err
}

func (d *Daemon) copyAtRest(ctx context.Context, sid domain.SessionID) (WorktreeRecord, error) {
	_, rec, running, err := d.lastTurn(ctx, sid)
	switch {
	case err != nil:
		return rec, err
	case running:
		return rec, say.Errorf("这条对话还在做，先停下它")
	case rec.WorktreePath == "":
		return rec, say.Errorf("这条对话没有自己的副本了")
	}
	rec.JournalPath, rec.Node = filepath.Join(d.cfg.NodeDir, "journal.db"), d.cfg.NodeName
	return rec, nil
}

// ownCopy is the one a conversation works in, if it has one, and what became of
// its files since its last turn.
func (d *Daemon) ownCopy(ctx context.Context, sid domain.SessionID) (rec WorktreeRecord, since string, err error) {
	err = d.journal.db.QueryRowContext(ctx, `SELECT what FROM files_since WHERE session_id=?`, string(sid)).Scan(&since)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return rec, "", err
	}
	rec, err = d.journal.worktree(ctx, sid)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !isDir(rec.WorktreePath) {
		return WorktreeRecord{}, since, nil
	}
	return rec, since, err
}

// inside is the directory of a copy that goes with one of the owner's. A copy of
// an older version was always worked in from its top, and a resumed executor
// cannot find its conversation from another place.
func (rec WorktreeRecord) inside(ctx context.Context, dir string) string {
	if b, err := rec.beginning(ctx); err != nil || b.kind == olderCopy {
		return rec.WorktreePath
	}
	if to, err := filepath.EvalSymlinks(dir); err == nil {
		dir = to
	}
	root, err := filepath.EvalSymlinks(rec.RepoRoot)
	if err != nil {
		return rec.WorktreePath
	}
	down, err := filepath.Rel(root, dir)
	if err != nil || !filepath.IsLocal(down) || !isDir(filepath.Join(rec.WorktreePath, down)) {
		return rec.WorktreePath
	}
	return filepath.Join(rec.WorktreePath, down)
}

// follow lets a new session go on where another one of the same conversation
// worked: in the same copy, with the same changes on show. The one before it may
// never have come as far as this device, so that whoever has the copy counts.
func (d *Daemon) follow(ctx context.Context, sid, before domain.SessionID, own string) error {
	if has, err := d.journal.has(ctx, own); err != nil {
		return err
	} else if before = cmp.Or(has, before); before == "" || before == sid {
		return nil
	}
	for _, table := range []string{"active_worktrees", "files_since"} {
		if _, err := d.journal.db.ExecContext(ctx, `UPDATE OR IGNORE `+table+` SET session_id=? WHERE session_id=?`, string(sid), string(before)); err != nil {
			return err
		}
	}
	_, err := d.journal.db.ExecContext(ctx, `INSERT OR IGNORE INTO whole_changes(session_id, root, before_commit, after_commit, shared)
		SELECT ?, root, before_commit, after_commit, shared FROM whole_changes WHERE session_id=?`, string(sid), string(before))
	return err
}

// finds has a session answer for the copy the Hub knows it by.
func (d *Daemon) finds(ctx context.Context, sid domain.SessionID, own string) error {
	has, err := d.journal.has(ctx, own)
	d.mu.Lock()
	_, busy := d.activeCommands[has]
	d.mu.Unlock()
	if err != nil || has == "" || busy {
		return err
	}
	return d.follow(ctx, sid, has, "")
}

// has names the session a copy belongs to.
func (j *Journal) has(ctx context.Context, own string) (sid domain.SessionID, err error) {
	err = j.db.QueryRowContext(ctx, `SELECT session_id FROM active_worktrees WHERE worktree_path=?`, own).Scan(&sid)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return sid, err
}

// tellWhere is for the executor. Without it, it calls a file changed that the
// owner finds unchanged in his directory.
func tellWhere(p protocol.DispatchCommandParams, dir, owners, since string) string {
	var said []string
	if since == turnUndone {
		said = append(said, fmt.Sprintf("[文件] 用户撤销了这条对话最近一次的改动，那些文件已经改回那之前的样子，你说过做好的可能不在了。你现在在 %s 里做，先看文件现在的样子，再接着做。用户没有要你重做的，不要自己做回去。", dir))
	}
	switch {
	case owners != "":
		said = append(said, fmt.Sprintf("[工作目录] 你在一份副本里：%s。用户选的目录是 %s，你的改动还没有到那里。副本从那个目录当时的样子开始，包括没提交的改动，里面可能有别的对话做到一半的东西，不是你改的不要动。只改副本，不要自己去改用户的目录；只有用户要你处理两边都改过的文件时，才把合好的内容同样写进两边。改了文件的话，答案里要说明改在一份副本里、还没有放回 %s，不要说已经改好了用户的目录。要放回去，用户在网页上打开这条对话点「%s」就行。", dir, owners, owners, say.T("放回去")))
	case since == copyBack:
		said = append(said, fmt.Sprintf("[工作目录] 你之前那份副本里的改动已经放回用户的目录，副本删了。从现在起直接在用户的目录里做：%s。先看文件现在的样子，再接着做。", dir))
	case since == copyDropped:
		said = append(said, fmt.Sprintf("[工作目录] 用户没有要你之前那份副本，已经删了，只在副本里的改动也没有了。从现在起直接在用户的目录里做：%s。先看文件现在的样子，再接着做。", dir))
	case (p.CWD == "" || p.CWD == ".") && p.ResumeRef == "" && p.PermissionMode != domain.PermPlan:
		said = append(said, fmt.Sprintf("[工作目录] 用户没有选目录，你从 %s 开始。改了哪个目录里的文件，就在答案里写出那个目录的完整路径。", dir))
	}
	return strings.Join(said, "\n")
}
