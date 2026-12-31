package node

import (
	"context"
	"crypto/sha256"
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

	"github.com/open-alex/alex/internal/say"
)

// piece is one change of the conversation on its way to the owner's directory.
type piece struct {
	Change // as the copy has it, since the start

	now, to      entry // what the owner has there, and what it becomes
	mode, toMode fs.FileMode
	info         fs.FileInfo

	in   bool   // the owner has it already
	both bool   // he has changed it too, and both changes stay
	met  bool   // in the same place, and the conversation has put the two together
	why  string // it does not go
	with string // on account of that one
}

func (p *piece) goes() bool { return !p.in && p.why == "" }

// standing tells how a copy stands to the directory it was made from, and what
// putting it back does there. Whatever is announced and whatever is done is read
// off this one look, so that they are the same.
type standing struct {
	beginning
	base           string // the initial snapshot, or the commit already held by a repository branch
	savedBranch    string // a local branch that holds the copy's HEAD
	head, original string // the commits used to select the comparison base
	exact          bool   // the files were read byte for byte

	has     map[string]entry // what the owner has got of the copy before, as it was there then
	own     gitDir           // the copy, with its files in the index; nothing of it is left in the repository
	root    string           // the owner's directory
	tree    string           // the copy now
	pieces  []*piece
	inside  []string          // in repositories within the copy, which Git does not tell of
	moved   map[string]string // files that have another name by now
	ignored []string          // files Git does not look at, which only the copy has
	names   spelling          // in the owner's directory
	do      undoState
	modes   map[string]fs.FileMode
}

const (
	together  = "together"
	indexOnly = "index-only"
	draftOnly = "draft-only"
)

// reasons a file does not go, besides those of an undo.
var reasons = map[string]string{
	changed:    say.Later("你的目录里同一处也改过了，合不到一起"),
	gone:       say.Later("你那边已经没有这个文件了"),
	occupied:   say.Later("你那边这个位置上是另外的文件或目录"),
	elsewhere:  say.Later("它所在的目录，在你那边换成了别的"),
	unreadable: say.Later("你那边的这个文件读不出来"),
	submodule:  say.Later("它属于目录里的另一个仓库，要在那个仓库里提交并推送"),
	renamed:    say.Later("名字在两边的写法不一样（大小写或重音符号），请自己改"),
	draftOnly:  say.Later("这是开副本时已有的未跟踪文件，已保留原目录里的版本"),
	indexOnly:  say.Later("暂存区里还有一份不同的内容，请先在副本里处理"),
	together:   say.Later("它要和 %s 一起放，那一个放不了"),
}

func (p *piece) reason() string {
	if p.with != "" {
		return say.T(reasons[p.why], p.with)
	}
	return say.T(reasons[p.why])
}

// stuck tells whether it does not go for what the owner has made of it, which the
// conversation can put together with its own.
func (p *piece) stuck() bool { return p.why == changed || p.why == gone || p.why == occupied }

// A copy starts detached. Once it switches branches, bringing back the whole
// difference from its initial snapshot would also bring the branch's history.
// A detached commit on top of that branch still belongs to the copy.
func (s *standing) comparisonBase(ctx context.Context, g gitDir) error {
	s.base = s.start
	original := s.start
	if s.kind != olderCopy {
		original += "^"
	}
	refs, err := g.run(ctx, "rev-parse", "HEAD", original, "--symbolic-full-name", "HEAD")
	if err != nil {
		return err
	}
	parts := strings.Split(refs, "\n")
	if len(parts) != 3 {
		return fmt.Errorf("cannot determine copy HEAD")
	}
	head, start, name := parts[0], parts[1], parts[2]
	s.head, s.original = head, start
	if head == start {
		return nil
	}
	if branch, ok := strings.CutPrefix(name, "refs/heads/"); ok {
		s.base, s.savedBranch = head, branch
		return nil
	}
	// Follow the first parent past private commits. Stop at the original
	// snapshot's history too, even if its branch has since been moved.
	n, err := g.run(ctx, "rev-list", "--first-parent", "--count", head, "--not", s.start, "--branches")
	if err != nil {
		return err
	}
	base, err := g.run(ctx, "rev-list", "--first-parent", "--skip="+n, "-1", head)
	if err != nil || base == "" || base == start {
		return err
	}
	branch, err := g.run(ctx, "for-each-ref", "--contains="+base, "--count=1", "--format=%(refname:lstrip=2)", "refs/heads/")
	if err == nil && branch != "" {
		s.base = base
		if base == head {
			s.savedBranch = branch
		}
	}
	return err
}

