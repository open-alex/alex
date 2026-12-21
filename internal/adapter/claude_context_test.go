package adapter

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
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
