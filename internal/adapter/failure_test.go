package adapter

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/testprog"
)

// brokenTurn plays what a program printed to its adapter and returns the end of
// the turn, and whatever got through as an answer before it.
func brokenTurn(t *testing.T, kind domain.HarnessKind, lines ...string) (end protocol.AdapterEvent, answer string) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "turn.ndjson")
	if err := os.WriteFile(file, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return playTurn(t, kind, file)
}

func playTurn(t *testing.T, kind domain.HarnessKind, file string) (end protocol.AdapterEvent, answer string) {
	t.Helper()
	var a protocol.HarnessAdapter
	switch kind {
	case domain.HarnessCC:
		a = NewClaudeAdapter(writeReplayScript(t, file), "")
	case domain.HarnessCodex:
		a = NewCodexAdapter(writeCodexReplay(t, file), "")
	case domain.HarnessAgy:
		a = NewAgyAdapter(writeReplayScript(t, file), "")
	default:
		a = NewPiAdapter(writeReplayScript(t, file), "", PiProviderConfig{}, nil)
	}
	t.Cleanup(func() { _ = a.Close(t.Context()) })
	if err := a.StartOrResume(t.Context(), protocol.AdapterStartRequest{SessionID: "ses_broken", Harness: kind, CWD: t.TempDir(), UserPrompt: "整理值班手册"}); err != nil {
		t.Fatal(err)
	}
	for {
		select {
		case ev := <-a.Events():
			switch ev.Kind {
			case "delta", "message":
				answer += ev.Text
			case "error", "completed":
				return ev, answer
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the turn never ended")
		}
	}
}

const resets = 1798700400

// The samples follow the published types, see tests/fixtures/replay/README.md.
func TestUsedUpQuotaSaysWhenItIsBack(t *testing.T) {
	for kind, want := range map[domain.HarnessKind]string{domain.HarnessCC: "claude", domain.HarnessCodex: "codex"} {
		end, answer := playTurn(t, kind, replayFixturePath(t, want+"/turn_rate_limit.ndjson"))
		if end.ErrorClass != domain.ErrQuotaExhaust || end.ResetsAt != resets || !strings.HasPrefix(end.ErrorMessage, "You've hit your ") {
			t.Errorf("%s: %s %d %q", want, end.ErrorClass, end.ResetsAt, end.ErrorMessage)
		}
		if answer != "" {
			t.Errorf("%s: the report got through as an answer: %q", want, answer)
		}
	}
}

func TestClaudeFailuresGoByTheirCode(t *testing.T) {
	said := func(code, parent, text string) string {
		return fmt.Sprintf(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":%q}]},"parent_tool_use_id":%s,"error":%q}`, text, parent, code)
	}
	ended := func(status, text string) string {
		return fmt.Sprintf(`{"type":"result","subtype":"success","is_error":true,"api_error_status":%s,"terminal_reason":"api_error","result":%q}`, status, text)
	}
	allowed := `{"type":"rate_limit_event","rate_limit_info":{"status":"allowed_warning","resetsAt":1798700400,"rateLimitType":"five_hour"}}`
	for _, tc := range []struct {
		name  string
		lines []string
		want  domain.ErrorClass
		says  string
	}{
		{"服务端限流，额度还在", []string{allowed, said("rate_limit", "null", "API Error: Server is temporarily limiting requests"), ended("429", "API Error: Server is temporarily limiting requests")}, domain.ErrRateLimit, "temporarily limiting"},
		{"余额不足", []string{said("billing_error", "null", "Credit balance is too low"), ended("400", "Credit balance is too low")}, "no_credit", "Credit balance"},
		{"没有登录", []string{said("authentication_failed", "null", "Not logged in · Please run /login"), ended("null", "Not logged in · Please run /login")}, domain.ErrAuthInvalid, "Not logged in"},
		{"模型不可用", []string{said("model_not_found", "null", "There's an issue with the selected model"), ended("404", "There's an issue with the selected model")}, domain.ErrModel, "selected model"},
		{"服务出错", []string{said("server_error", "null", "API Error: Overloaded"), ended("529", "API Error: Overloaded")}, domain.ErrAPI5xx, "Overloaded"},
		{"只有状态码", []string{ended("503", "API Error: Service Unavailable")}, domain.ErrAPI5xx, "Unavailable"},
		{"模型拒绝回答", []string{`{"type":"system","subtype":"model_refusal_no_fallback","content":"declined"}`, ended("null", "API Error: safeguards flagged this message")}, domain.ErrPolicyBlocked, "safeguards"},
		{"没见过的错误码", []string{said("moon_phase", "null", "Something new"), ended("418", "Something new")}, domain.ErrProtocol, "Something new (moon_phase 418)"},
		{"话里有 authors", []string{ended("null", "Could not read authors.txt")}, domain.ErrProtocol, "Could not read authors.txt"},
		{"话里有 429 和 500", []string{ended("null", "Wrote 429 of 500 lines")}, domain.ErrProtocol, "Wrote 429 of 500 lines"},
		{"只是子任务碰到限流", []string{said("rate_limit", `"toolu_1"`, "You've hit your session limit"), ended("null", "hook stopped the turn")}, domain.ErrProtocol, "hook stopped"},
		{"限流后又好了，停在别处", []string{said("rate_limit", "null", "limited"), `{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"接着做"}]},"parent_tool_use_id":null}`, ended("null", "hook stopped the turn")}, domain.ErrProtocol, "hook stopped"},
		{"没有 result 字段的结束", []string{`{"type":"result","subtype":"error_during_execution","is_error":true,"errors":["No conversation found with session ID: x"],"startup_failure_reason":"resume_target_not_found"}`}, domain.ErrProtocol, "No conversation found with session ID: x (resume_target_not_found)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			end, _ := brokenTurn(t, domain.HarnessCC, append([]string{`{"type":"system","subtype":"init","session_id":"cc-1"}`}, tc.lines...)...)
			if end.ErrorClass != tc.want || !strings.Contains(end.ErrorMessage, tc.says) || end.ResetsAt != 0 {
				t.Errorf("%s %d %q", end.ErrorClass, end.ResetsAt, end.ErrorMessage)
			}
		})
	}
}

func TestCodexFailuresGoByTheirCode(t *testing.T) {
	const begun = `{"id":2,"result":{"thread":{"id":"thr"}}}` + "\n" + `{"method":"turn/started","params":{"turn":{"id":"tu"}}}`
	for _, tc := range []struct {
		name, text, info string
		want             domain.ErrorClass
		says             string
	}{
		{"短时限流", "stream error", `"rateLimitExceeded"`, domain.ErrRateLimit, "stream error"},
		{"重试完还是 429", "exceeded retry limit", `{"responseTooManyFailedAttempts":{"httpStatusCode":429}}`, domain.ErrRateLimit, "retry limit"},
		{"花费上限", "spend limit", `"organizationSpendLimitExceeded"`, domain.ErrQuotaExhaust, "spend limit"},
		{"登录失效", "Your access token could not be refreshed", `"unauthorized"`, domain.ErrAuthInvalid, "refreshed"},
		{"连接时 401", "unexpected status 401", `{"httpConnectionFailed":{"httpStatusCode":401}}`, domain.ErrAuthInvalid, "401"},
		{"模型不可用", "The model does not exist", `"modelNotFound"`, domain.ErrModel, "does not exist"},
		{"服务过载", "Selected model is at capacity", `"serverOverloaded"`, domain.ErrAPI5xx, "capacity"},
		{"服务端 502", "bad gateway", `{"responseStreamDisconnected":{"httpStatusCode":502}}`, domain.ErrAPI5xx, "bad gateway"},
		{"内容被拦下", "flagged", `"cyberPolicy"`, domain.ErrPolicyBlocked, "flagged"},
		{"断了线，没有状态码", "stream disconnected", `{"responseStreamDisconnected":{"httpStatusCode":null}}`, domain.ErrProtocol, "stream disconnected (responseStreamDisconnected)"},
		{"没见过的错误码", "Something new", `"moonPhase"`, domain.ErrProtocol, "Something new (moonPhase)"},
		{"话里有 rate", "Failed to generate a response", `null`, domain.ErrProtocol, "Failed to generate a response"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			detail := fmt.Sprintf(`{"message":%q,"codexErrorInfo":%s,"additionalDetails":null}`, tc.text, tc.info)
			for from, line := range map[string]string{
				"error":          `{"method":"error","params":{"error":` + detail + `,"willRetry":false}}`,
				"turn/completed": `{"method":"turn/completed","params":{"turn":{"id":"tu","status":"failed","error":` + detail + `}}}`,
			} {
				end, _ := brokenTurn(t, domain.HarnessCodex, begun, line)
				if end.ErrorClass != tc.want || !strings.Contains(end.ErrorMessage, tc.says) {
					t.Errorf("%s: %s %q", from, end.ErrorClass, end.ErrorMessage)
				}
			}
		})
	}
}

