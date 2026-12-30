package node

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
)

// machine is what the look at a device's abilities goes by. It only asks whether files are
// there and who has them: no program is started and nothing is opened.
type machine struct {
	os, arch string
	home     string
	uid      int
	env      func(string) string
	owner    func(path string) int // of a file, or -1 if there is none
	command  func(name string) bool
}

func thisMachine() machine {
	home, _ := os.UserHomeDir()
	return machine{os: runtime.GOOS, arch: runtime.GOARCH, home: home, uid: os.Getuid(), env: os.Getenv,
		owner: func(path string) int {
			info, err := os.Stat(path)
			if err != nil {
				return -1
			}
			if st, ok := info.Sys().(*syscall.Stat_t); ok {
				return int(st.Uid)
			}
			return -1
		},
		command: func(name string) bool { _, err := exec.LookPath(name); return err == nil },
	}
}

func (m machine) has(path string) bool { return m.owner(path) >= 0 }

// labels has a screen as gui or headless, a browser other than Safari as yes, and a GPU
// by who makes it, as programs are written for one of them.
func (m machine) labels() map[string]string {
	out := map[string]string{"display": "headless"}
	if m.screen() {
		out["display"] = "gui"
	}
	if m.browser() {
		out["browser"] = "yes"
	}
	switch {
	case m.os == "darwin" && m.arch == "arm64":
		out["gpu"] = "apple"
	case m.os == "linux" && (m.has("/proc/driver/nvidia/version") || m.has("/dev/nvidiactl")):
		out["gpu"] = "nvidia"
	case m.os == "linux" && m.has("/dev/kfd"):
		out["gpu"] = "amd"
	}
	return out
}

// screen tells whether windows can be opened for the user that this program runs as.
func (m machine) screen() bool {
	if m.os == "darwin" { // the console belongs to who is logged in at the screen, or else to root
		return m.uid != 0 && m.owner("/dev/console") == m.uid
	}
	if strings.HasPrefix(m.env("DISPLAY"), ":") || m.env("WAYLAND_DISPLAY") != "" { // with a host in front it is the screen of another computer
		return true
	}
	// A service is started without these variables. The sockets are there all the same.
	if dir := m.env("XDG_RUNTIME_DIR"); dir != "" && (m.has(filepath.Join(dir, "wayland-0")) || m.has(filepath.Join(dir, "wayland-1"))) {
		return true
	}
	return m.uid != 0 && (m.owner("/tmp/.X11-unix/X0") == m.uid || m.owner("/tmp/.X11-unix/X1") == m.uid)
}

func (m machine) browser() bool {
	if m.os == "darwin" { // every Mac has Safari, so that says nothing
		return slices.ContainsFunc([]string{"Google Chrome", "Chromium", "Microsoft Edge", "Brave Browser", "Firefox"}, func(app string) bool {
			return m.has("/Applications/"+app+".app") || m.home != "" && m.has(filepath.Join(m.home, "Applications", app+".app"))
		})
	}
	return slices.ContainsFunc([]string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "microsoft-edge", "microsoft-edge-stable", "brave-browser", "firefox"}, m.command)
}

// detected looks anew each time the device connects. What the owner started it with
// (--labels) needs no look.
func (d *Daemon) detected() map[string]string {
	out := thisMachine().labels()
	for k := range d.cfg.Labels {
		delete(out, k)
	}
	return out
}
