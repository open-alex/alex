package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// Tests put stand-ins here, so that they never reach the services of this computer.
var (
	serviceOS   = runtime.GOOS
	serviceTool = exec.LookPath
)

// serviceSpec is what is to be kept running. Nothing secret goes in: the program reads its
// credentials from its folder.
type serviceSpec struct {
	unit    string // the name of the service
	name    string // of the device
	nodeDir string
	exe     string
	args    []string // of exe
	env     [][2]string
}

// keeper starts a device program in the background and again whenever it ends.
type keeper interface {
	kind() string
	// file is where the service is written down, and text what is to be in it.
	file() string
	text() string
	// pid is the process it keeps, or 0.
	pid(ctx context.Context) int
	start(ctx context.Context) error // or start again, with what is in the file now
	stop(ctx context.Context) error  // and not begin again at the next start of the computer
	logs() string                    // a command that shows them
	reboot(ctx context.Context) string
}

func keeperOf(kind string, s serviceSpec) keeper {
	switch kind {
	case protocol.ServiceSystemd:
		return systemdUnit{s}
	case protocol.ServiceLaunchd:
		return launchAgent{s}
	case protocol.ServiceGuard:
		return guardProcess{s}
	}
	return nil
}

// pickKeeper takes the service manager of this computer. why says what is in the way of it.
func pickKeeper(ctx context.Context) (kind, why string) {
	switch serviceOS {
	case "darwin":
		if _, err := tool(ctx, "launchctl", "print", launchDomain()); err == nil {
			return protocol.ServiceLaunchd, ""
		}
		return protocol.ServiceGuard, say.T("没有人登录这台 Mac 的桌面，LaunchAgent 现在起不来。登录桌面后再运行同一条命令，就会换成 LaunchAgent")
	case "linux":
		if _, err := tool(ctx, "systemctl", "--user", "show-environment"); err == nil {
			return protocol.ServiceSystemd, ""
		}
	}
	return protocol.ServiceGuard, say.T("这里没有可用的系统服务管理器（常见于容器和部分 WSL）")
}

// tool runs a program of the service manager. Its words are part of the error.
func tool(ctx context.Context, name string, args ...string) (string, error) {
	path, err := serviceTool(name)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = os.Environ()
	if dir := fmt.Sprintf("/run/user/%d", os.Getuid()); os.Getenv("XDG_RUNTIME_DIR") == "" { // e.g. after su
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			cmd.Env = append(cmd.Env, "XDG_RUNTIME_DIR="+dir)
		}
	}
	var out, words bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &words
	if err := cmd.Run(); err != nil {
		return out.String(), fmt.Errorf("%s %s: %w %s", name, strings.Join(args, " "), err, strings.TrimSpace(words.String()))
	}
	return out.String(), nil
}

var plainUnit = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

// unitName is made from the folder of a device. Two of them never share one.
func unitName(nodeDir string) string {
	folder := filepath.Base(nodeDir)
	plain := strings.Trim(plainUnit.ReplaceAllString(folder, "-"), "-")
	home, _ := os.UserHomeDir()
	if plain != folder || filepath.Dir(filepath.Dir(nodeDir)) != filepath.Join(home, ".alex") {
		plain = strings.Trim(plain+"-"+domain.ComputeHash(nodeDir)[:8], "-")
	}
	return plain
}

func oneLine(parts ...string) error {
	for _, p := range parts {
		if strings.ContainsAny(p, "\r\n\x00") {
			return say.Errorf("名称、路径或环境变量里有换行，写不进服务文件：%q", p)
		}
	}
	return nil
}

// ---- systemd, as a unit of this user ----

type systemdUnit struct{ serviceSpec }

func (systemdUnit) kind() string    { return protocol.ServiceSystemd }
func (u systemdUnit) named() string { return "alex-node-" + u.unit + ".service" }
func (u systemdUnit) file() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(cmp.Or(os.Getenv("XDG_CONFIG_HOME"), filepath.Join(home, ".config")), "systemd", "user", u.named())
}

