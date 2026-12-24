package adapter

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/testprog"
)

func replayFixturePath(t *testing.T, rel string) string {
	t.Helper()
	p := filepath.Join("..", "..", "tests", "fixtures", "replay", rel)
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("missing replay fixture %s: %v", p, err)
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		t.Fatal(err)
	}
	return abs
}

func writeReplayScript(t *testing.T, fixturePath string) string {
	t.Helper()
	script := filepath.Join(t.TempDir(), "replay.sh")
	body := "#!/bin/sh\ncat '" + fixturePath + "'\n"
	if err := testprog.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return script
}

func TestReplayClaudeSuccessAndRateLimit(t *testing.T) {
	ca := NewClaudeAdapter(writeReplayScript(t, replayFixturePath(t, "claude/turn_success.ndjson")), "")
	if err := ca.StartOrResume(t.Context(), protocol.AdapterStartRequest{
		SessionID:  "ses_replay_cc_ok",
		Harness:    domain.HarnessCC,
		CWD:        t.TempDir(),
		UserPrompt: "replay",
	}); err != nil {
		t.Fatal(err)
	}

	var started, gotUsage, gotDone bool
	var deltas []string
	var msg string
	for !gotDone {
		select {
		case ev := <-ca.Events():
			switch ev.Kind {
			case "started":
				started = ev.CLISessionID == "cc-replay-001" && strings.Contains(ev.CLIResumeCmd, "cc-replay-001")
			case "delta":
				deltas = append(deltas, ev.Text)
			case "usage":
				gotUsage = ev.InputTokens == 120 && ev.CachedTokens == 80 && ev.CacheWrite == 16 && ev.OutputTokens == 12 && ev.PrefixReused && ev.CostUSD > 0
			case "message":
				msg = ev.Text
			case "completed":
				gotDone = true
			case "error":
				t.Fatalf("unexpected error: %s %s", ev.ErrorClass, ev.ErrorMessage)
			}
		case <-time.After(stopLimit):
			t.Fatal("timeout waiting for claude replay")
		}
	}
	if !started || !gotUsage || strings.Join(deltas, "") != "Replay OK" || msg != "Replay OK" {
		t.Fatalf("unexpected claude replay result: started=%v usage=%v deltas=%v msg=%q", started, gotUsage, deltas, msg)
	}

	// Rate limit error replay.
	caErr := NewClaudeAdapter(writeReplayScript(t, replayFixturePath(t, "claude/turn_rate_limit.ndjson")), "")
	if err := caErr.StartOrResume(t.Context(), protocol.AdapterStartRequest{
		SessionID:  "ses_replay_cc_429",
		Harness:    domain.HarnessCC,
		CWD:        t.TempDir(),
		UserPrompt: "replay 429",
	}); err != nil {
		t.Fatal(err)
	}
	var gotRL bool
	for !gotRL {
		select {
		case ev := <-caErr.Events():
			if ev.Kind == "error" {
				if ev.ErrorClass != domain.ErrQuotaExhaust {
					t.Fatalf("expected ErrQuotaExhaust, got %s (%s)", ev.ErrorClass, ev.ErrorMessage)
				}
				gotRL = true
			}
		case <-time.After(stopLimit):
			t.Fatal("timeout waiting for claude 429 replay")
		}
	}
}

