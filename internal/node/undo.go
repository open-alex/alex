package node

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"database/sql"
	"encoding/gob"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

const (
	maxUndoFiles = 5000
	undoneRef    = "refs/alex/undone/"
	gitlink      = "160000"
	link         = "120000"
)

var defaultModes = map[string]fs.FileMode{"100644": 0o644, "100755": 0o755}

// entry is a file as Git knows it. Without a blob there is none.
type entry struct{ Mode, Blob string }

// Change is a file on both sides of something. The notes hold it by this name.
type Change struct {
	Path    string
	Was, Is entry
}

// undoFile leads from what the turn left (Is) to what was there before it.
type undoFile struct {
	Change
	WasMode, IsMode fs.FileMode
	Put             mark // the one written to take its place, once all are written

	info fs.FileInfo // of the file when it was found to be as the turn left it
}

// mark tells a file from all others, those that come to have its number later too.
type mark struct {
	Dev, Ino   uint64
	Size, Time int64
}

func markOf(info fs.FileInfo) mark {
	m := mark{Size: info.Size(), Time: info.ModTime().UnixNano()}
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		m.Dev, m.Ino = uint64(st.Dev), st.Ino // #nosec G115 -- only compared
	}
	return m
}

// lasting leaves out the number of the disk, which may be another one after a restart.
func (m mark) lasting() mark { m.Dev = 0; return m }

// undoState is all it takes to finish an undo that broke off, or to go back.
type undoState struct {
	Files  []undoFile
	Way    int      // so many of them, the first ones, make way for the others
	Gone   []string // directories that make way too, the inner ones first
	Made   []string // directories to make, the outer ones first
	Empty  []string // directories the turn made, the inner ones first
	Staged []Change // what to put in the index, from Is to Was
	Aside  string   // the directory that gets the files as they were before the undo, by their names
	Size   int64    // of those
	Done   bool     // with the files; the index is left
}

// undoTurn puts the files back that the last turn changed, if all of them are
// still as it left them. Asked about no turn, it only tells what it would do.
// It removes no file that anybody else may have seen: they all go aside.
func (d *Daemon) undoTurn(ctx context.Context, q protocol.TurnUndoRequest) (out protocol.TurnUndone, err error) {
	sid := q.SessionID
	if c, err := d.journal.changes(ctx, sid); err == nil && isDir(c.root) {
		release, err := gitDir{root: c.root}.hold(ctx, syscall.LOCK_EX)
		if err != nil {
			return out, err
		}
		defer release()
		if err := settlePutBacks(ctx, c.root, true); err != nil {
			return out, err
		}
	}
	c, own, running, err := d.lastTurn(ctx, sid)
	switch {
	case err != nil:
		return out, err
	case running:
		return out, say.Errorf("这条对话还在做，先停下它再撤销")
	case c.before == "":
		return out, say.Errorf("没有可以撤销的改动")
	case q.Turn != "" && q.Turn != c.after:
		return out, say.Errorf("这条对话又改了别的，请重新看过再撤销")
	}
	if others, err := d.others(ctx, sid, c.root); err != nil {
		return out, err
	} else if len(others) > 0 {
		return out, say.Errorf("别的对话正在这个目录里做事，等它做完再撤销")
	}
	n, err := d.journal.note(ctx, sid, c.after)
	if err != nil {
		return out, err
	}
	if err := n.refusal(); err != nil {
		return out, err
	}
	u := undo{undoState: n.Undo, Daemon: d, sid: sid, c: c, n: n, g: n.dir(c.root), hook: d.onUndo}
	out.Turn, out.Dir = c.after, c.root
	if n.Undo != nil {
		out.Stuck = u.settle(ctx)
	}
	switch {
	case q.Leave && len(out.Stuck) == 0:
		out.Done = true
		return out, nil
	case len(out.Stuck) == 0:
	case q.Turn == "":
		out.Aside = u.Aside
		return out, nil
	case q.Leave:
		u.n.Undo, out.Aside, out.Done = nil, u.Aside, true
		return out, u.keep(context.WithoutCancel(ctx))
	default:
		return out, u.stuck(out.Stuck)
	}
	if u.undoState == nil || !u.Done {
		if out.Kept, err = u.plan(ctx); err != nil {
			return out, err
		}
	}
	out.Index, out.Committed = u.Done, u.committed
	if u.Done {
		for _, s := range u.Staged {
			out.Back = append(out.Back, s.Path)
		}
	} else {
		for _, f := range u.Files {
			if f.Was.Blob == "" {
				out.Removed = append(out.Removed, f.Path)
			} else {
				out.Back = append(out.Back, f.Path)
			}
		}
	}
	for _, f := range u.Files {
		if f.Is.Blob != "" {
			out.AsideFiles++
		}
	}
	out.Aside, out.AsideBytes = u.Aside, u.Size
	if q.Turn == "" {
		return out, nil
	}
	// From here on it goes through, even if nobody waits for the answer.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	inCopy := false // all of it, still
	if !u.Done {
		if err := u.files(ctx); err != nil {
			return out, err
		}
		out.Aside = u.Aside
		if own.WorktreePath != "" && own.RepoRoot == c.root {
			if inCopy, err = own.takesBack(ctx, u.Files); err != nil {
				Log.Printf("%q may take what was undone of %s for the owner's own changes: %v", d.cfg.NodeName, sid, err)
			}
		}
	}
	if err := u.index(ctx); err != nil {
		return out, say.Errorf("文件都已经改回来，只是暂存区里还留着这一轮的内容（%s）。再撤销一次就只清暂存区", trouble(err))
	}
	if err := d.tookBack(ctx, sid, u.g, u.Files); err != nil {
		Log.Printf("%q still shows what was undone of %s: %v", d.cfg.NodeName, sid, err)
	}
	_, err = d.journal.db.ExecContext(ctx, `UPDATE turn_changes SET before_commit='', after_commit='' WHERE session_id=? AND after_commit=?`, string(sid), c.after)
	if out.Done = err == nil; out.Done && !out.Index && !inCopy {
		_, _ = d.journal.db.ExecContext(ctx, `INSERT OR REPLACE INTO files_since(session_id, what) VALUES(?, ?)`, string(sid), turnUndone)
	}
	return out, err
}

