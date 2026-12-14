package driver_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/driver"
)

func TestA11ExternalAssistantPersonalDirDeniesInSeatbeltAndBwrap(t *testing.T) {
	t.Parallel()
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		t.Skip("no user home directory")
	}
	root := t.TempDir()
	if realRoot, err := filepath.EvalSymlinks(root); err == nil {
		root = realRoot
	}
	workDir := filepath.Join(root, "work")
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		t.Fatalf("mkdir work: %v", err)
	}

	cfg := driver.SandboxConfig{
		AlexHome:          root,
		ReadOnly:          true,
		ExternalAssistant: true,
		AllowedWritePaths: []string{workDir},
	}

	// 1. macOS Seatbelt profile must explicitly deny reading sensitive personal directories.
	profile := driver.BuildSeatbeltProfile(cfg)
	for _, rel := range []string{"Documents", "Desktop", "Downloads", ".config", ".kube", ".docker", ".gnupg", ".netrc", ".lark-cli"} {
		want := filepath.Join(home, rel)
		if !strings.Contains(profile, want) {
			t.Fatalf("expected Seatbelt profile to deny %q for ExternalAssistant:\n%s", want, profile)
		}
	}

	// 2. Linux bwrap args must mask any existing sensitive personal dirs with --tmpfs or --ro-bind /dev/null.
	bwrapArgs := driver.BuildBwrapArgs(cfg, "/bin/true", nil)
	joined := strings.Join(bwrapArgs, " ")
	for _, rel := range []string{"Documents", "Desktop", "Downloads", ".config", ".kube", ".docker", ".gnupg", ".netrc", ".lark-cli"} {
		target := filepath.Join(home, rel)
		if info, statErr := os.Stat(target); statErr == nil {
			if info.IsDir() {
				if !strings.Contains(joined, "--tmpfs "+target) {
					t.Fatalf("expected bwrap args to mask existing dir %q with --tmpfs, got: %s", target, joined)
				}
			} else if !strings.Contains(joined, "--ro-bind /dev/null "+target) {
				t.Fatalf("expected bwrap args to mask existing file %q with /dev/null, got: %s", target, joined)
			}
		}
	}
}

func TestA11ClaudeMCPOnlyDisablesBuiltInLocalTools(t *testing.T) {
	t.Parallel()
	// Capture the exact CLI argv passed by ClaudeDriver when ExternalAssistant + mcp_only is active.
	var capturedArgs []string
	fakeScript := filepath.Join(t.TempDir(), "fake-claude.sh")
	argsDump := filepath.Join(t.TempDir(), "args.txt")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > '" + argsDump + "'\n" +
		`printf '{"type":"result","subtype":"success","is_error":false,"result":"ok","session_id":"s1","usage":{"input_tokens":10,"output_tokens":5}}'` + "\n"
	if err := os.WriteFile(fakeScript, []byte(script), 0o700); err != nil {
		t.Fatalf("write fake claude: %v", err)
	}

	drv := driver.NewClaudeDriver(driver.InstanceProfile{ID: "claude-code", Kind: "claude-code", Binary: fakeScript}, nil)
	runDir := t.TempDir()
	h, err := drv.Start(context.Background(), driver.RunSpec{
		RunID:             "run-mcp-only",
		RunDir:            runDir,
		Workdir:           runDir,
		Prompt:            "Explain public API",
		MCPURL:            "http://127.0.0.1:9740/mcp",
		MCPToken:          "tok",
		ReadOnly:          true,
		ExternalAssistant: true,
		AssistantExecMode: "mcp_only",
	})
	if err != nil {
		t.Fatalf("ClaudeDriver.Start: %v", err)
	}
	for range h.Events() {
	}
	raw, err := os.ReadFile(argsDump)
	if err != nil {
		t.Fatalf("read captured args: %v", err)
	}
	capturedArgs = strings.Split(strings.TrimSpace(string(raw)), "\n")

	// Verify --tools "" and --permission-mode dontAsk and NO local Bash/Read/Grep/Glob allowed.
	idxTools := slices.Index(capturedArgs, "--tools")
	if idxTools < 0 || idxTools+1 >= len(capturedArgs) || capturedArgs[idxTools+1] != "" {
		t.Fatalf("expected --tools \"\" in mcp_only mode, got args=%q", capturedArgs)
	}
	idxPerm := slices.Index(capturedArgs, "--permission-mode")
	if idxPerm < 0 || idxPerm+1 >= len(capturedArgs) || capturedArgs[idxPerm+1] != "dontAsk" {
		t.Fatalf("expected --permission-mode dontAsk in mcp_only mode, got args=%q", capturedArgs)
	}
	for _, forbidden := range []string{"Bash", "Read", "Grep", "Glob", "Write", "Edit"} {
		if slices.Contains(capturedArgs, forbidden) {
			t.Fatalf("mcp_only args must NOT include built-in local tool %q: %q", forbidden, capturedArgs)
		}
	}
	if !slices.Contains(capturedArgs, "mcp__alex__*") {
		t.Fatalf("expected mcp__alex__* in allowedTools, got args=%q", capturedArgs)
	}
}
