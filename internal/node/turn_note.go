package node

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/gob"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

// began belongs to the turn that runs, ended to the changes on show.
const notesSchema = `
CREATE TABLE IF NOT EXISTS turn_notes (
	session_id TEXT PRIMARY KEY,
	began BLOB,
	shared INTEGER NOT NULL DEFAULT 0,
	ended BLOB
);
CREATE TABLE IF NOT EXISTS turn_places (
	session_id TEXT PRIMARY KEY,
	dir TEXT NOT NULL,    -- where a turn that runs may change files
	pid INTEGER NOT NULL  -- the device program it runs in
);`

// turnNote is what an undo must know about a turn and Git does not keep.
type turnNote struct {
	PreviewRepo string                 // original repository of a verified full-access turn, for viewing its diff only
	Of          string                 // the snapshot it goes with
	At          string                 // the commit the owner was at when the turn began
	Why         why                    // the turn cannot be undone
	Exact       string                 // an empty tree, if the snapshots hold the files byte for byte
	Modes       map[string]fs.FileMode // before the turn, where they are not 0644 and, for directories, 0755
	Ignored     []string               // files, and directories with all that is in them, Git did not look at
	Dirs        []string               // directories with no file Git would keep
	Left        map[string]fs.FileMode // as Modes, of the changed files after the turn
	Theirs      []Change               // what the owner had made of his files when it began, if some did not go back, see theirs
	Met         bool                   // the turn has put some of them together with its own
}

type why string

const (
	whyLate     why = "late"
	whyShared   why = "shared"
	whyInside   why = "inside"
	whyRewrites why = "rewrites"
	whyOldGit   why = "old git"
	whyOldAlex  why = "old alex"
	whyUnknown  why = "unknown"
	whyPartly   why = "partly"
	whyRebase   why = "rebase"
	whyMerge    why = "merge"
	whyPick     why = "cherry-pick"
	whyRevert   why = "revert"
	whyUnmerged why = "unmerged"
)

// halfway names what Git can be in the middle of.
var halfway = map[why]string{
	whyMerge:    say.Later("合并"),
	whyRebase:   say.Later("变基"),
	whyPick:     say.Later("cherry-pick"),
	whyRevert:   say.Later("还原提交"),
	whyUnmerged: say.Later("解决冲突"),
}

// special says what keeps a repository from being gone back in, or worked on in a copy.
var special = map[why]string{
	whyPartly:   say.Later("只检出或只下载了一部分文件（稀疏检出、部分克隆）"),
	whyRewrites: say.Later("存取文件时会改写内容（Git LFS 或别的过滤器）"),
	whyInside:   say.Later("里面有检出的子模块"),
}

// special looks for that. It is asked before a turn, and before there is a copy.
func (g gitDir) special(ctx context.Context) (why, error) {
	filters, err := g.filters(ctx)
	repos, e := g.repositories(ctx)
	switch {
	case g.partly(ctx):
		return whyPartly, nil
	case errors.Join(err, e) != nil:
		return "", errors.Join(err, e)
	case filters || g.ruled(ctx):
		return whyRewrites, nil
	case len(repos) > 0:
		return whyInside, nil
	}
	return "", nil
}

func (n turnNote) refusal() error {
	if said := special[n.Why]; said != "" {
		return say.Errorf("这个仓库%s，撤不了，请自己用 git", say.T(said))
	}
	switch n.Why {
	case "":
		return nil
	case whyLate:
		return say.Errorf("这一轮结束时的样子没能当场记下（设备断开过，或者文件太多来不及），后来的改动分不清是谁的，所以不能自动撤销")
	case whyShared:
		return say.Errorf("这一轮进行时，别的对话也在这个目录里做事，分不清是谁改的，所以不能自动撤销")
	case whyOldGit:
		return say.Errorf("这台设备的 Git 太旧，记不下原样的文件，不能自动撤销")
	case whyOldAlex:
		return say.Errorf("这一轮没有留下撤销要用的记录，不能自动撤销")
	case whyUnknown:
		return say.Errorf("这一轮前后的样子没有记全，不能自动撤销")
	}
	return say.Errorf("这一轮开始或结束时，仓库正%s到一半，不能自动撤销", say.T(halfway[n.Why]))
}

