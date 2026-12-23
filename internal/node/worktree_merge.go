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

	"github.com/open-alex/alex/internal/say"
)

// AnyIgnored agrees to lose what Git ignores without having seen the list.
const AnyIgnored = "*"

// hold keeps an undo, a merge and a clean-up out of each other's way. They may
// be at work in different programs; the lock goes with the one that has it.
func (g gitDir) hold(ctx context.Context) (release func(), err error) {
	dir, err := g.run(ctx, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return nil, err
	}
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	release = func() { _ = f.Close() }
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil { // #nosec G115 -- a small number
		release()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			err = say.Errorf("%s 里正在撤销、合并或清理，等它做完再来", g.root)
		}
		return nil, err
	}
	return release, nil
}

// settled refuses while an undo in one of these directories is half done, be it
// that its device went away or that it could not go back.
func settled(ctx context.Context, journalPath string, dirs ...string) error {
	if journalPath == "" {
		return nil
	}
	db, err := sql.Open("sqlite", fmt.Sprintf("file:%s?mode=ro&_pragma=busy_timeout(3000)", journalPath))
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	var known bool // a device that never ran this version keeps no such record
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE name='turn_notes'`).Scan(&known); err != nil || !known {
		return err
	}
	rows, err := db.QueryContext(ctx, `SELECT root FROM turn_notes JOIN turn_changes USING(session_id) WHERE undoing AND after_commit<>''`)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var root string
		if err := rows.Scan(&root); err != nil {
			return err
		}
		for _, dir := range dirs {
			if same, err := oneFile(root, dir); err == nil && same {
				return say.Errorf("%s 里有一次撤销还没做完，先回到那条对话再点一次撤销", dir)
			}
		}
	}
	return rows.Err()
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

// AddIgnored lists what goes with the directory of a session and is in no diff.
func (out *WorktreeDiff) AddIgnored(ctx context.Context) error {
	own := gitDir{root: out.WorktreePath}
	names, err := own.ignoredWithin(ctx)
	out.Ignored, out.IgnoredKey = names, own.keyOf(names)
	return err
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

func notAgreed(ctx context.Context, own gitDir, agreed string) error {
	names, err := own.ignoredWithin(ctx)
	if err != nil || len(names) == 0 || agreed == AnyIgnored || agreed == own.keyOf(names) {
		return err
	}
	return say.Errorf("目录里还有 Git 忽略的 %s，会跟着目录一起删掉。请重新看过再确认，或者保留目录", someFiles(names))
}

// stranded refuses to let go of what only a repository within this one has.
// elsewhere is where the same one is in the owner's checkout.
func stranded(ctx context.Context, own gitDir, elsewhere string) error {
	repos, err := own.repositories(ctx)
	for _, name := range repos {
		sub, theirs := gitDir{root: filepath.Join(own.root, name)}, filepath.Join(elsewhere, name)
		if dirty, err := isGitDirty(ctx, sub.root); err != nil {
			return err
		} else if dirty {
			return say.Errorf("子模块 %s 里还有没提交的改动，目录一删就没有了", name)
		}
		if err := sub.noticed(ctx); err != nil {
			return say.Errorf("子模块 %s：%w", name, err)
		}
		tips, err := sub.run(ctx, "for-each-ref", "--format=%(objectname)", "refs/heads", "refs/stash")
		if err != nil {
			return err
		}
		for _, tip := range append(strings.Fields(tips), sub.head(ctx)) {
			alone, err := sub.run(ctx, "rev-list", "--count", tip, "--not", "--remotes")
			if err != nil {
				return err
			}
			if alone == "0" {
				continue
			}
			if _, err := os.Lstat(filepath.Join(theirs, ".git")); err == nil {
				alone, _ = gitDir{root: theirs}.run(ctx, "rev-list", "--count", tip, "--not", "--all", "HEAD")
			}
			if alone != "0" {
				return say.Errorf("子模块 %s 里有别处都没有的提交，先把它推送出去", name)
			}
		}
		if err := stranded(ctx, sub, theirs); err != nil {
			return err
		}
	}
	return err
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
		release, err := g.hold(ctx)
		if err != nil {
			return res, err
		}
		defer release()
	}
	if err := settled(ctx, rec.JournalPath, repo.root, own.root); err != nil {
		return res, err
	}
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
	if dirty, err := isGitDirty(ctx, repo.root); err != nil {
		return res, err
	} else if dirty {
		return res, say.Errorf("主仓库里还有没提交的改动，先提交好再合并")
	}
	if err := own.noticed(ctx); err != nil {
		return res, err
	}
	if !keep {
		if err := stranded(ctx, own, repo.root); err != nil {
			return res, err
		}
		if err := notAgreed(ctx, own, agreed); err != nil {
			return res, err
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
	if keep {
		return res, nil
	}
	// The work is in by now, whatever becomes of the directory.
	if err = own.noticed(ctx); err == nil {
		err = notAgreed(ctx, own, agreed)
	}
	if again, e := live.now(ctx); err == nil && (e != nil || again != tree || own.head(ctx) != head) {
		err = say.Errorf("目录里刚刚又有了新的改动")
	}
	if err == nil {
		err = dropWorktree(ctx, rec)
	}
	if err != nil {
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
	states, err := g.list(ctx, "status", "--porcelain", "-z", "--no-renames", "--untracked-files=all", "--ignore-submodules=none")
	if err != nil {
		return say.T("看不出主仓库现在是什么样子，请到那里看一下")
	} else if len(states) == 0 {
		return say.T("主仓库没有动")
	}
	for i, s := range states {
		states[i] = s[3:]
	}
	return say.T("主仓库里已经写进去 %s，用 git -C %s stash -u 可以把它们收起来", someFiles(states), ShellQuote(g.root))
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

func applyPatch(ctx context.Context, repo gitDir, patch []byte, flags ...string) error {
	cmd := repo.command(ctx, slices.Concat([]string{"-c", "apply.whitespace=nowarn", "-c", "apply.ignoreWhitespace=no", "-c", "core.safecrlf=false", "apply"}, flags)...)
	cmd.Stdin = bytes.NewReader(patch)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git apply: %w: %s", err, bytes.TrimSpace(out))
	}
	return nil
}

// CleanWorktree removes the directory of a session. Unless forced to, it keeps
// what is nowhere else; what Git ignores goes only if agreed says so.
func CleanWorktree(ctx context.Context, rec WorktreeRecord, force bool, agreed string) error {
	if !isDir(rec.WorktreePath) {
		return dropWorktree(ctx, rec)
	}
	own := gitDir{root: rec.WorktreePath}
	release, err := own.hold(ctx)
	if err != nil {
		return err
	}
	defer release()
	if !force {
		if err := settled(ctx, rec.JournalPath, own.root); err != nil {
			return err
		}
		if now, err := own.midway(ctx); err != nil {
			return err
		} else if now != "" {
			return say.Errorf("这条对话的目录正%s到一半，先做完或放弃它再清理", now)
		}
		if dirty, err := isGitDirty(ctx, own.root); err != nil {
			return err
		} else if dirty {
			return say.Errorf("目录里还有没提交的改动，清理后就找不回来了")
		}
		if err := own.noticed(ctx); err != nil {
			return err
		}
		alone, err := own.run(ctx, "rev-list", "--count", "HEAD", "--not", "--branches", "--tags", "--remotes")
		if err != nil {
			return err
		}
		if alone != "0" {
			return say.Errorf("还有 %s 个提交没有合并，清理后就找不回来了", alone)
		}
		if err := stranded(ctx, own, rec.RepoRoot); err != nil {
			return err
		}
	}
	if err := notAgreed(ctx, own, agreed); err != nil {
		return err
	}
	return dropWorktree(ctx, rec)
}

func dropWorktree(ctx context.Context, rec WorktreeRecord) error {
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
