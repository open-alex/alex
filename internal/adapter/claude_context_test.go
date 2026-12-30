package adapter

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/testprog"
)

func TestClaudeContextSeparateAndPrivate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "with spaces and ' quote")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", dir)
	const marker = "private-canary ' \n </alex_delta> $HOME"
	settings, clean, err := claudeTurnContext(marker)
	if err != nil {
		t.Fatal(err)
	}
	defer clean()
	if strings.Contains(settings, "private-canary") {
		t.Fatal("data in argv")
	}
	var cfg struct {
		Hooks struct {
			UserPromptSubmit []struct{ Hooks []struct{ Command string } }
		}
	}
	if err := json.Unmarshal([]byte(settings), &cfg); err != nil {
		t.Fatal(err)
	}
	files, _ := os.ReadDir(dir)
	if len(files) != 1 {
		t.Fatal("temporary file not staged")
	}
	f, err := files[0].Info()
	if err != nil || f.Mode().Perm()&0077 != 0 {
		t.Fatal("context file must be private")
	}
	data, err := exec.CommandContext(t.Context(), "/bin/sh", "-c", cfg.Hooks.UserPromptSubmit[0].Hooks[0].Command).Output()
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		HookSpecificOutput struct{ HookEventName, AdditionalContext string }
	}
	if json.Unmarshal(data, &got) != nil || got.HookSpecificOutput.HookEventName != "UserPromptSubmit" || got.HookSpecificOutput.AdditionalContext != marker {
		t.Fatal("wrong hook payload")
	}
	clean()
	if _, err := os.Stat(filepath.Join(dir, f.Name())); !os.IsNotExist(err) {
		t.Fatal("left private context on disk")
	}
}

// Under a grant no hook runs. The context comes after the question then, and other
// users of the device do not see it among the arguments either.
func TestClaudeContextUnderAGrant(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	bin := filepath.Join(dir, "claude")
	if err := testprog.WriteFile(bin, []byte("#!/bin/sh\ncd '"+dir+"'\nprintf '%s\\n' \"$@\" >args\ncat >read\necho '{\"type\":\"result\",\"result\":\"ok\"}'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	a := NewClaudeAdapter(bin, "")
	defer func() { _ = a.Close(t.Context()) }()
	if err := a.StartOrResume(t.Context(), protocol.AdapterStartRequest{SessionID: "test", CWD: dir, Grant: &protocol.WorkspaceGrant{Work: dir}, PrefixBlock: "prefix", UserPrompt: "question", LedgerBlock: "private-canary"}); err != nil {
		t.Fatal(err)
	}
	for ev := range a.Events() {
		if ev.Kind == "completed" || ev.Kind == "error" {
			break
		}
	}
	args, _ := os.ReadFile(filepath.Join(dir, "args"))
	if read, err := os.ReadFile(filepath.Join(dir, "read")); err != nil || string(read) != "\nprivate-canary" || !strings.HasSuffix(string(args), "--\nquestion\n") || strings.Contains(string(args), "canary") {
		t.Fatalf("%q %q %v", args, read, err)
	}
}

func TestClaudeExternalToolsRespectSearchSetting(t *testing.T) {
	for _, setting := range []string{"", "false"} {
		dir := t.TempDir()
		bin := script(t, `printf '%s' "${ENABLE_TOOL_SEARCH-unset}" >search
echo '{"type":"result","result":"ok"}'`)
		env := []string{"HOME=" + dir}
		want := "unset"
		if setting != "" {
			env = append(env, "ENABLE_TOOL_SEARCH="+setting)
			want = setting
		}
		a := NewClaudeAdapter(bin, "alex")
		if err := a.StartOrResume(t.Context(), protocol.AdapterStartRequest{SessionID: "test", CWD: dir, MCPSocketPath: "mcp.sock", ExtRevision: 1, CleanEnv: env, UserPrompt: "test"}); err != nil {
			t.Fatal(err)
		}
		turnEnd(t, a)
		_ = a.Close(t.Context())
		if got, err := os.ReadFile(filepath.Join(dir, "search")); err != nil || string(got) != want {
			t.Fatalf("ENABLE_TOOL_SEARCH=%q, want %q: %v", got, want, err)
		}
	}
}
