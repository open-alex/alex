package scripts

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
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

func buildPrograms() error {
	built.repo = filepath.Join(built.dir, "repo")
	if err := os.MkdirAll(filepath.Join(built.repo, "scripts"), 0o755); err != nil {
		return err
	}
	script, err := os.ReadFile("release.py")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(built.repo, "scripts", "release.py"), script, 0o755); err != nil {
		return err
	}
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
		"return s.migrateInstructions(ctx)\n}", fmt.Sprintf(`if err := s.migrateInstructions(ctx); err != nil {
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
	interrupt                                  string // INTERRUPT_AT for the next runs
}

func newStation(t *testing.T) *station {
	t.Helper()
	t.Parallel()
	dir, err := os.MkdirTemp(built.dir, "station-")
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	_ = listener.Close()
	s := &station{T: t, python: "python3", dir: dir, home: filepath.Join(dir, "home"), program: filepath.Join(dir, "bin", "alex"),
		records: filepath.Join(dir, "records"), services: filepath.Join(dir, "services"), url: "http://" + address}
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
	s.write("agents/"+label+"hub.plist", fmt.Sprintf("#!/bin/sh\nexec '%s' hub serve --addr %s --local-node=false\n", s.program, address))
	s.write("agents/"+label+"node.plist", fmt.Sprintf("#!/bin/sh\nexec '%s' node up --name workstation --harnesses fake --hub-url %s\n", s.program, s.url))

	s.must(s.program, "hub", "init")
	s.must(s.program, "node", "pair", "--name", "workstation")
	db := s.open(filepath.Join(s.home, "alex.db"))
	ctx := t.Context()
	chat, err := db.UpsertChat(ctx, domain.Chat{Channel: "web", ExternalChatID: "c", AgentID: "a"})
	if err != nil {
		t.Fatal(err)
	}
	thread, err := db.CreateThread(ctx, domain.Thread{ChatID: chat.ID, AgentID: "a", Title: "周报"})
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

	t.Cleanup(func() {
		pids, _ := filepath.Glob(filepath.Join(s.services, "*.pid"))
		for _, file := range pids {
			raw, _ := os.ReadFile(file)
			if pid, err := strconv.Atoi(strings.TrimSpace(string(raw))); err == nil && pid > 1 {
				_ = syscall.Kill(pid, syscall.SIGTERM)
			}
		}
		if t.Failed() {
			for _, name := range []string{"calls", label + "hub.log", label + "node.log"} {
				raw, _ := os.ReadFile(filepath.Join(s.services, name))
				t.Logf("%s:\n%s", name, raw)
			}
		}
	})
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
// caller on that call, as a crash or a closed laptop would. INTERRUPT_AT sends
// what Ctrl-C sends: a signal to everything in the caller's process group.
const fakeLaunchctl = `#!/bin/sh
cd "$FAKE_SERVICES" || exit 1
name=${2##*/}
[ "$1" = bootstrap ] && name=$(basename "$3" .plist)
if [ "$1" != print ]; then
	echo "$1 ${name##*.}" >>calls
	call="$1 ${name##*.} $(grep -c "^$1 ${name##*.}\$" calls)"
fi
if [ -n "$call" ] && [ "$call" = "$INTERRUPT_AT" ]; then
	kill -s INT -- "-$(ps -o pgid= -p $PPID | tr -d ' ')"
	sleep 0.5
fi
case $1 in
print) [ -e "$name.pid" ] || exit 113 ;;
bootstrap)
	[ ! -e "$name.pid" ] || exit 5
	"$3" >>"$name.log" 2>&1 &
	echo $! >"$name.pid"
	;;
bootout)
	[ -e "$name.pid" ] || exit 3
	mkdir "$name.stopping" 2>/dev/null && (
		pid=$(cat "$name.pid")
		kill "$pid"
		while kill -0 "$pid"; do sleep 0.1; done
		sleep 0.3
		rm "$name.pid"
		rmdir "$name.stopping"
	) >/dev/null 2>&1 &
	;;
