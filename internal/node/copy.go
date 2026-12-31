package node

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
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
// of it, uncommitted edits included. keptRef keeps commits that only a copy had.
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
	return currentCheckout.newCopy(ctx, root, dir)
}

// A resumed conversation may see another writer's untracked files. Keep
// their identity in the same snapshot that survives a restart or handoff.
type copyStart uint8

const (
	currentCheckout copyStart = iota
	lastCommit
	withUntracked
)

func (startAt copyStart) newCopy(ctx context.Context, root, dir string) (err error) {
	committed := startAt == lastCommit
	if why, err := (gitDir{root: root}).special(ctx); err != nil {
		return err
	} else if why != "" {
		return say.Errorf("%s 这个仓库%s，副本里的改动会放不回来，所以没有另开副本。不勾「在副本里改」，或者等这个目录里的另一件做完再说", root, say.T(special[why]))
	}
	// A queued writer leaves other conversations' unfinished files behind.
	// Snapshot the detached checkout itself so the normal merge still compares
	// against exactly what this turn saw, even if the original changes meanwhile.
	source := root
	if committed {
		if err = CreateWorktree(ctx, root, dir); err != nil {
			return err
		}
		defer func() {
			if err != nil {
				err = errors.Join(err, RemoveWorktree(context.WithoutCancel(ctx), root, dir))
			}
		}()
		source = dir
	}
	look := lookAt(ctx, source)
	head := look.dir(source).head(ctx)
	if head == "" {
		return say.Errorf("%s 还没有提交过，没法另开一份副本来改。先提交一次，或者等这个目录里的另一件做完再说", root)
	}
	g, tree, done, err := look.whole(ctx, source)
	if err != nil {
		return err
	}
	defer done()
	message := "alex copy"
	if look.Exact != "" {
		message = exactCopy
		if committed {
			message = committedCopy
		}
	}
	if startAt == withUntracked {
		message += withDrafts
	}
	start, err := g.commit(ctx, tree, message, head)
	if err != nil {
		return err
	}
	if _, err := g.run(ctx, "update-ref", refOfCopy(dir), start); err != nil {
		return err
	}
	if committed {
		return begun(ctx, look.dir(dir), tree, start, message)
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

// later is what a copy would begin with if it was made now.
type later struct {
	start, head string
	files       bool // some of them are not as the copy has them
}

// newer tells whether a copy in which the conversation has nothing of its own is behind
// the owner's directory. What it says of its files then is about older ones, and what it
// begins to change there may not go back.
func (rec WorktreeRecord) newer(ctx context.Context, s *standing) (_ *later, err error) {
	look := lookAt(ctx, rec.RepoRoot)
	if s.base != s.start || s.kind != exactCopy || look.Exact == "" || s.given != s.start || len(s.inside) > 0 || slices.ContainsFunc(s.pieces, func(p *piece) bool { return !p.in }) {
		return nil, nil
	}
	if n, err := rec.committed(ctx, s.start); err != nil || n > 0 {
		return nil, err
	}
	own := gitDir{root: rec.WorktreePath}
	if branch, _ := own.run(ctx, "symbolic-ref", "-q", "HEAD"); branch != "" { // it would move along
		return nil, nil
	}
	itsGit, err := own.run(ctx, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return nil, err
	}
	index := filepath.Join(itsGit, "index")
	if info, err := os.Lstat(index); err != nil || !info.Mode().IsRegular() { // Git writes to where a link leads, and an executor can make one
		return nil, err
	}
	if _, err := os.Lstat(index + ".lock"); err == nil { // from one that was stopped
		return nil, nil
	}
	to := &later{head: gitDir{root: rec.RepoRoot}.head(ctx)}
	if to.head == "" {
		return nil, nil
	}
	g, tree, done, err := look.whole(ctx, rec.RepoRoot)
	if err != nil {
		return nil, err
	}
	defer done()
	changes, err := s.own.changed(ctx, s.tree, tree)
	if err != nil || len(changes) == 0 && len(s.pieces) == 0 && own.head(ctx) == to.head || slices.ContainsFunc(changes, s.keeps) {
		return nil, err
	}
	to.files = len(changes) > 0
	to.start, err = g.commit(ctx, tree, exactCopy, to.head)
	return to, err
}

// keeps tells whether there is something in the place of a file that comes to a copy
// which Git does not tell of, or which is the same file by another name.
func (s *standing) keeps(c Change) bool {
	info, err := os.Lstat(filepath.Join(s.own.root, c.Path))
	if err != nil || c.Was.Blob != "" || c.Is.Blob == "" {
		return false
	}
	return !info.IsDir() || slices.ContainsFunc(s.ignored, func(name string) bool { return strings.HasPrefix(name, c.Path+"/") })
}

// catchUp has the copy begin anew, in the same place: a program of a turn before may
// still run there, and what Git is told to ignore stays. What is there besides, as he has
// other rules now for what is ignored, is the work of the conversation. If it fails halfway,
// the next turn finds what has come to the copy to be as the owner has it, and goes on.
func (rec WorktreeRecord) catchUp(ctx context.Context, s *standing, to *later) error {
	if err := s.own.uncommit(ctx, s.tree, to.start); err != nil {
		return err
	}
	if _, err := (gitDir{root: rec.WorktreePath}).run(ctx, "reset", "-q", to.head); err != nil {
		return err
	}
	if _, err := (gitDir{root: rec.RepoRoot}).run(ctx, "update-ref", refOfCopy(rec.WorktreePath), to.start); err != nil {
		return err
	}
	_, err := lookAt(ctx, rec.RepoRoot).dir(rec.WorktreePath).learns(ctx, to.start, exactCopy)
	return err
}

const tellNewer = "\n[副本换新了] 用户的目录后来又变了，而这份副本里没有还没放回去的改动，所以刚换成了那边现在的样子。你之前读到的内容可能已经过时，先看文件现在的样子，再回答或者改。"

// whole is all of a checkout as it is right now: its tree, and an index with it that
// is not the owner's.
func (n turnNote) whole(ctx context.Context, root string) (g gitDir, tree string, done func(), err error) {
	g = n.dir(root)
	own, err := g.run(ctx, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return g, "", nil, err
	}
	tmp, err := os.MkdirTemp("", "alex-copy-*")
	if err != nil {
		return g, "", nil, err
	}
	done = func() { _ = os.RemoveAll(tmp) }
	g.index = filepath.Join(tmp, "index")
	if err = copyIndex(own, g.index); err == nil || errors.Is(err, os.ErrNotExist) {
		tree, err = g.now(ctx)
	}
	if n.Exact != "" && err == nil {
		if _, err = g.run(ctx, "add", "--renormalize", "--", "."); err == nil { // not what Git made of the files when they were staged
			tree, err = g.run(ctx, "write-tree")
		}
	}
	if err != nil {
		done()
	}
	return g, tree, done, err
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
	return g.ask(ctx, names.String(), "restore", "--source="+start, "--worktree", "--ignore-skip-worktree-bits", "--pathspec-from-file=-", "--pathspec-file-nul")
}

// What the snapshot of a copy says of itself. One of an older version has none, until
// some of it has gone to the owner.
const (
	withDrafts    = ", untracked files for reference"
	exactCopy     = "alex copy, byte for byte"
	committedCopy = "alex copy from HEAD, byte for byte" // never refresh from the dirty checkout
	olderCopy     = "alex older copy"
	givenSome     = ", some of it given to the owner"
)

// begun looks at a new copy the way it is looked at later. Should it not hold all
// that it was to hold, as with two names that are one file here, then what it
// holds is the start: the conversation has not changed the rest.
func begun(ctx context.Context, own gitDir, tree, start, message string) error {
	here, err := own.learns(ctx, start, message)
	if err != nil || here == tree {
		return err
	}
	if start, err = own.commit(ctx, here, message, own.head(ctx)); err == nil {
		_, err = own.run(ctx, "update-ref", refOfCopy(own.root), start)
	}
	return err
}

// learns has the index that goes with a copy read its files once, and tells what tree
// they are.
func (g gitDir) learns(ctx context.Context, start, message string) (tree string, err error) {
	index, err := g.run(ctx, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp("", "alex-copy-*")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	g.index = filepath.Join(tmp, "index")
	if err := copyIndex(index, g.index); err != nil {
		return "", err
	}
	here, err := g.since(ctx, start, start, "")
	if err != nil {
		return "", err
	}
	if strings.TrimSuffix(message, withDrafts) == exactCopy || message == committedCopy {
		known, err := g.known(ctx)
		if err == nil {
			err = copyIndex(g.index, known)
		}
		if err != nil {
			return "", err
		}
	}
	return here.tree, nil
}

// ruled tells whether the repository has rules for files that are in none of them, or
// that this cannot be told. Git goes by those whatever else it is told.
func (g gitDir) ruled(ctx context.Context) bool {
	name, err := g.place(ctx, "info/attributes")
	rules, _ := os.ReadFile(name)
	return err != nil || len(bytes.TrimSpace(rules)) > 0
}

// lookAt is how to read a checkout byte for byte, whatever Git is told to make of
// the files on their way in and out. An old Git cannot.
func lookAt(ctx context.Context, root string) turnNote {
	g := gitDir{root: root}
	ask := []string{"--attr-source=HEAD", "hash-object", "-t", "tree", "/dev/null"} // which looks at no attributes
	if empty, err := g.run(ctx, ask...); err == nil {
		return turnNote{Exact: empty}
	}
	if _, err := g.run(ctx, ask[1:]...); err != nil {
		return turnNote{Why: whyUnknown}
	}
	return turnNote{Why: whyOldGit}
}

// filters tells whether Git is told to pass any of the files through a filter.
func (g gitDir) filters(ctx context.Context) (bool, error) {
	some, _, err := g.read(ctx, 1, "ls-files", "-co", "--exclude-standard", "--", ":(exclude,attr:!filter)", ":(exclude,attr:-filter)")
	return len(some) > 0, err
}

// beginning is what the owner and the conversation have in common. The repository
// keeps it under one name for as long as there is the copy.
type beginning struct {
	kind   string
	start  string // the snapshot the copy was made from
	given  string // the same with what the owner has got since, just as the copy had it then
	before string // that before he got something the last time

	// What he had himself, by file, when it was put together with what the copy has:
	// given has it as well, and there is nothing in it he got from the copy.
	met map[string]string
}

func (rec WorktreeRecord) beginning(ctx context.Context) (b beginning, err error) {
	repo := gitDir{root: rec.RepoRoot}
	b.met = map[string]string{}
	said, _ := repo.run(ctx, "log", "-1", "--format=%H%n%s%n%P%n%b", refOfCopy(rec.WorktreePath), "--")
	if said == "" {
		b.kind = olderCopy
		b.start, err = gitDir{root: rec.WorktreePath}.run(ctx, "merge-base", cmp.Or(repo.head(ctx), "HEAD"), "HEAD")
		b.given = b.start
		return b, err
	}
	of := strings.SplitN(said+"\n\n\n", "\n", 4)
	b.start, b.given, b.kind = of[0], of[0], of[1]
	if kind, some := strings.CutSuffix(b.kind, givenSome); some {
		onto := append(strings.Fields(of[2]), "")
		b.kind, b.start, b.before = kind, onto[0], onto[1]
		if of[3] = strings.TrimSpace(of[3]); of[3] != "" {
			err = json.Unmarshal([]byte(of[3]), &b.met)
		}
	}
	return b, err
}

// gives has the repository keep that the owner has got something of a copy: a tree of
// from, which may have it outside of the repository so far.
func (rec WorktreeRecord) gives(ctx context.Context, b beginning, from gitDir, tree, before string) error {
	met, err := json.Marshal(b.met)
	if err != nil {
		return err
	}
	given, err := from.commit(ctx, tree, b.kind+givenSome+"\n\n"+string(met), b.start, before)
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
		undone[f.Path] = true
	}
	before, err := repo.changed(ctx, b.given, cmp.Or(b.before, b.start))
	if err != nil {
		return true, err
	}
	tree, err := repo.with(ctx, b.given, slices.DeleteFunc(before, func(c Change) bool { return !undone[c.Path] }), is)
	if err != nil {
		return true, err
	}
	// Keep earlier returns reachable: an old staged version may still be
	// in the copy even after its deletion was put back.
	return true, rec.gives(ctx, b, repo, tree, b.before)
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
	work := s.work(func(p *piece) bool { return !p.in && p.why != draftOnly })
	out.Whole, out.Dirty = true, len(s.left()) > 0
	out.Clash, out.Why = s.clash()
	all, both, less := s.going()
	out.Goes, out.Both, out.Less, out.Merged = len(all), both, less, s.merged()
	out.Key = s.key()
	out.Ignored, out.IgnoredKey = s.ignored, s.own.keyOf(s.ignored)
	from, err := s.base, error(nil)
	if s.given != s.start || s.base != s.start {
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
		if of(p) {
			work = append(work, p.Change)
		}
	}
	return work
}

// describeCopy only supplies evidence for a receipt. The file comparison and
// the safeguards for applying or deleting a copy work even without this evidence.
func (s *standing) describeCopy(ctx context.Context, out *WorktreeDiff) {
	if !out.Dirty || !s.exact || len(s.inside) > 0 || s.head == "" {
		return
	}
	if s.head == s.original || s.head == s.base {
		out.CopyState = "modified"
		return
	}
	if out.AheadCommits == 0 {
		return
	}

	// The copy began with the owner's unfinished work. Ignore only the
	// unchanged part of that work. A later edit can even undo a commit
	// entirely on one path, so checking the listed paths alone is not enough.
	loose, err := s.own.changed(ctx, s.head, s.tree)
	if err == nil && len(loose) > 0 {
		loose, err = s.inherited(ctx, loose)
	}
	if err != nil {
		return
	}
	if len(loose) > 0 || slices.ContainsFunc(s.pieces, func(p *piece) bool { return p.why == indexOnly }) {
		out.CopyState = "mixed"
		return
	}

	// A change to an inherited file can be a return to HEAD rather than
	// something this commit did. Match the old and new entries, modes included.
	from := s.base
	if from == s.start {
		from = s.original
	}
	changed, err := s.own.changed(ctx, from, s.head)
	if err != nil || len(changed) != len(s.pieces) || len(s.ignored) > 0 || s.own.unfinished(ctx) != "" {
		return
	}
	saved := make(map[string]Change, len(changed))
	for _, c := range changed {
		saved[c.Path] = c
	}
	for _, p := range s.pieces {
		if p.why == submodule || p.why == renamed || saved[p.Path] != p.Change {
			return
		}
	}
	// s.own uses a temporary index. Check the real one too, and decline
	// to bind an older preview if HEAD moved while we were reading it.
	g := gitDir{root: s.own.root, env: []string{"GIT_NO_REPLACE_OBJECTS=1"}}
	if _, err := g.run(ctx, "diff-index", "--cached", "--quiet", "--ignore-submodules=none", s.head, "--"); err != nil || g.head(ctx) != s.head {
		return
	}
	out.CopyState, out.CopyCommit = "committed", s.head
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
		return rec, inUseError{say.Errorf("这条对话还在做，先停下它")}
	case rec.WorktreePath == "":
		return rec, say.Errorf("这条对话没有自己的副本了")
	}
	rec.JournalPath, rec.Node = filepath.Join(d.cfg.NodeDir, "journal.db"), d.cfg.NodeName
	return rec, nil
}

var missingCopy = say.Later("找不到这条对话原来的副本，这一轮没有开始，也没有改你的目录。请先恢复副本，或核对改动后重新选择工作目录。")

// ownCopy is the one a conversation works in, if it has one, and what became of
// its files since its last turn.
func (d *Daemon) ownCopy(ctx context.Context, sid domain.SessionID, expected string) (rec WorktreeRecord, since string, err error) {
	err = d.journal.db.QueryRowContext(ctx, `SELECT what FROM files_since WHERE session_id=?`, string(sid)).Scan(&since)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return rec, "", err
	}
	rec, err = d.journal.worktree(ctx, sid)
	// A missing directory is not permission to switch back to the original.
	// Only an explicit merge or discard can leave an older dispatch pointing
	// at a copy we no longer have.
	if errors.Is(err, sql.ErrNoRows) {
		if expected != "" && since != copyBack && since != copyDropped {
			return WorktreeRecord{}, since, say.Errorf(missingCopy)
		}
		return WorktreeRecord{}, since, nil
	}
	if err == nil && (!isOwnDir(rec.WorktreePath) || expected != "" && expected != rec.WorktreePath) {
		return WorktreeRecord{}, since, say.Errorf(missingCopy)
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

// apart leaves out what is the owner's of the directories open to an executor: in
// a copy it is to work there and nowhere in his.
func (rec WorktreeRecord) apart(ctx context.Context, scopes []string) ([]string, *protocol.OwnCopy) {
	scopes = slices.DeleteFunc(scopes, func(dir string) bool { return inside(rec.RepoRoot, dir) != "" })
	own := &protocol.OwnCopy{Dir: rec.WorktreePath, Of: rec.RepoRoot}
	index, err := gitDir{root: rec.WorktreePath}.run(ctx, "rev-parse", "--path-format=absolute", "--git-path", "index")
	copies := filepath.Join(rec.RepoRoot, ".git", "worktrees")
	if at := inside(copies, index); err == nil && filepath.Base(at) == "index" && strings.Count(at, "/") == 1 {
		own.Index = filepath.Join(copies, at)
	}
	return append(scopes, rec.WorktreePath), own
}

// tellChecked is for who works in a copy of the checkout the device may check: the owner
// has no need to.
func (d *Daemon) tellChecked(own WorktreeRecord) string {
	if g := d.grant; g == nil || g.Checkout != own.RepoRoot || g.Verification == "" {
		return ""
	}
	return "放回去以后由 Alex 在设备上检查，不要让用户自己去跑测试。"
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
	case owners != "" && p.FromCommit:
		said = append(said, fmt.Sprintf("[工作目录] 你在一份副本里：%s。副本从最近一次提交开始，不含原目录 %s 里的未提交改动。之前的路径和文件内容可能已变，先核对，只能改副本。用户可在代码改动里点「%s」。", dir, owners, say.T("应用到原目录")))
	case owners != "" && p.CopyGoesBack:
		said = append(said, fmt.Sprintf("[工作目录] 你在一份副本里：%s。用户选的目录是 %s。副本从那个目录当时的样子开始，包括没提交的改动，里面可能有别的对话做到一半的东西，不是你改的不要动。只改副本，不要动用户的目录。本轮普通未提交文件由 Alex 放进用户的目录，无需催用户说「%s」。如果已在副本里提交，按 Git 流程交付，除非用户明确要求，否则不会再复制文件。答案里说改了什么就行，不要说还没有放回去，也不要让用户去放。没跑过测试就如实说没跑过。", dir, owners, say.T("放回去")))
	case owners != "":
		said = append(said, fmt.Sprintf("[工作目录] 你在一份副本里：%s。用户选的目录是 %s，你的改动还没有到那里。副本可能带有别人的未提交改动，里面可能有别的对话做到一半的东西，不是你改的不要动。只处理本次工作，只改副本，不要动用户的目录。Git 提交、合入和发布都不需要先把文件应用到原目录。按用户授权和项目流程交付，分别核对提交和上线结果。改了文件就如实说明副本和原目录的状态，不要说已经改好了用户的目录，也不要催用户操作。没跑过测试就如实说没跑过。要放回去，用户说一声就行，也可以在对话中点「%s」。只有用户明确要求把文件应用到原目录时，才用 alex_owner_request 的 put_back。需要合并文件时也只在副本里合好，由设备应用。", dir, owners, say.T("应用到原目录")))
	case since == copyBack:
		said = append(said, fmt.Sprintf("[工作目录] 你之前那份副本里的改动已经放回用户的目录，副本删了。从现在起直接在用户的目录里做：%s。先看文件现在的样子，再接着做。", dir))
	case since == copyDropped:
		said = append(said, fmt.Sprintf("[工作目录] 用户没有要你之前那份副本，已经删了，只在副本里的改动也没有了。从现在起直接在用户的目录里做：%s。先看文件现在的样子，再接着做。", dir))
	case (p.CWD == "" || p.CWD == ".") && p.ResumeRef == "" && p.PermissionMode != domain.PermPlan:
		said = append(said, fmt.Sprintf("[工作目录] 用户没有选目录，你从 %s 开始。这里没有副本。改了哪个目录里的文件，就在答案里写出那个目录的完整路径。", dir))
	case p.ResumeRef == "" && p.PermissionMode != domain.PermPlan:
		said = append(said, "[工作目录] 直写原目录，没有副本。若要副本，写入前先调 alex_owner_request(work_in_copy)。")
	}
	return strings.Join(said, "\n")
}