// midwayMarks are the files Git leaves while it is in the middle of something.
var midwayMarks = []struct {
	name string
	why
}{{"rebase-merge", whyRebase}, {"rebase-apply", whyRebase}, {"MERGE_HEAD", whyMerge}, {"CHERRY_PICK_HEAD", whyPick}, {"REVERT_HEAD", whyRevert}}

// seen is the index of the last look a turn took at a checkout byte for byte, next to
// the owner's. It spares the next turn reading the files that are still the same. The
// owner's own index cannot: it goes by what Git made of line ends when he staged them.
const seen = "alex-seen"

const clockTick = 50 * time.Millisecond // more than the times of files can be behind the clock

// recall begins the index with that one, and remember keeps it for the next turn. Both
// are for a look byte for byte only: what Git makes of the files can be another thing by
// then. Without it a turn takes longer and finds the same.
//
// Git knows a changed file by its size and its times, in whole seconds. So an index is
// kept only if the last change of its files was over before the second in which the look
// began: whatever is changed later then has a later time, which no program can set back.
func (g gitDir) recall(ctx context.Context) {
	if last, err := g.place(ctx, seen); err == nil {
		_ = copyIndex(last, g.index)
	}
}

func (g gitDir) remember(ctx context.Context, began, changed time.Time) {
	kept, err := g.place(ctx, seen)
	if err != nil || changed.Unix() >= began.Add(-clockTick).Unix() {
		return
	}
	mine := kept + "-" + filepath.Base(g.index) // another conversation may begin here just now
	if err := copyIndex(g.index, mine); err == nil {
		_ = os.Rename(mine, kept)
	}
}

// placed asks at once where Git keeps what a turn has to know of. That stays the same
// while it begins; what is there is looked at each time.
func (g gitDir) placed(ctx context.Context) gitDir {
	if g.places != nil {
		return g
	}
	names := []string{"index", "info/attributes", seen}
	for _, m := range midwayMarks {
		names = append(names, m.name)
	}
	args := []string{"rev-parse", "--path-format=absolute"}
	for _, name := range names {
		args = append(args, "--git-path", name)
	}
	said, err := gitDir{root: g.root}.run(ctx, args...)
	if at := strings.Split(said, "\n"); err == nil && len(at) == len(names) { // not if there is a line break in one
		g.places = map[string]string{}
		for i, name := range names {
			g.places[name] = at[i]
		}
	}
	return g
}

// place is where Git keeps something of the owner's: no other index is spoken of.
func (g gitDir) place(ctx context.Context, name string) (string, error) {
	if at := g.places[name]; at != "" {
		return at, nil
	}
	return gitDir{root: g.root}.run(ctx, "rev-parse", "--path-format=absolute", "--git-path", name)
}

// unfinished tells what Git is in the middle of here.
func (g gitDir) unfinished(ctx context.Context) why {
	g = g.placed(ctx)
	for _, m := range midwayMarks {
		at, err := g.place(ctx, m.name)
		if err != nil {
			return whyUnknown
		} else if _, err := os.Lstat(at); err == nil {
			return m.why
		}
	}
	if open, err := (gitDir{root: g.root}).run(ctx, "ls-files", "-u"); err != nil || open != "" {
		return whyUnmerged
	}
	return ""
}

// midway is unfinished in words. It fails where that cannot be told.
func (g gitDir) midway(ctx context.Context) (string, error) {
	now := g.unfinished(ctx)
	if now == "" {
		return "", nil
	} else if halfway[now] == "" {
		return "", say.Errorf("看不出仓库现在是什么状态，没有动手")
	}
	return say.T(halfway[now]), nil
}

