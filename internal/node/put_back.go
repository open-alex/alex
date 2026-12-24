package node

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/gob"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/open-alex/alex/internal/say"
)

// piece is one change of the conversation on its way to the owner's directory.
type piece struct {
	Change        // as the copy has it: since the start, byte for byte
	shown  entry  // the same as Git has it, to tell of the change
	from   string // its name at the start, if only the letters are big or small now

	at           string // the owner's file, by the name it has there
	now, to      entry  // what that is, and what it becomes
	mode, toMode fs.FileMode
	info         fs.FileInfo

	in   bool   // the owner has it already
	both bool   // he has changed it too, and both changes stay
	why  string // it does not go
	with string // on account of that one
}

func (p *piece) goes() bool { return !p.in && p.why == "" }

// leaves tells whether the owner has nothing by that name afterwards.
func (p *piece) leaves() bool {
	return p.goes() && p.now.Blob != "" && (p.to.Blob == "" || p.from != "")
}

// arrives tells whether a file comes to where the owner has none by that name.
func (p *piece) arrives() bool {
	return p.goes() && p.to.Blob != "" && (p.now.Blob == "" || p.from != "")
}

// standing tells how a copy stands to the directory it was made from, and what
// putting it back does there. Whatever is announced and whatever is done is read
// off this one look, so that they are the same.
type standing struct {
	own     gitDir // the copy, with its files in the index; nothing of it is left in the repository
	plain   gitDir // the owner's directory, with what Git is told to make of files on their way out
	root    string // the owner's directory
	start   string // what both began as
	tree    string // the copy now
	pieces  []*piece
	inside  []string          // in repositories within the copy, which Git does not tell of
	moved   map[string]string // files that have another name by now
	ignored []string          // files Git does not look at, which only the copy has
	alone   nowhereElse       // what stays there even with all of it put back
	stays   string            // the same, as why the copy is kept
	names   spelling          // in the owner's directory
	away    map[string]entry  // the owner's files that he has in Git only, not checked out
	told    []string          // files that Git says are not committed in the copy
	do      undoState
	modes   map[string]fs.FileMode
}

const (
	together    = "together"
	leftOut     = "left out"
	ahead       = "ahead"
	onlyInGit   = "only in git"
	unaccounted = "unaccounted"
)

// reasons a file does not go, besides those of an undo.
var reasons = map[string]string{
	changed:     say.Later("你也改了同一处，合不到一起"),
	gone:        say.Later("你那边已经没有这个文件了"),
	occupied:    say.Later("你那边这个位置上是另外的文件或目录"),
	elsewhere:   say.Later("它所在的目录，在你那边换成了别的"),
	linked:      say.Later("你那边的这个文件还有另一个名字（硬链接），换掉后两边就不再是同一份"),
	foreign:     say.Later("你那边的这个文件属于这台设备的另一个用户"),
	unreadable:  say.Later("你那边的这个文件读不出来"),
	submodule:   say.Later("它属于目录里的另一个仓库，要在那个仓库里提交并推送"),
	renamed:     say.Later("只是名字的大小写变了，而你那边这个名字下还有别的东西"),
	apart:       say.Later("它在另一块盘上，没法稳妥地换掉"),
	together:    say.Later("它要和 %s 一起放，那一个放不了"),
	leftOut:     say.Later("副本里删掉了它或者给它改了名，而你的目录没有检出它（稀疏检出），没法在你那边照做。先在你的目录里检出它，再放一次"),
	ahead:       say.Later("它在你的 Git 里已经是另外的内容了，而你的目录没有检出它（稀疏检出），没法合到一起。先在你的目录里检出它，再放一次"),
	onlyInGit:   say.Later("副本里改过它，但只在 Git 的暂存或提交里，文件没有检出（稀疏检出）。先在副本里检出它，再放一次"),
	unaccounted: say.Later("Git 说副本里改过它，但没弄清改了什么"),
}

func (p *piece) reason() string {
	if p.with != "" {
		return say.T(reasons[p.why], p.with)
	}
	return say.T(reasons[p.why])
}

// beginning is the snapshot a copy was made from, and whether that has the files
// byte for byte. A copy of an older version began as a commit.
func (rec WorktreeRecord) beginning(ctx context.Context) (start string, exact bool, err error) {
	repo := gitDir{root: rec.RepoRoot}
	if start = rec.begunFrom(ctx); start == "" {
		start, err = gitDir{root: rec.WorktreePath}.run(ctx, "merge-base", cmp.Or(repo.head(ctx), "HEAD"), "HEAD")
		return start, false, err
	}
	message, err := repo.run(ctx, "log", "-1", "--format=%s", start)
	return start, message == exactCopy, err
}

