package plugin

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestMarketplaces(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, ".claude-plugin/marketplace.json", `{
		"name":"catalog","metadata":{"pluginRoot":"./plugins"},"plugins":[
			{"name":"root","source":"."},
			{"name":"rel","source":"./custom/demo"},
			{"name":"bare","source":"demo"},
			{"name":"gh","source":{"source":"github","repo":"org/demo","ref":"release/v1","sha":"0123456789012345678901234567890123456789"}},
			{"name":"ssh","source":{"source":"url","url":"git@example.invalid:org/demo.git"}},
			{"name":"tree","source":{"source":"git-subdir","url":"org/repo","path":"tools/demo"}},
			{"name":"npm","source":{"source":"npm","package":"demo"}},
			{"name":"archive","source":{"source":"archive","url":"https://example.invalid/archive"}},
			{"name":"command","source":{"source":"command","command":["no-such-command"]}},
			{"name":"unknown","source":{"source":"future"}},
			{"name":"escape","source":"./a/../../escape"},
			{"name":"badURL","source":{"source":"url","url":"ext::helper"}},
			{"name":"badRef","source":{"source":"github","repo":"org/demo","ref":"--upload-pack=helper"}},
			{"name":"badTree","source":{"source":"git-subdir","url":"org/demo","path":"../bad"}},
			{"name":"badLink","source":"./outside"}
		]}`)
	link(t, dir, "outside", t.TempDir())
	write(t, dir, ".agents/plugins/marketplace.json", `{
		"name":"curated","plugins":[
			{"name":"local","source":{"source":"local","path":"./plugins/local"}},
			{"name":"other","source":{"source":"git-subdir","url":"https://example.invalid/repo.git","path":"tools/other"}},
			{"name":"bad","source":{"source":"local","path":"/abs"}}
		]}`)
	all, err := ReadMarketplaces(dir)
	if err != nil || len(all) != 2 {
		t.Fatalf("markets %+v %v", all, err)
	}
	p := all[0].Plugins
	if len(p) != 15 || all[0].Name != "catalog" {
		t.Fatalf("lost entries: %+v", p)
	}
	for i, e := range p {
		if (i < 6) != (e.UnsupportedReason == "") || len(e.RawSource) == 0 {
			t.Errorf("%d %+v", i, e)
		}
	}
	if p[0].Source.Subdir != "." || p[1].Source.Subdir != "custom/demo" || p[2].Source.Subdir != "plugins/demo" ||
		p[3].Source != (GitSource{URL: "https://github.com/org/demo", Ref: "release/v1", SHA: "0123456789012345678901234567890123456789"}) ||
		p[4].Source.URL != "git@example.invalid:org/demo.git" || p[5].Source != (GitSource{URL: "https://github.com/org/repo", Subdir: "tools/demo"}) {
		t.Fatalf("wrong resolution: %+v", p[:6])
	}
	for i, kind := range []string{"npm", "archive", "command", "future"} {
		if !strings.Contains(p[i+6].UnsupportedReason, kind) {
			t.Errorf("missing reason %+v", p[i+6])
		}
	}
	c := all[1].Plugins
	if len(c) != 3 || c[0].Source.Subdir != "plugins/local" || c[0].UnsupportedReason != "" || c[1].Source.Subdir != "tools/other" || c[2].UnsupportedReason == "" {
		t.Fatalf("Codex: %+v", c)
	}
}

