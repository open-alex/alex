package terminal

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// watchFront keeps note of which program is in front, by which the owner tells one terminal
// from another. Only its name: what it was given can hold a secret.
func (k *keeper) watchFront(ctx context.Context, shell int) {
	at := shell
	for ; ; time.Sleep(time.Second) {
		k.mu.Lock()
		over, group := k.ended != nil || k.shut, 0
		if !over {
			group = inFront(k.tty)
		}
		k.mu.Unlock()
		if over {
			return
		}
		if group == 0 || group == at {
			continue
		}
		at = group
		name := ""
		if group != shell {
			name = nameOf(ctx, group)
		}
		k.mu.Lock()
		k.front = name
		k.moved.Broadcast()
		k.mu.Unlock()
	}
}

// inFront is the group of processes that has the terminal now. File.Fd would make reading
// from it block for good.
func inFront(tty *os.File) (group int) {
	raw, err := tty.SyscallConn()
	if err != nil {
		return 0
	}
	_ = raw.Control(func(fd uintptr) { group, _ = unix.IoctlGetInt(int(fd), unix.TIOCGPGRP) }) // #nosec G115 -- a file descriptor
	return group
}

func nameOf(ctx context.Context, pid int) string {
	id := strconv.Itoa(pid)
	raw, err := os.ReadFile(filepath.Join("/proc", id, "comm"))
	if err != nil {
		ctx, done := context.WithTimeout(ctx, 2*time.Second)
		defer done()
		raw, _ = exec.CommandContext(ctx, "ps", "-o", "ucomm=", "-p", id).Output() // #nosec G204 -- a number
	}
	words := strings.Fields(string(raw)) // some put what they do behind their name
	if len(words) == 0 {
		return ""
	}
	return filepath.Base(words[0])
}