func (rec WorktreeRecord) stands(ctx context.Context) (_ *standing, done func(), err error) {
	s := &standing{root: rec.RepoRoot, names: spelling{}, modes: map[string]fs.FileMode{}}
	copied, exact := gitDir{root: rec.WorktreePath}, false
	if s.start, exact, err = rec.beginning(ctx); err != nil {
		return nil, nil, err
	}
	index, err := copied.run(ctx, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return nil, nil, err
	}
	var over func()
	if s.own, over, err = copied.live(ctx, index, "HEAD"); err != nil {
		return nil, nil, err
	}
	defer func() {
		if err != nil {
			over()
		}
	}()
	s.plain = gitDir{root: rec.RepoRoot, env: s.own.env}
	known := ""
	if exact {
		look := lookAt(ctx, rec.RepoRoot).dir(copied.root)
		s.own.flags, s.own.env = look.flags, append(look.env, s.own.env...)
		if known, err = copied.known(ctx); err != nil {
			return nil, nil, err
		}
	}
	here, err := s.own.since(ctx, s.start, known)
	if err != nil {
		return nil, nil, err
	}
	s.tree, s.inside = here.tree, here.inside
	work, err := s.own.changed(ctx, s.start, here.tree)
	if err != nil {
		return nil, nil, err
	}
	if s.moved, err = s.own.moves(ctx, s.start, here.tree); err != nil {
		return nil, nil, err
	}
	if s.ignored, err = s.own.ignoredWithin(ctx); err != nil {
		return nil, nil, err
	}
	if s.alone, err = rec.nowhereElse(ctx, exact, work); err != nil {
		return nil, nil, err
	} else if len(s.alone.said) > 0 {
		s.stays = say.T("%s（只有副本里有）", strings.Join(s.alone.said, say.T("；")))
	}
	if s.away, err = (gitDir{root: s.root}).away(ctx); err != nil {
		return nil, nil, err
	}
	before := s.start
	if rec.begunFrom(ctx) != "" {
		before += "^"
	}
	hidden, err := copied.onlyInGit(ctx, before)
	if err != nil {
		return nil, nil, err
	}
	work = slices.DeleteFunc(work, func(c Change) bool {
		return slices.ContainsFunc(hidden, func(h Change) bool { return h.Path == c.Path })
	})
	for _, c := range hidden {
		s.pieces = append(s.pieces, &piece{Change: c, shown: c.Is, why: onlyInGit})
	}
	raw, first := make([]entry, len(work)), map[string]entry{}
	for i, c := range work {
		raw[i], first[c.Path] = c.Is, c.Was
	}
	if err = s.own.exactly(ctx, work, raw); err != nil {
		return nil, nil, err
	}
	for i, c := range work {
		p := &piece{Change: c, shown: c.Is}
		if p.Is = raw[i]; exact {
			p.shown = p.Is
		}
		if from := here.was[c.Path]; c.Was.Blob == "" && first[from].Blob != "" {
			p.from, p.Was = from, first[from]
		}
		switch {
		case p.Is == p.Was && p.from == "", here.twice[c.Path], p.Is.Blob == "" && here.renamed(c.Path):
			continue
		case c.Was.Mode == gitlink && c.Is.Blob == "": // an empty directory stood for it
			if known, _ := s.own.run(ctx, "rev-parse", "--verify", "-q", before+":"+c.Path); known == "" {
				continue
			}
		}
		if err = s.compare(ctx, p); err != nil {
			return nil, nil, err
		}
		s.pieces = append(s.pieces, p)
	}
	if s.told, err = copied.uncommitted(ctx); err != nil {
		return nil, nil, err
	}
	missed, err := s.passedOver(ctx, here)
	if err != nil {
		return nil, nil, err
	}
	for _, name := range missed {
		s.pieces = append(s.pieces, &piece{Change: Change{Path: name}, why: unaccounted})
	}
	return s, over, s.fit(ctx)
}

// onlyInGit finds changes of the conversation that are staged or committed and not
// on the disk, because Git is to check out some directories only.
func (g gitDir) onlyInGit(ctx context.Context, before string) ([]Change, error) {
	away, err := g.away(ctx)
	if err != nil || len(away) == 0 {
		return nil, err
	}
	was, err := g.entries(ctx, "ls-tree", "-r", "-z", before)
	var changed []Change
	for _, name := range slices.Sorted(maps.Keys(away)) {
		if is := away[name]; is != was[name] {
			changed = append(changed, Change{Path: name, Was: was[name], Is: is})
		}
	}
	return changed, err
}

// passedOver finds the files Git calls changed that none of what was worked out is
// about, and that are not just as the copy began either.
func (s *standing) passedOver(ctx context.Context, here reading) (names []string, err error) {
	known := map[string]bool{}
	for _, p := range s.pieces {
		known[p.Path], known[p.from] = true, true
	}
	for _, name := range slices.Concat(s.inside, s.alone.names) {
		known[strings.TrimSuffix(name, "/")] = true
	}
	for is, was := range here.was {
		known[is], known[was] = true, true
	}
	var first map[string]entry
	for _, name := range s.told {
		name = strings.TrimSuffix(name, "/")
		if known[name] || here.twice[name] {
			continue
		}
		if first == nil {
			if first, err = s.own.entries(ctx, "ls-tree", "-r", "-z", s.start); err != nil {
				return nil, err
			}
		}
		is, _, info, err := at(filepath.Join(s.own.root, name), s.start)
		if err != nil && !absent(err) {
			return nil, err
		}
		if info != nil && info.IsDir() && first[name].Mode != gitlink { // no file, and Git tells of those in it
			is = entry{}
		}
		if was := first[name]; is.Blob != was.Blob && defaultModes[is.Mode] != 0 { // as Git takes it
			if is.Blob, err = s.own.run(ctx, "hash-object", "--", name); err != nil {
				return nil, err
			}
		}
		if is != first[name] {
			names = append(names, name)
		}
	}
	return names, nil
}

