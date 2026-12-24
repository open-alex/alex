package adapter

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// steerable is a Codex that has written its answer and then does as told when
// more words come in.
func steerable(t *testing.T, onSteer string) *CodexAdapter {
	t.Helper()
	a := NewCodexAdapter(script(t, `while read -r line; do
id=$(expr "$line" : '.*"id":\([0-9]*\)')
case "$line" in
*thread/start*) echo '{"id":'$id',"result":{"thread":{"id":"native"}}}' ;;
*turn/start*) echo '{"id":'$id',"result":{"turn":{"id":"tu"}}}'
	echo '{"method":"turn/started","params":{"turn":{"id":"tu"}}}'
	echo '{"method":"item/completed","params":{"item":{"type":"agentMessage","text":"写好的回答"}}}' ;;
*turn/steer*) `+onSteer+` ;;
esac; done`), "")
	t.Cleanup(func() { _ = a.Close(context.Background()) })
	startTurn(t, t.Context(), a, "")
	for limit := time.After(stopLimit); ; {
		select {
		case ev := <-a.Events():
			if ev.Kind == "delta" {
				return a
			}
		case <-limit:
			t.Fatal("no answer")
		}
	}
}

const codexDone = `echo '{"method":"turn/completed","params":{"turn":{"id":"tu","status":"completed"}}}'`

// Codex refuses words that come after it has finished. That used to fail the
// whole turn, and with it the answer it had already written.
func TestCodexKeepsItsAnswerWhenItRefusesMoreWords(t *testing.T) {
	t.Parallel()
	a := steerable(t, `echo '{"id":'$id',"error":{"code":-32600,"message":"no active turn to steer"}}'; `+codexDone)
	if err := a.Steer(t.Context(), "ses", "再加一个日期"); err == nil || !strings.Contains(err.Error(), "no active turn to steer") {
		t.Errorf("the refusal was kept back: %v", err)
	}
	if text, end := turnEnd(t, a); end.Kind != "completed" || text != "写好的回答" {
		t.Fatalf("the turn ended with %q and %+v", text, end)
	}
	expectNoMore(t, a)
}

// Only an answer from Codex tells whether it took the words in.
func TestCodexWordsCountOnceItHasAnswered(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		answer string
		taken  bool
	}{
		"taken":         {`sleep 0.3; echo '{"id":'$id',"result":{"turnId":"tu"}}'; ` + codexDone, true},
		"gone meantime": {`exit 0`, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := steerable(t, tc.answer)
			begun := time.Now()
			err := a.Steer(t.Context(), "ses", "再加一个日期")
			if (err == nil) != tc.taken || tc.taken && time.Since(begun) < 300*time.Millisecond {
				t.Fatalf("after %s: %v", time.Since(begun), err)
			}
		})
	}
}

// Words can come before Codex has named the turn. They are refused, not lost.
func TestCodexRefusesWordsBeforeTheTurnHasAName(t *testing.T) {
	t.Parallel()
	a := NewCodexAdapter(script(t, `read -r init; read -r thread; echo '{"id":2,"result":{"thread":{"id":"native"}}}'
read -r turn; sleep 1; echo '{"method":"turn/started","params":{"turn":{"id":"tu"}}}'
echo '{"method":"item/completed","params":{"item":{"type":"agentMessage","text":"完成"}}}'; `+codexDone+`; read -r end`), "")
	t.Cleanup(func() { _ = a.Close(context.Background()) })
	startTurn(t, t.Context(), a, "")
	for ev := range a.Events() {
		if ev.Kind == "started" {
			break
		}
	}
	if err := a.Steer(t.Context(), "ses", "再加一个日期"); err == nil {
		t.Fatal("words nobody read were reported as taken in")
	}
	if text, end := turnEnd(t, a); end.Kind != "completed" || text != "完成" {
		t.Fatalf("the turn ended with %q and %+v", text, end)
	}
}

// Codex keeps the tools of a server to itself until the model looks for one by
// name, and nobody looks for "alex_owner_request" to be reminded in a minute.
func TestCodexShowsAlexToolsFromTheStart(t *testing.T) {
	t.Parallel()
	const full = `"config":{"mcp_servers.alex.omit_tools_from":["deferred"]}`
	for _, tc := range []struct {
		method, resume, shim string
	}{
		{"thread/start", "", "alex"},
		{"thread/resume", "native", "alex"},
		{"thread/start", "", ""}, // Codex refuses a server it cannot start
	} {
		heard := filepath.Join(t.TempDir(), "heard")
		a := NewCodexAdapter(script(t, `while read -r line; do
case "$line" in *'"`+tc.method+`"'*) printf '%s' "$line" > "`+heard+`"; exit ;; esac; done`), tc.shim)
		if err := a.StartOrResume(t.Context(), protocol.AdapterStartRequest{SessionID: "ses", CWD: t.TempDir(), UserPrompt: "一分钟后叫我", ResumeRef: tc.resume, MCPSocketPath: "mcp.sock", CleanEnv: os.Environ()}); err != nil {
			t.Fatal(err)
		}
		turnEnd(t, a)
		got, err := os.ReadFile(heard)
		if err != nil || strings.Contains(string(got), full) != (tc.shim != "") {
			t.Errorf("%s with %q: %s %v", tc.method, tc.shim, got, err)
		}
		_ = a.Close(context.Background())
	}
}

// Codex refuses a thread that another of its programs has open, and a program
// stays around after its turn. A session that goes on with an earlier one's
// thread, as when Alex wakes up with fewer rights, used to fail on that.
func TestCodexGoesOnWithAThreadFromAnotherSession(t *testing.T) {
	t.Parallel()
	lock := filepath.Join(t.TempDir(), "writer")
	a := NewCodexAdapter(script(t, `trap 'rm -rf "`+lock+`"; exit' TERM
while read -r line; do
id=$(expr "$line" : '.*"id":\([0-9]*\)')
case "$line" in
*thread/start*|*thread/resume*) if mkdir "`+lock+`"; then echo '{"id":'$id',"result":{"thread":{"id":"native"}}}'
	else echo '{"id":'$id',"error":{"message":"thread native already has an active writer"}}'; fi ;;
*turn/start*) echo '{"method":"turn/started","params":{"turn":{"id":"tu"}}}'
	case "$line" in *慢慢来*) continue ;; esac
	echo '{"method":"item/completed","params":{"item":{"type":"agentMessage","text":"接着做"}}}'
	`+codexDone+` ;;
esac; done`), "")
	t.Cleanup(func() { _ = a.Close(context.Background()) })
	say := func(sid domain.SessionID, prompt, resume string) {
		t.Helper()
		if err := a.StartOrResume(t.Context(), protocol.AdapterStartRequest{SessionID: sid, CWD: t.TempDir(), UserPrompt: prompt, ResumeRef: resume, CleanEnv: os.Environ()}); err != nil {
			t.Fatal(err)
		}
	}
	say("first", "干活", "")
	for _, sid := range []domain.SessionID{"first", "woken", "after"} {
		if sid != "first" {
			say(sid, "干活", "native")
		}
		if text, end := turnEnd(t, a); end.Kind != "completed" || end.SessionID != sid || text != "接着做" {
			t.Fatalf("%s ended with %q and %+v", sid, text, end)
		}
	}

	say("after", "慢慢来", "native")
	for ev := range a.Events() {
		if ev.Kind == "started" {
			break
		}
	}
	say("too early", "干活", "native")
	if _, end := turnEnd(t, a); end.SessionID != "too early" || end.Kind != "error" {
		t.Fatalf("a running turn lost its thread: %+v", end)
	}
	expectNoMore(t, a)
}
