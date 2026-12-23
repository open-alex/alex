package adapter

import (
	"context"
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

// Opening a conversation again, Codex first repeats the last count of the turn
// before, under that turn's id (app-server 0.179.0, token_usage_replay.rs). Counted,
// every stop and every restart of the device would add that request once more.
func TestCodexRepeatsItsLastCountOnResume(t *testing.T) {
	t.Parallel()
	usage := func(turn, last, total string) string {
		return `echo '{"method":"thread/tokenUsage/updated","params":{"threadId":"native","turnId":"` + turn + `","tokenUsage":{"last":` + last + `,"total":` + total + `,"modelContextWindow":258400}}}'`
	}
	a := NewCodexAdapter(script(t, `while read -r line; do
id=$(expr "$line" : '.*"id":\([0-9]*\)')
case "$line" in
*thread/resume*) echo '{"id":'$id',"result":{"thread":{"id":"native"}}}'
	`+usage("before", `{"inputTokens":9000,"cachedInputTokens":7000,"outputTokens":40}`, `{"inputTokens":50000,"cachedInputTokens":30000,"outputTokens":400}`)+` ;;
*turn/start*) echo '{"id":'$id',"result":{"turn":{"id":"tu"}}}'
	echo '{"method":"turn/started","params":{"turn":{"id":"tu"}}}'
	`+usage("tu", `{"inputTokens":9100,"cachedInputTokens":9000,"outputTokens":60}`, `{"inputTokens":59100,"cachedInputTokens":39000,"outputTokens":460}`)+`
	echo '{"method":"item/completed","params":{"item":{"type":"agentMessage","text":"好了"}}}'
	`+usage("tu", `{"inputTokens":9300,"cachedInputTokens":9100,"outputTokens":5}`, `{"inputTokens":68400,"cachedInputTokens":48100,"outputTokens":465}`)+`
	`+codexDone+` ;;
esac; done`), "")
	t.Cleanup(func() { _ = a.Close(context.Background()) })
	startTurn(t, t.Context(), a, "native")
	used := reports(t, a)
	if len(used) != 2 || used[0].InputTokens != 9100 || used[1].InputTokens != 9300 || used[1].CachedTokens != 9100 || used[1].OutputTokens != 5 {
		t.Fatalf("want the two requests of this turn, got %+v", used)
	}
	if used[1].ContextTokens != 9300 || used[1].ContextWindow != 258400 {
		t.Fatalf("context %d of %d", used[1].ContextTokens, used[1].ContextWindow)
	}
}