// astray finds what is in the copy and not just so in the owner's directory, once
// all of it should be there. Nothing but the two disks is asked: the copy is about
// to go, and whatever was worked out before may have been wrong.
func (s *standing) astray() (names []string, err error) {
	for _, p := range s.pieces {
		is, _, _, err := at(filepath.Join(s.own.root, p.Path), s.start)
		if err != nil && !absent(err) {
			return nil, err
		}
		his, _, _, err := at(filepath.Join(s.root, p.Path), s.start)
		if err != nil && !absent(err) {
			return nil, err
		}
		if s.plain.behind(p.Path) {
			his = entry{} // what a link of his leads to is not in his directory
		}
		if p.both {
			is.Blob = p.to.Blob
		}
		dir := is.Blob == "" && his.Mode == "other" // of files that came in the place of it
		if !dir && (his.Blob != is.Blob || his.Mode != is.Mode && his.Mode != p.to.Mode) {
			names = append(names, p.Path)
		}
	}
	return names, nil
}

// known is the index of a copy as it began, which goes with the copy.
func (g gitDir) known(ctx context.Context) (string, error) {
	return g.run(ctx, "rev-parse", "--path-format=absolute", "--git-path", "alex-known")
}

// reading is what a look at a copy finds.
type reading struct {
	tree   string            // its files, by the names they have on the disk
	was    map[string]string // the names Git still has some of them by
	twice  map[string]bool   // names that are one file on this disk, together with another one
	inside []string
}

func (r reading) renamed(name string) bool {
	for _, was := range r.was {
		if was == name {
			return true
		}
	}
	return false
}

// since takes down how a copy has its files now. The index begins with what was
// there at the start, and what the conversation has added by hand: whatever Git was
// told to ignore, a file from then is gone only if it is not there, and one it was
// told to keep is not left out. What is new and a repository by itself is, as it
// would come as nothing but its number; and one in a directory he has, Git does
// not mention at all. known is the index that has read the files
// as they were at the start: the one of the copy goes by what a filter has left of
// them, and by their age from then on.
func (g gitDir) since(ctx context.Context, start, known string) (r reading, err error) {
	fold, err := oneFile(filepath.Join(g.root, ".git"), filepath.Join(g.root, ".GIT"))
	if err != nil {
		return r, err
	}
	g.flags = append(slices.Clip(g.flags), "-c", fmt.Sprint("core.ignoreCase=", fold))
	if err := g.unmark(ctx); err != nil {
		return r, err
	}
	added, err := g.list(ctx, "ls-files", "-s", "-z")
	if err != nil {
		return r, err
	}
	if known != "" {
		if err := g.instead(ctx, known); err != nil {
			return r, err
		}
	}
	if _, err := g.run(ctx, "read-tree", "--reset", start); err != nil {
		return r, err
	}
	if err := g.also(ctx, added, fold); err != nil {
		return r, err
	}
	loose, err := g.list(ctx, "ls-files", "-o", "--exclude-standard", "-z")
	if err != nil {
		return r, err
	}
	for _, name := range loose {
		if strings.HasSuffix(name, "/") {
			r.inside = append(r.inside, name)
		}
	}
	if r.tree, err = g.now(ctx, r.inside...); err != nil {
		return r, err
	}
	there, err := g.entries(ctx, "ls-files", "-s", "-z")
	if err != nil {
		return r, err
	}
	if loose, err = g.list(ctx, "ls-files", "-o", "--exclude-standard", "-z"); err != nil {
		return r, err
	}
	dirs := map[string]bool{".": true}
	for name := range there {
		for dir := path.Dir(name); !dirs[dir]; dir = path.Dir(dir) {
			if dirs[dir] = true; isRepository(filepath.Join(g.root, dir)) {
				loose = append(loose, dir+"/")
			}
		}
	}
	for _, name := range loose {
		if strings.HasSuffix(name, "/") && !slices.Contains(r.inside, name) {
			r.inside = append(r.inside, name)
		}
	}
	slices.Sort(r.inside)
	names, moved := spelling{}, []Change{}
	r.was, r.twice = map[string]string{}, map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(there)) {
		if there[name].Mode == gitlink {
			r.inside = append(r.inside, g.unseen(name)...)
		}
		if !fold {
			continue
		}
		if is := cased(name, names.of(g.root, name)); is == name {
			continue
		} else if _, too := there[is]; too {
			r.twice[name] = true
		} else {
			r.was[is] = name
			moved = append(moved, Change{Path: name, Was: there[name]}, Change{Path: is, Is: there[name]})
		}
	}
	if len(moved) > 0 {
		r.tree, err = g.with(ctx, r.tree, moved, is)
	}
	return r, err
}

func isRepository(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, ".git"))
	return err == nil
}