// Preserve the owner's edits carried through checkout where the branch
// started with the same file. Else the branch version is the merge base.
func (s *standing) inherited(ctx context.Context, work []Change) ([]Change, error) {
	initial, err := s.own.changed(ctx, s.start+"^", s.start)
	if err != nil {
		return nil, err
	}
	edits := make(map[string]Change, len(initial))
	for _, c := range initial {
		edits[c.Path] = c
	}
	for i, c := range work {
		if old, ok := edits[c.Path]; ok && c.Was == old.Was {
			work[i].Was = old.Is
		}
	}
	return slices.DeleteFunc(work, func(c Change) bool { return c.Was == c.Is }), nil
}

func (rec WorktreeRecord) stands(ctx context.Context) (_ *standing, done func(), err error) {
	s := &standing{root: rec.RepoRoot, has: map[string]entry{}, names: spelling{}, modes: map[string]fs.FileMode{}}
	copied := gitDir{root: rec.WorktreePath}
	for _, g := range []gitDir{{root: rec.RepoRoot}, copied} {
		if why, err := g.special(ctx); err != nil {
			return nil, nil, err
		} else if why != "" && (g.root == rec.RepoRoot || why != whyInside) { // what is in the copy is named below
			return nil, nil, say.Errorf("这个仓库%s，副本里的改动放不回去。请到副本 %s 里看，自己合过来", say.T(special[why]), copied.root)
		}
	}
	if s.beginning, err = rec.beginning(ctx); err != nil {
		return nil, nil, err
	}
	if err = s.comparisonBase(ctx, copied); err != nil {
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
	known, look := "", lookAt(ctx, rec.RepoRoot)
	kind, protectDrafts := strings.CutSuffix(s.kind, withDrafts)
	s.exact = (kind == exactCopy || kind == committedCopy) && look.Exact != ""
	if s.exact {
		as := look.dir(copied.root)
		s.own.flags, s.own.env = as.flags, append(as.env, s.own.env...)
		if known, err = copied.known(ctx); err != nil {
			return nil, nil, err
		}
	}
	here, err := s.own.since(ctx, s.base, s.given, known)
	if err != nil {
		return nil, nil, err
	}
	s.tree, s.inside = here.tree, here.inside
	work, err := s.own.changed(ctx, s.base, here.tree)
	if err != nil {
		return nil, nil, err
	}
	if s.base != s.start && s.kind != olderCopy {
		if work, err = s.inherited(ctx, work); err != nil {
			return nil, nil, err
		}
	}
	if s.moved, err = s.own.moves(ctx, s.base, here.tree); err != nil {
		return nil, nil, err
	}
	if s.given != s.start {
		if work, err = s.further(ctx, work); err != nil {
			return nil, nil, err
		}
	}
	if s.ignored, err = s.own.ignored(ctx); err != nil {
		return nil, nil, err
	}
	// The temporary index now describes the disk. A different version
	// staged in the real index can be the only remaining copy of a file.
	states, err := copied.list(ctx, "status", "--porcelain", "-z", "--no-renames", "--untracked-files=no", "--ignore-submodules=all")
	if err != nil {
		return nil, nil, err
	}
	staged := map[string]bool{}
	for _, state := range states {
		if len(state) <= 3 || !strings.Contains("AMT", state[:1]) || state[1] == ' ' {
			continue
		}
		name := state[3:]
		if !s.returnedStage(ctx, copied, name) {
			staged[name] = true
		}
	}
	before := s.base
	if s.base == s.start && s.kind != olderCopy {
		before += "^"
	}
	// Compare to the original snapshot's parent, not today's index. A draft
	// might have been completed, staged or removed by its owner meanwhile.
	drafts := map[string]bool{}
	if protectDrafts && len(work) > 0 {
		initial, e := s.own.changed(ctx, s.start+"^", s.start)
		if e != nil {
			return nil, nil, e
		}
		for _, c := range initial {
			if c.Was.Blob == "" {
				drafts[c.Path] = true
			}
		}
	}
	for _, c := range work {
		if c.Was.Mode == gitlink && c.Is.Blob == "" { // an empty directory stood for it
			if known, _ := s.own.run(ctx, "rev-parse", "--verify", "-q", before+":"+c.Path); known == "" {
				continue
			}
		}
		p := &piece{Change: c}
		if drafts[c.Path] {
			// Keep accidental edits in the copy for inspection, never write
			// them to the original or silently discard the only version.
			p.why = draftOnly
			delete(staged, c.Path)
		} else if staged[c.Path] {
			p.why = indexOnly
			delete(staged, c.Path)
		} else if here.recased[c.Path] {
			p.why = renamed
		} else if err = s.compare(ctx, p); err != nil {
			return nil, nil, err
		}
		delete(here.recased, c.Path)
		s.pieces = append(s.pieces, p)
	}
	for _, name := range slices.Sorted(maps.Keys(staged)) {
		s.pieces = append(s.pieces, &piece{Change: Change{Path: name}, why: indexOnly})
		delete(here.recased, name)
	}
	for _, name := range slices.Sorted(maps.Keys(here.recased)) { // and nothing else has changed
		s.pieces = append(s.pieces, &piece{Change: Change{Path: name}, why: renamed})
	}
	return s, over, s.fit(ctx)
}

// A put-back leaves the copy's index alone. Even after a later deletion
// the index can still have exactly the version already returned. Check the
// snapshots of this path, not just its name or Git's two status letters.
func (s *standing) returnedStage(ctx context.Context, copied gitDir, name string) bool {
	if s.given == s.start {
		return false
	}
	blob, err := copied.run(ctx, "rev-parse", "--verify", ":0:"+name)
	if err != nil || blob == "" {
		return false
	}
	objects, err := copied.run(ctx, "--literal-pathspecs", "rev-list", "--objects", "--no-object-names", "--full-history", s.given, "^"+s.start, "--", name)
	return err == nil && slices.Contains(strings.Fields(objects), blob)
}

// further adds the files the owner has got something of before and the conversation has
// as they began: he has them otherwise, or had them.
func (s *standing) further(ctx context.Context, work []Change) ([]Change, error) {
	got, err := s.own.changed(ctx, s.start, s.given)
	if err != nil {
		return nil, err
	}
	for _, c := range got {
		s.has[c.Path] = c.Is
	}
	if s.base != s.start {
		// A file absent from work is already as the branch has it. A
		// previous partial return must not turn it into a new change.
		return work, nil
	}
	more := maps.Clone(s.has)
	for _, c := range work {
		delete(more, c.Path)
	}
	for _, c := range got {
		if _, ok := more[c.Path]; ok && !s.made(c.Path) {
			work = append(work, Change{Path: c.Path, Was: c.Was, Is: c.Was})
		}
	}
	slices.SortFunc(work, func(a, b Change) int { return strings.Compare(a.Path, b.Path) })
	moved, err := s.own.moves(ctx, s.given, s.tree)
	maps.Copy(s.moved, moved)
	return work, err
}

// made tells whether what the owner had of a file, when the conversation put its own to
// it, was his work. He has got nothing of the copy with it.
func (s *standing) made(name string) bool {
	his, ok := s.met[name]
	return ok && his == s.has[name].Blob
}

// partly tells whether Git is to check out or to fetch some of the files only.
func (g gitDir) partly(ctx context.Context) bool {
	set, _ := g.list(ctx, "config", "-z", "--get-regexp", `^(core\.sparsecheckout|extensions\.partialclone|remote\..*\.promisor)$`)
	return slices.ContainsFunc(set, func(one string) bool { return !strings.HasSuffix(one, "\nfalse") })
}

// overlooked finds the files Git calls changed that none of what was worked out is
// about, and that are not as the copy began either.
func (s *standing) overlooked(ctx context.Context) (names []string, err error) {
	told, err := gitDir{root: s.own.root}.uncommitted(ctx)
	if err != nil {
		return nil, err
	}
	first, err := s.own.entries(ctx, "ls-tree", "-r", "-z", s.start)
	for _, name := range told {
		is, _, info, e := at(filepath.Join(s.own.root, name))
		if e != nil && !absent(e) {
			return nil, e
		} else if info != nil && info.IsDir() { // no file, and Git tells of those in it
			is = entry{}
		}
		if is != first[name] && !slices.ContainsFunc(s.pieces, func(p *piece) bool { return p.Path == name }) {
			names = append(names, name)
		}
	}
	return names, err
}

// astray finds what is in the copy and not just so in the owner's directory, once
// all of it should be there. Nothing but the two disks is asked: the copy is about
// to go, and whatever was worked out before may have been wrong.
func (s *standing) astray() (names []string, err error) {
	for _, p := range s.pieces {
		is, _, _, err := at(filepath.Join(s.own.root, p.Path))
		if err != nil && !absent(err) {
			return nil, err
		}
		his, _, _, err := at(filepath.Join(s.root, p.Path))
		if err != nil && !absent(err) {
			return nil, err
		}
		if (gitDir{root: s.root}).behind(p.Path) {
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
	tree    string
	recased map[string]bool // Git has their names in other letters than the disk
	inside  []string
}

// since takes down how a copy has its files now. The index begins with what was
// there at the start, and what the conversation has added by hand: whatever Git was
// told to ignore, a file from then is gone only if it is not there, and one it was
// told to keep is not left out; nor is one the owner has got since. What is new and
// a repository by itself is, as it would come as nothing but its number; and one in a
// directory he has, Git does not mention at all. known is the index that has read the
// files as they were at the start: the one of the copy goes by what Git makes of line
// ends, and by their age from then on.
func (g gitDir) since(ctx context.Context, start, given, known string) (r reading, err error) {
	added, err := g.list(ctx, "ls-files", "-s", "-z")
	if err != nil {
		return r, err
	}
	if known != "" {
		if err := copyIndex(known, g.index); errors.Is(err, os.ErrNotExist) { // so it reads all of them
			if _, err := g.run(ctx, "read-tree", "--empty"); err != nil {
				return r, err
			}
		} else if err != nil {
			return r, err
		}
	}
	if _, err := g.run(ctx, "read-tree", "--reset", start); err != nil {
		return r, err
	}
	if given != start {
		got, err := g.list(ctx, "ls-tree", "-r", "-z", given)
		if err != nil {
			return r, err
		}
		added = append(added, got...)
	}
	if err := g.also(ctx, added); err != nil {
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
	names := spelling{}
	r.recased = map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(there)) {
		if there[name].Mode == gitlink {
			if in, _ := os.ReadDir(filepath.Join(g.root, name)); len(in) > 0 { // Git does not tell of what is in there
				r.inside = append(r.inside, name+"/")
			}
		} else if !names.fits(g.root, name) {
			r.recased[name] = true
		}
	}
	slices.Sort(r.inside)
	return r, nil
}

func isRepository(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, ".git"))
	return err == nil
}

// also has the index hold more files, if they are there and it has no such name.
func (g gitDir) also(ctx context.Context, files []string) error {
	known, err := g.list(ctx, "ls-files", "-z")
	if err != nil {
		return err
	}
	has := map[string]bool{}
	for _, name := range known {
		has[strings.ToLower(name)] = true
	}
	var more strings.Builder
	for _, line := range files {
		if _, name, _ := strings.Cut(line, "\t"); !has[strings.ToLower(name)] && !strings.HasPrefix(line, gitlink) && g.holds(name) {
			more.WriteString(line + "\x00")
		}
	}
	if more.Len() > 0 {
		err = g.ask(ctx, more.String(), "update-index", "--add", "--replace", "-z", "--index-info")
	}
	return err
}

// holds tells whether there is a file by that name.
func (g gitDir) holds(name string) bool {
	info, err := os.Lstat(filepath.Join(g.root, name))
	return err == nil && !info.IsDir() && !g.behind(name)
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

// compare finds out what a change means for what the owner has there now.
func (s *standing) compare(ctx context.Context, p *piece) (err error) {
	if p.Was.Mode == gitlink || p.Is.Mode == gitlink {
		p.why = submodule
		return nil
	}
	if (gitDir{root: s.root}).behind(p.Path) {
		if p.in = p.Is.Blob == ""; !p.in {
			p.why = elsewhere
		}
		return nil
	}
	if p.now, p.mode, p.info, err = at(filepath.Join(s.root, p.Path)); err != nil {
		p.why = unreadable
		return nil
	}
	if p.now == p.Is {
		p.in = true
		return nil
	}
	got, had := s.has[p.Path]
	met := had && s.made(p.Path)
	if met || had && p.now != p.Was { // else he has gone back to how it began
		p.Was = got
	}
	switch {
	case p.info != nil && p.info.IsDir() && p.Is.Blob == "":
		p.in = true
		return nil
	case had && p.Is == p.Was: // he has got just this, and what he has made of it since is his
		p.in, p.both, p.to = true, true, p.now
		return nil
	case !s.names.fits(s.root, p.Path):
		p.why = renamed
	case p.now == p.Was:
		p.to, p.met = p.Is, met
	case p.now.Blob == "":
		p.why = gone
	case p.Was.Blob == "", p.info.IsDir():
		p.why = occupied
	default:
		if err := s.merge(ctx, p); err != nil || p.in {
			return err
		}
	}
	if p.why != "" {
		return nil
	}
	return s.allow(p)
}

// allow settles what the owner may do with the file afterwards.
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

// merge makes one file of what the owner and the conversation have made of it.
func (s *standing) merge(ctx context.Context, p *piece) error {
	if p.why = changed; p.Is.Blob == "" || defaultModes[p.now.Mode] == 0 {
		return nil
	}
	theirs, err := s.own.run(ctx, "hash-object", "-w", "--no-filters", "--", filepath.Join(s.root, p.Path))
	if err != nil {
		return err
	} else if theirs != p.now.Blob {
		return say.Errorf("%s 刚刚又变了", p.Path)
	}
	is, clean, err := s.own.mergeText(ctx, p.Change, p.now)
	if err != nil || !clean {
		return err
	}
	p.why, p.to, p.both = "", is, true
	p.in = is == p.now
	return nil
}

// fit leaves out what makes no sense without something that cannot go, and lays down
// what is to be done with the rest.
func (s *standing) fit(ctx context.Context) error {
	common, err := gitDir{root: s.root}.run(ctx, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return err
	}
	s.do.Aside = filepath.Join(common, "alex", "undone")
	made, empty := map[string]bool{}, map[string]bool{}
	for _, p := range s.pieces {
		if p.goes() && p.to.Blob == "" {
			if p.with = s.lacks(p); p.with != "" {
				p.why = together
			}
		}
		if !p.goes() {
			continue
		}
		s.do.Files = append(s.do.Files, undoFile{Change: Change{Path: p.Path, Was: p.to, Is: p.now}, WasMode: p.toMode, IsMode: p.mode, info: p.info})
		if p.info != nil {
			s.do.Size += p.info.Size()
		}
		for dir := path.Dir(p.Path); dir != "."; dir = path.Dir(dir) {
			if _, err := os.Lstat(filepath.Join(s.own.root, dir)); absent(err) {
				empty[dir] = true
			}
			if _, err := os.Lstat(filepath.Join(s.root, dir)); absent(err) {
				made[dir] = true
				if _, err := (*turnNote)(nil).mode(s.modes, s.own.root, dir+"/", 0o755); err != nil {
					return err
				}
			}
		}
	}
	s.do.Made, s.do.Empty = slices.Sorted(maps.Keys(made)), slices.Sorted(maps.Keys(empty))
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

// merged names those of them that come in the place of what the owner has made in the
// same place. One that is gone then is named as such.
func (s *standing) merged() (names []string) {
	for _, p := range s.pieces {
		if p.goes() && p.met && p.to.Blob != "" {
			names = append(names, p.Path)
		}
	}
	return names
}

// lets tells whether the copy may go once all this is done.
func (s *standing) lets() bool {
	names, _ := s.clash()
	return len(names) == 0
}

// key stands for all that putting it back does, and for the files that go with the
// copy.
func (s *standing) key() string {
	sum := sha256.New()
	for _, p := range s.pieces {
		if p.in { // nothing is done about it, and with other rules Git tells of it only while it is new
			continue
		}
		_, _ = fmt.Fprintf(sum, "%q %v %v %v %v %q\x00", p.Path, p.Is, p.now, p.to, p.toMode, p.why)
	}
	_, _ = fmt.Fprintf(sum, "%q", s.inside)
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
	if met := s.merged(); len(met) > 0 && seen == "" {
		said = append(said, say.T("%s 会换成这条对话处理好的版本", someFiles(met)))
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

// bring does what was laid down: all of it, or nothing. What the owner had in the
// place of it is kept in the directory it names.
func (rec WorktreeRecord) bring(ctx context.Context, s *standing) (aside string, err error) {
	ended, err := rec.note(ctx)
	if err != nil {
		return "", err
	}
	defer ended()
	u := undo{undoState: &s.do, c: turnChanges{root: rec.RepoRoot}, n: turnNote{Modes: s.modes}, g: s.own, hook: rec.hook, puts: true}
	if err := u.files(ctx); err != nil {
		return "", err
	}
	if prune(u.Aside); !isDir(u.Aside) {
		return "", nil
	}
	return u.Aside, nil
}
