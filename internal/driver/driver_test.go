package driver_test

import (
	"bufio"
	"encoding/json/v2"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/driver"
)

func TestClaudeWireGoldenFixture(t *testing.T) {
	t.Parallel()
	f, err := os.Open(filepath.Join("testdata", "claude_stream.ndjson"))
	if err != nil {
		t.Fatalf("open fixture: %v", err)
	}
	defer func() { _ = f.Close() }()

	var events []driver.Event
	driver.ParseClaudeStream(f, func(ev driver.Event) {
		events = append(events, ev)
	})
	if len(events) != 4 {
		t.Fatalf("expected 4 normalized events, got %d (%+v)", len(events), events)
	}
	if events[1].SubtaskID != "tu-sub-1" {
		t.Fatalf("expected nested Task subtask id tu-sub-1, got %q", events[1].SubtaskID)
	}
	last := events[len(events)-1]
	if !last.Terminal || last.TerminalState != domain.RunStateSucceeded || last.SessionID != "claude-ses-001" {
		t.Fatalf("unexpected terminal event: %+v", last)
	}
	if last.TokensIn != 1200 || last.TokensOut != 340 || last.CostUSD != 0.042 {
		t.Fatalf("unexpected usage accounting: %+v", last)
	}
	if cmd := driver.ResumeCommand("claude-code", last.SessionID); cmd != "claude --resume claude-ses-001" {
		t.Fatalf("unexpected resume cmd: %q", cmd)
	}
}

func TestCodexWireGoldenFixtures(t *testing.T) {
	t.Parallel()
	f, err := os.Open(filepath.Join("testdata", "codex_stream.ndjson"))
	if err != nil {
		t.Fatalf("open codex fixture: %v", err)
	}
	defer func() { _ = f.Close() }()

	var events []driver.Event
	driver.ParseCodexStream(f, func(ev driver.Event) {
		events = append(events, ev)
	})
	if len(events) != 4 {
		t.Fatalf("expected 4 codex events, got %d", len(events))
	}
	last := events[len(events)-1]
	if !last.Terminal || last.TerminalState != domain.RunStateSucceeded || last.SessionID != "codex-th-99" {
		t.Fatalf("unexpected codex terminal event: %+v", last)
	}

	// Quota error classification fixture.
	qf, err := os.Open(filepath.Join("testdata", "codex_quota_error.ndjson"))
	if err != nil {
		t.Fatalf("open quota fixture: %v", err)
	}
	defer func() { _ = qf.Close() }()

	var qEvents []driver.Event
	driver.ParseCodexStream(qf, func(ev driver.Event) {
		qEvents = append(qEvents, ev)
	})
	if len(qEvents) != 2 || qEvents[1].TerminalState != domain.RunStateFailedQuota || qEvents[1].ErrorCode != "quota_exhausted" {
		t.Fatalf("expected failed_quota classification, got %+v", qEvents)
	}
}

func TestACPAGYWireGoldenFixture(t *testing.T) {
	t.Parallel()
	f, err := os.Open(filepath.Join("testdata", "acp_agy_stream.ndjson"))
	if err != nil {
		t.Fatalf("open acp fixture: %v", err)
	}
	defer func() { _ = f.Close() }()

	var events []driver.Event
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		raw := sc.Bytes()
		var envelope struct {
			Params map[string]any `json:"params"`
		}
		if err := json.Unmarshal(raw, &envelope); err != nil {
			t.Fatalf("unmarshal fixture line: %v", err)
		}
		if ev, ok := driver.ParseACPNotification("", envelope.Params, raw); ok {
			events = append(events, ev)
		}
	}
	if len(events) != 3 {
		t.Fatalf("expected 3 ACP events, got %d", len(events))
	}
	if events[0].SubtaskID != "sub-9" || events[0].SessionID != "agy-ses-42" {
		t.Fatalf("unexpected ACP tool_call event: %+v", events[0])
	}
	if events[2].TokensIn != 800 || events[2].TokensOut != 260 {
		t.Fatalf("unexpected ACP usage event: %+v", events[2])
	}

	// Real agy permission request uses optionId="allow"/"deny" with kind="allow_once"/"reject_once".
	permParams := map[string]any{
		"options": []any{
			map[string]any{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
			map[string]any{"optionId": "deny", "name": "Deny", "kind": "reject_once"},
		},
	}
	if got := driver.SelectACPPermissionOption(permParams, true); got != "allow" {
		t.Fatalf("expected allow optionId, got %q", got)
	}
	if got := driver.SelectACPPermissionOption(permParams, false); got != "deny" {
		t.Fatalf("expected deny optionId, got %q", got)
	}

	// Real agy session/prompt result carries usage object with inputTokens/outputTokens.
	inTok, outTok := driver.ParseACPPromptUsage(map[string]any{
		"stopReason": "end_turn",
		"usage": map[string]any{
			"inputTokens":  float64(8439),
			"outputTokens": float64(183),
		},
	})
	if inTok != 8439 || outTok != 183 {
		t.Fatalf("expected (8439, 183), got (%d, %d)", inTok, outTok)
	}
}