// Codex is bidirectional. Keep stdin open until the adapter has sent
// each request, including the two approval responses in the success trace.
func writeCodexReplay(t *testing.T, fixture string) string {
	t.Helper()
	data, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(t.TempDir(), "codex-replay.sh")
	if err := os.WriteFile(script+".ndjson", data, 0600); err != nil {
		t.Fatal(err)
	}
	const body = `#!/bin/sh
set -eu
expect_rpc() {
    IFS= read -r rpc || exit 1
    case "$rpc" in
        *"$1"*) ;;
        *) exit 1 ;;
    esac
}
expect_rpc '"method":"initialize"'
expect_rpc '"method":"thread/start"'
while IFS= read -r line <&3; do
    printf '%s\n' "$line"
    case "$line" in
        *'"thread":{'*) expect_rpc '"method":"turn/start"' ;;
        *'"method":"mcpServer/elicitation/request"'*) expect_rpc '"action":"accept"' ;;
        *'"method":"item/commandExecution/requestApproval"'*) expect_rpc '"decision":"accept"' ;;
    esac
done 3< "$0.ndjson"
`
	if err := testprog.WriteFile(script, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	return script
}

func TestReplayCodexSuccessAndRateLimit(t *testing.T) {
	cx := NewCodexAdapter(writeCodexReplay(t, replayFixturePath(t, "codex/turn_success.ndjson")), "")
	if err := cx.StartOrResume(t.Context(), protocol.AdapterStartRequest{
		SessionID:  "ses_replay_cx_ok",
		Harness:    domain.HarnessCodex,
		CWD:        t.TempDir(),
		UserPrompt: "replay codex",
	}); err != nil {
		t.Fatal(err)
	}

	var started, gotApproval, gotCompact, gotUsage, gotDone bool
	var deltas []string
	var msg string
	for !gotDone {
		select {
		case ev := <-cx.Events():
			switch ev.Kind {
			case "started":
				started = ev.CLISessionID == "thr-replay-001" && strings.Contains(ev.CLIResumeCmd, "thr-replay-001")
			case "approval":
				gotApproval = true
				if err := cx.ResolveApproval(t.Context(), ev.SessionID, ev.ApprovalID, true); err != nil {
					t.Fatal(err)
				}
			case "delta":
				deltas = append(deltas, ev.Text)
			case "compacted":
				gotCompact = true
			case "usage":
				gotUsage = ev.InputTokens == 200 && ev.CachedTokens == 150 && ev.CacheWrite == 25 && ev.OutputTokens == 18 && ev.PrefixReused
			case "message":
				msg = ev.Text
			case "completed":
				gotDone = true
			case "error":
				t.Fatalf("unexpected error: %s %s", ev.ErrorClass, ev.ErrorMessage)
			}
		case <-time.After(stopLimit):
			t.Fatal("timeout waiting for codex replay")
		}
	}
	if !started || !gotApproval || !gotCompact || !gotUsage || strings.Join(deltas, "") != "Codex Replay OK" || msg != "Codex Replay OK" {
		t.Fatalf("unexpected codex replay: started=%v approval=%v compact=%v usage=%v deltas=%v msg=%q", started, gotApproval, gotCompact, gotUsage, deltas, msg)
	}

	// Rate limit error replay.
	cxErr := NewCodexAdapter(writeCodexReplay(t, replayFixturePath(t, "codex/turn_rate_limit.ndjson")), "")
	if err := cxErr.StartOrResume(t.Context(), protocol.AdapterStartRequest{
		SessionID: "ses_replay_cx_429",
		Harness:   domain.HarnessCodex,
		CWD:       t.TempDir(),
		// Exceed the pipe buffer so a peer that exits without reading
		// turn/start cannot pass by winning a scheduling race.
		UserPrompt: strings.Repeat("replay codex 429", 1<<13),
	}); err != nil {
		t.Fatal(err)
	}
	var gotRL bool
	for !gotRL {
		select {
		case ev := <-cxErr.Events():
			if ev.Kind == "error" {
				if ev.ErrorClass != domain.ErrQuotaExhaust || !strings.Contains(ev.ErrorMessage, "usage limit") {
					t.Fatalf("expected ErrQuotaExhaust, got %s (%s)", ev.ErrorClass, ev.ErrorMessage)
				}
				gotRL = true
			}
		case <-time.After(stopLimit):
			t.Fatal("timeout waiting for codex 429 replay")
		}
	}
}

// What codex-cli 0.179.0 and Claude Code really answer to a model the account
// cannot use (2026-12-24). It is the choice that is wrong, not the executor.
func TestReplayAModelTheAccountCannotUse(t *testing.T) {
	for name, ad := range map[string]protocol.HarnessAdapter{
		"codex":  NewCodexAdapter(writeCodexReplay(t, replayFixturePath(t, "codex/turn_model_refused.ndjson")), ""),
		"claude": NewClaudeAdapter(writeReplayScript(t, replayFixturePath(t, "claude/turn_model_refused.ndjson")), ""),
		"agy":    NewAgyAdapter(writeReplayScript(t, replayFixturePath(t, "agy/turn_model_refused.ndjson")), ""),
	} {
		t.Run(name, func(t *testing.T) {
			if err := ad.StartOrResume(t.Context(), protocol.AdapterStartRequest{SessionID: "ses_replay_model", CWD: t.TempDir(), UserPrompt: strings.Repeat("replay", 1<<14)}); err != nil {
				t.Fatal(err)
			}
			for {
				select {
				case ev := <-ad.Events():
					if ev.Kind != "error" {
						continue
					}
					if ev.ErrorClass != domain.ErrModel || !strings.Contains(ev.ErrorMessage, "model") {
						t.Fatalf("%s: %s", ev.ErrorClass, ev.ErrorMessage)
					}
					return
				case <-time.After(stopLimit):
					t.Fatal("no end")
				}
			}
		})
	}
}

func TestReplayAgySuccessAndRateLimitAndFlagsOrder(t *testing.T) {
	argsLog := filepath.Join(t.TempDir(), "agy-args.txt")
	fixture := replayFixturePath(t, "agy/turn_success.ndjson")
	script := filepath.Join(t.TempDir(), "agy-replay.sh")
	body := "#!/bin/sh\nprintf '%s\n' \"$@\" > '" + argsLog + "'\ncat '" + fixture + "'\n"
	if err := testprog.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	ag := NewAgyAdapter(script, "/unused/alex-mcp-shim")
	if err := ag.StartOrResume(t.Context(), protocol.AdapterStartRequest{
		SessionID:      "ses_replay_agy_ok",
		Harness:        domain.HarnessAgy,
		Model:          "agy-model-replay",
		Effort:         "low",
		PermissionMode: domain.PermAuto,
		CWD:            t.TempDir(),
		ScopeRoots:     []string{t.TempDir()},
		UserPrompt:     "replay agy",
	}); err != nil {
		t.Fatal(err)
	}

	var started, gotUsage, gotDone bool
	var deltas []string
	var msg string
	for !gotDone {
		select {
		case ev := <-ag.Events():
			switch ev.Kind {
			case "started":
				started = ev.CLISessionID == "conv-replay-001" && strings.Contains(ev.CLIResumeCmd, "conv-replay-001")
			case "delta":
				deltas = append(deltas, ev.Text)
			case "usage":
				gotUsage = ev.InputTokens == 95 && ev.CachedTokens == 60 && ev.OutputTokens == 9 && ev.PrefixReused
			case "message":
				msg = ev.Text
			case "completed":
				gotDone = true
			case "error":
				t.Fatalf("unexpected error: %s %s", ev.ErrorClass, ev.ErrorMessage)
			}
		case <-time.After(stopLimit):
			t.Fatal("timeout waiting for agy replay")
		}
	}
	if !started || !gotUsage || strings.Join(deltas, "") != "Agy Replay OK" || msg != "Agy Replay OK" {
		t.Fatalf("unexpected agy replay: started=%v usage=%v deltas=%v msg=%q", started, gotUsage, deltas, msg)
	}

	// Verify all flags strictly precede `-p` and no unsupported `--mcp-config` is emitted.
	rawArgs, err := os.ReadFile(argsLog)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(rawArgs)), "\n")
	if len(lines) < 2 || lines[len(lines)-2] != "-p" {
		t.Fatalf("expected `-p <prompt>` as the last two args, got %v", lines)
	}
	if slices.Contains(lines, "--effort") || !slices.Contains(lines, "agy-model-replay") {
		t.Fatalf("a model of agy's list is one at a set effort, got %v", lines)
	}
	if strings.Contains(string(rawArgs), "--mcp-config") {
		t.Fatalf("agy must not receive unsupported --mcp-config flag, got %v", lines)
	}

	// Rate limit error replay.
	agErr := NewAgyAdapter(writeReplayScript(t, replayFixturePath(t, "agy/turn_rate_limit.ndjson")), "")
	if err := agErr.StartOrResume(t.Context(), protocol.AdapterStartRequest{
		SessionID:  "ses_replay_agy_429",
		Harness:    domain.HarnessAgy,
		CWD:        t.TempDir(),
		UserPrompt: "replay agy 429",
	}); err != nil {
		t.Fatal(err)
	}
	var gotRL bool
	for !gotRL {
		select {
		case ev := <-agErr.Events():
			if ev.Kind == "error" {
				if ev.ErrorClass != domain.ErrRateLimit {
					t.Fatalf("expected ErrRateLimit, got %s (%s)", ev.ErrorClass, ev.ErrorMessage)
				}
				gotRL = true
			}
		case <-time.After(stopLimit):
			t.Fatal("timeout waiting for agy 429 replay")
		}
	}
}