func TestManifestFormats(t *testing.T) {
	for _, file := range []string{"plugin.json", ".claude-plugin/plugin.json", ".codex-plugin/plugin.json"} {
		t.Run(file, func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, file, `{"name":"demo","version":"1","skills":"./skills/","mcpServers":"./.mcp.json","hooks":{"command":"ignored"},"apps":"./missing.json"}`)
			write(t, dir, "skills/foo/SKILL.md", "skill")
			write(t, dir, "skills/foo/data.txt", "asset")
			write(t, dir, "dev.alex/config.json", "opaque")
			write(t, dir, "agents/foo.md", "ignored")
			write(t, dir, "commands/c.md", "ignored")
			write(t, dir, "hooks/hooks.json", "invalid JSON")
			write(t, dir, ".mcp.json", `{"mcpServers":{"remote":{"type":"http","url":"https://example.invalid/mcp"}}}`)
			m, err := ReadPlugin(dir)
			if err != nil {
				t.Fatal(err)
			}
			if m.File != file || m.Name != "demo" || m.Version != "1" || !slices.Equal(m.Skills, []string{"skills/foo/SKILL.md", "skills/foo/data.txt"}) ||
				!slices.Equal(m.DevAlex, []string{"dev.alex/config.json"}) || !slices.Equal(m.Skipped, []string{"agents", "apps", "commands", "hooks"}) ||
				!m.MCPServers["remote"].RemoteHTTP {
				t.Fatalf("%+v", m)
			}
		})
	}
}

func TestMergeMCP(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "mcp.json", `{"a":{"command":"default"},"b":{"command":"keep"}}`)
	write(t, dir, ".mcp.json", `{"mcpServers":{"a":{"command":"second"},"c":{"command":"old"}}}`)
	write(t, dir, "extra/more.json", `{"a":{"command":"npx","args":["-y","@scope/test@latest"]}}`)
	const original = `{"command":"uvx","args":["--from","foo==1.2.3","foo","a b","$HOME"],"env":{"VAR":"$PLUGIN_ROOT"}}`
	write(t, dir, "plugin.json", fmt.Sprintf(`{"name":"demo","mcpServers":["./extra/more.json",{"c":%s,"d":{"url":"http://example.invalid"}},"./skipped.mcpb"]}`, original))
	m, err := ReadPlugin(dir)
	if err != nil {
		t.Fatal(err)
	}
	a, b, c, d := m.MCPServers["a"], m.MCPServers["b"], m.MCPServers["c"], m.MCPServers["d"]
	if len(m.MCPServers) != 4 || !a.UnpinnedDownload || a.RemoteHTTP || b.Command != "keep" || c.Command != "uvx" || c.UnpinnedDownload ||
		string(c.Raw) != original || !slices.Equal(c.Args, []string{"--from", "foo==1.2.3", "foo", "a b", "$HOME"}) || !d.RemoteHTTP || len(m.Skipped) != 1 {
		t.Fatalf("%+v", m)
	}
}

func TestDownloadFlag(t *testing.T) {
	for _, tt := range []struct {
		cmd  string
		want bool
	}{
		{"npx -y foo", true}, {"npx @scope/foo", true}, {"npx foo@latest", true}, {"npx foo@^1.2.3", true},
		{"npx --yes @scope/foo@1.2.3", false}, {"npx --package=foo@1.0.0 bin", false}, {"npx foo --version 1.2.3", true},
		{"uvx --from foo==1.2.3 foo", false}, {"uvx foo@latest", true}, {"uvx foo@1.0.1", false}, {"uvx foo", true},
		{"uvx --from=foo>=1.2.3 foo", true}, {"node server.js", false},
	} {
		parts := strings.Fields(tt.cmd)
		if got := unpinned(parts[0], parts[1:]); got != tt.want {
			t.Errorf("%s: %t", tt.cmd, got)
		}
	}
}

func TestManifestContainment(t *testing.T) {
	for _, path := range []string{"../other.json", "./a/../other.json", "/abs.json", "C:\\other.json", "./missing.json", "./outside.json", "./dir/file.json"} {
		dir := t.TempDir()
		other := t.TempDir()
		write(t, other, "file.json", "{}")
		link(t, dir, "outside.json", filepath.Join(other, "file.json"))
		link(t, dir, "dir", other)
		write(t, dir, "plugin.json", fmt.Sprintf(`{"name":"demo","mcpServers":%q}`, path))
		if _, err := ReadPlugin(dir); err == nil {
			t.Errorf("read %q", path)
		}
	}
	for _, name := range []string{"plugin.json", "skills/file", "dev.alex/data", ".mcp.json"} {
		dir := t.TempDir()
		if name != "plugin.json" {
			write(t, dir, "plugin.json", `{"name":"demo"}`)
		}
		other := t.TempDir()
		write(t, other, "file", `{"name":"external"}`)
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0700); err != nil {
			t.Fatal(err)
		}
		link(t, dir, name, filepath.Join(other, "file"))
		if _, err := ReadPlugin(dir); err == nil {
			t.Errorf("followed %q", name)
		}
	}
}