esac
if [ -n "$call" ] && [ "$call" = "$KILL_AT" ]; then
	kill -9 $PPID
fi
exit 0
`

func (s *station) write(name, body string) {
	s.Helper()
	path := filepath.Join(s.dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		s.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
		s.Fatal(err)
	}
}

func (s *station) command(name string, args ...string) *exec.Cmd {
	path := filepath.Join(s.dir, "fake") + string(os.PathListSeparator) + os.Getenv("PATH")
	if name == "launchctl" {
		name = filepath.Join(s.dir, "fake", name)
	}
	cmd := exec.Command(name, args...)
	cmd.Env = []string{"PATH=" + path, "HOME=" + filepath.Join(s.dir, "user"), "ALEX_HOME=" + s.home, "FAKE_SERVICES=" + s.services}
	return cmd
}

func (s *station) must(name string, args ...string) {
	s.Helper()
	if out, err := s.command(name, args...).CombinedOutput(); err != nil {
		s.Fatalf("%s %v: %v\n%s", filepath.Base(name), args, err, out)
	}
}

// release runs the script the way the publishing agent does. kill is a KILL_AT
// value, or "record key=value" to kill it right after it has noted that.
func (s *station) release(kill string, wait int, args ...string) (string, error) {
	s.Helper()
	command := append([]string{s.python}, s.script(wait, args...)...)
	if noted, ok := strings.CutPrefix(kill, "record "); ok {
		s.write("killed-after-note.py", killedAfterNote)
		command = append([]string{s.python, filepath.Join(s.dir, "killed-after-note.py"), noted}, command[1:]...)
	}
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
		"program": s.program, "home": s.home, "url": s.url, "records": s.records,
		"launch_agents": filepath.Join(s.dir, "agents"),
		"services":      []string{label + "hub", label + "node"}, "devices": []string{"workstation"}, "wait_seconds": wait,
	})
	s.write("site.json", string(site))
	return append([]string{filepath.Join(built.repo, "scripts", "release.py"), "--site", filepath.Join(s.dir, "site.json")}, args...)
}

func (s *station) run(kill string, command ...string) (string, error) {
	s.Helper()
	cmd := s.command(command[0], command[1:]...)
	cmd.Env = append(cmd.Env, "KILL_AT="+kill, "INTERRUPT_AT="+s.interrupt)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	out, err := cmd.CombinedOutput()
	s.Logf("%v (kill %q): %v\n%s", command, kill, err, out)
	return string(out), err
}

const killedAfterNote = `import importlib.util, os, sys
key, value = sys.argv[1].split("=")
spec = importlib.util.spec_from_file_location("release", sys.argv[2])
release = importlib.util.module_from_spec(spec)
spec.loader.exec_module(release)
write = release.note
def note(folder, record, **changes):
    write(folder, record, **changes)
    if changes.get(key) == value:
        os.kill(os.getpid(), 9)
