package adapter

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/protocol"
)

// reports collects what a turn says it used.
func reports(t *testing.T, a protocol.HarnessAdapter) (used []protocol.AdapterEvent) {
	t.Helper()
	for limit := time.After(stopLimit); ; {
		select {
		case ev := <-a.Events():
			switch ev.Kind {
			case "usage":
				used = append(used, ev)
			case "completed", "error":
				return used
			}
		case <-limit:
			t.Fatal("the turn never ended")
		}
	}
}

// recorded splits the usage of a real conversation wherever a line has start in it.
func recorded(t *testing.T, fixture, start string) (parts []string) {
	t.Helper()
	data, err := os.ReadFile(replayFixturePath(t, fixture))
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(data)) {
		if len(parts) == 0 || strings.Contains(line, start) {
			parts = append(parts, "")
		}
		parts[len(parts)-1] += line
	}
	return parts
}

// A turn that is stopped still says what it used, after the signal and as an error.
// The numbers are from Claude 2.1.354, recorded 2026-12-23.
func TestClaudeReportsAStoppedTurn(t *testing.T) {
	t.Parallel()
	type used struct {
		in, read, write, out int64
		cost                 float64
	}
	want := []used{
		{2, 14552, 12108, 12, 0.0636984},
		{4, 26660, 99, 234, 0.0742214},
		{4, 26759, 380, 157, 0.0846292},
		{2, 27139, 1081, 4, 0.09555},
		{8, 85526, 547, 114, 0.11770219999999999},
	}
	turns := recorded(t, "claude/usage.ndjson", `"subtype":"init"`)
	if len(turns) != len(want) {
		t.Fatalf("%d turns in the recording", len(turns))
	}
	for i, turn := range turns {
		file := filepath.Join(t.TempDir(), "turn")
		if err := os.WriteFile(file, []byte(turn), 0o600); err != nil {
			t.Fatal(err)
		}
		aborted := strings.Contains(turn, "aborted_tools")
		body := `cat "` + file + `"`
		if aborted {
			body = `trap 'tail -n 1 "` + file + `"; exit 1' INT TERM; sed '$d' "` + file + `"; while :; do sleep 0.05; done`
		}
		a := NewClaudeAdapter(script(t, body), "")
		startTurn(t, t.Context(), a, "")
		if aborted {
			for ev := range a.Events() {
				if ev.Kind == "started" {
					break
				}
			}
			stop(t, a)
		}
		got := reports(t, a)
		_ = a.Close(context.Background())
		if len(got) != 1 {
			t.Fatalf("turn %d: %d reports, want one: %+v", i+1, len(got), got)
		}
		if g := (used{got[0].InputTokens, got[0].CachedTokens, got[0].CacheWrite, got[0].OutputTokens, got[0].CostUSD}); g != want[i] {
			t.Errorf("turn %d: %+v, want %+v", i+1, g, want[i])
		}
	}
}

