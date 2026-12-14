package driver

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// The child cannot send a terminal event until the driver drains more than a pipe's capacity.
func TestDriversDrainVerboseStderr(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		makeDriver func(InstanceProfile) HarnessDriver
		output     string
	}{
		{"agy", func(p InstanceProfile) HarnessDriver { return NewAGYDriver(p, nil) }, `echo '{"event":"result","result":{"status":"SUCCESS","response":"finished"}}'`},
		{"claude", func(p InstanceProfile) HarnessDriver { return NewClaudeDriver(p, nil) }, `echo '{"type":"result","subtype":"success","result":"finished"}'`},
		{"codex", func(p InstanceProfile) HarnessDriver { return NewCodexDriver(p, nil) }, `echo '{"type":"turn.completed","usage":{"input_tokens":1,"output_tokens":1}}'`},
		{"acp", func(p InstanceProfile) HarnessDriver { return NewACPDriver(p, nil) }, `read -r init
echo '{"jsonrpc":"2.0","id":1,"result":{}}'
read -r session
echo '{"jsonrpc":"2.0","id":2,"result":{"sessionId":"sample"}}'
read -r prompt
echo '{"jsonrpc":"2.0","id":3,"result":{"stopReason":"end_turn"}}'`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close() // Test fixture directory only.
			script := "#!/bin/sh\nset -eu\ndd if=/dev/zero bs=65536 count=64 >&2 2>/dev/null\n" + tc.output + "\n"
			if err := root.WriteFile("verbose", []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			d := tc.makeDriver(InstanceProfile{ID: tc.name, Kind: tc.name, Binary: filepath.Join(dir, "verbose")})
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			h, err := d.Start(ctx, RunSpec{RunID: "verbose", Prompt: "test", Workdir: dir})
			if err != nil {
				t.Fatal(err)
			}
			terminal := 0
			for ev := range h.Events() {
				if ev.Terminal {
					terminal++
					if ev.TerminalState != domain.RunStateSucceeded {
						t.Errorf("terminal state %q, context %v", ev.TerminalState, ctx.Err())
					}
				}
			}
			if terminal != 1 || ctx.Err() != nil {
				t.Fatalf("expected one terminal before deadline, got %d, context %v", terminal, ctx.Err())
			}
		})
	}
}

func TestStderrCaptureBoundsMemoryAndAcceptsAllBytes(t *testing.T) {
	t.Parallel()
	var capture stderrCapture
	for _, n := range []int{0, 17, stderrLimit - 18, 2, stderrLimit, 2 * stderrLimit} {
		p := make([]byte, n)
		written, err := capture.Write(p)
		if err != nil || written != n || capture.prefix.Len() > stderrLimit {
			t.Fatalf("write(%d) returned %d, %v; retained %d", n, written, err, capture.prefix.Len())
		}
	}
	if capture.prefix.Len() != stderrLimit {
		t.Fatal("lost diagnostic prefix")
	}
}

func TestSummarizeFailureDetailPreservesTrailingErrorOverLeadingWarning(t *testing.T) {
	t.Parallel()
	detail := "warning: Untrusted project-local configuration is disabled. Run `codex exec --trust` to allow project configuration and MCP servers for this and future chats in the project, including MCP commands outside the sandbox. Explicitly untrusted projects must have their trust setting updated first.\n2026-12-14T10:34:13.480907Z ERROR codex_skills_extension::host_service: failed to install system skills: io error while create system skills dir: Read-only file system (os error 30)\nReading additional input from stdin...\nError: thread/resume: thread/resume failed: no rollout found for thread id 01a2740c-fe19-7e02-a58c-4cc70989ed2c"
	got := summarizeFailureDetail(detail)
	wantSub := "no rollout found"
	if len(got) == 0 || !containsSubstr(got, wantSub) {
		t.Fatalf("expected failure summary to preserve %q, got %q", wantSub, got)
	}
	if containsSubstr(got, "codex_skills_extension") {
		t.Fatalf("expected explicit Error: line to take priority over startup skills log, got %q", got)
	}
}

func containsSubstr(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && indexSubstr(s, sub) >= 0)
}

func indexSubstr(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
