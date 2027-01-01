package node

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"golang.org/x/sync/errgroup"
)

// changeRepository does what the owner asks of a working directory from his page.
// It goes by the directories this device has opened to him, like all of his pages.
func (d *Daemon) changeRepository(ctx context.Context) func(protocol.RepositoryChange) (any, error) {
	return func(q protocol.RepositoryChange) (any, error) {
		ctx, cancel := context.WithTimeout(ctx, 80*time.Second)
		defer cancel()
		now, err := d.standing(ctx, q.Path)
		if err == nil && (q.Do == protocol.RepositoryBranches || q.Do == protocol.RepositoryBranch) {
			now.Branches, err = branchesOf(ctx, now.Path)
		}
		if err != nil || q.Do == protocol.RepositoryLook || q.Do == protocol.RepositoryBranches {
			return now, err
		}
		defer d.spares.hold(now.Main)()
		path := now.Path
		switch q.Do {
		case protocol.RepositoryBranch:
			if !slices.Contains(now.Branches, q.To) {
				return nil, say.Errorf("这个仓库里没有分支「%s」", q.To)
			}
			_, err = gitFor(ctx, path, "switch", q.To)
		case protocol.RepositoryPull:
			if now.Upstream == "" {
				return nil, say.Errorf("这个分支没有跟着哪个远端分支，不知道从哪里拉")
			}
			_, err = gitFor(ctx, path, "pull", "--ff-only")
		case protocol.RepositoryMove:
			path, err = d.moveRepository(ctx, now, q.To)
		case protocol.RepositoryDelete:
			if q.Seen != now.Seen {
				return nil, say.Errorf("这里刚才又有了改动，请重新核对")
			}
			return d.deleteRepository(ctx, now)
		default:
			return nil, errors.New("unknown change of a repository")
		}
		if err != nil {
			return nil, err
		}
		return d.standing(ctx, path)
	}
}

// gitFor lets the owner read what Git says against it.
func gitFor(ctx context.Context, dir string, args ...string) (string, error) {
	out, err := spareGit(ctx, dir, args...)
	if err != nil && !say.Ours(err) {
		text := err.Error()
		if _, said, ok := strings.Cut(text, ": "); ok { // past our "git pull"
			text = said
		}
		if _, said, ok := strings.Cut(text, ": "); ok && strings.HasPrefix(text, "exit status") {
			text = said
		}
		return "", say.Errorf("Git 没有照做：%s", strings.TrimSpace(text))
	}
	return out, err
}

// mayChange is whether the owner can work on a directory of this device from his page.
func (d *Daemon) mayChange(path string) error {
	roots, err := projectRoots(d.cfg.NodeDir)
	if err != nil {
		return err
	}
	if withinProjectRoot(roots, path) == "" || !d.mayOpen() && withinProjectRoot([]string{realPath(d.grant.Work)}, path) == "" {
		return errNotOpened
	}
	if withinProjectRoot([]string{realPath(d.cfg.NodeDir), d.spareRoot()}, path) != "" {
		return say.Errorf("这是 Alex 自己放东西的目录，请在对话里处理")
	}
	return nil
}

// standsHere refuses to take a directory away from under something that needs it.
func (d *Daemon) standsHere(path string) error {
	needed := []string{ownHome(), realPath(d.cfg.NodeDir), d.spareRoot()}
	if d.grant != nil {
		needed = append(needed, d.grant.Work, d.grant.Scratch, d.grant.Checkout, d.grant.StagingRoot)
	}
	roots, err := projectRoots(d.cfg.NodeDir)
	if err != nil {
		return err
	}
	needed = append(append(needed, roots...), d.openRoots...)
	for _, dir := range needed {
		if dir != "" && dir != everything && withinProjectRoot([]string{path}, dir) != "" {
			return say.Errorf("这台设备的设置里用着 %s，不能动它", dir)
		}
	}
	return nil
}

func linesOf(text string) []string {
	return strings.FieldsFunc(text, func(r rune) bool { return r == '\n' })
}