// undo is one of them at work.
type undo struct {
	*Daemon
	*undoState
	sid       domain.SessionID
	c         turnChanges
	n         turnNote
	g         gitDir
	committed bool // the turn's changes are in a commit, which stays

	file string // what keeps how far it got, if it brings back a copy and undoes no turn
	hook func(step string, i int) error
}

// keep takes down how far it got.
func (u *undo) keep(ctx context.Context) error {
	if u.file != "" {
		return u.save()
	}
	return u.journal.keep(ctx, u.sid, u.n)
}

// refusals gathers why a file cannot be put back, and which ones.
type refusals map[string][]string

func (r refusals) add(why, name string) {
	if why != "" && name != "" {
		r[why] = append(r[why], name)
	}
}

const (
	putBack    = "put back"
	changed    = "changed"
	gone       = "gone"
	occupied   = "occupied"
	elsewhere  = "elsewhere"
	opened     = "opened"
	linked     = "linked"
	foreign    = "foreign"
	unreadable = "unreadable"
	submodule  = "submodule"
	restaged   = "restaged"
	renamed    = "renamed"
	apart      = "apart"
)

func (r refusals) err(all int) error {
	if len(r) == 0 {
		return nil
	}
	if len(r[putBack]) == all {
		return say.Errorf("这些文件已经是这一轮之前的样子")
	}
	var said []string
	for _, why := range []struct{ key, zh string }{
		{changed, say.Later("%s 在这一轮之后又改过")},
		{gone, say.Later("%s 在这一轮之后被删了")},
		{putBack, say.Later("%s 已经是这一轮之前的样子")},
		{opened, say.Later("%s 的权限在这一轮之后变过")},
		{occupied, say.Later("%s 的位置上又有了别的文件或目录")},
		{elsewhere, say.Later("%s 所在的目录换成了别的")},
		{linked, say.Later("%s 还有另一个名字（硬链接），改回后两边就不再是同一份")},
		{foreign, say.Later("%s 属于这台设备的另一个用户")},
		{unreadable, say.Later("%s 读不出来")},
		{submodule, say.Later("%s 是子模块")},
		{restaged, say.Later("%s 的暂存内容和这一轮留下的不同")},
		{renamed, say.Later("%s 在磁盘上的名字和记下的写法不同（大小写或重音符号）")},
		{apart, say.Later("%s 在另一块盘上，挪不进撤销用来留存文件的目录")},
	} {
		if files := r[why.key]; len(files) > 0 {
			said = append(said, say.T(why.zh, someFiles(files)))
		}
	}
	return say.Errorf("%s。一个文件都没有动", strings.Join(said, say.T("；")))
}

func someFiles(files []string) string {
	if len(files) > 10 {
		return say.T("%s 等 %d 个文件", strings.Join(files[:10], say.T("、")), len(files))
	}
	return strings.Join(files, say.T("、"))
}

// trouble says what the system had against it.
func trouble(err error) string {
	switch {
	case errors.Is(err, syscall.ENOSPC):
		return say.T("磁盘满了")
	case errors.Is(err, fs.ErrPermission):
		return say.T("没有写入权限")
	case errors.Is(err, syscall.EROFS):
		return say.T("磁盘只能读")
	case errors.Is(err, syscall.ENAMETOOLONG):
		return say.T("路径太长")
	}
	return err.Error()
}

