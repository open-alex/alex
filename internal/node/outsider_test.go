package node

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/adapter"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/testprog"
)

// groupDevice is a device whose owner has everything there is to have at home.
func groupDevice(t *testing.T) *Daemon {
	t.Helper()
	newLab(t)
	t.Setenv("ALEX_TOKEN", "MARK-TOKEN")
	d, err := NewDaemon(t.Context(), DaemonConfig{NodeDir: t.TempDir(), NodeName: "d", HubWSURL: "ws://hub.example/ws", Adapters: map[domain.HarnessKind]protocol.HarnessAdapter{
		domain.HarnessFake: adapter.NewFakeAdapter(""),
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close(context.Background()) })
	return d
}

// noAccount is what a gateway says in front of several accounts, on either executor.
const noAccount = "503 no eligible upstream account is currently available; the earliest account is expected to be available at 2026-12-23T04:27:01Z"

func question(id, thread, text string, tools ...string) protocol.OutsiderParams {
	return protocol.OutsiderParams{
		Asked: protocol.Asked{By: protocol.ByOutsider, Tools: tools},
		Turn: protocol.DispatchCommandParams{
			CommandID: id, SessionID: domain.SessionID("ses_" + thread), ThreadID: domain.ThreadID(thread), Harness: domain.HarnessFake, UserPrompt: text,
			ResumeRef: "fake_ses_" + thread, PermissionMode: domain.PermBypass, CWD: "/", ScopeRoots: []string{"/"},
		},
		Before: "MARK-BEFORE",
	}
}

func askOutside(t *testing.T, d *Daemon, q protocol.OutsiderParams) protocol.OutsiderResult {
	t.Helper()
	got, err := d.answerOutsider(q)
	if err != nil {
		t.Fatal(err)
	}
	return got.(protocol.OutsiderResult)
}

func TestOutsiderTurnHasNothingOfTheOwners(t *testing.T) {
	d := groupDevice(t)
	got := askOutside(t, d, question("q1", "thr_1", "[FAKE:ECHO_ENV]"))
	home, _ := roomOf("thr_1")
	if !strings.Contains(got.Text, "HOME="+home) || strings.Contains(got.Text, "ALEX_") || len(marks(got.Text)) > 0 {
		t.Errorf("its environment: %s %s", got.Text, got.Failed)
	}
	// What the dispatch says of the directory and the rights does not count here.
	if got = askOutside(t, d, question("q2", "thr_1", "where am I")); !strings.Contains(got.Text, "cwd="+home) {
		t.Errorf("it works in %s", got.Text)
	}
	if got = askOutside(t, d, question("q3", "thr_1", "[FAKE:TIER]")); !strings.Contains(got.Text, "plan") {
		t.Errorf("it got %s", got.Text)
	}
	if got = askOutside(t, d, question("q4", "thr_1", `[FAKE:TOOL:alex_im_search:{"query":"x"}]`, "alex_kb_search")); !strings.Contains(got.Text, "no such tool here") {
		t.Errorf("a tool outside its list: %+v", got)
	}
	// One of its list goes to the Hub, which is not there now.
	if got = askOutside(t, d, question("q5", "thr_1", `[FAKE:TOOL:alex_kb_search:{"query":"x"}]`, "alex_kb_search")); !strings.Contains(got.Text, "node disconnected from Hub") {
		t.Errorf("a tool of its list: %+v", got)
	}
	if got = askOutside(t, d, question("q6", "thr_1", "[FAKE:APPROVAL]")); got.Text != "" || got.Class != domain.ErrPolicyBlocked {
		t.Errorf("a step that needs a yes: %+v", got)
	}
	if got = askOutside(t, d, question("q7", "thr_1", "[FAKE:FAIL:rate_limit:0:slow down]")); got.Text != "" || got.Class != domain.ErrRateLimit || got.Failed != "slow down" {
		t.Errorf("a failure: %+v", got)
	}
	if got = askOutside(t, d, question("q9", "thr_1", "[FAKE:FAIL:api_5xx:0:"+noAccount+"]")); got.Class != domain.ErrQuotaExhaust || got.Resets != 1798000021 {
		t.Errorf("no account is left: %+v", got)
	}
	for _, by := range []string{protocol.ByOwner, protocol.ByTask, ""} {
		q := question("q8", "thr_1", "x")
		q.Asked.By = by
		if _, err := d.answerOutsider(q); err == nil {
			t.Errorf("answered for %q", by)
		}
	}
}

func TestOutsiderTurnGoesOnWhereItWas(t *testing.T) {
	d := groupDevice(t)
	askOutside(t, d, question("q1", "thr_1", "pears"))
	askOutside(t, d, question("q1", "thr_2", "plums"))
	got := askOutside(t, d, question("q2", "thr_1", "[FAKE:RECALL]"))
	if !strings.Contains(got.Text, "pears") || strings.Contains(got.Text, "plums") {
		t.Errorf("it remembers %s", got.Text)
	}
	if got = askOutside(t, d, question("q3", "thr_1", "[FAKE:NOTE]")); strings.Contains(got.Text, "MARK-BEFORE") {
		t.Error("it is told what it knows")
	}
	// Nothing is left once the group is gone, and then it has to be told.
	if _, err := d.leaveOutsider(protocol.LeaveOutsiderParams{ThreadID: "thr_1", Close: true}); err != nil {
		t.Fatal(err)
	}
	if home, _ := roomOf("thr_1"); isDir(home) {
		t.Error("the room is still there")
	}
	if got = askOutside(t, d, question("q4", "thr_1", "[FAKE:NOTE][FAKE:RECALL]")); strings.Contains(got.Text, "pears") {
		t.Errorf("it remembers %s", got.Text)
	}
	if _, err := d.leaveOutsider(protocol.LeaveOutsiderParams{ThreadID: "thr_1", Close: true}); err != nil {
		t.Fatal(err)
	}
	if got = askOutside(t, d, question("q5", "thr_1", "[FAKE:NOTE]")); !strings.Contains(got.Text, "MARK-BEFORE") {
		t.Errorf("it was not told: %s", got.Text)
	}
}

func TestOutsiderQuestionIsAnsweredOnce(t *testing.T) {
	d := groupDevice(t)
	got := make(chan protocol.OutsiderResult, 4)
	put := func(q protocol.OutsiderParams) {
		go func() {
			r, err := d.answerOutsider(q)
			if err != nil {
				t.Error(err)
				got <- protocol.OutsiderResult{}
				return
			}
			got <- r.(protocol.OutsiderResult)
		}()
	}
	running := func(id string) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			d.mu.Lock()
			turn := d.outsiders["thr_1"]
			d.mu.Unlock()
			if turn != nil && turn.question == id {
				return
			}
		}
		t.Fatalf("%s does not run", id)
	}
	late := question("q1", "thr_1", "[FAKE:SLOW] pears")
	late.Limit = 300 * time.Millisecond
	put(late)
	put(late) // the Hub came back and asks again
	for range 2 {
		if r := <-got; r.Class != domain.ErrTimeout {
			t.Errorf("%+v", r)
		}
	}
	if r := askOutside(t, d, late); r.Class != domain.ErrTimeout {
		t.Errorf("%+v", r)
	}
	q := question("q2", "thr_1", "[FAKE:RECALL]")
	for range 2 {
		if r := askOutside(t, d, q); strings.Count(r.Text, "pears") != 1 || r.CostUSD == nil || *r.CostUSD != 0.001 {
			t.Errorf("missing or duplicated answer and price: %+v", r)
		}
	}

	put(question("q3", "thr_1", "[FAKE:SLOW]"))
	running("q3")
	if r := askOutside(t, d, question("q4", "thr_1", "and now")); !strings.Contains(r.Text, "and now") {
		t.Errorf("%+v", r)
	}
	if r := <-got; r.Text != "" || r.Class != domain.ErrNotRun { // one room, one turn
		t.Errorf("both ran: %+v", r)
	}
	put(question("q5", "thr_1", "[FAKE:SLOW]"))
	running("q5")
	if _, err := d.leaveOutsider(protocol.LeaveOutsiderParams{ThreadID: "thr_1"}); err != nil {
		t.Fatal(err)
	}
	if r := <-got; r.Text != "" || r.Class != domain.ErrNotRun {
		t.Errorf("it was not stopped: %+v", r)
	}
}

