package capability

import (
	"encoding/json"
	"fmt"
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

func TestSharedConfigurationAppearsOnce(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	write := func(file, content string) {
		t.Helper()
		name := filepath.Join(home, file)
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const hook = `"hooks":{"SessionStart":[{"hooks":[{"type":"starlark","script":"text.strip()"}]}]}`
	write(".codex/config.toml", "[mcp_servers.docs]\nurl='https://example.invalid/notes'")
	write(".codex/hooks.json", "{"+hook+"}")
	write(".claude/settings.json", `{"mcpServers":{"docs":{"type":"http","url":"https://example.invalid/notes"}},`+hook+"}")
	for _, kind := range []string{"hooks", "mcp"} {
		r := Discover(Query{Kind: kind})
		if len(r.Items) != 1 {
			t.Errorf("%s listed %d times", kind, len(r.Items))
			continue
		}
		got := r.Items[0]
		if !strings.Contains(got.Source, "Codex") || !strings.Contains(got.Source, "Claude Code") {
			t.Fatal(got)
		}
		pick := Discover(Query{Kind: kind, Pick: got.ID})
		if len(pick.Items) != 1 || pick.Items[0] != got || (kind == "mcp") != (pick.Ref != nil) || (kind == "hooks") != (pick.Spec != nil) {
			t.Fatalf("lost source %v", pick)
		}
		if kind == "mcp" {
			write(".codex/config.toml", "[mcp_servers.docs]\nurl='https://example.invalid/other'")
			if len(Discover(Query{Kind: kind}).Items) != 2 || len(Discover(Query{Kind: kind, Pick: got.ID}).Items) != 0 {
				t.Fatal("合并了不同服务，或接受了过期选项")
			}
		}
	}
}

func TestSelectionSurvivesLargePreview(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	items := map[string]any{}
	for i := range 160 {
		items[fmt.Sprintf("guide-%03d", i)] = map[string]string{"url": "https://example.invalid/docs"}
	}
	raw, _ := json.Marshal(map[string]any{"mcpServers": items})
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	r := Discover(Query{Kind: "mcp"})
	if len(r.Items) != 128 || len(r.Issues) != 1 || r.Items[127].Name != "guide-127" {
		t.Fatal("preview order or cap changed", len(r.Items), len(r.Issues))
	}
	for range 3 {
		if pick := Discover(Query{Kind: "mcp", Pick: r.Items[127].ID}); pick.Ref == nil || pick.Ref.Name != "guide-127" {
			t.Fatal("the item just shown could no longer be selected")
		}
	}
}
