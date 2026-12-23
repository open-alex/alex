package node

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/say"
)

// AnyIgnored agrees to lose what Git ignores without having seen the list.
const AnyIgnored = "*"

// AddIgnored lists what goes with the directory of a session and is in no diff.
func (out *WorktreeDiff) AddIgnored(ctx context.Context) error {
	names, err := gitDir{root: out.WorktreePath}.ignoredWithin(ctx)
	out.Ignored, out.IgnoredKey = names, ignoredKey(names)
	return err
}

func ignoredKey(names []string) string {
	if len(names) == 0 {
		return ""
	}
	sum := sha256.Sum256([]byte(strings.Join(names, "\x00")))
	return hex.EncodeToString(sum[:8])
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
	if err != nil || len(names) == 0 || agreed == AnyIgnored || agreed == ignoredKey(names) {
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
	if hit, err := repo.inTheWay(ctx, incoming); err != nil {
		return res, err
	} else if len(hit) > 0 {
		return res, say.Errorf("主仓库里有 Git 没有管的 %s，合并会盖掉它们。先挪走或改名再合并", someFiles(hit))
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
			return res, say.Errorf("改动套不上，主仓库没有动：%w", err)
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
			return res, say.Errorf("提交已经合入主仓库，但没提交的改动只写进去一部分，完整的还在这条对话的目录里：%w", err)
		} else if err != nil {
			return res, say.Errorf("改动只写进主仓库一部分，完整的还在这条对话的目录里：%w", err)
		}
		res.AppliedPatch, res.CopiedFiles = true, untracked
	}
	if keep {
		return res, nil
	}
	// The work is in by now, whatever becomes of the directory.
	err = notAgreed(ctx, own, agreed)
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

// inTheWay finds the owner's files that Git knows nothing of, and would write over.
func (g gitDir) inTheWay(ctx context.Context, incoming []Change) (hit []string, err error) {
	files, err := g.list(ctx, "ls-files", "-z")
	if err != nil {
		return nil, err
	}
	loose, err := g.list(ctx, "ls-files", "-o", "--directory", "-z")
	if err != nil {
		return nil, err
	}
	tracked := map[string]bool{}
	for _, name := range files {
		tracked[name] = true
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
			if !info.IsDir() || name == c.Path && slices.ContainsFunc(loose, func(s string) bool {
				return strings.HasPrefix(s, name+"/") || strings.HasPrefix(name+"/", s) && strings.HasSuffix(s, "/")
			}) {
				hit = append(hit, name)
				break
			}
		}
	}
	return slices.Compact(hit), nil
}

func mergeCommits(ctx context.Context, repo gitDir, head string) error {
	if _, err := gitRun(ctx, repo.root, "merge", "--ff-only", head); err == nil {
		return nil
	}
	_, err := gitRun(ctx, repo.root, "merge", "--no-edit", head) // in the owner's name
	if err == nil {
		return nil
	}
	both, _ := repo.list(ctx, "diff", "--name-only", "--diff-filter=U", "-z")
	if repo.unfinished(ctx) == whyMerge {
		if _, err := gitRun(ctx, repo.root, "merge", "--abort"); err != nil {
			return say.Errorf("提交有冲突，主仓库停在合并到一半的地方，请到那里处理：%w", err)
		}
	}
	if len(both) > 0 {
		return say.Errorf("%s 两边都改过，合不到一起。主仓库没有动", someFiles(both))
	}
	return say.Errorf("提交合不进去，主仓库没有动：%w", err)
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
	if !force {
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
