package driver

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

func TestValidateModelAndEffort(t *testing.T) {
	t.Parallel()

	modelCases := []struct {
		model string
		ok    bool
	}{
		{"", true},
		{"sonnet", true},
		{"claude-opus-4-6", true},
		{"gpt-5.4", true},
		{"gemini-4-neon-xhigh", true},
		{"openai/gpt-5.4:latest", true},
		{"--dangerously-skip-permissions", false},
		{"-m", false},
		{"foo;rm -rf /", false},
		{"model with spaces", false},
		{strings.Repeat("a", 129), false},
	}
	for _, tc := range modelCases {
		err := domain.ValidateModelName(tc.model)
		if (err == nil) != tc.ok {
			t.Errorf("ValidateModelName(%q) err=%v, want ok=%v", tc.model, err, tc.ok)
		}
	}

	effortCases := []struct {
		effort string
		ok     bool
	}{
		{"", true},
		{"low", true},
		{"medium", true},
		{"high", true},
		{"xhigh", true},
		{"max", true},
		{"ultra", false},
		{"--effort", false},
	}
	for _, tc := range effortCases {
		err := domain.ValidateReasoningEffort(tc.effort)
		if (err == nil) != tc.ok {
			t.Errorf("ValidateReasoningEffort(%q) err=%v, want ok=%v", tc.effort, err, tc.ok)
		}
	}
}

func TestDriversPassModelAndReasoningEffort(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	argsLog := filepath.Join(dir, "args.txt")
	fakeBin := filepath.Join(dir, "fake-cli")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + argsLog + "\n"
	if err := os.WriteFile(fakeBin, []byte(script), 0o700); err != nil {
		t.Fatalf("write fake binary: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. ClaudeDriver passes --model and --effort.
	claude := NewClaudeDriver(InstanceProfile{ID: "claude-code", Kind: "claude-code", Binary: fakeBin}, nil)
	if _, err := claude.Start(ctx, RunSpec{RunID: "bad", Prompt: "hi", Model: "--bad"}); err == nil {
		t.Fatal("expected ClaudeDriver to reject flag-like model name")
	}
	h, err := claude.Start(ctx, RunSpec{
		RunID:           "r-claude",
		Prompt:          "hello",
		Model:           "claude-opus-4-6",
		ReasoningEffort: "max",
	})
	if err != nil {
		t.Fatalf("claude.Start: %v", err)
	}
	for range h.Events() {
	}
	gotClaude, err := os.ReadFile(argsLog)
	if err != nil {
		t.Fatalf("read claude args: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(gotClaude)), "\n")
	if !containsPair(lines, "--model", "claude-opus-4-6") {
		t.Fatalf("claude args missing --model claude-opus-4-6: %v", lines)
	}
	if !containsPair(lines, "--effort", "max") {
		t.Fatalf("claude args missing --effort max: %v", lines)
	}

	// 2. CodexDriver passes -m and -c model_reasoning_effort=xhigh (clamping max -> xhigh).
	codex := NewCodexDriver(InstanceProfile{ID: "codex", Kind: "codex", Binary: fakeBin}, nil)
	h2, err := codex.Start(ctx, RunSpec{
		RunID:           "r-codex",
		Prompt:          "hello",
		Model:           "gpt-5.4",
		ReasoningEffort: "max",
	})
	if err != nil {
		t.Fatalf("codex.Start: %v", err)
	}
	for range h2.Events() {
	}
	gotCodex, err := os.ReadFile(argsLog)
	if err != nil {
		t.Fatalf("read codex args: %v", err)
	}
	codexLines := strings.Split(strings.TrimSpace(string(gotCodex)), "\n")
	if !containsPair(codexLines, "-m", "gpt-5.4") {
		t.Fatalf("codex args missing -m gpt-5.4: %v", codexLines)
	}
	if !containsPair(codexLines, "-c", "model_reasoning_effort=xhigh") {
		t.Fatalf("codex args missing -c model_reasoning_effort=xhigh: %v", codexLines)
	}
}

func containsPair(args []string, flag, val string) bool {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag && args[i+1] == val {
			return true
		}
	}
	return false
}