// asTheyAre looks at files byte for byte, whatever Git is told to make of them
// on the way in. Where that cannot be had, the look is an ordinary one.
func asTheyAre(ctx context.Context, root string) (gitDir, turnNote) {
	g := gitDir{root: root}.placed(ctx)
	why, err := g.special(ctx)
	if err != nil {
		return g, turnNote{Why: whyUnknown}
	} else if why != "" {
		return g, turnNote{Why: why}
	}
	n, places := lookAt(ctx, root), g.places
	g = n.dir(root)
	g.places = places
	return g, n
}

// dir looks at the files the way the snapshots of the turn did.
func (n turnNote) dir(root string) gitDir {
	g := gitDir{root: root}
	if n.Exact != "" {
		for _, set := range []string{"core.autocrlf=false", "core.safecrlf=false", "core.attributesFile=/dev/null", "core.fileMode=true", "core.symlinks=true", "core.checkStat=default", "core.ignoreStat=false", "core.trustctime=true", "core.splitIndex=false"} {
			g.flags = append(g.flags, "-c", set)
		}
		g.env = []string{"GIT_ATTR_SOURCE=" + n.Exact, "GIT_ATTR_NOSYSTEM=1", "GIT_NO_REPLACE_OBJECTS=1"}
	}
	return g
}

// staged keeps what is in the owner's index, on top of the commit he is at.
func (g gitDir) staged(ctx context.Context, at string) (string, error) {
	tree, err := g.indexTree(ctx)
	if err != nil {
		return "", err
	}
	return g.commit(ctx, tree, "alex index", at)
}