// plan finds what is to be done, and refuses unless all of it can be.
func (u *undo) plan(ctx context.Context) (kept []string, err error) {
	if now, err := u.g.midway(ctx); err != nil {
		return nil, err
	} else if now != "" {
		return nil, say.Errorf("仓库正%s到一半，先做完或放弃它再撤销。一个文件都没有动", now)
	}
	own := gitDir{root: u.c.root}
	index, err := own.run(ctx, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return nil, err
	}
	if _, err := os.Lstat(index + ".lock"); err == nil {
		return nil, say.Errorf("%w。一个文件都没有动", say.Errorf(lockLeft, index+".lock"))
	}
	changes, err := u.g.changed(ctx, u.c.before, u.c.after)
	if err != nil {
		return nil, err
	}
	if len(changes) > maxUndoFiles {
		return nil, say.Errorf("这一轮改了 %d 个文件，太多了，没法自动撤销", len(changes))
	}
	ignored, err := u.n.ignored(ctx, u.g, u.c.before, changes)
	if err != nil {
		return nil, err
	}
	common, err := own.run(ctx, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return nil, err
	}
	u.undoState = &undoState{Aside: filepath.Join(common, "alex", "undone")}
	refused, named, here := refusals{}, spelling{}, disk(common)
	var added []undoFile
	for _, c := range changes {
		if c.Was.Blob == "" && ignored[c.Path] {
			kept = append(kept, c.Path)
			continue
		}
		f := undoFile{Change: c, WasMode: modeOf(u.n.Modes, c.Path, c.Was), IsMode: modeOf(u.n.Left, c.Path, c.Is)}
		why := f.check(u.c.root)
		switch {
		case why != "":
		case !named.fits(u.c.root, c.Path):
			why = renamed
		case disk(filepath.Join(u.c.root, c.Path)) != here:
			why = apart
		}
		refused.add(why, c.Path)
		if f.info != nil {
			u.Size += f.info.Size()
		}
		if c.Was.Blob == "" {
			added = append(added, f)
		} else {
			u.Files = append(u.Files, f)
		}
	}
	u.Files = append(u.Files, added...)
	if len(u.Files) == 0 {
		return kept, say.Errorf("这一轮只加了 %s，之前的忽略规则不让 Git 管它们，所以不会去删", someFiles(kept))
	}
	if err := refused.err(len(u.Files)); err != nil {
		return kept, err
	}
	if err := u.directories(ctx); err != nil {
		return kept, err
	}
	if err := u.staged(ctx, own, index, refused); err != nil {
		return kept, err
	}
	return kept, refused.err(-1)
}

// spelling is how the names in a directory are written.
type spelling map[string][]string

// fits tells whether a file, and all it is in, goes by just that name, where it is there at all.
func (s spelling) fits(root, name string) bool {
	for ; name != "."; name = path.Dir(name) {
		if _, err := os.Lstat(filepath.Join(root, name)); err != nil {
			continue
		}
		if _, ok := slices.BinarySearch(s.in(root, path.Dir(name)), path.Base(name)); !ok {
			return false
		}
	}
	return true
}

func (s spelling) in(root, dir string) []string {
	if _, ok := s[dir]; !ok {
		s[dir] = []string{}
		entries, _ := os.ReadDir(filepath.Join(root, dir))
		for _, e := range entries { // sorted
			s[dir] = append(s[dir], e.Name())
		}
	}
	return s[dir]
}

// disk is the number of the one a file is on, or would come to be on.
func disk(name string) uint64 {
	info, err := os.Lstat(name)
	if err == nil {
		return markOf(info).Dev
	} else if up := filepath.Dir(name); up != name {
		return disk(up)
	}
	return 0
}

func modeOf(modes map[string]fs.FileMode, name string, e entry) fs.FileMode {
	if mode, ok := modes[name]; ok {
		return mode
	}
	return defaultModes[e.Mode]
}

// changed lists the files that differ from one tree to another.
func (g gitDir) changed(ctx context.Context, from, to string) (files []Change, err error) {
	fields, err := g.list(ctx, "diff-tree", "-r", "--raw", "-z", "--no-abbrev", "--no-renames", "--ignore-submodules=none", from, to)
	for pair := range slices.Chunk(fields, 2) {
		about := strings.Fields(strings.TrimPrefix(pair[0], ":"))
		if len(pair) < 2 || len(about) < 5 {
			return nil, fmt.Errorf("git diff-tree: %q", pair)
		}
		c := Change{Path: pair[1], Was: entry{about[0], about[2]}, Is: entry{about[1], about[3]}}
		for _, e := range []*entry{&c.Was, &c.Is} {
			if strings.Trim(e.Blob, "0") == "" {
				*e = entry{}
			}
		}
		files = append(files, c)
	}
	return files, err
}

