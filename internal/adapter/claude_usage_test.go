package adapter

import (
	"reflect"
	"testing"

	"github.com/open-alex/alex/internal/protocol"
)

func step(id, parent, usage string) string { return stepOf("m-big", id, parent, usage) }

func stepOf(model, id, parent, usage string) string {
	return `echo '{"type":"assistant","parent_tool_use_id":` + parent + `,"message":{"id":"` + id + `","model":"` + model + `","usage":` + usage + `,"content":[{"type":"text","text":"写着"}]}}'` + "\n"
}

const begun = `echo '{"type":"system","subtype":"init","session_id":"s1","model":"m-big"}'` + "\n"

// claudeUsed is what a turn of the given program says it used.
func claudeUsed(t *testing.T, body string) []protocol.AdapterEvent {
	t.Helper()
	a := NewClaudeAdapter(script(t, body), "")
	startTurn(t, t.Context(), a, "")
	return reports(t, a)
}

// A killed turn has no result, and still used what it said on the way. The numbers are
// from Claude 2.1.354, whose second turn here was killed.
func TestClaudeKilledTurnSaysWhatItTookIn(t *testing.T) {
	t.Parallel()
	turns := recorded(t, "claude/usage_killed.ndjson", `"subtype":"init"`)
	for i, want := range []protocol.AdapterEvent{
		{InputTokens: 2, CachedTokens: 14552, CacheWrite: 12116, OutputTokens: 4, CostUSD: 0.06357840000000001, CostReported: true, ContextTokens: 26670, ContextWindow: 1_000_000},
		{InputTokens: 4, CachedTokens: 26668, CacheWrite: 92, ContextTokens: 26764},
		{InputTokens: 4, CachedTokens: 26760, CacheWrite: 344, OutputTokens: 341, CostUSD: 0.07748640000000001, CostReported: true, ContextTokens: 27108, ContextWindow: 1_000_000},
		{InputTokens: 2, CachedTokens: 27104, CacheWrite: 1271, OutputTokens: 7, CostUSD: 0.08941020000000001, CostReported: true, ContextTokens: 28377, ContextWindow: 1_000_000},
	} {
		used := claudeUsed(t, "cat <<'EOF'\n"+turns[i]+"EOF\nkill -9 $$")
		want.SessionID, want.Kind, want.Model, want.PrefixReused = "ses", "usage", "claude-model-replay", true
		if len(used) != 1 || !reflect.DeepEqual(used[0], want) {
			t.Errorf("turn %d: %+v\nwant one report: %+v", i+1, used, want)
		}
	}
}

// A turn makes many requests. The context holds what the last one of the main
// conversation held, not their sum, and the limit is the one of its model.
func TestClaudeContextIsTheLastRequest(t *testing.T) {
	t.Parallel()
	turns := recorded(t, "claude/usage.ndjson", `"subtype":"init"`)
	if used := claudeUsed(t, "cat <<'EOF'\n"+turns[4]+"EOF"); len(used) != 1 || used[0].ContextTokens != 2+44+28723 || used[0].ContextWindow != 1_000_000 {
		t.Errorf("a recorded turn of three requests: %+v", used)
	}
	for models, limit := range map[string]int64{
		`"m-small":{"contextWindow":200000,"canonicalModel":"m-small"},"m-big":{"contextWindow":1000000}`:                              1_000_000,
		`"m-small":{"contextWindow":200000,"canonicalModel":"m-small"},"m-big[1m]":{"contextWindow":1000000,"canonicalModel":"m-big"}`: 1_000_000,
		`"m-big-old":{"contextWindow":200000,"canonicalModel":"m-big"},"m-big[1m]":{"contextWindow":1000000,"canonicalModel":"m-big"}`: 0, // which of them?
		`"m-big":{"contextWindow":200000,"canonicalModel":"m-big"},"m-big[1m]":{"contextWindow":1000000,"canonicalModel":"m-big"}`:     0, // the same
		`"m-small":{"contextWindow":200000}`: 0,
	} {
		used := claudeUsed(t, begun+
			step("m1", "null", `{"input_tokens":10,"cache_read_input_tokens":300000}`)+
			step("m2", "null", `{"input_tokens":20,"cache_read_input_tokens":419970}`)+
			step("m2", "null", `{"input_tokens":20,"cache_read_input_tokens":419970}`)+ // its second block
			step("h1", `"tool-1"`, `{"input_tokens":900}`)+
			`echo '{"type":"result","is_error":false,"result":"好了","total_cost_usd":0.5,"usage":{"input_tokens":30,"cache_read_input_tokens":719970,"output_tokens":90},"modelUsage":{`+models+`}}'`)
		if len(used) != 1 || used[0].InputTokens != 30 || used[0].CachedTokens != 719970 || used[0].CostUSD != 0.5 || used[0].ContextTokens != 419990 || used[0].ContextWindow != limit {
			t.Errorf("%s: %+v", models, used)
		}
	}
}

// A turn may begin with one model and end with another, whatever it was started with.
func TestClaudeContextLimitIsOfTheModelThatEnds(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		first, last, models string
		limit               int64
	}{
		"big first, small last": {"m-big", "m-small", `"m-big":{"contextWindow":1000000},"m-small":{"contextWindow":200000}`, 200_000},
		"small first, big last": {"m-small", "m-big", `"m-big":{"contextWindow":1000000},"m-small":{"contextWindow":200000}`, 1_000_000},
		"last one is not told":  {"m-big", "m-other", `"m-big":{"contextWindow":1000000},"m-small":{"contextWindow":200000}`, 0},
		"last one has no name":  {"m-big", "", `"m-big":{"contextWindow":1000000}`, 0},
	} {
		used := claudeUsed(t, begun+
			stepOf(tc.first, "m1", "null", `{"input_tokens":90000}`)+
			stepOf(tc.last, "m2", "null", `{"input_tokens":95000}`)+
			stepOf("m-tiny", "h1", `"tool-1"`, `{"input_tokens":5}`)+
			`echo '{"type":"result","is_error":false,"result":"好了","usage":{"input_tokens":185000,"output_tokens":9},"modelUsage":{`+tc.models+`}}'`)
		if len(used) != 1 || used[0].ContextTokens != 95000 || used[0].ContextWindow != tc.limit {
			t.Errorf("%s: %+v", name, used)
		}
	}
}

// A result of nothing: after a crash the requests still count, and a conversation that
// was not there to resume used nothing at all.
func TestClaudeResultOfNothing(t *testing.T) {
	t.Parallel()
	const nothing = `echo '{"type":"result","subtype":"error_during_execution","is_error":true,"total_cost_usd":0,"usage":{"input_tokens":0,"output_tokens":0},"modelUsage":{}}'`
	if used := claudeUsed(t, begun+step("m1", "null", `{"input_tokens":10,"cache_read_input_tokens":300}`)+nothing); len(used) != 1 || used[0].InputTokens != 10 || used[0].CachedTokens != 300 || used[0].CostReported {
		t.Errorf("%+v", used)
	}
	if used := claudeUsed(t, nothing); len(used) != 0 {
		t.Errorf("%+v", used)
	}
}
