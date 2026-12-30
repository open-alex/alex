package main

import (
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/hub"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/testprog"
)

// This binary is alex when a test starts it that way. Going on in a terminal
// replaces the process, which the test itself would not survive.
func TestMain(m *testing.M) {
	if os.Getenv("ALEX_TEST_AS_PROGRAM") != "" {
		main()
		return
	}
	os.Exit(m.Run())
}

const claudeStandIn = `#!/bin/sh
[ "$1" = --version ] && { echo "2.1.0 (Claude Code)"; exit; }
[ "$1" = --resume ] && { echo "接上了 $2"; exit; }
mkdir -p "$HOME/.claude/projects/work"
printf '{"cwd":"%s"}\n' "$(pwd)" > "$HOME/.claude/projects/work/native.jsonl"
echo '{"type":"system","subtype":"init","session_id":"native"}'
echo '{"type":"result","result":"写好了"}'
`

func TestGoingOnInATerminalTellsTheHub(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := testprog.WriteFile(filepath.Join(root, "claude"), []byte(claudeStandIn), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", root)
	t.Setenv("PATH", root+":/usr/bin:/bin")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// An address nobody asked for must never be tried, so any other one is dead.
	terminal := func(home string, args ...string) string {
		cmd := exec.Command(program, append([]string{"node", "resume"}, args...)...)
		cmd.Env = append(os.Environ(), "ALEX_TEST_AS_PROGRAM=1", "ALEX_HOME="+home, "ALEX_HUB=http://"+freeLoopbackAddr(t))
		out, _ := cmd.CombinedOutput()
		return string(out)
	}

	for _, where := range []string{"next to the Hub", "on another computer"} {
		t.Run(where, func(t *testing.T) {
			home, device := t.TempDir(), t.TempDir()
			command(t, home, "init")
			args := []string{"--local-harnesses", "cc"}
			if where != "next to the Hub" {
				args = []string{"--local-node=false"}
			}
			s := serve(t, home, args...)
			if where == "next to the Hub" {
				device = home
			} else {
				s.until("the Hub", func() bool { return httpDoJSON(t.Context(), http.MethodGet, s.url+"/healthz", nil, nil) == nil })
				var made struct {
					Code string `json:"pairing_token"`
				}
				if err := requestJSON(t.Context(), http.MethodPost, s.url+"/api/v1/nodes/pair/tokens", map[string]string{"node_name": "书房电脑", "node_id": "study"}, &made, true); err != nil {
					t.Fatal(err)
				}
				defer s.up(device, "--harnesses", "cc", "--node-id", "study", "--name", "书房电脑", "--hub-url", s.url, "--pair-token", made.Code)()
			}
			s.until("the device", s.online)
			turn := func() (thread domain.ThreadID, session string) {
				t.Helper()
				var sent hub.SendResult
				if err := requestJSON(t.Context(), http.MethodPost, s.url+"/api/v1/chat/send", hub.SendRequest{
					Channel: "web", ExternalChatID: "main", Harness: domain.HarnessCC, Prompt: "写一份说明", CWD: root,
				}, &sent, true); err != nil {
					t.Fatal(err)
				}
				return sent.ThreadID, string(sent.SessionID)
			}
			state := func(thread domain.ThreadID) string {
				t.Helper()
				var detail struct{ Session struct{ Status string } }
				if err := httpDoJSON(t.Context(), http.MethodGet, s.url+"/api/v1/threads/"+string(thread), nil, &detail); err != nil {
					t.Fatal(err)
				}
				return detail.Session.Status
			}
			first, one := turn()
			second, two := turn()
			for _, th := range []domain.ThreadID{first, second} {
				s.until("the answer", func() bool { return state(th) == "completed" })
			}

			if out := terminal(device, one); !strings.Contains(out, "接上了 native") {
				t.Fatal(out)
			}
			if got := state(first); got != "detached_external" {
				t.Errorf("the page still takes sentences for a conversation that is %q", got)
			}
			err := requestJSON(t.Context(), http.MethodPost, s.url+"/api/v1/chat/send", hub.SendRequest{Channel: "web", ExternalChatID: "main", ThreadID: first, Prompt: "再来一句"}, nil, true)
			if err == nil {
				t.Error("the Hub wrote to a conversation that goes on in a terminal")
			}

			s.stop()
			if out := terminal(device, two); strings.Contains(out, "接上了") || !strings.Contains(out, "没能告诉 Hub") || !strings.Contains(out, "--now") {
				t.Errorf("went on although the Hub does not know: %s", out)
			}
			for _, args := range [][]string{{two, "--now"}, {"--now", two}} {
				if out := terminal(device, args...); !strings.Contains(out, "接上了 native") || !strings.Contains(out, "没能告诉 Hub") {
					t.Errorf("%v: %s", args, out)
				}
			}
		})
	}
}

// A newer Codex opens conversations in a server that it shares and that stays.
func TestCodexInATerminalLeavesNothingBehind(t *testing.T) {
	for help, want := range map[string]string{"--remote <ADDR>\n--no-daemon": "resume native --no-daemon", "--remote <ADDR>": "resume native"} {
		program := filepath.Join(t.TempDir(), "codex")
		if err := testprog.WriteFile(program, []byte("#!/bin/sh\necho '"+help+"'\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		got := resumeArgs(t.Context(), program, node.Takeover{Harness: domain.HarnessCodex, Args: []string{"resume", "native"}})
		if strings.Join(got, " ") != want {
			t.Errorf("%q: %q", help, got)
		}
	}
}
