package market

import (
	"encoding/json"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/connector"
)

func TestDeviceMarket(t *testing.T) {
	home, repo := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		b, e := cmd.CombinedOutput()
		if e != nil {
			t.Fatalf("fixture: %v %s", e, b)
		}
		return strings.TrimSpace(string(b))
	}
	write := func(path, body string) {
		t.Helper()
		name := filepath.Join(repo, path)
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	commit := func() string {
		git("add", ".")
		git("-c", "user.name=fixture", "-c", "user.email=test@example.invalid", "commit", "-qm", "test")
		return git("rev-parse", "HEAD")
	}
	git("init", "--template=", "-q")
	write("README", "empty")
	commit()
	q := Query{Action: "browse", URL: (&url.URL{Scheme: "file", Path: repo}).String(), Key: "fixture"}
	run := func() Result { return Device(t.Context(), home, q) }
	if r := run(); r.Error != "missing" {
		t.Fatal(r)
	}
	write(".agents/plugins/marketplace.json", `{"plugins":[{"name":"demo","source":{"source":"local","path":"demo"}},{"name":"filtered","source":{"source":"url","url":"https://token:do-not-print@example.invalid/a"}},{"name":"other","source":{"source":"npm"}}]}`)
	write("demo/plugin.json", `{"name":"demo","userConfig":{"key":{"sensitive":true}},"mcpServers":{
 "probe":{"command":"/bin/echo","args":["${CLAUDE_PLUGIN_ROOT}/main"],"env":{"API_KEY":"${user_config.key}"}},
 "remote":{"url":"https://service.invalid/mcp"},
 "invalid":{"command":"npx","args":["library"],"env":{"TOKEN":"do-not-print"}},
 "args":{"command":"/bin/echo","args":["${user_config.key}"]}}}`)
	write("demo/main", "safe")
	write("demo/skills/demo/SKILL.md", "instructions")
	sha := commit()
	r := run()
	b, _ := json.Marshal(r)
	if r.Error != "" || len(r.Entries) != 3 || r.Entries[1].Reason == "" || r.Entries[2].Reason != "kind" || strings.Contains(string(b), "do-not-print") {
		t.Fatal("unsafe or missing entries")
	}
	q.Action, q.Entry, q.MarketSHA = "preview", r.Entries[0].ID, sha
	r = run()
	p := r.Package
	b, _ = json.Marshal(r)
	if r.Error != "" || len(p.Services) != 4 || strings.Contains(string(b), "do-not-print") || len(r.Skills) != 1 {
		t.Fatalf("bad preview %q", r.Error)
	}
	if !p.Services[0].Unsupported || !p.Services[1].Unsupported || !p.Services[1].Unpinned || !p.Services[3].Remote {
		t.Fatal("service flags")
	}
	s := p.Services[2]
	path := filepath.Join(folder(home), p.Key, "main")
	if s.Unsupported || s.Endpoint.Args[0] != path || s.Variables["API_KEY"] != "key" {
		t.Fatal("launch preview")
	}
	if files, err := os.ReadDir(folder(home)); err != nil || len(files) != 0 {
		t.Fatal("preview left files")
	}
	write("demo/main", "later")
	commit()
	q.Action, q.SHA = "install", sha
	if r := run(); r.Error != "changed" {
		t.Fatal("accepted missing review")
	}
	q.Review = p.Review
	for range 2 {
		if r := run(); r.Error != "" || r.Package.SHA != sha {
			t.Fatal("failed pinned retry", r.Error)
		}
	}
	if b, e := os.ReadFile(path); e != nil || string(b) != "safe" {
		t.Fatal("installed another revision")
	}
	if err := os.WriteFile(path, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	launch := Launch{Key: p.Key, Digest: p.Digest, Endpoint: s.Endpoint, Request: connector.Request{Ref: s.Ref}}
	if r := Run(t.Context(), home, launch); !strings.Contains(r.Error, "插件文件已变化") {
		t.Fatal("tampered tree accepted")
	}
	q = Query{Action: "remove", Key: ".."}
	if r := run(); r.Error == "" {
		t.Fatal("invalid deletion key accepted")
	}
	q.Key = p.Key
	for range 2 {
		if r := run(); r.Error != "" {
			t.Fatal(r.Error)
		}
	}
	if files, e := os.ReadDir(folder(home)); e != nil || len(files) > 0 {
		t.Fatal("files left behind")
	}
}
