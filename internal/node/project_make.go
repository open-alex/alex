package node

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

var errOccupied = say.Errorf("这里已经有同名的目录，里面有内容")

// newProjectsIn is where the directory of a new project goes unless the owner says
// otherwise: a place that his conversations may write to, among those opened to him.
func (d *Daemon) newProjectsIn(roots []string) string {
	var in string
	if d.grant != nil {
		in = filepath.Join(realPath(d.grant.Work), "projects")
	} else if home, err := os.UserHomeDir(); err == nil {
		in = filepath.Join(realPath(home), "Alex")
	}
	if in != "" && withinProjectRoot(roots, in) != "" {
		return in
	}
	if len(roots) > 0 {
		return roots[0]
	}
	return ""
}

// makeProjectDir makes a directory, with those above it, and tells whether it had to.
// An empty one that is there will do.
func (d *Daemon) makeProjectDir(ctx context.Context, q protocol.ProjectDirRequest) (path string, made bool, err error) {
	roots, err := projectRoots(d.cfg.NodeDir)
	if err != nil {
		return "", false, err
	}
	path = q.Path
	if strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", false, say.Errorf("无法定位设备的个人目录")
		}
		path = filepath.Join(home, path[2:])
	}
	if !filepath.IsAbs(path) || strings.ContainsAny(path, "\x00\r\n") {
		return "", false, say.Errorf("请输入绝对路径或以 ~/ 开头的路径")
	}
	// What is there already may be a link to somewhere else, and that is where it has
	// to be allowed.
	there, rest := filepath.Clean(path), ""
	for {
		real, err := filepath.EvalSymlinks(there)
		if err == nil {
			path = filepath.Join(real, rest)
			break
		}
		if _, gone := os.Lstat(there); !errors.Is(gone, os.ErrNotExist) || filepath.Dir(there) == there {
			return "", false, directoryError(err)
		}
		there, rest = filepath.Dir(there), filepath.Join(filepath.Base(there), rest)
	}
	root := withinProjectRoot(roots, path)
	if root == "" {
		return "", false, errNotOpened
	}
	base, err := os.OpenRoot(root)
	if err != nil {
		return "", false, directoryError(err)
	}
	defer func() { _ = base.Close() }()
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return "", false, directoryError(err)
	}
	if rel != "." {
		if err = base.MkdirAll(filepath.Dir(rel), 0o755); err == nil {
			err = base.Mkdir(rel, 0o755)
		}
		made = err == nil
	}
	switch {
	case errors.Is(err, os.ErrPermission):
		return "", false, say.Errorf("设备没有权限在这里建目录，换个位置")
	case err != nil && !errors.Is(err, os.ErrExist):
		return "", false, say.Errorf("没能建目录，请检查路径和磁盘")
	}
	if !made && !q.Reuse {
		if empty, err := isEmpty(base, rel); err != nil {
			return "", false, err
		} else if !empty {
			return "", false, errOccupied
		}
	}
	if made {
		d.made.Store(path, q.Git)
	}
	if q.Git && (made || !q.Reuse) {
		if err := exec.CommandContext(ctx, "git", SafeGitArgs("init", "-q", path)...).Run(); err != nil {
			if made {
				_ = d.unmakeProjectDir(path)
			}
			return "", false, say.Errorf("没能在这里初始化 Git，请确认设备上装了 Git")
		}
	}
	return path, made, nil
}

func isEmpty(base *os.Root, rel string) (bool, error) {
	info, err := base.Stat(rel)
	if err != nil {
		return false, directoryError(err)
	}
	if !info.IsDir() {
		return false, say.Errorf("所选路径不是目录")
	}
	dir, err := base.Open(rel)
	if err != nil {
		return false, directoryError(err)
	}
	defer func() { _ = dir.Close() }()
	if _, err = dir.ReadDir(1); errors.Is(err, io.EOF) {
		return true, nil
	} else if err != nil {
		return false, directoryError(err)
	}
	return false, nil
}

// unmakeProjectDir removes a directory that this device has just made for a project, and
// no other. Once anything is in it, it stays.
func (d *Daemon) unmakeProjectDir(path string) error {
	git, ok := d.made.LoadAndDelete(path)
	if !ok || !isOwnDir(path) {
		return nil
	}
	if git == true {
		list, err := os.ReadDir(path)
		if err != nil || len(list) > 1 || len(list) == 1 && list[0].Name() != ".git" {
			return err
		}
		if err = os.RemoveAll(filepath.Join(path, ".git")); err != nil {
			return err
		}
	}
	if err := os.Remove(path); err != nil {
		return say.Errorf("刚建的目录没能撤掉：%s", path)
	}
	return nil
}
