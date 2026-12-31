package node

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

func TestFindTakeover(t *testing.T) {
	root := realTemp(t)
	personal, home, work := filepath.Join(root, "personal"), filepath.Join(root, "alex"), filepath.Join(root, "work")
	t.Setenv("HOME", personal)
	for _, n := range natives {
		t.Setenv(n.variable, "")
	}
	writeTreeFile(t, filepath.Join(work, "file"), "")
	writeTreeFile(t, filepath.Join(home, "nodes", "a-file"), "")
	open := func(device string) *Journal {
		t.Helper()
		j, err := OpenJournal(t.Context(), filepath.Join(home, "nodes", device, "journal.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = j.Close() })
		return j
	}
	open("another")
	writeTreeFile(t, filepath.Join(home, "nodes", "broken", "journal.db"), "no database")
	writeTreeFile(t, filepath.Join(home, "nodes", "locked", "journal.db"), "")
	if err := os.Chmod(filepath.Join(home, "nodes", "locked", "journal.db"), 0); err != nil {
		t.Fatal(err)
	}
	journal := open("studio")
	nodeDir := filepath.Join(home, "nodes", "studio")
	record := func(sid, event, payload string) {
		t.Helper()
		if _, err := journal.AppendOutboundEvent(t.Context(), sid, event, payload); err != nil {
			t.Fatal(err)
		}
	}
	took := func(sid, command string) {
		t.Helper()
		if _, err := journal.TryRecordInboundCommand(t.Context(), command, sid, protocol.MethodDispatchCommand); err != nil {
			t.Fatal(err)
		}
	}
	// ran leaves the traces of one turn. Managed sessions name their skills.
	ran := func(sid string, kind domain.HarnessKind, managed bool, body string) (state string) {
		t.Helper()
		state = filepath.Join(personal, natives[kind].personal)
		if managed {
			d := Daemon{cfg: DaemonConfig{NodeDir: nodeDir}, grant: &protocol.WorkspaceGrant{Work: work}}
			p := protocol.DispatchCommandParams{Harness: kind, SessionID: domain.SessionID(sid), SkillDigest: protocol.SkillDigest(nil), CWD: work}
			var env []string
			var err error
			if kind == domain.HarnessCodex {
				env, _, err = d.managedCodex(t.Context(), p, work, nil)
			} else {
				env, err = d.managedText(&p, nil)
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, pair := range env {
				if value, ok := strings.CutPrefix(pair, natives[kind].variable+"="); ok {
					state = value
				}
			}
			record(sid, "session.environment", fmt.Sprintf(`{"digest":%q,"harness":%q}`, p.SkillDigest, kind))
		}
		if body != "" {
			writeTreeFile(t, filepath.Join(state, natives[kind].records, "2026", "rollout-1-ref-"+sid+".jsonl"), body)
		}
		took(sid, "cmd-"+sid)
		record(sid, protocol.EventSessionStarted, fmt.Sprintf(`{"cli_session_ref":"ref-%s"}`, sid))
		record(sid, protocol.EventSessionStarted, `{"worktree_path":""}`)
		record(sid, protocol.EventSessionCompleted, fmt.Sprintf(`{"command_id":"cmd-%s"}`, sid))
		return state
	}

	flat := fmt.Sprintf("{\"type\":\"summary\"}\n{\"cwd\":%q}\n", work)
	nested := fmt.Sprintf("{\"type\":\"session_meta\",\"payload\":{\"cwd\":%q}}\n", work)
	secure := filepath.Join(personal, ".claude")
	cc, codex, pi := ran("cc", domain.HarnessCC, true, flat), ran("codex", domain.HarnessCodex, true, nested), ran("pi", "pi", true, flat)
	// Codex packed this one, it has not been written to for a week.
	own := ran("own", domain.HarnessCodex, false, nested)
	packRecord(t, filepath.Join(own, natives[domain.HarnessCodex].records, "2026", "rollout-1-ref-own.jsonl"))
	for sid, want := range map[string]Takeover{
		"cc":    {Harness: "cc", Args: []string{"--resume", "ref-cc"}, Env: map[string]string{"CLAUDE_CONFIG_DIR": cc, "CLAUDE_SECURESTORAGE_CONFIG_DIR": secure}},
		"codex": {Harness: "codex", Args: []string{"resume", "ref-codex"}, Env: map[string]string{"CODEX_HOME": codex}},
		"pi":    {Harness: "pi", Args: []string{"--session", "ref-pi"}, Env: map[string]string{"PI_CODING_AGENT_DIR": pi}},
		"own":   {Harness: "codex", Args: []string{"resume", "ref-own"}},
	} {
		got, err := FindTakeover(t.Context(), home, domain.SessionID(sid))
		if err != nil || got.Harness != want.Harness || got.Dir != work || got.Running || !slices.Equal(got.Args, want.Args) || !maps.Equal(got.Env, want.Env) {
			t.Errorf("%s: %+v %v", sid, got, err)
		}
	}

	for _, step := range []struct {
		what    string
		do      func()
		running bool
	}{
		{"taken, and the program has not begun", func() { took("cc", "second") }, true},
		{"under way", func() {
			record("cc", protocol.EventSessionStarted, `{"cli_session_ref":"ref-cc","command_id":"second"}`)
		}, true},
		{"over", func() { record("cc", protocol.EventSessionError, `{"command_id":"second"}`) }, false},
	} {
		step.do()
		if got, err := FindTakeover(t.Context(), home, "cc"); err != nil || got.Running != step.running {
			t.Errorf("a turn %s: %+v %v", step.what, got, err)
		}
	}
	ran("cleared", domain.HarnessCC, true, "")
	ran("gone", domain.HarnessCC, true, fmt.Sprintf("{\"cwd\":%q}\n", filepath.Join(work, "merged")))
	for sid, want := range map[string]string{
		"cleared":   "找不到这段对话的记录",
		"gone":      filepath.Join(work, "merged"),
		"elsewhere": "broken", // where it may be, and nobody can tell
	} {
		if _, err := FindTakeover(t.Context(), home, domain.SessionID(sid)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", sid, err)
		}
	}
}

func TestTakeoverSaysThatTheConversationRunsElsewhere(t *testing.T) {
	home := t.TempDir()
	j, err := OpenJournal(t.Context(), filepath.Join(home, "nodes", "studio", "journal.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = j.Close() }()
	if _, err := FindTakeover(t.Context(), home, "elsewhere"); err == nil || !strings.Contains(err.Error(), "要在跑它的那台设备上运行") {
		t.Error(err)
	}
}

func TestTakeoverCommandWorksInAnotherTerminal(t *testing.T) {
	personal := t.TempDir()
	t.Setenv("HOME", personal)
	if got := takeoverCommand(filepath.Join(personal, ".alex", "nodes", "studio"), "ses_1"); strings.Contains(got, "ALEX_HOME") || !strings.HasSuffix(got, " node resume ses_1") {
		t.Error(got)
	}
	if got := takeoverCommand(filepath.Join(personal, "alex data", "nodes", "studio"), "ses_1"); !strings.HasPrefix(got, "ALEX_HOME='"+personal+"/alex data' ") {
		t.Error(got)
	}
}

func packRecord(t *testing.T, path string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	enc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = errors.Join(os.WriteFile(path+".zst", enc.EncodeAll(raw, nil), 0o600), os.Remove(path)); err != nil {
		t.Fatal(err)
	}
}