// instead has another index in the place of the one at hand, and the same files not
// checked out as with that.
func (g gitDir) instead(ctx context.Context, known string) error {
	_, away, err := g.marked(ctx)
	if err != nil {
		return err
	}
	if err := copyIndex(known, g.index); errors.Is(err, os.ErrNotExist) { // so it reads all of them
		_, err = g.run(ctx, "read-tree", "--empty")
		return err
	} else if err != nil {
		return err
	}
	there, gone, err := g.marked(ctx)
	if err != nil {
		return err
	}
	if err := g.mark(ctx, append(there, gone...), "--no-assume-unchanged", "--no-skip-worktree"); err != nil {
		return err
	}
	files, err := g.list(ctx, "ls-files", "-z")
	if err != nil {
		return err
	}
	return g.mark(ctx, slices.DeleteFunc(away, func(name string) bool {
		_, has := slices.BinarySearch(files, name)
		return !has
	}), "--skip-worktree")
}

func (g gitDir) mark(ctx context.Context, files []string, flags ...string) error {
	if len(files) == 0 {
		return nil
	}
	for _, flag := range flags {
		if _, err := g.ask(ctx, strings.Join(files, "\x00")+"\x00", "update-index", flag, "-z", "--stdin"); err != nil {
			return err
		}
	}
	return nil
}

// lookFor has Git know of files that are about to go. One that is there although the
// sparse checkout leaves it out has a mark, which Git takes back by itself once it
// comes across the file. Had it not until then, it would never say that it is gone.
func (g gitDir) lookFor(ctx context.Context, files []string) error {
	if len(files) == 0 {
		return nil
	}
	if sparse, _ := g.run(ctx, "config", "--type=bool", "core.sparseCheckout"); sparse != "true" {
		return nil // then the owner has marked them himself
	}
	g.flags = append(slices.Clip(g.flags), "-c", "sparse.expectFilesOutsideOfPatterns=true") // or it does not tell
	lines, err := g.list(ctx, "ls-files", "-t", "-z")
	if err != nil {
		return err
	}
	marked := map[string]bool{}
	for _, line := range lines {
		if name, ok := strings.CutPrefix(line, "S "); ok {
			marked[name] = true
		}
	}
	return g.mark(ctx, slices.DeleteFunc(files, func(name string) bool { return !marked[name] }), "--no-skip-worktree")
}

// also has the index hold more files, if they are there and it has no such name.
func (g gitDir) also(ctx context.Context, files []string, fold bool) error {
	known, err := g.list(ctx, "ls-files", "-z")
	if err != nil {
		return err
	}
	letters := func(name string) string { return name }
	if fold {
		letters = strings.ToLower
	}
	has := map[string]bool{}
	for _, name := range known {
		has[letters(name)] = true
	}
	var more strings.Builder
	for _, line := range files {
		if _, name, _ := strings.Cut(line, "\t"); has[letters(name)] || strings.HasPrefix(line, gitlink) || g.behind(name) {
			continue
		} else if info, err := os.Lstat(filepath.Join(g.root, name)); err == nil && !info.IsDir() {
			more.WriteString(line + "\x00")
		}
	}
	if more.Len() > 0 {
		_, err = g.ask(ctx, more.String(), "update-index", "--add", "--replace", "-z", "--index-info")
	}
	return err
}

// unseen lists files in the place of a repository that was never checked out.
// Git takes them for that one's and does not mention them.
func (g gitDir) unseen(name string) (files []string) {
	if _, err := os.Lstat(filepath.Join(g.root, name, ".git")); err == nil {
		return nil
	}
	_ = filepath.WalkDir(filepath.Join(g.root, name), func(file string, e fs.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			file, _ = filepath.Rel(g.root, file)
			files = append(files, file)
		}
		return nil
	})
	return files
}

// unmark has Git look at files again it was told to take no notice of. Those that
// are not checked out stay out.
func (g gitDir) unmark(ctx context.Context) error {
	marked, _, err := g.marked(ctx)
	if err != nil {
		return err
	}
	return g.mark(ctx, marked, "--no-assume-unchanged", "--no-skip-worktree")
}

// moves finds the files that have another name by now, changed a little or not.
func (g gitDir) moves(ctx context.Context, from, to string) (map[string]string, error) {
	fields, err := g.list(ctx, "diff-tree", "-r", "-M", "--diff-filter=R", "--raw", "-z", "--no-abbrev", from, to)
	moved := map[string]string{}
	for f := range slices.Chunk(fields, 3) {
		if len(f) == 3 {
			moved[f[1]] = f[2]
		}
	}
	return moved, err
}

// of is how the disk writes a name that leads to something there.
func (s spelling) of(root, name string) string {
	dir, base := path.Dir(name), path.Base(name)
	if dir != "." {
		dir = s.of(root, dir)
	}
	name = path.Join(dir, base)
	names := s.in(root, dir)
	if _, ok := slices.BinarySearch(names, base); ok {
		return name
	}
	info, err := os.Lstat(filepath.Join(root, name))
	if err != nil {
		return name
	}
	var others []string
	for _, other := range names {
		if o, err := os.Lstat(filepath.Join(root, dir, other)); err != nil || !os.SameFile(info, o) {
			continue
		} else if others = append(others, path.Join(dir, other)); strings.EqualFold(base, other) {
			return others[len(others)-1]
		}
	}
	if len(others) != 1 { // a second name of the file may be as good
		return name
	}
	return others[0]
}