func marketEntry(t *testing.T, dir, item string) Entry {
	t.Helper()
	write(t, dir, ".claude-plugin/marketplace.json", `{"name":"market","plugins":[`+item+`]}`)
	ms, err := ReadMarketplaces(dir)
	if err != nil || len(ms) != 1 || len(ms[0].Plugins) != 1 {
		t.Fatalf("read market: %v", err)
	}
	return ms[0].Plugins[0]
}

func TestOptionalManifest(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "pkg")
	write(t, dir, "skills/a/SKILL.md", "default")
	write(t, dir, "extra/SKILL.md", "extra")
	write(t, dir, "dev.alex/config", "config")
	write(t, dir, ".mcp.json", `{"default":{"command":"node"}}`)
	write(t, dir, "more.json", `{"additional":{"command":"tool"}}`)
	m, err := ReadPlugin(dir)
	if err != nil || m.Name != "pkg" || m.File != "" || !slices.Equal(m.Skills, []string{"skills/a/SKILL.md"}) ||
		m.MCPServers["default"].Command != "node" || !slices.Equal(m.DevAlex, []string{"dev.alex/config"}) {
		t.Fatalf("defaults %+v, %v", m, err)
	}

	e := marketEntry(t, base, `{"name":"listed","version":"1","description":"from entry","source":"./pkg","strict":false,
		"skills":"./extra","mcpServers":["./more.json",{"inline":{"command":"npx","args":["demo"]}}],
		"hooks":{},"commands":"./commands","agents":["./ignored"],"userConfig":{},"lspServers":"./ignored.json"}`)
	m, err = ReadPluginWithEntry(dir, e)
	if err != nil || m.Name != "listed" || m.Version != "1" || m.Description != "from entry" || m.File != "" ||
		!slices.Equal(m.Skills, []string{"skills/a/SKILL.md", "extra/SKILL.md"}) ||
		len(m.MCPServers) != 3 || !m.MCPServers["inline"].UnpinnedDownload || m.MCPServers["additional"].Command != "tool" ||
		!slices.Equal(m.Skipped, []string{"agents", "commands", "hooks", "lspServers", "userConfig"}) {
		t.Fatalf("entry %+v, %v", m, err)
	}
}

func TestStrictMerge(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "pkg")
	write(t, dir, ".claude-plugin/plugin.json", `{"name":"manifest","version":"2","description":"plugin","skills":["./other","./skills/a"],
		"hooks":{},"mcpServers":{"own":{"command":"node"}}}`)
	for _, name := range []string{"skills/a", "other", "more"} {
		write(t, dir, name+"/SKILL.md", "skill")
	}
	for _, strict := range []string{"", `"strict":true,`} {
		e := marketEntry(t, base, `{"name":"listed","source":"./pkg","version":"1","description":"listing",`+strict+`
			"skills":["./more/","./other"],"agents":[],"hooks":{},"mcpServers":"./does-not-exist.json"}`)
		m, err := ReadPluginWithEntry(dir, e)
		if err != nil || m.Name != "manifest" || m.Version != "2" || m.Description != "listing" ||
			!slices.Equal(m.Skills, []string{"skills/a/SKILL.md", "other/SKILL.md", "more/SKILL.md"}) ||
			!slices.Equal(m.Skipped, []string{"agents", "hooks"}) || len(m.MCPServers) != 1 || m.MCPServers["own"].Command != "node" {
			t.Fatalf("strict %s: %+v, %v", strict, m, err)
		}
	}
	for _, key := range []string{"commands", "agents", "skills", "hooks", "outputStyles", "themes"} {
		e := marketEntry(t, base, fmt.Sprintf(`{"name":"listed","source":"./pkg","strict":false,%q:[]}`, key))
		if _, err := ReadPluginWithEntry(dir, e); err == nil || !strings.Contains(err.Error(), "conflicting manifests") || !strings.Contains(err.Error(), key) {
			t.Errorf("%s conflict: %v", key, err)
		}
	}
	e := marketEntry(t, base, `{"name":"listed","source":"./pkg","strict":false,"mcpServers":"./missing.json","channels":[]}`)
	m, err := ReadPluginWithEntry(dir, e)
	if err != nil || len(m.MCPServers) != 1 || m.MCPServers["own"].Command != "node" {
		t.Fatalf("non-conflicting: %+v, %v", m, err)
	}
}