// branchesOf has his own first, the latest before the others.
func branchesOf(ctx context.Context, path string) ([]string, error) {
	refs, err := gitFor(ctx, path, "for-each-ref", "--sort=-committerdate", "--format=%(refname)", "refs/heads", "refs/remotes")
	if err != nil {
		return nil, err
	}
	var own, far []string
	for _, ref := range linesOf(refs) {
		if name, ok := strings.CutPrefix(ref, "refs/heads/"); ok {
			own = append(own, name)
		} else if _, name, _ = strings.Cut(strings.TrimPrefix(ref, "refs/remotes/"), "/"); name != "HEAD" {
			far = append(far, name)
		}
	}
	for _, name := range far {
		if name != "" && !slices.Contains(own, name) {
			own = append(own, name)
		}
	}
	return slices.DeleteFunc(own, func(name string) bool { return strings.HasPrefix(name, "-") }), nil
}

func (d *Daemon) standing(ctx context.Context, path string) (out protocol.RepositoryStanding, err error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || realPath(path) != path {
		return out, say.Errorf("目录不在了，或者换了地方，请重新扫描")
	}
	if err = d.mayChange(path); err != nil {
		return out, err
	}
	disk, err := os.OpenRoot(everything)
	if err != nil {
		return out, directoryError(err)
	}
	defer func() { _ = disk.Close() }()
	info, ok := repoInfo(disk, everything, path)
	if !ok {
		return out, say.Errorf("这里不是一个完整的 Git 仓库，请重新扫描")
	}
	collectManifestFacts(disk, strings.TrimPrefix(path, everything), &info)
	out.RepositoryIdentity = info

	count := func(text string) int { n, _ := strconv.Atoi(strings.TrimLeft(text, "+-")); return n }
	own := info.Path == info.Main
	// Each of these starts a program, and he may be looking at hundreds of worktrees.
	var status, unpushed, stashes, trees string
	var asked errgroup.Group
	ask := func(out *string, args ...string) {
		asked.Go(func() (err error) {
			*out, err = gitFor(ctx, path, args...)
			return err
		})
	}
	ask(&status, "status", "--porcelain=v2", "--branch", "--untracked-files=normal")
	if own {
		ask(&unpushed, "rev-list", "--count", "--branches", "--not", "--remotes")
		ask(&stashes, "stash", "list", "--format=%H")
		ask(&trees, "worktree", "list", "--porcelain")
	}
	if err = asked.Wait(); err != nil {
		return out, err
	}
	var head, changed string
	for _, line := range linesOf(status) {
		note, ok := strings.CutPrefix(line, "# branch.")
		if !ok {
			out.Changed++
			changed += line + "\n"
			continue
		}
		name, value, _ := strings.Cut(note, " ")
		switch name {
		case "oid":
			if value != "(initial)" {
				head = value
			}
		case "upstream":
			out.Upstream = value
		case "ab":
			ahead, behind, _ := strings.Cut(value, " ")
			out.Ahead, out.Behind = count(ahead), count(behind)
		}
	}
	if head != "" {
		// Commits on no branch are easy to overlook.
		loose := ""
		if out.Branch == "detached" {
			args := []string{"rev-list", "--count", "HEAD", "--not", "--branches", "--tags", "--remotes"}
			if loose, err = gitFor(ctx, path, args...); err != nil {
				return out, err
			}
		}
		out.Unpushed = count(unpushed) + count(loose)
		last, err := gitFor(ctx, path, "log", "-1", "--format=%ct")
		if err != nil {
			return out, err
		}
		out.At, _ = strconv.ParseInt(last, 10, 64)
	}
	out.Stashes = len(linesOf(stashes))
	for _, line := range linesOf(trees) {
		// One whose directory is gone hangs on nothing any more.
		if tree, ok := strings.CutPrefix(line, "worktree "); ok && tree != path && isDir(tree) {
			out.Worktrees = append(out.Worktrees, tree)
		}
	}
	base, err := os.OpenRoot(path)
	if err != nil {
		return out, directoryError(err)
	}
	defer func() { _ = base.Close() }()
	few, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	inside := repositoriesBelow(few, base, path)
	if few.Err() != nil {
		return out, say.Errorf("目录太大，没来得及核对里面还有没有别的仓库，请稍后再试")
	}
	for _, other := range append(inside.clones, inside.worktrees...) {
		if other != path && !slices.Contains(out.Worktrees, other) {
			out.Inside = append(out.Inside, other)
		}
	}
	out.Seen = domain.ComputeHash(head, info.Branch, changed, strconv.Itoa(out.Unpushed), stashes, strings.Join(out.Worktrees, "\n"), strings.Join(out.Inside, "\n"))[:24]
	return out, nil
}

