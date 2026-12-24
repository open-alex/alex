package adapter

import (
	"cmp"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// playSteps plays what Claude printed and returns how its last word on every
// step reads, as "kind status".
func playSteps(t *testing.T, a protocol.HarnessAdapter) map[string]string {
	t.Helper()
	t.Cleanup(func() { _ = a.Close(t.Context()) })
	if err := a.StartOrResume(t.Context(), protocol.AdapterStartRequest{SessionID: "ses_1", Harness: a.Kind(), CWD: t.TempDir(), UserPrompt: "整理值班手册"}); err != nil {
		t.Fatal(err)
	}
	steps, kinds := map[string]string{}, map[string]string{}
	for {
		select {
		case ev := <-a.Events():
			switch ev.Kind {
			case "tool_started", "tool_completed":
				kinds[ev.ToolCallID] = cmp.Or(ev.ToolKind, kinds[ev.ToolCallID])
				steps[ev.ToolCallID] = kinds[ev.ToolCallID] + " " + ev.ToolStatus
			case "error", "completed":
				return steps
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the turn never ended")
		}
	}
}

// Fields as in sdk.d.ts and sdk-tools.d.ts of claude-agent-sdk 0.3.354, which
// belongs to Claude Code 2.1.354. Claude answers a call that goes to the
// background at once, long before anybody knows what came of it.
func TestClaudeStepInTheBackgroundIsNotDone(t *testing.T) {
	call := func(name string) string {
		return `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"one","name":"` + name + `","input":{"command":"make deploy"}}]},"parent_tool_use_id":null}`
	}
	answered := func(output string) string {
		return `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"one","content":"started"}]},"parent_tool_use_id":null` + output + `}`
	}
	started := func(more string) string {
		return `{"type":"system","subtype":"task_started","task_id":"b1","tool_use_id":"one","description":"deploy"` + more + `}`
	}
	settled := func(status string) string {
		return `{"type":"system","subtype":"task_notification","task_id":"b1","tool_use_id":"one","status":"` + status + `","output_file":"","summary":"deploy"}`
	}
	const (
		limit  = `{"type":"result","subtype":"success","is_error":true,"api_error_status":429,"result":"You've hit your session limit"}`
		done   = `{"type":"result","subtype":"success","is_error":false,"result":"好了"}`
		inBack = `,"tool_use_result":{"stdout":"","stderr":"","interrupted":false,"backgroundTaskId":"b1"}`
	)
	for _, tc := range []struct {
		name  string
		lines []string
		want  string
	}{
		{"后台命令，撞限额", []string{call("Bash"), answered(inBack), limit}, "command running"},
		{"后台命令，这一轮做完了", []string{call("Bash"), answered(inBack), done}, "command outcome_unknown"},
		{"后台命令后来成功", []string{call("Bash"), answered(inBack), settled("completed"), limit}, "command ok"},
		{"后台命令后来失败", []string{call("Bash"), answered(inBack), settled("failed"), limit}, "command error"},
		{"后台命令被掐断", []string{call("Bash"), answered(inBack), settled("stopped"), limit}, "command outcome_unknown"},
		{"只有任务事件说在后台", []string{call("Bash"), started(`,"task_type":"local_bash","is_backgrounded":true`), answered(""), limit}, "command running"},
		{"中途转到后台", []string{call("Bash"), started(`,"task_type":"local_bash","is_backgrounded":false`), `{"type":"system","subtype":"task_updated","task_id":"b1","patch":{"is_backgrounded":true}}`, answered(""), limit}, "command running"},
		{"前台命令", []string{call("Bash"), started(`,"task_type":"local_bash","is_backgrounded":false`), answered(`,"tool_use_result":{"stdout":"ok","stderr":"","interrupted":false}`), limit}, "command ok"},
		{"旧版本不说在不在后台", []string{call("Bash"), started(`,"task_type":"local_bash"`), answered(`,"tool_use_result":{"stdout":"ok","stderr":"","interrupted":false}`), limit}, "command ok"},
		{"没能启动", []string{call("Bash"), strings.Replace(answered(`,"tool_use_result":"Error: no such file"`), `"content":"started"`, `"content":"no such file","is_error":true`, 1), limit}, "command error"},
		{"后台助手", []string{call("Agent"), answered(`,"tool_use_result":{"status":"async_launched","isAsync":true,"agentId":"a1","description":"deploy","prompt":"make deploy","outputFile":""}`), limit}, "agent running"},
		{"云上的助手", []string{call("Agent"), answered(`,"tool_use_result":{"status":"remote_launched","taskId":"a1","sessionUrl":"","description":"deploy","prompt":"make deploy","outputFile":""}`), limit}, "agent running"},
		{"前台助手", []string{call("Task"), answered(`,"tool_use_result":{"status":"completed","agentId":"a1","content":[]}`), limit}, "agent ok"},
		{"再吩咐助手", []string{call("SendMessage"), answered(""), limit}, "agent ok"},
		{"一串助手", []string{call("Workflow"), answered(`,"tool_use_result":{"status":"async_launched","taskId":"w1","taskType":"local_workflow"}`), limit}, "agent running"},
		{"盯着一条命令", []string{call("Monitor"), started(`,"task_type":"local_monitor"`), answered(`,"tool_use_result":{"taskId":"b1","timeoutMs":0}`), limit}, "mcp running"},
		{"先放手的网页", []string{call("WebFetch"), answered(`,"tool_use_result":{"detachedToolCall":true}`), limit}, "search running"},
		{"上一次留下的后台命令", []string{settled("stopped"), done}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "turn.ndjson")
			lines := append([]string{`{"type":"system","subtype":"init","session_id":"cc-1"}`}, tc.lines...)
			if err := os.WriteFile(file, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := playSteps(t, NewClaudeAdapter(writeReplayScript(t, file), "")); got["one"] != tc.want {
				t.Errorf("%q, want %q", got["one"], tc.want)
			}
		})
	}
}

// Fields as in ThreadItem of codex-cli 0.179.0.
func TestCodexHidesNoStep(t *testing.T) {
	for _, tc := range []struct{ name, began, ended, want string }{
		{"助手的动静", ``, `{"type":"subAgentActivity","id":"one","kind":"completed","agentThreadId":"t2","agentPath":"/root/deploy","model":null,"reasoningEffort":null}`, "agent ok"},
		{"助手还在做", ``, `{"type":"subAgentActivity","id":"one","kind":"started","agentThreadId":"t2","agentPath":"/root/deploy","model":null,"reasoningEffort":null}`, "agent ok"},
		{"宿主工具做成了", `{"type":"dynamicToolCall","id":"one","tool":"deploy","arguments":{"to":"prod"},"status":"inProgress","success":null}`, `{"type":"dynamicToolCall","id":"one","tool":"deploy","arguments":{"to":"prod"},"status":"completed","success":true}`, "mcp ok"},
		{"宿主工具没做成", ``, `{"type":"dynamicToolCall","id":"one","tool":"deploy","arguments":{},"status":"completed","success":false}`, "mcp error"},
		{"宿主工具没说做没做成", ``, `{"type":"dynamicToolCall","id":"one","tool":"deploy","arguments":{},"status":"completed","success":null}`, "mcp outcome_unknown"},
		{"宿主工具还没回来", `{"type":"dynamicToolCall","id":"one","tool":"deploy","arguments":{},"status":"inProgress","success":null}`, ``, "mcp running"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lines := []string{`{"id":2,"result":{"thread":{"id":"thr"}}}`, `{"method":"turn/started","params":{"turn":{"id":"tu"}}}`}
			if tc.began != "" {
				lines = append(lines, `{"method":"item/started","params":{"item":`+tc.began+`}}`)
			}
			if tc.ended != "" {
				lines = append(lines, `{"method":"item/completed","params":{"item":`+tc.ended+`}}`)
			}
			lines = append(lines, `{"method":"turn/completed","params":{"turn":{"id":"tu","status":"failed","error":{"message":"limit","codexErrorInfo":"usageLimitExceeded"}}}}`)
			file := filepath.Join(t.TempDir(), "turn.ndjson")
			if err := os.WriteFile(file, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := playSteps(t, NewCodexAdapter(writeCodexReplay(t, file), "")); got["one"] != tc.want {
				t.Errorf("%q, want %q", got["one"], tc.want)
			}
		})
	}
}

// Antigravity names its helpers' tools like this, as of 1.6.3.
func TestAgyHelpersAreHelpers(t *testing.T) {
	for _, name := range []string{"invoke_subagent", "browser_subagent", "run_subagent"} {
		if kind := claudeToolKind(name); kind != "agent" {
			t.Errorf("%s is %s", name, kind)
		}
	}
	for name, want := range map[string]string{"Bash": "command", "Read": "file", "TaskOutput": "mcp", "TaskCreate": "mcp", "mcp__team__agent": "mcp"} {
		if kind := claudeToolKind(name); kind != want {
			t.Errorf("%s is %s", name, kind)
		}
	}
}

// What Claude Code 2.1.354 printed when the model refused with 429 while a command
// of the turn was still running. It stays until the command is done, and says so.
const (
	claudeLimitHead = `{"type":"system","subtype":"init","session_id":"cc-1","model":"claude-haiku-5-5","permissionMode":"default"}
{"type":"assistant","message":{"id":"m1","role":"assistant","model":"claude-haiku-5-5","content":[{"type":"tool_use","id":"one","name":"Bash","input":{"command":"sleep 12; echo finished > marker.txt","description":"deploy","run_in_background":true}}],"usage":{"input_tokens":10,"output_tokens":1,"cache_creation_input_tokens":0,"cache_read_input_tokens":0}},"parent_tool_use_id":null,"session_id":"cc-1"}
{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b1","run_id":"r1","task_type":"local_bash","description":"deploy","start_time":1798033712915}],"session_id":"cc-1"}
{"type":"system","subtype":"task_started","task_id":"b1","run_id":"r1","tool_use_id":"one","description":"deploy","is_backgrounded":true,"task_type":"local_bash","session_id":"cc-1"}
{"type":"user","message":{"role":"user","content":[{"tool_use_id":"one","type":"tool_result","content":"Command running in background with ID: b1.","is_error":false}]},"parent_tool_use_id":null,"session_id":"cc-1","tool_use_result":{"stdout":"","stderr":"","interrupted":false,"isImage":false,"noOutputExpected":false,"backgroundTaskId":"b1"}}
{"type":"assistant","message":{"id":"m2","model":"<synthetic>","role":"assistant","stop_reason":"stop_sequence","usage":{"input_tokens":0,"output_tokens":0,"cache_creation_input_tokens":0,"cache_read_input_tokens":0},"content":[{"type":"text","text":"API Error: Request rejected (429)"}]},"parent_tool_use_id":null,"session_id":"cc-1","error":"rate_limit","is_api_error_message":true,"api_error_status":429,"api_error_type":"rate_limit_error"}
{"type":"result","subtype":"success","is_error":true,"api_error_status":429,"api_error_type":"rate_limit_error","terminal_reason":"api_error","result":"API Error: Request rejected (429)","num_turns":2,"result_index":0,"session_id":"cc-1","total_cost_usd":0.0000035,"usage":{"input_tokens":10,"output_tokens":5,"cache_creation_input_tokens":0,"cache_read_input_tokens":0}}
`
	claudeLimitTail = `{"type":"system","subtype":"task_updated","task_id":"b1","run_id":"r1","patch":{"status":"completed","end_time":1798033724997},"session_id":"cc-1"}
{"type":"system","subtype":"task_notification","task_id":"b1","run_id":"r1","tool_use_id":"one","status":"completed","output_file":"","summary":"Background command \"deploy\" completed (exit code 0)","duration_ms":12080,"session_id":"cc-1"}
{"type":"system","subtype":"background_tasks_changed","tasks":[],"session_id":"cc-1"}
{"type":"assistant","message":{"id":"m3","model":"<synthetic>","role":"assistant","stop_reason":"stop_sequence","usage":{"input_tokens":0,"output_tokens":0,"cache_creation_input_tokens":0,"cache_read_input_tokens":0},"content":[{"type":"text","text":"API Error: Request rejected (429)"}]},"parent_tool_use_id":null,"session_id":"cc-1","error":"rate_limit","is_api_error_message":true,"api_error_status":429,"api_error_type":"rate_limit_error"}
{"type":"result","subtype":"success","is_error":true,"api_error_status":429,"api_error_type":"rate_limit_error","terminal_reason":"api_error","origin":{"kind":"task-notification","producer":"session-task","runId":"r1"},"result":"API Error: Request rejected (429)","num_turns":1,"result_index":1,"session_id":"cc-1","total_cost_usd":0.0000035,"usage":{"input_tokens":0,"output_tokens":0,"cache_creation_input_tokens":0,"cache_read_input_tokens":0}}
`
)

// atItsLimit plays that. then is what happens while the command runs, and has the
// rest of the recording in "$tail".
func atItsLimit(t *testing.T, then string) *ClaudeAdapter {
	t.Helper()
	dir := t.TempDir()
	for name, text := range map[string]string{"head": claudeLimitHead, "tail": claudeLimitTail} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	a := NewClaudeAdapter(script(t, `cat "`+dir+`/head"; tail="`+dir+`/tail"; `+then+`; exit 1`), "")
	t.Cleanup(func() { _ = a.Close(t.Context()) })
	startTurn(t, t.Context(), a, "")
	return a
}

// A limit does not end the command that runs in the background, so the turn goes on
// until that is done: another executor would work on the same files. Nobody read what
// Claude said meanwhile, which kept it from leaving, and the command never got a result.
func TestClaudeAtItsLimitWaitsForItsCommand(t *testing.T) {
	t.Parallel()
	for name, then := range map[string]string{
		"it ends by itself":   `sleep 1; cat "$tail"`,
		"a helper says a lot": `i=0; while [ $i -lt 400 ]; do printf '{"type":"assistant","parent_tool_use_id":"two","message":{"content":[{"type":"tool_use","id":"three","name":"Read","input":{"file_path":"%0500d"}}]}}\n' $i; i=$((i+1)); done; cat "$tail"`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := atItsLimit(t, then)
			var step, told string
			for limit := time.After(10 * time.Second); ; {
				select {
				case ev := <-a.Events():
					switch {
					case ev.Kind == "activity":
						told += ev.Text
					case ev.ToolCallID == "one":
						step = ev.ToolStatus
					case ev.Kind == "completed" || ev.Kind == "error":
						if ev.ErrorClass != domain.ErrRateLimit || step != "ok" {
							t.Errorf("it ended with %q, the command stands as %q", ev.ErrorClass, step)
						}
						if told != "额度用完了，在等后台命令结束。" {
							t.Errorf("the owner was told %q", told)
						}
						return
					}
				case <-limit:
					t.Fatalf("no end, the command stands as %q", step)
				}
			}
		})
	}
}

func TestClaudeWaitingForItsCommandCanBeStopped(t *testing.T) {
	t.Parallel()
	alive := filepath.Join(t.TempDir(), "alive")
	a := atItsLimit(t, `sh -c '`+writing(alive)+`'`)
	waitWriting(t, alive)
	begun := time.Now()
	stop(t, a)
	if _, end := turnEnd(t, a); end.Kind != "error" || time.Since(begun) > 10*time.Second {
		t.Errorf("after %s: %+v", time.Since(begun), end)
	}
	if grows(alive) {
		t.Error("the command still runs")
	}
}

// The model may take requests again by the time the command is done.
func TestClaudeComesBackAfterItsLimit(t *testing.T) {
	t.Parallel()
	a := atItsLimit(t, `echo '{"type":"result","subtype":"success","is_error":false,"result":"部署好了"}'; exit 0`)
	if text, end := turnEnd(t, a); end.Kind != "completed" || text != "部署好了" {
		t.Errorf("%q, %+v", text, end)
	}
}
