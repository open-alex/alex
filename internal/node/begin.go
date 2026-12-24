package node

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"sync"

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
	begun := make(chan struct{})
	ready, next := d.inOrder()
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		giveUp()
		next()
		return true, nil
	}
	d.activeCommands[p.SessionID] = p.CommandID
	d.access[p.SessionID] = sessionAccess{harness: p.Harness, begun: begun, giveUp: giveUp}
	d.jobs.Go(func() {
		defer giveUp()
		defer next()
		defer d.hasBegun(ctx, p.SessionID, begun)
		<-ready
		d.execDispatch(ctx, fetching, p, next)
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
func (d *Daemon) opens(p protocol.DispatchCommandParams, scopes []string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if a, ok := d.access[p.SessionID]; ok {
		a.roots, a.readOnly = slices.Clone(scopes), p.PermissionMode == domain.PermPlan
		d.access[p.SessionID] = a
	}
}

// inOrder keeps what changes or measures files in the order the Hub asked for it.
// Only the read loop calls it. What comes next waits for done.
func (d *Daemon) inOrder() (ready <-chan struct{}, done func()) {
	over := make(chan struct{})
	ready, d.files = d.files, over
	if ready == nil {
		first := make(chan struct{})
		close(first)
		ready = first
	}
	return ready, sync.OnceFunc(func() { close(over) })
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

// aside is answer off the read loop, in its turn among all that is about files.
func aside[P any](ctx context.Context, d *Daemon, c *websocket.Conn, msg protocol.WireMessage, do func(P) (any, error)) {
	ready, done := d.inOrder()
	go func() {
		defer done()
		<-ready
		answer(ctx, d, c, msg, do)
	}()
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

func snapshotFiles(ctx context.Context) func(protocol.NodeGitSnapshotParams) (any, error) {
	return func(p protocol.NodeGitSnapshotParams) (any, error) {
		ref, commit, err := SnapshotTurnRef(ctx, p.Dir, string(p.SessionID), p.TurnNo)
		return protocol.NodeGitSnapshotResult{Ref: ref, Commit: commit}, err
	}
}

func undoFiles(ctx context.Context) func(protocol.NodeGitUndoParams) (any, error) {
	return func(p protocol.NodeGitUndoParams) (any, error) {
		res, err := UndoTurn(ctx, p.Dir, string(p.SessionID), p.Ref, p.Force)
		if err != nil {
			return nil, err
		}
		return protocol.NodeGitUndoResult{RestoredRef: res.RestoredRef, TurnIndex: res.TurnIndex, Summary: res.Summary}, nil
	}
}

func turnRefs(ctx context.Context) func(protocol.NodeGitListRefsParams) (any, error) {
	return func(p protocol.NodeGitListRefsParams) (any, error) {
		refs, err := ListTurnRefs(ctx, p.Dir, string(p.SessionID))
		return protocol.NodeGitListRefsResult{Refs: refs}, err
	}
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
		info.Dir = dir
		info.GitRoot, _ = ProbeGitRoot(ctx, dir)
		there := isDir(dir)
		info.Exists = &there
		return info, nil
	}
}
