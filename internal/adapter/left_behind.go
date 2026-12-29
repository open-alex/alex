package adapter

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
)

// Every executor is given Alex's tools for one session. That is in its own arguments, or
// in those of the helper that it starts for them.
var forSession = regexp.MustCompile(`mcp-shim\W.*?--session\W+(\w+)`)

type programLine struct {
	parent int
	args   string
}

// EndLeftBehind ends the executors that outlived a device program which was killed. They
// would work on unseen, and write to conversations that go on. ours tells whether a
// session is one of this device's. Those of a device program that still runs are left
// alone, whatever session they are for.
func EndLeftBehind(ctx context.Context, ours func(session string) bool) (ended []string, err error) {
	all, err := commandLines(ctx)
	if err != nil {
		return nil, err
	}
	for session, root := range leftBehind(all, os.Getpid(), ours) {
		if new(family).end(ctx, root, stopSteps, func() bool { return true }) {
			ended = append(ended, session)
		}
	}
	slices.Sort(ended)
	return ended, nil
}

// leftBehind finds the program at the top of each such session.
func leftBehind(all map[int]programLine, self int, ours func(string) bool) map[string]int {
	found := map[string]int{}
	for pid, p := range all {
		m := forSession.FindStringSubmatch(p.args)
		if m == nil || !ours(m[1]) {
			continue
		}
		top, watched := pid, false
		if strings.Contains(p.args, " mcp-shim --") && p.parent > 1 { // the helper, whose parent is the executor
			top = p.parent
		}
		for up, seen := top, map[int]bool{}; up > 1 && !seen[up]; up = all[up].parent {
			seen[up] = true
			args := all[up].args + " "
			if up == self || strings.Contains(args, " node up ") || strings.Contains(args, " hub serve ") {
				watched = true
				break
			}
			if up != top && forSession.MatchString(args) {
				top = up // a launcher in front of it
			}
		}
		if _, known := all[top]; known && !watched {
			found[m[1]] = top
		}
	}
	return found
}

func commandLines(ctx context.Context) (map[int]programLine, error) {
	all := map[int]programLine{}
	if runtime.GOOS == "linux" {
		files, _ := filepath.Glob("/proc/[0-9]*/stat")
		for _, file := range files {
			raw, _ := os.ReadFile(file)
			pid, rest, _ := bytes.Cut(raw, []byte(" ("))
			args, _ := os.ReadFile(filepath.Join(filepath.Dir(file), "cmdline"))
			var n, parent int
			var state string
			if _, err := fmt.Sscan(string(pid), &n); err != nil {
				continue
			}
			if _, err := fmt.Sscan(string(rest[bytes.LastIndexByte(rest, ')')+1:]), &state, &parent); err == nil {
				all[n] = programLine{parent, string(bytes.ReplaceAll(bytes.TrimRight(args, "\x00"), []byte{0}, []byte(" ")))}
			}
		}
		if len(all) == 0 {
			return nil, errors.New("no processes under /proc")
		}
		return all, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-axww", "-o", "pid=,ppid=,args=").Output()
	if err != nil {
		return nil, err
	}
	for line := range strings.Lines(string(out)) {
		var pid, parent int
		if n, _ := fmt.Sscan(line, &pid, &parent); n == 2 {
			f := strings.SplitN(strings.Join(strings.Fields(line), " "), " ", 3)
			if len(f) == 3 {
				all[pid] = programLine{parent, f[2]}
			}
		}
	}
	return all, nil
}