// ignored finds the new files that were there before the turn without Git
// looking at them, or that it would have ignored by the rules of then.
func (n turnNote) ignored(ctx context.Context, g gitDir, before string, changes []Change) (map[string]bool, error) {
	found := map[string]bool{}
	var ask []string
	for _, c := range changes {
		if c.Was.Blob == "" {
			if under(n.Ignored, c.Path) {
				found[c.Path] = true
			} else {
				ask = append(ask, c.Path)
			}
		}
	}
	if len(ask) == 0 {
		return found, nil
	}
	tmp, err := os.MkdirTemp("", "alex-rules-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	if _, err := gitRun(ctx, tmp, "init", "-q", "--template="); err != nil {
		return nil, err
	}
	write := func(name string, text []byte) error {
		name = filepath.Join(tmp, name)
		if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
			return err
		}
		return os.WriteFile(name, text, 0o600)
	}
	if err := write(".git/info/exclude", n.Rules); err != nil {
		return nil, err
	}
	files, err := g.list(ctx, "ls-tree", "-r", "-z", before)
	if err != nil {
		return nil, err
	}
	for _, line := range files {
		about, name, _ := strings.Cut(line, "\t")
		if f := strings.Fields(about); path.Base(name) == ".gitignore" && defaultModes[f[0]] != 0 {
			text, _, err := g.read(ctx, 16<<20, "cat-file", "blob", f[2])
			if err == nil {
				err = write(name, text)
			}
			if err != nil {
				return nil, err
			}
		}
	}
	cmd := gitDir{root: tmp, flags: n.Names}.command(ctx, "-c", "core.excludesFile=/dev/null", "check-ignore", "--no-index", "--stdin", "-z")
	cmd.Stdin = strings.NewReader(strings.Join(ask, "\x00") + "\x00")
	out, err := cmd.Output()
	var none *exec.ExitError
	if err != nil && (!errors.As(err, &none) || none.ExitCode() != 1) {
		return nil, err
	}
	for name := range strings.SplitSeq(string(out), "\x00") {
		found[name] = true
	}
	return found, nil
}

// under tells whether a list names a file or a directory it is in.
func under(list []string, name string) bool {
	return slices.ContainsFunc(list, func(s string) bool {
		return s == name || strings.HasSuffix(s, "/") && strings.HasPrefix(name+"/", s)
	})
}

// check finds what keeps a file from being put back. Empty is good.
func (f *undoFile) check(root string) string {
	if f.Was.Mode == gitlink || f.Is.Mode == gitlink {
		return submodule
	}
	for dir := path.Dir(f.Path); dir != "."; dir = path.Dir(dir) {
		if info, err := os.Lstat(filepath.Join(root, dir)); err == nil && !info.IsDir() {
			return elsewhere
		}
	}
	is, mode, info, err := at(filepath.Join(root, f.Path), f.Was.Blob+f.Is.Blob)
	f.info = info
	switch {
	case err != nil:
		return unreadable
	case is == f.Is && mode == f.IsMode:
		return f.owned()
	case is == f.Was && mode == f.WasMode:
		return putBack
	case info == nil:
		return gone
	case f.Is.Blob == "":
		return occupied
	case is.Blob == f.Is.Blob:
		return opened
	}
	return changed
}

// owned finds what a file would lose that Git knows nothing about.
func (f *undoFile) owned() string {
	if f.info == nil {
		return ""
	}
	st, ok := f.info.Sys().(*syscall.Stat_t)
	switch {
	case ok && int(st.Uid) != os.Geteuid():
		return foreign
	case ok && st.Nlink > 1 && f.Was.Blob != "":
		return linked
	}
	return ""
}

// at reads what is there now, and names it the way the repository would whose
// blobs look like that one.
func at(name, like string) (e entry, mode fs.FileMode, info fs.FileInfo, err error) {
	if info, err = os.Lstat(name); errors.Is(err, fs.ErrNotExist) {
		return entry{}, 0, nil, nil
	} else if err != nil {
		return entry{}, 0, nil, err
	}
	var text io.Reader
	size := info.Size()
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		to, err := os.Readlink(name)
		if err != nil {
			return entry{}, 0, info, err
		}
		e.Mode, text, size = link, strings.NewReader(to), int64(len(to))
	case info.Mode().IsRegular():
		f, err := os.Open(name)
		if err != nil {
			return entry{}, 0, info, err
		}
		defer func() { _ = f.Close() }()
		if e.Mode, mode, text = "100644", permissions(info), f; mode&0o100 != 0 {
			e.Mode = "100755"
		}
	default:
		return entry{Mode: "other", Blob: "other"}, 0, info, nil
	}
	h := naming(like, size)
	_, err = io.Copy(h, text)
	e.Blob = hex.EncodeToString(h.Sum(nil))
	return e, mode, info, err
}

// naming makes the name of a blob from what is written to it.
func naming(like string, size int64) hash.Hash {
	h := sha1.New()
	if len(like)%64 == 0 {
		h = sha256.New()
	}
	_, _ = fmt.Fprintf(h, "blob %d\x00", size)
	return h
}

