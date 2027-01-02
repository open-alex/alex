package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/hub"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/testprog"
)

// The stand-ins start what the service file says, and leave the services of this computer alone.
const systemctlStandIn = `#!/bin/sh
d=$(dirname "$0"); [ "$1" = --user ] && shift
echo "$*" >> "$d/calls"
for unit; do :; done
f="$HOME/.config/systemd/user/$unit"
halt() { p=$(cat "$d/pid" 2>/dev/null) && kill "$p" 2>/dev/null; while kill -0 "$p" 2>/dev/null; do sleep 0.05; done; rm -f "$d/pid"; }
case "$1" in
show-environment|daemon-reload|enable) ;;
restart) halt
  while read -r line; do case "$line" in
    Environment=*) eval "export ${line#Environment=}" ;;
    ExecStart=*) run=${line#ExecStart=} ;;
  esac; done < "$f"
  eval "exec $run" > "$d/log" 2>&1 &
  echo $! > "$d/pid" ;;
show) if [ -f "$f" ]; then cat "$d/pid" 2>/dev/null || echo 0; else echo 0; fi ;;
disable) halt ;;
*) exit 1 ;;
esac
`

const loginctlStandIn = `#!/bin/sh
d=$(dirname "$0"); echo "loginctl $*" >> "$d/calls"
case "$*" in
show-user*) [ -f "$d/lingers" ] && echo yes || echo no ;;
*enable-linger*) [ -f "$d/may-linger" ] && touch "$d/lingers" ;;
esac
`

const launchctlStandIn = `#!/bin/sh
d=$(dirname "$0"); echo "$*" >> "$d/calls"
case "$1 $2" in
"print gui/"*/*) [ -f "$d/pid" ] || { echo "Could not find service" >&2; exit 113; }; echo "	pid = $(cat "$d/pid")" ;;
"print gui/"*|"enable "*) ;;
"list "*) cat "$d/others" 2>/dev/null; true ;;
"bootout "*) p=$(cat "$d/pid"); kill "$p"; while kill -0 "$p" 2>/dev/null; do sleep 0.05; done; rm -f "$d/pid" ;;
"bootstrap "*)
  eval "$(sed -n '/EnvironmentVariables/,/<\/dict>/s/.*<key>\(.*\)<\/key><string>\(.*\)<\/string>.*/export \1="\2"/p' "$3")"
  run=$(sed -n '/<array>/,/<\/array>/s/.*<string>\(.*\)<\/string>.*/"\1"/p' "$3" | tr '\n' ' ')
  eval "exec $run" > "$d/log" 2>&1 &
  echo $! > "$d/pid" ;;
*) exit 1 ;;
esac
`

// desk is a computer of its own, with the service manager of kind, and a Hub to connect to.
type desk struct {
	station
	cfg   appConfig
	tools string
	kind  string
}

