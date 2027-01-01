package node

import (
	"context"
	"encoding/json"
	"errors"

	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// everything as a root opens all directories of the device.
const everything = string(filepath.Separator)

var (
	errNotOpened = say.Errorf("超出该设备允许的目录范围")
	errNoRoots   = say.Errorf("此设备尚未配置可浏览目录，请检查 project-roots.json")
)

// Policy lives with the paired node. All that the Hub can ask for is openEverything.
// A node that has not opted in exposes no directory names.
func projectRoots(nodeDir string) ([]string, error) {
	b, err := os.ReadFile(filepath.Join(nodeDir, "project-roots.json"))
	var paths []string
	if err != nil || json.Unmarshal(b, &paths) != nil || len(paths) == 0 {
		return nil, errNoRoots
	}
	roots := make([]string, 0, len(paths))
	for _, p := range paths {
		root, e := filepath.EvalSymlinks(p)
		if e != nil || !filepath.IsAbs(root) {
			return nil, say.Errorf("设备的可浏览目录配置无效")
		}
		roots = append(roots, root)
	}
	return roots, nil
}

// mayOpen tells whether the owner can open all directories from his page. A device
// that is held to some directories does not let go of them because the Hub says so.
// One that takes turns in full access anywhere has nothing left to hold back.
func (d *Daemon) mayOpen() bool { return d.grant == nil || d.grant.FullAccess }

// openEverything adds the whole device to the directories the owner may choose
// from, or takes it back. Those he listed himself stay as they are.
func (d *Daemon) openEverything(open bool) error {
	if !d.mayOpen() {
		return say.Errorf("这台设备限定了目录，不能从网页放开。请到设备上修改 project-roots.json")
	}
	d.rootsMu.Lock()
	defer d.rootsMu.Unlock()
	file := filepath.Join(d.cfg.NodeDir, "project-roots.json")
	roots := []string{}
	b, err := os.ReadFile(file)
	if err == nil {
		err = json.Unmarshal(b, &roots)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return say.Errorf("设备的可浏览目录配置无效")
	}
	if slices.Contains(roots, everything) == open {
		return nil
	}
	if open {
		roots = append(roots, everything)
	} else {
		roots = slices.DeleteFunc(roots, func(p string) bool { return p == everything })
	}
	b, _ = json.MarshalIndent(roots, "", "  ")
	tmp, err := os.CreateTemp(d.cfg.NodeDir, ".project-roots-*") // 0600
	if err == nil {
		defer func() { _ = os.Remove(tmp.Name()) }()
		_, err = tmp.Write(append(b, '\n'))
		if err = errors.Join(err, tmp.Close()); err == nil {
			err = os.Rename(tmp.Name(), file)
		}
	}
	if err != nil {
		return say.Errorf("没能保存这台设备的可浏览目录，请检查磁盘和权限")
	}
	return nil
}

func withinProjectRoot(roots []string, path string) string {
	for _, root := range roots {
		rel, err := filepath.Rel(root, path)
		if err == nil && filepath.IsLocal(rel) {
			return root
		}
	}
	return ""
}

func directoryError(err error) error {
	switch {
	case errors.Is(err, os.ErrNotExist):
		return say.Errorf("目录不存在，请检查所选设备和路径")
	case errors.Is(err, os.ErrPermission):
		return say.Errorf("设备没有权限读取该目录")
	case errors.Is(err, os.ErrDeadlineExceeded):
		return say.Errorf("这台设备的系统一直没有放行这个目录。macOS 会在它的屏幕上弹窗询问，允许后再试")
	case errors.Is(err, context.DeadlineExceeded):
		return say.Errorf("目录太大，没来得及读完，请选小一点的目录")
	default:
		return say.Errorf("无法读取该目录，请检查路径或磁盘状态")
	}
}

func openProjectDir(base *os.Root, rel string) (*os.File, error) {
	info, err := base.Stat(rel)
	if err != nil {
		return nil, directoryError(err)
	}
	if !info.IsDir() {
		return nil, say.Errorf("所选路径不是目录")
	}
	dir, err := base.Open(rel)
	if err != nil {
		return nil, directoryError(err)
	}
	return dir, nil
}

// Read only one level. Keep directory names out of the node journal.
func browseProjectDir(ctx context.Context, nodeDir string, q protocol.ProjectDirRequest) (protocol.ProjectDirResult, error) {
	var out protocol.ProjectDirResult
	roots, err := projectRoots(nodeDir)
	if err != nil {
		return out, err
	}
	home, _ := os.UserHomeDir()
	home, _ = filepath.EvalSymlinks(home)
	if home != "" && withinProjectRoot(roots, home) != "" {
		out.Home = home
	}
	out.Roots = roots
	path := q.Path
	if path == "" && !q.InspectOnly {
		path = out.Home
		if path == "" {
			path = roots[0]
		}
	}
	if path == "~" || strings.HasPrefix(path, "~/") {
		if home == "" {
			return out, say.Errorf("无法定位设备的个人目录")
		}
		path = filepath.Join(home, strings.TrimPrefix(path, "~"))
	}
	if !filepath.IsAbs(path) || strings.ContainsAny(path, "\x00\r\n") {
		return out, say.Errorf("请输入绝对路径或以 ~/ 开头的路径")
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		return out, directoryError(err)
	}
	root := withinProjectRoot(roots, path)
	if root == "" {
		return out, errNotOpened
	}
	// Resolve relative to a rooted handle so a renamed symlink cannot
	// redirect the listing outside the allowed tree between check and open.
	base, err := openRoot(root)
	if err != nil {
		return out, directoryError(err)
	}
	defer func() { _ = base.Close() }()
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return out, directoryError(err)
	}
	dir, err := openProjectDir(base, rel)
	if err != nil {
		return out, err
	}
	defer func() { _ = dir.Close() }()
	out.Path = path
	if path != root {
		out.Parent = filepath.Dir(path)
	}
	out.Entries = []protocol.ProjectDirEntry{}
	if q.InspectOnly {
		if _, e := dir.ReadDir(1); e != nil && !errors.Is(e, io.EOF) {
			return out, directoryError(e)
		}
	} else {
		filter := strings.ToLower(q.Filter)
		for {
			if err := ctx.Err(); err != nil {
				return out, directoryError(err)
			}
			entries, e := dir.ReadDir(256)
			if e != nil && !errors.Is(e, io.EOF) {
				return out, directoryError(e)
			}
			for _, entry := range entries {
				name := entry.Name()
				if (!q.Hidden && strings.HasPrefix(name, ".")) || !strings.Contains(strings.ToLower(name), filter) || strings.ContainsAny(name, "\r\n") {
					continue
				}
				child := filepath.Join(path, name)
				if entry.Type()&os.ModeSymlink != 0 {
					real, e := filepath.EvalSymlinks(child)
					if e != nil || withinProjectRoot(roots, real) == "" {
						continue
					}
					fi, e := os.Stat(real)
					if e != nil || !fi.IsDir() {
						continue
					}
				} else if !entry.IsDir() {
					continue
				}
				out.Entries = append(out.Entries, protocol.ProjectDirEntry{Name: name, Path: child})
			}
			if errors.Is(e, io.EOF) {
				break
			}
		}
		sort.Slice(out.Entries, func(i, j int) bool { return out.Entries[i].Name < out.Entries[j].Name })
		out.Total = len(out.Entries)
		start := min(max(0, q.Offset), out.Total)
		out.Entries = out.Entries[start:min(start+100, out.Total)]
	}
	out.VCS = "none"
	for current := path; ; current = filepath.Dir(current) {
		if fi, e := os.Lstat(filepath.Join(current, ".git")); e == nil && fi.Mode()&os.ModeSymlink == 0 {
			if gitRoot, ok := ProbeGitRoot(ctx, path); ok && withinProjectRoot(roots, gitRoot) != "" {
				out.VCS = "git"
				out.GitRoot = gitRoot
				if q.InspectOnly && gitRoot == path {
					if info, ok := repoInfo(base, root, path); ok {
						out.Identity = &info
					}
				}
			}
			break
		}
		if f, e := os.Lstat(filepath.Join(current, ".svn")); e == nil && f.IsDir() {
			out.VCS = "svn"
			break
		}
		if current == root || filepath.Dir(current) == current {
			break
		}
	}
	return out, nil
}

