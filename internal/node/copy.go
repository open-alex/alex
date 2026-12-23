package node

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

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
	if err := copyIndex(own, g.index); err != nil && !errors.Is(err, os.ErrNotExist) {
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
		// Not staged and not committed there either, so that it looks the same.
		_, err = look.dir(dir).run(ctx, "restore", "--source="+start, "--worktree", "--", ".")
	}
	if err != nil {
		err = errors.Join(err, RemoveWorktree(ctx, root, dir))
	}
	return err
}

const exactCopy = "alex copy, byte for byte"

// lookAt is how to read a checkout byte for byte, whatever Git is told to make of
// the files on their way in and out. An old Git cannot.
func lookAt(ctx context.Context, root string) turnNote {
	g := gitDir{root: root}
	empty, err := g.run(ctx, "hash-object", "-t", "tree", "/dev/null")
	if err != nil {
		return turnNote{}
	}
	if _, err := g.run(ctx, "--attr-source="+empty, "version"); err != nil {
		return turnNote{}
	}
	names, _ := g.names(ctx)
	return turnNote{Exact: empty, Names: names}
}

// filters tells whether Git is told to pass any of the files through a filter.
func (g gitDir) filters(ctx context.Context) (bool, error) {
	some, _, err := g.read(ctx, 1, "ls-files", "-co", "--exclude-standard", "--", ":(exclude,attr:!filter)", ":(exclude,attr:-filter)")
	return len(some) > 0, err
}

// begunFrom is the snapshot a copy was made from. Those of an older version have none.
func (rec WorktreeRecord) begunFrom(ctx context.Context) string {
	commit, _ := gitDir{root: rec.RepoRoot}.run(ctx, "rev-parse", "--verify", "-q", refOfCopy(rec.WorktreePath)+"^{commit}")
	return commit
}

// standing tells how a copy stands to the directory it was made from.
type standing struct {
	own, owner gitDir // each with its files in the index; nothing of it is left in the repository
	start      string // what both began as
	here       string // the copy now
	there      string // the owner's directory now
	work       []Change
	put        []Change // Was is what the owner has now, Is what it becomes
	both       []string // of put, changed by both, and both stay
	clash      []string // changed by both in the same place, or something else is there
}

func (rec WorktreeRecord) stands(ctx context.Context, start string) (s standing, done func(), err error) {
	done = func() {}
	look := turnNote{}
	if message, _ := (gitDir{root: rec.RepoRoot}).run(ctx, "log", "-1", "--format=%s", start); message == exactCopy {
		look = lookAt(ctx, rec.RepoRoot)
	}
	s.start, s.own, s.owner = start, look.dir(rec.WorktreePath), look.dir(rec.RepoRoot)
	index, err := s.own.run(ctx, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return s, done, err
	}
	if s.own, done, err = s.own.live(ctx, index, "HEAD"); err != nil {
		return s, func() {}, err
	}
	defer func() {
		if err != nil {
			done()
			done = func() {}
		}
	}()
	if index, err = s.owner.run(ctx, "rev-parse", "--path-format=absolute", "--git-path", "index"); err != nil {
		return s, done, err
	}
	// They share the repository, so one place holds what is new of both.
	s.owner.index, s.owner.env = s.own.index+".owner", s.own.env
	if err = copyIndex(index, s.owner.index); err != nil && !errors.Is(err, os.ErrNotExist) {
		return s, done, err
	}
	if s.here, err = s.own.now(ctx); err != nil {
		return s, done, err
	}
	if s.there, err = s.owner.now(ctx); err != nil {
		return s, done, err
	}
	if s.work, err = s.own.changed(ctx, start, s.here); err != nil {
		return s, done, err
	}
	moved, err := s.own.changed(ctx, start, s.there)
	if err != nil {
		return s, done, err
	}
	since := map[string]entry{}
	for _, c := range moved {
		since[c.Path] = c.Is
	}
	work, mine, theirs := s.work, make([]entry, len(s.work)), make([]entry, len(s.work))
	for i, c := range work {
		mine[i], theirs[i] = c.Is, c.Was
		if now, moved := since[c.Path]; moved {
			theirs[i] = now
		}
	}
	if err = s.own.exactly(ctx, work, mine); err == nil {
		err = s.owner.exactly(ctx, work, theirs)
	}
	if s.work = nil; err != nil {
		return s, done, err
	}
	for i, c := range work {
		if c.Is = mine[i]; c.Is == c.Was {
			continue
		}
		s.work = append(s.work, c)
		now := theirs[i]
		switch {
		case now == c.Is: // it is there already
		case now != c.Was:
			is, clean, err := s.own.mergeText(ctx, c, now)
			if err != nil {
				return s, done, err
			} else if clean && is == now { // with more that is the owner's
				continue
			} else if !clean || now.Blob != "" && !s.free(c.Path) {
				s.clash = append(s.clash, c.Path)
				continue
			}
			s.put, s.both = append(s.put, Change{Path: c.Path, Was: now, Is: is}), append(s.both, c.Path)
		case c.Was.Blob == "" && s.same(c.Path): // though Git ignores it there
		case c.Was.Blob == "" && !s.vacant(c.Path) || !s.free(c.Path):
			s.clash = append(s.clash, c.Path)
		default:
			s.put = append(s.put, c)
		}
	}
	return s, done, nil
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

// free tells whether the directories around a file are directories there, or can be made.
func (s standing) free(name string) bool {
	for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
		if info, err := os.Lstat(filepath.Join(s.owner.root, dir)); err == nil && !info.IsDir() {
			return false
		}
	}
	return true
}