func systemdQuote(s string, command bool) string {
	s = strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`).Replace(s)
	if command {
		s = strings.ReplaceAll(s, "$", "$$")
	}
	return `"` + s + `"`
}

func (u systemdUnit) text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Written by \"alex node install\", and written anew by it.\n[Unit]\nDescription=Alex node %s\nStartLimitIntervalSec=0\n\n[Service]\nExecStart=%s",
		strings.ReplaceAll(u.name, "%", "%%"), systemdQuote(u.exe, true))
	for _, a := range u.args {
		b.WriteString(" " + systemdQuote(a, true))
	}
	b.WriteString("\n")
	for _, kv := range u.env {
		b.WriteString("Environment=" + systemdQuote(kv[0]+"="+kv[1], false) + "\n")
	}
	// The program ends its executors itself, in the way each of them saves its session.
	b.WriteString("Restart=always\nRestartSec=3\nKillMode=mixed\nTimeoutStopSec=30\nOOMPolicy=continue\n\n[Install]\nWantedBy=default.target\n")
	return b.String()
}

func (u systemdUnit) pid(ctx context.Context) int {
	out, _ := tool(ctx, "systemctl", "--user", "show", "-p", "MainPID", "--value", u.named())
	pid, _ := strconv.Atoi(strings.TrimSpace(out))
	return pid
}

func (u systemdUnit) start(ctx context.Context) error {
	for _, args := range [][]string{{"daemon-reload"}, {"enable", u.named()}, {"restart", u.named()}} {
		if _, err := tool(ctx, "systemctl", append([]string{"--user"}, args...)...); err != nil {
			return err
		}
	}
	return nil
}

func (u systemdUnit) stop(ctx context.Context) error {
	_, err := tool(ctx, "systemctl", "--user", "disable", "--now", u.named())
	return err
}

func (u systemdUnit) logs() string { return "journalctl --user -u " + u.named() }

// reboot has the unit outlive the last logout, if this user may decide that. It never asks
// for a password.
func (u systemdUnit) reboot(ctx context.Context) string {
	who := strconv.Itoa(os.Getuid())
	if me, err := user.Current(); err == nil {
		who = me.Username
	}
	lingers := func() bool {
		out, err := tool(ctx, "loginctl", "show-user", who, "-p", "Linger", "--value")
		return err == nil && strings.TrimSpace(out) == "yes"
	}
	if !lingers() {
		_, _ = tool(ctx, "loginctl", "--no-ask-password", "enable-linger", who)
	}
	if lingers() {
		return say.T("退出登录后照常运行，重启机器后自动起来。")
	}
	return say.T("注意：你退出登录后它会停，重启机器后要等你登录才起来。要一直运行，请运行一次：sudo loginctl enable-linger %s", who)
}

// ---- launchd, as an agent of this user ----

type launchAgent struct{ serviceSpec }

func launchDomain() string { return fmt.Sprintf("gui/%d", os.Getuid()) }

func (launchAgent) kind() string    { return protocol.ServiceLaunchd }
func (a launchAgent) label() string { return "io.github.open-alex.node." + a.unit }
func (a launchAgent) file() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "LaunchAgents", a.label()+".plist")
}

func (a launchAgent) text() string {
	str := func(s string) string {
		var b strings.Builder
		_ = xml.EscapeText(&b, []byte(s))
		return "<string>" + b.String() + "</string>"
	}
	key := func(s string) string {
		return strings.NewReplacer("<string>", "<key>", "</string>", "</key>").Replace(str(s))
	}
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<!-- Written by "alex node install", and written anew by it. -->
<plist version="1.0">
<dict>
`)
	b.WriteString("  <key>Label</key>" + str(a.label()) + "\n  <key>ProgramArguments</key>\n  <array>\n    " + str(a.exe) + "\n")
	for _, arg := range a.args {
		b.WriteString("    " + str(arg) + "\n")
	}
	b.WriteString("  </array>\n  <key>EnvironmentVariables</key>\n  <dict>\n")
	for _, kv := range a.env {
		b.WriteString("    " + key(kv[0]) + str(kv[1]) + "\n")
	}
	log := str(logFile(a.nodeDir))
	home, _ := os.UserHomeDir()
	b.WriteString("  </dict>\n  <key>RunAtLoad</key><true/>\n  <key>KeepAlive</key><true/>\n  <key>ExitTimeOut</key><integer>30</integer>\n  <key>WorkingDirectory</key>" + str(home) + "\n" +
		"  <key>StandardOutPath</key>" + log + "\n  <key>StandardErrorPath</key>" + log + "\n</dict>\n</plist>\n")
	return b.String()
}

