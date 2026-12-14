package driver_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/driver"
)

func TestParseAGYStreamSuccessAndCacheDiscount(t *testing.T) {
	t.Parallel()
	stream := strings.Join([]string{
		`{"event":"init","conversation_id":"conv-agy-1","init":{"model":"gemini-4-carbon-medium","cwd":"/work"}}`,
		`{"event":"step_update","step_update":{"conversation_id":"conv-agy-1","step_index":0,"state":"DONE","step_type":"user_input"}}`,
		`{"event":"step_update","step_update":{"conversation_id":"conv-agy-1","step_index":1,"state":"ACTIVE","step_type":"view_file","tool_name":"view_file"}}`,
		`{"event":"step_update","step_update":{"conversation_id":"conv-agy-1","step_index":1,"state":"DONE","step_type":"view_file","tool_name":"view_file"}}`,
		`{"event":"step_update","step_update":{"conversation_id":"conv-agy-1","step_index":2,"state":"ACTIVE","step_type":"agent_response","text_delta":"Design "}}`,
		`{"event":"step_update","step_update":{"conversation_id":"conv-agy-1","step_index":2,"state":"DONE","step_type":"agent_response","text_delta":"ready\n"}}`,
		`{"event":"result","result":{"conversation_id":"conv-agy-1","status":"SUCCESS","response":"Design ready\n","usage":{"input_tokens":10000,"output_tokens":500,"thinking_tokens":200,"cache_read_tokens":90000}}}`,
	}, "\n")

	var events []driver.Event
	driver.ParseAGYStream(strings.NewReader(stream), func(ev driver.Event) {
		events = append(events, ev)
	})
	if len(events) != 6 {
		t.Fatalf("expected 6 normalized events (init + 2 tool updates + streaming delta + final message + terminal), got %d: %+v", len(events), events)
	}
	if events[0].Kind != "progress" || events[0].SessionID != "conv-agy-1" {
		t.Fatalf("unexpected init event: %+v", events[0])
	}
	if events[3].Kind != "message_delta" || events[3].Summary != "Design" {
		t.Fatalf("expected initial streaming delta 'Design', got %+v", events[3])
	}
	if events[4].Kind != "message" || events[4].Summary != "Design ready" {
		t.Fatalf("expected final agent message 'Design ready', got %+v", events[4])
	}
	term := events[5]
	if !term.Terminal || term.TerminalState != domain.RunStateSucceeded {
		t.Fatalf("expected succeeded terminal event, got %+v", term)
	}
	if term.TokensIn != 100000 || term.TokensOut != 700 {
		t.Fatalf("expected TokensIn=100000 (10000 uncached + 90000 cache_read) TokensOut=700, got (%d, %d)", term.TokensIn, term.TokensOut)
	}
	if term.CacheReadTokens == nil || *term.CacheReadTokens != 90000 {
		t.Fatalf("expected CacheReadTokens=90000 even when cache_read > input_tokens, got %v", term.CacheReadTokens)
	}
	if term.UsageProtocol != domain.AGYCumulativeProtocol || term.CostSource != domain.CostSourceEstimated {
		t.Fatalf("unexpected agy accounting metadata: protocol=%q cost_source=%q", term.UsageProtocol, term.CostSource)
	}
	if term.CostUSD <= 0 || term.CostUSD > 0.10 {
		t.Fatalf("expected cache-discounted cost in (0, 0.10], got %f", term.CostUSD)
	}
}

