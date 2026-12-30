package adapter

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

type stopStep struct {
	signal syscall.Signal
	wait   time.Duration
}

// A CLI saves its session on SIGINT, which is what lets the conversation go on
// after a stop. Whatever ignores that has to go anyway, all within ten seconds.
var stopSteps = []stopStep{
	{syscall.SIGINT, 5 * time.Second},
	{syscall.SIGTERM, 3 * time.Second},
	{syscall.SIGKILL, time.Second},
}

const (
	// launchd kills an exiting device program after five seconds.
	leavingWait = time.Second
	// How long an ended CLI's pipes may be held open by something that detached.
	pipeWait = 2 * time.Second
	// How long Codex may take to hear what a refusal means before it gets it.
	refusalTime = 3 * time.Second
)

// processes ties every CLI an adapter starts to the life of that adapter.
type processes struct {
	*eventStream
	mu      sync.Mutex
	running sync.WaitGroup
}

func newProcesses() *processes { return &processes{eventStream: newEventStream()} }

// process is one running CLI and everything it starts.
type process struct {
	pid     atomic.Int64
	over    chan struct{} // closed once it and all it started are gone
	stop    context.CancelFunc
	stopped func() bool // told to end, but maybe still running
	leaving func() bool
	done    func()
	tree    family
}

// begin admits one more CLI. Canceling the returned context stops it.
func (p *processes) begin(device context.Context) (context.Context, *process, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.life.Err() != nil {
		return nil, nil, say.Errorf("设备程序正在退出，请稍后再发")
	}
	p.running.Add(1)
	ctx, stop := context.WithCancel(device)
	detach := context.AfterFunc(p.life, stop) //nolint:contextcheck // the adapter can close before its device does
	over := make(chan struct{})
	return ctx, &process{
		over:    over,
		stop:    stop,
		stopped: func() bool { return ctx.Err() != nil },
		leaving: func() bool { return device.Err() != nil || p.life.Err() != nil },
		done:    func() { close(over); detach(); stop(); p.running.Done() },
	}, nil
}

// Close returns once the processes are gone, or when ctx runs out.
func (p *processes) Close(ctx context.Context) error {
	p.mu.Lock()
	p.stop()
	p.mu.Unlock()
	gone := make(chan struct{})
	go func() { p.running.Wait(); close(gone) }()
	select {
	case <-gone:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// command prepares a CLI that takes its whole process tree along when stopped.
// Wait returns only after that, so a turn reported as over has really ended.
func (r *process) command(ctx context.Context, steps []stopStep, name string, args ...string) (*exec.Cmd, io.ReadCloser, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	stdout, err := cmd.StdoutPipe()
	cmd.WaitDelay = pipeWait
	cmd.Cancel = func() error {
		found := r.tree.end(context.WithoutCancel(ctx), cmd.Process.Pid, steps, r.leaving)
		time.AfterFunc(pipeWait, func() { _ = stdout.Close() })
		if !found {
			return os.ErrProcessDone
		}
		return nil
	}
	return cmd, stdout, err
}

// StopWithTree is for programs with no session to save: canceling ctx ends cmd
// and everything it started, in little more than two seconds at most.
func StopWithTree(ctx context.Context, cmd *exec.Cmd) {
	cmd.WaitDelay = pipeWait
	cmd.Cancel = func() error {
		new(family).end(context.WithoutCancel(ctx), cmd.Process.Pid, stopSteps[1:], func() bool { return true })
		return nil
	}
}

func (r *process) launch(cmd *exec.Cmd) error {
	if err := cmd.Start(); err != nil {
		return err
	}
	r.pid.Store(int64(cmd.Process.Pid))
	return nil
}

// SessionPID stays local. The heartbeat carries only aggregate resource counters.
func (t *turns) SessionPID(sid domain.SessionID) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	if r := t.active[sid]; r != nil {
		return int(r.pid.Load())
	}
	return 0
}

// turns runs the CLIs that start one process per turn.
type turns struct {
	*processes
	active map[domain.SessionID]*process
}

func newTurns() *turns {
	return &turns{processes: newProcesses(), active: make(map[domain.SessionID]*process)}
}

func (t *turns) start(ctx context.Context, sid domain.SessionID, run func(context.Context, *process)) error {
	ctx, r, err := t.begin(ctx)
	if err != nil {
		return err
	}
	t.mu.Lock()
	t.active[sid] = r
	t.mu.Unlock()
	go func() {
		defer r.done()
		run(ctx, r)
		t.mu.Lock()
		// The next turn may have begun already, and this handle is then its own.
		if t.active[sid] == r {
			delete(t.active, sid)
		}
		t.mu.Unlock()
	}()
	return nil
}

func (t *turns) Interrupt(_ context.Context, sid domain.SessionID) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if r := t.active[sid]; r != nil {
		r.stop()
	}
	return nil
}