// These two put the code into their text. Only where it stands by itself does
// it count, so a full disk or a file name is no reason to go to another one.
func TestCodesInsideAReport(t *testing.T) {
	for _, tc := range []struct {
		kind domain.HarnessKind
		text string
		want domain.ErrorClass
	}{
		{domain.HarnessAgy, "RESOURCE_EXHAUSTED: quota exhausted", domain.ErrRateLimit},
		{domain.HarnessAgy, "rpc error: code = UNAUTHENTICATED desc = sign in", domain.ErrAuthInvalid},
		{domain.HarnessAgy, "UNAVAILABLE: try again", domain.ErrAPI5xx},
		{domain.HarnessAgy, "disk quota exceeded while writing authors.txt", domain.ErrProtocol},
		{domain.HarnessPi, "529 overloaded", domain.ErrAPI5xx},
		{domain.HarnessPi, "OpenAI API error (429): slow down", domain.ErrRateLimit},
		{domain.HarnessPi, "401: {\\\"message\\\":\\\"bad key\\\"}", domain.ErrAuthInvalid},
		{domain.HarnessPi, "disk quota exceeded after 500 files", domain.ErrProtocol},
	} {
		line := `{"event":"result","result":{"status":"ERROR","error":"` + tc.text + `"}}`
		if tc.kind == domain.HarnessPi {
			line = `{"type":"message_end","message":{"role":"assistant","stopReason":"error","errorMessage":"` + tc.text + `"}}`
		}
		if end, _ := brokenTurn(t, tc.kind, line); end.ErrorClass != tc.want {
			t.Errorf("%s %q is %s, want %s", tc.kind, tc.text, end.ErrorClass, tc.want)
		}
	}
}

