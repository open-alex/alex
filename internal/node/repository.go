package node

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// Stay inside an authorized root. No hooks, config parsing, remotes or Git
// subprocesses are needed to identify a normal working tree.
func scanRepositories(ctx context.Context, nodeDir, chosen string) (protocol.RepoScan, error) {
	out := protocol.RepoScan{Paths: []string{}}
	roots, e := projectRoots(nodeDir)
	if e != nil {
		return out, e
	}
	if chosen == "" {
		chosen = roots[0]
		if chosen == everything { // nobody means the whole disk
			home, _ := os.UserHomeDir()
			chosen, _ = filepath.EvalSymlinks(home)
		}
	}
	if !filepath.IsAbs(chosen) || filepath.Clean(chosen) != chosen || chosen == string(filepath.Separator) {
		return out, say.Errorf("请选择已授权的子目录")
	}
	resolved, e := filepath.EvalSymlinks(chosen)
	if e != nil || resolved != chosen || withinProjectRoot(roots, resolved) == "" {
		return out, say.Errorf("目录不可用或不在授权范围内")
	}
	out.Root = resolved
	base, e := os.OpenRoot(resolved)
	if e != nil {
		return out, directoryError(e)
	}
	defer func() { _ = base.Close() }()
	type item struct {
		path  string
		level int
	}
	queue := []item{{".", 0}}
	examined := 0
	for len(queue) > 0 {
		if err := ctx.Err(); err != nil {
			return out, directoryError(err)
		}
		current := queue[0]
		queue = queue[1:]
		if examined >= 5000 || len(out.Paths)+len(out.Worktrees) >= 250 {
			out.Limited = true
			break
		}
		examined++
		if current.path != "." {
			st, e := base.Lstat(current.path)
			if e != nil || !st.IsDir() {
				out.Skipped++
				continue
			}
		}
		dot := filepath.Join(current.path, ".git")
		if st, e := base.Lstat(dot); e == nil {
			if !st.IsDir() {
				if st.Mode().IsRegular() {
					out.Worktrees = append(out.Worktrees, filepath.Join(resolved, current.path))
				}
				continue
			}
			head, he := base.Lstat(filepath.Join(dot, "HEAD"))
			objects, oe := base.Lstat(filepath.Join(dot, "objects"))
			refs, re := base.Lstat(filepath.Join(dot, "refs"))
			if he == nil && head.Mode().IsRegular() && oe == nil && objects.IsDir() && re == nil && refs.IsDir() {
				out.Paths = append(out.Paths, filepath.Join(resolved, current.path))
			} else {
				out.Skipped++
			}
			continue
		} else if !errors.Is(e, os.ErrNotExist) {
			out.Skipped++
			continue
		}
		dir, e := base.Open(current.path)
		if e != nil {
			out.Skipped++
			continue
		}
		for {
			entries, err := dir.ReadDir(128)
			for _, entry := range entries {
				name := entry.Name()
				if !entry.IsDir() || strings.HasPrefix(name, ".") || !utf8.ValidString(name) || strings.ContainsAny(name, "\r\n") || strings.TrimSpace(name) != name {
					continue
				}
				switch name {
				case "node_modules", "vendor", "dist", "target", "build", "Library", "__pycache__":
					continue
				}
				if current.level >= 5 || examined+len(queue) >= 5000 {
					out.Limited = true
					continue
				}
				queue = append(queue, item{filepath.Join(current.path, name), current.level + 1})
			}
			if err != nil || ctx.Err() != nil {
				if !errors.Is(err, io.EOF) {
					out.Skipped++
				}
				break
			}
		}
		_ = dir.Close()
	}
	sort.Strings(out.Paths)
	if err := ctx.Err(); err != nil {
		return out, directoryError(err)
	}
	return out, nil
}
func (d *Daemon) serveRepoScan(ctx context.Context, c *websocket.Conn, msg protocol.WireMessage) {
	defer func() { <-d.dirSlots }()
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	var q protocol.RepoScanRequest
	reply := protocol.WireMessage{ID: msg.ID}
	if json.Unmarshal(msg.Params, &q) != nil {
		reply.Error = wireError(-32602, say.Errorf("扫描请求无效"))
	} else if result, err := scanRepositories(ctx, d.cfg.NodeDir, q.Root); err != nil {
		reply.Error = wireError(-32003, err)
	} else {
		reply.Result, _ = json.Marshal(result)
	}
	_ = d.writeWire(ctx, c, reply)
}
