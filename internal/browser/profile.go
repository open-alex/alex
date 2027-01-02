// Package browser has the one browser of this device. Every conversation has its own
// pages in it and shares the sign-ins with the others. The owner sees on his page what
// an agent does there, and can take it over, to sign in for example. It is not the
// browser he uses himself: what he signed in to there stays out of reach.
package browser

import (
	"cmp"
	"context"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	// The two belong together: the second fetches the browser the first looks for.
	server     = "@playwright/mcp@0.0.88"
	playwright = "playwright@1.67.0-alpha-2026-12-17"

	stays = 30 * 24 * time.Hour
)

// Without these the browser would lock its cookies with a key of the system, and ask
// somebody at the screen for it.
var profileFlags = []string{"--no-first-run", "--no-default-browser-check", "--password-store=basic", "--use-mock-keychain"}

// Program is the browser of this device, or "" if it has none that will do.
func Program() string {
	home, _ := os.UserHomeDir()
	if runtime.GOOS == "darwin" {
		for _, dir := range []string{"/Applications", filepath.Join(home, "Applications")} {
			if path := filepath.Join(dir, "Google Chrome.app/Contents/MacOS/Google Chrome"); isFile(path) {
				return path
			}
		}
	}
	for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser"} {
		if path, err := exec.LookPath(name); err == nil {
			return path
		}
	}
	cache := cmp.Or(os.Getenv("PLAYWRIGHT_BROWSERS_PATH"), filepath.Join(home, ".cache/ms-playwright"))
	if runtime.GOOS == "darwin" {
		cache = cmp.Or(os.Getenv("PLAYWRIGHT_BROWSERS_PATH"), filepath.Join(home, "Library/Caches/ms-playwright"))
	}
	var found []string
	for _, inside := range []string{"chrome-*/chrome", "chrome-*/*.app/Contents/MacOS/*"} {
		some, _ := filepath.Glob(filepath.Join(cache, "chromium-*", inside))
		found = append(found, some...)
	}
	build := func(path string) int {
		rel, _ := filepath.Rel(cache, path)
		n, _ := strconv.Atoi(strings.TrimPrefix(strings.Split(rel, string(filepath.Separator))[0], "chromium-"))
		return n
	}
	slices.SortFunc(found, func(a, b string) int { return build(b) - build(a) })
	if len(found) == 0 {
		return ""
	}
	return found[0]
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// Ready tells whether a turn on this device can have a browser.
func Ready() bool {
	_, err := exec.LookPath("npx")
	return err == nil && Program() != ""
}

// Install fetches a browser for a device that has none.
func Install(ctx context.Context) error {
	if Program() != "" {
		return nil
	}
	cmd := exec.CommandContext(ctx, "npx", "-y", playwright, "install", "chromium")
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	return cmd.Run()
}

func ownerProfile(dir string) string { return filepath.Join(dir, "browser", "owner") }

func sessionDir(dir, session string) string {
	return filepath.Join(dir, "browser", "sessions", filepath.Base(session))
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// holder is the process that has a profile open, or 0. Chrome leaves a link that
// names it, host-pid.
func holder(profile string) int {
	to, err := os.Readlink(filepath.Join(profile, "SingletonLock"))
	if err != nil {
		return 0
	}
	pid, _ := strconv.Atoi(to[strings.LastIndex(to, "-")+1:])
	if pid <= 0 || syscall.Kill(pid, 0) != nil {
		return 0
	}
	return pid
}

// leaveProfile ends whoever still has the browser's data open: one that was left behind,
// or the window in which the owner used to sign in.
func leaveProfile(profile string) error {
	pid := holder(profile)
	if pid == 0 {
		return nil
	}
	_ = syscall.Kill(pid, syscall.SIGTERM)
	for end := time.Now().Add(15 * time.Second); holder(profile) > 0; time.Sleep(100 * time.Millisecond) {
		if time.Now().After(end) {
			return errors.New("another browser has its data open")
		}
	}
	return nil
}

// webAddress tells whether he may go there from the page: not to files of the device.
func webAddress(to string) bool {
	u, err := url.Parse(to)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" || to == "about:blank"
}

// DropOld removes what sessions saved a month ago, and the copies of the browser's data
// that each had for itself before there was one for all.
func DropOld(dir string) {
	found, _ := filepath.Glob(filepath.Join(dir, "browser", "sessions", "*"))
	for _, path := range found {
		old := filepath.Join(path, "profile")
		if holder(old) != 0 {
			continue
		}
		_ = os.RemoveAll(old)
		if info, err := os.Lstat(path); err == nil && time.Since(info.ModTime()) > stays {
			_ = os.RemoveAll(path)
		}
	}
}
