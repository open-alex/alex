package node

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// One connection carries everything the Hub wants of a device. Whatever takes its
// time is done aside, or the stop of one turn waits for the files of another.

// accept takes a turn on. It counts as running from here, though files may still
// have to come over and a repository to be looked at: it can be stopped, and the
// device does not look idle.
func (d *Daemon) accept(ctx context.Context, p protocol.DispatchCommandParams) (busy bool, err error) {
	d.mu.Lock()
	_, running := d.access[p.SessionID]
	again, closed := d.activeCommands[p.SessionID] == p.CommandID, d.closed
	d.mu.Unlock()
	if running && again {
		return false, nil
	}
	if running || closed {
		return true, nil
	}
	if dup, err := d.journal.TryRecordInboundCommand(ctx, p.CommandID, string(p.SessionID), protocol.MethodDispatchCommand); err != nil || dup {
		return false, err
	}
	fetching, giveUp := context.WithCancel(ctx)
	opened, begun := make(chan struct{}), make(chan struct{})
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		giveUp()
		return true, nil
	}
	d.activeCommands[p.SessionID] = p.CommandID
	d.access[p.SessionID] = sessionAccess{harness: p.Harness, opened: opened, begun: begun, giveUp: giveUp, marks: turnMarks{time.Now(), map[string]time.Time{}}}
	d.jobs.start(protocol.Activity{Kind: protocol.KindTurn, Class: protocol.WorkGoesOn, For: p.SessionID}, func() {
		defer giveUp()
		defer d.hasBegun(ctx, p.SessionID, begun)
		open := sync.OnceFunc(func() { close(opened) })
		defer open()
		d.execDispatch(ctx, fetching, p, open)
	})
	return false, nil
}

// hasBegun lets through what came for a turn while it was on its way to its
// executor. A stop that was just too late to keep it from starting ends it now.
func (d *Daemon) hasBegun(ctx context.Context, sid domain.SessionID, begun chan struct{}) {
	d.mu.Lock()
	close(begun)
	a := d.access[sid]
	ad := d.cfg.Adapters[a.harness]
	d.mu.Unlock()
	if a.begun == begun && a.stopped && ad != nil {
		_ = ad.Interrupt(ctx, sid)
	}
}

// begunTurn waits until a turn is with its executor. There is none if it ended first.
func (d *Daemon) begunTurn(ctx context.Context, sid domain.SessionID) protocol.HarnessAdapter {
	d.mu.Lock()
	a, running := d.access[sid]
	d.mu.Unlock()
	if running {
		select {
		case <-a.begun:
		case <-ctx.Done():
		}
	}
	return d.adapterForSession(sid)
}

// opens records where a turn works, before anything the Hub asks about files there.
func (d *Daemon) opens(p protocol.DispatchCommandParams, scopes []string, open func()) {
	defer open()
	d.mu.Lock()
	defer d.mu.Unlock()
	if a, ok := d.access[p.SessionID]; ok {
		a.marks.mark(protocol.TurnGit)
		a.roots, a.readOnly = slices.Clone(scopes), p.PermissionMode == domain.PermPlan
		d.access[p.SessionID] = a
	}
}

// oneAtATime is for requests the Hub repeats when no answer came: the second has to
// hear what became of the first.
func (d *Daemon) oneAtATime(of string, do func()) {
	line, _ := d.lines.LoadOrStore(of, &sync.Mutex{})
	line.(*sync.Mutex).Lock()
	defer line.(*sync.Mutex).Unlock()
	do()
}

// answer reads a request, carries it out and tells the Hub how that went.
func answer[P any](ctx context.Context, d *Daemon, c *websocket.Conn, msg protocol.WireMessage, do func(P) (any, error)) {
	reply := protocol.WireMessage{ID: msg.ID}
	var p P
	if err := json.Unmarshal(msg.Params, &p); err != nil {
		reply.Error = &protocol.WireError{Code: -32602, Message: "invalid params: " + err.Error()}
	} else if res, err := do(p); err != nil {
		reply.Error = wireError(-32002, err)
	} else {
		reply.Result, _ = json.Marshal(res)
	}
	_ = d.writeWire(ctx, c, reply)
}

func (d *Daemon) readFile(p protocol.NodeFSReadParams) (any, error) {
	if err := d.checkFileAccess(p.SessionID, p.Path, p.ScopeRoots, false); err != nil {
		return nil, err
	}
	return ReadFileScoped(p.Path, p.ScopeRoots, p.MaxBytes)
}

func (d *Daemon) writeFile(p protocol.NodeFSWriteParams) (any, error) {
	if err := d.checkFileAccess(p.SessionID, p.Path, p.ScopeRoots, true); err != nil {
		return nil, err
	}
	return WriteFileScoped(p.Path, p.Content, p.ScopeRoots)
}

func lookAtDir(ctx context.Context) func(protocol.WorkdirInfo) (any, error) {
	return func(info protocol.WorkdirInfo) (any, error) {
		if info.Dir == "" {
			return nil, errors.New("directory required")
		}
		dir, err := filepath.Abs(inHome(info.Dir))
		if err != nil {
			return nil, err
		}
		if canonical, e := filepath.EvalSymlinks(dir); e == nil {
			dir = canonical
		}
		info.Dir, info.CopyState = dir, ""
		if info.CheckCopy {
			g := gitDir{root: dir}
			if why, err := g.special(ctx); err == nil && why == "" && g.head(ctx) != "" {
				// With -z a filename cannot look like another status line.
				// A staged addition is tracked too, even if HEAD has no such path.
				if changes, err := g.list(ctx, "--no-optional-locks", "status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=normal", "--ignore-submodules=none"); err == nil {
					switch {
					case len(changes) == 0:
						info.CopyState = "clean"
					case slices.ContainsFunc(changes, func(line string) bool { return !strings.HasPrefix(line, "?? ") }):
						info.CopyState = "dirty"
					default:
						info.CopyState = "untracked"
					}
				}
			}
		}
		if info.GitRoot, _ = ProbeGitRoot(ctx, dir); info.GitRoot != "" {
			if shared, e := gitRun(ctx, dir, "rev-parse", "--path-format=absolute", "--git-common-dir"); e == nil {
				info.Repository = strings.TrimSpace(shared)
			}
		}
		if info.Open = nil; info.Beside && info.GitRoot != "" {
			info.Open = openChanges(ctx, info.GitRoot)
		}
		if info.Compare {
			state := &protocol.CheckoutState{}
			if root := info.GitRoot; root != "" {
				remote, _ := gitRun(ctx, root, "config", "--local", "--get", "remote.origin.url")
				state.Remote = remoteIdentity(remote)
				state.Branch = currentBranch(ctx, root)
				state.Head, _ = rev(ctx, root, "HEAD")
				dirty, err := isGitDirty(ctx, root)
				state.Dirty = dirty || err != nil
			}
			info.Checkout = state
		}
		there := isDir(dir)
		info.Exists = &there
		return info, nil
	}
}
