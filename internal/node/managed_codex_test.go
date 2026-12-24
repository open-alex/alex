package node

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"

	"github.com/pelletier/go-toml/v2"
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
		// What Codex would add on its own: tools of the ChatGPT account, among them
		// a scheduler, and a cache that kept the second turn from starting.
		var got struct{ Features map[string]bool }
		if e = toml.Unmarshal(data, &got); e != nil || got.Features["apps"] || got.Features["plugins"] || got.Features["remote_plugin"] || len(got.Features) != 3 {
			t.Fatal("the account's own tools stay on", e, got)
		}
		if e = os.MkdirAll(filepath.Join(filepath.Dir(g.ReadOnly[0]), "../../plugins/cache"), 0700); e != nil {
			t.Fatal(e)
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

// A session that goes on with an earlier one's conversation finds it where that
// one left it. No other session gets there.
func TestManagedHomeStaysWithTheConversation(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	d := Daemon{cfg: DaemonConfig{NodeDir: t.TempDir()}, grant: &protocol.WorkspaceGrant{Work: t.TempDir(), Scratch: t.TempDir()}}
	for _, harness := range []domain.HarnessKind{domain.HarnessCodex, domain.HarnessCC, domain.HarnessPi} {
		home := func(sid, first domain.SessionID) string {
			t.Helper()
			p := protocol.DispatchCommandParams{Harness: harness, SessionID: sid, HomeSession: first, CWD: ".", SkillDigest: protocol.SkillDigest(nil)}
			var env []string
			var err error
			if harness == domain.HarnessCodex {
				env, _, err = d.managedCodex(p, d.grant.Work, nil)
			} else {
				env, err = d.managedText(&p, nil)
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, pair := range env {
				if dir, ok := strings.CutPrefix(pair, "HOME="); ok {
					return dir
				}
			}
			return ""
		}
		first := home("one", "")
		if first == "" || home("two", "one") != first || home("two", "") == first {
			t.Fatalf("%s: wrong home", harness)
		}
	}
}

func TestScopedSkillSourceAndTextHarnesses(t *testing.T) {
	root := t.TempDir()
	grant := t.TempDir()
	folder := filepath.Join(root, "example")
	if err := os.Mkdir(folder, 0700); err != nil {
		t.Fatal(err)
	}
	put := func(file, text string) {
		t.Helper()
		if e := os.WriteFile(file, []byte(text), 0600); e != nil {
			t.Fatal(e)
		}
	}
	put(filepath.Join(folder, "SKILL.md"), "safe example")
	if _, e := scanSkills(grant, protocol.SkillSourceQuery{}); e == nil {
		t.Fatal("unconfigured browse")
	}
	data, _ := json.Marshal(map[string]string{"local": root})
	put(filepath.Join(grant, "skill-sources.json"), string(data))
	list, e := scanSkills(grant, protocol.SkillSourceQuery{})
	if e != nil || len(list) != 1 || list[0].Files != nil {
		t.Fatal(e)
	}
	q := protocol.SkillSourceQuery{Source: "local", Skill: "example", Revision: list[0].Revision}
	if rows, e := scanSkills(grant, q); e != nil || len(rows) != 1 || rows[0].Files["SKILL.md"] != "safe example" {
		t.Fatal(e)
	}
	put(filepath.Join(folder, "SKILL.md"), "changed")
	if _, e = scanSkills(grant, q); e == nil {
		t.Fatal("stale source accepted")
	}
	t.Setenv("HOME", root)
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	d := Daemon{cfg: DaemonConfig{NodeDir: grant}, grant: &protocol.WorkspaceGrant{}}
	for _, h := range []domain.HarnessKind{domain.HarnessCC, domain.HarnessPi} {
		p := protocol.DispatchCommandParams{SessionID: "one", Harness: h, Skills: []protocol.Skill{{Name: "docs", Description: "sample", Content: "evidence"}}}
		p.SkillDigest = protocol.SkillDigest(p.Skills)
		env, e := d.managedText(&p, []string{"HOME=" + root, "XDG_CONFIG_HOME=" + root, "CODEX_HOME=" + root})
		if e != nil || strings.Contains(strings.Join(env, " "), "HOME="+root) || !strings.Contains(p.PrefixBlock, "evidence") {
			t.Fatal("wrong context", e)
		}
	}
}