// cased is a name with its letters big or small as in another spelling. That one
// may also have its accents put together in another way, which Git does not mind.
func cased(name, other string) string {
	a, b := strings.Split(name, "/"), strings.Split(other, "/")
	for i := range a {
		if strings.EqualFold(a[i], b[i]) {
			a[i] = b[i]
		}
	}
	return strings.Join(a, "/")
}

// compare finds out what a change means for what the owner has there now.
func (s *standing) compare(ctx context.Context, p *piece) (err error) {
	if p.at = p.Path; p.Was.Mode == gitlink || p.Is.Mode == gitlink {
		p.why = submodule
		return nil
	}
	if name := cmp.Or(p.from, p.Path); !s.plain.behind(name) {
		p.at = s.names.of(s.root, name)
		if p.now, p.mode, p.info, err = at(filepath.Join(s.root, p.at), p.Was.Blob+p.Is.Blob); err != nil {
			p.why = unreadable
			return nil
		}
	}
	if p.from != "" && cased(p.from, p.at) == p.Path { // he has given it that name too
		p.from = ""
	}
	if has, away := s.away[cmp.Or(p.from, p.Path)]; away && p.info == nil {
		switch {
		case p.Is.Blob == "", p.from != "":
			p.why = leftOut
		case has == p.Was, has == p.shown:
			p.to = p.Is
			return s.allow(p)
		default:
			p.why = ahead
		}
		return nil
	}
	base := p.Was
	if p.now != base && defaultModes[p.now.Mode] != 0 && defaultModes[base.Mode] != 0 {
		if base.Blob, err = s.checkedOut(ctx, p.at, base.Blob, p.now.Blob); err != nil {
			return err
		}
	}
	switch {
	case p.now == p.Is && p.from == "", p.info != nil && p.info.IsDir() && p.Is.Blob == "":
		p.in = true
		return nil
	case p.now.Blob != "" && (p.from != "" || p.Is.Blob == "") && cased(cmp.Or(p.from, p.Path), p.at) != cmp.Or(p.from, p.Path):
		p.why = renamed
	case p.info != nil && p.info.IsDir() && p.Was.Blob == "": // it may go
		p.at, p.now, p.info, p.to = p.Path, entry{}, nil, p.Is
	case p.now == base:
		p.to = p.Is
	case p.now.Blob == "":
		p.why = gone
	case p.Was.Blob == "", p.info.IsDir():
		p.why = occupied
	default:
		if err := s.merge(ctx, p, base); err != nil || p.in {
			return err
		}
	}
	if p.why != "" {
		return nil
	}
	return s.allow(p)
}

// allow settles what the owner may do with the file afterwards, and whether it can
// be his at all.
func (s *standing) allow(p *piece) error {
	if defaultModes[p.to.Mode] != 0 { // Git knows two permissions only
		if p.toMode = p.mode; p.Is.Mode != p.Was.Mode || p.now.Blob == "" {
			info, err := os.Lstat(filepath.Join(s.own.root, p.Path))
			if err != nil {
				return err
			}
			p.toMode = permissions(info)
		}
		if p.to.Mode = "100644"; p.toMode&0o100 != 0 {
			p.to.Mode = "100755"
		}
	}
	p.why = (&undoFile{Change: Change{Path: p.at, Was: p.to, Is: p.now}, info: p.info}).owned()
	return nil
}

// behind tells whether a name leads through something that is no directory. What a
// link leads to is somewhere else.
func (g gitDir) behind(name string) bool {
	for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
		if info, err := os.Lstat(filepath.Join(g.root, dir)); err == nil && !info.IsDir() {
			return true
		}
	}
	return false
}

// checkedOut is what Git makes of a file on its way to the owner's disk, which may
// be more than it has of it, or have other line ends. now is what is there: Git
// may take it for the same all the same, and unless a filter leaves something out
// of it on its way back, it is.
func (s *standing) checkedOut(ctx context.Context, name, blob, now string) (string, error) {
	if same, err := s.plain.run(ctx, "hash-object", "--", name); err != nil {
		return "", err
	} else if same == blob {
		filter, err := s.plain.run(ctx, "check-attr", "-z", "filter", "--", name)
		if about := strings.Split(filter, "\x00"); err != nil || len(about) > 2 && (about[2] == "unspecified" || about[2] == "unset") {
			return now, err
		}
	}
	give := s.plain.command(ctx, "cat-file", "--filters", "--path="+name, blob)
	keep := s.plain.command(ctx, "hash-object", "-w", "--stdin")
	var out bytes.Buffer
	pipe, err := give.StdoutPipe()
	if err != nil {
		return "", err
	}
	keep.Stdin, keep.Stdout = pipe, &out
	if err := give.Start(); err != nil {
		return "", err
	}
	err = keep.Run()
	if give.Wait() != nil { // the filter is not at hand
		return blob, ctx.Err()
	}
	return strings.TrimSpace(out.String()), err
}

