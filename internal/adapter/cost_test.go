package adapter

import (
	"encoding/json"
	"testing"

	"github.com/open-alex/alex/internal/protocol"
)

func TestClaudeZeroInputUsage(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                 string
		output               float64
		price                any
		failed, send, priced bool
	}{
		{"output only", 4, nil, false, true, false},
		{"output at zero cost", 4, 0.0, false, true, true},
		{"successful zero total", 0, 0.0, false, true, true},
		{"empty unpriced result", 0, nil, false, false, false},
		{"invalid zero", 0, "0", false, false, false},
		{"failed placeholder", 0, 0.0, true, false, false},
		{"failure still priced", 0, 0.25, true, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ev, send := new(claudeUsage).result(map[string]any{
				"is_error": tc.failed, "total_cost_usd": tc.price,
				"usage": map[string]any{"input_tokens": 0.0, "output_tokens": tc.output},
			})
			usd, _ := tc.price.(float64)
			if send != tc.send || ev.InputTokens != 0 || ev.OutputTokens != int64(tc.output) ||
				ev.CostReported != tc.priced || ev.CostUSD != usd {
				t.Fatalf("got %+v, send=%t; want %+v", ev, send, tc)
			}
		})
	}
}

// Exercise both Pi stream formats and the Claude result parser with the same
// native amounts. Token counts survive a missing or malformed price.
func TestNativeCostPresence(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		raw      any
		usd      float64
		reported bool
	}{
		{"missing", nil, 0, false},
		{"zero", 0.0, 0, true},
		{"priced", 0.125, 0.125, true},
		{"null", nil, 0, false},
		{"negative", -1.5, 0, false},
		{"string", "0", 0, false},
		{"boolean", false, 0, false},
		{"object", map[string]any{}, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			claude := map[string]any{"usage": map[string]any{"input_tokens": 3.0}}
			native := map[string]any{}
			legacy := map[string]any{"input_tokens": 3}
			if tc.name != "missing" {
				claude["total_cost_usd"], native["total"], legacy["cost_usd"] = tc.raw, tc.raw, tc.raw
			}
			check := func(source string, ev *protocol.AdapterEvent) {
				t.Helper()
				if ev == nil || ev.Kind != "usage" || ev.InputTokens != 3 || ev.CostUSD != tc.usd || ev.CostReported != tc.reported {
					t.Errorf("%s: got %+v, want cost (%g,%t) and 3 input tokens", source, ev, tc.usd, tc.reported)
				}
			}
			ev, ok := new(claudeUsage).result(claude)
			if !ok {
				t.Fatal("Claude dropped the usage report")
			}
			check("Claude", &ev)
			for _, input := range []map[string]any{
				{"type": "message_end", "message": map[string]any{"role": "assistant", "usage": map[string]any{"input": 3, "cost": native}}},
				{"type": "result", "usage": legacy},
			} {
				line, err := json.Marshal(input)
				if err != nil {
					t.Fatal(err)
				}
				event, _, _, _, _ := ParsePiStreamLine("session", "model", string(line))
				check(input["type"].(string), event)
			}
		})
	}
}