// The steps of two real turns of agy 1.6.3 (2026-12-24): commands with exit code
// 0 and 1, a file written, edited, missing and a picture, and a web search.
func TestReplayAgyShowsWhatItDid(t *testing.T) {
	ag := NewAgyAdapter(writeReplayScript(t, replayFixturePath(t, "agy/turn_tools.ndjson")), "")
	if err := ag.StartOrResume(t.Context(), protocol.AdapterStartRequest{SessionID: "ses_replay_agy_tools", Harness: domain.HarnessAgy, CWD: t.TempDir(), UserPrompt: "replay"}); err != nil {
		t.Fatal(err)
	}
	var got []string
	running := map[string]string{}
	ids := map[string]bool{}
	for done := false; !done; {
		select {
		case ev := <-ag.Events():
			switch ev.Kind {
			case "tool_started":
				running[ev.ToolCallID] = ev.ToolTarget
			case "tool_completed":
				if target, ok := running[ev.ToolCallID]; !ok || target != ev.ToolTarget || ids[ev.ToolCallID] {
					t.Errorf("%s ended without having begun, or twice", ev.ToolTarget)
				}
				ids[ev.ToolCallID] = true
				got = append(got, strings.Join([]string{ev.ToolKind, ev.ToolName, ev.ToolTarget, ev.ToolStatus}, " | "))
				if ev.DurationMS <= 0 {
					t.Errorf("%s took no time", ev.ToolTarget)
				}
				if ev.ToolTarget == "cat nofile.txt" && (ev.ToolOutput != "cat: nofile.txt: No such file or directory\n" || ev.ToolInput != "cat nofile.txt") {
					t.Errorf("the command shows as %q → %q", ev.ToolInput, ev.ToolOutput)
				}
				if ev.ToolStatus == "error" && ev.ToolName == "read_file" && ev.ToolOutput != "file does not exist" {
					t.Errorf("the reason got lost: %q", ev.ToolOutput)
				}
			case "error":
				t.Fatalf("%s: %s", ev.ErrorClass, ev.ErrorMessage)
			case "completed":
				done = true
			}
		case <-time.After(stopLimit):
			t.Fatal("timeout")
		}
	}
	want := []string{
		"command | run_command | ls -la | ok",
		"command | run_command | cat nofile.txt | error",
		"file | write_file | /work/app/out.txt | ok",
		"file | edit_file | /work/app/out.txt | ok",
		"file | read_file | /work/app/none.txt | error",
		"file | read_file | /work/app/pay.png | ok",
		"search | search_web | Go 1.26 release | ok",
	}
	if !slices.Equal(got, want) {
		t.Errorf("shown\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestReplayPiSuccessAndRateLimit(t *testing.T) {
	const testSecret = "leaked-test-secret-should-redact"
	envLog := filepath.Join(t.TempDir(), "pi-env.txt")
	fixture := replayFixturePath(t, "pi/turn_success.ndjson")
	script := filepath.Join(t.TempDir(), "pi-replay.sh")
	body := "#!/bin/sh\nenv > '" + envLog + "'\ncat '" + fixture + "'\n"
	if err := testprog.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	resolver := func(_ context.Context, ref string) (string, error) {
		if ref == "pi_api_key" {
			return testSecret, nil
		}
		return "", os.ErrNotExist
	}
	pi := NewPiAdapter(script, "", PiProviderConfig{
		Provider:       "openai-compatible",
		BaseURL:        "https://provider.example/v1",
		Model:          "pi-model-replay",
		APIKeyVaultRef: "pi_api_key",
	}, resolver)
	if err := pi.StartOrResume(t.Context(), protocol.AdapterStartRequest{
		SessionID:  "ses_replay_pi_ok",
		Harness:    HarnessPi,
		CWD:        t.TempDir(),
		CleanEnv:   []string{"PATH=/usr/bin:/bin", "PI_API_KEY=" + testSecret, "ALEX_VAULT_KEY=" + testSecret},
		UserPrompt: "replay pi",
	}); err != nil {
		t.Fatal(err)
	}

	var started, gotToolCall, gotToolRes, gotUsage, gotDone bool
	var streamed strings.Builder
	var msg string
	for !gotDone {
		select {
		case ev := <-pi.Events():
			switch ev.Kind {
			case "started":
				started = ev.CLISessionID == "pi-replay-001" && strings.Contains(ev.CLIResumeCmd, "pi-replay-001")
			case "delta":
				streamed.WriteString(ev.Text)
			case "tool_started":
				if ev.ToolName == "read_file" {
					gotToolCall = true
				}
			case "tool_completed":
				if ev.ToolName == "read_file" && ev.ToolStatus == "ok" {
					gotToolRes = true
				}
			case "usage":
				gotUsage = ev.InputTokens == 110 && ev.CachedTokens == 45 && ev.OutputTokens == 14 && ev.PrefixReused && ev.CostUSD > 0
			case "message":
				msg = ev.Text
			case "completed":
				gotDone = true
			case "error":
				t.Fatalf("unexpected error: %s %s", ev.ErrorClass, ev.ErrorMessage)
			}
		case <-time.After(stopLimit):
			t.Fatal("timeout waiting for pi replay")
		}
	}
	if !started || !gotToolCall || !gotToolRes || !gotUsage || !strings.Contains(msg, "Pi Replay OK") {
		t.Fatalf("unexpected pi replay: started=%v toolCall=%v toolRes=%v usage=%v msg=%q", started, gotToolCall, gotToolRes, gotUsage, msg)
	}
	// Verify child ENV never contains API keys or Vault secrets.
	rawEnv, err := os.ReadFile(envLog)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawEnv), testSecret) || strings.Contains(string(rawEnv), "PI_API_KEY=") || strings.Contains(string(rawEnv), "ALEX_VAULT_KEY=") {
		t.Fatalf("secret leaked into pi subprocess env: %s", string(rawEnv))
	}

	// Rate limit + secret redaction replay.
	piErr := NewPiAdapter(writeReplayScript(t, replayFixturePath(t, "pi/turn_rate_limit.ndjson")), "", PiProviderConfig{
		Provider:       "openai-compatible",
		APIKeyVaultRef: "pi_api_key",
	}, resolver)
	if err := piErr.StartOrResume(t.Context(), protocol.AdapterStartRequest{
		SessionID:  "ses_replay_pi_429",
		Harness:    HarnessPi,
		CWD:        t.TempDir(),
		UserPrompt: "replay pi 429",
	}); err != nil {
		t.Fatal(err)
	}
	var gotRL bool
	for !gotRL {
		select {
		case ev := <-piErr.Events():
			if ev.Kind == "error" {
				if ev.ErrorClass != domain.ErrRateLimit {
					t.Fatalf("expected ErrRateLimit, got %s (%s)", ev.ErrorClass, ev.ErrorMessage)
				}
				if strings.Contains(ev.ErrorMessage, testSecret) || !strings.Contains(ev.ErrorMessage, "[REDACTED]") {
					t.Fatalf("expected secret redacted in pi error message, got %q", ev.ErrorMessage)
				}
				gotRL = true
			}
		case <-time.After(stopLimit):
			t.Fatal("timeout waiting for pi 429 replay")
		}
	}
}
