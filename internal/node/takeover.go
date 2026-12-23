package node

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/open-alex/alex/internal/domain"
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
	Harness domain.HarnessKind `json:"harness"`
	Args    []string           `json:"args"`
	Dir     string             `json:"dir"`
	Env     map[string]string  `json:"env,omitempty"`
	Running bool               `json:"running,omitempty"` // no end of its last turn is on record
}

// FindTakeover looks for a session among the devices kept in this home.
func FindTakeover(ctx context.Context, home string, sid domain.SessionID) (Takeover, error) {
	devices, _ := os.ReadDir(filepath.Join(home, "nodes"))
	for _, device := range devices {
		dir := filepath.Join(home, "nodes", device.Name())
		if _, err := os.Stat(filepath.Join(dir, "journal.db")); err != nil {
			continue
		}
		if t, err := takeover(ctx, dir, sid); !errors.Is(err, sql.ErrNoRows) {
			return t, err
		}
	}
	return Takeover{}, say.Errorf("在 %s 里没有找到这段对话。这条命令要在跑它的那台设备上运行", home)
}

func takeover(ctx context.Context, nodeDir string, sid domain.SessionID) (t Takeover, err error) {
	db, err := sql.Open("sqlite", "file:"+filepath.Join(nodeDir, "journal.db")+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return t, err
	}
	defer func() { _ = db.Close() }()
	var ref, managed, last string
	if err = db.QueryRowContext(ctx, `SELECT json_extract(payload_json,'$.cli_session_ref') AS ref,
 COALESCE((SELECT payload_json FROM outbound_events WHERE session_id=?1 AND event_type='session.environment' ORDER BY node_event_seq DESC LIMIT 1),''),
 (SELECT event_type FROM outbound_events WHERE session_id=?1 AND event_type IN (?2,?3,?4) ORDER BY node_event_seq DESC LIMIT 1)
 FROM outbound_events WHERE session_id=?1 AND event_type=?2 AND ref<>'' ORDER BY node_event_seq DESC LIMIT 1`,
		sid, protocol.EventSessionStarted, protocol.EventSessionCompleted, protocol.EventSessionError).Scan(&ref, &managed, &last); err != nil {
		return t, err
	}
	t.Running = last == protocol.EventSessionStarted

	states := map[domain.HarnessKind]string{}
	if managed != "" {
		var env struct {
			Digest  string             `json:"digest"`
			Harness domain.HarnessKind `json:"harness"`
		}
		if err = json.Unmarshal([]byte(managed), &env); err != nil {
			return t, err
		}
		if _, states[env.Harness], err = managedState(nodeDir, sid, env.Digest, env.Harness); err != nil {
			return t, err
		}
	} else {
		for kind, n := range natives {
			if states[kind], err = n.own(); err != nil {
				return t, err
			}
		}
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
	_ = filepath.WalkDir(records, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(entry.Name(), ref+".jsonl") {
			return nil
		}
		file, err := os.Open(path)
		if err != nil {
			return nil
		}
		defer func() { _ = file.Close() }()
		for lines := json.NewDecoder(file); dir == ""; {
			var line struct {
				Cwd     string
				Payload struct{ Cwd string }
			}
			if lines.Decode(&line) != nil {
				return nil
			}
			dir = line.Cwd + line.Payload.Cwd
		}
		return fs.SkipAll
	})
	return dir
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
