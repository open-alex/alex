package node

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// mostRepositories is more than anybody has. It keeps the answer within one message.
const mostRepositories = 5000

// folderPatience is how long one directory may take to open. macOS asks the owner
// before it opens some of them and does not answer until he has.
var folderPatience = 5 * time.Second

// What opens a directory. A test puts one here that does not answer.
var openFolder, openRoot = os.Open, os.OpenRoot

// inTime does not wait for a reading that gives no answer: with os.ErrDeadlineExceeded it
// goes on by itself, and ends once the owner has answered his system.
func inTime[T any](ctx context.Context, patience time.Duration, read func() (T, error)) (T, error) {
	type answer struct {
		got T
		err error
	}
	var none T
	if err := ctx.Err(); err != nil {
		return none, err // nobody waits for it any more
	}
	got := make(chan answer, 1)
	go func() {
		v, err := read()
		got <- answer{v, err}
	}()
	late := time.NewTimer(patience)
	defer late.Stop()
	select {
	case a := <-got:
		return a.got, a.err
	case <-late.C:
		return none, os.ErrDeadlineExceeded
	case <-ctx.Done():
		return none, ctx.Err()
	}
}

// What programs put there is not looked through: nothing of his own is in it, and
// most of the directories of a disk are.
var (
	neverHis  = []string{"node_modules", "__pycache__"}
	builtHere = []string{"vendor", "dist", "target", "build", "venv", "Pods", "DerivedData"} // within a repository
	homeOfMac = []string{"Library", "Pictures", "Music", "Movies", "Applications", "Public"} // macOS keeps these, and asks before most of them
)

// hunt goes through all directories below one, also through those in a repository:
// one can lie in another. It follows no link.
type hunt struct {
	base *os.Root
	top  string // where base is
	home string

	mu   sync.Mutex
	more *sync.Cond
	todo []spot
	busy int

	clones, worktrees, unread, silent []string
	full                              bool
}

type spot struct {
	rel  string
	repo bool // it is in a repository
}

func repositoriesBelow(ctx context.Context, base *os.Root, top string) *hunt {
	h := &hunt{base: base, top: top, home: ownHome(), todo: []spot{{rel: "."}}}
	h.more = sync.NewCond(&h.mu)
	defer context.AfterFunc(ctx, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.more.Broadcast()
	})()
	var all sync.WaitGroup
	for range 8 {
		all.Go(func() {
			for {
				at, ok := h.next(ctx)
				if !ok {
					return
				}
				h.look(ctx, at)
			}
		})
	}
	all.Wait()
	for _, list := range [][]string{h.clones, h.worktrees, h.unread} {
		sort.Strings(list)
	}
	return h
}

func (h *hunt) next(ctx context.Context) (at spot, ok bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for len(h.todo) == 0 && h.busy > 0 && ctx.Err() == nil {
		h.more.Wait()
	}
	if len(h.todo) == 0 || ctx.Err() != nil || h.full {
		return at, false
	}
	at = h.todo[len(h.todo)-1]
	h.todo = h.todo[:len(h.todo)-1]
	h.busy++
	return at, true
}