func newDesk(t *testing.T, kind string) *desk {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	d := &desk{tools: filepath.Join(root, "tools"), kind: kind, cfg: appConfig{Home: filepath.Join(root, ".alex")}}
	if err := os.Mkdir(d.tools, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]map[string]string{
		protocol.ServiceSystemd: {"systemctl": systemctlStandIn, "loginctl": loginctlStandIn},
		protocol.ServiceLaunchd: {"launchctl": launchctlStandIn},
		protocol.ServiceGuard:   {},
	}[kind] {
		if err := testprog.WriteFile(filepath.Join(d.tools, name), []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	wasOS, wasTool := serviceOS, serviceTool
	serviceOS = map[string]string{protocol.ServiceLaunchd: "darwin"}[kind]
	if serviceOS == "" {
		serviceOS = "linux"
	}
	serviceTool = func(name string) (string, error) { return exec.LookPath(filepath.Join(d.tools, name)) }
	t.Cleanup(func() { serviceOS, serviceTool = wasOS, wasTool })
	t.Setenv("HOME", root)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("ALEX_TEST_AS_PROGRAM", "1") // for whatever the stand-ins start
	t.Setenv("ALEX_PAIR_TOKEN", "")
	t.Setenv("ANTHROPIC_API_KEY", "sk-not-for-a-file")

	home := t.TempDir()
	command(t, home, "init")
	d.station = serve(t, home, "--local-node=false")
	t.Cleanup(d.stop)
	t.Cleanup(func() { // before the Hub goes
		_ = uninstallNode(context.Background(), d.cfg, []string{"--now"})
		if t.Failed() {
			for _, file := range []string{filepath.Join(d.tools, "log"), filepath.Join(d.tools, "calls"), logFile(d.dir())} {
				raw, _ := os.ReadFile(file)
				t.Logf("%s:\n%s", file, raw)
			}
		}
	})
	return d
}

func (d *desk) dir() string { return filepath.Join(d.cfg.Home, "nodes", "studio") }

func (d *desk) code() string {
	d.Helper()
	var code struct {
		Token string `json:"pairing_token"`
	}
	if err := requestJSON(d.Context(), http.MethodPost, d.url+"/api/v1/nodes/pair/tokens", map[string]any{"node_name": "studio", "node_id": "studio", "replace": true}, &code, true); err != nil {
		d.Fatal(err)
	}
	return code.Token
}

// install runs the command of the page, with a code if there is one.
func (d *desk) install(code string, more ...string) (string, error) {
	d.Helper()
	d.Setenv("ALEX_PAIR_TOKEN", code)
	var err error
	said := printed(d.T, func() error {
		err = installNode(d.Context(), d.cfg, append([]string{"--node-id", "studio", "--name", "studio", "--hub-url", d.url, "--harnesses", "fake"}, more...))
		return nil
	})
	return said, err
}

func (d *desk) must(code string, more ...string) string {
	d.Helper()
	said, err := d.install(code, more...)
	if err != nil {
		d.Fatal(err)
	}
	if !d.connected("studio") {
		d.Fatal("it says that it is connected, and it is not")
	}
	return said
}

func (d *desk) pid() int {
	now, _ := running(d.dir())
	return now.Pid
}

// unseen looks for what is secret in everything the service leaves behind.
func (d *desk) unseen(secrets ...string) {
	d.Helper()
	places := map[string]string{}
	if p, ok := lookAt(d.pid()); ok {
		places["arguments"] = p.args
	}
	_ = filepath.WalkDir(filepath.Dir(d.cfg.Home), func(path string, entry os.DirEntry, err error) error {
		if err == nil && entry.Type().IsRegular() && entry.Name() != "token" {
			raw, _ := os.ReadFile(path)
			places[path] = string(raw)
		}
		return nil
	})
	for where, text := range places {
		for _, s := range append(secrets, readLine(d.dir(), "token"), "sk-not-for-a-file") {
			if s != "" && strings.Contains(text, s) {
				d.Errorf("a secret is in %s", where)
			}
		}
	}
}

func TestADeviceIsInstalledAsAService(t *testing.T) {
	for _, kind := range []string{protocol.ServiceSystemd, protocol.ServiceLaunchd, protocol.ServiceGuard} {
		t.Run(kind, func(t *testing.T) {
			d := newDesk(t, kind)
			code := d.code()
			said := d.must(code)
			d.unseen(code)
			want := map[string]string{protocol.ServiceSystemd: "sudo loginctl enable-linger", protocol.ServiceLaunchd: "登录桌面", protocol.ServiceGuard: "重启机器或容器后它不会自己起来"}[kind]
			if !strings.Contains(said, want) || !strings.Contains(said, "允许远程升级：关") {
				t.Errorf("it says %q", said)
			}
			if kind != protocol.ServiceGuard && !strings.Contains(said, "ANTHROPIC_API_KEY") {
				t.Errorf("it does not say what is missing in the service: %q", said)
			}
			first := d.pid()
			var list struct{ Nodes []domain.Node }
			if err := httpDoJSON(t.Context(), http.MethodGet, d.url+"/api/v1/nodes", nil, &list); err != nil || len(list.Nodes) != 1 || list.Nodes[0].Service != kind || !list.Nodes[0].Restarts {
				t.Errorf("the Hub knows %+v, %v", list.Nodes, err)
			}

			// The very same command again, although its code is used up.
			if said := d.must(code); !strings.Contains(said, "没有动它") || d.pid() != first {
				t.Errorf("repeated, it says %q and runs as %d, not %d", said, d.pid(), first)
			}
			allows := func() bool { p, _ := lookAt(d.pid()); return strings.Contains(p.args, " --allow-update ") }
			if allows() {
				t.Error("updates were allowed by themselves")
			}
			d.must("", "--allow-update")
			second := d.pid()
			if !allows() || second == first {
				t.Error("updates are not allowed")
			}
			if d.must(""); !allows() || d.pid() != second {
				t.Error("the owner's choice was forgotten")
			}
			if out := printed(t, func() error { return nodeStatus(d.cfg, nil) }); !strings.Contains(out, "连着总台") {
				t.Errorf("status: %s", out)
			}

			if kind == protocol.ServiceGuard { // the others are not ours to test
				if err := syscall.Kill(second, syscall.SIGKILL); err != nil {
					t.Fatal(err)
				}
				d.until("the program to be started again", func() bool { now, ok := running(d.dir()); return ok && now.Pid != second && now.Connected })
			}
			for _, says := range []string{"已停下并卸掉", "没有要卸的"} {
				if out := printed(t, func() error { return uninstallNode(t.Context(), d.cfg, nil) }); !strings.Contains(out, says) {
					t.Errorf("uninstall: %s", out)
				}
			}
			d.until("the device to go", func() bool { return !d.connected("studio") })
			if err := nodeStatus(d.cfg, nil); !errors.Is(err, errSilentExit) {
				t.Errorf("status of a device that is gone: %v", err)
			}
			if left, _ := filepath.Glob(filepath.Join(filepath.Dir(d.cfg.Home), "*", "*", "*", "*alex*")); len(left) > 0 {
				t.Error("left behind: ", left)
			}
			d.must("") // with the credentials that are still there
		})
	}
}

func TestLingerIsSwitchedOnWhereTheUserMay(t *testing.T) {
	d := newDesk(t, protocol.ServiceSystemd)
	if err := os.WriteFile(filepath.Join(d.tools, "may-linger"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if said := d.must(d.code()); !strings.Contains(said, "重启机器后自动起来") || strings.Contains(said, "sudo") {
		t.Error(said)
	}
}

// foreground starts a device the way it was done before, in a terminal.
func (d *desk) foreground(code string) *exec.Cmd {
	d.Helper()
	exe, err := os.Executable()
	if err != nil {
		d.Fatal(err)
	}
	cmd := exec.Command(exe, "node", "up", "--node-id", "studio", "--name", "studio", "--hub-url", d.url, "--harnesses", "fake")
	cmd.Env = append(os.Environ(), "ALEX_HOME="+d.cfg.Home, "ALEX_PAIR_TOKEN="+code)
	if err := cmd.Start(); err != nil {
		d.Fatal(err)
	}
	gone := make(chan struct{})
	go func() { _ = cmd.Wait(); close(gone) }()
	d.Cleanup(func() { _ = cmd.Process.Kill(); <-gone })
	d.until("the device in the terminal", func() bool { return d.connected("studio") })
	return cmd
}

func TestADeviceInATerminalIsTakenOver(t *testing.T) {
	d := newDesk(t, protocol.ServiceLaunchd)
	code := d.code()
	before := d.foreground(code)
	token := readLine(d.dir(), "token")

	// Somebody else's service keeps it: ending it is no use.
	others := filepath.Join(d.tools, "others")
	if err := os.WriteFile(others, []byte(strconv.Itoa(before.Process.Pid)+"\t0\tcom.example.device\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := d.install(""); err == nil || !strings.Contains(err.Error(), "com.example.device") || d.pid() != before.Process.Pid {
		t.Fatalf("the service of the owner: %v", err)
	}
	if err := os.Remove(others); err != nil {
		t.Fatal(err)
	}

	// It is at work.
	var sent hub.SendResult
	if err := requestJSON(t.Context(), http.MethodPost, d.url+"/api/v1/chat/send", hub.SendRequest{Channel: "web", ExternalChatID: "main", Harness: domain.HarnessFake, Prompt: "跑一遍 [FAKE:CUT]"}, &sent, true); err != nil {
		t.Fatal(err)
	}
	d.until("the turn to begin", func() bool {
		now, _ := running(d.dir())
		raw, err := d.install("")
		return now.Pid == before.Process.Pid && err != nil && strings.Contains(err.Error(), "1 件在跑") && raw == ""
	})

	said := d.must(code, "--now") // the page's own command, whose code is used up
	if d.pid() == before.Process.Pid || readLine(d.dir(), "token") != token {
		t.Errorf("paired anew, or not taken over: %s", said)
	}
	d.unseen(code)
}

// The owner may have written a service himself, under the very name that this one gets.
func TestAServiceOfTheOwnerIsNotReplaced(t *testing.T) {
	for _, kind := range []string{protocol.ServiceSystemd, protocol.ServiceLaunchd} {
		d := newDesk(t, kind)
		file := keeperOf(kind, serviceSpec{unit: unitName(d.dir())}).file()
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("his own"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := d.install(d.code()); err == nil || !strings.Contains(err.Error(), file) || readLine(filepath.Dir(file), filepath.Base(file)) != "his own" {
			t.Errorf("%s: %v", kind, err)
		}
	}
}

func TestInstallTouchesNothingWithoutAHub(t *testing.T) {
	d := newDesk(t, protocol.ServiceSystemd)
	if _, err := d.install("", "--pair-token", "alex_pair_x"); err == nil || !strings.Contains(err.Error(), "ALEX_PAIR_TOKEN") {
		t.Errorf("a code among the arguments: %v", err)
	}
	d.foreground(d.code())
	dead := "http://" + freeLoopbackAddr(t)
	if _, err := d.install("", "--hub-url", dead); err == nil || !strings.Contains(err.Error(), dead) || !d.connected("studio") || readLine(d.dir(), "hub_url") != d.url {
		t.Errorf("a Hub that is not there: %v", err)
	}
}

func TestServiceFilesQuoteWhatTheyAreGiven(t *testing.T) {
	s := serviceSpec{unit: "x", name: "50% <b>", nodeDir: "/h/a b", exe: "/h/a b/alex", args: []string{"node", "--labels", `a="$HOME" & 5%`}, env: [][2]string{{"PATH", `/a"b:$c%d`}}}
	unit := systemdUnit{s}.text()
	for _, line := range []string{`ExecStart="/h/a b/alex" "node" "--labels" "a=\"$$HOME\" & 5%%"`, `Environment="PATH=/a\"b:$c%%d"`, "Description=Alex node 50%% <b>"} {
		if !strings.Contains(unit, line+"\n") {
			t.Errorf("no %s in\n%s", line, unit)
		}
	}
	plist := launchAgent{s}.text()
	if !strings.Contains(plist, "<string>a=&#34;$HOME&#34; &amp; 5%</string>") {
		t.Error(plist)
	}
	if lint, err := exec.LookPath("plutil"); err == nil {
		cmd := exec.Command(lint, "-lint", "-")
		cmd.Stdin = strings.NewReader(plist)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("%s", out)
		}
	}
	if a, b := unitName("/h/.alex/nodes/客厅"), unitName("/h/.alex/nodes/书房"); a == b || !regexp.MustCompile(`^[\w-]+$`).MatchString(a) {
		t.Error(a, b)
	}
	if got := elapsed("2-03:04:05"); got != 51*time.Hour+4*time.Minute+5*time.Second {
		t.Error(got)
	}
}

// Only the service that runs this very process is started again. Any other answer leaves the
// process as it is, to go on in place: a device nobody is near must not stay away.
func TestStartedAnewByItsOwnServiceOnly(t *testing.T) {
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	stand := `#!/bin/sh
echo "$*" >> "` + calls + `"
case $1 in print) echo "	pid = $FAKE_PID" ;; kickstart) exit "$FAKE_EXIT" ;; esac
`
	if err := testprog.WriteFile(filepath.Join(dir, "launchctl"), []byte(stand), 0o700); err != nil {
		t.Fatal(err)
	}
	was := serviceTool
	serviceTool = func(name string) (string, error) { return filepath.Join(dir, name), nil }
	t.Cleanup(func() { serviceTool = was })
	me := strconv.Itoa(os.Getpid())
	for _, tc := range []struct {
		name, label, pid, exit, code string
		want                         bool
	}{
		{"its own service", "my.alex.studio", me, "0", "", true},
		{"a service above it", "my.terminal", "1", "0", "", false},
		{"a terminal", "0", me, "0", "", false},
		{"launchd refuses", "my.alex.studio", me, "1", "", false},
		{"started with a code that is used up", "my.alex.studio", me, "0", "code", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_ = os.Remove(calls)
			for name, value := range map[string]string{serviceEnv: "", "SYSTEMD_EXEC_PID": "", "XPC_SERVICE_NAME": tc.label, "FAKE_PID": tc.pid, "FAKE_EXIT": tc.exit, "ALEX_PAIR_TOKEN": tc.code} {
				t.Setenv(name, value)
			}
			if got := startedAnew(t.Context()); got != tc.want {
				t.Errorf("started anew: %v", got)
			}
			raw, _ := os.ReadFile(calls)
			asked := strings.Contains(string(raw), "kickstart -k "+launchDomain()+"/"+tc.label)
			if asked != (tc.want || tc.exit == "1") {
				t.Errorf("asked launchd: %q", raw)
			}
		})
	}
	if startsAt(t.Context(), filepath.Join(dir, "gone")) || !startsAt(t.Context(), "/usr/bin/true") {
		t.Error("a program that does not run is taken for one that does")
	}
}