// end stops root and everything it started, and reports whether there was
// anything to stop. It looks again after every signal: tools start new processes
// while they leave, and a child whose parent is gone no longer hangs under root.
func (f *family) end(ctx context.Context, root int, steps []stopStep, leaving func() bool) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.look(ctx, root)
	found := len(f.pids) > 0
	for _, step := range steps {
		f.signal(step.signal)
		for began := time.Now(); len(f.pids) > 0; {
			time.Sleep(100 * time.Millisecond)
			f.look(ctx, root)
			if step.signal == syscall.SIGKILL {
				f.signal(step.signal)
			}
			wait := step.wait
			if leaving() {
				wait = min(wait, leavingWait)
			}
			if time.Since(began) >= wait {
				break
			}
		}
	}
	return found
}

// family is a CLI's process tree as last seen, parents first.
type family struct {
	mu   sync.Mutex
	pids []int
	// Tools run in process groups of their own, which is how a process started
	// at the last moment is recognized after its parent is gone.
	groups map[int]bool
	// Services that had detached before the stop, and all they start since.
	apart []int
}

func (f *family) signal(s syscall.Signal) {
	for _, pid := range f.pids {
		_ = syscall.Kill(pid, s)
	}
}

// note is for a CLI that ends its tools by itself when it is asked to. What
// those had started has no parent left afterwards, so it has to be known before.
func (f *family) note(ctx context.Context, root int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.look(ctx, root)
}

func (f *family) look(ctx context.Context, root int) {
	first := f.groups == nil
	if first {
		f.pids = []int{root}
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := listProcesses(ctx)
	if err != nil {
		f.pids = slices.DeleteFunc(f.pids, func(pid int) bool { return syscall.Kill(pid, 0) != nil })
		return
	}
	group, children := map[int]int{}, map[int][]int{}
	for line := range strings.Lines(string(out)) {
		var pid, parent, pgid int
		var state string
		if n, _ := fmt.Sscan(line, &pid, &parent, &pgid, &state); n == 4 && state[0] != 'Z' {
			group[pid] = pgid
			children[parent] = append(children[parent], pid)
		}
	}
	// The living among pids, and everything below them.
	tree := func(pids []int) (all []int) {
		seen := map[int]bool{}
		for i := 0; i < len(pids); i++ {
			if _, alive := group[pids[i]]; alive && !seen[pids[i]] {
				seen[pids[i]] = true
				all = append(all, pids[i])
				pids = append(pids, children[pids[i]]...)
			}
		}
		return all
	}
	strays := func(known []int) (pids []int) {
		for pid, pgid := range group {
			if f.groups[pgid] && !slices.Contains(known, pid) {
				pids = append(pids, pid)
			}
		}
		return pids
	}
	f.apart = tree(f.apart)
	f.pids = tree(append(f.pids, strays(f.apart)...))
	if first {
		f.groups = map[int]bool{}
	}
	for _, pid := range f.pids {
		// The CLI itself usually shares the device program's own group.
		if group[pid] != syscall.Getpgrp() {
			f.groups[group[pid]] = true
		}
	}
	if first {
		f.apart = strays(f.pids)
	}
}

// listProcesses has a line with number, parent, group and state for each process.
// Small Linux systems come without ps or with one that knows no such columns, and
// a stop that finds no tools would leave them running. So Linux itself is asked.
func listProcesses(ctx context.Context) ([]byte, error) {
	if runtime.GOOS != "linux" {
		return exec.CommandContext(ctx, "ps", "-axo", "pid=,ppid=,pgid=,stat=").Output()
	}
	files, _ := filepath.Glob("/proc/[0-9]*/stat")
	var out []byte
	for _, file := range files {
		raw, _ := os.ReadFile(file)
		// The name stands in brackets, and may contain brackets and spaces itself.
		pid, rest, _ := bytes.Cut(raw, []byte(" ("))
		if f := bytes.Fields(rest[bytes.LastIndexByte(rest, ')')+1:]); len(f) > 2 {
			out = fmt.Appendf(out, "%s %s %s %s\n", pid, f[1], f[2], f[0])
		}
	}
	if len(out) == 0 {
		return nil, errors.New("no processes under /proc")
	}
	return out, nil
}