func (h *hunt) look(ctx context.Context, at spot) {
	entries, err := h.list(ctx, at.rel)
	path := filepath.Join(h.top, at.rel)
	var below []spot
	var clone, worktree bool
	for _, e := range entries {
		if e.Name() != ".git" {
			continue
		}
		dot := filepath.Join(at.rel, ".git")
		switch {
		case e.IsDir():
			clone = h.is(filepath.Join(dot, "HEAD"), false) && h.is(filepath.Join(dot, "objects"), true) && h.is(filepath.Join(dot, "refs"), true)
		case e.Type().IsRegular(): // or it is a submodule, which goes with its repository
			worktree = strings.Contains(readRepoFile(h.base, dot, 4096), "/worktrees/")
		}
	}
	at.repo = at.repo || clone || worktree
	for _, e := range entries {
		if name := e.Name(); e.IsDir() && !h.passes(path, name, at.repo) {
			below = append(below, spot{filepath.Join(at.rel, name), at.repo})
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.busy--
	switch {
	case clone:
		h.clones = append(h.clones, path)
	case worktree:
		h.worktrees = append(h.worktrees, path)
	}
	if err != nil && ctx.Err() == nil && !errors.Is(err, os.ErrNotExist) {
		h.unread = append(h.unread, path)
		if errors.Is(err, os.ErrDeadlineExceeded) {
			h.silent = append(h.silent, path)
		}
	}
	h.full = h.full || len(h.clones)+len(h.worktrees) >= mostRepositories
	h.todo = append(h.todo, below...)
	h.more.Broadcast()
}

// passes tells of a directory that is not looked into.
func (h *hunt) passes(in, name string, repo bool) bool {
	return strings.HasPrefix(name, ".") || !utf8.ValidString(name) || strings.ContainsAny(name, "\r\n") || strings.TrimSpace(name) != name ||
		slices.Contains(neverHis, name) || repo && slices.Contains(builtHere, name) ||
		runtime.GOOS == "darwin" && (in == h.home && slices.Contains(homeOfMac, name) || strings.HasSuffix(name, ".app") || strings.HasSuffix(name, ".photoslibrary"))
}

func (h *hunt) is(rel string, dir bool) bool {
	st, err := h.base.Lstat(rel)
	return err == nil && st.IsDir() == dir && (dir || st.Mode().IsRegular())
}

// list does not wait for a directory that does not open. Once the owner has
// answered his system, the next scan has it.
func (h *hunt) list(ctx context.Context, rel string) ([]os.DirEntry, error) {
	open := openFolder
	return inTime(ctx, folderPatience, func() ([]os.DirEntry, error) {
		// By its whole path: a Root goes there step by step, which takes most of the time
		// of a scan. What was listed as a directory is not a link.
		dir, err := open(filepath.Join(h.top, rel)) // #nosec G304 -- below an opened root
		if err != nil {
			return nil, err
		}
		defer func() { _ = dir.Close() }()
		return dir.ReadDir(-1)
	})
}

// Stay inside an authorized root. No hooks, config parsing, remotes or Git
// subprocesses are needed to identify a normal working tree. What was found until
// the time ran out comes with the error.
func scanRepositories(ctx context.Context, nodeDir, chosen string) (protocol.RepoScan, error) {
	out := protocol.RepoScan{Paths: []string{}}
	roots, e := projectRoots(nodeDir)
	if e != nil {
		return out, e
	}
	if chosen == "" {
		chosen = roots[0]
		if chosen == everything { // nobody means the whole disk
			chosen = ownHome()
		}
	}
	if !filepath.IsAbs(chosen) || filepath.Clean(chosen) != chosen || chosen == everything {
		return out, say.Errorf("请选择已授权的子目录")
	}
	resolved, e := inTime(ctx, folderPatience, func() (string, error) { return filepath.EvalSymlinks(chosen) })
	if errors.Is(e, os.ErrDeadlineExceeded) {
		out.Unread, out.Silent = []string{chosen}, []string{chosen}
		return out, directoryError(e)
	}
	if ctx.Err() != nil {
		out.Limited = true
		return out, directoryError(ctx.Err())
	}
	if e != nil || resolved != chosen || withinProjectRoot(roots, resolved) == "" {
		return out, say.Errorf("目录不可用或不在授权范围内")
	}
	out.Root = resolved
	open := openRoot
	base, e := inTime(ctx, folderPatience, func() (*os.Root, error) { return open(resolved) })
	if e != nil {
		out.Unread = []string{resolved}
		if errors.Is(e, os.ErrDeadlineExceeded) {
			out.Silent = out.Unread
		}
		return out, directoryError(e)
	}
	defer func() { _ = base.Close() }()
	found := repositoriesBelow(ctx, base, resolved)
	out.Paths = append(out.Paths, found.clones...)
	out.Worktrees, out.Silent = found.worktrees, found.silent
	out.Skipped, out.Unread = len(found.unread), found.unread[:min(len(found.unread), 20)]
	out.Limited = found.full || ctx.Err() != nil
	if err := ctx.Err(); err != nil {
		return out, directoryError(err)
	}
	return out, nil
}

func ownHome() string {
	home, _ := os.UserHomeDir()
	return realPath(home)
}
func (d *Daemon) serveRepoScan(ctx context.Context, c *websocket.Conn, msg protocol.WireMessage) {
	defer func() { <-d.dirSlots }()
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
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
