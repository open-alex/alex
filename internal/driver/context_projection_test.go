package driver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStageArtifactsInsideSingleRootRunDir(t *testing.T) {
	t.Parallel()
	runDir := t.TempDir()

	agyMCP, owned, err := stageAGYMCPPluginDir(runDir, "http://127.0.0.1:9740/mcp", "tok-1")
	if err != nil {
		t.Fatalf("stage agy mcp: %v", err)
	}
	if owned {
		t.Fatalf("expected driver not to own Node-managed RunDir")
	}
	if !strings.HasPrefix(agyMCP, runDir) {
		t.Fatalf("expected agy mcp dir under runDir, got %s", agyMCP)
	}
	if _, err := os.Stat(filepath.Join(agyMCP, ".agents", "plugins", "alex", "mcp_config.json")); err != nil {
		t.Fatalf("missing agy mcp_config.json: %v", err)
	}

	agyRules, owned, err := stageAGYStaticRulesDir(runDir, "# L0 Static\nOwner: Alice")
	if err != nil {
		t.Fatalf("stage agy rules: %v", err)
	}
	if owned || !strings.HasPrefix(agyRules, runDir) {
		t.Fatalf("expected agy rules under runDir, got %s (owned=%v)", agyRules, owned)
	}
	raw, err := os.ReadFile(filepath.Join(agyRules, ".agents", "rules", "alex-context.md"))
	if err != nil || !strings.HasPrefix(string(raw), "---\ntrigger: always_on\n---\n\n") || !strings.Contains(string(raw), "Owner: Alice") {
		t.Fatalf("unexpected rules content (must carry trigger: always_on frontmatter): %q err=%v", string(raw), err)
	}

	claudeMCP, owned, err := stageClaudeMCPConfig(runDir, "http://127.0.0.1:9740/mcp", "tok-2")
	if err != nil || owned || !strings.HasPrefix(claudeMCP, runDir) {
		t.Fatalf("unexpected claude mcp staging: path=%s owned=%v err=%v", claudeMCP, owned, err)
	}
	claudeL0, owned, err := stageStaticContextFile(runDir, "# L0 Static")
	if err != nil || owned || !strings.HasPrefix(claudeL0, runDir) {
		t.Fatalf("unexpected claude l0 staging: path=%s owned=%v err=%v", claudeL0, owned, err)
	}

	quoted := encodeTOMLBasicString("Line 1 \"quoted\"\nLine 2 \\path")
	if quoted != `"Line 1 \"quoted\"\nLine 2 \\path"` {
		t.Fatalf("unexpected TOML encoding: %s", quoted)
	}
}
