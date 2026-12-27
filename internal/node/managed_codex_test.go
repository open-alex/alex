package node

import (
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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
service_tier="fast"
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
		env, g, e := d.managedCodex(t.Context(), p, d.grant.Work, []string{"HOME=" + host, "CODEX_HOME=" + cfg, "XDG_CONFIG_HOME=" + host, "PATH=/bin"})
		if e != nil || strings.Contains(strings.Join(env, " "), host) || len(g.ReadOnly) != 1 || len(d.grant.ReadOnly) != 0 {
			t.Fatal("bad grant", e)
		}
		b, e := os.ReadFile(g.ReadOnly[0])
		if e != nil || string(b) != p.Skills[0].Markdown() {
			t.Fatal("skill not installed")
		}
		data, e := os.ReadFile(filepath.Join(filepath.Dir(g.ReadOnly[0]), "../../config.toml"))
		if e != nil || strings.Contains(string(data), "canary") || !strings.Contains(string(data), "loopback") || !strings.Contains(string(data), "service_tier = 'fast'") {
			t.Fatal("wrong connection scope", e)
		}
		// What Codex would add on its own: tools of the ChatGPT account, among them
		// a scheduler, goals and a sleep that Alex knows nothing of, and a cache that
		// kept the second turn from starting.
		var got struct{ Features map[string]bool }
		if e = toml.Unmarshal(data, &got); e != nil || !maps.Equal(got.Features, map[string]bool{"apps": false, "plugins": false, "remote_plugin": false, "goals": false, "sleep_tool": false}) {
			t.Fatal("Codex keeps tools of its own", e, got)
		}
		if e = os.MkdirAll(filepath.Join(filepath.Dir(g.ReadOnly[0]), "../../plugins/cache"), 0700); e != nil {
			t.Fatal(e)
		}
	}
	p.Skills[0].Content = "altered"
	if _, _, err = d.managedCodex(t.Context(), p, d.grant.Work, nil); err == nil {
		t.Fatal("accepted modified skill")
	}
	p.Skills[0].Name = "../other"
	p.SkillDigest = protocol.SkillDigest(p.Skills)
	if _, _, err = d.managedCodex(t.Context(), p, d.grant.Work, nil); err == nil {
		t.Fatal("invalid folder")
	}
}

// What a managed Codex commits is the owner's commit, or whoever's the repository says.
func TestManagedCommitsAreTheOwners(t *testing.T) {
	host := t.TempDir()
	t.Setenv("HOME", host)
	t.Setenv("CODEX_HOME", filepath.Join(host, ".codex"))
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(host, ".gitconfig"))
	d := Daemon{cfg: DaemonConfig{NodeDir: t.TempDir()}, grant: &protocol.WorkspaceGrant{Work: t.TempDir(), Scratch: t.TempDir()}}
	p := protocol.DispatchCommandParams{Harness: domain.HarnessCodex, SessionID: "one", SkillDigest: protocol.SkillDigest(nil)}
	git := func(home, config string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", d.grant.Work}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "GIT_CONFIG_GLOBAL=" + config}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v %s", err, out)
		}
		return string(out)
	}
	git(host, os.DevNull, "init", "-q")
	if _, g, err := d.managedCodex(t.Context(), p, d.grant.Work, nil); err != nil || g.GitConfig != "" {
		t.Fatal("made up who he is", g, err)
	}
	if err := os.WriteFile(filepath.Join(host, ".gitconfig"), []byte("[user]\n\tname = \"林 \\\"小\\\" 满\"\n\temail = lin@example.com\n[alias]\n\tx = !false\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`林 "小" 满 <lin@example.com> `, `林 "小" 满 <work@example.com> `} {
		_, g, err := d.managedCodex(t.Context(), p, d.grant.Work, nil)
		if err != nil {
			t.Fatal(err)
		}
		if raw, _ := os.ReadFile(g.GitConfig); !slices.Contains(g.ReadOnly, g.GitConfig) || strings.Contains(string(raw), "alias") {
			t.Fatalf("he may read %v, and it says %s", g.ReadOnly, raw)
		}
		if got := git(d.grant.Scratch, g.GitConfig, "var", "GIT_AUTHOR_IDENT"); !strings.HasPrefix(got, want) {
			t.Errorf("commits as %s, want %s", got, want)
		}
		git(host, os.DevNull, "config", "user.email", "work@example.com")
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

func TestManagedTextReceivesDataWithoutFiles(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("PI_CODING_AGENT_DIR", "")
	d := Daemon{cfg: DaemonConfig{NodeDir: t.TempDir()}, grant: &protocol.WorkspaceGrant{}}
	for _, harness := range []domain.HarnessKind{domain.HarnessCC, domain.HarnessPi} {
		t.Run(string(harness), func(t *testing.T) {
			p := protocol.DispatchCommandParams{SessionID: "one", Harness: harness, Skills: []protocol.Skill{{Name: "manual", Description: "说明", Content: "按模板写", Files: map[string]string{"templates/page.md": "页眉示例", "references/check.txt": "核对修订时间"}}}}
			p.SkillDigest = protocol.SkillDigest(p.Skills)
			env, err := d.managedText(&p, []string{"HOME=" + home})
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{"按模板写", "页眉示例", "核对修订时间", "templates/page.md"} {
				if !strings.Contains(p.PrefixBlock, want) || strings.Contains(strings.Join(env, " "), want) {
					t.Fatal("missing private context or exposed in environment", want)
				}
			}
			if len(d.grant.ReadOnly) != 0 {
				t.Fatal("changed grant")
			}
			if err := filepath.Walk(d.cfg.NodeDir, func(path string, st os.FileInfo, err error) error {
				if filepath.Base(path) == "page.md" || filepath.Base(path) == "check.txt" {
					t.Fatal("resource written to disk")
				}
				return err
			}); err != nil {
				t.Fatal(err)
			}
			for _, bad := range []map[string]string{{"templates/../a.txt": "data"}, {"scripts/hello.sh": "script"}, {"assets/huge": strings.Repeat("x", 128<<10)}} {
				p.Skills[0].Files = bad
				p.SkillDigest = protocol.SkillDigest(p.Skills)
				if _, err = d.managedText(&p, nil); err == nil {
					t.Fatal("accepted unsupported resource")
				}
			}
		})
	}
}
