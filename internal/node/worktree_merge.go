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
	"sync"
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
		return say.Errorf("主目录里另一条对话正在做，等它做完再合并")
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

// hidden finds files that have changed, where Git was told to take no notice.
func (g gitDir) hidden(ctx context.Context) ([]string, error) {
	files, err := g.list(ctx, "ls-files", "-v", "-z")
	if err != nil {
		return nil, err
	}
	var marked strings.Builder
	for _, line := range files {
		tag, name, _ := strings.Cut(line, " ")
		if tag == "S" { // not checked out, most of the time
			if _, err := os.Lstat(filepath.Join(g.root, name)); errors.Is(err, fs.ErrNotExist) {
				continue
			}
		}
		if tag == "S" || tag != strings.ToUpper(tag) {
			marked.WriteString(name + "\x00")
		}
	}
	if marked.Len() == 0 {
		return nil, nil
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
	for _, flag := range []string{"--no-assume-unchanged", "--no-skip-worktree"} {
		cmd := live.command(ctx, "update-index", flag, "-z", "--stdin")
		cmd.Stdin = strings.NewReader(marked.String())
		if out, err := cmd.CombinedOutput(); err != nil {
			return nil, fmt.Errorf("git update-index: %w: %s", err, bytes.TrimSpace(out))
		}
	}
	changed, err := live.list(ctx, "diff", "--name-only", "-z", "--no-ext-diff", "--ignore-submodules=none")
	return slices.DeleteFunc(changed, func(name string) bool { return !strings.Contains("\x00"+marked.String(), "\x00"+name+"\x00") }), err
}

// noticed refuses to let go of changes no status would show.
func (g gitDir) noticed(ctx context.Context) error {
	if names, err := g.hidden(ctx); err != nil {
		return err
	} else if len(names) > 0 {
		return say.Errorf("%s 改过，但 Git 被设成不看它们的改动（assume-unchanged 或 skip-worktree），这些改动会丢。先取消这个设置并提交，或把改动挪走", someFiles(names))
	}
	return nil
}

// AddLosses lists what goes with the directory of a session: what Git ignores,
// which is in no diff, and what only a clean-up by force takes along.
func (out *WorktreeDiff) AddLosses(ctx context.Context) error {
	own := gitDir{root: out.WorktreePath}
	names, err := own.ignoredWithin(ctx)
	out.Ignored, out.IgnoredKey = names, own.keyOf(names)
	out.Losses, out.LossesKey = own.losses(ctx, out.RepoRoot, names)
	return err
}

// losses tells what is in the directory of a session and nowhere else. key
// stands for all that, and for the files Git ignores there, as it is now.
func (g gitDir) losses(ctx context.Context, elsewhere string, ignored []string) (said []string, key string) {
	blind := func(err error) {
		if err != nil {
			said = append(said, say.T("可能还有别的，没能看全（%s）", err))
		}
	}
	var only []string
	var unsure error
	var aside sync.WaitGroup
	aside.Go(func() { only, unsure = g.stripped(ctx, elsewhere) }) // it takes the longest
	now, err := g.midway(ctx)
	if blind(err); now != "" {
		said = append(said, say.T("正%s到一半", now))
	}
	files, err := g.uncommitted(ctx)
	if blind(err); len(files) > 0 {
		said = append(said, say.T("没提交的改动：%s", someFiles(files)))
	}
	hidden, err := g.hidden(ctx)
	if blind(err); len(hidden) > 0 {
		said = append(said, say.T("改过，但 Git 被设成不看的：%s", someFiles(hidden)))
	}
	aside.Wait()
	if blind(unsure); len(only) > 0 {
		said = append(said, say.T("被仓库的过滤器去掉、没存进 Git 的内容：%s", someFiles(only)))
	}
	alone, err := g.run(ctx, "rev-list", "--count", "HEAD", "--not", "--branches", "--tags", "--remotes")
	if blind(err); err == nil && alone != "0" {
		said = append(said, say.T("%s 个提交还没有合并", alone))
	}
	inside, err := stranded(ctx, g, elsewhere)
	blind(err)
	said = append(said, inside...)
	sum := sha256.Sum256([]byte(strings.Join(append(said, g.head(ctx), g.keyOf(slices.Concat(files, hidden, only, ignored))), "\x00")))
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

// stranded tells what only a repository within this one has. elsewhere is where
// the same one is in the owner's checkout.
func stranded(ctx context.Context, own gitDir, elsewhere string) (said []string, err error) {
	repos, err := own.repositories(ctx)
	for _, name := range repos {
		sub, theirs := gitDir{root: filepath.Join(own.root, name)}, gitDir{root: filepath.Join(elsewhere, name)}
		files, err := sub.uncommitted(ctx)
		if err != nil {
			return nil, err
		} else if len(files) > 0 {
			said = append(said, say.T("子模块 %s 里没提交的改动：%s", name, someFiles(files)))
		}
		hidden, err := sub.hidden(ctx)
		if err != nil {
			return nil, err
		} else if len(hidden) > 0 {
			said = append(said, say.T("子模块 %s 里 Git 被设成不看的改动：%s", name, someFiles(hidden)))
		}
		tips, err := sub.run(ctx, "for-each-ref", "--format=%(objectname)", "refs/heads", "refs/stash")
		if err != nil {
			return nil, err
		}
		alone, err := sub.run(ctx, slices.Concat([]string{"rev-list"}, strings.Fields(tips), []string{sub.head(ctx), "--not", "--remotes"})...)
		if err != nil {
			return nil, err
		}
		commits := strings.Fields(alone)
		if _, err := os.Lstat(filepath.Join(theirs.root, ".git")); err == nil && len(commits) > 0 {
			have, _, _ := theirs.read(ctx, 256<<20, "rev-list", "--all", "HEAD")
			commits = slices.DeleteFunc(commits, func(commit string) bool { return bytes.Contains(have, []byte(commit)) })
		}
		if len(commits) > 0 {
			said = append(said, say.T("子模块 %s 里 %d 个别处都没有的提交", name, len(commits)))
		}
		deeper, err := stranded(ctx, sub, theirs.root)
		if err != nil {
			return nil, err
		}
		said = append(said, deeper...)
	}
	return said, err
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
			sub := gitDir{root: filepath.Join(g.root, name)}
			if _, err := os.Lstat(filepath.Join(sub.root, ".git")); err != nil {
				continue
			}
			deeper, err := sub.stripped(ctx, filepath.Join(elsewhere, name))
			if err != nil {
				return nil, err
			}
			for _, d := range deeper {
				names = append(names, name+"/"+d)
			}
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

// MergeWorktree brings the commits of a session's own directory, and what is
// not committed there yet, to the repository. Whatever can go wrong is looked
// for before anything moves. Once all is in, the directory goes, unless it is
// to be kept; what Git ignores goes with it only if agreed says so.
func MergeWorktree(ctx context.Context, rec WorktreeRecord, keep bool, agreed string) (WorktreeMergeResult, error) {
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
	itsGit, err := own.run(ctx, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return res, err
	}
	seen := own.asSeen(itsGit)
	if now, err := repo.midway(ctx); err != nil {
		return res, err
	} else if now != "" {
		return res, say.Errorf("主仓库正%s到一半，先做完或放弃它再合并", now)
	}
	if now, err := own.midway(ctx); err != nil {
		return res, err
	} else if now != "" {
		return res, say.Errorf("这条对话的目录正%s到一半，先做完或放弃它再合并", now)
	}
	if currentBranch(ctx, repo.root) == "" {
		return res, say.Errorf("主仓库现在不在任何分支上，合进去的提交会没有着落。先切到一个分支再合并")
	}
	if files, err := repo.uncommitted(ctx); err != nil {
		return res, err
	} else if len(files) > 0 {
		return res, say.Errorf("主仓库里还有没提交的改动：%s。是你自己的就先提交好再合并；是上次合并到一半断了留下的，先用 git -C %s stash -u 收起来再合并", someFiles(files), ShellQuote(repo.root))
	}
	if err := own.noticed(ctx); err != nil {
		return res, err
	}
	if !keep {
		if alone, err := stranded(ctx, own, repo.root); err != nil {
			return res, err
		} else if len(alone) > 0 {
			return res, say.Errorf("%s。目录一删就没有了，先提交并推送出去，或者保留目录", strings.Join(alone, say.T("；")))
		}
		if ignored, err := own.ignoredWithin(ctx); err != nil {
			return res, err
		} else if len(ignored) > 0 && agreed != AnyIgnored && agreed != own.keyOf(ignored) {
			return res, notAgreed(ignored)
		}
	}
	ahead, err := countAheadCommits(ctx, rec.RepoRoot, rec.WorktreePath)
	if err != nil {
		return res, err
	}
	head, theirs := own.head(ctx), repo.head(ctx)
	base, err := own.run(ctx, "merge-base", theirs, head)
	if err != nil {
		return res, err
	}
	index, err := own.run(ctx, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return res, err
	}
	live, done, err := own.live(ctx, index, head)
	if err != nil {
		return res, err
	}
	defer done()
	tree, err := live.now(ctx)
	if err != nil {
		return res, err
	}
	loose, err := live.changed(ctx, head, tree)
	if err != nil {
		return res, err
	}
	for _, c := range loose {
		if c.Was.Mode == gitlink || c.Is.Mode == gitlink {
			return res, say.Errorf("%s 是目录里的另一个仓库，它的改动没法一起合并，先在对话的目录里提交或挪走", c.Path)
		}
	}
	if names, err := repo.notCheckedOut(ctx, loose); err != nil {
		return res, err
	} else if len(names) > 0 {
		return res, say.Errorf("主仓库里没有检出 %s，没提交的改动带不过去。先在对话的目录里提交（要用 git add --sparse），再合并", someFiles(names))
	}
	if err := repo.sameRules(ctx, live, loose); err != nil {
		return res, err
	}
	incoming, err := live.changed(ctx, base, tree)
	if err != nil {
		return res, err
	}
	hit, renamed, err := repo.inTheWay(ctx, incoming)
	if err != nil {
		return res, err
	} else if len(hit) > 0 {
		return res, say.Errorf("主仓库里有 Git 没有管的 %s，合并会盖掉它们。先挪走或改名再合并", someFiles(hit))
	}
	for _, c := range loose { // there is no patch that would do it
		if c.Was.Blob == "" && slices.Contains(renamed, c.Path) {
			return res, say.Errorf("%s 只是名字的大小写或写法变了，还没有提交，套不到主仓库。先在对话的目录里提交再合并", c.Path)
		}
	}
	untracked, err := untrackedFiles(ctx, own.root)
	if err != nil {
		return res, err
	}
	patch, clipped, err := live.read(ctx, 1<<30, "diff-tree", "-r", "-p", "--binary", "--full-index", "--no-ext-diff", "--no-textconv", "--no-renames", "--no-color", head, tree)
	if err != nil {
		return res, err
	} else if clipped {
		return res, say.Errorf("没提交的改动太大，先在对话的目录里提交再合并")
	}

	// From here on it goes through, even if nobody waits for the answer.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
	defer cancel()
	if ahead > 0 {
		if err := mergeCommits(ctx, repo, head); err != nil {
			return res, err
		}
		res.MergedCommit = true
		if err := repo.sameRules(ctx, live, loose); err != nil { // the commits may have brought others
			return res, say.Errorf("提交已经合入主仓库，但没提交的改动套不上，都还在这条对话的目录里：%w", err)
		}
	}
	if len(loose) > 0 {
		if err := applyPatch(ctx, repo, patch, "--check"); err != nil && res.MergedCommit {
			return res, say.Errorf("提交已经合入主仓库，但没提交的改动套不上，都还在这条对话的目录里：%w", err)
		} else if err != nil {
			return res, say.Errorf("改动套不上。%s：%w", repo.leftBy(ctx), err)
		}
		err := applyPatch(ctx, repo, patch)
		for _, c := range loose { // Git knows two permissions only
			if err != nil {
				break
			}
			if info, e := os.Lstat(filepath.Join(own.root, c.Path)); e == nil && info.Mode().IsRegular() {
				err = os.Chmod(filepath.Join(repo.root, c.Path), permissions(info))
			}
		}
		if err != nil && res.MergedCommit {
			return res, say.Errorf("提交已经合入主仓库，但没提交的改动没能都写进去，完整的还在这条对话的目录里。%s：%w", repo.leftBy(ctx), err)
		} else if err != nil {
			return res, say.Errorf("改动没能都写进去，完整的还在这条对话的目录里。%s：%w", repo.leftBy(ctx), err)
		}
		res.AppliedPatch, res.CopiedFiles = true, untracked
	}
	if err := repo.sameFilters(ctx, live, incoming); err != nil {
		res.Problem = err.Error()
		return res, nil
	}
	if keep {
		return res, nil
	}
	// The work is in by now, whatever becomes of the directory.
	if err = dropWorktree(ctx, rec, itsGit, seen); err != nil {
		res.Problem = err.Error()
	}
	res.Cleaned = err == nil
	return res, nil
}

// leftBy says what something that failed has left in the owner's checkout. There
// was nothing to commit there before.
func (g gitDir) leftBy(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	files, err := g.uncommitted(ctx)
	if err != nil {
		return say.T("看不出主仓库现在是什么样子，请到那里看一下")
	} else if len(files) == 0 {
		return say.T("主仓库没有动")
	}
	return say.T("主仓库里已经写进去 %s，用 git -C %s stash -u 可以把它们收起来", someFiles(files), ShellQuote(g.root))
}

// inTheWay finds the owner's files that Git knows nothing of, and would write
// over. A file that only goes by another name from now on is not in the way.
func (g gitDir) inTheWay(ctx context.Context, incoming []Change) (hit, renamed []string, err error) {
	files, err := g.list(ctx, "ls-files", "-z")
	if err != nil {
		return nil, nil, err
	}
	loose, err := g.list(ctx, "ls-files", "-o", "--directory", "-z")
	if err != nil {
		return nil, nil, err
	}
	tracked := map[string]bool{}
	for _, name := range files {
		tracked[name] = true
	}
	leaving := map[mark]bool{}
	for _, c := range incoming {
		if c.Is.Blob == "" && tracked[c.Path] {
			if info, err := os.Lstat(filepath.Join(g.root, c.Path)); err == nil {
				leaving[markOf(info).number()] = true
			}
		}
	}
	for _, c := range incoming {
		if c.Is.Blob == "" || tracked[c.Path] {
			continue
		}
		for i, r := range c.Path + "/" {
			if r != '/' {
				continue
			}
			name := c.Path[:i]
			info, err := os.Lstat(filepath.Join(g.root, name))
			if err != nil || tracked[name] {
				break
			}
			if name == c.Path && leaving[markOf(info).number()] {
				renamed = append(renamed, name)
				break
			}
			if !info.IsDir() || name == c.Path && slices.ContainsFunc(loose, func(s string) bool {
				return strings.HasPrefix(s, name+"/") || strings.HasPrefix(name+"/", s) && strings.HasSuffix(s, "/")
			}) {
				hit = append(hit, name)
				break
			}
		}
	}
	return slices.Compact(hit), renamed, nil
}

func mergeCommits(ctx context.Context, repo gitDir, head string) error {
	names, _ := repo.names(ctx) // or else Git goes by what it was told
	// Once and no more: a second try finds what the first has left, and speaks of that.
	cmd := gitDir{root: repo.root, flags: names}.command(ctx, "merge", "--ff", "--no-edit", head)
	cmd.Env = nil // in the owner's name
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	err = fmt.Errorf("git merge: %w: %s", err, bytes.TrimSpace(out))
	ctx = context.WithoutCancel(ctx)
	both, _ := repo.list(ctx, "diff", "--name-only", "--diff-filter=U", "-z")
	if repo.unfinished(ctx) == whyMerge {
		if _, err := gitRun(ctx, repo.root, "merge", "--abort"); err != nil {
			return say.Errorf("提交有冲突，主仓库停在合并到一半的地方，请到那里处理：%w", err)
		}
	}
	if len(both) > 0 {
		return say.Errorf("%s 两边都改过，合不到一起。%s", someFiles(both), repo.leftBy(ctx))
	}
	return say.Errorf("提交合不进去。%s：%w", repo.leftBy(ctx), err)
}

// notCheckedOut lists the changed files that Git has here, and the disk does not.
func (g gitDir) notCheckedOut(ctx context.Context, changes []Change) ([]string, error) {
	var names []string
	for _, c := range changes {
		if _, err := os.Lstat(filepath.Join(g.root, c.Path)); c.Was.Blob != "" && absent(err) {
			names = append(names, c.Path)
		}
	}
	if len(names) == 0 {
		return nil, nil
	}
	g.flags = append(slices.Clip(g.flags), "--literal-pathspecs")
	return g.list(ctx, slices.Concat([]string{"ls-files", "-z", "--"}, names)...)
}

// sameRules refuses changes that would not come out the same. git apply goes by the
// rules that are checked out here before it begins, and by no others.
func (g gitDir) sameRules(ctx context.Context, own gitDir, loose []Change) error {
	g.index = own.index + ".none"
	names, err := g.otherwise(ctx, own, loose, "filter", "text", "eol", "crlf", "ident", "working-tree-encoding")
	if err == nil && len(names) > 0 {
		err = say.Errorf("%s 在主仓库里的过滤或换行规则（.gitattributes）和这条对话的目录里不一样，或者没有检出，没提交就合过去会变样，比如 Git LFS 的文件只剩一行指针。先在对话的目录里提交规则和文件，再合并", someFiles(names))
	}
	return err
}

// sameFilters finds what this checkout has got only as Git keeps it, for want of a
// filter.
func (g gitDir) sameFilters(ctx context.Context, own gitDir, incoming []Change) error {
	names, err := g.otherwise(ctx, own, incoming, "filter")
	if err == nil && len(names) > 0 {
		err = say.Errorf("主仓库里没有 %s 的过滤规则（.gitattributes），那里只有过滤后的样子，比如 Git LFS 的一行指针。先在主仓库补回规则、重新检出这些文件，再清理这个目录", someFiles(names))
	}
	return err
}

// otherwise lists the files that own has other rules for. One without a filter
// there is as it should be when only filters are asked for.
func (g gitDir) otherwise(ctx context.Context, own gitDir, changes []Change, rules ...string) (names []string, err error) {
	var input strings.Builder
	for _, c := range changes {
		if c.Is.Blob != "" && c.Is.Mode != gitlink {
			input.WriteString(c.Path + "\x00")
		}
	}
	if input.Len() == 0 {
		return nil, nil
	}
	args := slices.Concat([]string{"check-attr", "-z", "--stdin"}, rules)
	here, err := g.ask(ctx, input.String(), args...)
	if err != nil {
		return nil, err
	}
	there, err := own.ask(ctx, input.String(), args...)
	if err != nil {
		return nil, err
	}
	is := strings.Split(here, "\x00")
	for i, rule := range strings.Split(there, "\x00") {
		if i%3 == 2 && rule != is[i] && (len(rules) > 1 || rule != "unspecified" && rule != "unset") {
			names = append(names, is[i-2])
		}
	}
	return slices.Compact(names), nil
}

func applyPatch(ctx context.Context, repo gitDir, patch []byte, flags ...string) error {
	cmd := repo.command(ctx, slices.Concat([]string{"-c", "apply.whitespace=nowarn", "-c", "apply.ignoreWhitespace=no", "-c", "core.safecrlf=false", "apply"}, flags)...)
	cmd.Stdin = bytes.NewReader(patch)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git apply: %w: %s", err, bytes.TrimSpace(out))
	}
	return nil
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
	itsGit, err := own.run(ctx, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return err
	}
	seen := own.asSeen(itsGit)
	ignored, err := own.ignoredWithin(ctx)
	if err != nil {
		return err
	}
	said, key := own.losses(ctx, rec.RepoRoot, ignored)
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

// dropWorktree lets go of a directory whose work is in the owner's by now.
func dropWorktree(ctx context.Context, rec WorktreeRecord, itsGit, seen string) error {
	if only, err := (gitDir{root: rec.WorktreePath}).stripped(ctx, rec.RepoRoot); err != nil {
		return err
	} else if len(only) > 0 {
		return say.Errorf("这个仓库的过滤器去掉了 %s 里的一些内容（例如 notebook 的输出），它们没有合进去，只有这个目录里有。要留的先复制出来，再强制清理", someFiles(only))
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
	if rec.JournalPath != "" {
		return DeleteJournalWorktree(ctx, rec.JournalPath, rec.WorktreePath)
	}
	return nil
}

// isGitDirty does not go by what the owner likes to be shown.
func isGitDirty(ctx context.Context, dir string) (bool, error) {
	out, err := gitRun(ctx, dir, "status", "--porcelain", "--untracked-files=normal", "--ignore-submodules=none")
	return strings.TrimSpace(out) != "", err
}