func (d *Daemon) projectDir(ctx context.Context, q protocol.ProjectDirRequest) (protocol.ProjectDirResult, error) {
	if q.Everything != nil {
		if err := d.openEverything(*q.Everything); err != nil {
			return protocol.ProjectDirResult{}, err
		}
	}
	made := false
	switch {
	case q.Undo:
		return protocol.ProjectDirResult{Path: q.Path}, d.unmakeProjectDir(q.Path)
	case q.Make:
		var err error
		if q.Path, made, err = d.makeProjectDir(ctx, q); err != nil {
			return protocol.ProjectDirResult{}, err
		}
		q.InspectOnly = true
	}
	// Less than serveProjectDir gives, so that it is said why there is nothing to see.
	res, err := inTime(ctx, min(folderPatience, 4*time.Second), func() (protocol.ProjectDirResult, error) {
		return browseProjectDir(ctx, d.cfg.NodeDir, q)
	})
	if errors.Is(err, os.ErrDeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		err = directoryError(err)
	}
	res.Made = made
	return res, err
}

func (d *Daemon) serveProjectDir(ctx context.Context, c *websocket.Conn, msg protocol.WireMessage) {
	defer func() { <-d.dirSlots }()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var q protocol.ProjectDirRequest
	reply := protocol.WireMessage{ID: msg.ID}
	if json.Unmarshal(msg.Params, &q) != nil {
		reply.Error = wireError(-32602, say.Errorf("目录请求格式错误"))
	} else if res, err := d.projectDir(ctx, q); err != nil {
		code := -32003
		if (errors.Is(err, errNotOpened) || errors.Is(err, errNoRoots)) && d.mayOpen() {
			code = protocol.CodeNotOpened
		}
		if errors.Is(err, errOccupied) {
			code = protocol.CodeOccupied
		}
		reply.Error = wireError(code, err)
	} else {
		res.MayOpen = d.mayOpen()
		res.Limited = d.grant != nil && withinProjectRoot([]string{realPath(d.grant.Work)}, res.Path) == "" && !d.inOpenRoots(res.Path)
		res.NewIn = d.newProjectsIn(res.Roots)
		if g := d.grant; g != nil && q.InspectOnly && res.Path == g.Checkout {
			res.Check, res.Branch = g.Verification, g.TargetBranch
		}
		reply.Result, _ = json.Marshal(res)
	}
	_ = d.writeWire(ctx, c, reply)
}