release.note = note
sys.argv = sys.argv[2:]
release.main()
`

// signIn starts the services that are not loaded, as macOS does after a
// restart, and waits until the Hub has either answered or given up.
func (s *station) signIn() {
	s.Helper()
	for _, name := range []string{"hub", "node"} {
		if s.command("launchctl", "print", "gui/0/"+label+name).Run() != nil {
			s.must("launchctl", "bootstrap", "gui/0", filepath.Join(s.dir, "agents", label+name+".plist"))
		}
	}
	raw, _ := os.ReadFile(filepath.Join(s.services, label+"hub.pid"))
	pid, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end) && syscall.Kill(pid, 0) == nil; time.Sleep(100 * time.Millisecond) {
		if res, err := http.Get(s.url + "/api/v1/status"); err == nil {
			_ = res.Body.Close()
			return
		}
	}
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
		"alex":                    string(body),
		"build.log":               fmt.Sprintf("alex 3.0.1 (protocol=1, commit=%s)\n%x  bin/alex\n", commit, sha256.Sum256(body)),
		"lint.log":                "0 issues.\n",
		"eval.log":                "Eval Compare: PASS (pass_delta=+0.00%)\n",
		"candidate.json":          `{"passed_tasks":20,"total_tasks":20,"security_bypass":0}`,
		"gates.json":              `{"missing":[],"failed":[],"skipped":["TestScenariosLive"]}`,
		"local/flows.json":        `{"tests":[{"file":"chat.spec.js"}],"failed":[],"missing":[]}`,
		"local/report/index.html": "<html>",
	} {
		s.write(filepath.Join(name, file), content)
	}
	return filepath.Join(s.dir, name)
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
			if err == nil && got.Version.Commit == commit && got.Online == 1 {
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

func (s *station) hasLateDevice() bool {
	s.Helper()
	db, err := store.OpenReadOnly(s.Context(), filepath.Join(s.home, "alex.db"))
	if err != nil {
		s.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	_, err = db.GetNodeByName(s.Context(), "late")
	return err == nil
}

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

// databaseBytes is what is on disk once nothing has been written for a while.
func (s *station) databaseBytes() string {
	read := func() string {
		db, _ := os.ReadFile(filepath.Join(s.home, "alex.db"))
		wal, _ := os.ReadFile(filepath.Join(s.home, "alex.db-wal"))
		return fmt.Sprintf("%x %x", sha256.Sum256(db), sha256.Sum256(wal))
	}
	last := read()
	for time.Sleep(2 * time.Second); read() != last; time.Sleep(2 * time.Second) {
		last = read()
	}
	return last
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
	before, onDisk := s.live(), s.databaseBytes()
	out, err := s.release("", 30, "--evidence", s.evidence(built.newer, built.next))
	if err != nil {
		t.Fatal(err)
	}
	if s.databaseBytes() != onDisk {
		t.Error("the check wrote to the database of the running Hub")
	}
	s.expect(out, built.old[:8], built.next[:8], "第 6 版 → 第 7 版", "release_trial", "正式站没有动")
	_, record := s.record()
	trial, _ := record["trial"].(map[string]any)
	rows, _ := trial["rows"].(map[string]any)
	if record["phase"] != "checked" || trial["start_seconds"] == nil || rows["messages"] != 3.0 || fmt.Sprint(trial["schema"]) != "[6 7]" {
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

func TestReleaseBadVersionIsRolledBack(t *testing.T) {
	s := newStation(t)
	before := s.live()
	out, err := s.release("", 5, "--evidence", s.evidence(s.breaksInPlace(built.update), built.next), "apply")
	if err == nil {
		t.Fatal("broken release reported as done")
	}
	s.expect(out, "已退回 "+built.old[:8], "数据库没有变化")
	s.expectLive(built.old)
	if s.live() != before {
		t.Error("database changed")
	}
	if !s.hasLateDevice() {
		t.Error("what was written during the attempt is lost although the old program can read it")
	}

	// The same station takes a good version afterwards.
	out, err = s.release("", 30, "--evidence", s.evidence(built.update, built.next), "apply")
	if err != nil {
		t.Fatal(err)
	}
	s.expect(out, "已换到 "+built.next[:8])
	s.expectLive(built.next)
	if s.live() != before {
		t.Error("database changed")
	}
	if out, err = s.release("", 30, "recover"); err != nil || !strings.Contains(out, "没有中断的切换") {
		t.Errorf("recover after a finished release: %v %s", err, out)
	}

	// A fix for it does not start. That one is undone, the good version stays.
	if out, err = s.release("", 5, "--evidence", s.evidence(s.breaksInPlace(built.newer), built.next), "apply"); err == nil {
		t.Fatal("broken release reported as done")
	}
	s.expect(out, "已退回 "+built.next[:8])
	s.expectLive(built.next)

	// It runs, but the owner finds it wrong and asks for the old one.
	if out, err = s.release("", 30, "rollback"); err != nil {
		t.Fatal(err)
	}
	s.expect(out, "已退回 "+built.old[:8])
	s.expectLive(built.old)
	if out, err = s.release("", 30, "rollback"); err == nil {
		t.Errorf("rolled back twice: %s", out)
	}
}

func TestReleaseRollsBackDataWithTheProgram(t *testing.T) {
	s := newStation(t)
	// The SQLite that macOS ships opens databases differently from the one in Homebrew's Python.
	if system := "/usr/bin/python3"; runtime.GOOS == "darwin" {
		s.python = system
	}
	before := s.live()
	out, err := s.release("", 5, "--evidence", s.evidence(s.breaksInPlace(built.newer), built.next), "apply")
	if err == nil {
		t.Fatal("broken release reported as done")
	}
	s.expect(out, "已退回 "+built.old[:8], "数据库换回停站时的原样", "set-aside")
	s.expectLive(built.old)
	if s.live() != before || s.hasLateDevice() {
		t.Error("database is not the one from before the release")
	}
	folder, _ := s.record()
	aside, _ := filepath.Glob(filepath.Join(folder, "set-aside-*", "alex.db"))
	if len(aside) != 1 {
		t.Fatalf("what the new version wrote was not kept: %v", aside)
	}
	if _, err := store.OpenReadOnly(t.Context(), aside[0]); err == nil || !strings.Contains(err.Error(), "第 7 版") {
		t.Errorf("kept database: %v", err)
	}
}

func TestReleaseWaitsForWorkAndSchedules(t *testing.T) {
	s := newStation(t)
	evidence := s.evidence(built.newer, built.next)
	db := s.open(filepath.Join(s.home, "alex.db"))
	defer func() { _ = db.Close() }()
	change := func(query string) {
		t.Helper()
		if _, err := db.Writer().ExecContext(t.Context(), query, time.Now().Add(20*time.Second).UTC().Format(time.RFC3339Nano)); err != nil {
			t.Fatal(err)
		}
	}
	// Rolling the data back would run this schedule a second time.
	change("UPDATE triggers SET next_run_at=?")
	out, err := s.release("", 30, "--evidence", evidence, "apply")
	if err == nil {
		t.Error("switched right before a schedule although the database changes")
	}
	s.expect(out, "晨报")
	change("UPDATE triggers SET enabled=0, last_run_at=?")
	change("INSERT INTO approvals(id,session_id,thread_id,node_id,kind,expires_at,created_at) VALUES('apr_1','s','t','n','command','2999-01-01T00:00:00Z',?)")
	out, err = s.release("", 30, "--evidence", evidence, "apply")
	if err == nil {
		t.Error("switched while an approval was waiting")
	}
	s.expect(out, "等审批")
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
}

func TestReleaseRecoversAfterBeingKilled(t *testing.T) {
	for _, tc := range []struct {
		name, kill string
		broken     bool
		live       *string
	}{
		{"stopping the old version", "bootout hub 1", false, &built.old},
		{"starting the new version", "bootstrap hub 1", false, &built.next},
		{"starting a broken version", "bootstrap hub 1", true, &built.old},
		{"stopping the broken version", "bootout hub 2", true, &built.old},
		{"starting the old version again", "bootstrap hub 2", true, &built.old},
		{"about to put the database back", "record data=restoring", true, &built.old},
		{"with the database back in place", "record data=restored", true, &built.old},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newStation(t)
			before := s.live()
			program := built.newer
			if tc.broken {
				program = s.breaksInPlace(program)
			}
			evidence := s.evidence(program, built.next)
			if _, err := s.release(tc.kill, 5, "--evidence", evidence, "apply"); err == nil {
				t.Fatal("the script was not killed")
			}
			out, err := s.release("", 30, "--evidence", evidence, "apply")
			if err == nil {
				t.Fatal("a second release started on top of an interrupted one")
			}
			s.expect(out, "recover")

			// The computer restarts and starts whatever is in place, before anyone runs recover.
			s.signIn()
			calls := s.calls()
			if out, err = s.releaseFromInside("recover"); err == nil || s.calls() != calls {
				t.Fatal("recover would have stopped the conversation it runs in")
			}
			s.expect(out, "自己的对话")

			out, _ = s.release("", 5, "recover")
			s.expectLive(*tc.live)
			if tc.live == &built.old {
				s.expect(out, "已退回")
				if s.live() != before || s.hasLateDevice() {
					t.Error("database is not the one from before the release")
				}
				_, places, _ := strings.Cut(out, "留在 ")
				places, _, _ = strings.Cut(places, "。")
				if tc.broken && !slices.ContainsFunc(strings.Split(places, "、"), func(dir string) bool {
					_, err := os.Stat(filepath.Join(dir, "alex.db"))
					return err == nil && s.value(filepath.Join(dir, "alex.db"), "SELECT count(*) FROM nodes WHERE name='late'") == "1"
				}) {
					t.Errorf("what the new version wrote is not in %q", places)
				}
			} else {
				s.expect(out, "已换到")
			}
			if out, err = s.release("", 5, "recover"); err != nil || !strings.Contains(out, "没有中断的切换") {
				t.Errorf("second recover: %v %s", err, out)
			}
		})
	}
}

// The trial opens a copy of private data. A killed check must not leave that
// copy, or a Hub serving it, behind for good.
func TestReleaseCleansUpAKilledTrial(t *testing.T) {
	for _, tc := range []struct {
		name       string
		oldVersion bool
	}{{"while the new version serves the copy", false}, {"while the old version reopens the copy", true}} {
		t.Run(tc.name, func(t *testing.T) {
			s := newStation(t)
			pidFile := filepath.Join(s.dir, "trial.pid")
			program := built.update
			if tc.oldVersion {
				program = built.hub
			}
			s.write("kills-the-check", fmt.Sprintf("#!/bin/bash\n[ \"$1 $2\" = 'hub serve' ] && echo $$ >'%s' && kill -9 $PPID\nexec -a \"$0\" '%s' \"$@\"\n", pidFile, program))
			killer := filepath.Join(s.dir, "kills-the-check")
			if tc.oldVersion {
				if err := os.Rename(killer, s.program); err != nil {
					t.Fatal(err)
				}
				killer = built.update
			}
			if _, err := s.release("", 30, "--evidence", s.evidence(killer, built.next)); err == nil {
				t.Fatal("the check was not killed")
			}
			raw, err := os.ReadFile(pidFile)
			if err != nil {
				t.Fatal(err)
			}
			pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
			if copies, _ := filepath.Glob(filepath.Join(s.records, "*", "trial", "home", "alex.db")); len(copies) != 1 || syscall.Kill(pid, 0) != nil {
				t.Fatalf("nothing was left to clean up: %v", copies)
			}
			if _, err := s.release("", 30, "recover"); err != nil {
				t.Fatal(err)
			}
			if left, _ := filepath.Glob(filepath.Join(s.records, "[0-9]*")); len(left) != 0 {
				t.Errorf("private copy left behind: %v", left)
			}
			for deadline := time.Now().Add(10 * time.Second); syscall.Kill(pid, 0) == nil; time.Sleep(100 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("the trial Hub is still running")
				}
			}
			s.expectLive(built.old)
		})
	}
}

func TestRollbackAsksBeforeItStopsTheStation(t *testing.T) {
	s := newStation(t)
	if _, err := s.release("", 30, "--evidence", s.evidence(built.newer, built.next), "apply"); err != nil {
		t.Fatal(err)
	}
	folder, _ := s.record()
	calls := s.calls()
	refused := func(out string, err error, parts ...string) {
		t.Helper()
		if err == nil || s.calls() != calls {
			t.Fatalf("the station was touched: %v", err)
		}
		s.expect(out, append(parts, "没有动")...)
	}

	// Stopping the device service would stop the script as well, half way.
	out, err := s.releaseFromInside("rollback")
	refused(out, err, "自己的对话")

	// The folder is large, so someone tidied up part of it.
	original, away := filepath.Join(folder, "original"), filepath.Join(s.dir, "tidied")
	if err := os.Rename(original, away); err != nil {
		t.Fatal(err)
	}
	out, err = s.release("", 30, "rollback")
	refused(out, err, "original/alex.db")
	if err := os.Rename(away, original); err != nil {
		t.Fatal(err)
	}

	s.change(filepath.Join(s.home, "alex.db"), "INSERT INTO approvals(id,session_id,thread_id,node_id,kind,expires_at,created_at) VALUES('apr_1','s','t','n','command','2999-01-01T00:00:00Z','2026-01-01T00:00:00Z')")
	out, err = s.release("", 30, "rollback")
	refused(out, err, "1 件", "--interrupt")
	s.expectLive(built.next)

	// Told to go on, it does, even when Ctrl-C arrives half way.
	s.interrupt = "bootstrap hub 2"
	out, err = s.release("", 30, "rollback", "--interrupt")
	if err != nil {
		t.Fatal(err)
	}
	s.expect(out, "打断 1 件", "已退回 "+built.old[:8])
	s.expectLive(built.old)
}

// turns counts what the device was really asked to run, by either version.
func (s *station) turns() string {
	return s.value(filepath.Join(s.home, "nodes", "workstation", "journal.db"), "SELECT count(*) FROM inbound_commands WHERE kind=?", protocol.MethodDispatchCommand)
}

func (s *station) eventually(what string, done func() bool) {
	s.Helper()
	for end := time.Now().Add(time.Minute); !done(); time.Sleep(200 * time.Millisecond) {
		if time.Now().After(end) {
			s.Fatalf("still waiting until %s", what)
		}
	}
}

func TestRollbackDoesNotRepeatWhatTheNewVersionDid(t *testing.T) {
	s := newStation(t)
	live, ctx := filepath.Join(s.home, "alex.db"), t.Context()
	db := s.open(live)
	mission := func(title string) domain.MissionID {
		t.Helper()
		m, _, err := db.CreateMission(ctx, domain.Mission{Title: title}, title, nil, nil, "owner")
		if err != nil {
			t.Fatal(err)
		}
		return m.ID
	}
	tiers, _ := json.Marshal([]domain.ModelTier{{ID: "fast", Name: "fast", Candidates: []domain.ModelCandidate{{Harness: "fake"}}}})
	if err := db.SetSystemState(ctx, "model_tiers", string(tiers)); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Hour)
	for _, tr := range []domain.Trigger{
		{Name: "付款提醒", Kind: "once", ScheduleExpr: "+1h"},
		{Name: "周报", Kind: "cron", ScheduleExpr: "0 9 * * 1"},
	} {
		tr.AgentID, tr.Enabled, tr.NextRunAt = "a", true, later
		if _, err := db.CreateTrigger(ctx, tr); err != nil {
			t.Fatal(err)
		}
	}
	waiting, parked := mission("检查灰度结果"), mission("整理素材")
	if _, err := db.ChangeControl(ctx, waiting, store.ControlChange{Now: time.Now(), State: store.MissionControl{Revision: 1, Phase: "waiting"}, Wait: &domain.Trigger{
		ID: "trg_wait", AgentID: "a", MissionID: waiting, Name: "等两小时", Kind: "condition", Prompt: "检查灰度结果", Enabled: true,
		ScheduleExpr: `{"kind":"time","at":"2026-01-01T00:00:00Z","instruction":"检查灰度结果"}`, NextRunAt: later}}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []domain.OutboxID{"obx_sent", "obx_waiting"} {
		if _, err := db.CreateOutbox(ctx, domain.OutboxEntry{ID: id, Channel: "feishu", IdempotencyKey: string(id), PayloadJSON: `{"chat_id":"c","text":"好了"}`}); err != nil {
			t.Fatal(err)
		}
	}
	_ = db.Close()
	if _, err := s.release("", 30, "--evidence", s.evidence(built.newer, built.next), "apply"); err != nil {
		t.Fatal(err)
	}
	folder, _ := s.record()
	original := filepath.Join(folder, "original", "alex.db")

	// Hours pass. The new version runs what is due, sends a reply that was
	// waiting, and does an instruction that had been waiting for its device.
	db = s.open(original)
	item, _, err := db.EnqueueMissionMailbox(ctx, parked, store.MissionMailboxItem{Instruction: "整理素材", AuthorID: "owner"})
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	item.Status = "done"
	done, _ := json.Marshal(item)
	s.change(live, "INSERT INTO instructions(id,source,mission_id,item,updated_at) VALUES(?,'mission',?,?,'2026-01-01T00:00:00Z')", item.ID, parked, string(done))
	s.change(live, "UPDATE outbox SET status='sent' WHERE id='obx_sent'")
	past := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano)
	s.change(original, "UPDATE triggers SET next_run_at=?", past)
	s.change(live, "UPDATE triggers SET next_run_at=? WHERE name<>'周报'", past)
	s.eventually("the new version has run two schedules and a wait", func() bool { return s.turns() == "3" })
	s.eventually("nothing is running", func() bool {
		return s.value(live, "SELECT (SELECT count(*) FROM sessions WHERE status<>'completed')+(SELECT count(*) FROM instructions WHERE status IN ('pending','in_flight'))") == "0"
	})

	out, err := s.release("", 30, "rollback")
	if err != nil {
		t.Fatal(err)
	}
	s.expect(out, "「付款提醒」", "「晨报」", "待核对")
	if strings.Contains(out, "周报") {
		t.Error("a schedule that has not run yet is reported as done")
	}
	s.expectLive(built.old)
	// Only the schedule that nobody has run yet is left to do.
	s.eventually("the old version runs what was missed", func() bool { return s.turns() != "3" })
	time.Sleep(3 * time.Second)
	if got := s.turns(); got != "4" {
		t.Errorf("the device was asked %s times, want 4", got)
	}
	for name, want := range map[string]string{"付款提醒": "0 1", "晨报": "1 1", "周报": "1 1", "等两小时": "0 1"} {
		if got := s.value(live, "SELECT enabled||' '||run_count FROM triggers WHERE name=?", name); got != want {
			t.Errorf("%s is %q, want %q", name, got, want)
		}
	}
	if next := s.value(live, "SELECT next_run_at FROM triggers WHERE name='晨报'"); next < time.Now().UTC().Format(time.RFC3339) {
		t.Errorf("晨报 is due again at %s", next)
	}
	if got := s.value(live, "SELECT group_concat(status) FROM (SELECT status FROM outbox ORDER BY id)"); got != "sent,pending" {
		t.Errorf("replies: %s", got)
	}
	db = s.open(live)
	defer func() { _ = db.Close() }()
	if c, err := db.Control(ctx, waiting); err != nil || c.Phase != "review" || !c.Asked || c.WaitID != "" {
		t.Errorf("the owner is not asked about the wait: %+v %v", c, err)
	}
	if items, err := db.ListMissionMailbox(ctx, parked); err != nil || len(items) != 1 || items[0].Status != "needs_review" || !items[0].Restored {
		t.Errorf("the owner is not asked about the instruction: %+v %v", items, err)
	}
}

// A version that reorganizes these tables can no longer be compared.
func TestRollbackPausesSchedulesItCannotCompare(t *testing.T) {
	s := newStation(t)
	if _, err := s.release("", 30, "--evidence", s.evidence(built.newer, built.next), "apply"); err != nil {
		t.Fatal(err)
	}
	folder, _ := s.record()
	live := filepath.Join(s.home, "alex.db")
	s.change(filepath.Join(folder, "original", "alex.db"), "UPDATE triggers SET next_run_at='2026-01-01T00:00:00Z'")
	s.change(live, "ALTER TABLE triggers RENAME COLUMN run_count TO times")
	out, err := s.release("", 30, "rollback")
	if err != nil {
		t.Fatal(err)
	}
	s.expect(out, "「晨报」", "停用")
	s.expectLive(built.old)
	if got := s.value(live, "SELECT enabled FROM triggers WHERE name='晨报'"); got != "0" {
		t.Error("a schedule that may have run already runs again")
	}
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
