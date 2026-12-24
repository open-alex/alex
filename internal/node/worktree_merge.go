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
	"os"
	"path/filepath"
	"slices"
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

// marked lists the files that are there and Git was told to take no notice of.
func (g gitDir) marked(ctx context.Context) (there []string, err error) {
	files, err := g.list(ctx, "ls-files", "-v", "-z")
	for _, line := range files {
		tag, name, _ := strings.Cut(line, " ")
		out := tag == "S" || tag == "s"
		if !out && tag == strings.ToUpper(tag) {
			continue
		}
		if _, err := os.Lstat(filepath.Join(g.root, name)); !out || err == nil {
			there = append(there, name)
		}
	}
	return there, err
}

// hidden finds files that have changed, where Git was told to take no notice.
func (g gitDir) hidden(ctx context.Context) ([]string, error) {
	marked, err := g.marked(ctx)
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
		if r.alone, most = rec.nowhereElse(ctx, false); most != nil && most.Error() == err.Error() {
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
			return !slices.Contains(s.inside, name) && !slices.Contains(s.told, name) && !slices.ContainsFunc(loose, func(c Change) bool { return c.Path == name })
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
// files, and Git does not say what a filter has kept from it.
func (rec WorktreeRecord) nowhereElse(ctx context.Context, record bool) (a nowhereElse, err error) {
	own := gitDir{root: rec.WorktreePath}
	if a, err = stranded(ctx, own, rec.RepoRoot); err != nil || record {
		return a, err
	}
	other, err := own.filters(ctx, "lfs")
	if other {
		a.said = append(a.said, keptByFilter(own.root))
	}
	return a, err
}

func keptByFilter(where string) string {
	return say.T("%s 用了 Git LFS 以外的过滤器，里面可能有没存进 Git 的内容", where)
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
		if other, err := sub.filters(ctx, "lfs"); err != nil {
			return a, err
		} else if other {
			said = append(said, keptByFilter(name))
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
		err = failed(args[0], err, stderr.Bytes())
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
	if !keep {
		rec.done(ctx, s, commits, itsGit, before, &res)
	}
	if len(res.Files) > 0 && !res.Cleaned { // the conversation may go on in it
		tree, err := s.own.with(ctx, s.given, s.work(func(p *piece) bool { return p.why == "" }), is)
		if err == nil {
			err = rec.gives(ctx, s.beginning, s.own, tree, s.given)
		}
		if err != nil {
			Log.Printf("%s may be told that he has changed what he has got from %s: %v", rec.RepoRoot, rec.WorktreePath, err)
		}
	}
	return res, nil
}

// done does away with a copy if the owner has all of it by now, or says why it stays.
func (rec WorktreeRecord) done(ctx context.Context, s *standing, commits int, itsGit, before string, res *WorktreeMergeResult) {
	if !s.lets() {
		res.Problem = s.stays
		return
	}
	if rec.hook != nil {
		_ = rec.hook("compare", 0) // all of it is in by now
	}
	if names, err := s.astray(); err != nil || len(names) > 0 {
		res.Problem = say.T("放好以后又逐个比了一遍，%s 在你的目录里和副本里不一样，所以副本留着", someFiles(names))
		if err != nil {
			res.Problem = say.T("放好以后没能再逐个比一遍（%s），所以副本留着", trouble(err))
		}
		return
	}
	if commits > 0 {
		own := gitDir{root: rec.WorktreePath}
		if _, err := own.run(ctx, "update-ref", keptRef+sanitizeRefSegment(filepath.Base(own.root)), "HEAD"); err != nil {
			res.Problem = err.Error()
			return
		}
		res.Commits = commits
	}
	rec.back = true
	err := discard(ctx, rec, itsGit, before)
	if err != nil {
		res.Problem = err.Error()
	}
	res.Cleaned = err == nil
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