// merge makes one file of what the owner and the conversation have made of it.
func (s *standing) merge(ctx context.Context, p *piece, base entry) error {
	if p.why = changed; p.Is.Blob == "" || defaultModes[p.now.Mode] == 0 {
		return nil
	}
	theirs, err := s.own.run(ctx, "hash-object", "-w", "--no-filters", "--", filepath.Join(s.root, p.at))
	if err != nil {
		return err
	} else if theirs != p.now.Blob {
		return say.Errorf("%s 刚刚又变了", p.at)
	}
	is, clean, err := s.own.mergeText(ctx, Change{Path: p.Path, Was: base, Is: p.Is}, p.now)
	if err != nil || !clean {
		return err
	}
	p.why, p.to, p.both = "", is, true
	p.in = is == p.now && p.from == ""
	return nil
}

// room is how a file gets to a name where the owner has none.
type room struct {
	name       string
	made, gone []string // directories for it, and those in the place of which something comes
}

// inTheWay finds what the owner has where a new file is to be. What leaves for it
// is not in its way, nor is a directory once nothing else is in it. A file whose
// name is only written in another way wants the directories written so, too.
func (s *standing) inTheWay(p *piece, leaving map[string]bool) (r room, why string) {
	parts := strings.Split(p.Path, "/")
	r.name = "."
	for i, part := range parts {
		next, last := path.Join(r.name, part), i == len(parts)-1
		info, err := os.Lstat(filepath.Join(s.root, next))
		if err == nil {
			there := s.names.of(s.root, next)
			another := cased(next, there) != next
			gone, empty := []string(nil), false
			if info.IsDir() && (last || another) {
				gone, empty = s.emptied(there, leaving)
			}
			switch {
			case info.IsDir() && !last && (!another || !empty && p.from == ""):
				r.name = there
				continue
			case info.IsDir() && empty:
				r.gone = gone
			case info.IsDir() && !last:
				return r, renamed
			case info.IsDir() || !leaving[there] && last:
				return r, occupied
			case !leaving[there]:
				return r, elsewhere
			}
		} else if !absent(err) {
			return r, unreadable
		}
		for _, part := range parts[i : len(parts)-1] {
			r.name = path.Join(r.name, part)
			r.made = append(r.made, r.name)
		}
		r.name = path.Join(r.name, parts[len(parts)-1])
		return r, ""
	}
	return r, occupied
}

// emptied lists a directory and those in it, the inner ones first, if nothing but
// what leaves is in them.
func (s *standing) emptied(dir string, leaving map[string]bool) (dirs []string, ok bool) {
	entries, err := os.ReadDir(filepath.Join(s.root, dir))
	for _, e := range entries {
		name := path.Join(dir, e.Name())
		if !e.IsDir() {
			ok = leaving[name]
		} else if deeper, empty := s.emptied(name, leaving); empty {
			dirs, ok = append(dirs, deeper...), true
		} else {
			ok = false
		}
		if !ok {
			return nil, false
		}
	}
	return append(dirs, dir), err == nil && len(entries) > 0
}

// fit leaves out what cannot go, together with what makes no sense without it,
// and lays down what is to be done with the rest.
func (s *standing) fit(ctx context.Context) error {
	common, err := gitDir{root: s.root}.run(ctx, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return err
	}
	here := disk(common)
	for _, p := range s.pieces {
		if p.goes() && disk(filepath.Join(s.root, p.at)) != here {
			p.why = apart
		}
	}
	rooms, leaving := map[*piece]room{}, map[string]bool{}
	for again := true; again; {
		again = false
		clear(leaving)
		for _, p := range s.pieces {
			if p.leaves() {
				leaving[p.at] = true
			}
		}
		for _, p := range s.pieces {
			if p.arrives() {
				rooms[p], p.why = s.inTheWay(p, leaving)
				again = again || p.why != ""
			}
		}
		for _, p := range s.pieces {
			if p.leaves() && p.to.Blob == "" {
				if p.with = s.lacks(p); p.with != "" {
					p.why, again = together, true
				}
			}
		}
	}
	s.do.Aside = filepath.Join(common, "alex", "undone")
	made, gone, empty := map[string]bool{}, map[string]bool{}, map[string]bool{}
	var rest []undoFile
	for _, p := range s.pieces {
		if !p.goes() {
			continue
		}
		f := undoFile{Change: Change{Path: p.at, Was: p.to, Is: p.now}, WasMode: p.toMode, IsMode: p.mode, info: p.info}
		if p.info != nil {
			s.do.Size += p.info.Size()
		}
		if p.leaves() {
			f.Was, f.WasMode = entry{}, 0
			s.do.Files = append(s.do.Files, f)
			for dir := path.Dir(p.at); dir != "."; dir = path.Dir(dir) {
				if _, err := os.Lstat(filepath.Join(s.own.root, dir)); absent(err) {
					empty[dir] = true
				}
			}
		} else if !p.arrives() {
			rest = append(rest, f)
		}
		if p.arrives() {
			rest = append(rest, undoFile{Change: Change{Path: rooms[p].name, Was: p.to}, WasMode: p.toMode})
			for _, dir := range rooms[p].made {
				made[dir] = true
				if err := (*turnNote)(nil).mode(s.modes, s.own.root, dir+"/", 0o755); err != nil {
					return err
				}
			}
			for _, dir := range rooms[p].gone {
				gone[dir] = true
				if err := (*turnNote)(nil).mode(s.modes, s.root, dir+"/", 0o755); err != nil {
					return err
				}
			}
		}
	}
	maps.DeleteFunc(empty, func(dir string, _ bool) bool { return gone[dir] })
	s.do.Way, s.do.Files = len(s.do.Files), append(s.do.Files, rest...)
	s.do.Made, s.do.Gone, s.do.Empty = slices.Sorted(maps.Keys(made)), slices.Sorted(maps.Keys(gone)), slices.Sorted(maps.Keys(empty))
	slices.Reverse(s.do.Gone)
	slices.Reverse(s.do.Empty)
	return nil
}