// The field names are made up, agy has not published them.
func TestAgyIsBelievedOnlyByItsStatusName(t *testing.T) {
	for line, want := range map[string]domain.ErrorClass{
		`AGY_ERROR: {"s":"RESOURCE_EXHAUSTED","c":8}`:                   domain.ErrRateLimit,
		`AGY_ERROR: {"s":"UNAUTHENTICATED","c":16}`:                     domain.ErrAuthInvalid,
		`AGY_ERROR: {"s":"UNAVAILABLE","c":503}`:                        domain.ErrAPI5xx,
		`AGY_ERROR: {"s":"INTERNAL","elapsed":503}`:                     "",
		`AGY_ERROR: {"m":"the page says RESOURCE_EXHAUSTED somewhere"}`: "",
		`RESOURCE_EXHAUSTED`:                                            "",
	} {
		if got := agyReported("loading\n" + line + "\n"); got != want {
			t.Errorf("%s: %q, want %q", line, got, want)
		}
	}
}

// Pi tries again by itself. A turn that worked the second time has not failed.
func TestPiThatGotThroughOnTheSecondTryHasNotFailed(t *testing.T) {
	script := filepath.Join(t.TempDir(), "pi")
	body := `#!/bin/sh
echo '{"type":"session","id":"pi-again"}'
echo '{"type":"message_end","message":{"role":"assistant","content":[],"stopReason":"error","errorMessage":"529 overloaded"}}'
echo '{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"done"}],"stopReason":"stop"}}'
echo '{"type":"agent_end"}'
`
	if err := testprog.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	pi := NewPiAdapter(script, "", PiProviderConfig{Provider: "openai-compatible", BaseURL: "https://provider.example/v1", Model: "m"}, nil)
	if err := pi.StartOrResume(t.Context(), protocol.AdapterStartRequest{SessionID: "ses_pi", Harness: HarnessPi, CWD: t.TempDir(), CleanEnv: []string{"PATH=/usr/bin:/bin"}, UserPrompt: "go"}); err != nil {
		t.Fatal(err)
	}
	for ev := range pi.Events() {
		switch ev.Kind {
		case "error":
			t.Fatalf("%s %s", ev.ErrorClass, ev.ErrorMessage)
		case "completed":
			return
		}
	}
}

// Fields as in ThreadItem of codex-cli 0.179.0. Waiting for a helper is no work.
func TestCodexTellsThatAHelperWorks(t *testing.T) {
	item := map[string]any{"type": "collabAgentToolCall", "id": "c1", "tool": "spawnAgent", "status": "completed", "prompt": "push it"}
	if ev := codexItemEvent("ses_1", item, false); ev == nil || ev.ToolKind != "agent" || ev.ToolTarget != "push it" || ev.ToolStatus != "ok" {
		t.Fatalf("%+v", ev)
	}
	item["tool"] = "wait"
	if ev := codexItemEvent("ses_1", item, true); ev != nil {
		t.Fatalf("%+v", ev)
	}
}
