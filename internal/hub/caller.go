package hub

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

// calledByExecutor tells whether a request from this machine was made by the shell
// of an executor. It runs as the owner's own user and can send whatever his browser
// sends. What gives it away is whose child it is. Where that cannot be found out, or
// if it cut itself loose from its parents, it passes for the owner.
func calledByExecutor(r *http.Request) bool {
	yes, _ := madeByExecutor(r)
	return yes
}

// madeByExecutor says as well whether that could be found out. Where it could not, the
// request is still taken for the owner's, and proves nothing, see speaker.
func madeByExecutor(r *http.Request) (yes, known bool) {
	host, port, err := net.SplitHostPort(r.RemoteAddr)
	if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() {
		return false, true
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	// On a busy Linux the lookup fails now and then, and what the owner had just pressed
	// was refused. Another look finds it.
	for range 3 {
		if yes, err = executorAt(ctx, host, port); err == nil {
			return yes, true
		}
	}
	var ended *exec.ExitError
	if errors.As(err, &ended) {
		err = fmt.Errorf("%w: %s", err, bytes.TrimSpace(ended.Stderr))
	}
	deviceLog.Printf("cannot tell who made %s %q: %v", r.Method, r.URL.Path, err)
	return yes, false
}

// executorAt tells whether an executor holds that end of a connection to this Hub.
func executorAt(ctx context.Context, host, port string) (bool, error) {
	ps := exec.CommandContext(ctx, "ps", "-axo", "pid=,ppid=,args=")
	list, err := ps.Output()
	if err != nil {
		return false, err
	}
	all, theirs := processes(string(list)), []string{}
	for pid := range all {
		if pid != os.Getpid() && pid != ps.Process.Pid && startedByDevice(pid, os.Getpid(), all) {
			theirs = append(theirs, strconv.Itoa(pid))
		}
	}
	if len(theirs) == 0 {
		return false, nil
	}
	addr := net.JoinHostPort(host, port)
	if runtime.GOOS == "linux" { // where most computers come without lsof
		v4, err := os.ReadFile("/proc/net/tcp")
		v6, _ := os.ReadFile("/proc/net/tcp6")
		ends := socketsFrom(string(v4)+string(v6), addr)
		return slices.ContainsFunc(theirs, func(pid string) bool { return holdsOne(pid, ends) }), err
	}
	lsof := "lsof"
	if _, err := exec.LookPath(lsof); err != nil {
		lsof = "/usr/sbin/lsof" // the Hub may have been started without it on its path
	}
	open, err := exec.CommandContext(ctx, lsof, "-w", "-nP", "-a", "-p", strings.Join(theirs, ","), "-iTCP:"+port, "-Fn").Output()
	var ended *exec.ExitError // with 1 it also says that it found nothing
	if errors.As(err, &ended) && ended.ExitCode() == 1 && len(ended.Stderr) == 0 {
		err = nil
	}
	return atFarEnd(string(open), addr), err
}

// atFarEnd tells from what lsof says whether one of them is at the far end of a connection.
func atFarEnd(lsof, addr string) bool {
	return strings.Contains("\n"+lsof, "\nn"+addr+"->")
}

// socketsFrom finds in what Linux says of its connections the sockets that have this
// address as their own. It writes an address in hex, each four bytes from last to first.
func socketsFrom(tcp, addr string) (sockets []string) {
	at, err := netip.ParseAddrPort(addr)
	if err != nil {
		return nil
	}
	own, ip := "", at.Addr().Unmap().AsSlice()
	for i := range ip {
		own += fmt.Sprintf("%02X", ip[i/4*4+3-i%4])
	}
	own += fmt.Sprintf(":%04X", at.Port())
	for line := range strings.Lines(tcp) {
		// An IPv4 address in a socket for IPv6 has the same ending.
		if f := strings.Fields(line); len(f) > 9 && strings.HasSuffix(f[1], own) {
			sockets = append(sockets, "socket:["+f[9]+"]")
		}
	}
	return sockets
}

func holdsOne(pid string, sockets []string) bool {
	files, _ := filepath.Glob("/proc/" + pid + "/fd/*")
	return slices.ContainsFunc(files, func(file string) bool {
		to, err := os.Readlink(file)
		return err == nil && slices.Contains(sockets, to)
	})
}

type process struct {
	parent int
	args   []string
}

func processes(ps string) map[int]process {
	all := map[int]process{}
	for line := range strings.Lines(ps) {
		if f := strings.Fields(line); len(f) > 2 {
			pid, _ := strconv.Atoi(f[0])
			parent, _ := strconv.Atoi(f[1])
			all[pid] = process{parent, f[2:]}
		}
	}
	return all
}

// startedByDevice goes up from a process until it comes to what started this Hub as
// well. If it passes a device on the way, of this Alex or another one, that device
// began the work which the call is a part of. A Hub that was itself started by an
// executor, for a test, still hears its own page.
func startedByDevice(pid, hub int, all map[int]process) bool {
	above := map[int]bool{0: true, 1: true}
	for p := all[hub].parent; !above[p]; p = all[p].parent {
		above[p] = true
	}
	for seen := map[int]bool{}; !above[pid] && !seen[pid]; pid = all[pid].parent {
		if pid == hub || isDevice(all[pid].args) {
			return true
		}
		seen[pid] = true
	}
	return false
}

// isDevice reads what ps prints. There a program whose path has a space in it looks
// like several words.
func isDevice(args []string) bool {
	for i := 1; i+1 < len(args) && !strings.HasPrefix(args[i], "-"); i++ {
		if args[i] == "hub" && args[i+1] == "serve" || args[i] == "node" && args[i+1] == "up" {
			return i == 1 || strings.HasPrefix(args[0], "/") && !isFile(args[0])
		}
	}
	return false
}

func isFile(path string) bool {
	f, err := os.Stat(path)
	return err == nil && f.Mode().IsRegular()
}