// vacant tells whether nothing has the name of a new file. Git does not tell of
// files it ignores.
func (s standing) vacant(name string) bool {
	_, err := os.Lstat(filepath.Join(s.owner.root, name))
	return errors.Is(err, fs.ErrNotExist)
}

// same tells whether a file is in both directories already.
func (s standing) same(name string) bool {
	here, err := os.ReadFile(filepath.Join(s.own.root, name))
	there, e := os.ReadFile(filepath.Join(s.owner.root, name))
	return err == nil && e == nil && bytes.Equal(here, there)
}

// left names what the copy has and the owner's directory has not.
func (s standing) left() []string {
	names := slices.Clone(s.clash)
	for _, c := range s.put {
		names = append(names, c.Path)
	}
	slices.Sort(names)
	return names
}

// mergeText makes one text of what two have made of a file, unless both changed
// the same place in it.
func (g gitDir) mergeText(ctx context.Context, c Change, now entry) (entry, bool, error) {
	mode := c.Is.Mode
	if mode == c.Was.Mode {
		mode = now.Mode
	}
	for _, e := range []entry{c.Was, c.Is, now} {
		if defaultModes[e.Mode] == 0 {
			return entry{}, false, nil
		}
	}
	tmp, err := os.MkdirTemp("", "alex-both-*")
	if err != nil {
		return entry{}, false, err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	names := []string{filepath.Join(tmp, "now"), filepath.Join(tmp, "was"), filepath.Join(tmp, "is")}
	for i, e := range []entry{now, c.Was, c.Is} {
		text, clipped, err := g.read(ctx, 16<<20, "cat-file", "blob", e.Blob)
		if err != nil || clipped {
			return entry{}, false, err
		}
		if err := os.WriteFile(names[i], text, 0o600); err != nil {
			return entry{}, false, err
		}
	}
	var conflict *exec.ExitError
	if err := g.command(ctx, append([]string{"merge-file", "-q"}, names...)...).Run(); errors.As(err, &conflict) {
		return entry{}, false, ctx.Err()
	} else if err != nil {
		return entry{}, false, err
	}
	blob, err := g.run(ctx, "hash-object", "-w", "--no-filters", "--", names[0])
	return entry{mode, blob}, err == nil, err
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
	var gone, there bytes.Buffer
	for _, c := range changes {
		if e := side(c); e.Blob == "" {
			_, _ = fmt.Fprintf(&gone, "0 %s\t%s\x00", strings.Repeat("0", len(c.Was.Blob+c.Is.Blob)), c.Path)
		} else {
			_, _ = fmt.Fprintf(&there, "%s %s\t%s\x00", e.Mode, e.Blob, c.Path)
		}
	}
	cmd := g.command(ctx, "update-index", "--add", "--replace", "-z", "--index-info")
	cmd.Stdin = &gone
	_, _ = gone.Write(there.Bytes())
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("git update-index: %w: %s", err, bytes.TrimSpace(out))
	}
	return g.run(ctx, "write-tree", "--missing-ok")
}

func was(c Change) entry { return c.Was }
func is(c Change) entry  { return c.Is }

