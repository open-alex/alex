package adapter

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/protocol"
)

// The context is what the last call read, the bill is the whole turn. A thread
// taken up again repeats its old bill before the new turn begins.
func TestLastCallAndWholeTurnAreCountedApart(t *testing.T) {
	for name, c := range map[string]struct {
		raw                string
		used, last, window int64
	}{
		"cc": {`{"type":"assistant","message":{"id":"m1","model":"big","usage":{"input_tokens":2,"cache_creation_input_tokens":27022,"cache_read_input_tokens":0},"content":[]}}
{"type":"assistant","parent_tool_use_id":"tool-1","message":{"id":"h1","model":"small","usage":{"input_tokens":90000},"content":[]}}
{"type":"assistant","message":{"id":"m2","model":"big","usage":{"input_tokens":2,"cache_creation_input_tokens":283,"cache_read_input_tokens":29872},"content":[{"type":"text","text":"好"}]}}
{"type":"assistant","parent_tool_use_id":"tool-1","message":{"id":"h2","model":"small","usage":{"input_tokens":95000},"content":[]}}
{"type":"result","subtype":"success","result":"好","usage":{"input_tokens":4,"cache_creation_input_tokens":27305,"cache_read_input_tokens":29872,"output_tokens":9},"modelUsage":{"small":{"contextWindow":200000,"canonicalModel":"small"},"big[1m]":{"contextWindow":1000000,"canonicalModel":"big"}}}`, 4 + 27305 + 29872, 30157, 1_000_000},
		"cc stopped halfway": {`{"type":"assistant","message":{"id":"m1","usage":{"input_tokens":2,"cache_creation_input_tokens":27022,"output_tokens":3},"content":[]}}
{"type":"assistant","message":{"id":"m1","usage":{"input_tokens":2,"cache_creation_input_tokens":27022,"output_tokens":40},"content":[]}}
{"type":"assistant","message":{"id":"m2","usage":{"input_tokens":2,"cache_creation_input_tokens":283,"cache_read_input_tokens":27022,"output_tokens":5},"content":[{"type":"text","text":"好"}]}}
{"type":"result","subtype":"error_during_execution","result":"好","total_cost_usd":0.07,"usage":{"input_tokens":0,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"output_tokens":0}}`, 4 + 27305 + 27022, 27307, 0},
		"codex": {`{"method":"thread/tokenUsage/updated","params":{"tokenUsage":{"total":{"inputTokens":15080,"outputTokens":7},"last":{"inputTokens":15080,"outputTokens":7}}}}
{"method":"turn/started","params":{"turn":{"id":"tu"}}}
{"method":"thread/tokenUsage/updated","params":{"tokenUsage":{"total":{"inputTokens":31000,"outputTokens":9},"last":{"inputTokens":15920,"outputTokens":2}}}}
{"method":"thread/tokenUsage/updated","params":{"tokenUsage":{"modelContextWindow":828400,"total":{"inputTokens":47500,"outputTokens":12},"last":{"inputTokens":16500,"outputTokens":3}}}}
{"method":"item/completed","params":{"item":{"type":"agentMessage","id":"a","text":"好"}}}
{"method":"turn/completed","params":{"turn":{"status":"completed"}}}`, 15920 + 16500, 16500, 828_400},
		"pi": {`{"type":"message_end","message":{"role":"assistant","usage":{"input":10,"cacheRead":900,"cacheWrite":90},"content":[]}}
{"type":"message_end","message":{"role":"assistant","usage":{"input":20,"cacheRead":1000,"cacheWrite":0},"content":[{"type":"text","text":"好"}]}}
{"type":"agent_end"}`, 1000 + 1020, 1020, 0},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "reply.ndjson")
			if err := os.WriteFile(path, []byte(c.raw+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			var a protocol.HarnessAdapter
			claude := strings.HasPrefix(name, "cc")
			switch {
			case claude:
				a = NewClaudeAdapter(writeReplayScript(t, path), "")
			case name == "pi":
				a = NewPiAdapter(writeReplayScript(t, path), "", PiProviderConfig{}, nil)
			default:
				a = NewCodexAdapter(writeCodexReplay(t, path), "")
			}
			startTurn(t, t.Context(), a, "")
			var used, last, window int64
			for limit := time.After(stopLimit); ; {
				select {
				case ev := <-a.Events():
					if ev.Kind == "usage" {
						if used, last, window = used+ev.InputTokens, ev.ContextTokens, ev.ContextWindow; claude {
							used += ev.CachedTokens + ev.CacheWrite
						}
					}
					if ev.Kind != "completed" {
						continue
					}
					if used != c.used || last != c.last || window != c.window {
						t.Errorf("used %d and %d in the last call of a window of %d, want %d, %d and %d", used, last, window, c.used, c.last, c.window)
					}
					return
				case <-limit:
					t.Fatal("no end")
				}
			}
		})
	}
}

func TestClaudeWindowIsThatOfTheModelThatAnswered(t *testing.T) {
	for models, want := range map[string]int64{
		`"m-small":{"contextWindow":200000},"m-big":{"contextWindow":1000000}`:                                                     1_000_000,
		`"m-small":{"contextWindow":200000},"m-big[1m]":{"contextWindow":1000000,"canonicalModel":"m-big"}`:                        1_000_000,
		`"m-big":{"contextWindow":200000,"canonicalModel":"m-big"},"m-big[1m]":{"contextWindow":1000000,"canonicalModel":"m-big"}`: 0, // which of them?
		`"m-small":{"contextWindow":200000}`: 0,
	} {
		var result map[string]any
		if err := json.Unmarshal([]byte(`{"modelUsage":{`+models+`}}`), &result); err != nil {
			t.Fatal(err)
		}
		if got := claudeWindow(result, "m-big"); got != want {
			t.Errorf("%s: %d, want %d", models, got, want)
		}
	}
}