func TestClaudeCacheTokensAndCostEstimation(t *testing.T) {
	t.Parallel()
	stream := `{"type":"result","subtype":"success","session_id":"c-cache-1","model":"claude-sonnet-4-5","is_error":false,"result":"ok","total_cost_usd":0,"usage":{"input_tokens":1000,"cache_read_input_tokens":5000,"cache_creation_input_tokens":2000,"output_tokens":500}}` + "\n"
	var got []driver.Event
	driver.ParseClaudeStream(strings.NewReader(stream), func(ev driver.Event) {
		got = append(got, ev)
	})
	if len(got) != 1 {
		t.Fatalf("expected 1 event, got %d", len(got))
	}
	if got[0].TokensIn != 8000 || got[0].TokensOut != 500 {
		t.Fatalf("expected TokensIn=8000 (including cache tokens) TokensOut=500, got (%d, %d)", got[0].TokensIn, got[0].TokensOut)
	}
	if got[0].CostUSD <= 0 {
		t.Fatalf("expected positive fallback cost estimate, got %f", got[0].CostUSD)
	}
	if cmd := driver.ResumeCommand("codex", "th-42"); cmd != "codex exec resume th-42" {
		t.Fatalf("unexpected codex resume command: %q", cmd)
	}
	if cost := driver.EstimateTokenCostUSD("codex", "gpt-5.3-codex", 10000, 2000); cost <= 0 {
		t.Fatalf("expected positive codex estimate, got %f", cost)
	}
}

func TestCodexCachedInputTokenDiscount(t *testing.T) {
	t.Parallel()
	stream := `{"type":"turn.completed","usage":{"input_tokens":1161629,"cached_input_tokens":1106688,"cache_write_input_tokens":0,"output_tokens":7249}}` + "\n"
	var got []driver.Event
	driver.ParseCodexStream(strings.NewReader(stream), func(ev driver.Event) {
		got = append(got, ev)
	})
	if len(got) != 1 {
		t.Fatalf("expected 1 terminal event, got %d", len(got))
	}
	// Uncached: 54,941 * $2.50/M = $0.137; Cached: 1,106,688 * $0.25/M = $0.277; Output: 7,249 * $10/M = $0.072 -> ~$0.486 (NOT $2.98!).
	if got[0].CostUSD < 0.40 || got[0].CostUSD > 0.60 {
		t.Fatalf("expected cache-discounted codex cost around $0.49, got $%.4f", got[0].CostUSD)
	}
}

func TestCacheWirePresenceAndScope(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, wire         string
		parse              func(io.Reader, func(driver.Event))
		input, read, write int64
	}{
		{"codex", `{"type":"turn.completed","usage":{"input_tokens":100,"cached_input_tokens":60,"cache_write_input_tokens":5}}`, driver.ParseCodexStream, 100, 60, 5},
		{"explicit zero", `{"type":"turn.completed","usage":{"input_tokens":50,"cached_input_tokens":0}}`, driver.ParseCodexStream, 50, 0, -1},
		{"missing", `{"type":"turn.completed","usage":{"input_tokens":60}}`, driver.ParseCodexStream, 60, -1, -1},
		{"invalid", `{"type":"turn.completed","usage":{"input_tokens":11,"cached_input_tokens":12}}`, driver.ParseCodexStream, 11, -1, -1},
		{"claude", `{"type":"result","usage":{"input_tokens":35,"cache_read_input_tokens":60,"cache_creation_input_tokens":5}}`, driver.ParseClaudeStream, 100, 60, 5},
		{"agy", `{"event":"result","result":{"status":"SUCCESS","usage":{"input_tokens":100,"cache_read_tokens":60}}}`, driver.ParseAGYStream, 160, 60, -1},
		{"agy high hit", `{"event":"result","result":{"status":"SUCCESS","usage":{"input_tokens":38,"cache_read_tokens":65}}}`, driver.ParseAGYStream, 103, 65, -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []driver.Event
			tc.parse(strings.NewReader(tc.wire+"\n"), func(ev driver.Event) {
				if ev.Terminal {
					got = append(got, ev)
				}
			})
			check := func(v *int64, want int64) bool { return v == nil && want < 0 || v != nil && *v == want }
			if len(got) != 1 || got[0].TokensIn != tc.input || !check(got[0].CacheReadTokens, tc.read) || !check(got[0].CacheWriteTokens, tc.write) {
				t.Fatalf("unexpected usage %+v", got)
			}
		})
	}
}