func TestRootSkill(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "SKILL.md", "single")
	write(t, dir, "assets/data", "resource")
	write(t, dir, ".git/config", "not a skill asset")
	write(t, dir, "hooks/hooks.json", "ignored")
	write(t, dir, "dev.alex/metadata", "separate component")
	m, err := ReadPlugin(dir)
	if err != nil || !slices.Equal(m.Skills, []string{"SKILL.md", "assets/data"}) {
		t.Fatalf("root skill %+v, %v", m, err)
	}
	write(t, dir, "skills/a/SKILL.md", "a")
	write(t, dir, "skills/b/SKILL.md", "b")
	m, err = ReadPlugin(dir)
	if err != nil || !slices.Equal(m.Skills, []string{"skills/a/SKILL.md", "skills/b/SKILL.md"}) {
		t.Fatalf("default skills %+v, %v", m, err)
	}
	e := marketEntry(t, dir, `{"name":"only-b","source":".","skills":["./skills/b"]}`)
	m, err = ReadPluginWithEntry(dir, e)
	if err != nil || !slices.Equal(m.Skills, []string{"skills/b/SKILL.md"}) {
		t.Fatalf("market root %+v, %v", m, err)
	}
}

func TestDeclaredSkillContainment(t *testing.T) {
	dir := t.TempDir()
	link(t, dir, "escape", t.TempDir())
	write(t, dir, "file", "not a directory")
	for _, name := range []string{"./a/../escape", "./escape", "/absolute", "./missing", "./file"} {
		write(t, dir, "plugin.json", fmt.Sprintf(`{"name":"p","skills":%q}`, name))
		if _, err := ReadPlugin(dir); err == nil {
			t.Errorf("accepted skill path %q", name)
		}
	}
}

func TestRejectGitCredentials(t *testing.T) {
	dir := t.TempDir()
	for _, user := range []string{"https://hidden@", "https://@", "https://hidden:private@", "https://%68idden@", "ssh://git:private@", "ssh://git:@"} {
		address := user + "example.invalid/repo"
		err := (GitSource{URL: address}).validate()
		if err == nil || strings.Contains(err.Error(), "example.invalid") || strings.Contains(err.Error(), "hidden") || strings.Contains(err.Error(), "private") {
			t.Error("credential-bearing URL accepted or echoed")
		}
		e := marketEntry(t, dir, fmt.Sprintf(`{"name":"demo","source":{"source":"url","url":%q}}`, address))
		if e.UnsupportedReason == "" || strings.Contains(e.UnsupportedReason, "example.invalid") || e.Source.URL != "" || len(e.RawSource) != 0 {
			t.Error("credential-bearing URL accepted or retained in marketplace")
		}
	}
	for _, address := range []string{"https://example.invalid/a", "ssh://git@example.invalid/a", "git@example.invalid:org/a.git"} {
		e := marketEntry(t, dir, fmt.Sprintf(`{"name":"demo","source":{"source":"url","url":%q}}`, address))
		if e.UnsupportedReason != "" || e.Source.URL != address || len(e.RawSource) == 0 {
			t.Errorf("valid source rejected: %s", e.UnsupportedReason)
		}
	}
}