// indexTree is the tree of what the owner has staged. Git notes in the index that
// it wrote that tree, so it gets a copy of his.
func (g gitDir) indexTree(ctx context.Context) (string, error) {
	own, err := g.place(ctx, "index")
	if err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp("", "alex-index-*")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	if err := copyIndex(own, filepath.Join(tmp, "index")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	g.index = filepath.Join(tmp, "index")
	return g.run(ctx, "write-tree", "--missing-ok")
}

// look takes down what the snapshot in the index of g leaves out, and tells when the
// last of its files has changed.
func (n *turnNote) look(ctx context.Context, g gitDir) (last time.Time, err error) {
	files, err := g.list(ctx, "ls-files", "-s", "-z")
	if err != nil {
		return last, err
	}
	n.Modes = map[string]fs.FileMode{}
	seen := map[string]bool{".": true}
	for _, line := range files {
		about, name, _ := strings.Cut(line, "\t")
		mode, _, _ := strings.Cut(about, " ")
		if mode != gitlink {
			changed, err := n.mode(n.Modes, g.root, name, defaultModes[mode])
			if err != nil {
				return last, err
			} else if changed.After(last) {
				last = changed
			}
		}
		for dir := path.Dir(name); !seen[dir]; dir = path.Dir(dir) {
			seen[dir] = true
			if _, err := n.mode(n.Modes, g.root, dir+"/", 0o755); err != nil {
				return last, err
			}
		}
	}
	if n.Dirs, err = g.list(ctx, "ls-files", "-o", "--exclude-standard", "--directory", "-z"); err != nil {
		return last, err
	}
	n.Ignored, err = g.ignored(ctx)
	return last, err
}

// ignored lists the files Git does not look at. One that is a directory ends
// with a slash and stands for all that is in it.
func (g gitDir) ignored(ctx context.Context) (names []string, err error) {
	states, err := g.list(ctx, "status", "--porcelain", "-z", "--no-renames", "--ignore-submodules=all", "--ignored=matching", "-uall")
	for _, s := range states {
		if name, ok := strings.CutPrefix(s, "!! "); ok {
			names = append(names, name)
		}
	}
	return names, err
}

func (*turnNote) mode(into map[string]fs.FileMode, root, name string, plain fs.FileMode) (changed time.Time, err error) {
	info, err := os.Lstat(filepath.Join(root, name))
	if errors.Is(err, os.ErrNotExist) {
		return changed, nil
	} else if err != nil {
		return changed, err
	}
	if info.Mode()&fs.ModeSymlink == 0 && permissions(info) != plain {
		into[name] = permissions(info)
	}
	return changedAt(info), nil
}

func permissions(info fs.FileInfo) fs.FileMode {
	return info.Mode() & (fs.ModePerm | fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky)
}

// links lists the repositories in the index.
func (g gitDir) links(ctx context.Context) (names []string, err error) {
	files, err := g.list(ctx, "ls-files", "-s", "-z")
	for _, line := range files {
		if about, name, _ := strings.Cut(line, "\t"); strings.HasPrefix(about, gitlink) {
			names = append(names, name)
		}
	}
	return names, err
}

// leave completes the note once the turn is over.
func (n *turnNote) leave(ctx context.Context, g gitDir, c turnChanges) error {
	changed, err := g.changed(ctx, c.before, c.after)
	if err != nil {
		return err
	}
	n.Left = map[string]fs.FileMode{}
	for _, f := range changed {
		if f.Is.Blob != "" {
			if _, err := n.mode(n.Left, g.root, f.Path, defaultModes[f.Is.Mode]); err != nil {
				return err
			}
		}
	}
	return nil
}

// within tells whether a directory is another one or somewhere in it, whatever
// names they go by.
func within(dir, other string) bool {
	top, err := os.Stat(other)
	if err != nil {
		return false
	}
	if to, err := filepath.EvalSymlinks(dir); err == nil {
		dir = to
	}
	for {
		if info, err := os.Stat(dir); err == nil && os.SameFile(info, top) {
			return true
		}
		up := filepath.Dir(dir)
		if up == dir {
			return false
		}
		dir = up
	}
}

// atWork finds the conversations whose turn may change files in a directory,
// around it or further down in it.
func atWork(ctx context.Context, db *sql.DB, dir string) (found []domain.SessionID, err error) {
	rows, err := db.QueryContext(ctx, `SELECT session_id, dir, pid FROM turn_places`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var sid domain.SessionID
		var place string
		var pid int
		if err := rows.Scan(&sid, &place, &pid); err != nil {
			return nil, err
		}
		if !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) && (within(place, dir) || within(dir, place)) {
			found = append(found, sid)
		}
	}
	return found, rows.Err()
}

func (d *Daemon) others(ctx context.Context, sid domain.SessionID, dir string) ([]domain.SessionID, error) {
	found, err := atWork(ctx, d.journal.db, dir)
	return slices.DeleteFunc(found, func(other domain.SessionID) bool { return other == sid }), err
}

// arrive notes where a turn is about to work, and marks all that work on the
// same files at the same time: nobody can tell afterwards who changed what. It
// forgets who worked along with the turn before. Each leaves its own note before
// it looks for others, so that of two at least one sees the other.
func (d *Daemon) arrive(ctx context.Context, sid domain.SessionID, dir string) error {
	if _, err := d.journal.db.ExecContext(ctx, `UPDATE turn_notes SET shared=0 WHERE session_id=?`, string(sid)); err != nil {
		return err
	}
	if _, err := d.journal.db.ExecContext(ctx, `INSERT OR REPLACE INTO turn_places(session_id, dir, pid) VALUES(?, ?, ?)`, string(sid), dir, os.Getpid()); err != nil {
		return err
	}
	found, err := d.others(ctx, sid, dir)
	if err != nil || len(found) == 0 {
		return err
	}
	ids, _ := json.Marshal(append(found, sid))
	_, err = d.journal.db.ExecContext(ctx, `INSERT INTO turn_notes(session_id, shared) SELECT value, 1 FROM json_each(?) WHERE true
		ON CONFLICT(session_id) DO UPDATE SET shared=1`, string(ids))
	return err
}