// Opening a conversation again, Codex first repeats the last count of the turn
// before, under that turn's id (app-server 0.179.0, token_usage_replay.rs). Counted,
// every stop and every restart of the device would add that request once more. In
// this recorded conversation the second turn was stopped and the program began anew
// before each one that follows.
func TestCodexRepeatsItsLastCountOnResume(t *testing.T) {
	t.Parallel()
	var in, cached, out, full, window int64
	for i, process := range recorded(t, "codex/usage.ndjson", `"result":{"thread"`) {
		dir := t.TempDir()
		opening, turns, _ := strings.Cut(process, `{"method":"turn/started"`)
		file := filepath.Join(dir, "opening")
		if err := os.WriteFile(file, []byte(opening), 0o600); err != nil {
			t.Fatal(err)
		}
		all := strings.Split(turns, `{"method":"turn/started"`)
		for n, turn := range all {
			if err := os.WriteFile(filepath.Join(dir, strconv.Itoa(n+1)), []byte(`{"method":"turn/started"`+turn), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		a := NewCodexAdapter(script(t, `n=0
while read -r line; do
id=$(expr "$line" : '.*"id":\([0-9]*\)')
case "$line" in
*thread/start*|*thread/resume*) sed 's/"id":1,/"id":'$id',/' "`+dir+`/opening" ;;
*turn/start*) n=$((n+1)); echo '{"id":'$id',"result":{"turn":{"id":"any"}}}'; cat "`+dir+`/$n" ;;
esac; done`), "")
		for n := range all {
			resume := "thr-replay-usage"
			if i+n == 0 {
				resume = ""
			}
			startTurn(t, t.Context(), a, resume)
			for _, u := range reports(t, a) {
				in, cached, out = in+u.InputTokens, cached+u.CachedTokens, out+u.OutputTokens
				full, window = u.ContextTokens, u.ContextWindow
			}
		}
		_ = a.Close(context.Background())
	}
	if in != 118875 || cached != 104901 || out != 268 {
		t.Errorf("%d tokens in, %d of them cached, %d out; Codex itself counts 118875, 104901 and 268", in, cached, out)
	}
	if full != 17924 || window != 828400 {
		t.Errorf("context %d of %d, want 17924 of 828400", full, window)
	}
}

// Helpers that Codex starts report over the same connection, with a thread of their
// own (app-server 0.179.0, lib.rs subscribes the connection to every new thread).
// Their usage counts. Their turns and words are not those of the conversation, and
// how full their context is says nothing about it.
func TestCodexHelperIsCountedApart(t *testing.T) {
	t.Parallel()
	line := func(method, thread, rest string) string {
		return `echo '{"method":"` + method + `","params":{"threadId":"` + thread + `",` + rest + `}}'` + "\n"
	}
	turn := func(id string) string { return `"turn":{"id":"` + id + `","status":"completed"}` }
	usage := func(thread, turn string, last, total int) string {
		return line("thread/tokenUsage/updated", thread, fmt.Sprintf(`"turnId":"%s","tokenUsage":{"last":{"inputTokens":%d,"outputTokens":1},"total":{"inputTokens":%d,"outputTokens":%d},"modelContextWindow":400000}`, turn, last, total, total/10_000+1))
	}
	says := func(thread, text string) string {
		return line("item/agentMessage/delta", thread, `"delta":"`+text+`"`) + line("item/completed", thread, `"item":{"type":"agentMessage","text":"`+text+`"}`)
	}
	a := NewCodexAdapter(script(t, `while read -r line; do
id=$(expr "$line" : '.*"id":\([0-9]*\)')
case "$line" in
*thread/start*) echo '{"id":'$id',"result":{"thread":{"id":"main"}}}' ;;
*turn/start*) echo '{"id":'$id',"result":{"turn":{"id":"tu"}}}'
`+line("turn/started", "main", turn("tu"))+usage("main", "tu", 10_000, 10_000)+
		line("turn/started", "helper", turn("sub"))+says("helper", "帮手的话")+usage("helper", "sub", 3000, 3000)+
		usage("main", "tu", 20_000, 30_000)+
		line("turn/completed", "helper", turn("sub"))+
		usage("main", "tu", 20_000, 30_000)+ // Codex says some counts twice
		usage("main", "tu", 40_000, 70_000)+says("main", "做完了")+usage("helper", "sub", 3000, 3000)+
		line("turn/completed", "main", turn("tu"))+` ;;
esac; done`), "")
	t.Cleanup(func() { _ = a.Close(context.Background()) })
	startTurn(t, t.Context(), a, "")
	var in, full, window int64
	var said string
	for done := false; !done; {
		select {
		case ev := <-a.Events():
			switch ev.Kind {
			case "usage":
				in += ev.InputTokens
				if ev.ContextTokens > 0 {
					full, window = ev.ContextTokens, ev.ContextWindow
				}
			case "delta":
				said += ev.Text
			case "message":
				said += "｜" + ev.Text
			case "error":
				t.Fatal(ev.ErrorMessage)
			case "completed":
				done = true
			}
		case <-time.After(stopLimit):
			t.Fatal("the turn never ended")
		}
	}
	if in != 73_000 || full != 40_000 || window != 400_000 {
		t.Errorf("%d tokens in, context %d of %d; want 73000, 40000 of 400000", in, full, window)
	}
	if said != "做完了｜做完了" {
		t.Errorf("the conversation reads %q", said)
	}
}
