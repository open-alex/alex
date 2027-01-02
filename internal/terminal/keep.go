package terminal

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"

	"github.com/open-alex/alex/internal/protocol"
)

const (
	history  = 2 << 20 // what a page that comes back sees of before, only in memory
	maxTyped = 4 << 20 // what waits for a program that does not read
	gather   = 4 * time.Millisecond
	grace    = 5 * time.Second // between the hangup and the kill
)

type keeper struct {
	tty *os.File
	cmd *exec.Cmd

	mu    sync.Mutex
	moved *sync.Cond

	kept       []byte // the last of what was written, up to end
	end        int64
	sent, seen int64 // how far the page was given it, and has drawn it

	front, told string // the program in front, and what the device program knows of that

	now     pty.Winsize
	conn    net.Conn
	viewer  string
	greeted bool
	typed   [][]byte
	waiting int

	cut   bool
	ended *Note
	bye   bool
	shut  bool // the terminal itself
}

// Keep runs the program of a spec in a terminal and serves the device program at its
// socket. It returns once the end of the program is on record there, or ctx ends.
func Keep(ctx context.Context, s Spec) error {
	listen, err := net.Listen("unix", s.Socket)
	if err != nil {
		return err
	}
	defer func() { _ = listen.Close() }()
	if err = os.Chmod(s.Socket, 0o600); err != nil {
		return err
	}
	cmd := exec.Command(s.Args[0], s.Args[1:]...) // #nosec G204 -- the device program chose it
	cmd.Dir, cmd.Env = s.Dir, os.Environ()
	tty, err := pty.StartWithSize(cmd, size(s.Cols, s.Rows))
	if err != nil {
		return err
	}
	k := &keeper{tty: tty, cmd: cmd}
	k.moved = sync.NewCond(&k.mu)
	defer func() {
		k.mu.Lock()
		defer k.mu.Unlock()
		k.shut = true
		_ = tty.Close()
	}()
	go k.accept(listen)
	go k.watchFront(ctx, cmd.Process.Pid)
	go k.typeIn()
	read := make(chan struct{})
	go func() { defer close(read); k.read() }()
	go func() {
		<-ctx.Done()
		k.stop()
		k.mu.Lock()
		k.bye = true // nobody is left to tell
		k.moved.Broadcast()
		k.mu.Unlock()
	}()

	err = cmd.Wait()
	select { // what it wrote last. Something it left running can hold the terminal open
	case <-read:
	case <-time.After(time.Second):
	}
	var exit *exec.ExitError
	n := Note{}
	if errors.As(err, &exit) {
		n.Code = exit.ExitCode()
		if st, ok := exit.Sys().(syscall.WaitStatus); ok && st.Signaled() {
			n.Cut = true
		}
	}
	k.mu.Lock()
	n.Cut = n.Cut || k.cut
	k.ended = &n
	k.moved.Broadcast()
	for !k.bye { // the device program may be away for as long as it likes
		k.moved.Wait()
	}
	k.mu.Unlock()
	return nil
}

func size(cols, rows int) *pty.Winsize {
	fit := func(n, usual int) uint16 {
		if n < 2 || n > 1000 {
			n = usual
		}
		return uint16(n) // #nosec G115 -- at most 1000
	}
	return &pty.Winsize{Cols: fit(cols, 80), Rows: fit(rows, 24)}
}

// read takes what the program writes. If a page is there and has not drawn the last
// of it, the program waits, as in any terminal.
func (k *keeper) read() {
	buf := make([]byte, 32<<10)
	for {
		k.mu.Lock()
		for k.viewer != "" && k.end-k.seen >= protocol.TerminalWindow {
			k.moved.Wait()
		}
		k.mu.Unlock()
		n, err := k.tty.Read(buf)
		if n > 0 {
			k.mu.Lock()
			k.kept = append(k.kept, buf[:n]...)
			if over := len(k.kept) - history; over > history/4 {
				k.kept = append([]byte(nil), k.kept[over:]...)
			}
			k.end += int64(n)
			k.moved.Broadcast()
			k.mu.Unlock()
		}
		if err != nil {
			return
		}
	}
}

func (k *keeper) typeIn() {
	for {
		k.mu.Lock()
		for len(k.typed) == 0 {
			k.moved.Wait()
		}
		next := k.typed[0]
		k.typed = k.typed[1:]
		k.waiting -= len(next)
		k.mu.Unlock()
		if _, err := k.tty.Write(next); err != nil {
			return
		}
	}
}

func (k *keeper) accept(listen net.Listener) {
	for {
		conn, err := listen.Accept()
		if err != nil {
			return
		}
		k.mu.Lock()
		if k.conn != nil {
			_ = k.conn.Close()
		}
		k.conn, k.viewer, k.told = conn, "", ""
		k.moved.Broadcast()
		k.mu.Unlock()
		go k.hear(conn)
		go k.send(conn)
	}
}

