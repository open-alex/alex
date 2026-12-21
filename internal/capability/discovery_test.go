package capability

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigurationDiscovery(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	for _, name := range []string{".codex", ".claude"} {
		if err = os.Mkdir(filepath.Join(home, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(home, ".codex/config.toml")
	write := func(path, content string) {
		if e := os.WriteFile(path, []byte(content), 0600); e != nil {
			t.Fatal(e)
		}
	}
	write(file, "[mcp_servers.demo]\nurl='https://example.invalid/internal'\n[mcp_servers.other]\ncommand='node'\nargs=['private-demo']\nenv={TEST='private-value'}")
	write(filepath.Join(home, ".claude/settings.json"), `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"private-action"},{"type":"starlark","script":"text.strip()"}]}]}}`)
	for _, k := range []string{"mcp", "hooks"} {
		r := Discover(Query{Kind: k})
		b, _ := json.Marshal(r)
		if len(r.Items) != 2 || r.Ref != nil || r.Spec != nil || strings.Contains(string(b), "private-") || strings.Contains(string(b), "example.invalid") || strings.Contains(string(b), "text.strip") {
			t.Fatal("invalid preview", k)
		}
		valid := 0
		for _, x := range r.Items {
			pick := Discover(Query{Kind: k, Pick: x.ID})
			if x.Reason != "" {
				if pick.Spec != nil || pick.Ref != nil {
					t.Fatal("unsupported config accepted")
				}
				continue
			}
			valid++
			if k == "mcp" {
				if pick.Ref == nil || pick.Ref.Name != "demo" {
					t.Fatal("no pinned source")
				}
				write(file, "[mcp_servers.demo]\nurl='https://example.invalid/changed'")
				if len(Discover(Query{Kind: k, Pick: x.ID}).Items) != 0 {
					t.Fatal("stale selection")
				}
			} else if pick.Spec == nil || pick.Spec.Event != "Stop" {
				t.Fatal("missing hook")
			}
		}
		if valid != 1 {
			t.Fatal("unexpected eligibility")
		}
	}
	if e := os.Symlink(file, filepath.Join(home, ".claude.json")); e != nil {
		t.Fatal(e)
	}
	if len(Discover(Query{Kind: "mcp"}).Issues) == 0 {
		t.Fatal("symlink")
	}
}