// lacks finds the file that is to be instead of one that leaves, and does not come.
func (s *standing) lacks(p *piece) string {
	for _, q := range s.pieces {
		if q.why != "" && q.Is.Blob != "" && (s.moved[p.Path] == q.Path || strings.HasPrefix(p.Path, q.Path+"/") || strings.HasPrefix(q.Path, p.Path+"/")) {
			return q.Path
		}
	}
	return ""
}

// left names what the copy has and the owner's directory has not.
func (s *standing) left() []string {
	var names []string
	for _, p := range s.pieces {
		if !p.in {
			names = append(names, p.Path)
		}
	}
	return append(names, s.inside...)
}

// clash names what does not go, and says why.
func (s *standing) clash() (names []string, why map[string]string) {
	why = map[string]string{}
	for _, p := range s.pieces {
		if p.why != "" {
			names, why[p.Path] = append(names, p.Path), p.reason()
		}
	}
	for _, name := range s.inside {
		names, why[name] = append(names, name), say.T(reasons[submodule])
	}
	return names, why
}

// going names the files that go: all of them, those both have changed, and those
// the owner has no more afterwards, with their new name if they have one.
func (s *standing) going() (all, both, less []string) {
	for _, p := range s.pieces {
		if !p.goes() {
			continue
		}
		if all = append(all, p.Path); p.both {
			both = append(both, p.Path)
		}
		if p.to.Blob != "" {
			continue
		} else if to := s.moved[p.Path]; to != "" {
			less = append(less, say.T("%s（改名为 %s）", p.Path, to))
		} else {
			less = append(less, p.Path)
		}
	}
	return all, both, less
}

// lets tells whether the copy may go once all this is done.
func (s *standing) lets() bool {
	names, _ := s.clash()
	return len(names) == 0 && s.stays == ""
}

// key stands for all that putting it back does, and for the files that go with the
// copy.
func (s *standing) key() string {
	sum := sha256.New()
	for _, p := range s.pieces {
		if p.in { // nothing is done about it, and with other rules Git tells of it only while it is new
			continue
		}
		_, _ = fmt.Fprintf(sum, "%q %q %q %v %v %v %v %q\x00", p.Path, p.from, p.at, p.Is, p.now, p.to, p.toMode, p.why)
	}
	_, _ = fmt.Fprintf(sum, "%q %q", s.inside, s.stays)
	return hex.EncodeToString(sum.Sum(nil)[:8]) + "." + s.own.keyOf(s.ignored)
}

// agree refuses unless the owner has seen which of his files would be gone, and
// what goes with the copy. seen is the key of what he was shown, if he was.
func (s *standing) agree(seen string, keep bool) error {
	_, _, less := s.going()
	ignored := s.ignored
	if keep || !s.lets() || seen == AnyIgnored {
		ignored = nil
	}
	var said []string
	if len(less) > 0 {
		said = append(said, say.T("会从你的目录里删掉 %s", someFiles(less)))
	}
	if len(ignored) > 0 {
		said = append(said, say.T("副本里还有 Git 忽略的 %s，会跟着副本一起删掉", someFiles(ignored)))
	}
	list := strings.Join(said, say.T("；"))
	if seen == "" || seen == AnyIgnored {
		if len(said) > 0 {
			return say.Errorf("%s。请看过再确认", list)
		}
		return nil
	}
	did, ofCopy, _ := strings.Cut(seen, ".")
	does, copyNow, _ := strings.Cut(s.key(), ".")
	switch {
	case did == does && (len(ignored) == 0 || ofCopy == copyNow):
		return nil
	case len(said) > 0:
		return say.Errorf("和刚才列出的不一样了，现在%s。请重新看过再确认", list)
	}
	return say.Errorf("和刚才列出的不一样了，请重新看过再确认")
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

// putBacks is where a put back that is under way keeps what it takes to go back.
// Whoever finds it can do that, the device or the Hub on the same machine.
func (g gitDir) putBacks(ctx context.Context) (string, error) {
	common, err := g.run(ctx, "rev-parse", "--path-format=absolute", "--git-common-dir")
	return filepath.Join(common, "alex", "putting-back"), err
}

// underWay is such a note.
type underWay struct {
	Root string // the directory it brings files to
	Note turnNote
}

// save writes the note, or does away with it once there is nothing to go back to.
func (u *undo) save() error {
	if u.n.Undo == nil {
		if err := os.Remove(u.file); !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(u.file), 0o700); err != nil {
		return err
	}
	out, err := os.CreateTemp(filepath.Dir(u.file), "*.new")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(out.Name()) }()
	err = gob.NewEncoder(out).Encode(underWay{u.c.root, u.n})
	if err = errors.Join(err, out.Sync(), out.Close()); err != nil {
		return err
	}
	return os.Rename(out.Name(), u.file)
}