// leaves is for a turn that is over, or for all of them when the device starts.
func (d *Daemon) leaves(ctx context.Context, sid domain.SessionID) {
	if _, err := d.journal.db.ExecContext(context.WithoutCancel(ctx), `DELETE FROM turn_places WHERE ? IN ('', session_id)`, string(sid)); err != nil {
		Log.Printf("%q still takes %q for a turn at work: %v", d.cfg.NodeName, sid, err)
	}
}

func encoded(n turnNote) ([]byte, error) {
	var b bytes.Buffer
	err := gob.NewEncoder(&b).Encode(n)
	return b.Bytes(), err
}

// A turn with no changes leaves began intact and clears the running key.
func (j *Journal) previewedCopy(ctx context.Context, sid domain.SessionID, root string) bool {
	var began []byte
	if err := j.db.QueryRowContext(ctx, `SELECT began FROM turn_notes WHERE session_id=?`, string(sid)).Scan(&began); err != nil {
		return false
	}
	var n struct{ Of, PreviewRepo string }
	return gob.NewDecoder(bytes.NewReader(began)).Decode(&n) == nil && n.Of != "" && n.PreviewRepo == root
}

// note finds what goes with a snapshot. An older program has left nothing.
func (j *Journal) note(ctx context.Context, sid domain.SessionID, of string) (turnNote, error) {
	var began, ended []byte
	var shared bool
	err := j.db.QueryRowContext(ctx, `SELECT began, shared, ended FROM turn_notes WHERE session_id=?`, string(sid)).Scan(&began, &shared, &ended)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return turnNote{}, err
	}
	for i, b := range [][]byte{began, ended} {
		var n turnNote
		if len(b) > 0 && gob.NewDecoder(bytes.NewReader(b)).Decode(&n) == nil && n.Of == of {
			if i == 0 && shared && n.Why == "" {
				n.Why = whyShared
			}
			return n, nil
		}
	}
	return turnNote{Of: of, Why: whyOldAlex}, nil
}

func (j *Journal) began(ctx context.Context, sid domain.SessionID, root string, n turnNote) error {
	b, err := encoded(n)
	if err != nil {
		return err
	}
	if _, err = j.db.ExecContext(ctx, `INSERT INTO turn_notes(session_id, began) VALUES(?, ?)
		ON CONFLICT(session_id) DO UPDATE SET began=excluded.began`, string(sid), b); err != nil {
		return err
	}
	_, err = j.db.ExecContext(ctx, `INSERT INTO turn_changes(session_id, root, running) VALUES(?, ?, ?)
		ON CONFLICT(session_id) DO UPDATE SET running=excluded.running, root=excluded.root,
		 before_commit=CASE WHEN root=excluded.root THEN before_commit ELSE '' END`, string(sid), root, n.Of)
	return err
}

// ended leaves what the next turn may have noted meanwhile.
func (j *Journal) ended(ctx context.Context, sid domain.SessionID, was, c turnChanges, n turnNote) error {
	if n.Of == c.after && c.after != was.after {
		if err := j.keep(ctx, sid, n); err != nil {
			return err
		}
	}
	_, err := j.db.ExecContext(ctx, `UPDATE turn_changes SET before_commit=?, after_commit=?, running='' WHERE session_id=? AND running=?`, c.before, c.after, string(sid), was.running)
	return err
}

func (j *Journal) keep(ctx context.Context, sid domain.SessionID, n turnNote) error {
	b, err := encoded(n)
	if err == nil {
		_, err = j.db.ExecContext(ctx, `INSERT INTO turn_notes(session_id, ended) VALUES(?, ?)
			ON CONFLICT(session_id) DO UPDATE SET ended=excluded.ended`, string(sid), b)
	}
	return err
}
