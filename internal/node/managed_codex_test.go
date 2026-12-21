package node

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

func TestManagedCodexHome(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	host := filepath.Join(root, "personal")
	cfg := filepath.Join(host, ".codex")
	if err = os.MkdirAll(cfg, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(cfg, "config.toml"), []byte(`model="sample"
model_provider="mock"
[model_providers.mock]
name="loopback"
base_url="http://127.0.0.1:1"
[mcp_servers.canary]
command="do-not-inherit"
[plugins.canary]
enabled=true
`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", host)
	t.Setenv("CODEX_HOME", cfg)
	d := Daemon{cfg: DaemonConfig{NodeDir: t.TempDir()}, grant: &protocol.WorkspaceGrant{Work: t.TempDir(), Scratch: t.TempDir()}}
	p := protocol.DispatchCommandParams{Harness: domain.HarnessCodex, SessionID: "one", CWD: ".", Skills: []protocol.Skill{{Name: "kb-check", Description: "测试", Content: "挂载测试"}}}
	p.SkillDigest = protocol.SkillDigest(p.Skills)
	for range 2 {
		env, g, e := d.managedCodex(p, d.grant.Work, []string{"HOME=" + host, "CODEX_HOME=" + cfg, "XDG_CONFIG_HOME=" + host, "PATH=/bin"})
		if e != nil || strings.Contains(strings.Join(env, " "), host) || len(g.ReadOnly) != 1 || len(d.grant.ReadOnly) != 0 {
			t.Fatal("bad grant", e)
		}
		b, e := os.ReadFile(g.ReadOnly[0])
		if e != nil || string(b) != p.Skills[0].Markdown() {
			t.Fatal("skill not installed")
		}
		data, e := os.ReadFile(filepath.Join(filepath.Dir(g.ReadOnly[0]), "../../config.toml"))
		if e != nil || strings.Contains(string(data), "canary") || !strings.Contains(string(data), "loopback") {
			t.Fatal("wrong connection scope", e)
		}
	}
	p.Skills[0].Content = "altered"
	if _, _, err = d.managedCodex(p, d.grant.Work, nil); err == nil {
		t.Fatal("accepted modified skill")
	}
	p.Skills[0].Name = "../other"
	p.SkillDigest = protocol.SkillDigest(p.Skills)
	if _, _, err = d.managedCodex(p, d.grant.Work, nil); err == nil {
		t.Fatal("invalid folder")
	}
}
