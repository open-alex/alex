package node

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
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
	gitlink      = "160000"
	link         = "120000"
)

var defaultModes = map[string]fs.FileMode{"100644": 0o644, "100755": 0o755}

// entry is a file as Git knows it. Without a blob there is none.
type entry struct{ Mode, Blob string }

// Change is a file on both sides of something. The notes hold it by this name.
type Change struct {
	Path     string
	Was, Is  entry
	Conflict bool `json:"-"` // in turnNote.Theirs, this path was shown as conflicting at the start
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

// undoState is what an undo is to do, and all it takes to go back.
type undoState struct {
	Files  []undoFile
	Made   []string // directories to make, the outer ones first
	Empty  []string // directories the turn made, the inner ones first
	Staged []Change // what to put in the index, from Is to Was
	Aside  string   // the directory that gets the files as they were before the undo, by their names
	Size   int64    // of those
}

// undoTurn puts the files back that the last turn changed, if all of them are
// still as it left them. Asked about no turn, it only tells what it would do.
// It removes no file that anybody else may have seen: they all go aside.
func (d *Daemon) undoTurn(ctx context.Context, q protocol.TurnUndoRequest) (out protocol.TurnUndone, err error) {
	sid := q.SessionID
	if c, err := d.journal.changes(ctx, sid); err == nil && isDir(c.root) {
		if err := (gitDir{root: c.root}).brokeOff(ctx); err != nil {
			return out, err
		}
		release, err := gitDir{root: c.root}.hold(ctx, syscall.LOCK_EX)
		if err != nil {
			return out, err
		}
		defer release()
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
	u := undo{Daemon: d, sid: sid, c: c, n: n, g: n.dir(c.root), hook: d.onUndo}
	out.Turn, out.Dir = c.after, c.root
	if out.Kept, err = u.plan(ctx); err != nil {
		return out, err
	}
	out.Committed, out.InCommit = len(u.committed) > 0, u.committed
	for _, f := range u.Files {
		if f.Was.Blob == "" {
			out.Removed = append(out.Removed, f.Path)
		} else {
			out.Back = append(out.Back, f.Path)
		}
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
	if n.Met && own.WorktreePath == c.root { // or the copy would go over what they were put together with
		if _, err := own.takesBack(ctx, u.Files); err != nil {
			return out, err
		}
	}
	inCopy := false // all of it, still
	if err := u.files(ctx); err != nil {
		return out, err
	}
	out.Aside = u.Aside
	if own.WorktreePath != "" && own.RepoRoot == c.root {
		if inCopy, err = own.takesBack(ctx, u.Files); err != nil {
			Log.Printf("%q may take what was undone of %s for the owner's own changes: %v", d.cfg.NodeName, sid, err)
		}
	}
	staged := u.index(ctx)
	if err := d.tookBack(ctx, sid, u.g, u.Files); err != nil {
		Log.Printf("%q still shows what was undone of %s: %v", d.cfg.NodeName, sid, err)
	}
	_, err = d.journal.db.ExecContext(ctx, `UPDATE turn_changes SET before_commit='', after_commit='' WHERE session_id=? AND after_commit=?`, string(sid), c.after)
	if err == nil && !inCopy {
		_, _ = d.journal.db.ExecContext(ctx, `INSERT OR REPLACE INTO files_since(session_id, what) VALUES(?, ?)`, string(sid), turnUndone)
	}
	if staged != nil {
		err = say.Errorf("文件都已经改回来，只是暂存区里还留着这一轮的内容（%s）。要清掉，就在 %s 里对这些文件运行 git restore --staged", trouble(staged), c.root)
	}
	out.Done = err == nil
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
	committed []string // files whose change is in a commit, which stays

	puts bool // it brings back a copy and undoes no turn
	hook func(step string, i int) error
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
	unreadable = "unreadable"
	submodule  = "submodule"
	restaged   = "restaged"
	renamed    = "renamed"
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
		{unreadable, say.Later("%s 读不出来")},
		{submodule, say.Later("%s 是子模块")},
		{restaged, say.Later("%s 的暂存内容和这一轮留下的不同")},
		{renamed, say.Later("%s 在磁盘上的名字和记下的写法不同（大小写或重音符号）")},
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
	case errors.Is(err, syscall.ENOTSUP):
		return say.T("这块盘的格式不支持，例如 ExFAT")
	case errors.Is(err, syscall.EXDEV):
		return say.T("它和 .git 不在同一块盘上")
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
	common, err := own.run(ctx, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return nil, err
	}
	u.undoState = &undoState{Aside: filepath.Join(common, "alex", "undone")}
	refused, named := refusals{}, spelling{}
	var added []undoFile
	for _, c := range changes {
		if c.Was.Blob == "" && under(u.n.Ignored, c.Path) { // it was there before the turn
			kept = append(kept, c.Path)
			continue
		}
		f := undoFile{Change: c, WasMode: modeOf(u.n.Modes, c.Path, c.Was), IsMode: modeOf(u.n.Left, c.Path, c.Is)}
		why := f.check(u.c.root)
		if why == "" && !named.fits(u.c.root, c.Path) {
			why = renamed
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
		if _, ok := slices.BinarySearch(s.in(root, path.Dir(name)), path.Base(name)); ok {
			continue
		}
		if _, err := os.Lstat(filepath.Join(root, name)); err == nil {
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
	is, mode, info, err := at(filepath.Join(root, f.Path))
	f.info = info
	switch {
	case err != nil:
		return unreadable
	case is == f.Is && mode == f.IsMode:
		return ""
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

// at reads what is there now, and names it as the repository would.
func at(name string) (e entry, mode fs.FileMode, info fs.FileInfo, err error) {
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
	h := sha1.New()
	_, _ = fmt.Fprintf(h, "blob %d\x00", size)
	_, err = io.Copy(h, text)
	e.Blob = hex.EncodeToString(h.Sum(nil))
	return e, mode, info, err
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
	for _, f := range u.Files {
		s, differs := moved[f.Path]
		if _, ok := committed[f.Path]; ok { // the commit stays, so that is what the index goes back to
			u.committed = append(u.committed, f.Path)
			s, differs = uncommitted[f.Path]
		}
		_, notLeft := since[f.Path]
		switch {
		case !differs:
		case !notLeft || s.Is == f.Is:
			u.Staged = append(u.Staged, s)
		default:
			refused.add(restaged, f.Path)
		}
	}
	return nil
}

// files puts them back, or leaves all of them as they are.
func (u *undo) files(ctx context.Context) error {
	err := os.MkdirAll(u.Aside, 0o700)
	if err == nil {
		u.Aside, err = os.MkdirTemp(u.Aside, time.Now().Format("20060102-150405-*"))
	}
	if err != nil {
		return say.Errorf("留存文件的目录建不起来（%s）。一个文件都没有动", trouble(err))
	}
	mark := u.Aside + underWay
	if err := os.Symlink(u.c.root, mark); err != nil {
		prune(u.Aside)
		return say.Errorf("留存文件的目录建不起来（%s）。一个文件都没有动", trouble(err))
	}
	err = u.write(ctx)
	for i := 0; err == nil && i < len(u.Files); i++ {
		err = cmp.Or(u.move(i), ctx.Err())
	}
	var lost []string
	if err == nil {
		u.tidy()
	} else {
		lost = u.back()
	}
	_ = os.Remove(mark) // not by a defer, which would run in a panic too
	switch {
	case err == nil:
		return nil
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		err = say.Errorf("花的时间太长，停下了")
	}
	if len(lost) > 0 {
		return say.Errorf("%s。%w", trouble(err), u.stuck(lost))
	}
	return say.Errorf("%s。一个文件都没有动", trouble(err))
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

// write lays out all that is to come, and makes room for what is there.
func (u *undo) write(ctx context.Context) error {
	if err := os.Mkdir(u.Aside+".new", 0o700); err != nil {
		return err
	}
	for _, dir := range u.Made {
		if err := os.Mkdir(filepath.Join(u.c.root, dir), 0o700); err != nil {
			return say.Errorf("%s 建不起来（%s）", dir, trouble(err))
		}
	}
	contents, err := u.g.blobs(ctx)
	if err != nil {
		return err
	}
	defer contents.close()
	for i := range u.Files {
		f := &u.Files[i]
		_, fresh, old := u.names(i)
		err := u.halfway("write", i)
		if err == nil && f.Is.Blob != "" {
			err = os.MkdirAll(filepath.Dir(old), 0o700)
		}
		if err == nil && f.Was.Blob != "" {
			err = f.write(contents, fresh)
		}
		if err != nil {
			return say.Errorf("%s 写不出来（%s）", f.Path, trouble(err))
		}
	}
	return nil
}

func (f *undoFile) write(contents *blobs, name string) error {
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
		err = f.fill(name, text)
	}
	if err != nil {
		return err
	}
	is, mode, info, err := at(name)
	if err != nil || is != f.Was || mode != f.WasMode {
		return errors.Join(err, say.Errorf("写出来的和记下的不一样"))
	}
	f.Put = markOf(info)
	return nil
}

func (f *undoFile) fill(name string, text io.Reader) error {
	out, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, text)
	if err := errors.Join(err, out.Close()); err != nil {
		return err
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

// tidy opens up the new directories, and takes away those that hold nothing any more.
func (u *undo) tidy() {
	for _, dir := range u.Made {
		_ = os.Chmod(filepath.Join(u.c.root, dir), cmp.Or(u.n.Modes[dir+"/"], 0o755))
	}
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
func (u *undo) back() (lost []string) {
	for i := len(u.Files) - 1; i >= 0; i-- {
		if !u.restore(i) {
			lost = append(lost, u.Files[i].Path)
		}
	}
	for _, dir := range slices.Backward(u.Made) {
		_ = syscall.Rmdir(filepath.Join(u.c.root, dir))
	}
	prune(u.Aside)
	prune(u.Aside + ".new")
	return lost
}

// underWay ends the name of a link next to Aside, for as long as files are moved. It
// leads to the directory they are moved in, and stays if the device program dies.
const underWay = ".under-way"

// brokeOff tells where the owner finds what an undo or a put back had replaced in this
// repository when the device program died in the middle of it. It says so once.
func (g gitDir) brokeOff(ctx context.Context) error {
	common, err := g.run(ctx, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return nil // no repository, or none to put anything into
	}
	dir := filepath.Join(common, "alex", "undone")
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		aside, is := strings.CutSuffix(filepath.Join(dir, e.Name()), underWay)
		root, err := os.Readlink(aside + underWay)
		if !is || err != nil {
			continue
		}
		release, err := gitDir{root: root}.hold(ctx, syscall.LOCK_SH)
		if err != nil {
			continue // it is still at work
		}
		_ = errors.Join(os.Remove(aside+underWay), os.RemoveAll(aside+".new"))
		release()
		if prune(aside); isDir(aside) {
			return say.Errorf("上次在 %s 里撤销或放回时，设备程序停在了一半，有的文件已经换掉。它们原来的内容在 %s 里，按原来的路径放着，要拿回来就从那里复制", root, aside)
		}
	}
	return nil
}

func (u *undo) stuck(lost []string) error {
	if u.puts {
		return say.Errorf("放回到一半停下了，这些文件没能恢复成放回前的样子：%s。放回前的内容在 %s 里，按原来的路径放着", strings.Join(lost, say.T("、")), u.Aside)
	}
	return say.Errorf("撤到一半停下了，这些文件没能恢复成撤销前的样子：%s。撤销前的内容在 %s 里，按原来的路径放着", strings.Join(lost, say.T("、")), u.Aside)
}

// placed tells whether what is at a name is what the undo has put there.
func (f undoFile) placed(name string) bool {
	info, err := os.Lstat(name)
	return err == nil && f.Put == markOf(info)
}

// restore gives a file back what it held before the undo, and tells whether it
// has that or never lost it. Whatever was in its place for a moment is kept, as
// somebody may have opened it.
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
	return rename(old, name) == nil
}

// index takes the turn out of what the owner would commit next. What he has
// staged anew since the undo began is his.
func (u *undo) index(ctx context.Context) error {
	if err := u.halfway("index", 0); err != nil || len(u.Staged) == 0 {
		return err
	}
	own := gitDir{root: u.c.root}
	itsGit, err := own.run(ctx, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return err
	}
	if info, err := os.Lstat(filepath.Join(itsGit, "index")); err == nil && !info.Mode().IsRegular() { // Git writes to where a link leads, and an executor can make one of that of its copy
		return fmt.Errorf("%s/index is not a file", itsGit)
	}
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

// unlock takes away the locks of indexes that Git had no time to when the device stopped.
func (d *Daemon) unlock() {
	locks, _ := filepath.Glob(filepath.Join(filepath.Dir(d.turnIndex("")), "*.lock"))
	for _, name := range locks {
		_ = os.Remove(name)
	}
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