// directories finds the ones the turn removed, and those it made.
func (u *undo) directories(ctx context.Context) error {
	before, err := u.g.list(ctx, "ls-tree", "-r", "-d", "-z", "--name-only", u.c.before)
	if err != nil {
		return err
	}
	there := map[string]bool{}
	for _, dir := range before {
		there[dir] = true
	}
	for _, dir := range slices.Concat(u.n.Dirs, u.n.Ignored) {
		for dir = strings.TrimSuffix(dir, "/"); dir != "."; dir = path.Dir(dir) {
			there[dir] = true
		}
	}
	made, empty := map[string]bool{}, map[string]bool{}
	for _, f := range u.Files {
		for dir := path.Dir(f.Path); dir != "."; dir = path.Dir(dir) {
			if _, err := os.Lstat(filepath.Join(u.c.root, dir)); f.Was.Blob != "" && errors.Is(err, fs.ErrNotExist) {
				made[dir] = true
			} else if f.Was.Blob == "" && !there[dir] && !under(u.n.Dirs, dir) {
				empty[dir] = true
			}
		}
	}
	u.Made, u.Empty = slices.Sorted(maps.Keys(made)), slices.Sorted(maps.Keys(empty))
	slices.Reverse(u.Empty)
	return nil
}

// staged finds what of the turn is in the owner's index. It is taken out only
// where the index holds what the turn left there, or the file as it left it.
func (u *undo) staged(ctx context.Context, own gitDir, index string, refused refusals) error {
	live, done, err := own.live(ctx, index, "")
	if err != nil {
		return err
	}
	defer done()
	now, err := live.run(ctx, "write-tree", "--missing-ok")
	if err != nil {
		return err
	}
	compare := func(from, to string) map[string]Change {
		found := map[string]Change{}
		for _, rev := range []*string{&from, &to} {
			tree, _ := live.run(ctx, "rev-parse", "--verify", "-q", *rev+"^{tree}")
			*rev = cmp.Or(tree, u.n.Exact) // before the first commit
		}
		files, e := live.changed(ctx, from, to)
		err = errors.Join(err, e)
		for _, f := range files {
			found[f.Path] = f
		}
		return found
	}
	const start = "^1"
	moved := compare(u.c.before+start, now)
	committed := compare(u.c.before+start+"^1", "HEAD")
	uncommitted := compare("HEAD", now)
	since := compare(u.c.after+"^2", now)
	if err != nil {
		return err
	}
	var ask []Change
	var names strings.Builder
	for _, f := range u.Files {
		s, differs := moved[f.Path]
		if _, ok := committed[f.Path]; ok { // the commit stays, so that is what the index goes back to
			u.committed = true
			s, differs = uncommitted[f.Path]
		}
		_, notLeft := since[f.Path]
		switch {
		case !differs:
		case !notLeft || s.Is.Mode == link && s.Is == f.Is:
			u.Staged = append(u.Staged, s)
		case f.Is.Blob == "" || f.Is.Mode == link || strings.ContainsAny(f.Path, "\n\""):
			refused.add(restaged, f.Path)
		default:
			ask = append(ask, s)
			names.WriteString(f.Path + "\n")
		}
	}
	if len(ask) == 0 {
		return nil
	}
	cmd := live.command(ctx, "hash-object", "--stdin-paths")
	cmd.Stdin = strings.NewReader(names.String())
	out, err := cmd.Output()
	blobs := strings.Fields(string(out))
	if err != nil || len(blobs) != len(ask) {
		return fmt.Errorf("git hash-object: %w", err)
	}
	for i, s := range ask {
		if s.Is.Blob == blobs[i] {
			u.Staged = append(u.Staged, s)
		} else {
			refused.add(restaged, s.Path)
		}
	}
	return nil
}

// files puts them back, or leaves all of them as they are.
func (u *undo) files(ctx context.Context) error {
	if u.file == "" { // each of them is just what the snapshot after the turn holds
		if _, err := u.g.run(ctx, "update-ref", fmt.Sprintf("%s%s-%.10s", undoneRef, sanitizeRefSegment(string(u.sid)), u.c.after), u.c.after); err != nil {
			return say.Errorf("没能先存下现在的文件（%s）。一个文件都没有动", trouble(err))
		}
	}
	err := os.MkdirAll(u.Aside, 0o700)
	if err == nil {
		u.Aside, err = os.MkdirTemp(u.Aside, time.Now().Format("20060102-150405-*"))
	}
	if err != nil {
		return say.Errorf("留存文件的目录建不起来（%s）。一个文件都没有动", trouble(err))
	}
	u.n.Undo = u.undoState
	if err := u.keep(ctx); err != nil {
		prune(u.Aside)
		return say.Errorf("没能记下要改回哪些文件（%s）。一个文件都没有动", trouble(err))
	}
	if err = u.write(ctx); err == nil {
		err = u.keep(ctx) // which files are its own, before one takes its place
	}
	for i := 0; err == nil && i < len(u.Files); i++ {
		if i > 0 && i == u.Way {
			if err = u.halfway("clear", i); err == nil {
				err = u.clear()
			}
		}
		if err == nil {
			err = u.move(i)
		}
	}
	if err == nil {
		err = u.verify()
	}
	if err == nil {
		u.Done = true
		if err = u.keep(ctx); err != nil {
			u.Done = false
		}
	}
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			err = say.Errorf("花的时间太长，停下了")
		}
		if lost := u.back(ctx); len(lost) > 0 {
			return say.Errorf("%s。%w", trouble(err), u.stuck(lost))
		}
		return say.Errorf("%s。一个文件都没有动", trouble(err))
	}
	u.tidy()
	return nil
}

