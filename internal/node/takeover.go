package node

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/history"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// native is where an executor keeps its settings and the records of its sessions.
type native struct{ variable, personal, records string }

var natives = map[domain.HarnessKind]native{
	domain.HarnessCC:    {"CLAUDE_CONFIG_DIR", ".claude", "projects"},
	domain.HarnessCodex: {"CODEX_HOME", ".codex", "sessions"},
	domain.HarnessPi:    {"PI_CODING_AGENT_DIR", ".pi/agent", "sessions"},
}

// own is the owner's settings directory, as opposed to one Alex manages.
func (n native) own() (string, error) {
	if dir := os.Getenv(n.variable); dir != "" {
		return dir, nil
	}
	home, err := os.UserHomeDir()
	return filepath.Join(home, n.personal), err
}

// managedState is the settings directory of a session with managed capabilities,
// below a home of its own.
func managedState(nodeDir string, sid domain.SessionID, digest string, kind domain.HarnessKind) (home, state string, err error) {
	base, err := filepath.EvalSymlinks(nodeDir)
	if err != nil {
		return "", "", err
	}
	if base, err = filepath.Abs(base); err != nil {
		return "", "", err
	}
	if kind == domain.HarnessCodex {
		home = filepath.Join(base, "managed", domain.ComputeHash(string(sid), digest))
		return home, filepath.Join(home, "codex"), nil
	}
	home = filepath.Join(base, "managed", domain.ComputeHash(string(sid), digest, string(kind)))
	return home, filepath.Join(home, "state"), nil
}

// Takeover is what it takes to go on with a session in the executor's own program.
type Takeover struct {
	Device  string             `json:"-"` // the folder of the device it ran on
	Harness domain.HarnessKind `json:"harness"`
	Args    []string           `json:"args"`
	Dir     string             `json:"dir"`
	Env     map[string]string  `json:"env,omitempty"`
	Running bool               `json:"running,omitempty"` // no end of its last turn is on record
}

// FindTakeover looks for a session among the devices kept in this home.
func FindTakeover(ctx context.Context, home string, sid domain.SessionID) (Takeover, error) {
	var unread error
	devices, _ := os.ReadDir(filepath.Join(home, "nodes"))
	for _, device := range devices {
		dir := filepath.Join(home, "nodes", device.Name())
		if _, err := os.Stat(filepath.Join(dir, "journal.db")); err != nil {
			continue
		}
		ref, managed, running, err := lastTurn(ctx, dir, sid)
		if err == nil {
			t, err := takeover(dir, sid, ref, managed)
			t.Device, t.Running = dir, running
			return t, err
		}
		if !errors.Is(err, sql.ErrNoRows) {
			unread = errors.Join(unread, fmt.Errorf("%s: %w", dir, err))
		}
	}
	if unread != nil {
		return Takeover{}, say.Errorf("在 %s 里没有找到这段对话。有设备的记录读不出来，它可能在里面：%v", home, unread)
	}
	return Takeover{}, say.Errorf("在 %s 里没有找到这段对话。这条命令要在跑它的那台设备上运行", home)
}

// lastTurn reads what a device noted about a session. The turn it took last goes on
// until its end is on record. A program may be slow to begin, so its start says little.
func lastTurn(ctx context.Context, nodeDir string, sid domain.SessionID) (ref, managed string, running bool, err error) {
	db, err := sql.Open("sqlite", "file:"+filepath.Join(nodeDir, "journal.db")+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return "", "", false, err
	}
	defer func() { _ = db.Close() }()
	err = db.QueryRowContext(ctx, `SELECT json_extract(payload_json,'$.cli_session_ref') AS ref,
 COALESCE((SELECT payload_json FROM outbound_events WHERE session_id=?1 AND event_type='session.environment' ORDER BY node_event_seq DESC LIMIT 1),''),
 COALESCE((SELECT command_id FROM inbound_commands WHERE session_id=?1 AND kind=?5 ORDER BY rowid DESC LIMIT 1),'') NOT IN
 (SELECT COALESCE(json_extract(payload_json,'$.command_id'),'') FROM outbound_events WHERE session_id=?1 AND event_type IN (?3,?4))
 FROM outbound_events WHERE session_id=?1 AND event_type=?2 AND ref<>'' ORDER BY node_event_seq DESC LIMIT 1`,
		sid, protocol.EventSessionStarted, protocol.EventSessionCompleted, protocol.EventSessionError, protocol.MethodDispatchCommand).Scan(&ref, &managed, &running)
	return ref, managed, running, err
}

// statesOf is where the executors keep the records of a session. managed is the
// environment that it was last given, empty if it had none of its own.
func statesOf(nodeDir string, sid domain.SessionID, managed string) (states map[domain.HarnessKind]string, err error) {
	states = map[domain.HarnessKind]string{}
	if managed != "" {
		var env struct {
			Digest  string             `json:"digest"`
			Harness domain.HarnessKind `json:"harness"`
		}
		if err = json.Unmarshal([]byte(managed), &env); err == nil {
			_, states[env.Harness], err = managedState(nodeDir, sid, env.Digest, env.Harness)
		}
		return states, err
	}
	for kind, n := range natives {
		if states[kind], err = n.own(); err != nil {
			return nil, err
		}
	}
	return states, nil
}

