package driver

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestParseCodexStreamToolNamesAndNoDoubleCount(t *testing.T) {
	t.Parallel()
	stream := strings.Join([]string{
		`{"type":"thread.started","thread_id":"th-1"}`,
		`{"type":"item.started","item":{"id":"it-1","type":"mcp_tool_call","server":"alex_hub","tool":"alex_brain_read","status":"in_progress"}}`,
		`{"type":"item.completed","item":{"id":"it-1","type":"mcp_tool_call","server":"alex_hub","tool":"alex_brain_read","arguments":{"path":"notes.md"},"status":"completed"}}`,
		`{"type":"item.started","item":{"id":"it-2","type":"command_execution","command":"go test ./...","status":"in_progress"}}`,
		`{"type":"item.completed","item":{"id":"it-2","type":"command_execution","command":"go test ./...","exit_code":2,"status":"failed"}}`,
		`{"type":"item.completed","item":{"id":"it-3","type":"file_change","status":"completed","changes":[{"path":"internal/a.go","kind":"update"}]}}`,
		`{"type":"turn.completed","usage":{"input_tokens":100,"cached_input_tokens":50,"output_tokens":20}}`,
	}, "\n")

	var events []Event
	ParseCodexStream(strings.NewReader(stream), func(ev Event) {
		events = append(events, ev)
	})
	var toolCalls []Event
	var progressCount int
	for _, ev := range events {
		switch ev.Kind {
		case "tool_call":
			toolCalls = append(toolCalls, ev)
		case "progress":
			progressCount++
		}
	}
	if len(toolCalls) != 3 {
		t.Fatalf("expected exactly 3 tool_call events (no double-count from item.started), got %d: %+v", len(toolCalls), toolCalls)
	}
	if progressCount < 3 {
		t.Fatalf("expected item.started progress heartbeats, got %d", progressCount)
	}
	if !strings.Contains(toolCalls[0].Summary, "mcp: alex_hub/alex_brain_read") {
		t.Fatalf("expected real server/tool name in mcp_tool_call summary, got %q", toolCalls[0].Summary)
	}
	if !strings.Contains(toolCalls[1].Summary, "failed (exit 2)") || !strings.Contains(toolCalls[1].Summary, "go test ./...") {
		t.Fatalf("expected exit code failure detail in command_execution summary, got %q", toolCalls[1].Summary)
	}
	if !strings.Contains(toolCalls[2].Summary, "internal/a.go") {
		t.Fatalf("expected changed path in file_change summary, got %q", toolCalls[2].Summary)
	}
}

