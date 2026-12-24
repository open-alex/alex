package hub

import (
	"context"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// calledByExecutor tells whether a request from this machine was made by the shell
// of an executor. It runs as the owner's own user and can send whatever his browser
// sends. What gives it away is whose child it is. Where that cannot be found out, or
// if it cut itself loose from its parents, it passes for the owner.
func calledByExecutor(r *http.Request) bool {
	host, port, err := net.SplitHostPort(r.RemoteAddr)
	if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() {
		return false
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	ps := exec.CommandContext(ctx, "ps", "-axo", "pid=,ppid=,args=")
	list, err := ps.Output()
	if err != nil {
		return false
	}
	all, theirs := processes(string(list)), []string{}
	for pid := range all {
		if pid != os.Getpid() && pid != ps.Process.Pid && startedByDevice(pid, os.Getpid(), all) {
			theirs = append(theirs, strconv.Itoa(pid))
		}
	}
	if len(theirs) == 0 {
		return false
	}
	lsof := "lsof"
	if _, err := exec.LookPath(lsof); err != nil {
		lsof = "/usr/sbin/lsof" // the Hub may have been started without it on its path
	}
	open, _ := exec.CommandContext(ctx, lsof, "-nP", "-a", "-p", strings.Join(theirs, ","), "-iTCP:"+port, "-Fn").Output()
	return atFarEnd(string(open), net.JoinHostPort(host, port))
}

// atFarEnd tells from what lsof says whether one of them is at the far end of a connection.
func atFarEnd(lsof, addr string) bool {
	return strings.Contains("\n"+lsof, "\nn"+addr+"->")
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
