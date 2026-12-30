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
	events := eventsOf(t, kind, file)
	for _, ev := range events {
		if ev.Kind == "delta" || ev.Kind == "message" {
			answer += ev.Text
		}
	}
	return events[len(events)-1], answer
}

func turnEvents(t *testing.T, kind domain.HarnessKind, lines ...string) []protocol.AdapterEvent {
	t.Helper()
	file := filepath.Join(t.TempDir(), "turn.ndjson")
	if err := os.WriteFile(file, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return eventsOf(t, kind, file)
}

// eventsOf is all that an adapter makes of what a program printed, the end last.
func eventsOf(t *testing.T, kind domain.HarnessKind, file string) (events []protocol.AdapterEvent) {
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
	closeAfter(t, a)
	if err := a.StartOrResume(t.Context(), protocol.AdapterStartRequest{SessionID: "ses_broken", Harness: kind, CWD: t.TempDir(), UserPrompt: "整理值班手册"}); err != nil {
		t.Fatal(err)
	}
	for {
		select {
		case ev := <-a.Events():
			if events = append(events, ev); ev.Kind == "error" || ev.Kind == "completed" {
				return events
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

// A gateway that several accounts stand behind says in one fixed sentence that none has
// anything left. The executors pass it on, each in its own report.
func TestNoAccountLeftIsAUsedUpQuota(t *testing.T) {
	const said = "no eligible upstream account is currently available; the earliest account is expected to be available at 2026-12-25T04:07:01Z"
	back := time.Date(2026, 12, 25, 4, 7, 1, 0, time.UTC).Unix()
	claude, _ := brokenTurn(t, domain.HarnessCC, `{"type":"system","subtype":"init","session_id":"cc-1"}`,
		fmt.Sprintf(`{"type":"result","subtype":"success","is_error":true,"api_error_status":503,"result":%q}`, `API Error: 503 {"error":{"message":"`+said+`"}}`))
	codex, _ := brokenTurn(t, domain.HarnessCodex, `{"id":2,"result":{"thread":{"id":"thr"}}}`+"\n"+`{"method":"turn/started","params":{"turn":{"id":"tu"}}}`,
		fmt.Sprintf(`{"method":"error","params":{"error":{"message":%q,"codexErrorInfo":{"responseTooManyFailedAttempts":{"httpStatusCode":503}}},"willRetry":false}}`, "unexpected status 503 Service Unavailable: "+said))
	for name, end := range map[string]protocol.AdapterEvent{"claude": claude, "codex": codex} {
		if got := AsUsedUp(end); got.ErrorClass != domain.ErrQuotaExhaust || got.ResetsAt != back {
			t.Errorf("%s: %s %d %q", name, got.ErrorClass, got.ResetsAt, got.ErrorMessage)
		}
	}
	for _, other := range []string{"503 upstream unavailable", "no eligible upstream account is currently available", "the earliest account is expected to be available at 2026-12-25T04:07:01Z"} {
		if got := AsUsedUp(protocol.AdapterEvent{Kind: "error", ErrorClass: domain.ErrAPI5xx, ErrorMessage: other}); got.ErrorClass != domain.ErrAPI5xx || got.ResetsAt != 0 {
			t.Errorf("%q: %s %d", other, got.ErrorClass, got.ResetsAt)
		}
	}
}

func TestQuotasAreReportedAsTheExecutorsSayThem(t *testing.T) {
	quotas := func(kind domain.HarnessKind, lines ...string) (all [][]protocol.QuotaWindow) {
		for _, ev := range turnEvents(t, kind, lines...) {
			if ev.Kind == "quota" {
				all = append(all, ev.Quota)
			}
		}
		return all
	}
	got := quotas(domain.HarnessCC, `{"type":"system","subtype":"init","session_id":"cc-1"}`,
		`{"type":"rate_limit_event","rate_limit_info":{"status":"allowed_warning","resetsAt":1798700400,"rateLimitType":"five_hour","utilization":0.8}}`,
		`{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","resetsAt":1798900400,"rateLimitType":"seven_day_opus"}}`,
		`{"type":"result","subtype":"success","is_error":false,"result":"好"}`)
	if len(got) != 2 || got[0][0].Name != "five_hour" || got[0][0].Minutes != 300 || *got[0][0].Used != 0.8 || got[0][0].ResetsAt != 1798700400 {
		t.Errorf("claude: %+v", got)
	} else if got[1][0].For != "Opus" || got[1][0].Used != nil {
		t.Errorf("claude said nothing of how much is left: %+v", got[1])
	}
	begun := `{"id":2,"result":{"thread":{"id":"thr"}}}` + "\n" + `{"method":"turn/started","params":{"turn":{"id":"tu"}}}`
	limits := func(id, name string, percent int) string {
		return fmt.Sprintf(`{"method":"account/rateLimits/updated","params":{"rateLimits":{"limitId":%q,"limitName":%s,"primary":{"usedPercent":%d,"windowDurationMins":10080,"resetsAt":1798700400},"secondary":null}}}`, id, name, percent)
	}
	got = quotas(domain.HarnessCodex, begun, limits("codex", "null", 40), limits("codex", "null", 40), limits("codex_other", `"Other"`, 100),
		`{"method":"item/completed","params":{"item":{"type":"agentMessage","text":"好"}}}`, `{"method":"turn/completed","params":{"turn":{"id":"tu","status":"completed"}}}`)
	if len(got) != 2 || len(got[0]) != 1 || *got[0][0].Used != 0.4 || got[0][0].Minutes != 10080 || got[0][0].For != "" || len(got[1]) != 2 || got[1][1].For != "Other" {
		t.Errorf("codex: %+v", got)
	}
}

// What one limit says must not wipe out another, and one for a single model is not the
// end of the whole account.
func TestCodexTellsWhichLimitIsUsedUp(t *testing.T) {
	limits := func(id string, percent, at int) map[string]any {
		return map[string]any{"limitId": id, "primary": map[string]any{"usedPercent": float64(percent), "resetsAt": float64(at)}}
	}
	q := codexQuotas{}
	q.hear(limits("codex", 100, 50))
	q.hear(limits("codex_other", 10, 90))
	if at, only := q.resets(); at != 50 || only != "" {
		t.Errorf("another limit wiped it out: %d %q", at, only)
	}
	q.hear(limits("codex", 20, 50))
	q.hear(limits("codex_other", 100, 90))
	if at, only := q.resets(); at != 90 || only != "codex_other" {
		t.Errorf("%d %q", at, only)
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
		{"请求太大", []string{ended("413", "API Error: 413 request_too_large")}, domain.ErrTooLarge, "request_too_large"},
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
		{"请求太大", "unexpected status 413 Payload Too Large", `{"responseStreamConnectionFailed":{"httpStatusCode":413}}`, domain.ErrTooLarge, "413"},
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

// Codex would ask again for hours with what was refused for its size. The turn ends
// at the first refusal, also when Codex only says that it was interrupted.
func TestCodexDoesNotAskAgainWithTooMuch(t *testing.T) {
	const begun = `{"id":2,"result":{"thread":{"id":"thr"}}}` + "\n" + `{"method":"turn/started","params":{"turn":{"id":"tu"}}}`
	const refused = `{"method":"error","params":{"error":{"message":"unexpected status 413","codexErrorInfo":{"responseStreamConnectionFailed":{"httpStatusCode":413}}},"willRetry":true}}`
	for name, lines := range map[string][]string{
		"interrupted": {begun, refused, refused, `{"method":"turn/completed","params":{"turn":{"id":"tu","status":"interrupted"}}}`},
		"gone":        {begun, refused},
	} {
		t.Run(name, func(t *testing.T) {
			events, ends := turnEvents(t, domain.HarnessCodex, lines...), 0
			for _, ev := range events {
				if ev.Kind == "activity" {
					t.Errorf("it is asked again: %+v", ev)
				}
				if ev.Kind == "error" {
					ends++
				}
			}
			if end := events[len(events)-1]; ends != 1 || end.ErrorClass != domain.ErrTooLarge || !strings.Contains(end.ErrorMessage, "413") {
				t.Errorf("%d ends, the last is %+v", ends, end)
			}
		})
	}
}