// putBack writes what the copy has into the owner's directory, file by file, and
// leaves alone what is the owner's by now. Git makes sure before it begins that
// no file has changed since it was looked at. Nothing is staged or committed.
func (s standing) putBack(ctx context.Context) error {
	merged, err := s.owner.with(ctx, s.there, s.put, is)
	if err != nil {
		return err
	}
	modes := map[string]fs.FileMode{}
	for _, c := range s.put { // Git knows two permissions only
		from := filepath.Join(s.owner.root, c.Path)
		if c.Was.Mode != c.Is.Mode {
			from = filepath.Join(s.own.root, c.Path)
		}
		if info, err := os.Lstat(from); err == nil && info.Mode().IsRegular() && c.Is.Blob != "" {
			modes[c.Path] = permissions(info)
		}
	}
	if _, err := s.owner.run(ctx, "read-tree", "-m", "-u", s.there, merged); err != nil {
		if now, e := s.owner.now(context.WithoutCancel(ctx)); e == nil && now == s.there {
			return say.Errorf("没能放回去，你的目录没有动：%w", err)
		}
		return say.Errorf("没能全部放回去，你的目录里可能只写进了一部分，完整的还在副本里：%w", err)
	}
	for name, mode := range modes {
		err = errors.Join(err, os.Chmod(filepath.Join(s.owner.root, name), mode))
	}
	return err
}

// showCopy lists what the owner's directory does not have yet.
func (rec WorktreeRecord) showCopy(ctx context.Context, start string, out *WorktreeDiff) error {
	s, done, err := rec.stands(ctx, start)
	if err != nil {
		return err
	}
	defer done()
	left := s.left()
	out.left, out.Whole, out.Both, out.Clash, out.Dirty = left, true, s.both, s.clash, len(left) > 0
	if out.AheadCommits, err = rec.committed(ctx, start); err != nil {
		return err
	}
	work := slices.DeleteFunc(slices.Clone(s.work), func(c Change) bool { return !slices.Contains(left, c.Path) })
	tree, err := s.own.with(ctx, start, work, is)
	if err == nil {
		out.Files, out.Diff, out.Clipped, err = s.own.between(ctx, start, tree)
	}
	return err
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

// byFile tells whether a copy goes back file by file. Commits are merged as such
// only where nothing uncommitted is in the way, on either side.
func (rec WorktreeRecord) byFile(ctx context.Context, start string) (bool, error) {
	if start == "" {
		return false, nil
	}
	repo := gitDir{root: rec.RepoRoot}
	if currentBranch(ctx, repo.root) == "" {
		return true, nil
	}
	if dirty, err := isGitDirty(ctx, repo.root); err != nil || dirty {
		return true, err
	}
	if n, err := rec.committed(ctx, start); err != nil || n == 0 {
		return true, err
	}
	trees, err := repo.run(ctx, "rev-parse", start+"^{tree}", start+"^^{tree}")
	was, committed, _ := strings.Cut(trees, "\n")
	return was != committed, err
}

// carry puts back what fits. What the owner has changed in the same place stays
// as it is, by name, and so does the copy then.
func (rec WorktreeRecord) carry(ctx context.Context, start string, keep bool, itsGit, seen string, res WorktreeMergeResult) (WorktreeMergeResult, error) {
	s, done, err := rec.stands(ctx, start)
	if err != nil {
		return res, err
	}
	defer done()
	for _, c := range s.work {
		if c.Was.Mode == gitlink || c.Is.Mode == gitlink {
			return res, say.Errorf("%s 是目录里的另一个仓库，它的改动没法一起放回去，先在那个仓库里提交并推送", c.Path)
		}
	}
	commits, err := rec.committed(ctx, start)
	if err != nil {
		return res, err
	}
	// From here on it goes through, even if nobody waits for the answer.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
	defer cancel()
	if res.Left = s.clash; len(s.put) > 0 {
		ended, err := rec.note(ctx)
		if err != nil {
			return res, err
		}
		err = s.putBack(ctx)
		if ended(); err != nil {
			return res, err
		}
		for _, c := range s.put {
			res.Files = append(res.Files, c.Path)
		}
		res.Both = s.both
	}
	if keep || len(s.clash) > 0 {
		return res, nil
	}
	if commits > 0 {
		own := gitDir{root: rec.WorktreePath}
		if _, err := own.run(ctx, "update-ref", keptRef+sanitizeRefSegment(filepath.Base(own.root)), "HEAD"); err != nil {
			res.Problem = err.Error()
			return res, nil
		}
		res.Commits = commits
	}
	rec.back = true
	if err = dropWorktree(ctx, rec, itsGit, seen); err != nil {
		res.Problem = err.Error()
	}
	res.Cleaned = err == nil
	return res, nil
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
	if rec.begunFrom(ctx) == "" {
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
// worked: in the same copy, with the same changes on show.
func (d *Daemon) follow(ctx context.Context, sid, before domain.SessionID) error {
	if before == "" || before == sid {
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