func (u *undo) halfway(step string, i int) error {
	if u.hook == nil {
		return nil
	}
	return u.hook(step, i)
}

// names are those of a file, of what is to take its place, and of itself once
// it is out of the way. All are on one disk, so that a new name is enough.
func (u *undo) names(i int) (name, fresh, old string) {
	file := u.Files[i].Path
	return filepath.Join(u.c.root, file), filepath.Join(u.Aside+".new", strconv.Itoa(i)), filepath.Join(u.Aside, file)
}

// clear has the directories make way that others are to take the place of, and
// makes the new ones.
func (u *undo) clear() error {
	for _, dir := range u.Gone {
		if err := syscall.Rmdir(filepath.Join(u.c.root, dir)); err != nil {
			return say.Errorf("%s 刚刚又变了", dir)
		}
	}
	for _, dir := range u.Made {
		if err := os.Mkdir(filepath.Join(u.c.root, dir), 0o700); err != nil {
			return say.Errorf("%s 建不起来（%s）", dir, trouble(err))
		}
	}
	return nil
}

// write lays out all that is to come, and makes room for what is there.
func (u *undo) write(ctx context.Context) error {
	if err := os.Mkdir(u.Aside+".new", 0o700); err != nil {
		return err
	}
	if u.Way == 0 {
		if err := u.clear(); err != nil {
			return err
		}
	}
	contents, err := u.g.blobs(ctx)
	if err != nil {
		return err
	}
	defer contents.close()
	for i := range u.Files {
		f := &u.Files[i]
		name, fresh, old := u.names(i)
		err := u.halfway("write", i)
		if err == nil && f.Is.Blob != "" {
			err = os.MkdirAll(filepath.Dir(old), 0o700)
		}
		if err == nil && f.Was.Blob != "" {
			err = f.write(contents, fresh, filepath.Dir(name))
		}
		if err != nil {
			return say.Errorf("%s 写不出来（%s）", f.Path, trouble(err))
		}
	}
	return nil
}

func (f *undoFile) write(contents *blobs, name, dir string) error {
	text, err := contents.read(f.Was.Blob)
	if err != nil {
		return err
	}
	if f.Was.Mode == link {
		var to []byte
		if to, err = io.ReadAll(text); err == nil {
			err = os.Symlink(string(to), name)
		}
	} else {
		err = f.fill(name, dir, text)
	}
	if err != nil {
		return err
	}
	is, mode, info, err := at(name, f.Was.Blob)
	if err != nil || is != f.Was || mode != f.WasMode {
		return errors.Join(err, say.Errorf("写出来的和记下的不一样"))
	}
	f.Put = markOf(info).lasting()
	return nil
}

func (f *undoFile) fill(name, dir string, text io.Reader) error {
	out, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, text)
	if err := errors.Join(err, out.Close()); err != nil {
		return err
	}
	like := f.info
	for ; like == nil; dir = filepath.Dir(dir) { // as if it were made there, or where that directory is to be
		like, _ = os.Stat(dir)
	}
	if like != nil {
		if st, ok := like.Sys().(*syscall.Stat_t); ok {
			_ = os.Chown(name, -1, int(st.Gid)) // not always his to give
		}
	}
	return os.Chmod(name, f.WasMode)
}

// move takes one file out of the way and puts the other in its place.
func (u *undo) move(i int) error {
	f := &u.Files[i]
	name, fresh, old := u.names(i)
	err := u.halfway("move", i)
	if err != nil {
		return err
	}
	if f.Is.Blob != "" {
		err = rename(name, old)
	}
	if err == nil && f.Was.Blob != "" {
		if err = u.halfway("place", i); err == nil {
			err = rename(fresh, name)
		}
	}
	if errors.Is(err, fs.ErrExist) || errors.Is(err, fs.ErrNotExist) {
		return say.Errorf("%s 刚刚又变了", f.Path)
	} else if err != nil {
		return say.Errorf("%s 改不了（%s）", f.Path, trouble(err))
	}
	return nil
}

func untouched(a, b fs.FileInfo) bool {
	return os.SameFile(a, b) && a.Size() == b.Size() && a.Mode() == b.Mode() && a.ModTime().Equal(b.ModTime())
}