func TestAGYDriverPassesModelEffortAndReadOnlyPlanMode(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	argsLog := filepath.Join(dir, "agy-args.txt")
	fakeBin := filepath.Join(dir, "fake-agy")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + argsLog + "\n"
	if err := os.WriteFile(fakeBin, []byte(script), 0o700); err != nil {
		t.Fatalf("write fake agy: %v", err)
	}

	drv := driver.NewAGYDriver(driver.InstanceProfile{ID: "agy", Kind: "agy", Binary: fakeBin}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	h, err := drv.Start(ctx, driver.RunSpec{
		RunID:           "r-agy-ro",
		Prompt:          "design spec",
		Model:           "gemini-4-carbon-medium",
		ReasoningEffort: "high",
		ReadOnly:        true,
	})
	if err != nil {
		t.Fatalf("agy.Start: %v", err)
	}
	for range h.Events() {
	}

	raw, err := os.ReadFile(argsLog)
	if err != nil {
		t.Fatalf("read args: %v", err)
	}
	text := string(raw)
	for _, want := range []string{"--output-format\nstream-json", "--mode\nplan", "--model\ngemini-4-carbon-medium", "--effort\nhigh"} {
		if !strings.Contains(text, want) {
			t.Fatalf("expected agy args to contain %q, got:\n%s", want, text)
		}
	}
	if strings.Contains(text, "--dangerously-skip-permissions") {
		t.Fatalf("ReadOnly agy run must NEVER pass --dangerously-skip-permissions:\n%s", text)
	}
}

func TestAGYDriverSandboxedReadOnlyUsesSettingsNotPlan(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	argsLog := filepath.Join(dir, "agy-sandbox-args.txt")
	fakeBin := filepath.Join(dir, "fake-agy")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + argsLog + "\n"
	if err := os.WriteFile(fakeBin, []byte(script), 0o700); err != nil {
		t.Fatalf("write fake agy: %v", err)
	}

	var sawReadOnly bool
	noopWrap := func(_ context.Context, cmd *exec.Cmd, _ driver.RunSpec, readonly bool) (*exec.Cmd, error) {
		sawReadOnly = readonly
		return cmd, nil
	}
	drv := driver.NewAGYDriver(driver.InstanceProfile{ID: "agy", Kind: "agy", Binary: fakeBin}, noopWrap)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	h, err := drv.Start(ctx, driver.RunSpec{
		RunID:    "r-agy-ro-sandbox",
		Prompt:   "inspect git status",
		ReadOnly: true,
		MCPURL:   "http://127.0.0.1:9740/mcp",
		MCPToken: "tok-ephemeral",
	})
	if err != nil {
		t.Fatalf("agy.Start: %v", err)
	}
	for range h.Events() {
	}

	if !sawReadOnly {
		t.Fatal("expected ExecWrapper to receive readonly=true")
	}
	raw, err := os.ReadFile(argsLog)
	if err != nil {
		t.Fatalf("read args: %v", err)
	}
	text := string(raw)
	if !strings.Contains(text, "--add-dir\n") {
		t.Fatalf("expected sandboxed agy run with MCPURL/MCPToken to pass --add-dir plugin dir, got:\n%s", text)
	}
	if !strings.Contains(text, "--settings\n{\"agentMode\":\"\",\"enableTerminalSandbox\":false,\"permissions\":{\"allow\":[\"command(*)\",\"mcp(alex_hub/*)\"]}}") {
		t.Fatalf("expected sandboxed ReadOnly agy run to disable nested sandbox and allow command+alex_hub mcp, got:\n%s", text)
	}
	if strings.Contains(text, "--dangerously-skip-permissions") {
		t.Fatalf("sandboxed ReadOnly agy run must NEVER pass --dangerously-skip-permissions:\n%s", text)
	}
	if strings.Contains(text, "--mode\nplan") {
		t.Fatalf("sandboxed ReadOnly agy run should not expand /plan:\n%s", text)
	}
}

func TestParseAGYStreamDeniedActionsAndToolError(t *testing.T) {
	t.Parallel()
	stream := strings.Join([]string{
		`{"event":"init","conversation_id":"conv-denied-1","init":{"model":"gemini-4"}}`,
		`{"event":"step_update","step_update":{"conversation_id":"conv-denied-1","step_index":2,"state":"ACTIVE","step_type":"tool","tool_name":"run_command"}}`,
		`{"event":"step_update","step_update":{"conversation_id":"conv-denied-1","step_index":2,"state":"ERROR","step_type":"tool","tool_name":"run_command"}}`,
		`{"event":"result","result":{"conversation_id":"conv-denied-1","status":"SUCCESS","response":"","denied_actions":[{"action":"command","display_name":"Bash"}]}}`,
	}, "\n")

	var events []driver.Event
	driver.ParseAGYStream(strings.NewReader(stream), func(ev driver.Event) {
		events = append(events, ev)
	})
	if len(events) != 4 {
		t.Fatalf("expected 4 events (init + active tool + failed tool + terminal), got %d: %+v", len(events), events)
	}
	if events[2].Kind != "tool_call" || events[2].Summary != "run_command [failed]" {
		t.Fatalf("expected failed tool_call event, got %+v", events[2])
	}
	term := events[3]
	if !term.Terminal || term.TerminalState != domain.RunStateFailedFatal || term.ErrorCode != "permission_denied" {
		t.Fatalf("expected permission_denied terminal failure, got %+v", term)
	}
	if !strings.Contains(term.ErrorMessage, "Bash (command)") {
		t.Fatalf("expected denied action detail in ErrorMessage, got %q", term.ErrorMessage)
	}
}

func TestAGYDriverSkipsDefaultEffortForSuffixedModel(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name         string
		defaultModel string
		model        string
		effort       string
		wantEffort   string
	}{
		{
			name:       "explicit suffixed model skips profile default effort",
			model:      "gemini-4-carbon-low",
			wantEffort: "",
		},
		{
			name:         "default suffixed model skips profile default effort",
			defaultModel: "claude-sonnet-5-5-high",
			wantEffort:   "",
		},
		{
			name:       "unsuffixed model applies profile default effort",
			model:      "gemini-pro-orchestrator-neon",
			wantEffort: "medium",
		},
		{
			name:       "empty model applies profile default effort",
			wantEffort: "medium",
		},
		{
			name:       "explicit effort on suffixed model is forwarded verbatim",
			model:      "gemini-4-carbon-low",
			effort:     "high",
			wantEffort: "high",
		},
	}
	// Pre-create fake-agy scripts before launching parallel subtests to avoid Linux ETXTBSY
	// ("text file busy") when one goroutine forks/execs while another holds a write fd open.
	type preparedCase struct {
		name         string
		defaultModel string
		model        string
		effort       string
		wantEffort   string
		fakeBin      string
		argsLog      string
	}
	prepared := make([]preparedCase, 0, len(cases))
	for _, tc := range cases {
		dir := t.TempDir()
		argsLog := filepath.Join(dir, "agy-args.txt")
		fakeBin := filepath.Join(dir, "fake-agy")
		script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + argsLog + "\n"
		if err := os.WriteFile(fakeBin, []byte(script), 0o700); err != nil {
			t.Fatalf("write fake agy (%s): %v", tc.name, err)
		}
		prepared = append(prepared, preparedCase{
			name:         tc.name,
			defaultModel: tc.defaultModel,
			model:        tc.model,
			effort:       tc.effort,
			wantEffort:   tc.wantEffort,
			fakeBin:      fakeBin,
			argsLog:      argsLog,
		})
	}
	for _, tc := range prepared {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			drv := driver.NewAGYDriver(driver.InstanceProfile{
				ID:            "agy",
				Kind:          "agy",
				Binary:        tc.fakeBin,
				DefaultModel:  tc.defaultModel,
				DefaultEffort: "medium",
			}, nil)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			h, err := drv.Start(ctx, driver.RunSpec{
				RunID:           "r-effort-" + strings.ReplaceAll(tc.name, " ", "-"),
				Prompt:          "ping",
				Model:           tc.model,
				ReasoningEffort: tc.effort,
				ReadOnly:        true,
			})
			if err != nil {
				t.Fatalf("agy.Start: %v", err)
			}
			for range h.Events() {
			}

			raw, err := os.ReadFile(tc.argsLog)
			if err != nil {
				t.Fatalf("read args: %v", err)
			}
			text := string(raw)
			if tc.wantEffort == "" {
				if strings.Contains(text, "--effort\n") {
					t.Fatalf("expected --effort to be omitted for model=%q defaultModel=%q, got:\n%s", tc.model, tc.defaultModel, text)
				}
				return
			}
			want := "--effort\n" + tc.wantEffort
			if !strings.Contains(text, want) {
				t.Fatalf("expected args to contain %q, got:\n%s", want, text)
			}
		})
	}
}

func TestModelHasEffortSuffix(t *testing.T) {
	t.Parallel()
	cases := map[string]bool{
		"gemini-4-carbon-low":          true,
		"gemini-4-carbon-medium":       true,
		"claude-sonnet-5-5-high":       true,
		"GEMINI-4-NEON-XHIGH":          true,
		"claude-opus-5-5-max":          true,
		"gemini-pro-orchestrator-neon": false,
		"gpt-5-mini":                   false,
		"-low":                         false,
		"":                             false,
	}
	for model, want := range cases {
		if got := domain.ModelHasEffortSuffix(model); got != want {
			t.Errorf("ModelHasEffortSuffix(%q) = %v, want %v", model, got, want)
		}
	}
}