func (k *keeper) hear(conn net.Conn) {
	defer func() {
		_ = conn.Close()
		k.mu.Lock()
		if k.conn == conn {
			k.conn, k.viewer = nil, ""
		}
		k.moved.Broadcast()
		k.mu.Unlock()
	}()
	from := bufio.NewReader(conn)
	for {
		kind, body, err := Read(from)
		if err != nil {
			return
		}
		var n Note
		if kind != Input && len(body) > 0 && json.Unmarshal(body, &n) != nil {
			continue
		}
		k.mu.Lock()
		if k.conn != conn {
			k.mu.Unlock()
			return
		}
		switch kind {
		case Attach:
			k.attach(n)
		case Detach:
			if n.Viewer == "" || n.Viewer == k.viewer { // another may have come before this one went
				k.viewer = ""
			}
		case Input:
			if k.waiting+len(body) <= maxTyped {
				k.typed, k.waiting = append(k.typed, body), k.waiting+len(body)
			}
		case Resize:
			k.resize(size(n.Cols, n.Rows))
		case Ack:
			k.seen = min(k.seen+max(n.N, 0), k.sent)
		case End:
			go k.stop()
		case Bye:
			k.bye = k.ended != nil
		}
		k.moved.Broadcast()
		k.mu.Unlock()
	}
}

// attach begins with what is still known of before. The first line of that can be cut
// in the middle of a control sequence, so it is left out. A program that draws the
// whole window does so again when the size changes, hence twice.
func (k *keeper) attach(n Note) {
	from := k.end - int64(len(k.kept))
	if from > 0 {
		if i := bytes.IndexByte(k.kept, '\n'); i >= 0 {
			from += int64(i) + 1
		}
	}
	k.viewer, k.greeted = n.Viewer, false
	k.sent, k.seen = from, from
	want := size(n.Cols, n.Rows)
	if k.now == *want {
		k.resize(&pty.Winsize{Cols: want.Cols, Rows: want.Rows - 1})
		time.AfterFunc(50*time.Millisecond, func() {
			k.mu.Lock()
			defer k.mu.Unlock()
			if k.now.Cols == want.Cols && k.now.Rows == want.Rows-1 { // nobody has changed it since
				k.resize(want)
			}
		})
		return
	}
	k.resize(want)
}

func (k *keeper) resize(to *pty.Winsize) {
	if !k.shut && pty.Setsize(k.tty, to) == nil {
		k.now = *to
	}
}

func (k *keeper) send(conn net.Conn) {
	for {
		k.mu.Lock()
		more := func() bool { return k.viewer != "" && k.sent < k.end && k.sent-k.seen < protocol.TerminalWindow }
		over := func() bool { return k.ended != nil && (k.viewer == "" || k.sent == k.end) }
		for k.conn == conn && (k.viewer == "" || k.greeted) && k.front == k.told && !more() && !over() {
			k.moved.Wait()
		}
		if k.conn != conn {
			k.mu.Unlock()
			return
		}
		var err error
		switch {
		case k.viewer != "" && !k.greeted:
			k.greeted = true
			hello := Note{Viewer: k.viewer, N: k.end - k.sent}
			k.mu.Unlock()
			err = Tell(conn, Started, hello)
		case k.front != k.told:
			k.told = k.front
			now := Note{Name: k.front}
			k.mu.Unlock()
			err = Tell(conn, Front, now)
		case more():
			if k.end-k.sent < 1<<10 && k.ended == nil { // a program writes one thing in many pieces
				k.mu.Unlock()
				time.Sleep(gather)
				k.mu.Lock()
			}
			if k.conn != conn || !more() || !k.greeted {
				k.mu.Unlock()
				continue
			}
			at := int64(len(k.kept)) - (k.end - k.sent)
			part := bytes.Clone(k.kept[at:min(at+protocol.TerminalChunk, int64(len(k.kept)))])
			k.sent += int64(len(part))
			k.mu.Unlock()
			err = Write(conn, Output, part)
		default:
			ended := *k.ended
			k.mu.Unlock()
			err = Tell(conn, Ended, ended)
			if err == nil {
				return
			}
		}
		if err != nil {
			_ = conn.Close()
			return
		}
	}
}

// stop hangs up, as closing the window of a terminal does.
func (k *keeper) stop() {
	k.mu.Lock()
	if k.ended != nil || k.cut {
		k.mu.Unlock()
		return
	}
	k.cut = true
	k.mu.Unlock()
	pid := k.cmd.Process.Pid
	_ = syscall.Kill(-pid, syscall.SIGHUP)
	time.Sleep(grace)
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.ended == nil {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
}
