package driver

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestClaudeDriverSandboxedPermissionModes(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	argsLog := filepath.Join(dir, "args.txt")
	fakeClaude := filepath.Join(dir, "fake-claude")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + argsLog + "\nprintf '{\"type\":\"result\",\"subtype\":\"success\",\"result\":\"ok\"}\\n'\n"
	if err := os.WriteFile(fakeClaude, []byte(script), 0o700); err != nil {
		t.Fatalf("write fake claude: %v", err)
	}

	noopWrap := func(_ context.Context, cmd *exec.Cmd, _ RunSpec, _ bool) (*exec.Cmd, error) {
		return cmd, nil
	}

	runAndReadArgs := func(t *testing.T, wrap ExecWrapper, spec RunSpec) string {
		t.Helper()
		_ = os.Remove(argsLog)
		drv := NewClaudeDriver(InstanceProfile{ID: "claude-code", Kind: "claude-code", Binary: fakeClaude}, wrap)
		h, err := drv.Start(context.Background(), spec)
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		for range h.Events() {
		}
		raw, err := os.ReadFile(argsLog)
		if err != nil {
			t.Fatalf("read args log: %v", err)
		}
		return string(raw)
	}

	t.Run("sandboxed_auto_skips_inner_approval_prompt", func(t *testing.T) {
		runDir := t.TempDir()
		got := runAndReadArgs(t, noopWrap, RunSpec{
			RunID:    "run-auto",
			Prompt:   "hello",
			RunDir:   runDir,
			MCPURL:   "http://127.0.0.1:9740/mcp",
			MCPToken: "tok",
		})
		if !strings.Contains(got, "--dangerously-skip-permissions") {
			t.Fatalf("expected --dangerously-skip-permissions under outer OS sandbox, got:\n%s", got)
		}
		if strings.Contains(got, "acceptEdits") {
			t.Fatalf("unexpected acceptEdits under outer OS sandbox:\n%s", got)
		}
	})

	t.Run("sandboxed_readonly_uses_dontAsk_and_disallows_edits", func(t *testing.T) {
		runDir := t.TempDir()
		got := runAndReadArgs(t, noopWrap, RunSpec{
			RunID:    "run-ro",
			Prompt:   "inspect",
			RunDir:   runDir,
			ReadOnly: true,
			MCPURL:   "http://127.0.0.1:9740/mcp",
			MCPToken: "tok",
		})
		if strings.Contains(got, "--dangerously-skip-permissions") {
			t.Fatalf("ReadOnly claude run must NEVER pass --dangerously-skip-permissions:\n%s", got)
		}
		for _, want := range []string{"--permission-mode\ndontAsk", "Read,Grep,Glob,Bash,WebFetch,WebSearch,mcp__alex__*", "--disallowedTools\nEdit,Write,NotebookEdit"} {
			if !strings.Contains(got, want) {
				t.Fatalf("expected %q in sandboxed ReadOnly args, got:\n%s", want, got)
			}
		}
	})

	t.Run("unsandboxed_keeps_conservative_modes", func(t *testing.T) {
		roArgs := runAndReadArgs(t, nil, RunSpec{RunID: "run-no-wrap-ro", Prompt: "inspect", ReadOnly: true})
		if !strings.Contains(roArgs, "--permission-mode\nplan") {
			t.Fatalf("expected plan mode when unsandboxed ReadOnly, got:\n%s", roArgs)
		}
		autoArgs := runAndReadArgs(t, nil, RunSpec{RunID: "run-no-wrap-auto", Prompt: "edit"})
		if !strings.Contains(autoArgs, "--permission-mode\nacceptEdits") {
			t.Fatalf("expected acceptEdits when unsandboxed Auto, got:\n%s", autoArgs)
		}
		if !strings.Contains(roArgs, "--strict-mcp-config") || !strings.Contains(autoArgs, "--strict-mcp-config") {
			t.Fatalf("P1-A regression: expected --strict-mcp-config on all Claude runs, got ro=%q auto=%q", roArgs, autoArgs)
		}
	})
}

func TestParseClaudeStreamToolResultErrors(t *testing.T) {
	t.Parallel()
	stream := strings.Join([]string{
		`{"type":"assistant","session_id":"s-1","message":{"content":[{"type":"tool_use","id":"tu-1","name":"Bash","input":{"command":"ls /root"}},{"type":"tool_use","id":"tu-2","name":"Read","input":{"file_path":"a.go"}}]}}`,
		`{"type":"user","session_id":"s-1","message":{"content":[{"type":"tool_result","tool_use_id":"tu-1","is_error":true,"content":"EPERM: operation not permitted"},{"type":"tool_result","tool_use_id":"tu-2","is_error":false,"content":"package main"}]}}`,
		`{"type":"result","subtype":"success","session_id":"s-1","result":"done"}`,
	}, "\n")

	var events []Event
	ParseClaudeStream(strings.NewReader(stream), func(ev Event) {
		events = append(events, ev)
	})
	if len(events) != 4 {
		t.Fatalf("expected 4 events (2 tool_call + 1 tool_error + 1 terminal), got %d: %+v", len(events), events)
	}
	if events[0].Kind != "tool_call" || !strings.Contains(string(events[0].PayloadJSON), `"id":"tu-1"`) || strings.Contains(string(events[0].PayloadJSON), `"tu-2"`) {
		t.Fatalf("expected isolated per-block tool_use payload for tu-1, got %s", string(events[0].PayloadJSON))
	}
	if events[2].Kind != "tool_error" || !strings.Contains(events[2].Summary, "Bash [error]") || !strings.Contains(events[2].Summary, "EPERM") {
		t.Fatalf("expected tool_error with resolved Bash tool name, got %+v", events[2])
	}
	if !strings.Contains(string(events[2].PayloadJSON), `"tool_use_id":"tu-1"`) {
		t.Fatalf("expected tool_use_id in tool_error payload, got %s", string(events[2].PayloadJSON))
	}
}