func (a launchAgent) loaded(ctx context.Context) (bool, error) {
	_, err := tool(ctx, "launchctl", "print", launchDomain()+"/"+a.label())
	var gone *exec.ExitError
	if err == nil || !errors.As(err, &gone) || gone.ExitCode() != 113 && !strings.Contains(err.Error(), "Could not find service") {
		return err == nil, err
	}
	return false, nil
}

var launchPid = regexp.MustCompile(`(?m)^\s*pid = (\d+)`)

func (a launchAgent) pid(ctx context.Context) int {
	out, _ := tool(ctx, "launchctl", "print", launchDomain()+"/"+a.label())
	if m := launchPid.FindStringSubmatch(out); m != nil {
		pid, _ := strconv.Atoi(m[1])
		return pid
	}
	return 0
}

func (a launchAgent) start(ctx context.Context) error {
	if err := a.stop(ctx); err != nil {
		return err
	}
	shortenLog(a.nodeDir)
	_, _ = tool(ctx, "launchctl", "enable", launchDomain()+"/"+a.label()) // he may have disabled it once
	return awaitServiceChange(ctx, true, a.loaded, func(ctx context.Context) error {
		_, err := tool(ctx, "launchctl", "bootstrap", launchDomain(), a.file())
		return err
	})
}

func (a launchAgent) stop(ctx context.Context) error {
	return awaitServiceChange(ctx, false, a.loaded, func(ctx context.Context) error {
		_, err := tool(ctx, "launchctl", "bootout", launchDomain()+"/"+a.label())
		return err
	})
}

func (a launchAgent) logs() string { return "tail -f " + shellWord(logFile(a.nodeDir)) }

func (launchAgent) reboot(context.Context) string {
	return say.T("关掉终端照常运行。重启这台 Mac 后，等你登录桌面就自动起来。")
}

// ---- neither of them: a process of our own ----

type guardProcess struct{ serviceSpec }

const guardLock = "guard.lock"

func (guardProcess) kind() string   { return protocol.ServiceGuard }
func (g guardProcess) file() string { return "" }
func (g guardProcess) text() string { return "" }

func (g guardProcess) pid(context.Context) int {
	path := filepath.Join(g.nodeDir, guardLock)
	if !held(path) {
		return 0
	}
	pid, _ := strconv.Atoi(readLine(g.nodeDir, guardLock))
	return pid
}

func (g guardProcess) start(ctx context.Context) error {
	if err := g.stop(ctx); err != nil {
		return err
	}
	shortenLog(g.nodeDir)
	log, err := os.OpenFile(logFile(g.nodeDir), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = log.Close() }()
	cmd := exec.Command(g.exe, append([]string{"node", "guard", "--dir", g.nodeDir, "--"}, g.args...)...) // #nosec G204 -- this program itself
	cmd.Env = os.Environ()
	for _, kv := range g.env {
		cmd.Env = append(cmd.Env, kv[0]+"="+kv[1])
	}
	cmd.Dir, _ = os.UserHomeDir()
	cmd.Stdout, cmd.Stderr = log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // the terminal takes nothing with it
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func (g guardProcess) stop(ctx context.Context) error {
	pid := g.pid(ctx)
	if pid <= 1 {
		return nil
	}
	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
		return err
	}
	for end := time.Now().Add(35 * time.Second); g.pid(ctx) != 0; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			return say.Errorf("后台进程 %d 没有在 35 秒内停下", pid)
		}
	}
	return nil
}

func (g guardProcess) logs() string { return "tail -f " + shellWord(logFile(g.nodeDir)) }

func (guardProcess) reboot(context.Context) string {
	return say.T("关掉终端照常运行，程序退出会自动拉起。但重启机器或容器后它不会自己起来，要再运行一次 alex node install。")
}

func logFile(nodeDir string) string { return filepath.Join(nodeDir, "node.log") }

// shortenLog puts a long log aside while nobody writes to it.
func shortenLog(nodeDir string) {
	if info, err := os.Stat(logFile(nodeDir)); err == nil && info.Size() > 10<<20 {
		_ = os.Rename(logFile(nodeDir), logFile(nodeDir)+".1")
	}
}
