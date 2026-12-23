package node

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/gob"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"runtime"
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
	ended BLOB,
	undoing INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS turn_places (
	session_id TEXT PRIMARY KEY,
	dir TEXT NOT NULL,    -- where a turn that runs may change files
	pid INTEGER NOT NULL  -- the device program it runs in
);`

// turnNote is what an undo must know about a turn and Git does not keep.
type turnNote struct {
	Of      string                 // the snapshot it goes with
	Why     why                    // the turn cannot be undone
	Began   time.Time              // by then all was taken down, and the turn had not done anything
	Exact   string                 // an empty tree, if the snapshots hold the files byte for byte
	Names   []string               // how names work on this disk, as settings for Git
	Modes   map[string]fs.FileMode // before the turn, where they are not 0644 and, for directories, 0755
	Ignored []string               // files, and directories with all that is in them, Git did not look at
	Dirs    []string               // directories with no file Git would keep
	Rules   []byte                 // what the owner has Git ignore besides the .gitignore files
	Inside  map[string]string      // repositories within this one
	Left    map[string]fs.FileMode // as Modes, of the changed files after the turn
	Known   []string               // new names of files that were in the snapshot before the turn
	Undo    *undoState             // under way, or only the index is left to do
}

type why string

const (
	whyLate     why = "late"
	whyShared   why = "shared"
	whyInside   why = "inside"
	whyRewrites why = "rewrites"
	whyOldGit   why = "old git"
	whyOldAlex  why = "old alex"
	whyDisk     why = "disk"
	whyUnknown  why = "unknown"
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

func (n turnNote) refusal() error {
	switch n.Why {
	case "":
		return nil
	case whyLate:
		return say.Errorf("这一轮结束时的样子没能当场记下（设备断开过，或者文件太多来不及），后来的改动分不清是谁的，所以不能自动撤销")
	case whyShared:
		return say.Errorf("这一轮进行时，别的对话也在这个目录里做事，分不清是谁改的，所以不能自动撤销")
	case whyInside:
		return say.Errorf("这一轮动了里面的子模块，不能自动撤销")
	case whyRewrites:
		return say.Errorf("这个仓库存取文件时会改写内容（例如 Git LFS），没有原样的记录，不能自动撤销")
	case whyOldGit:
		return say.Errorf("这台设备的 Git 太旧，记不下原样的文件，不能自动撤销")
	case whyOldAlex:
		return say.Errorf("这一轮没有留下撤销要用的记录，不能自动撤销")
	case whyDisk:
		return say.Errorf("这块盘的格式（例如 ExFAT、FAT）没法放心地给文件改名，不能自动撤销")
	case whyUnknown:
		return say.Errorf("这一轮前后的样子没有记全，不能自动撤销")
	}
	return say.Errorf("这一轮开始或结束时，仓库正%s到一半，不能自动撤销", say.T(halfway[n.Why]))
}

// unfinished tells what Git is in the middle of here.
func (g gitDir) unfinished(ctx context.Context) why {
	g = gitDir{root: g.root}
	args := []string{"rev-parse", "--path-format=absolute"}
	marks := []struct {
		name string
		why
	}{{"rebase-merge", whyRebase}, {"rebase-apply", whyRebase}, {"MERGE_HEAD", whyMerge}, {"CHERRY_PICK_HEAD", whyPick}, {"REVERT_HEAD", whyRevert}}
	for _, m := range marks {
		args = append(args, "--git-path", m.name)
	}
	paths, err := g.run(ctx, args...)
	if err != nil {
		return whyUnknown
	}
	for i, path := range strings.Split(paths, "\n") {
		if _, err := os.Lstat(path); err == nil {
			return marks[i].why
		}
	}
	if open, err := g.run(ctx, "ls-files", "-u"); err != nil || open != "" {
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
	g := gitDir{root: root}
	empty, err := g.run(ctx, "hash-object", "-t", "tree", "/dev/null")
	if err != nil {
		return g, turnNote{Why: whyUnknown}
	}
	if _, err := g.run(ctx, "--attr-source="+empty, "version"); err != nil {
		return g, turnNote{Why: whyOldGit}
	}
	filtered, clipped, err := g.read(ctx, 1, "ls-files", "-co", "--exclude-standard", "--", ":(exclude,attr:!filter)", ":(exclude,attr:-filter)")
	rules, e := g.run(ctx, "rev-parse", "--path-format=absolute", "--git-path", "info/attributes")
	own, _ := os.ReadFile(rules)
	if err != nil || e != nil || clipped || len(filtered) > 0 || len(bytes.TrimSpace(own)) > 0 {
		return g, turnNote{Why: whyRewrites}
	}
	names, err := g.names(ctx)
	if err != nil {
		Log.Printf("cannot tell how names work in %s: %v", root, err)
		return g, turnNote{Why: whyUnknown}
	}
	if err := g.steady(ctx); err != nil {
		Log.Printf("the disk of %s is not fit to undo anything on: %v", root, err)
		return g, turnNote{Why: whyDisk}
	}
	n := turnNote{Exact: empty, Names: names}
	return n.dir(root), n
}

// steady fails on a disk where a file cannot get another name without the risk
// of taking the place of one, or cannot be told by its number afterwards. On
// some that is so for empty ones only.
func (g gitDir) steady(ctx context.Context) error {
	dir, err := g.run(ctx, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return err
	}
	try, err := os.CreateTemp(dir, "alex-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(try.Name()) }()
	was, err := os.Stat(try.Name())
	name := try.Name() + "-"
	if err = errors.Join(err, try.Close(), rename(try.Name(), name)); err != nil {
		return err
	}
	defer func() { _ = os.Remove(name) }()
	now, err := os.Stat(name)
	if err == nil && !os.SameFile(was, now) {
		err = errors.New("another name makes it another file")
	}
	return err
}

// names finds out when two names are one file on this disk. What the repository
// says of it may come from another one, and then Git takes one file for two.
func (g gitDir) names(ctx context.Context) ([]string, error) {
	fold, err := oneFile(filepath.Join(g.root, ".git"), filepath.Join(g.root, ".GIT"))
	if err != nil {
		return nil, err
	}
	set := []string{"-c", fmt.Sprint("core.ignoreCase=", fold)}
	if runtime.GOOS != "darwin" {
		return set, nil
	}
	dir, err := g.run(ctx, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return nil, err
	}
	here, err := os.Stat(g.root)
	there, e := os.Stat(dir)
	if err := errors.Join(err, e); err != nil {
		return nil, err
	} else if markOf(here).Dev != markOf(there).Dev {
		return nil, errors.New("the repository is on another disk")
	}
	try, err := os.CreateTemp(dir, "alex-\u00e9-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.Remove(try.Name()) }()
	compose, err := oneFile(try.Name(), filepath.Join(dir, strings.Replace(filepath.Base(try.Name()), "\u00e9", "e\u0301", 1)))
	return append(set, "-c", fmt.Sprint("core.precomposeUnicode=", compose)), errors.Join(err, try.Close())
}

// oneFile tells whether a second name leads to the file of the first.
func oneFile(name, other string) (bool, error) {
	a, err := os.Stat(name)
	if err != nil {
		return false, err
	}
	b, err := os.Stat(other)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil && os.SameFile(a, b), err
}

// dir looks at the files the way the snapshots of the turn did.
func (n turnNote) dir(root string) gitDir {
	g := gitDir{root: root}
	if n.Exact != "" {
		for _, set := range []string{"core.autocrlf=false", "core.safecrlf=false", "core.attributesFile=/dev/null", "core.fileMode=true", "core.symlinks=true", "core.checkStat=default", "core.trustctime=true", "core.splitIndex=false"} {
			g.flags = append(g.flags, "-c", set)
		}
		g.flags = append(g.flags, n.Names...)
		g.env = []string{"GIT_ATTR_SOURCE=" + n.Exact, "GIT_ATTR_NOSYSTEM=1", "GIT_NO_REPLACE_OBJECTS=1"}
	}
	return g
}

// staged keeps what is in the owner's index, on top of the commit he is at.
func (g gitDir) staged(ctx context.Context) (string, error) {
	own, err := gitDir{root: g.root}.run(ctx, "rev-parse", "--path-format=absolute", "--git-path", "index")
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
	tree, err := g.run(ctx, "write-tree", "--missing-ok")
	if err != nil {
		return "", err
	}
	return g.commit(ctx, tree, "alex index", g.head(ctx))
}

// look takes down what the snapshot in the index of g leaves out. known are the
// numbers of the files in it.
func (n *turnNote) look(ctx context.Context, g gitDir) (known map[uint64]bool, err error) {
	files, err := g.list(ctx, "ls-files", "-s", "-z")
	if err != nil {
		return nil, err
	}
	known = map[uint64]bool{}
	n.Modes = map[string]fs.FileMode{}
	seen := map[string]bool{".": true}
	var repos []string
	for _, line := range files {
		about, name, _ := strings.Cut(line, "\t")
		mode, _, _ := strings.Cut(about, " ")
		if mode == gitlink {
			repos = append(repos, name)
		} else if file, err := n.mode(n.Modes, g.root, name, defaultModes[mode]); err != nil {
			return nil, err
		} else if file != nil {
			known[markOf(file).Ino] = true
		}
		for dir := path.Dir(name); !seen[dir]; dir = path.Dir(dir) {
			seen[dir] = true
			if _, err := n.mode(n.Modes, g.root, dir+"/", 0o755); err != nil {
				return nil, err
			}
		}
	}
	if n.Inside, err = inside(ctx, g.root, repos); err != nil {
		return nil, err
	}
	if n.Dirs, err = g.list(ctx, "ls-files", "-o", "--exclude-standard", "--directory", "-z"); err != nil {
		return nil, err
	}
	if n.Ignored, err = g.ignored(ctx); err != nil {
		return nil, err
	}
	n.Rules, err = g.rules(ctx)
	return known, err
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

func (*turnNote) mode(into map[string]fs.FileMode, root, name string, plain fs.FileMode) (fs.FileInfo, error) {
	info, err := os.Lstat(filepath.Join(root, name))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err == nil && info.Mode()&fs.ModeSymlink == 0 && permissions(info) != plain {
		into[name] = permissions(info)
	}
	return info, err
}

func permissions(info fs.FileInfo) fs.FileMode {
	return info.Mode() & (fs.ModePerm | fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky)
}

// rules are the files, besides .gitignore, that say what Git is not to see.
// Of two that fit a file the later one counts.
func (g gitDir) rules(ctx context.Context) ([]byte, error) {
	own, err := g.run(ctx, "rev-parse", "--path-format=absolute", "--git-path", "info/exclude")
	if err != nil {
		return nil, err
	}
	global, _ := g.run(ctx, "config", "--type=path", "--get", "core.excludesFile")
	if global == "" {
		home, _ := os.UserHomeDir()
		if global = filepath.Join(home, ".config", "git", "ignore"); os.Getenv("XDG_CONFIG_HOME") != "" {
			global = filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "git", "ignore")
		}
	}
	var all []byte
	for _, name := range []string{global, own} {
		b, err := os.ReadFile(name)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		all = append(append(all, b...), '\n')
	}
	return all, nil
}

// inside tells the state of the repositories within this one. A snapshot knows
// only which commit they are at.
func inside(ctx context.Context, root string, repos []string) (map[string]string, error) {
	states := map[string]string{}
	for _, name := range repos {
		g := gitDir{root: filepath.Join(root, name)}
		if _, err := os.Lstat(filepath.Join(g.root, ".git")); err != nil {
			states[name] = ""
			continue
		}
		index, err := g.run(ctx, "rev-parse", "--path-format=absolute", "--git-path", "index")
		if err != nil {
			return nil, err
		}
		live, done, err := g.live(ctx, index, "HEAD")
		if err != nil {
			return nil, err
		}
		tree, err := live.now(ctx)
		links, e := live.links(ctx)
		done()
		if err := errors.Join(err, e); err != nil {
			return nil, err
		}
		states[name] = g.head(ctx) + " " + tree
		deeper, err := inside(ctx, g.root, links)
		if err != nil {
			return nil, err
		}
		for sub, state := range deeper {
			states[name+"/"+sub] = state
		}
	}
	return states, nil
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
func (n *turnNote) leave(ctx context.Context, g gitDir, c turnChanges, known map[uint64]bool) error {
	links, err := g.links(ctx)
	if err != nil {
		return err
	}
	now, err := inside(ctx, g.root, links)
	if err != nil {
		return err
	}
	if !maps.Equal(now, n.Inside) {
		n.Why = whyInside
		return nil
	}
	changed, err := g.changed(ctx, c.before, c.after)
	if err != nil {
		return err
	}
	n.Left = map[string]fs.FileMode{}
	for _, f := range changed {
		if f.Is.Blob == "" {
			continue
		}
		file, err := n.mode(n.Left, g.root, f.Path, defaultModes[f.Is.Mode])
		if err != nil {
			return err
		} else if file == nil {
			continue
		}
		if st, ok := file.Sys().(*syscall.Stat_t); ok && known[st.Ino] && st.Nlink == 1 {
			n.Known = append(n.Known, f.Path)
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
		_, err = j.db.ExecContext(ctx, `INSERT INTO turn_notes(session_id, ended, undoing) VALUES(?, ?, ?)
			ON CONFLICT(session_id) DO UPDATE SET ended=excluded.ended, undoing=excluded.undoing`, string(sid), b, n.Undo != nil)
	}
	return err
}
