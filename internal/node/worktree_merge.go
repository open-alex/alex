package node

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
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
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

// AnyIgnored agrees to lose what Git ignores without having seen the list.
const AnyIgnored = "*"

// hold keeps an undo, a merge, a clean-up and the beginning of a turn out of
// each other's way; only turns may begin together. They may be at work in
// different programs; the lock goes with the one that has it.
func (g gitDir) hold(ctx context.Context, how int) (release func(), err error) {
	dir, err := g.run(ctx, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return nil, err
	}
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	release = func() { // a program that is just starting may still have it open
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) // #nosec G115 -- a small number
		_ = f.Close()
	}
	if err = syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB); err != nil { // #nosec G115 -- a small number
		release()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			err = say.Errorf("%s 里正在撤销、合并、清理或开始新的一轮，等它做完再来", g.root)
		}
		return nil, err
	}
	return release, nil
}

// quiet refuses while a conversation is at work in a directory, around it or
// further down in it, or if it has to be whole and an undo there is half done.
// Any device program of this machine may be at it, so all their journals are asked.
func (rec WorktreeRecord) quiet(ctx context.Context, dir string, whole bool) error {
	if rec.JournalPath == "" {
		return nil
	}
	journals := []string{rec.JournalPath}
	home := filepath.Dir(filepath.Dir(rec.JournalPath))
	devices, _ := os.ReadDir(home)
	for _, e := range devices {
		name := filepath.Join(home, e.Name(), filepath.Base(rec.JournalPath))
		if _, err := os.Stat(name); err == nil && name != rec.JournalPath {
			journals = append(journals, name)
		}
	}
	for _, name := range journals {
		if err := rec.quietIn(ctx, name, dir, whole); err != nil {
			return err
		}
	}
	return nil
}