func takeover(nodeDir string, sid domain.SessionID, ref, managed string) (t Takeover, err error) {
	states, err := statesOf(nodeDir, sid, managed)
	if err != nil {
		return t, err
	}
	for kind, state := range states {
		n := natives[kind]
		if t.Dir = recordedDir(filepath.Join(state, n.records), ref); t.Dir == "" {
			continue
		}
		t.Harness = kind
		t.Args = map[domain.HarnessKind][]string{
			domain.HarnessCC: {"--resume", ref}, domain.HarnessCodex: {"resume", ref}, domain.HarnessPi: {"--session", ref},
		}[kind]
		if managed != "" {
			t.Env = map[string]string{n.variable: state}
			if kind == domain.HarnessCC {
				if t.Env["CLAUDE_SECURESTORAGE_CONFIG_DIR"], err = n.own(); err != nil {
					return t, err
				}
			}
		}
		if !isDir(t.Dir) {
			return t, say.Errorf("这段对话原来的目录已经不在了：%s。可以在网页上接着说", t.Dir)
		}
		return t, nil
	}
	return t, say.Errorf("找不到这段对话的记录，可能已经被清掉了。可以在网页上接着说")
}

// recordedDir finds a session's own record and reads which directory it ran in.
// Every executor puts the session's ID at the end of the file name.
func recordedDir(records, ref string) (dir string) {
	eachRecord(records, ref, func(path string) bool {
		file, err := history.OpenRecord(path)
		if err != nil {
			return true
		}
		defer func() { _ = file.Close() }()
		for lines := json.NewDecoder(file); dir == ""; {
			var line struct {
				Cwd     string
				Payload struct{ Cwd string }
			}
			if lines.Decode(&line) != nil {
				return true
			}
			dir = line.Cwd + line.Payload.Cwd
		}
		return false
	})
	return dir
}

// eachRecord goes through the files that may be a session's own record, until told
// to stop.
func eachRecord(records, ref string, next func(path string) bool) {
	_ = filepath.WalkDir(records, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return nil
		}
		if name, ok := history.RecordName(entry.Name()); !ok || !strings.HasSuffix(name, ref) || next(path) {
			return nil
		}
		return fs.SkipAll
	})
}

var plainPath = regexp.MustCompile(`^[\w./-]+$`)

// takeoverCommand is what the owner types on this device to go on with a session
// in a terminal. The service may run with another PATH and home than the terminal.
func takeoverCommand(nodeDir string, sid domain.SessionID) string {
	personal, _ := os.UserHomeDir()
	short := func(path string) string {
		if rest, ok := strings.CutPrefix(path, personal+"/"); ok && personal != "" && plainPath.MatchString(rest) {
			return "~/" + rest
		}
		if plainPath.MatchString(path) {
			return path
		}
		return "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
	}
	command := "alex"
	if exe, err := os.Executable(); err == nil {
		command = short(exe)
	}
	command += " node resume " + string(sid)
	if home := filepath.Dir(filepath.Dir(nodeDir)); home != filepath.Join(personal, ".alex") {
		command = "ALEX_HOME=" + short(home) + " " + command
	}
	return command
}

// Working counts what the program there, which runs as pid since then, would have cut off:
// the sessions whose turn it took and has not ended yet, and what must be finished first.
// What can be done again is not among them. An older program only writes down its checks.
func Working(ctx context.Context, nodeDir string, pid int, since time.Time) (n int, err error) {
	var now finishingFile
	raw, e := os.ReadFile(finishingPath(nodeDir))
	tells := e == nil && json.Unmarshal(raw, &now) == nil && now.Pid == pid
	db, err := sql.Open("sqlite", "file:"+filepath.Join(nodeDir, "journal.db")+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return 0, err
	}
	defer func() { _ = db.Close() }()
	err = db.QueryRowContext(ctx, `SELECT count(DISTINCT c.session_id)+(SELECT count(*) FROM inbound_commands WHERE NOT ?6 AND kind=?5 AND status='accepted') FROM inbound_commands c WHERE c.kind=?1 AND julianday(c.received_at)>=julianday(?2)
 AND c.rowid=(SELECT max(rowid) FROM inbound_commands WHERE session_id=c.session_id AND kind=?1)
 AND c.command_id NOT IN (SELECT COALESCE(json_extract(payload_json,'$.command_id'),'') FROM outbound_events WHERE session_id=c.session_id AND event_type IN (?3,?4))`,
		protocol.MethodDispatchCommand, since.UTC().Format(time.RFC3339), protocol.EventSessionCompleted, protocol.EventSessionError, protocol.MethodProjectJob, tells).Scan(&n)
	if tells {
		n += len(now.List)
	}
	return n, err
}