// bring does what was laid down: all of it, or nothing. What the owner had in the
// place of it is kept in the directory it names.
func (rec WorktreeRecord) bring(ctx context.Context, s *standing) (aside string, err error) {
	dir, err := gitDir{root: rec.RepoRoot}.putBacks(ctx)
	if err != nil {
		return "", err
	}
	var leave []string
	for _, p := range s.pieces {
		if p.leaves() {
			leave = append(leave, cmp.Or(p.from, p.Path))
		}
	}
	if err := (gitDir{root: rec.RepoRoot}).lookFor(ctx, leave); err != nil {
		return "", err
	}
	ended, err := rec.note(ctx)
	if err != nil {
		return "", err
	}
	defer ended()
	u := undo{undoState: &s.do, c: turnChanges{root: rec.RepoRoot}, n: turnNote{Modes: s.modes}, g: s.own, hook: rec.hook,
		file: filepath.Join(dir, sanitizeRefSegment(filepath.Base(rec.WorktreePath)))}
	if err := u.files(ctx); err != nil {
		return "", err
	}
	u.n.Undo = nil
	if err := u.keep(ctx); err != nil {
		Log.Printf("something in %s that is over will be looked at once more: %v", rec.RepoRoot, err)
	}
	if prune(u.Aside); !isDir(u.Aside) {
		return "", nil
	}
	return u.Aside, nil
}

// settlePutBacks ends what broke off while files were put back into a directory:
// if not all of them are in, all is as it was before. The caller has the directory
// to himself. What the owner has made of a file meanwhile stays, and once he was
// told where the other one is there is nothing left to do about it.
func settlePutBacks(ctx context.Context, root string, tell bool) error {
	dir, err := gitDir{root: root}.putBacks(ctx)
	if err != nil {
		return err
	}
	notes, _ := os.ReadDir(dir)
	for _, e := range notes {
		if strings.HasSuffix(e.Name(), ".new") {
			continue
		}
		u, err := readPutBack(filepath.Join(dir, e.Name()))
		if err != nil {
			return err
		}
		if same, err := oneFile(u.c.root, root); err != nil || !same {
			continue
		}
		lost := u.settle(ctx)
		his := func(i int) bool { // he has something else there
			name, _, old := u.names(i)
			_, err := os.Lstat(name)
			_, e := os.Lstat(old)
			return !slices.Contains(lost, u.Files[i].Path) || err == nil && e == nil
		}
		all := true
		for i := range u.Files {
			all = all && his(i)
		}
		if len(lost) == 0 || tell && all {
			u.n.Undo = nil
			err = u.keep(ctx)
		}
		if len(lost) > 0 {
			return u.stuck(lost)
		} else if err != nil {
			return err
		}
	}
	return nil
}

func readPutBack(name string) (*undo, error) {
	in, err := os.Open(name) // #nosec G304 -- its own
	if err != nil {
		return nil, err
	}
	defer func() { _ = in.Close() }()
	var w underWay
	if err := gob.NewDecoder(in).Decode(&w); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return &undo{undoState: w.Note.Undo, c: turnChanges{root: w.Root}, n: w.Note, file: name}, nil
}

// mend settles what broke off in a directory, if there is such a thing.
func mend(ctx context.Context, root string, tell bool) error {
	dir, err := gitDir{root: root}.putBacks(ctx)
	if err != nil {
		return nil // no repository, or none to put anything into
	}
	if notes, _ := os.ReadDir(dir); len(notes) == 0 {
		return nil
	}
	release, err := gitDir{root: root}.hold(ctx, syscall.LOCK_EX)
	if err != nil {
		return err
	}
	defer release()
	return settlePutBacks(ctx, root, tell)
}

// settlePutBacks is for a device that starts, before anything new begins.
func (d *Daemon) settlePutBacks(ctx context.Context) (all error) {
	rows, err := d.journal.db.QueryContext(ctx, `SELECT DISTINCT repo_root FROM active_worktrees`)
	if err != nil {
		return err
	}
	var roots []string
	for rows.Next() {
		var root string
		if err := rows.Scan(&root); err != nil {
			all = errors.Join(all, err)
		}
		roots = append(roots, root)
	}
	all = errors.Join(all, rows.Err(), rows.Close())
	for _, root := range roots {
		if isDir(root) {
			all = errors.Join(all, mend(ctx, root, false))
		}
	}
	return all
}
