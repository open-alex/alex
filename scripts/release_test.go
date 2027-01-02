package scripts

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
	"github.com/open-alex/alex/internal/testprog"
)

// Real builds and a real Git history, shared by every test. Only launchctl is
// replaced: nothing here can reach a service of this machine.
var built struct {
	dir                string
	repo               string
	old, next, foreign string // commits
	// Programs: running now, same database, next database version. The backup
	// command of the first one still upgrades what it opens, as in 44bb23c5.
	hub, update, newer string
}

const label = "test.alex.release."

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "alex-release-")
	if err == nil {
		built.dir = dir
		stopped := make(chan os.Signal, 1)
		signal.Notify(stopped, syscall.SIGHUP, syscall.SIGINT, syscall.SIGTERM)
		go func() { // whoever stops the run halfway has nothing to clean up
			<-stopped
			for clearAway(dir) != nil {
				time.Sleep(50 * time.Millisecond)
			}
			os.Exit(1)
		}()
		err = buildPrograms()
	}
	code := 1
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
	} else {
		code = m.Run()
	}
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// clearAway ends every program that still runs from a directory and deletes it.
func clearAway(dir string) error {
	inside := func(args []string) bool { // the program itself, or the script that a shell runs
		return slices.ContainsFunc(args[:min(2, len(args))], func(arg string) bool { return strings.HasPrefix(arg, dir+"/") })
	}
	for {
		left, err := processes(inside)
		if err != nil {
			return err
		}
		if len(left) == 0 {
			return os.RemoveAll(dir)
		}
		for pid := range left {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// processes is what was started with arguments like these.
func processes(like func(args []string) bool) (map[int][]string, error) {
	all, err := exec.Command("ps", "-axww", "-o", "pid=,args=").Output()
	if err != nil {
		return nil, err
	}
	found := map[int][]string{}
	for line := range strings.Lines(string(all)) {
		args := strings.Fields(line)
		if pid, err := strconv.Atoi(args[0]); err == nil && like(args[1:]) {
			found[pid] = args[1:]
		}
	}
	return found, nil
}

func buildPrograms() error {
	built.repo = filepath.Join(built.dir, "repo")
	if err := os.MkdirAll(filepath.Join(built.repo, "scripts"), 0o755); err != nil {
		return err
	}
	for _, name := range []string{"release.py", "ci_result.py"} {
		script, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		if err := testprog.WriteFile(filepath.Join(built.repo, "scripts", name), script, 0o755); err != nil {
			return err
		}
	}
	var err error
	git := func(args ...string) (string, error) {
		cmd := exec.Command("git", append([]string{"-c", "user.name=test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = built.repo
		out, err := cmd.CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("git %v: %w\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out)), nil
	}
	if _, err := git("init", "-q", "-b", "main"); err != nil {
		return err
	}
	commit := func(message string) (string, error) {
		if _, err := git("commit", "-q", "--allow-empty", "-m", message); err != nil {
			return "", err
		}
		return git("rev-parse", "HEAD")
	}
	if built.old, err = commit("running"); err != nil {
		return err
	}
	if built.next, err = commit("candidate"); err != nil {
		return err
	}
	if _, err = git("checkout", "-q", "--orphan", "elsewhere"); err != nil {
		return err
	}
	if built.foreign, err = commit("unrelated"); err != nil {
		return err
	}

	upgrading, err := overlay("../cmd/alex/cmd_hub_node.go", "st, err := store.OpenReadOnly(ctx, cfg.dbPath())", "st, err := store.Open(ctx, cfg.dbPath())")
	if err != nil {
		return err
	}
	// The next database version does not exist yet, so overlay one on the real migrations.
	migrating, err := overlay("../internal/store/migrations.go",
		fmt.Sprintf("const SchemaVersion = %d", store.SchemaVersion), fmt.Sprintf("const SchemaVersion = %d", store.SchemaVersion+1),
		"return s.migrateTimeline(ctx)\n}", fmt.Sprintf(`if err := s.migrateTimeline(ctx); err != nil {
		return err
	}
	_, err := s.writer.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS release_trial(id TEXT); INSERT OR REPLACE INTO system_state VALUES('schema_version','%d')")
	return err
}`, store.SchemaVersion+1))
	if err != nil {
		return err
	}
	for _, b := range []struct {
		path                  *string
		name, commit, overlay string
	}{
		{&built.hub, "hub", built.old, upgrading},
		{&built.update, "update", built.next, ""},
		{&built.newer, "newer", built.next, migrating},
	} {
		*b.path = filepath.Join(built.dir, b.name)
		if out, err := exec.Command("go", "build", "-o", *b.path, "-ldflags", "-X github.com/open-alex/alex/internal/version.Commit="+b.commit, "-overlay", b.overlay, "../cmd/alex").CombinedOutput(); err != nil {
			return fmt.Errorf("build %s: %w\n%s", b.name, err, out)
		}
	}
	return nil
}

// overlay changes one source file for a single build. Pairs are old and new text.
func overlay(file string, pairs ...string) (string, error) {
	path, err := filepath.Abs(file)
	if err != nil {
		return "", err
	}
	source, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	edited := string(source)
	for i := 0; i < len(pairs); i += 2 {
		if strings.Count(edited, pairs[i]) != 1 {
			return "", fmt.Errorf("%s changed: update the overlay in this test", file)
		}
		edited = strings.Replace(edited, pairs[i], pairs[i+1], 1)
	}
	name := filepath.Join(built.dir, filepath.Base(file))
	replace, _ := json.Marshal(map[string]any{"Replace": map[string]string{path: name}})
	return name + ".json", errors.Join(os.WriteFile(name, []byte(edited), 0o600), os.WriteFile(name+".json", replace, 0o600))
}

// station is a running Hub and Node in a private directory, with one
// conversation and one schedule in the database.
type station struct {
	*testing.T
	dir, home, program, records, services, url string
	python                                     string
	interrupt, with                            string // INTERRUPT_AT for the next runs, and which signal
	again                                      string // INTERRUPT_AGAIN: the signal comes once more after each of these milliseconds
	remotes                                    []map[string]string
	signing                                    string // the folder with the key, if this station signs
}

func newStation(t *testing.T) *station {
	t.Helper()
	t.Parallel()
	dir, err := os.MkdirTemp(built.dir, "station-")
	if err != nil {
		t.Fatal(err)
	}
	address := testprog.Address(t) // stays its own while its Hub is down
	s := &station{T: t, python: "python3", dir: dir, home: filepath.Join(dir, "home"), program: filepath.Join(dir, "bin", "alex"),
		records: filepath.Join(dir, "records"), services: filepath.Join(dir, "services"), url: "http://" + address}
	t.Cleanup(func() {
		if t.Failed() {
			for _, name := range []string{"calls", label + "hub.log", label + "node.log"} {
				raw, _ := os.ReadFile(filepath.Join(s.services, name))
				t.Logf("%s:\n%s", name, raw)
			}
		}
		// Its programs and copies take up to a few hundred MB, and there are many stations.
		if err := clearAway(dir); err != nil {
			t.Error(err)
		}
	})
	for _, sub := range []string{"bin", "fake", "services", "agents", "user"} {
		if err := os.Mkdir(filepath.Join(dir, sub), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	program, err := os.ReadFile(built.hub)
	if err != nil {
		t.Fatal(err)
	}
	s.write("bin/alex", string(program))
	s.write("fake/launchctl", fakeLaunchctl)
	// The second Mac is another directory here: same commands, no network.
	s.write("fake/ssh", "#!/bin/sh\nwhile [ $# -gt 1 ]; do shift; done\nexec sh -c \"$1\"\n")
	s.write("fake/scp", "#!/bin/sh\nwhile [ $# -gt 2 ]; do shift; done\nexec cp \"$1\" \"${2#*:}\"\n")
	s.write("fake/launch", fakeLaunch)
	s.write("fake/signals", fakeSignals)
	s.write("fake/window", fakeWindow)
	s.write("fake/gh", fakeGitHub)
	s.onGitHub("completed", "success")
	s.agent("hub", s.home, s.program, "hub", "serve", "--addr", address, "--local-node=false")
	s.agent("node", s.home, s.program, "node", "up", "--name", "workstation", "--harnesses", "fake", "--hub-url", s.url)

	s.must(s.program, "hub", "init")
	s.must(s.program, "node", "pair", "--name", "workstation")
	db := s.open(filepath.Join(s.home, "alex.db"))
	ctx := t.Context()
	chat, err := db.UpsertChat(ctx, domain.Chat{Channel: "web", ExternalChatID: "c", AgentID: "a"})
	if err != nil {
		t.Fatal(err)
	}
	thread, err := db.CreateThread(ctx, domain.Thread{ChatID: chat.ID, AgentID: "a", Title: "周报"}, store.ByOwner)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"整理本周进展", "三件事已完成", "发给我"} {
		if _, err := db.AppendMessage(ctx, domain.Message{ChatID: chat.ID, ThreadID: thread.ID, SenderType: "user", Direction: "inbound", Content: text}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.CreateTrigger(ctx, domain.Trigger{AgentID: "a", Name: "晨报", Kind: "cron", ScheduleExpr: "0 9 * * *", Enabled: true, NextRunAt: time.Now().Add(24 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	for _, name := range []string{"hub", "node"} {
		s.must("launchctl", "bootstrap", "gui/0", filepath.Join(dir, "agents", label+name+".plist"))
	}
	s.expectLive(built.old)
	if err := os.Remove(filepath.Join(s.services, "calls")); err != nil {
		t.Fatal(err)
	}
	return s
}

// Like launchd, bootout returns before the service is gone, and a name that is
// still there cannot be bootstrapped again. KILL_AT="bootout hub 1" kills the
// caller on that call, as a crash or a closed laptop would. INTERRUPT_AT sends a
// signal to everything in the caller's process group, as Ctrl-C and closing the
// terminal do: once the call is accepted, or before that ("before bootout hub 1").
// INTERRUPT_AGAIN repeats it: a shell whose window closes passes on the signal that
// the script has already got from the system.
const fakeLaunchctl = `#!/bin/sh
cd "$FAKE_SERVICES" || exit 1
name=${2##*/}
[ "$1" = bootstrap ] && name=$(basename "$3" .plist)
[ "$1" = kickstart ] && name=${3##*/}
if [ "$1" != print ]; then
	echo "$1 ${name##*.}" >>calls
	call="$1 ${name##*.} $(grep -c "^$1 ${name##*.}\$" calls)"
fi
interrupt() {
	[ -n "$call" ] && [ "$1$call" = "$INTERRUPT_AT" ] || return 0
	"$FAKE_SIGNALS" $PPID "${INTERRUPT_WITH:-INT}" $INTERRUPT_AGAIN
	sleep 0.5
}
interrupt "before "
case $1 in
print)
	[ -e "$name.pid" ] || exit 113
	"$FAKE_LAUNCH" print "../agents/$name.plist"
	;;
bootstrap)
	[ ! -e "$name.pid" ] || exit 5
	"$FAKE_LAUNCH" run "$3" >>"$name.log" 2>&1 &
	echo $! >"$name.pid"
	;;
kickstart)
	pid=$(cat "$name.pid")
	kill "$pid"
	while kill -0 "$pid" 2>/dev/null; do sleep 0.1; done
	"$FAKE_LAUNCH" run "../agents/$name.plist" >>"$name.log" 2>&1 &
	echo $! >"$name.pid"
	;;
bootout)
	[ -e "$name.pid" ] || exit 3
	{
		mkdir "$name.stopping" && {
			pid=$(cat "$name.pid")
			kill "$pid"
			while kill -0 "$pid"; do sleep 0.1; done
			sleep 0.3
			rm "$name.pid"
			rmdir "$name.stopping"
		}
	} >/dev/null 2>&1 &
	;;
esac
interrupt ""
if [ -n "$call" ] && [ "$call" = "$KILL_AT" ]; then
	kill -9 $PPID
fi
exit 0
`

// signals PID NAME MILLISECONDS... sends to the whole process group of PID, at
// once and again after each pause. What it belongs to may end by that, but not itself.
const fakeSignals = `#!/usr/bin/env python3
import os, signal, sys, time
number = getattr(signal, "SIG" + sys.argv[2])
signal.signal(number, signal.SIG_IGN)
try:
    group = os.getpgid(int(sys.argv[1]))
    for pause in ["0", *sys.argv[3:]]:
        time.sleep(float(pause) / 1000)
        os.killpg(group, number)
except ProcessLookupError:
    pass
`

// window SHELL COMMAND FILE LINE is a terminal window in which somebody types a
// command. It closes as soon as the file has that line.
const fakeWindow = `#!/usr/bin/env python3
import os, pty, select, sys, time
shell, command, path, line = sys.argv[1:]
pid, window = pty.fork()
if pid == 0:
    os.execvp(shell, [shell, "-f", "-i"] if shell == "zsh" else [shell, "--noprofile", "--norc", "-i"])
os.write(window, command.encode() + b"\n")
shown, end = b"", time.monotonic() + 90
while True:
    if select.select([window], [], [], 0.02)[0]:
        shown += os.read(window, 65536)
    if os.path.exists(path) and line in open(path).read().splitlines():
        break
    if time.monotonic() > end:
        sys.exit("never got there:\n" + shown.decode(errors="replace"))
os.close(window)
os.waitpid(pid, 0)
`

// The checks of a pull request ran on another state than its commit, and here they
// failed. The first look may get another answer than the ones after it.
const fakeGitHub = `#!/bin/sh
cd "$FAKE_SERVICES/.." || exit 1
if [ "$2" = list ]; then
	case " $* " in *" --event push "*) ;; *) echo '[{"databaseId":8,"status":"completed","conclusion":"failure","url":"https://example.invalid/pull/8"}]'; exit ;; esac
	if [ -e github-first ]; then
		first=$(cat github-first)
		rm github-first
		[ -n "$first" ] || { echo 'error connecting to api.github.com' >&2; exit 1; }
		echo "$first"
		exit
	fi
fi
[ -s "github-$2" ] || { echo 'error connecting to api.github.com' >&2; exit 1; }
cat "github-$2"
`

const githubPending = `[{"databaseId":7,"status":"in_progress","conclusion":"","url":"https://example.invalid/runs/7"}]`

// What launchd reads from a plist: which program, with which environment.
const fakeLaunch = `#!/usr/bin/env python3
import os, plistlib, sys
with open(sys.argv[2], "rb") as source:
    job = plistlib.load(source)
env = job.get("EnvironmentVariables", {})
if sys.argv[1] == "print":
    print("\tenvironment = {", *("\t\t%s => %s" % pair for pair in env.items()), "\t}", sep="\n")
else:
    base = {name: value for name, value in os.environ.items() if name != "ALEX_HOME"}
    os.execve(job["ProgramArguments"][0], job["ProgramArguments"], {**base, **env})
`

// agent writes the plist of one service. An empty home is one that never said where its data is.
func (s *station) agent(name, home string, args ...string) {
	s.Helper()
	env := ""
	if home != "" {
		env = "<key>EnvironmentVariables</key><dict><key>ALEX_HOME</key><string>" + home + "</string></dict>"
	}
	s.write("agents/"+label+name+".plist", `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict>`+env+
		"<key>ProgramArguments</key><array><string>"+strings.Join(args, "</string><string>")+"</string></array></dict></plist>")
}

// onGitHub is what the checks of whatever was pushed last have come to.
func (s *station) onGitHub(status, conclusion string) {
	s.Helper()
	s.write("github-list", fmt.Sprintf(`[{"databaseId":7,"status":%q,"conclusion":%q,"url":"https://example.invalid/runs/7"}]`, status, conclusion))
	s.write("github-view", "check\tTests\t2026-12-23T00:00:00Z --- FAIL: TestOnLinux (0.00s)\ncheck\tTests\t2026-12-23T00:00:00Z ok  \tstore\n")
}

func (s *station) write(name, body string) {
	s.Helper()
	path := filepath.Join(s.dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		s.Fatal(err)
	}
	// Not into the file that is there: it may be running, or be another name of a
	// program that every test uses.
	if err := errors.Join(testprog.WriteFile(path+".new", []byte(body), 0o700), os.Rename(path+".new", path)); err != nil {
		s.Fatal(err)
	}
}

func (s *station) command(name string, args ...string) *exec.Cmd {
	path := filepath.Join(s.dir, "fake") + string(os.PathListSeparator) + os.Getenv("PATH")
	if name == "launchctl" {
		name = filepath.Join(s.dir, "fake", name)
	}
	cmd := exec.Command(name, args...)
	cmd.Env = []string{"PATH=" + path, "HOME=" + filepath.Join(s.dir, "user"), "ALEX_HOME=" + s.home, "FAKE_SERVICES=" + s.services, "FAKE_RECORDS=" + s.records, "FAKE_LAUNCH=" + filepath.Join(s.dir, "fake", "launch"), "FAKE_SIGNALS=" + filepath.Join(s.dir, "fake", "signals"), "PYTHONPATH=" + filepath.Join(s.dir, "python")}
	return cmd
}

func (s *station) must(name string, args ...string) {
	s.Helper()
	if out, err := s.command(name, args...).CombinedOutput(); err != nil {
		s.Fatalf("%s %v: %v\n%s", filepath.Base(name), args, err, out)
	}
}

// release runs the script the way the publishing agent does. kill is a KILL_AT value.
func (s *station) release(kill string, wait int, args ...string) (string, error) {
	s.Helper()
	command := append([]string{s.python}, s.script(wait, args...)...)
	return s.run(kill, command...)
}

// releaseFromInside runs it as a tool of a conversation on this device does: as
// a descendant of the registered program.
func (s *station) releaseFromInside(args ...string) (string, error) {
	s.Helper()
	return s.run("", append([]string{"bash", "-c", `exec -a "$0" bash -c '"$@"; exit $?' tool "$@"`, s.program, s.python}, s.script(30, args...)...)...)
}

func (s *station) script(wait int, args ...string) []string {
	s.Helper()
	site, _ := json.Marshal(map[string]any{
		"signing": s.signing, "program": s.program, "home": s.home, "url": s.url, "records": s.records,
		"launch_agents": filepath.Join(s.dir, "agents"),
		"services":      []string{label + "hub", label + "node"}, "devices": []string{"workstation"}, "wait_seconds": wait,
		"remotes": s.remotes, "ssh_seconds": 3,
	})
	s.write("site.json", string(site))
	return append([]string{filepath.Join(built.repo, "scripts", "release.py"), "--site", filepath.Join(s.dir, "site.json")}, args...)
}

func (s *station) run(kill string, command ...string) (string, error) {
	s.Helper()
	cmd := s.command(command[0], command[1:]...)
	cmd.Env = append(cmd.Env, "KILL_AT="+kill, "INTERRUPT_AT="+s.interrupt, "INTERRUPT_WITH="+s.with, "INTERRUPT_AGAIN="+s.again)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Start()
	if err == nil {
		stuck := time.AfterFunc(3*time.Minute, func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) })
		if err = cmd.Wait(); !stuck.Stop() {
			s.Errorf("the script did not come to an end by itself")
		}
	}
	s.Logf("%v (kill %q): %v\n%s", command, kill, err, out.String())
	return out.String(), err
}

// asksInTheMiddle has a signal reach the whole process group of whoever asks the
// installed program for its version while the shell finds this to be so. The program
// ends without an answer that time.
func (s *station) asksInTheMiddle(when string) {
	s.Helper()
	if err := os.Rename(s.program, filepath.Join(s.dir, "bin", "the-program")); err != nil {
		s.Fatal(err)
	}
	s.write("bin/alex", fmt.Sprintf(`#!/bin/sh
if [ "$1" = version ] && { %s; } 2>/dev/null; then
	"$FAKE_SIGNALS" $PPID HUP
	exit 1
fi
exec '%s/bin/the-program' "$@"
`, when, s.dir))
}

// evidence is what a passing regression leaves behind for this program.
func (s *station) evidence(program, commit string) string {
	s.Helper()
	body, err := os.ReadFile(program)
	if err != nil {
		s.Fatal(err)
	}
	name := "evidence-" + filepath.Base(program) + "-" + commit[:8]
	for file, content := range map[string]string{
		"build.log":               fmt.Sprintf("alex 3.0.1 (protocol=1, commit=%s)\n%x  bin/alex\n", commit, sha256.Sum256(body)),
		"lint.log":                "0 issues.\n",
		"eval.log":                "Eval Compare: PASS (pass_delta=+0.00%)\n",
		"candidate.json":          `{"passed_tasks":20,"total_tasks":20,"security_bypass":0}`,
		"gates.json":              `{"scope":"offline","tests":2,"ended":2,"missing":[],"failed":[],"skipped":["TestScenariosLive"],"unexpected":[]}`,
		"linux/result.json":       fmt.Sprintf(`{"result":"passed","reason":"","commit":%q}`, commit),
		"local/flows.json":        `{"scope":"full","tests":[{"id":"one","file":"chat.spec.js","attempts":["passed"]}],"failed":[],"missing":[],"known":[]}`,
		"local/report/index.html": "<html>",
	} {
		s.write(filepath.Join(name, file), content)
	}
	copied := filepath.Join(s.dir, name, "alex")
	_ = os.Remove(copied)
	if err := os.Link(program, copied); err != nil {
		s.Fatal(err)
	}
	return filepath.Join(s.dir, name)
}

// Exercise the release reader before it can open a site or touch any services.
func TestReleaseUsesOnlyCompleteMatchingRuns(t *testing.T) {
	s := &station{T: t, dir: t.TempDir(), home: t.TempDir()}
	evidence := s.evidence(built.update, built.next)
	cmd := s.command("python3", "-B", "-c", `
from pathlib import Path
import json,sys
from release import candidate, Stop
base=Path(sys.argv[1])
local=base/"local/flows.json"
gates=base/"gates.json"
ui=json.loads(local.read_text())
go=json.loads(gates.read_text())
def check(label, ok):
    try:
        candidate(base)
    except Stop:
        if ok: raise
    else:
        if not ok: raise AssertionError("accepted "+label)
check("local",True)
for key,value in [("scope","selected"),("tests",ui["tests"]*2),("tests",[dict(ui["tests"][0],attempts=["failed","passed"])])]:
    local.write_text(json.dumps({**ui,key:value}))
    check(key,False)
local.write_text(json.dumps(ui))
for key,value in [("scope","part"),("ended",1),("tests",0),("unexpected",["TestSkipped"])]:
    gates.write_text(json.dumps({**go,key:value}))
    check(key,False)
gates.write_text(json.dumps(go))
remote=base/"mbp"
(remote/"report").mkdir(parents=True)
(remote/"report/index.html").write_text("<html>")
other=remote/"flows.json"
other.write_text(json.dumps(ui))
log=base/"mbp.log"
check("missing build",False)
build=(base/"build.log").read_text().replace("  bin/alex","  ../bin/alex")
log.write_text(build)
check("two machines",True)
log.write_text(build.replace("commit=", "commit=bad"))
check("another commit",False)
log.write_text(build.replace("  ../bin/alex", "bad  ../bin/alex"))
check("another binary",False)
log.write_text(build)
other.write_text(json.dumps(dict(ui,tests=[dict(ui["tests"][0],id="two")])))
check("another browser run",False)
`, evidence)
	cmd.Env = append(cmd.Env, "ALEX_HUB=http://127.0.0.1:0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// breaksInPlace passes every check and the trial, then writes to the real
// database and exits instead of serving.
func (s *station) breaksInPlace(program string) string {
	name := "breaks-" + filepath.Base(program)
	s.write(name, fmt.Sprintf(`#!/bin/sh
if [ "$ALEX_HOME" = '%s' ] && [ "$1 $2" = "hub serve" ]; then
	'%s' node pair --name late
	exit 1
fi
exec '%s' "$@"
`, s.home, program, program))
	return filepath.Join(s.dir, name)
}

func (s *station) open(path string) *store.Store {
	s.Helper()
	db, err := store.Open(s.Context(), path)
	if err != nil {
		s.Fatal(err)
	}
	return db
}

// expectLive waits until the Hub runs this commit with its device back.
func (s *station) expectLive(commit string) {
	s.Helper()
	ctx, cancel := context.WithTimeout(s.Context(), time.Minute)
	defer cancel()
	var last string
	for ctx.Err() == nil {
		var got struct {
			Version struct{ Commit string }
			Online  int `json:"nodes_online"`
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, s.url+"/api/v1/status", nil)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			last = err.Error()
		} else {
			err = json.NewDecoder(res.Body).Decode(&got)
			_ = res.Body.Close()
			if err == nil && got.Version.Commit == commit && got.Online >= 1 {
				return
			}
			last = fmt.Sprintf("%+v %v", got, err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	s.Fatalf("station is not running %s: %s", commit[:8], last)
}

// databaseState is what must survive a release that did not happen: structure,
// conversation and a schedule that is still switched on.
func (s *station) databaseState(path string) string {
	s.Helper()
	db, err := store.OpenReadOnly(s.Context(), path)
	if err != nil {
		s.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var state string
	if err := db.Reader().QueryRowContext(s.Context(), `SELECT 'version '||(SELECT value FROM system_state WHERE key='schema_version')
		||' messages '||(SELECT group_concat(content) FROM messages)
		||' schedules '||(SELECT count(*) FROM triggers WHERE enabled=1 AND paused_by_restore=0)
		||' schema '||(SELECT group_concat(sql) FROM (SELECT sql FROM sqlite_master ORDER BY name))`).Scan(&state); err != nil {
		s.Fatal(err)
	}
	return state
}

func (s *station) live() string { return s.databaseState(filepath.Join(s.home, "alex.db")) }

// change edits a database that a newer program may already have upgraded.
func (s *station) change(path, query string, args ...any) {
	s.Helper()
	db := s.raw(path)
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(s.Context(), query, args...); err != nil {
		s.Fatal(err)
	}
}

func (s *station) value(path, query string, args ...any) string {
	s.Helper()
	db := s.raw(path)
	defer func() { _ = db.Close() }()
	var found any
	if err := db.QueryRowContext(s.Context(), query, args...).Scan(&found); err != nil {
		s.Fatal(err)
	}
	return fmt.Sprint(found)
}

func (s *station) raw(path string) *sql.DB {
	s.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?mode=rw&_pragma=busy_timeout(5000)")
	if err != nil {
		s.Fatal(err)
	}
	return db
}

// settled waits until the Hub has noted what it notes once after its start: since
// when it counts failures, and what its first look at the knowledge found.
func (s *station) settled() {
	s.Helper()
	s.eventually("the Hub has noted its start", func() bool {
		return s.value(filepath.Join(s.home, "alex.db"), "SELECT count(*) FROM system_state WHERE key='failures_since' OR key GLOB 'knowledge-patrol-v1:*'") == "2"
	})
}

// contents is every row of the running Hub's database, by table. It leaves out the
// one thing that a Hub with nothing to do writes by itself: when each device was
// last heard, twice a minute.
func (s *station) contents() map[string]string {
	s.Helper()
	db := s.raw(filepath.Join(s.home, "alex.db"))
	defer func() { _ = db.Close() }()
	lines := func(query string) (all []string) {
		rows, err := db.QueryContext(s.Context(), query)
		if err != nil {
			s.Fatalf("%s: %v", query, err)
		}
		defer func() { _ = rows.Close() }()
		columns, _ := rows.Columns()
		row, into := make([]any, len(columns)), make([]any, len(columns))
		for i := range row {
			into[i] = &row[i]
		}
		for rows.Next() {
			if err := rows.Scan(into...); err != nil {
				s.Fatal(err)
			}
			if i := slices.Index(columns, "last_seen_at"); i >= 0 {
				row[i] = ""
			}
			all = append(all, fmt.Sprintf("%q", row))
		}
		return all
	}
	found := map[string]string{"sqlite_master": strings.Join(lines("SELECT * FROM sqlite_master"), "\n")}
	for _, name := range lines("SELECT name FROM sqlite_master WHERE type='table'") {
		name = strings.Trim(name, `[]"`)
		found[name] = strings.Join(lines(`SELECT * FROM "`+name+`"`), "\n")
	}
	return found
}

func differences(before, after map[string]string) (tables []string) {
	for name := range after {
		if before[name] != after[name] {
			tables = append(tables, name)
		}
	}
	return tables
}

// copies lists private files that a refused or finished check left in the records.
func (s *station) copies() (left []string) {
	files, _ := filepath.Glob(filepath.Join(s.records, "[0-9]*", "*"))
	for _, file := range files {
		if filepath.Base(file) != "record.json" {
			left = append(left, file)
		}
	}
	return left
}

func (s *station) calls() string {
	raw, _ := os.ReadFile(filepath.Join(s.services, "calls"))
	return string(raw)
}

// record returns the newest release record.
func (s *station) record() (string, map[string]any) {
	s.Helper()
	files, _ := filepath.Glob(filepath.Join(s.records, "*", "record.json"))
	if len(files) == 0 {
		s.Fatal("no release record")
	}
	raw, err := os.ReadFile(files[len(files)-1])
	if err != nil {
		s.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		s.Fatal(err)
	}
	return filepath.Dir(files[len(files)-1]), got
}

func (s *station) expect(text string, parts ...string) {
	s.Helper()
	for _, part := range parts {
		if !strings.Contains(text, part) {
			s.Errorf("missing %q in\n%s", part, text)
		}
	}
}

func TestReleaseChecksWithoutTouchingTheStation(t *testing.T) {
	s := newStation(t)
	s.settled()
	before, evidence, rows := s.live(), s.evidence(built.newer, built.next), s.contents()
	out, err := s.release("", 30, "--evidence", evidence)
	if err != nil {
		t.Fatal(err)
	}
	if changed := differences(rows, s.contents()); len(changed) != 0 {
		t.Errorf("the check wrote to the database of the running Hub: %v", changed)
	}
	s.change(filepath.Join(s.home, "alex.db"), "INSERT OR IGNORE INTO system_state(key,value) VALUES('release_check','1')")
	if changed := differences(rows, s.contents()); !slices.Equal(changed, []string{"system_state"}) {
		t.Fatalf("something wrote once, and it shows in %v", changed)
	}
	s.expect(out, built.old[:8], built.next[:8], "第 6 版 → 第 7 版", "release_trial", "正式站没有动")
	_, record := s.record()
	trial, _ := record["trial"].(map[string]any)
	counted, _ := trial["rows"].(map[string]any)
	if record["phase"] != "checked" || trial["start_seconds"] == nil || counted["messages"] != 3.0 || fmt.Sprint(trial["schema"]) != "[6 7]" {
		t.Errorf("trial record: %v", record)
	}
	if left := s.copies(); len(left) != 0 {
		t.Errorf("private copy left behind: %v", left)
	}

	unrelated := filepath.Join(s.dir, "unrelated")
	if out, err := exec.Command("go", "build", "-o", unrelated, "-ldflags", "-X github.com/open-alex/alex/internal/version.Commit="+built.foreign, "../cmd/alex").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	out, err = s.release("", 30, "--evidence", s.evidence(unrelated, built.foreign), "apply")
	if err == nil {
		t.Error("candidate without the running commit accepted")
	}
	s.expect(out, "不包含正式站现在的提交")

	tampered := s.evidence(built.update, built.next)
	s.write(filepath.Base(tampered)+"/alex", "#!/bin/sh\nexit 0\n")
	out, err = s.release("", 30, "--evidence", tampered, "apply")
	if err == nil {
		t.Error("candidate that is not the tested build accepted")
	}
	s.expect(out, "和构建记录对不上")

	untested := s.evidence(built.update, built.next)
	s.write(filepath.Base(untested)+"/gates.json", `{"missing":[],"failed":[],"skipped":["TestContinue"],"unexpected":["TestContinue"]}`)
	out, err = s.release("", 30, "--evidence", untested, "apply")
	if err == nil {
		t.Error("candidate with a test left out accepted")
	}
	s.expect(out, "Go 用例没有全部通过")

	s.write("never-starts", fmt.Sprintf("#!/bin/sh\n[ \"$1 $2\" = 'hub serve' ] && { echo 端口配置损坏 >&2; exit 1; }\nexec '%s' \"$@\"\n", built.update))
	out, err = s.release("", 30, "--evidence", s.evidence(filepath.Join(s.dir, "never-starts"), built.next), "apply")
	if err == nil {
		t.Error("candidate that fails its trial accepted")
	}
	s.expect(out, "试装", "端口配置损坏")

	if calls := s.calls(); calls != "" {
		t.Errorf("services were touched:\n%s", calls)
	}
	if s.live() != before {
		t.Error("database changed")
	}
	s.expectLive(built.old)
}

// A Hub with nothing to do and no device hardly writes. So any write to its
// database during the check shows, also one that leaves everything as it was.
func TestReleaseCheckWritesNothing(t *testing.T) {
	s := newStation(t)
	path := filepath.Join(s.home, "alex.db")
	pid, err := strconv.Atoi(strings.TrimSpace(s.read("services/" + label + "node.pid")))
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	s.settled()
	s.eventually("the device is gone", func() bool { return s.value(path, "SELECT count(*) FROM nodes WHERE status='online'") == "0" })
	db := s.raw(path)
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	// This changes when any other connection has written.
	version := func() (n int) {
		if err := db.QueryRowContext(t.Context(), "PRAGMA data_version").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	// The running Hub is another connection as well, and now and then writes
	// something of its own. A check that writes does so every time.
	quiet := false
	for try := 0; try < 3 && !quiet; try++ {
		before := version()
		if out, err := s.release("", 30, "--evidence", s.evidence(built.newer, built.next)); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		quiet = version() == before
	}
	if !quiet {
		t.Error("the check wrote to the database of the running Hub")
	}
	for _, write := range []string{
		"INSERT OR REPLACE INTO system_state SELECT * FROM system_state WHERE key='schema_version'",
		"UPDATE nodes SET last_seen_at='2026-01-01T00:00:00Z'",
	} {
		before := version()
		if s.change(path, write); version() == before {
			t.Fatalf("this does not show: %s", write)
		}
	}

	// SQLite leaves the file alone when a row is given the values it has. That does
	// not show in it, but it is refused where nothing may be written.
	files := []string{path, path + "-wal"}
	allow := func(mode os.FileMode) {
		for _, file := range files {
			if err := os.Chmod(file, mode); err != nil {
				t.Fatal(err)
			}
		}
	}
	allow(0o400)
	t.Cleanup(func() { allow(0o600) })
	if out, err := s.release("", 30, "--evidence", s.evidence(built.newer, built.next)); err != nil {
		t.Errorf("the check needs to write: %v\n%s", err, out)
	}
	other := s.raw(path)
	defer func() { _ = other.Close() }()
	if _, err := other.ExecContext(t.Context(), "UPDATE nodes SET last_seen_at=last_seen_at"); err == nil {
		t.Fatal("the same values can be written, so this would not show")
	}
}

func TestReleaseBadVersionStaysAndTheFixFollows(t *testing.T) {
	s := newStation(t)
	// The SQLite that macOS ships opens databases differently from the one in Homebrew's Python.
	if system := "/usr/bin/python3"; runtime.GOOS == "darwin" {
		s.python = system
	}
	s.write("fake/cp", "#!/bin/sh\necho \"$1 $3\" >>\"$(dirname \"$0\")/copied\"\nexec /bin/cp \"$@\"\n")
	before := s.live()
	out, err := s.release("", 5, "--evidence", s.evidence(s.breaksInPlace(built.update), built.next), "apply")
	if err == nil {
		t.Fatal("broken release reported as done")
	}
	s.expect(out, "没有换成", "没有退回旧版", "正式站停着也能换")
	folder, record := s.record()
	if record["phase"] != "failed" || s.databaseState(filepath.Join(folder, "original", "alex.db")) != before {
		t.Errorf("the database from before the release was not kept: %v", record)
	}
	if copied := s.read("fake/copied"); runtime.GOOS == "darwin" && !strings.Contains(copied, "-c "+filepath.Join(folder, "original", ".alex.db.release")) {
		t.Errorf("the kept database is a second copy, not a clone: %s", copied)
	}
	if installed, _ := exec.Command("cmp", s.program, filepath.Join(folder, "alex.new")).CombinedOutput(); len(installed) != 0 {
		t.Errorf("the program was put back: %s", installed)
	}

	// The station is down. The fix goes on top and keeps what was written meanwhile.
	if out, err = s.release("", 30, "--evidence", s.evidence(built.newer, built.next), "apply"); err != nil {
		t.Fatal(err)
	}
	s.expect(out, "正式站现在没有响应", "已换到 "+built.next[:8])
	s.expectLive(built.next)
	if late := s.value(filepath.Join(s.home, "alex.db"), "SELECT count(*) FROM nodes WHERE name = 'late'"); late != "1" {
		t.Error("what the broken version wrote is lost")
	}
	calls := s.calls()
	if out, err = s.release("", 30, "--evidence", s.evidence(built.newer, built.next), "apply"); err != nil || s.calls() != calls {
		t.Errorf("the same version restarted the station: %v", err)
	}
	s.expect(out, "不用换")
}

// Whatever kills the script, running the same command again finishes the job.
func TestReleaseFinishesAfterBeingKilled(t *testing.T) {
	for _, kill := range []string{"bootout node 1", "bootout hub 1", "bootstrap hub 1", "bootstrap node 1"} {
		t.Run(kill, func(t *testing.T) {
			s := newStation(t)
			evidence := s.evidence(built.newer, built.next)
			if _, err := s.release(kill, 30, "--evidence", evidence, "apply"); err == nil {
				t.Fatal("the script was not killed")
			}
			if kill != "bootstrap node 1" { // that one had only not noted that it was done
				calls := s.calls()
				out, err := s.release("", 30, "--evidence", evidence)
				if err != nil || s.calls() != calls || strings.Contains(out, "正式站没有动") {
					t.Errorf("a look touched the services (%v), or hides that the station is halfway: %v", s.calls() != calls, err)
				}
				s.expect(out, "只做了检查和试装", "上一次换到一半就断了", "加 apply", "接着换完")
			}
			if _, err := s.release("", 30, "--evidence", evidence, "apply"); err != nil {
				t.Fatal(err)
			}
			s.expectLive(built.next)
			if messages := s.value(filepath.Join(s.home, "alex.db"), "SELECT count(*) FROM messages"); messages != "3" {
				t.Errorf("%s messages left", messages)
			}
		})
	}
}

// By the time the same command runs again the commit may have failed its checks.
// It is not taken then, and the station does not stay down for that either.
func TestReleaseComesBackFromBeingKilledWithoutWhatFailed(t *testing.T) {
	for _, tc := range []struct {
		kill, fails string
		running     string // which one the script had put in place
	}{
		{"bootout node 1", "GitHub", built.old},
		{"bootout hub 1", "GitHub", built.old},
		{"bootout hub 1", "Linux", built.old},
		{"bootout hub 1", "GitHub, and its name takes a while to go", built.old},
		{"bootout hub 1", "GitHub, and somebody presses Ctrl-C again", built.old},
		{"bootout hub 1", "GitHub, its name takes a while to go, and somebody presses Ctrl-C again", built.old},
		{"bootout hub 1", "GitHub, and the window closes right then", built.old},
		{"bootout hub 1", "Ctrl-C", built.old},
		{"bootout hub 1", "disk", built.old},
		{"bootstrap hub 1", "GitHub", built.next},
		{"bootstrap node 1", "GitHub", built.next},
	} {
		t.Run(tc.kill+" "+tc.fails, func(t *testing.T) {
			s := newStation(t)
			evidence := s.evidence(built.newer, built.next)
			if strings.Contains(tc.fails, "takes a while") { // the script sees it as running and goes on to the device
				s.write("fake/launchctl", strings.Replace(fakeLaunchctl, "sleep 0.3\n", `[ "${name##*.}" = node ] || until grep -q "bootstrap node" calls || [ ! -e calls ]; do sleep 0.1; done`+"\n", 1))
			}
			if _, err := s.release(tc.kill, 30, "--evidence", evidence, "apply"); err == nil {
				t.Fatal("the script was not killed")
			}
			complete := tc.kill == "bootstrap node 1"
			if complete { // it had only not noted that it was done
				s.expectLive(tc.running)
			}
			says := "GitHub 上的检查没有通过"
			switch tc.fails {
			case "disk":
				says = "磁盘剩余空间不够"
				s.write("python/sitecustomize.py", "import shutil\nshutil.disk_usage = lambda path: shutil._ntuple_diskusage(0, 0, 0)\n")
			case "GitHub, and the window closes right then": // the first thing it does then is ask the program for its version
				s.onGitHub("completed", "failure")
				s.write("fake/gh", strings.Replace(fakeGitHub, "[ -s ", `[ "$2" = view ] && touch "$FAKE_SERVICES/told"`+"\n[ -s ", 1))
				s.asksInTheMiddle(`rm "$FAKE_SERVICES/told"`)
			case "Ctrl-C":
				says = "收到信号 2"
				s.write("fake/gh", "#!/bin/sh\n\"$FAKE_SIGNALS\" $PPID INT 8\nsleep 5\n")
			case "Linux":
				says = "本机的 Linux 容器里没有通过"
				s.write(filepath.Join(filepath.Base(evidence), "linux/result.json"), fmt.Sprintf(`{"result":"failed","reason":"Go 用例没有全部通过","commit":%q}`, built.next))
			default:
				s.onGitHub("completed", "failure")
			}
			installed := s.read("bin/alex")

			// A look only says so.
			out, _ := s.release("", 30, "--evidence", evidence)
			if !complete {
				s.expect(out, "上一次换到一半就断了", "加 apply")
			}
			if !complete && tc.fails != "disk" { // it only counts for a switch
				s.expect(out, says)
			}
			if strings.Contains(tc.fails, "presses Ctrl-C") {
				s.interrupt = "bootstrap hub 1"
			}
			out, err := s.release("", 30, "--evidence", evidence, "apply")
			if err == nil {
				t.Error("reported as done")
			}
			s.expect(out, says)
			s.expectLive(tc.running)
			if s.read("bin/alex") != installed {
				t.Error("another program was put in place")
			}
			if complete {
				s.expect(out, "正式站已经换好，带着这个问题在运行")
			} else {
				which := map[string]string{built.old: "还是换之前的那一版", built.next: "就是要换的那一版"}[tc.running]
				s.expect(out, "上一次换到一半就断了", "已经拉起来", "运行的是 "+tc.running[:8]+"，"+which)
			}
			if strings.Contains(out, "正式站没有动") {
				t.Error("says that nothing was done to the station")
			}
			if messages := s.value(filepath.Join(s.home, "alex.db"), "SELECT count(*) FROM messages"); messages != "3" {
				t.Errorf("%s messages left", messages)
			}

			// That was it. From now on there is nothing half done.
			if _, record := s.record(); record["phase"] == "switching" {
				t.Error("the record still says halfway")
			}
			calls := s.calls()
			if out, err = s.release("", 30, "--evidence", evidence, "apply"); err == nil || strings.Contains(out, "换到一半") || s.calls() != calls {
				t.Errorf("%v, and the services were touched again: %v", err, s.calls() != calls)
			}
			if s.expect(out, says); !complete && tc.running == built.old {
				s.expect(out, "正式站没有动")
			}
			s.expectLive(tc.running)
		})
	}
}

// Somebody may have started it by hand meanwhile. Then nothing is left to do for it.
func TestReleaseLeavesAStationAloneThatCameBackByHand(t *testing.T) {
	s := newStation(t)
	evidence := s.evidence(built.update, built.next)
	if _, err := s.release("bootout hub 1", 30, "--evidence", evidence, "apply"); err == nil {
		t.Fatal("the script was not killed")
	}
	s.eventually("the Hub is down", func() bool { _, err := os.Stat(filepath.Join(s.services, label+"hub.pid")); return err != nil })
	for _, name := range []string{"hub", "node"} {
		s.must("launchctl", "bootstrap", "gui/0", filepath.Join(s.dir, "agents", label+name+".plist"))
	}
	s.expectLive(built.old)
	s.onGitHub("completed", "failure")
	calls := s.calls()
	out, err := s.release("", 30, "--evidence", evidence, "apply")
	if err == nil || s.calls() != calls || strings.Contains(out, "换到一半") {
		t.Errorf("%v, and the services were touched: %v", err, s.calls() != calls)
	}
	s.expect(out, "正式站没有动，运行的是 "+built.old[:8])
	if _, record := s.record(); record["phase"] == "switching" {
		t.Error("the record still says halfway")
	}

	// Nothing is half done any more. Whoever stops it by hand now has a reason.
	for _, name := range []string{"node", "hub"} {
		s.must("launchctl", "bootout", "gui/0/"+label+name)
		s.eventually(name+" is down", func() bool { _, err := os.Stat(filepath.Join(s.services, label+name+".pid")); return err != nil })
	}
	calls = s.calls()
	if out, err = s.release("", 30, "--evidence", evidence, "apply"); err == nil || s.calls() != calls {
		t.Errorf("%v, and what somebody stopped was started: %v", err, s.calls() != calls)
	}
	s.expect(out, "正式站没有动，现在不正常：Hub 没有响应")
}

// It is back only once its device is. Until then it stays halfway, and the next run tries again.
func TestReleaseWaitsForTheDeviceToComeBack(t *testing.T) {
	s := newStation(t)
	evidence := s.evidence(built.update, built.next)
	right := s.read("agents/" + label + "node.plist")
	s.agent("node", s.home, s.program, "node", "up", "--name", "workstation", "--harnesses", "fake", "--hub-url", "http://127.0.0.1:9")
	s.interrupt = "bootout hub 1"
	out, err := s.release("", 5, "--evidence", evidence, "apply")
	if err == nil {
		t.Fatal("the script was not interrupted")
	}
	s.expect(out, "换到一半断了", "新程序还没放上去", "还没有完全恢复", "设备 workstation 没有连回来")
	if _, record := s.record(); record["phase"] != "switching" {
		t.Errorf("interrupted, the device is away, and the record says %v", record["phase"])
	}
	s.interrupt = ""
	s.onGitHub("completed", "failure")
	if out, err = s.release("", 5, "--evidence", evidence, "apply"); err == nil {
		t.Error("reported as done")
	}
	s.expect(out, "GitHub 上的检查没有通过", "还没有完全恢复", "设备 workstation 没有连回来")
	if _, record := s.record(); record["phase"] != "switching" {
		t.Errorf("the device is away, and the record says %v", record["phase"])
	}
	s.must("launchctl", "bootout", "gui/0/"+label+"node")
	s.eventually("the device is down", func() bool { _, err := os.Stat(filepath.Join(s.services, label+"node.pid")); return err != nil })
	s.write("agents/"+label+"node.plist", right)
	out, _ = s.release("", 30, "--evidence", evidence, "apply")
	s.expect(out, "正式站已经拉起来", "运行的是 "+built.old[:8])
	s.expectLive(built.old)
}

// Without the record nobody knows how far the last release got. That must not keep
// the station down, and it takes one step to go on.
func TestReleaseWithARecordThatCannotBeRead(t *testing.T) {
	for name, spoiled := range map[string]string{"cut off": `{"phase": "swit`, "of another shape": `["switching"]`} {
		for _, down := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, down %v", name, down), func(t *testing.T) {
				s := newStation(t)
				evidence := s.evidence(built.update, built.next)
				if down {
					if _, err := s.release("bootout hub 1", 30, "--evidence", evidence, "apply"); err == nil {
						t.Fatal("the script was not killed")
					}
					s.eventually("the Hub is down", func() bool { _, err := os.Stat(filepath.Join(s.services, label+"hub.pid")); return err != nil })
				} else if _, err := s.release("", 30, "--evidence", evidence); err != nil {
					t.Fatal(err)
				}
				folder, _ := s.record()
				s.write(filepath.Join("records", filepath.Base(folder), "record.json"), spoiled)

				calls := s.calls()
				out, err := s.release("", 30, "--evidence", evidence)
				if err == nil || s.calls() != calls {
					t.Errorf("%v, and a look touched the services: %v", err, s.calls() != calls)
				}
				help := []string{filepath.Join(folder, "record.json"), "坏了", "把文件夹 " + folder + " 整个移到", "先别删"}
				s.expect(out, help...)
				if down {
					s.expect(out, "不知道上一次换到了哪里，正式站停在半路，现在不正常", "加 apply")
				} else {
					s.expect(out, "正式站没有动，运行的是 "+built.old[:8])
				}

				if out, err = s.release("", 30, "--evidence", evidence, "apply"); err == nil {
					t.Error("switched without knowing how far the last one got")
				}
				s.expect(out, help...)
				if down {
					s.expect(out, "正式站已经拉起来，运行的是 "+built.old[:8])
				} else {
					s.expect(out, "正式站没有动，运行的是 "+built.old[:8])
				}
				s.expectLive(built.old)
				if (s.calls() != calls) != down {
					t.Errorf("down %v, and the services were touched: %v", down, s.calls() != calls)
				}

				if err := os.Rename(folder, filepath.Join(s.dir, "set-aside")); err != nil {
					t.Fatal(err)
				}
				if _, err := s.release("", 30, "--evidence", evidence, "apply"); err != nil {
					t.Fatal(err)
				}
				s.expectLive(built.next)
			})
		}
	}
}

// A folder for the records that cannot be written keeps it from switching, not from
// telling how the station is and bringing it back.
func TestReleaseWithoutAPlaceForItsRecords(t *testing.T) {
	s := newStation(t)
	evidence := s.evidence(built.update, built.next)
	s.write("records", "somebody's notes")
	out, err := s.release("", 30, "--evidence", evidence, "apply")
	if err == nil {
		t.Error("switched without a record")
	}
	s.expect(out, "记录目录写不进去", s.records, "正式站没有动，运行的是 "+built.old[:8])
	if err := os.Remove(s.records); err != nil {
		t.Fatal(err)
	}

	if _, err := s.release("bootout hub 1", 30, "--evidence", evidence, "apply"); err == nil {
		t.Fatal("the script was not killed")
	}
	folder, _ := s.record()
	for _, one := range []string{folder, s.records} {
		if err := os.Chmod(one, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(one, 0o700) })
	}
	if out, err = s.release("", 30, "--evidence", evidence, "apply"); err == nil {
		t.Error("switched without a record")
	}
	s.expect(out, "记录目录写不进去", s.records, "正式站已经拉起来，运行的是 "+built.old[:8])
	s.expectLive(built.old)
}

// How long a service takes that was told to stop. The Hub goes on answering while
// it tells Feishu its last words, so it looks well until the moment it is gone.
const (
	goneAtOnce    = ""
	answersFirst  = `kill "$pid"` + "\n"
	registeredYet = "sleep 0.3\n"
)

func (s *station) stopsSlowly(where string, seconds int) {
	s.Helper()
	if where != goneAtOnce {
		s.write("fake/launchctl", strings.Replace(fakeLaunchctl, "\t\t\t"+where, fmt.Sprintf("\t\t\tsleep %d\n\t\t\t", seconds)+where, 1))
	}
}

// Ctrl-C reaches the whole process group, and launchd has taken the order by then.
// The station must not stay down, however long a service takes to go.
func TestReleaseInterruptedLeavesTheStationUp(t *testing.T) {
	const kept, taken = "还是换之前的那一版", "就是要换的那一版"
	for _, tc := range []struct {
		at, with, slow string
		wait, seconds  int // what the site allows for coming up, and how long a stop takes
		running, which string
	}{
		{"before bootout hub 1", "INT", goneAtOnce, 30, 0, built.old, kept},
		{"bootout node 1", "INT", answersFirst, 30, 4, built.old, kept},
		{"bootout node 1", "HUP", registeredYet, 30, 4, built.old, kept},
		{"bootout hub 1", "INT", goneAtOnce, 30, 0, built.old, kept},
		{"bootout hub 1", "INT", answersFirst, 30, 4, built.old, kept},
		{"bootout hub 1", "TERM", registeredYet, 5, 12, built.old, kept},
		{"bootstrap hub 1", "INT", goneAtOnce, 30, 0, built.next, taken},
		{"bootstrap node 1", "HUP", goneAtOnce, 30, 0, built.next, taken},
	} {
		t.Run(tc.at+" "+tc.with+" "+strings.TrimSpace(tc.slow), func(t *testing.T) {
			s := newStation(t)
			s.interrupt, s.with = tc.at, tc.with
			s.stopsSlowly(tc.slow, tc.seconds)
			evidence := s.evidence(built.newer, built.next)
			out, err := s.release("", tc.wait, "--evidence", evidence, "apply")
			if err == nil {
				t.Fatal("the script was not interrupted")
			}
			s.expect(out, "换到一半断了：收到信号", "运行的是 "+tc.running[:8])
			if strings.Contains(s.calls(), "bootstrap") {
				s.expect(out, "正式站已经拉起来", tc.which)
			} else {
				s.expect(out, "正式站没有动")
			}
			time.Sleep(time.Duration(tc.seconds+1) * time.Second) // whatever was on its way down is down by now
			s.expectLive(tc.running)
			if _, record := s.record(); record["phase"] != "failed" {
				t.Errorf("the station is up, and the record says %v", record["phase"])
			}
			s.interrupt = ""
			if _, err := s.release("", 30, "--evidence", evidence, "apply"); err != nil {
				t.Fatal(err)
			}
			s.expectLive(built.next)
		})
	}
}

func TestReleaseWaitsForWork(t *testing.T) {
	s := newStation(t)
	evidence := s.evidence(built.update, built.next)
	s.change(filepath.Join(s.home, "alex.db"), "INSERT INTO approvals(id,session_id,thread_id,node_id,kind,expires_at,created_at) VALUES('apr_1','s','t','n','command','2999-01-01T00:00:00Z',?)", time.Now().UTC().Format(time.RFC3339Nano))
	out, err := s.release("", 30, "--evidence", evidence, "apply")
	if err == nil {
		t.Error("switched while an approval was waiting")
	}
	s.expect(out, "还有 1 件事", "--interrupt")
	// Its own conversation counts as work, and waiting for that would never end.
	if out, err = s.releaseFromInside("--evidence", evidence, "apply"); err == nil {
		t.Error("switched from a conversation of the station itself")
	}
	s.expect(out, "自己的对话")
	if left := s.copies(); len(left) != 0 {
		t.Errorf("private copies of refused releases left behind: %v", left)
	}
	if calls := s.calls(); calls != "" {
		t.Errorf("services were touched:\n%s", calls)
	}
	s.expectLive(built.old)
	if _, err = s.release("", 30, "--evidence", evidence, "--interrupt", "apply"); err != nil {
		t.Fatal(err)
	}
	s.expectLive(built.next)
}

// The device runs what Alex works on, so leaving it up leaves the work going.
func TestReleaseKeepsTasksRunning(t *testing.T) {
	s := newStation(t)
	s.change(filepath.Join(s.home, "alex.db"), "INSERT INTO approvals(id,session_id,thread_id,node_id,kind,expires_at,created_at) VALUES('apr_1','s','t','n','command','2999-01-01T00:00:00Z',?)", time.Now().UTC().Format(time.RFC3339Nano))
	out, err := s.release("", 30, "--evidence", s.evidence(built.update, built.next), "--keep-tasks", "apply")
	if err != nil {
		t.Fatal(err, out)
	}
	s.expect(out, "没有重启，任务没有打断")
	if calls := s.calls(); !strings.Contains(calls, "bootout hub") || strings.Contains(calls, "node") {
		t.Errorf("only the Hub was to be restarted:\n%s", calls)
	}
	s.expectLive(built.next)
}

// A suggestion of the nightly check waits for days and outlives a restart.
func TestReleaseIsNotHeldUpByASuggestion(t *testing.T) {
	s := newStation(t)
	s.change(filepath.Join(s.home, "alex.db"), "INSERT INTO approvals(id,session_id,thread_id,node_id,kind,expires_at,created_at) VALUES('apr_1','','','','rsi_proposal','2999-01-01T00:00:00Z',?)", time.Now().UTC().Format(time.RFC3339Nano))
	if _, err := s.release("", 30, "--evidence", s.evidence(built.update, built.next), "apply"); err != nil {
		t.Fatal(err)
	}
	s.expectLive(built.next)
}

// A service that does not say where its data is follows the default of the
// program, and a new program would open an empty database there.
func TestReleaseRefusesAServiceWithAnotherHome(t *testing.T) {
	s := newStation(t)
	s.agent("node", "", s.program, "node", "up", "--name", "workstation", "--harnesses", "fake", "--hub-url", s.url)
	out, err := s.release("", 30, "--evidence", s.evidence(built.update, built.next), "apply")
	if err == nil {
		t.Error("switched to a program that would look for its data elsewhere")
	}
	s.expect(out, label+"node", "ALEX_HOME", s.home, "正式站没有动")
	if calls := s.calls(); calls != "" {
		t.Errorf("services were touched:\n%s", calls)
	}
	s.expectLive(built.old)

	// Nor does the station come back that way after a switch that broke off.
	elsewhere := s.read("agents/" + label + "node.plist")
	s.agent("node", s.home, s.program, "node", "up", "--name", "workstation", "--harnesses", "fake", "--hub-url", s.url)
	fixed := s.read("agents/" + label + "node.plist")
	if _, err := s.release("bootout hub 1", 30, "--evidence", s.evidence(built.update, built.next), "apply"); err == nil {
		t.Fatal("the script was not killed")
	}
	s.write("agents/"+label+"node.plist", elsewhere)
	out, _ = s.release("", 30, "--evidence", s.evidence(built.update, built.next), "apply")
	s.expect(out, "还没有完全恢复", label+"node", "ALEX_HOME")
	if strings.Contains(s.calls(), "bootstrap") {
		t.Error("started what would look for its data elsewhere")
	}
	s.write("agents/"+label+"node.plist", fixed)
	if _, err := s.release("", 30, "--evidence", s.evidence(built.update, built.next), "apply"); err != nil {
		t.Error(err)
	}
	s.expectLive(built.next)
}

// Neither a full disk nor a second Ctrl-C may keep the station down.
func TestReleaseBringsTheStationUpBeforeAnythingElse(t *testing.T) {
	s := newStation(t)
	// The database copy cannot be made, and neither can the note about it.
	s.write("fake/launchctl", strings.Replace(fakeLaunchctl, "case $1 in", `[ "$1 ${name##*.}" = "bootout hub" ] && chmod 500 "$FAKE_RECORDS"/*/
[ "$1 ${name##*.}" = "bootstrap hub" ] && { kill -s INT $PPID; sleep 0.3; }
case $1 in`, 1))
	t.Cleanup(func() {
		folders, _ := filepath.Glob(filepath.Join(s.records, "[0-9]*"))
		for _, folder := range folders {
			_ = os.Chmod(folder, 0o700)
		}
	})
	out, err := s.release("", 30, "--evidence", s.evidence(built.update, built.next), "apply")
	if err == nil {
		t.Fatal("reported as done")
	}
	s.expect(out, "没有换成")
	s.expectLive(built.old)
}

func TestReleaseUpdatesTheOtherDevice(t *testing.T) {
	s := newStation(t)
	program, service := filepath.Join(s.dir, "laptop", "alex"), label+"laptop"
	old, err := os.ReadFile(built.hub)
	if err != nil {
		t.Fatal(err)
	}
	s.write("laptop/alex", string(old))
	s.agent("laptop", s.home, program, "node", "up", "--name", "laptop", "--harnesses", "fake", "--hub-url", s.url)
	s.must(s.program, "node", "pair", "--name", "laptop")
	s.must("launchctl", "bootstrap", "gui/0", filepath.Join(s.dir, "agents", service+".plist"))
	s.eventually("the laptop connects", func() bool { return s.programs()["laptop"] == built.old })
	s.remotes = []map[string]string{{"name": "laptop", "ssh": "laptop", "program": program, "service": service}}
	evidence := s.evidence(built.update, built.next)

	// A closed laptop does not hold up the station. The next run updates only the laptop.
	online := s.read("fake/ssh")
	s.write("fake/ssh", "#!/bin/sh\necho 'Operation timed out' >&2\nexit 255\n")
	out, err := s.release("", 30, "--evidence", evidence, "apply")
	if err == nil {
		t.Error("a device that was not updated is reported as done")
	}
	s.expect(out, "已换到 "+built.next[:8], "laptop 没有更新", "Operation timed out")
	s.expectLive(built.next)
	// One that went to sleep keeps the connection and never answers. It does not
	// keep the outcome on GitHub from being looked at either.
	s.write("fake/ssh", "#!/bin/sh\nexec sleep 60\n")
	s.write("github-first", githubPending)
	s.onGitHub("completed", "failure")
	if out, err = s.release("", 30, "--evidence", evidence, "apply"); err == nil {
		t.Error("a sleeping device is reported as done")
	}
	s.expect(out, "laptop 没有更新", "没有回音", "GitHub 上的检查没有通过", "TestOnLinux")
	s.write("fake/ssh", online)
	// The station has it already. It goes no further.
	if out, err = s.release("", 30, "--evidence", evidence, "apply"); err == nil || s.programs()["laptop"] != built.old {
		t.Error("the laptop got what is known to fail on GitHub")
	}
	s.expect(out, "其他设备不更新", "GitHub 上的检查没有通过")
	s.onGitHub("completed", "success")
	// Without this line the new program would not find who this device is.
	agent := s.read("agents/" + service + ".plist")
	s.agent("laptop", "", program)
	if out, err = s.release("", 30, "--evidence", evidence, "apply"); err == nil || s.programs()["laptop"] != built.old {
		t.Error("the laptop got a program that looks for its data elsewhere")
	}
	s.expect(out, "laptop 没有更新", "ALEX_HOME")
	s.write("agents/"+service+".plist", agent)
	calls := strings.Count(s.calls(), "bootout hub")
	if out, err = s.release("", 30, "--evidence", evidence, "apply"); err != nil {
		t.Fatal(err)
	}
	s.expect(out, "laptop：已更新到 "+built.next[:8])
	if strings.Count(s.calls(), "bootout hub") != calls {
		t.Error("the station restarted again")
	}
	if got := s.programs()["laptop"]; got != built.next {
		t.Errorf("laptop runs %s", got)
	}
	if out, err = s.release("", 30, "--evidence", evidence, "apply"); err != nil {
		t.Fatal(err)
	}
	s.expect(out, "laptop：已经是 "+built.next[:8])
}

// The devices page can only give a device a program built from the commit the
// station runs. A regression that kept its candidate built the other platforms too.
// The release puts them where the Hub looks, and only the ones that really are this commit.
func TestReleasePutsProgramsOfOtherPlatformsWhereTheStationLooks(t *testing.T) {
	s := newStation(t)
	s.write("home/releases/alex-linux-amd64", "previous linux program")
	evidence := s.evidence(built.update, built.next)
	releases := filepath.Join(filepath.Base(evidence), "releases")
	s.write(filepath.Join(releases, "alex-linux-amd64"), "linux program of "+built.next)
	s.write(filepath.Join(releases, "alex-linux-arm64"), "linux program of "+built.old) // left over from an earlier candidate
	s.write(filepath.Join(releases, "notes.txt"), built.next)
	if err := os.Symlink(filepath.Join(s.dir, releases, "alex-linux-amd64"), filepath.Join(s.dir, releases, "alex-darwin-amd64")); err != nil {
		t.Fatal(err)
	}

	out, err := s.release("", 30, "--evidence", evidence, "apply")
	if err == nil {
		t.Error("a program of another commit was handed to the devices page without a word")
	}
	s.expect(out, "已换到 "+built.next[:8], "alex-linux-amd64 已放进", "没有备好设备安装包",
		"alex-linux-arm64 不是 "+built.next[:8]+" 造的", "alex-darwin-amd64 不是普通文件")
	placed := filepath.Join(s.home, "releases")
	if got := s.read("home/releases/alex-linux-amd64"); got != "linux program of "+built.next {
		t.Errorf("placed %q", got)
	}
	info, err := os.Stat(filepath.Join(placed, "alex-linux-amd64"))
	if err != nil || info.Mode().Perm()&0o022 != 0 {
		t.Errorf("the Hub does not take a program others can write: %v %v", info, err)
	}
	if dir, err := os.Stat(placed); err != nil || dir.Mode().Perm()&0o077 != 0 {
		t.Errorf("the folder of the programs is not private: %v %v", dir, err)
	}
	for _, name := range []string{"alex-linux-arm64", "alex-darwin-amd64", "notes.txt"} {
		if _, err := os.Lstat(filepath.Join(placed, name)); err == nil {
			t.Errorf("%s was placed", name)
		}
	}

	// Mended, the same command brings the rest. What is there stays whole while it is replaced.
	s.write(filepath.Join(releases, "alex-linux-arm64"), "linux arm program of "+built.next)
	if err := os.Remove(filepath.Join(s.dir, releases, "alex-darwin-amd64")); err != nil {
		t.Fatal(err)
	}
	if out, err = s.release("", 30, "--evidence", evidence, "apply"); err != nil {
		t.Fatal(out, err)
	}
	s.expect(out, "alex-linux-amd64、alex-linux-arm64 已放进")
	if got := s.read("home/releases/alex-linux-amd64.previous"); got != "previous linux program" {
		t.Errorf("retry lost delta base: %q", got)
	}
	if got := s.read("home/releases/alex-linux-amd64.base-" + built.next); got != "linux program of "+built.next {
		t.Errorf("release not retained for a later upgrade: %q", got)
	}
	if got := s.read("home/releases/alex-linux-arm64"); got != "linux arm program of "+built.next {
		t.Errorf("placed %q", got)
	}

	// Evidence from before the programs were kept is no reason to fail: the station is already switched.
	if err := os.RemoveAll(filepath.Join(s.dir, releases)); err != nil {
		t.Fatal(err)
	}
	if out, err = s.release("", 30, "--evidence", evidence, "apply"); err != nil {
		t.Fatal(out, err)
	}
	s.expect(out, "证据目录里没有其他平台的程序", "ALEX_KEEP_TEST_BUILD=1")
	if got := s.read("home/releases/alex-linux-amd64"); got != "linux program of "+built.next {
		t.Errorf("what was placed is gone: %q", got)
	}
}

// macOS remembers which folders a program may open by what its signature asks for.
// Two releases that ask for the same thing are one program to it, so the owner is not asked again.
func TestReleaseSignsMacProgramsAsOne(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("only on darwin: a Mac signs programs")
	}
	s := newStation(t)
	s.signing = filepath.Join(s.dir, "signing")
	s.must("bash", "new-signing.sh", s.signing)
	asks := func(path string) string {
		out, err := exec.Command("codesign", "--display", "-r-", path).CombinedOutput()
		_, asked, found := strings.Cut(string(out), "designated => ")
		if err != nil || !found {
			t.Fatalf("%s: %v\n%s", path, err, out)
		}
		if out, err = exec.Command("codesign", "--verify", "--strict", path).CombinedOutput(); err != nil {
			t.Errorf("%s is not validly signed: %v\n%s", path, err, out)
		}
		return strings.TrimSpace(asked)
	}
	other := map[string]string{"arm64": "alex-darwin-amd64", "amd64": "alex-darwin-arm64"}[runtime.GOARCH]
	for _, one := range []string{built.update, built.newer} {
		if strings.Contains(asks(one), "identifier") {
			t.Fatal("the programs are signed before the release")
		}
	}
	// What the devices page hands out for the other kind of Mac is signed, too. A program for Linux stays as it is.
	evidence := s.evidence(built.update, built.next)
	pack := func(evidence, program string) {
		body, err := os.ReadFile(program)
		if err != nil {
			t.Fatal(err)
		}
		s.write(filepath.Join(filepath.Base(evidence), "releases", other), string(body))
		s.write(filepath.Join(filepath.Base(evidence), "releases", "alex-linux-amd64"), "linux program of "+built.next)
	}
	pack(evidence, built.update)
	placed := filepath.Join(s.home, "releases", other)

	// A key that cannot be used stops the release before the station is touched.
	password := s.read("signing/unlock")
	s.write("signing/unlock", "wrong")
	s.must("security", "lock-keychain", filepath.Join(s.signing, "alex-signing.keychain-db"))
	before := s.calls()
	out, err := s.release("", 30, "--evidence", evidence, "apply")
	if err == nil || s.calls() != before {
		t.Error("released without a signature")
	}
	s.expect(out, "没有签好名", "正式站没有动")
	s.expectLive(built.old)
	s.write("signing/unlock", password)

	if out, err = s.release("", 30, "--evidence", evidence, "apply"); err != nil {
		t.Fatal(out, err)
	}
	s.expectLive(built.next)
	first := asks(s.program)
	if !strings.HasPrefix(first, `identifier "io.github.open-alex.alex" and certificate leaf = H"`) || asks(placed) != first {
		t.Errorf("signed as %q and %q", first, asks(placed))
	}
	if got := s.read("home/releases/alex-linux-amd64"); got != "linux program of "+built.next {
		t.Errorf("the Linux program was changed: %q", got)
	}

	// Signed once more, the bytes differ and the program does not: nothing is restarted, and the way back stays.
	s.write("home/releases/"+other+".previous", "the one before")
	if err := os.RemoveAll(filepath.Join(evidence, "signed")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second) // the signature holds the time in seconds
	before = s.calls()
	if out, err = s.release("", 30, "--evidence", evidence, "apply"); err != nil || s.calls() != before {
		t.Errorf("the same program was put in place again: %v", err)
	}
	s.expect(out, "不用换")
	if got := s.read("home/releases/" + other + ".previous"); got != "the one before" {
		t.Error("the same program took the place of the previous one")
	}

	// The next release is another program and asks for the same.
	next := s.evidence(built.newer, built.next)
	pack(next, built.newer)
	if out, err = s.release("", 30, "--evidence", next, "apply"); err != nil {
		t.Fatal(out, err)
	}
	if s.calls() == before {
		t.Error("the next release was not put in place")
	}
	if asks(s.program) != first || asks(placed) != first {
		t.Errorf("macOS would ask again: %q, then %q", first, asks(s.program))
	}
}

func (s *station) read(name string) string {
	s.Helper()
	raw, err := os.ReadFile(filepath.Join(s.dir, name))
	if err != nil {
		s.Fatal(err)
	}
	return string(raw)
}

func (s *station) eventually(what string, done func() bool) {
	s.Helper()
	for end := time.Now().Add(20 * time.Second); !done(); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(end) {
			s.Fatalf("waited too long until %s", what)
		}
	}
}

// programs is the commit every connected device runs.
func (s *station) programs() map[string]string {
	found := map[string]string{}
	res, err := http.Get(s.url + "/api/v1/nodes")
	if err != nil {
		return found
	}
	defer func() { _ = res.Body.Close() }()
	var got struct {
		Nodes []struct{ Name, Status, Commit string }
	}
	_ = json.NewDecoder(res.Body).Decode(&got)
	for _, node := range got.Nodes {
		if node.Status == "online" {
			found[node.Name] = node.Commit
		}
	}
	return found
}

// The regression runs on this Mac, the checks on GitHub on Linux. For a day the
// one passed and the other did not, and nobody looked.
func TestReleaseLooksAtTheChecksOnGitHub(t *testing.T) {
	s := newStation(t)
	evidence := s.evidence(built.update, built.next)
	s.onGitHub("completed", "failure")
	out, err := s.release("", 30, "--evidence", evidence, "apply")
	if err == nil {
		t.Error("released what is known to fail on Linux")
	}
	s.expect(out, "GitHub 上的检查没有通过", "正式站没有动", "https://example.invalid/runs/7", "TestOnLinux")
	s.expectLive(built.old)

	// Nothing is known before it is pushed. That holds up no urgent fix, but has to be made up for.
	s.write("github-list", "[]")
	out, err = s.release("", 30, "--evidence", evidence, "apply")
	if err == nil {
		t.Error("a release nobody checked on Linux counts as complete")
	}
	s.expect(out, "已换到 "+built.next[:8], "还没有推送", "再跑一次同一条命令")
	s.expectLive(built.next)

	s.onGitHub("completed", "failure")
	out, err = s.release("", 30, "--evidence", evidence, "apply")
	if err == nil {
		t.Error("the failure on Linux went unnoticed")
	}
	s.expect(out, "不用换", "GitHub 上的检查没有通过", "TestOnLinux")

	s.onGitHub("completed", "success")
	out, err = s.release("", 30, "--evidence", evidence, "apply")
	if err != nil {
		t.Errorf("%v\n%s", err, out)
	}
	s.expect(out, "不用换", "GitHub 上的检查通过了")
}

// A branch under development goes out on focused checks alone. What it does to the
// station stays the same: the trial, the copy of the data, and nobody asks GitHub.
func TestReleaseQuicklyOnFocusedChecks(t *testing.T) {
	s := newStation(t)
	evidence := s.evidence(built.update, built.next)
	s.write("fake/gh", "#!/bin/sh\necho asked >> \"$(dirname \"$0\")/asked\"\nexit 2\n")
	flows, err := os.ReadFile(filepath.Join(evidence, "local/flows.json"))
	if err != nil {
		t.Fatal(err)
	}
	focused := filepath.Join(evidence, "selected")
	if err := os.Rename(filepath.Join(evidence, "local"), focused); err != nil {
		t.Fatal(err)
	}
	put := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(evidence, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	args := []string{"--evidence", evidence, "--quick", "apply"}
	refused := func(why string) {
		t.Helper()
		out, err := s.release("", 30, args...)
		if err == nil {
			t.Fatalf("released although %s", why)
		}
		s.expect(out, why, "正式站没有动")
		s.expectLive(built.old)
	}
	put("timings.json", `{"exit":0}`)
	refused("浏览器用例没有全部通过") // the scope still says full
	put("selected/flows.json", strings.Replace(string(flows), `"full"`, `"selected"`, 1))
	put("timings.json", `{"exit":1}`)
	refused("定向检查没有全部通过")
	put("timings.json", `{"exit":0}`)
	refused("其他平台的程序不全，缺 alex-")
	program := func(name, commit string) {
		s.write(filepath.Join(filepath.Base(evidence), "releases", name), "program of "+commit)
	}
	for _, name := range []string{"alex-darwin-amd64", "alex-darwin-arm64", "alex-linux-amd64"} {
		program(name, built.next)
	}
	program("alex-linux-arm64", built.old)
	refused("缺 alex-linux-arm64。")
	refused("alex-linux-arm64 不是 " + built.next[:8] + " 造的")
	program("alex-linux-arm64", built.next)
	if out, err := s.release("", 30, "--evidence", evidence, "apply"); err == nil {
		t.Fatalf("focused checks passed for a full run: %s", out)
	}
	out, err := s.release("", 30, args...)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	s.expect(out, "已换到 "+built.next[:8], "快速上线：只做过定向检查", "切换前的数据库和备份留在")
	s.expectLive(built.next)
	if _, err := os.Stat(filepath.Join(s.dir, "fake/asked")); err == nil {
		t.Error("GitHub was asked about a branch that it does not check")
	}
}

// The trial opens a copy of private data. A killed check must not leave that
// copy, or a Hub serving it, behind for good.
func TestReleaseCleansUpAKilledTrial(t *testing.T) {
	s := newStation(t)
	pidFile := filepath.Join(s.dir, "trial.pid")
	s.write("kills-the-check", fmt.Sprintf("#!/bin/bash\n[ \"$1 $2\" = 'hub serve' ] && echo $$ >'%s' && kill -9 $PPID\nexec -a \"$0\" '%s' \"$@\"\n", pidFile, built.update))
	if _, err := s.release("", 30, "--evidence", s.evidence(filepath.Join(s.dir, "kills-the-check"), built.next)); err == nil {
		t.Fatal("the check was not killed")
	}
	pid, err := strconv.Atoi(strings.TrimSpace(s.read("trial.pid")))
	if err != nil {
		t.Fatal(err)
	}
	if copies, _ := filepath.Glob(filepath.Join(s.records, "*", "trial", "home", "alex.db")); len(copies) != 1 || syscall.Kill(pid, 0) != nil {
		t.Fatalf("nothing was left to clean up: %v", copies)
	}
	if _, err := s.release("", 30, "--evidence", s.evidence(built.update, built.next)); err != nil {
		t.Fatal(err)
	}
	if left := s.copies(); len(left) != 0 {
		t.Errorf("private copy left behind: %v", left)
	}
	s.eventually("the trial Hub is gone", func() bool { return syscall.Kill(pid, 0) != nil })
	s.expectLive(built.old)
}

func TestNewProgramBacksUpAnOlderRunningDatabase(t *testing.T) {
	s := newStation(t)
	before := s.live()
	out := filepath.Join(s.dir, "backup.zip")
	s.must(built.newer, "hub", "backup", "--out", out)
	if s.live() != before {
		t.Fatal("backup upgraded the database of a running Hub")
	}
	for _, step := range [][]string{{"bootout", "gui/0/" + label + "hub"}, {"bootstrap", "gui/0", filepath.Join(s.dir, "agents", label+"hub.plist")}} {
		s.must("launchctl", step...)
		for step[0] == "bootout" {
			if s.command("launchctl", "print", step[1]).Run() != nil {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	s.expectLive(built.old)
	restored := s.command(built.hub, "hub", "restore", "--from", out)
	restored.Env = append(restored.Env, "ALEX_HOME="+filepath.Join(s.dir, "restored"))
	if text, err := restored.CombinedOutput(); err != nil {
		t.Fatalf("backup is not usable by the running version: %v\n%s", err, text)
	}
}

// Linux is where the last versions broke. A release needs its yes, from this Mac
// or from GitHub, and says where it has it from, in a check as well.
func TestReleaseNeedsAWordFromLinux(t *testing.T) {
	s := newStation(t)
	evidence := s.evidence(built.update, built.next)
	result := filepath.Join(filepath.Base(evidence), "linux/result.json")
	left := func(result, reason, commit string) string {
		return fmt.Sprintf(`{"result":%q,"reason":%q,"commit":%q}`, result, reason, commit)
	}
	for _, tc := range []struct{ name, here, status, conclusion, says string }{
		{"it failed here", left("failed", "Go 用例没有全部通过", built.next), "completed", "success", "Go 用例没有全部通过"},
		{"it did not run here and is still running there", left("not_run", "容器服务没有开", built.next), "in_progress", "", "容器服务没有开"},
		{"it did not run here and was not pushed", left("not_run", "容器服务没有开", built.next), "", "", "容器服务没有开"},
		{"it broke off without a word", "", "", "", "没有留下结果"},
		{"it ran for something else", left("passed", "", built.old), "", "", built.old[:8]},
		{"it is not known what it says", `{"result":"fine"}`, "", "", "没有留下结果"},
	} {
		s.write(result, tc.here)
		if s.onGitHub(tc.status, tc.conclusion); tc.status == "" {
			s.write("github-list", "[]")
		}
		out, err := s.release("", 30, "--evidence", evidence, "apply")
		if err == nil {
			t.Fatalf("%s: released all the same", tc.name)
		}
		s.expect(out, "Linux", tc.says, "正式站没有动")
		if tc.name != "it failed here" {
			s.expect(out, "--without-linux")
			// The check goes on, and does not keep it to itself.
			if out, err = s.release("", 30, "--evidence", evidence); err != nil {
				t.Errorf("%s: %v", tc.name, err)
			}
			s.expect(out, "Linux", tc.says, "--without-linux", "试装：")
		} else if _, err = s.release("", 30, "--evidence", evidence, "--without-linux", "apply"); err == nil {
			t.Error("released what failed on Linux")
		}
	}
	if calls := s.calls(); calls != "" {
		t.Fatalf("services were touched:\n%s", calls)
	}

	s.write(result, left("passed", "", built.next))
	out, err := s.release("", 30, "--evidence", evidence)
	if err != nil {
		t.Fatal(err)
	}
	s.expect(out, "Linux：本机跑过，通过")

	s.write(result, left("not_run", "容器服务没有开", built.next))
	s.onGitHub("completed", "success")
	if out, err = s.release("", 30, "--evidence", evidence); err != nil {
		t.Fatal(err)
	}
	s.expect(out, "Linux：本机没有跑", "GitHub 上通过了", "https://example.invalid/runs/7")

	// An urgent fix need not wait for either. That is said and written down.
	s.write("github-list", "[]")
	out, _ = s.release("", 30, "--evidence", evidence, "--without-linux", "apply")
	s.expect(out, "没有 Linux 的结果", "--without-linux", "已换到 "+built.next[:8])
	s.expectLive(built.next)
	if _, record := s.record(); !strings.Contains(fmt.Sprint(record["linux"]), "容器服务没有开") {
		t.Errorf("not in the record: %v", record)
	}
}

// What is known to fail, on GitHub or on Linux here, goes nowhere, whatever state
// the station is in and whatever the owner is told to add to the command.
func TestReleaseNeverTakesWhatIsKnownToFail(t *testing.T) {
	for _, tc := range []struct {
		name             string
		down, unfinished bool
		here, first      string
		more             []string
	}{
		{"the station is down", true, false, "not_run", "", []string{"--without-linux"}},
		{"the station is down and it passed here", true, false, "passed", "", nil},
		{"the last release did not finish", false, true, "not_run", "", []string{"--without-linux"}},
		{"the last release did not finish and it passed here", false, true, "passed", "", nil},
		{"the first look got no answer", false, false, "not_run", "offline", []string{"--without-linux"}},
		{"it failed during the trial", false, false, "passed", githubPending, nil},
		{"the station is down and it failed here", true, false, "failed", "", []string{"--without-linux"}},
		{"the last release did not finish and it failed here", false, true, "failed", "", []string{"--without-linux"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newStation(t)
			evidence := s.evidence(built.update, built.next)
			s.write(filepath.Join(filepath.Base(evidence), "linux/result.json"), fmt.Sprintf(`{"result":%q,"reason":"容器服务没有开","commit":%q}`, tc.here, built.next))
			says := []string{"GitHub 上的检查没有通过", "TestOnLinux", "正式站没有动"}
			if s.onGitHub("completed", "failure"); tc.here == "failed" {
				says = []string{"本机的 Linux 容器里没有通过", "正式站没有动"}
				s.onGitHub("completed", "success")
			}
			if tc.first == "offline" { // the answer after it is the one that counts
				s.write("github-first", "")
			} else if tc.first != "" {
				s.write("github-first", tc.first)
			}
			if tc.unfinished {
				s.write("records/20260101-000000-before/record.json", `{"phase":"failed"}`)
			}
			if tc.down {
				s.must("launchctl", "bootout", "gui/0/"+label+"hub")
				s.eventually("the Hub is down", func() bool { _, err := os.Stat(filepath.Join(s.services, label+"hub.pid")); return err != nil })
			}
			calls := s.calls()
			out, err := s.release("", 30, append([]string{"--evidence", evidence, "apply"}, tc.more...)...)
			if err == nil {
				t.Error("released what is known to fail")
			}
			s.expect(out, says...)
			if both := strings.Contains(out, "两边不一致"); both != (tc.here == "passed") {
				t.Errorf("says that the two disagree: %v", both)
			}
			if left, _ := exec.Command("cmp", s.program, built.hub).CombinedOutput(); len(left) != 0 || s.calls() != calls {
				t.Errorf("the station was touched: %s\n%s", left, s.calls())
			}
			if left := s.copies(); len(left) != 0 {
				t.Errorf("private copies left behind: %v", left)
			}
		})
	}
}

// A shell whose window closes passes on the signal that the script has got already,
// and an impatient hand presses twice. Whenever the second one comes, the station is
// brought back, the script ends, and the next one can begin.
func TestReleaseSurvivesASignalThatComesTwice(t *testing.T) {
	storm := strings.Repeat("0.05 ", 5000)
	for at, pauses := range map[string][]string{
		"bootout node 1":  {"0.6", "5", "8", "12", storm},
		"bootout hub 1":   {"0.6", "5", "8", "12", storm},
		"bootstrap hub 1": {"8"},
	} {
		t.Run(at, func(t *testing.T) {
			s := newStation(t)
			evidence, running := s.evidence(built.update, built.next), built.old
			if at == "bootstrap hub 1" {
				running = built.next
			}
			for _, again := range pauses {
				s.interrupt, s.with, s.again = at, "HUP", again
				out, err := s.release("", 30, "--evidence", evidence, "apply")
				if err == nil {
					t.Fatal("the script was not interrupted")
				}
				s.expect(out, "换到一半断了：收到信号 1", "正式站已经拉起来", "运行的是 "+running[:8])
				s.expectLive(running)
				if err := os.Remove(filepath.Join(s.services, "calls")); err != nil {
					t.Fatal(err)
				}
			}
			s.interrupt = ""
			if _, err := s.release("", 30, "--evidence", evidence, "apply"); err != nil {
				t.Fatal(err)
			}
			s.expectLive(built.next)
		})
	}
}

// Python runs a handler between any two steps: also when it holds a lock of its own,
// or when the station is about to be brought back. If the handler raises just then,
// the lock stays closed for good, or the station stays down. That moment is too short
// to be hit from outside, so this looks at the handler that main puts in place.
func TestReleaseOnlyNotesASignal(t *testing.T) {
	out, err := exec.Command("python3", "-Bu", "-c", `
import os, signal, sys
sys.path.insert(0, sys.argv[1])
import release
sys.argv = ["release.py", "--site", "/nowhere/site.json", "--evidence", "/nowhere"]
try:
    release.main()
except FileNotFoundError:
    pass
for number in (signal.SIGHUP, signal.SIGINT, signal.SIGTERM):
    os.kill(os.getpid(), number)
print("still here")
with release.uninterrupted():
    release.checkpoint()
print("still here")
release.checkpoint()
`, filepath.Join(built.repo, "scripts")).CombinedOutput()
	if err == nil || string(out) != "still here\nstill here\n收到信号 1\n" {
		t.Errorf("%v\n%s", err, out)
	}
}

// Before the station is stopped a signal ends the script at once, also in the middle
// of a long step, and nothing happened.
func TestReleaseInterruptedBeforeItStopsAnything(t *testing.T) {
	s := newStation(t)
	s.write("slow", fmt.Sprintf("#!/bin/sh\n[ \"$1 $2\" = 'hub restore' ] && { ps -o pgid= -p $$,$PPID >'%s/groups'; '%[1]s/fake/signals' $PPID TERM 8; exec sleep 120; }\nexec '%s' \"$@\"\n", s.dir, built.update))
	began := time.Now()
	out, err := s.release("", 30, "--evidence", s.evidence(filepath.Join(s.dir, "slow"), built.next), "apply")
	if err == nil || time.Since(began) > time.Minute {
		t.Errorf("%v after %v", err, time.Since(began))
	}
	s.expect(out, "收到信号 15", "正式站没有动，运行的是 "+built.old[:8])
	// What the script runs must not get the signal as well: then it is up to chance
	// whether that program is said to have failed.
	if groups := strings.Fields(s.read("groups")); len(groups) != 2 || groups[0] == groups[1] {
		t.Errorf("the script and what it runs are in the process groups %v", groups)
	}
	if calls, left := s.calls(), s.copies(); calls != "" || len(left) != 0 {
		t.Errorf("services were touched: %q, or private copies left behind: %v", calls, left)
	}
	s.expectLive(built.old)
	if _, err := s.release("", 30, "--evidence", s.evidence(built.update, built.next), "apply"); err != nil {
		t.Fatal(err)
	}
	s.expectLive(built.next)
}

// Once the station runs the new version, waiting for GitHub is all that is left, and
// that can take an hour. Whoever does not want to wait gets away at once.
func TestReleaseCanBeLeftWhileItWaitsForGitHub(t *testing.T) {
	s := newStation(t)
	s.write("fake/gh", strings.Replace(fakeGitHub, "[ -s ", `grep -q "bootstrap node" "$FAKE_SERVICES/calls" 2>/dev/null && "$FAKE_SIGNALS" $PPID INT`+"\n[ -s ", 1))
	s.write("github-list", githubPending)
	began := time.Now()
	out, err := s.release("", 30, "--evidence", s.evidence(built.update, built.next), "apply")
	if err == nil || time.Since(began) > time.Minute {
		t.Errorf("%v after %v", err, time.Since(began))
	}
	s.expect(out, "已换到 "+built.next[:8], "在等 GitHub 上的检查跑完")
	if _, record := s.record(); record["phase"] != "done" {
		t.Errorf("the record says %v", record["phase"])
	}
	s.expectLive(built.next)
}

// The script asks the program for its version while it brings the station back. A
// signal at that moment may end the program, and that must not be the end of it.
func TestReleaseInterruptedWhileItAsksForTheVersion(t *testing.T) {
	s := newStation(t)
	s.asksInTheMiddle(`grep -qx "bootout hub" "$FAKE_SERVICES/calls" && mkdir "$FAKE_SERVICES/asked"`)
	s.interrupt = "bootout hub 1"
	evidence := s.evidence(built.update, built.next)
	out, err := s.release("", 30, "--evidence", evidence, "apply")
	if err == nil {
		t.Fatal("the script was not interrupted")
	}
	if _, err := os.Stat(filepath.Join(s.services, "asked")); err != nil {
		t.Fatalf("no signal came while it asked: %v", err)
	}
	s.expect(out, "换到一半断了：收到信号 2", "正式站已经拉起来", "运行的是 "+built.old[:8])
	s.expectLive(built.old)
}

// The same with a real shell in a real terminal whose window is closed.
func TestReleaseInAWindowThatIsClosed(t *testing.T) {
	for _, shell := range []string{"zsh", "bash"} {
		if _, err := exec.LookPath(shell); err != nil && shell == "zsh" && runtime.GOOS != "darwin" {
			continue // bash passes the signal on as well, and is there on every machine
		}
		for _, line := range []string{"bootout node", "bootout hub"} {
			t.Run(shell+" "+line, func(t *testing.T) {
				s := newStation(t)
				evidence := s.evidence(built.update, built.next)
				command := "'" + strings.Join(append([]string{s.python}, s.script(30, "--evidence", evidence, "apply")...), "' '") + "'"
				for round := range 4 {
					s.must(filepath.Join(s.dir, "fake", "window"), shell, command, filepath.Join(s.services, "calls"), line)
					s.gone(filepath.Join(s.dir, "site.json"))
					lock, err := os.Open(filepath.Join(s.records, ".lock"))
					if err != nil {
						t.Fatal(err)
					}
					if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
						t.Errorf("round %d: the records are still locked: %v", round, err)
					}
					_ = lock.Close()
					s.expectLive(built.old)
					// The window tells what the script is just asking as well, and that may end first.
					_, record := s.record()
					reason := fmt.Sprint(record["reason"])
					if record["phase"] != "failed" || !strings.Contains(reason, "收到信号 1") && !strings.Contains(reason, "查不到服务") {
						t.Errorf("round %d: the record says %v: %v", round, record["phase"], reason)
					}
					if err := os.Remove(filepath.Join(s.services, "calls")); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := s.release("", 30, "--evidence", evidence, "apply"); err != nil {
					t.Fatal(err)
				}
				s.expectLive(built.next)
			})
		}
	}
}

// gone waits until no process has this among its arguments.
func (s *station) gone(argument string) {
	s.Helper()
	with := func(args []string) bool { return slices.Contains(args, argument) }
	left, err := processes(with)
	for end := time.Now().Add(2 * time.Minute); len(left) > 0 && time.Now().Before(end); left, err = processes(with) {
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil || len(left) > 0 {
		s.Errorf("the script did not come to an end by itself: %v %v", left, err)
	}
}

// A device takes a while to go, and looks well until then. The script is killed in
// between and runs again at once: only what it had written down tells that the device
// is about to go.
func TestReleaseKnowsWhoWasToldToStop(t *testing.T) {
	s := newStation(t)
	evidence := s.evidence(built.update, built.next)
	s.write("fake/launchctl", strings.Replace(fakeLaunchctl, "\t\t\t"+answersFirst, "\t\t\tuntil [ -e go ] || [ ! -e calls ]; do sleep 0.1; done\n\t\t\t"+answersFirst, 1))
	if _, err := s.release("bootout node 1", 30, "--evidence", evidence, "apply"); err == nil {
		t.Fatal("the script was not killed")
	}
	s.onGitHub("completed", "failure")
	out, _ := s.release("", 30, "--evidence", evidence)
	s.expect(out, "上一次换到一半就断了，正式站刚收到停止，可能马上会停，运行的是 "+built.old[:8], "加 apply")

	go func() {
		time.Sleep(6 * time.Second) // longer than it looks at a station that seems well
		_ = os.WriteFile(filepath.Join(s.services, "go"), nil, 0o600)
	}()
	out, err := s.release("", 30, "--evidence", evidence, "apply")
	if err == nil {
		t.Error("reported as done")
	}
	s.expect(out, "正式站刚收到过停止，先看它会不会停", "正式站已经拉起来，运行的是 "+built.old[:8])
	s.eventually("the device had time to go", func() bool { _, err := os.Stat(filepath.Join(s.services, "go")); return err == nil })
	time.Sleep(2 * time.Second)
	s.expectLive(built.old)
}

func TestReleaseRetainsDeviceBasesAcrossVersions(t *testing.T) {
	out, err := exec.Command("python3", "-B", "-c", `
import os, release, tempfile
from pathlib import Path
from types import SimpleNamespace
with tempfile.TemporaryDirectory() as tmp:
    home = Path(tmp)
    site = SimpleNamespace(home=home, program=home/"alex", url="isolated")
    folder = home/"releases"
    folder.mkdir()
    name = "alex-linux-amd64"
    prefix = name + ".base-"
    def key(i):
        return f"{i:040x}"
    def base(i):
        return folder/(prefix + key(i))
    def nodes(url, path):
        assert url == "isolated" and path == "/api/v1/nodes"
        return {"nodes": [{"Status":"offline","Commit":key(1)}, {"Status":"online","Commit":key(2)}]}
    release.fetch = nodes
    # Dirty entries and unrelated files are never part of the eviction set.
    junk = folder/(prefix + "note")
    junk.write_text("unrelated")
    base(100).symlink_to(junk)
    current = folder/name
    latest = release.BASES_PER_PLATFORM + 6
    for i in range(1, latest+1):
        source = home/"candidate"
        source.write_text(key(i))
        release.place(source, current)
        os.utime(current, (i, i))
        release.remember_bases(site, [name], key(i))
        # A second name for a program that runs is what macOS may take it for.
        assert not base(i).samefile(current) and base(i).read_text() == key(i)
    release.remember_bases(site, [name], key(latest))
    assert base(1).read_text() == key(1) and base(2).read_text() == key(2)
    assert not base(3).exists() and base(latest-1).exists()
    assert sum(base(i).exists() for i in range(1,latest+1)) == release.BASES_PER_PLATFORM
    assert base(100).is_symlink() and junk.read_text() == "unrelated"
    def failed(*args, **kw):
        raise OSError("unavailable")
    unlink = Path.unlink
    def locked(path, *args, **kw):
        if path.name.startswith(prefix):
            raise PermissionError("busy")
        return unlink(path, *args, **kw)
    Path.unlink = locked
    release.remember_bases(site, [name], key(98))
    Path.unlink = unlink
    assert not base(98).exists() and base(1).read_text() == key(1)
    release.fetch = failed
    release.place = failed
    release.remember_bases(site, [name], key(99))
    assert not base(99).exists() and current.read_text() == key(latest)
`).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

func TestReleaseWaitsForADeviceUpgrade(t *testing.T) {
	out, err := exec.Command("python3", "-B", "-c", `
import release
from types import SimpleNamespace
site = SimpleNamespace(url="test")
states = iter(["running", "running", "done"])
def fetch(url, path):
    assert path == "/api/v1/nodes"
    return {"nodes":[{"Name":"idle"},{"Name":"device","Upgrade":{"state":next(states)}}]}
release.fetch = fetch
delays = []
release.pause = delays.append
release.wait_for_upgrades(site)
assert delays == [2, 2]
states = iter(["running"])
def disconnected(seconds):
    def failed(*args):
        raise OSError()
    release.fetch = failed
release.pause = disconnected
try:
    release.wait_for_upgrades(site)
except release.Stop:
    pass
else:
    raise AssertionError("switched during transfer")
release.wait_for_upgrades(site)  # already down: recovery remains possible
`).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}