func (rec WorktreeRecord) quietIn(ctx context.Context, journal, dir string, whole bool) error {
	db, err := sql.Open("sqlite", fmt.Sprintf("file:%s?mode=ro&_pragma=busy_timeout(3000)", journal))
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	var known bool // a device that never ran this version keeps no such record
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE name='turn_places'`).Scan(&known); err != nil || !known {
		return err
	}
	busy, err := atWork(ctx, db, dir)
	switch {
	case err != nil:
		return err
	case slices.Contains(busy, domain.SessionID(rec.SessionID)):
		return say.Errorf("这条对话还在做，先停下它")
	case len(busy) > 0 && dir == rec.RepoRoot:
		return say.Errorf("你的目录里还有另一条对话没做完，也可能在等你批准。等它做完或者停下它，再放回去")
	case len(busy) > 0:
		return say.Errorf("另一条对话正在这条对话的目录里做，等它做完再来")
	}
	if !whole {
		return nil
	}
	broken, err := brokenOff(ctx, db)
	for _, u := range broken {
		if same, err := oneFile(u.c.root, dir); err != nil || !same || u.Done {
			continue
		}
		for i := range u.Files {
			if u.half(i) {
				return say.Errorf("%s 里有一次撤销停在一半，先回到那条对话再点一次撤销", dir)
			}
		}
	}
	return err
}

// marked lists the files Git was told to take no notice of: those that are there,
// and those that are not checked out.
func (g gitDir) marked(ctx context.Context) (there, away []string, err error) {
	files, err := g.list(ctx, "ls-files", "-v", "-z")
	for _, line := range files {
		tag, name, _ := strings.Cut(line, " ")
		out := tag == "S" || tag == "s"
		if !out && tag == strings.ToUpper(tag) {
			continue
		}
		if _, err := os.Lstat(filepath.Join(g.root, name)); !out || err == nil {
			there = append(there, name)
		} else {
			away = append(away, name)
		}
	}
	return there, away, err
}

// hidden finds files that have changed, where Git was told to take no notice.
func (g gitDir) hidden(ctx context.Context) ([]string, error) {
	marked, _, err := g.marked(ctx)
	if err != nil || len(marked) == 0 {
		return nil, err
	}
	index, err := g.run(ctx, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return nil, err
	}
	live, done, err := g.live(ctx, index, "")
	if err != nil {
		return nil, err
	}
	defer done()
	if err := live.unmark(ctx); err != nil {
		return nil, err
	}
	changed, err := live.list(ctx, "diff", "--name-only", "-z", "--no-ext-diff", "--ignore-submodules=none")
	return slices.DeleteFunc(changed, func(name string) bool { return !slices.Contains(marked, name) }), err
}

// AddLosses lists what goes with the directory of a session: what Git ignores,
// which is in no diff, and what only a clean-up by force takes along.
func (out *WorktreeDiff) AddLosses(ctx context.Context) error {
	rec := WorktreeRecord{WorktreePath: out.WorktreePath, RepoRoot: out.RepoRoot}
	left, unsure := out.left, out.unsure
	if out.left = nil; left == nil { // it has not just been looked at
		var now remains
		now, unsure = rec.only(ctx)
		left, out.Ignored, out.IgnoredKey = &now, now.ignored, gitDir{root: rec.WorktreePath}.keyOf(now.ignored)
	}
	out.Losses, out.LossesKey = rec.losses(ctx, *left, unsure)
	return nil
}

// remains is what a copy has and neither the owner's directory nor a branch, and
// what Git ignores there.
type remains struct {
	files, ignored []string
	alone          nowhereElse
}

// only finds what remains of it. Some of that it finds even where the rest cannot
// be told.
func (rec WorktreeRecord) only(ctx context.Context) (r remains, err error) {
	own := gitDir{root: rec.WorktreePath}
	s, done, err := rec.stands(ctx)
	if err != nil {
		var more, most error
		r.ignored, more = own.ignoredWithin(ctx)
		if r.alone, most = rec.nowhereElse(ctx, false, nil); most != nil && most.Error() == err.Error() {
			most = nil
		}
		return r, errors.Join(err, more, most)
	}
	defer done()
	return s.remains(ctx)
}

func (s *standing) remains(ctx context.Context) (remains, error) {
	r := remains{files: s.left(), ignored: s.ignored, alone: s.alone}
	if apart, err := (gitDir{root: s.own.root}).run(ctx, "rev-list", "--count", "HEAD", "--not", "--branches", "--tags", "--remotes"); err == nil && apart == "0" {
		loose, err := s.own.changed(ctx, "HEAD", s.tree)
		if err != nil {
			return r, err
		}
		r.files = slices.DeleteFunc(r.files, func(name string) bool { // a commit that stays has it
			return !slices.Contains(s.inside, name) && !slices.ContainsFunc(loose, func(c Change) bool { return c.Path == name })
		})
	}
	return r, nil
}

// losses tells what is in the directory of a session and nowhere else. key
// stands for all that, and for the files Git ignores there, as it is now.
func (rec WorktreeRecord) losses(ctx context.Context, r remains, unsure error) (said []string, key string) {
	g := gitDir{root: rec.WorktreePath}
	blind := func(err error) {
		if err != nil {
			said = append(said, say.T("可能还有别的，没能看全（%s）", err))
		}
	}
	now, err := g.midway(ctx)
	if blind(err); now != "" {
		said = append(said, say.T("正%s到一半", now))
	}
	if blind(unsure); len(r.files) > 0 {
		said = append(said, say.T("还没放回的改动：%s", someFiles(r.files)))
	}
	commits, err := g.run(ctx, "rev-list", "--count", "HEAD", "--not", "--branches", "--tags", "--remotes")
	if blind(err); err == nil && commits != "0" {
		said = append(said, say.T("%s 个提交还没有合并", commits))
	}
	said = append(said, r.alone.said...)
	sum := sha256.Sum256([]byte(strings.Join(append(said, g.head(ctx), g.keyOf(slices.Concat(r.files, r.alone.names, r.ignored))), "\x00")))
	return said, hex.EncodeToString(sum[:8])
}

// uncommitted does not go by what the owner likes to be shown.
func (g gitDir) uncommitted(ctx context.Context) ([]string, error) {
	states, err := g.list(ctx, "status", "--porcelain", "-z", "--no-renames", "--untracked-files=all", "--ignore-submodules=none")
	for i, s := range states {
		states[i] = s[3:]
	}
	return states, err
}

// keyOf stands for some files, and directories with all that is in them, just
// as they are now.
func (g gitDir) keyOf(names []string) string {
	if len(names) == 0 {
		return ""
	}
	sum := sha256.New()
	for _, name := range names {
		_ = filepath.WalkDir(filepath.Join(g.root, name), func(path string, e fs.DirEntry, err error) error {
			about := fmt.Sprint(err)
			if err == nil {
				var info fs.FileInfo
				if info, err = e.Info(); err == nil {
					about = fmt.Sprint(info.Mode(), info.Size(), info.ModTime().UnixNano())
				}
			}
			name, _ := filepath.Rel(g.root, path)
			_, _ = fmt.Fprintf(sum, "%s\x00%s\x00", name, about)
			return nil // what cannot be read is as it is
		})
	}
	return hex.EncodeToString(sum.Sum(nil)[:8])
}

func (g gitDir) ignoredWithin(ctx context.Context) ([]string, error) {
	names, err := g.ignored(ctx)
	if err != nil {
		return nil, err
	}
	repos, err := g.repositories(ctx)
	for _, name := range repos {
		deeper, e := gitDir{root: filepath.Join(g.root, name)}.ignoredWithin(ctx)
		if e != nil {
			return nil, e
		}
		for _, d := range deeper {
			names = append(names, name+"/"+d)
		}
	}
	return names, err
}

// repositories are those within this one that are checked out.
func (g gitDir) repositories(ctx context.Context) ([]string, error) {
	names, err := g.links(ctx)
	return slices.DeleteFunc(names, func(name string) bool {
		_, err := os.Lstat(filepath.Join(g.root, name, ".git"))
		return err != nil
	}), err
}

func notAgreed(ignored []string) error {
	return say.Errorf("目录里还有 Git 忽略的 %s，会跟着目录一起删掉。请重新看过再确认，或者保留目录", someFiles(ignored))
}

// nowhereElse is what only a copy has and what would not go along with its files, in
// words and by the names of what it is in.
type nowhereElse struct{ said, names []string }

// nowhereElse finds that. A copy with no record of its own goes by what Git says of its
// files, and something a filter has kept from Git is among it, unless the file is
// one of those that go.
func (rec WorktreeRecord) nowhereElse(ctx context.Context, record bool, going []Change) (a nowhereElse, err error) {
	own := gitDir{root: rec.WorktreePath}
	if a, err = stranded(ctx, own, rec.RepoRoot); err != nil || record {
		return a, err
	}
	only, err := own.stripped(ctx, rec.RepoRoot)
	only = slices.DeleteFunc(only, func(name string) bool {
		return slices.ContainsFunc(going, func(c Change) bool { return c.Path == name })
	})
	if len(only) > 0 {
		a.said, a.names = append(a.said, filtered(only)), append(a.names, only...)
	}
	return a, err
}

func filtered(files []string) string {
	return say.T("被仓库的过滤器去掉、没存进 Git 的内容：%s", someFiles(files))
}

// stranded tells what only a repository within this one has. elsewhere is where
// the same one is in the owner's checkout.
func stranded(ctx context.Context, own gitDir, elsewhere string) (a nowhereElse, err error) {
	repos, err := own.repositories(ctx)
	for _, name := range repos {
		sub, theirs := gitDir{root: filepath.Join(own.root, name)}, gitDir{root: filepath.Join(elsewhere, name)}
		var said []string
		files, err := sub.uncommitted(ctx)
		if err != nil {
			return a, err
		} else if len(files) > 0 {
			said = append(said, say.T("子模块 %s 里没提交的改动：%s", name, someFiles(files)))
		}
		hidden, err := sub.hidden(ctx)
		if err != nil {
			return a, err
		} else if len(hidden) > 0 {
			said = append(said, say.T("子模块 %s 里 Git 被设成不看的改动：%s", name, someFiles(hidden)))
		}
		only, err := sub.stripped(ctx, theirs.root)
		if err != nil {
			return a, err
		} else if len(only) > 0 {
			for i := range only {
				only[i] = name + "/" + only[i]
			}
			said = append(said, filtered(only))
		}
		tips, err := sub.run(ctx, "for-each-ref", "--format=%(objectname)", "refs/heads", "refs/stash")
		if err != nil {
			return a, err
		}
		apart, err := sub.run(ctx, slices.Concat([]string{"rev-list"}, strings.Fields(tips), []string{sub.head(ctx), "--not", "--remotes"})...)
		if err != nil {
			return a, err
		}
		commits := strings.Fields(apart)
		if _, err := os.Lstat(filepath.Join(theirs.root, ".git")); err == nil && len(commits) > 0 {
			have, _, _ := theirs.read(ctx, 256<<20, "rev-list", "--all", "HEAD")
			commits = slices.DeleteFunc(commits, func(commit string) bool { return bytes.Contains(have, []byte(commit)) })
		}
		if len(commits) > 0 {
			said = append(said, say.T("子模块 %s 里 %d 个别处都没有的提交", name, len(commits)))
		}
		deeper, err := stranded(ctx, sub, theirs.root)
		if err != nil {
			return a, err
		}
		if said = append(said, deeper.said...); len(said) > 0 {
			a.said, a.names = append(a.said, said...), append(a.names, name)
		}
	}
	return a, err
}

// stripped finds the files with something in them that a filter took out on the
// way to Git, and that a checkout does not give back, such as what a notebook has
// printed. No status shows it. The filter may be gone by now, and Git still sees
// no change in a file it has read, so this goes by what Git has. elsewhere is the
// owner's checkout, which may have the same files.
func (g gitDir) stripped(ctx context.Context, elsewhere string) (names []string, err error) {
	tracked, err := g.list(ctx, "ls-files", "-v", "-s", "-z")
	if err != nil {
		return nil, err
	}
	unread, err := g.list(ctx, "ls-files", "-mo", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	var blobs, paths strings.Builder
	like, marked := "", false
	stored := map[string]string{} // nothing for what Git is yet to read
	// The files with rules that are not checked out, and the ones of those that count.
	away, rules := map[string]string{}, map[string]string{}
	for _, line := range tracked {
		about, name, _ := strings.Cut(line, "\t")
		as := strings.Fields(about)
		if as[1] == gitlink {
			continue
		}
		if _, err := os.Lstat(filepath.Join(g.root, name)); absent(err) {
			if path.Base(name) == ruleFile {
				away[name] = as[2]
			}
			continue
		}
		marked = marked || as[0] != "H"
		stored[name], like = as[2], as[2]
	}
	for _, name := range unread {
		stored[name] = ""
	}
	if marked { // what is hidden is told of as such
		hidden, err := g.hidden(ctx)
		if err != nil {
			return nil, err
		}
		for _, name := range hidden {
			delete(stored, name)
		}
	}
	for name, blob := range stored {
		if blob != "" {
			blobs.WriteString(blob + "\n")
		}
		for _, file := range above(name) {
			if blob := away[file]; blob != "" && rules[file] == "" {
				rules[file] = blob
				blobs.WriteString(blob + "\n")
			}
		}
	}
	// What a partial clone has not fetched stays where it is, and nothing is known of it.
	g.env = append(slices.Clip(g.env), "GIT_NO_LAZY_FETCH=1")
	sized, err := g.ask(ctx, blobs.String(), "cat-file", "--batch-check=%(objectname) %(objectsize)")
	if err != nil {
		return nil, err
	}
	sizes := map[string]string{}
	for line := range strings.Lines(sized) {
		blob, size, _ := strings.Cut(strings.TrimSpace(line), " ")
		sizes[blob] = size
	}
	for file, blob := range rules {
		if sizes[blob] == "missing" { // check-attr takes that for no rules
			return nil, say.Errorf("%s 读不到，看不出过滤器去掉了什么", file)
		}
	}
	ruled, err := g.ask(ctx, strings.Join(append(slices.Sorted(maps.Keys(stored)), ""), "\x00"), "check-attr", "-z", "--stdin", "filter") // ls-files does not find those in a new directory by it
	if err != nil {
		return nil, err
	}
	type file struct {
		name, here string
		size       int64
		plain      bool // no filter now
	}
	var differ []file
	for about := range slices.Chunk(strings.Split(strings.TrimSuffix(ruled, "\x00"), "\x00"), 3) {
		if len(about) < 3 {
			break
		}
		name, blob, plain := about[0], stored[about[0]], about[2] == "unspecified" || about[2] == "unset"
		info, err := os.Lstat(filepath.Join(g.root, name))
		if absent(err) {
			continue
		} else if err != nil {
			return nil, err
		} else if !info.Mode().IsRegular() || plain && (blob == "" || sizes[blob] == strconv.FormatInt(info.Size(), 10)) {
			continue
		}
		here, _, _, err := at(filepath.Join(g.root, name), like)
		if err != nil {
			return nil, err
		}
		if there, _, _, err := at(filepath.Join(elsewhere, name), like); err == nil && there.Blob == here.Blob {
			continue
		}
		differ = append(differ, file{name, here.Blob, info.Size(), plain})
		if blob != "" && !plain {
			continue
		}
		paths.WriteString(`"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(name) + "\"\n")
	}
	if len(differ) == 0 {
		return names, nil
	}
	tmp, err := os.MkdirTemp("", "alex-filter-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	apart := g
	apart.env = append(slices.Clip(g.env), "GIT_OBJECT_DIRECTORY="+tmp) // Git touches the objects it has already, which would be a change
	apart.flags = append(slices.Clip(g.flags), "-c", "core.fsync=none") // it is gone in a moment
	// hash-object and cat-file look for rules on the disk only.
	if len(rules) > 0 {
		for _, f := range differ {
			for _, file := range above(f.name) {
				rules[file] = away[file]
			}
		}
		listed := apart
		listed.index = filepath.Join(tmp, "rules")
		tree, err := g.together(ctx, listed, rules)
		if err != nil {
			return nil, err
		}
		g.flags, apart.flags = append(slices.Clip(g.flags), "--attr-source="+tree), append(apart.flags, "--attr-source="+tree)
		g.env = append(slices.Clip(g.env), "GIT_ALTERNATE_OBJECT_DIRECTORIES="+tmp)
	}
	out, err := apart.ask(ctx, paths.String(), "hash-object", "-w", "--stdin-paths")
	if exit := (*exec.ExitError)(nil); len(rules) > 0 && errors.As(err, &exit) && exit.ExitCode() == 129 {
		return nil, say.Errorf("%s 没有检出，要 Git 2.41 以上才看得出过滤器去掉了什么", ruleFile)
	} else if err != nil {
		return nil, err
	}
	read := strings.Fields(out)
	for _, f := range differ {
		blob, from := stored[f.name], g
		if blob == "" || f.plain {
			now := read[0]
			read = read[1:]
			if blob == now { // the line ends only
				continue
			} else if blob == "" {
				blob, from = now, apart
			}
		}
		if blob == f.here {
			continue
		}
		back, given := from.command(ctx, "cat-file", "--filters", "--path="+f.name, blob), naming(like, f.size)
		back.Stdout = given
		if err := back.Run(); err != nil || hex.EncodeToString(given.Sum(nil)) != f.here {
			names = append(names, f.name)
		}
	}
	return names, nil
}

