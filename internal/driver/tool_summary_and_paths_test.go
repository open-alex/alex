package driver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFormatClaudeToolSummary(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		tool  string
		input map[string]any
		want  string
	}{
		{
			name:  "bash command hint",
			tool:  "Bash",
			input: map[string]any{"command": "git  status\n--short"},
			want:  "tool_use: Bash — git status --short",
		},
		{
			name:  "read file path hint",
			tool:  "Read",
			input: map[string]any{"file_path": "/tmp/example.go"},
			want:  "tool_use: Read — /tmp/example.go",
		},
		{
			name:  "empty input falls back to tool name",
			tool:  "Bash",
			input: nil,
			want:  "tool_use: Bash",
		},
		{
			name:  "long command truncated with ellipsis",
			tool:  "Bash",
			input: map[string]any{"command": strings.Repeat("a", 120)},
			want:  "tool_use: Bash — " + strings.Repeat("a", 96) + "…",
		},
		{
			name: "long read path preserves trailing filename and line range",
			tool: "Read",
			input: map[string]any{
				"file_path": "/" + strings.Repeat("workspace/", 12) + "repos/app/internal/server.go",
				"offset":    401,
				"limit":     200,
			},
			want: "tool_use: Read — …" + ("/" + strings.Repeat("workspace/", 12) + "repos/app/internal/server.go:L401+200")[len("/"+strings.Repeat("workspace/", 12)+"repos/app/internal/server.go:L401+200")-96:],
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := formatClaudeToolSummary(tc.tool, tc.input); got != tc.want {
				t.Fatalf("formatClaudeToolSummary() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestFilterExtraStatePaths(t *testing.T) {
	t.Parallel()
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Skip("user home directory unavailable")
	}
	alexHome := filepath.Join(t.TempDir(), "alex-home")
	safeDir := filepath.Join(t.TempDir(), "example-cli")
	if err := os.MkdirAll(safeDir, 0o750); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	got := FilterExtraStatePaths([]string{
		"",
		"/",
		"~",
		home,
		"~/.ssh",
		"~/.ssh/subdir",
		alexHome,
		filepath.Join(alexHome, "hubs"),
		"relative/path",
		safeDir,
		safeDir,
	}, alexHome)
	want := resolveRealPath(safeDir)
	if len(got) != 1 || got[0] != want {
		t.Fatalf("FilterExtraStatePaths() = %v, want [%s]", got, want)
	}
}