// moveRepository gives a directory another name or another place on the same disk.
func (d *Daemon) moveRepository(ctx context.Context, now protocol.RepositoryStanding, to string) (string, error) {
	if to = strings.TrimSpace(to); to != "" && !strings.ContainsRune(to, filepath.Separator) {
		to = filepath.Join(filepath.Dir(now.Path), to)
	}
	to = inHome(to)
	if !filepath.IsAbs(to) || strings.ContainsAny(to, "\x00\r\n") {
		return "", say.Errorf("请填新的名字，或者绝对路径")
	}
	to = filepath.Clean(to)
	in := realPath(filepath.Dir(to))
	if in == "" || !isDir(in) {
		return "", say.Errorf("%s 不存在，先建好再移", filepath.Dir(to))
	}
	to = filepath.Join(in, filepath.Base(to))
	if err := errors.Join(d.mayChange(to), d.standsHere(now.Path)); err != nil {
		return "", err
	}
	if withinProjectRoot([]string{now.Path}, to) != "" {
		return "", say.Errorf("不能移到它自己里面")
	}
	if _, err := os.Lstat(to); !errors.Is(err, os.ErrNotExist) {
		return "", say.Errorf("%s 已经有了，换个名字", to)
	}
	if now.Path != now.Main {
		_, err := gitFor(ctx, now.Main, "worktree", "move", now.Path, to)
		return to, err
	}
	if err := os.Rename(now.Path, to); err != nil {
		return "", say.Errorf("没能移过去：%s", reasonOf(err))
	}
	if len(now.Worktrees) == 0 {
		return to, nil
	}
	// Each side has the address of the other one written down.
	args := []string{"worktree", "repair"}
	for _, tree := range now.Worktrees {
		if rel, err := filepath.Rel(now.Path, tree); err == nil && filepath.IsLocal(rel) {
			tree = filepath.Join(to, rel)
		}
		args = append(args, tree)
	}
	if _, err := gitFor(ctx, to, args...); err != nil {
		return "", errors.Join(err, os.Rename(to, now.Path))
	}
	return to, nil
}

func reasonOf(err error) string {
	var link *os.LinkError
	if errors.As(err, &link) {
		return link.Err.Error()
	}
	return err.Error()
}

var notInNames = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

// deleteRepository takes a working directory away. Nothing is lost by it: a worktree
// that has no more than its repository goes for good, all others go into the trash,
// and commits that only a worktree had get a branch.
func (d *Daemon) deleteRepository(ctx context.Context, now protocol.RepositoryStanding) (any, error) {
	if err := d.standsHere(now.Path); err != nil {
		return nil, err
	}
	if len(now.Worktrees) > 0 {
		return nil, say.Errorf("还有 %d 个工作树挂在它下面，先删掉它们", len(now.Worktrees))
	}
	gone := protocol.RepositoryStanding{RepositoryIdentity: now.RepositoryIdentity}
	var err error
	if now.Path == now.Main {
		gone.Trash, err = toTrash(now.Path)
		return gone, err
	}
	if now.Unpushed > 0 {
		branches, err := branchesOf(ctx, now.Path)
		if err != nil {
			return nil, err
		}
		kept := "kept/" + strings.Trim(notInNames.ReplaceAllString(filepath.Base(now.Path), "-"), "-")
		name := kept
		for n := 2; slices.Contains(branches, name); n++ {
			name = fmt.Sprint(kept, "-", n)
		}
		if _, err = gitFor(ctx, now.Path, "branch", "--no-track", name, "HEAD"); err != nil {
			return nil, err
		}
		gone.Kept = name
	}
	if now.Changed == 0 && len(now.Inside) == 0 {
		if _, err = spareGit(ctx, now.Main, "worktree", "remove", now.Path); err == nil {
			return gone, nil
		}
		if !isDir(now.Path) { // most of it is gone, and the rest has to go the same way
			return nil, say.Errorf("Git 没有照做：%s", err)
		}
	}
	if gone.Trash, err = toTrash(now.Path); err == nil {
		// The directory is not there any more, so only what the repository knows of it goes.
		_, err = gitFor(ctx, now.Main, "worktree", "remove", "--force", now.Path)
	}
	return gone, err
}
