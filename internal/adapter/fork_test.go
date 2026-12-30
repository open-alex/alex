package adapter

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

const claudeAnswers = `echo '{"type":"system","subtype":"init","session_id":"branch"}'
echo '{"type":"assistant","uuid":"first","message":{"content":[{"type":"tool_use","id":"t","name":"Read"}]}}'
echo '{"type":"assistant","uuid":"helper","parent_tool_use_id":"t","message":{"content":[{"type":"text","text":"查完了"}]}}'
echo '{"type":"assistant","uuid":"last","message":{"content":[{"type":"text","text":"好"}]}}'
echo '{"type":"result","result":"好"}'`

func TestAForkKeepsWhatWasSaidUpToATurn(t *testing.T) {
	t.Parallel()
	fork := func(at string) *protocol.Fork { return &protocol.Fork{Ref: "native", At: at, Note: "带来的记录"} }
	codex := func(heard, refuses string) string {
		return `while read -r line; do printf '%s\n' "$line" >>"` + heard + `"
id=$(expr "$line" : '.*"id":\([0-9]*\)')
case "$line" in
*'"thread/fork"'*) ` + refuses + `echo '{"id":'$id',"result":{"thread":{"id":"branch"}}}' ;;
*'"thread/start"'*) echo '{"id":'$id',"result":{"thread":{"id":"new"}}}' ;;
*turn/start*) echo '{"method":"turn/started","params":{"turn":{"id":"last"}}}'
	echo '{"method":"item/completed","params":{"item":{"type":"agentMessage","text":"好"}}}'
	` + codexDone + ` ;;
esac; done`
	}
	claude := func(heard, refuses string) string {
		return `printf '%s\n' "$*" >>"` + heard + `"; ` + refuses + claudeAnswers
	}
	for name, tc := range map[string]struct {
		make    func(heard, refuses string) string
		refuses string
		at      string
		has     []string
		not     string
		opened  string
	}{
		"codex":            {make: codex, at: "turn-1", has: []string{`"threadId":"native"`, `"lastTurnId":"turn-1"`, `"excludeTurns":true`}, not: "带来的记录", opened: "branch"},
		"codex, all":       {make: codex, has: []string{`"thread/fork"`}, not: "lastTurnId", opened: "branch"},
		"codex, it cannot": {make: codex, at: "gone", refuses: `echo '{"id":'$id',"error":{"message":"turn not found: gone"}}'; continue; `, has: []string{`"thread/start"`, "带来的记录"}, opened: "new"},
		"claude":           {make: claude, at: "turn-1", has: []string{"--resume native --fork-session --resume-session-at turn-1"}, opened: "branch"},
		"claude, all":      {make: claude, has: []string{"--resume native --fork-session"}, not: "--resume-session-at", opened: "branch"},
		"claude, it cannot": {make: claude, at: "gone", refuses: `case "$*" in *--fork-session*) echo '{"type":"result","subtype":"error_during_execution","is_error":true,"errors":["No message found with message.uuid of: gone"]}'; exit 1 ;; esac
`, has: []string{"--resume native"}, opened: "branch"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			heard := filepath.Join(t.TempDir(), "heard")
			var a protocol.HarnessAdapter
			if strings.HasPrefix(name, "codex") {
				a = NewCodexAdapter(script(t, tc.make(heard, tc.refuses)), "")
			} else {
				a = NewClaudeAdapter(script(t, tc.make(heard, tc.refuses)), "")
			}
			events := turn(t, a, protocol.AdapterStartRequest{Fork: fork(tc.at)})
			var opened, ended string
			told := false
			for _, ev := range events {
				switch ev.Kind {
				case "started":
					opened = ev.CLISessionID
				case "message":
					ended = ev.Turn
				case "activity":
					told = told || ev.ToolKind == protocol.ActivityNotice
				}
			}
			if opened != tc.opened || ended != "last" || told != (tc.refuses != "") {
				t.Fatalf("opened %q, ended with %q, told %v", opened, ended, told)
			}
			raw, err := os.ReadFile(heard)
			if err != nil {
				t.Fatal(err)
			}
			for _, part := range tc.has {
				if !strings.Contains(string(raw), part) {
					t.Errorf("no %s in %s", part, raw)
				}
			}
			if tc.not != "" && strings.Contains(string(raw), tc.not) {
				t.Errorf("%s in %s", tc.not, raw)
			}
			if name == "claude, it cannot" {
				if lines := strings.Count(string(raw), "--output-format"); lines != 2 || strings.Count(string(raw), "--fork-session") != 1 {
					t.Errorf("Claude was started like this: %s", raw)
				}
			}
		})
	}
}

// Quota, a refused login and the like say nothing about the session that is forked.
func TestALimitIsNoReasonToGiveUpAFork(t *testing.T) {
	t.Parallel()
	a := NewClaudeAdapter(script(t, `echo '{"type":"system","subtype":"init","session_id":"branch"}'
echo '{"type":"result","is_error":true,"api_error_status":429,"result":"API Error: 429 rate limit"}'; exit 1`), "")
	closeAfter(t, a)
	if err := a.StartOrResume(t.Context(), protocol.AdapterStartRequest{SessionID: "ses", CWD: t.TempDir(), UserPrompt: "干活", CleanEnv: os.Environ(), Fork: &protocol.Fork{Ref: "native", Note: "记录"}}); err != nil {
		t.Fatal(err)
	}
	for ev := range a.Events() {
		if ev.Kind == "activity" && ev.ToolKind == protocol.ActivityNotice {
			t.Fatalf("it began afresh: %+v", ev)
		}
		if ev.Kind == "error" {
			if !ev.ErrorClass.Limited() {
				t.Fatalf("%+v", ev)
			}
			return
		}
	}
}

func TestTheFakeForksLikeTheOthers(t *testing.T) {
	t.Parallel()
	a := NewFakeAdapter("")
	say := func(sid domain.SessionID, resume string, fork *protocol.Fork, words string) (text, at string) {
		if err := a.StartOrResume(t.Context(), protocol.AdapterStartRequest{SessionID: sid, ResumeRef: resume, Fork: fork, UserPrompt: words}); err != nil {
			t.Fatal(err)
		}
		for ev := range a.Events() {
			if ev.Kind == "message" {
				text, at = ev.Text, ev.Turn
			}
			if ev.Kind == "completed" {
				break
			}
		}
		return text, at
	}
	_, first := say("one", "", nil, "红狐")
	_, _ = say("one", "fake_one", nil, "蓝鲸")
	for at, want := range map[string]bool{first: false, "": true} {
		got, _ := say(domain.SessionID("branch"+at), "", &protocol.Fork{Ref: "fake_one", At: at}, "[FAKE:RECALL]")
		if !strings.Contains(got, "红狐") || strings.Contains(got, "蓝鲸") != want {
			t.Errorf("after %q: %s", at, got)
		}
	}
	if got, _ := say("lost", "", &protocol.Fork{Ref: "fake_nobody", Note: "记录里有红狐"}, "[FAKE:NOTE]"); !strings.Contains(got, "记录里有红狐") {
		t.Errorf("without the note: %s", got)
	}
}