// verify looks at every file again before it calls them done.
func (u *undo) verify() error {
	for _, dir := range u.Made {
		if err := os.Chmod(filepath.Join(u.c.root, dir), cmp.Or(u.n.Modes[dir+"/"], 0o755)); err != nil {
			return err
		}
	}
	for i, f := range u.Files {
		name, _, old := u.names(i)
		is, mode, _, err := at(name, f.Was.Blob+f.Is.Blob)
		if f.Was.Blob == "" && (absent(err) || u.taken(name)) {
			err, is, mode = nil, entry{}, 0
		}
		if err != nil || is != f.Was || mode != f.WasMode {
			return say.Errorf("%s 刚刚又变了", f.Path)
		}
		if f.Is.Blob != "" {
			if info, err := os.Lstat(old); err != nil || !untouched(f.info, info) {
				return say.Errorf("%s 刚刚又变了", f.Path)
			}
		}
	}
	return nil
}

// taken tells whether a name that nothing is to have any more leads to what came
// in its place: a directory, or the same name in other letters.
func (u *undo) taken(name string) bool {
	info, err := os.Lstat(name)
	if err != nil {
		return false
	}
	if info.IsDir() {
		return slices.ContainsFunc(u.Made, func(dir string) bool {
			made, err := os.Lstat(filepath.Join(u.c.root, dir))
			return err == nil && os.SameFile(made, info)
		})
	}
	return slices.ContainsFunc(u.Files, func(f undoFile) bool { return f.Was.Blob != "" && f.Put == markOf(info).lasting() })
}

// tidy takes away the directories that hold nothing any more.
func (u *undo) tidy() {
	for _, dir := range u.Empty {
		_ = syscall.Rmdir(filepath.Join(u.c.root, dir))
	}
	prune(u.Aside + ".new")
}

func prune(dir string) {
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if e.IsDir() {
			prune(filepath.Join(dir, e.Name()))
		}
	}
	_ = syscall.Rmdir(dir)
}

// back leaves every file as it was before the undo. It returns those that
// something else has taken the place of; what they were is still aside.
func (u *undo) back(ctx context.Context) (lost []string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second) // time may be what ran out
	defer cancel()
	unmake := func() {
		for _, dir := range slices.Backward(u.Made) {
			_ = syscall.Rmdir(filepath.Join(u.c.root, dir))
		}
	}
	for i := len(u.Files) - 1; i >= 0; i-- {
		if i == u.Way-1 {
			unmake()
			for _, dir := range slices.Backward(u.Gone) {
				_ = os.Mkdir(filepath.Join(u.c.root, dir), 0o700)
			}
		}
		if !u.restore(i) {
			lost = append(lost, u.Files[i].Path)
		}
	}
	if u.Way == 0 {
		unmake()
	}
	for _, dir := range u.Gone {
		name := filepath.Join(u.c.root, dir)
		if info, err := os.Lstat(name); err == nil && info.IsDir() {
			_ = os.Chmod(name, cmp.Or(u.n.Modes[dir+"/"], 0o755))
		}
	}
	prune(u.Aside)
	prune(u.Aside + ".new")
	if len(lost) > 0 {
		return lost
	}
	u.n.Undo = nil
	if err := u.keep(ctx); err != nil {
		Log.Printf("something in %s that is over will be looked at once more: %v", u.c.root, err)
	}
	return nil
}

func (u *undo) stuck(lost []string) error {
	if u.file != "" {
		return say.Errorf("放回到一半停下了，这些文件没能恢复成放回前的样子：%s。放回前的内容在 %s 里，按原来的路径放着", strings.Join(lost, say.T("、")), u.Aside)
	}
	return say.Errorf("撤到一半停下了，这些文件没能恢复成撤销前的样子：%s。撤销前的内容在 %s 里，按原来的路径放着", strings.Join(lost, say.T("、")), u.Aside)
}

// placed tells whether what is at a name is what the undo has put there.
func (f undoFile) placed(name string) bool {
	info, err := os.Lstat(name)
	return err == nil && f.Put == markOf(info).lasting()
}

// restore gives a file back what it held before the undo, and tells whether it
// has that or never lost it. The owner may have helped himself: what he has put
// there stays. Whatever was in its place for a moment is kept, as somebody may
// have opened it.
func (u *undo) restore(i int) bool {
	f := u.Files[i]
	name, fresh, old := u.names(i)
	_ = os.Remove(fresh) // nobody has seen it
	_, err := os.Lstat(old)
	aside, placed := err == nil && f.Is.Blob != "", f.placed(name)
	if placed && (aside || f.Is.Blob == "") {
		placed = rename(name, fresh+".seen") != nil
	}
	if !aside {
		return !placed
	}
	if err := rename(old, name); !errors.Is(err, fs.ErrExist) {
		return err == nil
	}
	is, mode, _, err := at(old, f.Is.Blob)
	there, its, _, e := at(name, f.Is.Blob)
	return err == nil && e == nil && is == there && mode == its // he has it back already
}