func TestADeviceSaysWhichAddressIsHis(t *testing.T) {
	d := groupDevice(t)
	bin := t.TempDir()
	says := func(name, body string) string {
		t.Helper()
		file := filepath.Join(bin, name)
		if err := testprog.WriteFile(file, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		return file
	}
	claude := func(address string) string {
		return says("claude", `echo '{"loggedIn":true,"authMethod":"claude.ai","email":"`+address+`"}'`)
	}
	codex := says("codex", `while read -r line; do case "$line" in *account/read*) echo '{"id":2,"result":{"account":{"type":"chatgpt","email":"second@example.com"}}}';; esac; done`)
	d.cfg.Adapters = map[domain.HarnessKind]protocol.HarnessAdapter{domain.HarnessCC: adapter.NewClaudeAdapter(claude("First@example.com"), ""), domain.HarnessCodex: adapter.NewCodexAdapter(codex, "")}
	ask := func(addresses ...string) string {
		t.Helper()
		got, err := d.hisLogins(t.Context())(protocol.HisLoginsParams{Addresses: addresses})
		if err != nil {
			return err.Error()
		}
		return fmt.Sprint(got.(protocol.HisLoginsResult).His)
	}
	if got := ask("first@example.com", "SECOND@example.com", "third@example.com", "notfirst@example.com", "first@example.com.Then", "first@example.community"); got != "[true true false false true false]" {
		t.Errorf("got %s", got)
	}
	claude("third@example.com") // he signed in with another account
	if got := ask("first@example.com", "third@example.com"); got != "[false true]" {
		t.Errorf("got %s", got)
	}
	says("claude", `echo "third@example.com is not signed in properly" >&2; exit 1`)
	if got := ask("first@example.com"); !strings.Contains(got, "Claude") || strings.Contains(got, "@") {
		t.Errorf("got %s", got)
	}
}

// The Hub has already pinned this turn to an available model. Refreshing the
// subscription must not silently run a different one in the owner's account.
func TestClaudeOutsiderRenewsWithTheDispatchedModel(t *testing.T) {
	l := newLab(t)
	for _, key := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN"} {
		t.Setenv(key, "")
	}
	if err := os.WriteFile(filepath.Join(l.claude, "settings.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	const script = `#!/bin/sh
set -eu
root=$(dirname "$0")
case " $* " in
*" --safe-mode "*)
	[ "$HOME" = "$root/home" ] || exit 2
	printf '%s\n' "$@" >"$root/renew"
	echo '{"claudeAiOauth":{"accessToken":"MARK-NEW","refreshToken":"MARK-REFRESH","expiresAt":4102444800000}}' >"$HOME/.claude/.credentials.json"
	;;
*)
	[ "$HOME" != "$root/home" ] && [ "$PWD" = "$HOME/work" ] && [ "$CLAUDE_CODE_OAUTH_TOKEN" = MARK-NEW ] || exit 3
	printf '%s\n' "$@" >"$root/answer"
	echo '{"type":"system","subtype":"init","session_id":"one","tools":["Read"],"mcp_servers":[],"skills":[],"permissionMode":"default"}'
	echo '{"type":"result","result":"ok"}'
	;;
esac
`
	bin := filepath.Join(l.root, "claude")
	if err := testprog.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	d := &Daemon{cfg: DaemonConfig{Adapters: map[domain.HarnessKind]protocol.HarnessAdapter{domain.HarnessCC: adapter.NewClaudeAdapter(bin, "")}}}
	for _, model := range []string{"sonnet", "", "default"} {
		if err := os.WriteFile(filepath.Join(l.claude, ".credentials.json"), []byte(`{"claudeAiOauth":{"accessToken":"MARK-OLD","expiresAt":1}}`), 0600); err != nil {
			t.Fatal(err)
		}
		q := question("q", "thread", "MARK-QUESTION")
		q.Turn.Harness, q.Turn.Model = domain.HarnessCC, model
		if got := d.inRoom(t.Context(), q); got.Text != "ok" || got.Failed != "" {
			t.Fatalf("answer with %q: %+v", model, got)
		}
		args := func(name string) string {
			t.Helper()
			data, err := os.ReadFile(filepath.Join(l.root, name))
			if err != nil {
				t.Fatal(err)
			}
			return string(data)
		}
		renew, answer := args("renew"), args("answer")
		want := ""
		if model == "sonnet" {
			want = "--model\nsonnet\n"
		}
		if renew != "-p\n--safe-mode\n"+want+"--tools\n\n--no-session-persistence\n--\nSay ok.\n" {
			t.Errorf("unsafe or wrong renewal for %q: %q", model, renew)
		}
		if !strings.Contains(answer, "--restricted\n") || !strings.Contains(answer, want) || strings.Contains(answer, "--model\n") != (want != "") {
			t.Errorf("wrong answer flags for %q: %q", model, answer)
		}
	}
}