func TestOSExecWrapperRegisteredNonGitDirAndClaudeTmpdir(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("OS sandbox test only runs on darwin/linux")
	}
	base := t.TempDir()
	wsRoot := filepath.Join(base, "workspaces")
	regDir := filepath.Join(base, "registered-notes")
	unregDir := filepath.Join(base, "unregistered")
	runDir := filepath.Join(base, "nodes", "n1", "runtime", "runs", "run-1")
	for _, d := range []string{wsRoot, regDir, unregDir, runDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	wrapDefault := NewOSExecWrapper(SandboxConfig{
		AlexHome:       filepath.Join(base, "alex-home"),
		NodeID:         "n1",
		HubRef:         "default",
		WorkspacesRoot: wsRoot,
	})

	// 1. Unregistered directory outside WorkspacesRoot MUST still be rejected in writable mode.
	cmd := exec.CommandContext(context.Background(), "/bin/sh", "-c", "true")
	if _, err := wrapDefault(context.Background(), cmd, RunSpec{
		RunID:   "run-1",
		Workdir: unregDir,
		RunDir:  runDir,
	}, false); err == nil || !strings.Contains(err.Error(), "outside workspaces root") {
		t.Fatalf("expected unregistered dir outside workspacesRoot to fail, got err=%v", err)
	}

	// 1b. Registered directory outside WorkspacesRoot MUST fail closed when node.toml allowed_write_roots is empty.
	cmdNoAllow := exec.CommandContext(context.Background(), "/bin/sh", "-c", "true")
	if _, err := wrapDefault(context.Background(), cmdNoAllow, RunSpec{
		RunID:                   "run-1",
		Workdir:                 regDir,
		RegisteredDirWritePaths: []string{regDir},
		RunDir:                  runDir,
	}, false); err == nil || !strings.Contains(err.Error(), "allowed_write_roots") {
		t.Fatalf("expected writable registered dir without AllowedWriteRoots to fail closed, got err=%v", err)
	}

	// 1c. Host persistence locations AND their ancestor directories must ALWAYS be blocked as write targets.
	if home, hErr := os.UserHomeDir(); hErr == nil && home != "" {
		for _, persist := range []string{
			filepath.Join(home, "Library"),
			filepath.Join(home, "Library", "LaunchAgents"),
			filepath.Join(home, ".config"),
			filepath.Join(home, ".local"),
			filepath.Join(home, ".local", "bin"),
		} {
			if !IsSensitiveWriteTarget(persist, filepath.Join(base, "alex-home")) {
				t.Fatalf("expected persistence/ancestor path %q to be blocked as write target", persist)
			}
		}
	}

	// 2. Explicitly registered non-Git directory inside operator-configured AllowedWriteRoots succeeds
	// in writable mode AND injects CLAUDE_CODE_TMPDIR=RunTmpDir.
	wrap := NewOSExecWrapper(SandboxConfig{
		AlexHome:          filepath.Join(base, "alex-home"),
		NodeID:            "n1",
		HubRef:            "default",
		WorkspacesRoot:    wsRoot,
		AllowedWriteRoots: []string{regDir},
	})
	cmd2 := exec.CommandContext(context.Background(), "/bin/sh", "-c", "true")
	wrapped, err := wrap(context.Background(), cmd2, RunSpec{
		RunID:                   "run-1",
		Workdir:                 regDir,
		RegisteredDirWritePaths: []string{regDir},
		RunDir:                  runDir,
	}, false)
	if err != nil {
		t.Fatalf("expected explicitly registered non-Git dir inside AllowedWriteRoots to pass sandbox wrap, got: %v", err)
	}
	wantTmp := filepath.Join(runDir, "tmp")
	if !slices.Contains(wrapped.Env, "CLAUDE_CODE_TMPDIR="+wantTmp) {
		t.Fatalf("expected CLAUDE_CODE_TMPDIR=%s in wrapped env, got %v", wantTmp, wrapped.Env)
	}

	// 3. Seatbelt profile with RunTmpDir MUST NOT open /tmp or /private/tmp.
	profile := BuildSeatbeltProfile(SandboxConfig{
		RunDir:            runDir,
		RunTmpDir:         wantTmp,
		AllowedWritePaths: []string{regDir},
	})
	if strings.Contains(profile, `(subpath "/tmp")`) || strings.Contains(profile, `(subpath "/private/tmp")`) {
		t.Fatalf("Seatbelt must NEVER open /tmp when RunTmpDir is set:\n%s", profile)
	}

	// 4. Bwrap args set CLAUDE_CODE_TMPDIR to RunTmpDir AND pin worktree commondir/gitdir/config.worktree
	// read-only AFTER --bind <gitdir> so Linux runs cannot race-swap any control file (P0-3R-L / P0-A).
	fakeGitDir := filepath.Join(base, "mirror.git", "worktrees", "wt1")
	if err := os.MkdirAll(fakeGitDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, ctrl := range []string{"commondir", "gitdir", "config.worktree"} {
		if err := os.WriteFile(filepath.Join(fakeGitDir, ctrl), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	bwrapArgs := BuildBwrapArgs(SandboxConfig{
		RunDir:            runDir,
		RunTmpDir:         wantTmp,
		AllowedWritePaths: []string{fakeGitDir},
	}, "/bin/sh", []string{"-c", "true"})
	foundBwrapClaudeTmp := false
	for i := 0; i+2 < len(bwrapArgs); i++ {
		if bwrapArgs[i] == "--setenv" && bwrapArgs[i+1] == "CLAUDE_CODE_TMPDIR" && bwrapArgs[i+2] == resolveRealPath(wantTmp) {
			foundBwrapClaudeTmp = true
			break
		}
	}
	if !foundBwrapClaudeTmp {
		t.Fatalf("expected --setenv CLAUDE_CODE_TMPDIR %s in bwrap args: %v", wantTmp, bwrapArgs)
	}
	realGitDir := resolveRealPath(fakeGitDir)
	bindIdx := -1
	roCommonIdx := -1
	roGitDirIdx := -1
	roWorktreeCfgIdx := -1
	for i := 0; i+2 < len(bwrapArgs); i++ {
		if bwrapArgs[i] == "--bind" && bwrapArgs[i+1] == realGitDir && bwrapArgs[i+2] == realGitDir {
			bindIdx = i
		}
		if bwrapArgs[i] == "--ro-bind" && bwrapArgs[i+1] == filepath.Join(realGitDir, "commondir") && bwrapArgs[i+2] == filepath.Join(realGitDir, "commondir") {
			roCommonIdx = i
		}
		if bwrapArgs[i] == "--ro-bind" && bwrapArgs[i+1] == filepath.Join(realGitDir, "gitdir") && bwrapArgs[i+2] == filepath.Join(realGitDir, "gitdir") {
			roGitDirIdx = i
		}
		if bwrapArgs[i] == "--ro-bind" && bwrapArgs[i+1] == filepath.Join(realGitDir, "config.worktree") && bwrapArgs[i+2] == filepath.Join(realGitDir, "config.worktree") {
			roWorktreeCfgIdx = i
		}
	}
	if bindIdx < 0 || roCommonIdx <= bindIdx || roGitDirIdx <= bindIdx || roWorktreeCfgIdx <= bindIdx {
		t.Fatalf("expected --ro-bind for commondir/gitdir/config.worktree AFTER --bind %s: bind=%d roCommon=%d roGitDir=%d roCfg=%d args=%v", realGitDir, bindIdx, roCommonIdx, roGitDirIdx, roWorktreeCfgIdx, bwrapArgs)
	}

	// 5. P1-1: worktreeGitWritePaths MUST verify `<gitDir>/gitdir` back-pointer matches `<workdir>/.git`
	// so a prior run cannot forge `.git` to steal write access to another repository or space.
	otherWT := filepath.Join(wsRoot, "other-wt")
	attackerWT := filepath.Join(wsRoot, "attacker-wt")
	victimRepo := filepath.Join(base, "victim-repo")
	victimAdmin := filepath.Join(victimRepo, ".git", "worktrees", "other")
	for _, d := range []string{otherWT, attackerWT, victimAdmin} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(victimAdmin, "gitdir"), []byte(filepath.Join(otherWT, ".git")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(attackerWT, ".git"), []byte("gitdir: "+victimAdmin+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := worktreeGitWritePaths(attackerWT, filepath.Join(base, "alex-home"), ""); len(got) != 0 {
		t.Fatalf("expected forged cross-worktree .git to receive zero write paths, got %v", got)
	}
	if err := os.WriteFile(filepath.Join(otherWT, ".git"), []byte("gitdir: "+victimAdmin+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := worktreeGitWritePaths(otherWT, filepath.Join(base, "alex-home"), ""); len(got) == 0 {
		t.Fatalf("expected authentic worktree with matching back-pointer to receive git write paths")
	}
}

func TestACPAndAGYToolStepsDoNotDoubleCount(t *testing.T) {
	t.Parallel()

	// ACP: tool_call (1) + tool_call_update in_progress (progress) + tool_call_update completed (progress)
	// + tool_call_update failed (tool_error) -> exactly 1 tool_call and 1 tool_error.
	acpFrames := []map[string]any{
		{"sessionId": "s1", "update": map[string]any{"sessionUpdate": "tool_call", "toolCallId": "tc1", "title": "read_file main.go"}},
		{"sessionId": "s1", "update": map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "tc1", "title": "read_file main.go", "status": "in_progress"}},
		{"sessionId": "s1", "update": map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "tc1", "title": "read_file main.go", "status": "completed"}},
		{"sessionId": "s1", "update": map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "tc2", "title": "run_command", "status": "failed"}},
	}
	var acpToolCalls, acpToolErrors, acpProgress int
	for _, params := range acpFrames {
		ev, ok := ParseACPNotification("", params, []byte(`{}`))
		if !ok {
			t.Fatalf("expected ACP event for %+v", params)
		}
		switch ev.Kind {
		case "tool_call":
			acpToolCalls++
		case "tool_error":
			acpToolErrors++
		case "progress":
			acpProgress++
		}
	}
	if acpToolCalls != 1 || acpToolErrors != 1 || acpProgress != 2 {
		t.Fatalf("expected ACP (1 tool_call, 1 tool_error, 2 progress), got (%d, %d, %d)", acpToolCalls, acpToolErrors, acpProgress)
	}

	// AGY: PENDING + DONE for step_index=1 -> exactly 1 tool_call (DONE) and 1 progress (PENDING).
	agyStream := strings.Join([]string{
		`{"event":"step_update","step_update":{"conversation_id":"c1","step_index":1,"state":"PENDING","step_type":"tool","tool_name":"grep_search"}}`,
		`{"event":"step_update","step_update":{"conversation_id":"c1","step_index":1,"state":"DONE","step_type":"tool","tool_name":"grep_search"}}`,
	}, "\n")
	var agyToolCalls, agyProgress int
	ParseAGYStream(strings.NewReader(agyStream), func(ev Event) {
		switch ev.Kind {
		case "tool_call":
			agyToolCalls++
		case "progress":
			agyProgress++
		}
	})
	if agyToolCalls != 1 || agyProgress != 1 {
		t.Fatalf("expected AGY (1 tool_call, 1 progress), got (%d, %d)", agyToolCalls, agyProgress)
	}
}