const ruleFile = ".gitattributes"

// above names the files that can have rules for this one.
func above(name string) (files []string) {
	for dir := path.Dir(name); ; dir = path.Dir(dir) {
		files = append(files, path.Join(dir, ruleFile))
		if dir == "." {
			return files
		}
	}
}

// together writes a tree of the rules as git add goes by them, which is as they
// are on the disk, and as in the index if they are not there.
func (g gitDir) together(ctx context.Context, apart gitDir, rules map[string]string) (string, error) {
	var list strings.Builder
	for file, blob := range rules {
		text, err := os.ReadFile(filepath.Join(g.root, file))
		if absent(err) && blob == "" {
			continue
		} else if absent(err) {
			text, _, err = g.read(ctx, 256<<20, "cat-file", "blob", blob)
		}
		if err == nil {
			blob, err = apart.ask(ctx, string(text), "hash-object", "-w", "--stdin")
		}
		if err != nil {
			return "", err
		}
		list.WriteString("100644 " + strings.TrimSpace(blob) + "\t" + file + "\x00")
	}
	if _, err := apart.ask(ctx, list.String(), "update-index", "-z", "--index-info"); err != nil {
		return "", err
	}
	return apart.run(ctx, "write-tree")
}

func absent(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

// ask has Git answer what it reads from its input.
func (g gitDir) ask(ctx context.Context, input string, args ...string) (string, error) {
	cmd := g.command(ctx, args...)
	var stderr bytes.Buffer
	cmd.Stdin, cmd.Stderr = strings.NewReader(input), &stderr
	out, err := cmd.Output()
	if err != nil {
		err = fmt.Errorf("git %s: %w: %s", args[0], err, bytes.TrimSpace(stderr.Bytes()))
	}
	return string(out), err
}

// asSeen stands for all there is in a directory, and in what is its own of the
// repository.
func (g gitDir) asSeen(itsGit string) string {
	return g.keyOf([]string{"."}) + gitDir{root: itsGit}.keyOf([]string{"."})
}

// MergeWorktree puts what is in a session's own directory into the owner's, file by
// file, and leaves alone what is his by now. Nothing is staged or committed there;
// commits of the session are kept aside. Once all of it is in, the directory
// goes, unless it is to be kept. seen is the key of what the owner was shown of
// all this. Without it no file of his goes, nor what Git ignores in the copy.
func MergeWorktree(ctx context.Context, rec WorktreeRecord, keep bool, seen string) (WorktreeMergeResult, error) {
	res := WorktreeMergeResult{SessionID: rec.SessionID, WorktreePath: rec.WorktreePath, RepoRoot: rec.RepoRoot}
	repo, own := gitDir{root: rec.RepoRoot}, gitDir{root: rec.WorktreePath}
	if !isDir(own.root) {
		return res, say.Errorf("这条对话自己的目录已经不在了")
	}
	for _, g := range []gitDir{repo, own} {
		release, err := g.hold(ctx, syscall.LOCK_EX)
		if err != nil {
			return res, err
		}
		defer release()
		if err := rec.quiet(ctx, g.root, true); err != nil {
			return res, err
		}
	}
	if err := settlePutBacks(ctx, repo.root, true); err != nil {
		return res, err
	}
	itsGit, err := own.run(ctx, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return res, err
	}
	before := own.asSeen(itsGit)
	if now, err := repo.midway(ctx); err != nil {
		return res, err
	} else if now != "" {
		return res, say.Errorf("你的目录正%s到一半，先做完或放弃它再放回去", now)
	}
	if now, err := own.midway(ctx); err != nil {
		return res, err
	} else if now != "" {
		return res, say.Errorf("这条对话的目录正%s到一半，先做完或放弃它再放回去", now)
	}
	s, done, err := rec.stands(ctx)
	if err != nil {
		return res, err
	}
	defer done()
	if err := s.agree(seen, keep); err != nil {
		return res, err
	}
	commits, err := rec.committed(ctx, s.start)
	if err != nil {
		return res, err
	}
	// From here on it goes through, even if nobody waits for the answer.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
	defer cancel()
	res.Left, res.Why = s.clash()
	if len(s.do.Files) > 0 {
		if res.Aside, err = rec.bring(ctx, s); err != nil {
			return res, err
		}
		res.Files, res.Both, res.Less = s.going()
	}
	if keep {
		return res, nil
	} else if !s.lets() {
		res.Problem = s.stays
		return res, nil
	}
	if rec.hook != nil {
		_ = rec.hook("compare", 0) // all of it is in by now
	}
	if names, err := s.astray(); err != nil || len(names) > 0 {
		res.Problem = say.T("放好以后又逐个比了一遍，%s 在你的目录里和副本里不一样，所以副本留着", someFiles(names))
		if err != nil {
			res.Problem = say.T("放好以后没能再逐个比一遍（%s），所以副本留着", trouble(err))
		}
		return res, nil
	}
	if commits > 0 {
		if _, err := own.run(ctx, "update-ref", keptRef+sanitizeRefSegment(filepath.Base(own.root)), "HEAD"); err != nil {
			res.Problem = err.Error()
			return res, nil
		}
		res.Commits = commits
	}
	rec.back = true
	if err = discard(ctx, rec, itsGit, before); err != nil {
		res.Problem = err.Error()
	}
	res.Cleaned = err == nil
	return res, nil
}

// CleanWorktree removes the directory of a session. Unless forced to, it keeps
// what is nowhere else, and forced it goes by the list that was agreed to; so do
// the files Git ignores.
func CleanWorktree(ctx context.Context, rec WorktreeRecord, force bool, agreed string) error {
	if !isDir(rec.WorktreePath) {
		return forget(ctx, rec)
	}
	own := gitDir{root: rec.WorktreePath}
	release, err := own.hold(ctx, syscall.LOCK_EX)
	if err != nil {
		return err
	}
	defer release()
	if err := rec.quiet(ctx, own.root, !force); err != nil {
		return err
	}
	if err := mend(ctx, rec.RepoRoot, true); err != nil { // it may be the only one to have all of it
		return err
	}
	itsGit, err := own.run(ctx, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return err
	}
	seen := own.asSeen(itsGit)
	left, unsure := rec.only(ctx)
	ignored := left.ignored
	said, key := rec.losses(ctx, left, unsure)
	if force && agreed != AnyIgnored && agreed != key {
		if len(ignored) > 0 {
			said = append(said, say.T("Git 忽略的：%s", someFiles(ignored)))
		}
		return say.Errorf("会一起丢掉的和刚才列出的不一样了，现在是 %s。请重新看过再确认", strings.Join(said, say.T("；")))
	} else if !force && len(said) > 0 {
		return say.Errorf("%s。清理后就找不回来了", strings.Join(said, say.T("；")))
	} else if !force && len(ignored) > 0 && agreed != AnyIgnored && agreed != own.keyOf(ignored) {
		return notAgreed(ignored)
	}
	return discard(ctx, rec, itsGit, seen)
}

// discard removes a directory, if it still is as it was seen. It gets
// another name before the last look: what is written there by the old one from
// then on fails, and does not end up in what is about to go.
func discard(ctx context.Context, rec WorktreeRecord, itsGit, seen string) error {
	if _, err := os.Lstat(filepath.Join(itsGit, "locked")); err == nil {
		return say.Errorf("这个目录被 git worktree lock 锁住了，先解锁再来")
	}
	gone := gitDir{root: fmt.Sprintf("%s-gone-%d", rec.WorktreePath, time.Now().UnixNano())}
	if err := os.Rename(rec.WorktreePath, gone.root); err != nil {
		return err
	}
	there := listed(gone.root)
	if gone.asSeen(itsGit) != seen {
		if err := os.Rename(gone.root, rec.WorktreePath); err != nil {
			return say.Errorf("目录里刚刚又有了新的改动，它现在在 %s：%w", gone.root, err)
		}
		return say.Errorf("目录里刚刚又有了新的改动")
	}
	left := there.remove()
	if err := forget(ctx, rec); err != nil {
		return err
	} else if left != nil {
		return say.Errorf("目录没能删干净，剩下的在 %s。里面可能有刚刚才存进去、没有合并的内容，看过再删：%w", gone.root, left)
	}
	return nil
}

type listing []struct {
	name string
	info fs.FileInfo
}

func listed(dir string) (there listing) {
	_ = filepath.WalkDir(dir, func(name string, e fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if info, err := e.Info(); err == nil {
			there = append(there, struct {
				name string
				info fs.FileInfo
			}{name, info})
		}
		return nil
	})
	return there
}

// remove takes away what is still as it was listed. A program that was in the
// directory all along can save to it under any name, and that stays.
func (l listing) remove() (left error) {
	for _, f := range slices.Backward(l) {
		now, err := os.Lstat(f.name)
		if err == nil && (now.IsDir() || now.Size() == f.info.Size() && now.ModTime().Equal(f.info.ModTime())) {
			err = os.Remove(f.name)
		}
		if left == nil && !errors.Is(err, fs.ErrNotExist) {
			left = err // that of a directory if something in it stays
		}
	}
	return left
}

// forget is for a directory that is not there any more.
func forget(ctx context.Context, rec WorktreeRecord) error {
	ctx = context.WithoutCancel(ctx) // half of it gone is worse than either
	if err := RemoveWorktree(ctx, rec.RepoRoot, rec.WorktreePath); err != nil {
		return err
	}
	if _, err := (gitDir{root: rec.RepoRoot}).run(ctx, "update-ref", "-d", refOfCopy(rec.WorktreePath)); err != nil {
		return err
	}
	if rec.JournalPath != "" {
		return DeleteJournalWorktree(ctx, rec)
	}
	return nil
}

// isGitDirty does not go by what the owner likes to be shown.
func isGitDirty(ctx context.Context, dir string) (bool, error) {
	out, err := gitRun(ctx, dir, "status", "--porcelain", "--untracked-files=normal", "--ignore-submodules=none")
	return strings.TrimSpace(out) != "", err
}
