package larkarchive

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestOpenLarkFilePreviewAndIdentityLock(t *testing.T) {
	dir := t.TempDir()
	var account atomic.Value
	account.Store("owner")
	var scope atomic.Value
	scope.Store("messages.read")
	var reads atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer synthetic-reader" {
			t.Error("missing node credential")
			return
		}
		c, e := websocket.Accept(w, r, nil)
		if e != nil {
			t.Error(e)
			return
		}
		defer func() { _ = c.CloseNow() }()
		for {
			var req struct {
				ID     int
				Method string
			}
			if wsjson.Read(r.Context(), c, &req) != nil {
				return
			}
			var result any
			switch req.Method {
			case "hello":
				result = map[string]any{"protocol": "openlark/0", "account": map[string]any{"tenant": map[string]string{"id": "tenant"}, "user": map[string]any{"id": account.Load()}, "session": "ok"}, "scopes": []any{"messages.read", scope.Load()}, "features": []string{"changes.v1"}}
			case "changes.subscribe":
				reads.Add(1)
				result = map[string]int{"after": 10, "head": 10}
			default:
				t.Errorf("unexpected method %q", req.Method)
				return
			}
			if wsjson.Write(r.Context(), c, map[string]any{"id": req.ID, "result": result}) != nil {
				return
			}
		}
	}))
	defer srv.Close()
	file := filepath.Join(dir, "reader.token")
	if err := os.WriteFile(file, []byte("synthetic-reader\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := []map[string]string{{"Provider": "openlark", "Name": "work", "URL": "ws" + strings.TrimPrefix(srv.URL, "http") + "/v0/agent", "TokenFile": "reader.token"}}
	b, _ := json.Marshal(cfg)
	if err := os.WriteFile(filepath.Join(dir, "feishu-sources.json"), b, 0600); err != nil {
		t.Fatal(err)
	}
	read := func(pin string) (Page, error) { return Read(t.Context(), dir, Request{Name: "work", Pin: pin}, nil) }
	p, e := read("")
	if e != nil || p.Binding.Pin == "" || p.Binding.Account != "owner" || p.Binding.Tenant != "tenant" || reads.Load() != 0 {
		t.Fatalf("identity preview %v %v", p, e)
	}
	if out, _ := json.Marshal(p); strings.Contains(string(out), "reader.token") || strings.Contains(string(out), "synthetic-reader") {
		t.Fatal("credential left device")
	}
	pin := p.Binding.Pin
	account.Store("other")
	if _, e = read(pin); e == nil || reads.Load() != 0 {
		t.Fatal("changed identity read messages")
	}
	account.Store("owner")
	for _, bad := range []string{"messages.send", "future.read"} {
		scope.Store(bad)
		if _, e = read(pin); e == nil || reads.Load() != 0 {
			t.Fatal("unreviewed scope", bad)
		}
	}
	scope.Store("messages.read")
	if _, e = read(pin); e != nil || reads.Load() != 1 {
		t.Fatal("approved source", e)
	}
}

func TestArchiveTokenFilePolicy(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LOCAL_OPENLARK", "synthetic")
	for _, c := range []Config{{}, {TokenFile: "../reader.token"}, {TokenFile: "foo/file.token"}, {TokenFile: "config.json"}, {TokenFile: "reader.token", TokenEnv: "LOCAL_OPENLARK"}} {
		if _, e := readerToken(dir, c); e == nil {
			t.Fatal("unexpected credential source", c)
		}
	}
	for _, tc := range []struct {
		file, contents string
		mode           os.FileMode
	}{
		{"public.token", "synthetic", 0644}, {"empty.token", "", 0600}, {"many.token", "a\nb", 0600}, {"long.token", strings.Repeat("a", 4097), 0600},
	} {
		path := filepath.Join(dir, tc.file)
		if e := os.WriteFile(path, []byte(tc.contents), tc.mode); e != nil {
			t.Fatal(e)
		}
		if e := os.Chmod(path, tc.mode); e != nil {
			t.Fatal(e)
		}
		if _, e := readerToken(dir, Config{TokenFile: tc.file}); e == nil {
			t.Fatal(tc.file)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "real.token"), []byte("synthetic"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real.token", filepath.Join(dir, "link.token")); err != nil {
		t.Fatal(err)
	}
	if _, e := readerToken(dir, Config{TokenFile: "link.token"}); e == nil {
		t.Fatal("accepted link")
	}
}

func TestArchiveNamesNoCredentialAccess(t *testing.T) {
	dir := t.TempDir()
	if names, e := SourceNames(dir); e != nil || names == nil || len(names) != 0 {
		t.Fatal(names, e)
	}
	for _, tc := range []struct {
		config string
		valid  bool
	}{
		{`[{"Provider":"openlark","Name":"work","TokenFile":"missing.token"}]`, true},
		{`[{"Provider":"openlark","Name":"work","Excludes":["secret"]}]`, false},
		{`[{"Provider":"openlark","Name":"work"},{"Provider":"larkagentx","Name":"work"}]`, false},
	} {
		if e := os.WriteFile(filepath.Join(dir, "feishu-sources.json"), []byte(tc.config), 0600); e != nil {
			t.Fatal(e)
		}
		names, e := SourceNames(dir)
		if tc.valid && (e != nil || len(names) != 1 || names[0] != "work") || !tc.valid && e == nil {
			t.Fatal(names, e)
		}
	}
}

// Environment-based grants were pinned to the original JSON representation.
// Adding file support must not interrupt those grants or reopen their history.
func TestOpenLarkExistingGrantSurvivesUpgrade(t *testing.T) {
	old := struct {
		Binding
		URL, TokenEnv, Service, Definition, ToolDigest string
	}{Binding: Binding{Name: "work", Provider: "openlark", Account: "owner", Tenant: "tenant", Chats: []string{"one"}, Exclude: []string{"two"}}, URL: "wss://gateway.example.org/v0/agent", TokenEnv: "LOCAL_OPENLARK"}
	raw, e := json.Marshal(old)
	if e != nil {
		t.Fatal(e)
	}
	sum := sha256.Sum256(raw)
	q := Request{Name: "work", Pin: hex.EncodeToString(sum[:])}
	var source Config
	if e = json.Unmarshal(raw, &source); e != nil {
		t.Fatal(e)
	}
	if e = source.verifyPin(q); e != nil {
		t.Fatal("old pin rejected", e)
	}
	source.Exclude = nil
	if source.verifyPin(q) == nil {
		t.Fatal("changed visibility kept old pin")
	}
}
