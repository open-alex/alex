// Package browser gives a turn a browser of its own. It is not the one the owner
// uses: what he signed in to there stays out of reach. Where a site wants him signed
// in, he does that once in a window opened for it, and every conversation on this
// device begins with a copy of that.
package browser

import (
	"cmp"
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/open-alex/alex/internal/say"
)

const (
	// The two belong together: the second fetches the browser the first looks for.
	server     = "@playwright/mcp@0.0.88"
	playwright = "playwright@1.67.0-alpha-2026-12-17"

	saved = "alex-saved" // in a profile: when the owner's sign-ins in it were saved
	stays = 30 * 24 * time.Hour
)

// Without these Playwright could not read the cookies: Chrome would lock them with a
// key of the system.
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

func savedAt(profile string) string {
	raw, _ := os.ReadFile(filepath.Join(profile, saved))
	return string(raw)
}

// Login opens a window in which the owner signs in. Nothing drives it.
func Login(dir, url string) error {
	program, profile := Program(), ownerProfile(dir)
	if program == "" {
		return say.Errorf("这台设备没有装浏览器")
	}
	if runtime.GOOS == "linux" && os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return say.Errorf("这台设备没有屏幕，打不开登录窗口")
	}
	if err := os.MkdirAll(profile, 0o700); err != nil {
		return err
	}
	cmd := exec.Command(program, append(slices.Clone(profileFlags), "--user-data-dir="+profile, "--new-window", "--", url)...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // it stays when the turn that opened it is over
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// Save closes that window, for Chrome writes all it knows only then, and lets every
// conversation have what is in it.
func Save(dir string) error {
	profile := ownerProfile(dir)
	if pid := holder(profile); pid > 0 {
		_ = syscall.Kill(pid, syscall.SIGTERM)
		for end := time.Now().Add(15 * time.Second); holder(profile) > 0; time.Sleep(100 * time.Millisecond) {
			if time.Now().After(end) {
				return say.Errorf("登录窗口没有关上，请手动退出它再试")
			}
		}
	}
	if !isDir(filepath.Join(profile, "Default")) {
		return say.Errorf("还没有打开过登录窗口")
	}
	return os.WriteFile(filepath.Join(profile, saved), []byte(time.Now().UTC().Format(time.RFC3339Nano)), 0o600)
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

// begin gives a session its profile, with the owner's sign-ins as he last saved them.
func begin(dir, session string) (string, error) {
	profile, owner := filepath.Join(sessionDir(dir, session), "profile"), ownerProfile(dir)
	if at := savedAt(owner); at != "" && at != savedAt(profile) && holder(owner) == 0 {
		if err := os.RemoveAll(profile); err != nil {
			return "", err
		}
		if err := copyProfile(owner, profile); err != nil {
			return "", err
		}
	}
	if err := os.MkdirAll(profile, 0o700); err != nil {
		return "", err
	}
	now := time.Now()
	return profile, os.Chtimes(sessionDir(dir, session), now, now)
}

// What is only there to be fetched faster is most of a profile.
var cached = []string{"Cache", "Code Cache", "GPUCache", "CacheStorage", "ScriptCache", "GrShaderCache", "ShaderCache", "DawnGraphiteCache", "DawnWebGPUCache", "component_crx_cache", "Crashpad"}

func copyProfile(from, to string) error {
	return filepath.WalkDir(from, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(from, path)
		switch {
		case entry.IsDir() && slices.Contains(cached, entry.Name()):
			return filepath.SkipDir
		case entry.IsDir():
			return os.MkdirAll(filepath.Join(to, rel), 0o700)
		case !entry.Type().IsRegular(): // the locks of whoever had it open
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(to, rel), data, 0o600)
	})
}

// DropOld removes the browsers of sessions that have not had one for a month.
func DropOld(dir string) {
	found, _ := filepath.Glob(filepath.Join(dir, "browser", "sessions", "*"))
	for _, path := range found {
		if info, err := os.Lstat(path); err == nil && time.Since(info.ModTime()) > stays && holder(filepath.Join(path, "profile")) == 0 {
			_ = os.RemoveAll(path)
		}
	}
}
