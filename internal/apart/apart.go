// Package apart starts what is to go on without the device program.
//
// On Linux that program often is a systemd unit. An upgrade or a restart from the page puts
// another program in its place without systemd taking part, and nothing else in the unit
// ends. But when systemd itself ends or restarts the unit, as after a crash, it takes
// everything along that was ever started there, unless that has a scope of its own.
package apart

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"time"
)

// patience is how long one way to start it may take.
const patience = 5 * time.Second

// Start runs a program that starts another and leaves, in a scope of its own if there is a
// way to one. unscoped is why there is none: what was started ends with the unit then. Nobody
// is ever asked for a password.
func Start(ctx context.Context, env []string, args ...string) (unscoped, err error) {
	env = WithRuntimeDir(env)
	here := surroundings()
	for _, manager := range here.managers() {
		scoped := append([]string{"systemd-run", manager, "--scope", "--collect", "--quiet", "--no-ask-password", "--"}, args...)
		err := run(ctx, env, scoped)
		if err == nil {
			return nil, nil
		}
		unscoped = errors.Join(unscoped, fmt.Errorf("systemd-run %s: %w", manager, err))
	}
	return cmp.Or(unscoped, errNoManager), run(ctx, env, args)
}

var errNoManager = errors.New("no service manager here outlives the unit")

func run(ctx context.Context, env, args []string) error {
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	cmd := exec.CommandContext(ctx, args[0], args[1:]...) // #nosec G204 -- systemd-run or this program itself
	cmd.Env = env
	if out, err := cmd.CombinedOutput(); err != nil {
		return errors.New(cmp.Or(strings.TrimSpace(string(out)), err.Error()))
	}
	return nil
}

// WithRuntimeDir adds where the service manager of this user is reached, if env does not say.
// It is missing in a unit of the system, and after su.
func WithRuntimeDir(env []string) []string {
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "XDG_RUNTIME_DIR="); ok && v != "" {
			return env
		}
	}
	dir := cmp.Or(os.Getenv("XDG_RUNTIME_DIR"), fmt.Sprintf("/run/user/%d", os.Getuid()))
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return env
	}
	return append(env[:len(env):len(env)], "XDG_RUNTIME_DIR="+dir)
}

// place is what decides which service manager can keep something.
type place struct {
	group   string // the control groups of this process, as the kernel lists them
	lingers bool   // the manager of this user stays when the user is not signed in
	root    bool
}

func surroundings() place {
	group, _ := os.ReadFile("/proc/self/cgroup")
	p := place{group: string(group), root: os.Geteuid() == 0}
	if u, err := user.Current(); err == nil {
		_, err = os.Stat(filepath.Join("/var/lib/systemd/linger", u.Username))
		p.lingers = err == nil
	}
	return p
}

// managers are the ones to try, in order. That of a user ends when the user signs out, unless
// it lingers. Below a unit of the system that would be sooner than without a scope. Only root
// may have one from the system without being asked for a password.
func (p place) managers() (list []string) {
	if p.group == "" || p.lingers || strings.Contains(p.group, "/user.slice/") {
		list = append(list, "--user")
	}
	if p.root {
		list = append(list, "--system")
	}
	return list
}