// half tells whether a file is neither what it was before the undo nor what the
// owner has made of it since.
func (u *undo) half(i int) bool {
	f := u.Files[i]
	name, _, old := u.names(i)
	_, err := os.Lstat(old)
	aside := err == nil && f.Is.Blob != ""
	if _, err := os.Lstat(name); err != nil {
		return aside
	}
	return f.placed(name) && (aside || f.Is.Blob == "")
}

// index takes the turn out of what the owner would commit next. What he has
// staged anew since the undo began is his.
func (u *undo) index(ctx context.Context) error {
	if err := u.halfway("index", 0); err != nil || len(u.Staged) == 0 {
		return err
	}
	own := gitDir{root: u.c.root}
	files, err := own.list(ctx, "ls-files", "-s", "-z")
	if err != nil {
		return err
	}
	now := map[string]entry{}
	for _, line := range files {
		about, name, _ := strings.Cut(line, "\t")
		if f := strings.Fields(about); len(f) == 3 && f[2] == "0" {
			now[name] = entry{f[0], f[1]}
		}
	}
	var lines strings.Builder
	for _, s := range u.Staged {
		if now[s.Path] == s.Is {
			fmt.Fprintf(&lines, "%s %s\t%s\x00", cmp.Or(s.Was.Mode, "0"), cmp.Or(s.Was.Blob, strings.Repeat("0", len(s.Is.Blob))), s.Path)
		}
	}
	cmd := own.command(ctx, "update-index", "-z", "--index-info")
	cmd.Stdin = strings.NewReader(lines.String())
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git update-index: %w: %s", err, bytes.TrimSpace(out))
	}
	return nil
}

// settle ends what broke off: with the files put back all is well, otherwise
// they become what they were before that undo, as far as they can.
func (u *undo) settle(ctx context.Context) (lost []string) {
	if u.Done {
		u.tidy()
		return nil
	}
	return u.back(ctx)
}

// settleUndos cleans up after a device that stopped in the middle of an undo,
// before anything new begins.
func (d *Daemon) settleUndos(ctx context.Context) error {
	locks, _ := filepath.Glob(filepath.Join(filepath.Dir(d.turnIndex("")), "*.lock"))
	for _, name := range locks { // Git had no time to
		_ = os.Remove(name)
	}
	err := d.settlePutBacks(ctx)
	broken, e := brokenOff(ctx, d.journal.db)
	err = errors.Join(err, e)
	for _, u := range broken {
		if !isDir(u.c.root) {
			continue
		}
		release, e := gitDir{root: u.c.root}.hold(ctx, syscall.LOCK_EX)
		if e == nil {
			u.Daemon = d
			if lost := u.settle(ctx); len(lost) > 0 {
				e = u.stuck(lost)
			}
			release()
		}
		err = errors.Join(err, e)
	}
	return err
}

// brokenOff finds the undos nobody has ended.
func brokenOff(ctx context.Context, db *sql.DB) (found []undo, err error) {
	rows, err := db.QueryContext(ctx, `SELECT session_id, root, after_commit, ended FROM turn_notes JOIN turn_changes USING(session_id) WHERE undoing`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var u undo
		var note []byte
		if err := rows.Scan(&u.sid, &u.c.root, &u.c.after, &note); err != nil {
			return nil, err
		}
		if gob.NewDecoder(bytes.NewReader(note)).Decode(&u.n) == nil && u.n.Of == u.c.after && u.n.Undo != nil {
			u.undoState = u.n.Undo
			found = append(found, u)
		}
	}
	return found, rows.Err()
}

// blobs hands out contents of a repository, one after the other.
type blobs struct {
	cmd  *exec.Cmd
	ask  io.WriteCloser
	out  *bufio.Reader
	last *io.LimitedReader
}

func (g gitDir) blobs(ctx context.Context) (*blobs, error) {
	cmd := g.command(ctx, "cat-file", "--batch")
	ask, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	return &blobs{cmd: cmd, ask: ask, out: bufio.NewReader(out)}, cmd.Start()
}

// read is over once the next one is asked for.
func (b *blobs) read(blob string) (io.Reader, error) {
	if b.last != nil { // and the end of the line
		if _, err := io.CopyN(io.Discard, b.out, b.last.N+1); err != nil {
			return nil, err
		}
	}
	if _, err := io.WriteString(b.ask, blob+"\n"); err != nil {
		return nil, err
	}
	about, err := b.out.ReadString('\n')
	if err != nil {
		return nil, err
	}
	var size int64
	if _, err := fmt.Sscanf(about, blob+" blob %d", &size); err != nil {
		return nil, fmt.Errorf("git cat-file: %s", strings.TrimSpace(about))
	}
	b.last = &io.LimitedReader{R: b.out, N: size}
	return b.last, nil
}

func (b *blobs) close() {
	_ = b.ask.Close()
	_, _ = io.Copy(io.Discard, b.out)
	_ = b.cmd.Wait()
}
