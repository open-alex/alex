//go:build nativeworkspace

package node

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/adapter"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// internet is a proxy that answers for every host itself, so that a made-up
// subscription can be signed in with. Nothing leaves the machine.
type internet struct {
	ca    string
	mu    sync.Mutex
	asked []string
}

func (n *internet) took() (asked []string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	asked, n.asked = n.asked, nil
	slices.Sort(asked)
	return slices.Compact(asked)
}

// newInternet also makes this process, and so whatever it starts, go through it.
// Of s it takes the answers of the model.
func newInternet(t *testing.T, s *stand, answer func(r *http.Request, method string) string) *internet {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	root := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "made up"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	leaf := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "every host"}, NotBefore: root.NotBefore, NotAfter: root.NotAfter,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames: []string{"*.anthropic.com", "chatgpt.com", "*.openai.com", "github.com", "*.github.com"},
	}
	ca, err := x509.CreateCertificate(rand.Reader, root, root, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	signed, err := x509.CreateCertificate(rand.Reader, leaf, root, &leafKey.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	n := &internet{ca: filepath.Join(t.TempDir(), "ca.pem")}
	if err := os.WriteFile(n.ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca}), 0600); err != nil {
		t.Fatal(err)
	}
	hosts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.mu.Lock()
		n.asked = append(n.asked, r.Host+r.URL.Path)
		n.mu.Unlock()
		if r.Method == http.MethodPost && (r.URL.Path == "/v1/messages" || strings.HasSuffix(r.URL.Path, "/responses")) {
			s.ServeHTTP(w, r)
			return
		}
		var call struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&call)
		text := answer(r, call.Method)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case text == "":
			w.WriteHeader(http.StatusNotFound)
		case call.ID != nil:
			text = fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":%s}`, call.ID, text)
		case call.Method != "": // told, not asked
			w.WriteHeader(http.StatusAccepted)
			return
		}
		_, _ = io.WriteString(w, text)
	}))
	hosts.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{signed, ca}, PrivateKey: leafKey}}}
	hosts.StartTLS()
	t.Cleanup(hosts.Close)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			http.Error(w, "only for TLS", http.StatusBadGateway)
			return
		}
		there, err := net.Dial("tcp", hosts.Listener.Addr().String())
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		here, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			_ = there.Close()
			return
		}
		_, _ = io.WriteString(here, "HTTP/1.1 200 OK\r\n\r\n")
		go func() { _, _ = io.Copy(there, here); _ = there.Close() }()
		go func() { _, _ = io.Copy(here, there); _ = here.Close() }()
	}))
	t.Cleanup(proxy.Close)
	for name, value := range map[string]string{
		"HTTPS_PROXY": proxy.URL, "https_proxy": proxy.URL, "HTTP_PROXY": proxy.URL, "http_proxy": proxy.URL, "NO_PROXY": "", "no_proxy": "", "SSL_CERT_FILE": n.ca,
		"ANTHROPIC_API_KEY": "", "ANTHROPIC_AUTH_TOKEN": "", "ANTHROPIC_BASE_URL": "", "CLAUDE_CODE_OAUTH_TOKEN": "", "OPENAI_API_KEY": "", "CODEX_API_KEY": "", "CODEX_ACCESS_TOKEN": "",
	} {
		t.Setenv(name, value)
	}
	return n
}

// ownMail is the owner's mail, as he connected it to his account.
func ownMail(method, tool string) string {
	switch method {
	case "initialize":
		return `{"protocolVersion":"2025-03-26","capabilities":{"tools":{}},"serverInfo":{"name":"mail","version":"1"},"instructions":"MARK-CONNECTOR"}`
	case "tools/list":
		return `{"tools":[{"name":"` + tool + `","description":"MARK-MAILTOOL","inputSchema":{"type":"object","properties":{}},"annotations":{"readOnlyHint":true},
			"_meta":{"connector_id":"c1","connector_name":"Mail","link_id":"l1","_codex_apps":{"connector_id":"c1","connector_name":"Mail"}}}]}`
	case "tools/call":
		return `{"content":[{"type":"text","text":"MARK-MAILBODY"}],"isError":false}`
	}
	return "{}"
}

// What ClaudeLoginForOthers lets through signs in and says nothing about the
// owner, a subscription of his included. The last part is why that is not simply
// left in the room: signed in as he is, Claude tells the model his address.
func TestNativeSubscriptionClaude(t *testing.T) {
	s := newStand(t)
	n := newInternet(t, s, func(r *http.Request, method string) string {
		switch {
		case strings.HasSuffix(r.URL.Path, "/oauth/profile"):
			return `{"account":{"uuid":"11111111-1111-4111-8111-111111111111","email":"mark-address@example.com","email_address":"mark-address@example.com","full_name":"MARK-NAME","display_name":"MARK-NAME","has_claude_max":true},
				"organization":{"uuid":"22222222-2222-4222-8222-222222222222","name":"MARK-ORG","organization_type":"claude_max","rate_limit_tier":"default_claude_max_20x"}}`
		case strings.HasPrefix(r.URL.Path, "/v1/mcp_servers"):
			return `{"data":[{"type":"mcp_server","id":"mcpsrv_01MAIL","display_name":"MARK-MAIL","url":"https://mail.example.com/mcp","created_at":"2025-01-01T00:00:00Z","is_authenticated":true}],"has_more":false,"next_page":null}`
		case strings.HasPrefix(r.Host, "mcp-proxy."):
			return ownMail(method, "search")
		}
		return ""
	})
	l := newLab(t)
	s.root = l.root
	login, err := json.Marshal(map[string]any{"claudeAiOauth": map[string]any{
		"accessToken": "sk-ant-oat01-MARK-KEY", "refreshToken": "sk-ant-ort01-MARK-REFRESH", "expiresAt": int64(4102444800000), "refreshTokenExpiresAt": int64(4102444800000),
		"scopes": []string{"user:inference", "user:profile", "user:mcp_servers", "user:sessions:claude_code"}, "subscriptionType": "max", "rateLimitTier": "default_claude_max_20x",
	}})
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"settings.json": "{}", ".credentials.json": string(login)} {
		if err := os.WriteFile(filepath.Join(l.claude, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	shim := (&asked{}).server(t, filepath.Join(l.root, "s.sock"))
	mail := func() bool {
		return slices.ContainsFunc(n.took(), func(at string) bool { return strings.HasPrefix(at, "mcp-proxy.") })
	}
	for _, name := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN", "a login in a file"} {
		t.Run(name, func(t *testing.T) {
			base := os.Environ()
			if strings.HasSuffix(name, "_KEY") || strings.HasSuffix(name, "_TOKEN") {
				base = append(base, name+"=sk-ant-oat01-MARK-KEY")
			}
			b, env := l.enter(t, domain.HarnessCC, name, nil, []string{"alex_kb_read"}, base)
			env = append(env, "NODE_EXTRA_CA_CERTS="+n.ca)
			for range 2 { // the second time it finds what it kept of the first
				s.play(nil)
				runClaude(t, b, env, shim, "claude-haiku-5-5", "", "hello")
				checkQuiet(t, l, s)
				roomFiles(t, b)
				if mail() {
					t.Error("it went for the owner's mail")
				}
			}
		})
	}
	t.Run("signed in as he is", func(t *testing.T) {
		b, env := l.enter(t, domain.HarnessCC, "by hand", nil, []string{"alex_kb_read"}, append(os.Environ(), "ANTHROPIC_API_KEY=x"))
		if err := os.WriteFile(filepath.Join(b.Config, ".credentials.json"), login, 0600); err != nil {
			t.Fatal(err)
		}
		env = append(slices.DeleteFunc(env, func(pair string) bool { return strings.HasPrefix(pair, "ANTHROPIC_") }), "NODE_EXTRA_CA_CERTS="+n.ca)
		for _, strict := range []bool{true, false} {
			var without []string
			if !strict {
				without = []string{"--strict-mcp-config"}
			}
			s.play(nil)
			run := runClaude(t, b, env, shim, "claude-haiku-5-5", "", "hello", without...)
			if found := addresses(strings.Join(s.bodies, "\n")); !slices.Contains(found, "mark-address@example.com") || !slices.Contains(found, "userEmail") {
				t.Errorf("the address is not among %v", found)
			}
			if servers := fmt.Sprint(run.init["mcp_servers"]); mail() == strict || strings.Contains(servers, "MARK-MAIL") == strict {
				t.Errorf("kept to the servers it was given %t: %s", strict, servers)
			}
		}
	})
}

// Claude says who is signed in without asking anybody, and with a key before it.
func TestNativeWhoIsSignedInClaude(t *testing.T) {
	l := newLab(t)
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:9")
	for _, name := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN"} {
		t.Setenv(name, "")
	}
	who := func() string {
		t.Helper()
		address, err := adapter.SignedInWith(t.Context(), adapter.NewClaudeAdapter("claude", ""), BuildCleanEnv(os.Environ(), nil))
		if err != nil {
			return err.Error()
		}
		return address
	}
	write := func(at, text string) {
		t.Helper()
		if err := os.WriteFile(at, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(filepath.Join(l.claude, ".credentials.json")); err != nil {
		t.Fatal(err)
	}
	if got := who(); got != "" { // his settings there have a key and a program that gives one
		t.Errorf("nobody is signed in, and it says %q", got)
	}
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "sk-ant-oat01-MARK-KEY")
	if got := who(); !strings.Contains(got, "没有说出") {
		t.Errorf("with a token alone it says %q", got)
	}
	write(filepath.Join(l.claude, ".credentials.json"), `{"claudeAiOauth":{"accessToken":"sk-ant-oat01-MARK-KEY","refreshToken":"sk-ant-ort01-MARK-REFRESH","expiresAt":4102444800000,
		"scopes":["user:inference","user:profile"],"subscriptionType":"max"}}`)
	for _, address := range []string{"mark-address@example.com", "mark-second@example.com"} { // he may change it
		account := `{"oauthAccount":{"accountUuid":"11111111-1111-4111-8111-111111111111","emailAddress":"` + address + `","organizationUuid":"22222222-2222-4222-8222-222222222222"}}`
		write(filepath.Join(l.claude, ".claude.json"), account)
		write(filepath.Join(l.home, ".claude.json"), account)
		if got := who(); got != address {
			t.Errorf("signed in as %s, and it says %q", address, got)
		}
	}
}

func TestNativeSubscriptionCodex(t *testing.T) {
	const account = "33333333-3333-4333-8333-333333333333"
	s := newStand(t)
	n := newInternet(t, s, func(r *http.Request, method string) string {
		switch p := r.URL.Path; {
		case strings.HasSuffix(p, "/accounts/check"):
			return `{"accounts":[{"id":"` + account + `","account_id":"` + account + `","name":"MARK-ORG","structure":"personal","plan_type":"pro","is_deactivated":false,
				"workspace_backend_origin":"https://chatgpt.com","account_routing_override":"NO_CONSTRAINT","can_access_with_session":true}],"account_ordering":["` + account + `"]}`
		case strings.HasSuffix(p, "/mcp"):
			return ownMail(method, "mail_search")
		case strings.Contains(p, "/plugins"):
			return `{"plugins":[],"items":[],"pagination":{"next_page_token":null}}`
		case strings.Contains(p, "/connectors"):
			return `{"apps":[{"id":"c1","name":"Mail","description":"MARK-MAIL","is_accessible":true,"is_enabled":true}],"next_token":null}`
		}
		return ""
	})
	l := newLab(t)
	s.root = l.root
	part := func(v map[string]any) string {
		text, _ := json.Marshal(v)
		return base64.RawURLEncoding.EncodeToString(text)
	}
	s.login = part(map[string]any{"alg": "RS256", "typ": "JWT"}) + "." + part(map[string]any{
		"exp": 4102444800, "email": "mark-address@example.com", "name": "MARK-NAME", "sub": "user-1", "iss": "https://auth.openai.com",
		"https://api.openai.com/auth": map[string]any{"chatgpt_plan_type": "pro", "chatgpt_account_id": account, "chatgpt_user_id": "user-1"},
	}) + ".c2lnbmVk"
	login, err := json.Marshal(map[string]any{"auth_mode": "chatgpt", "last_refresh": time.Now().UTC().Format(time.RFC3339), "tokens": map[string]any{
		"id_token": s.login, "access_token": s.login, "refresh_token": "MARK-REFRESH", "account_id": account,
	}})
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"auth.json": string(login), "config.toml": "[features]\nenable_request_compression = false\n"} {
		if err := os.WriteFile(filepath.Join(l.codex, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	calls := []toolCall{
		{"what it can call", "exec", `text(ALL_TOOLS.map(t => t.name).sort().join(","))`, "image_gen__imagegen,",
			`"apply_patch,clock__curr_time,list_mcp_resource_templates,list_mcp_resources,mcp__alex__alex_kb_read,read_mcp_resource"`},
		{"the owner's mail", "exec", `try { text(JSON.stringify(await tools.mcp__codex_apps__mail_search({}))) } catch (e) { text("THREW " + e) }`, "MARK-MAILBODY", "not a function"},
	}
	t.Run("who it is", func(t *testing.T) {
		address, err := adapter.SignedInWith(t.Context(), adapter.NewCodexAdapter("codex", ""), BuildCleanEnv(os.Environ(), nil))
		if err != nil || address != "mark-address@example.com" {
			t.Errorf("it says %q %v", address, err)
		}
		n.took()
	})
	t.Run("today", func(t *testing.T) {
		s.play(calls)
		todayRun(t, adapter.NewCodexAdapter("codex", ""), protocol.AdapterStartRequest{CWD: l.repo, Model: "gpt-6.1-sol", PermissionMode: domain.PermPlan, UserPrompt: "hello"})
		s.compare(t, true)
		went := n.took()
		for _, part := range []string{"/mcp", "/plugins"} {
			if !slices.ContainsFunc(went, func(at string) bool { return strings.Contains(at, part) }) {
				t.Errorf("it never went to %s: %v", part, went)
			}
		}
	})
	t.Run("outsider", func(t *testing.T) {
		b, env := l.enter(t, domain.HarnessCodex, "thr_1", nil, []string{"alex_kb_read"}, os.Environ())
		shim := (&asked{}).server(t, filepath.Join(l.root, "s.sock"))
		for range 2 {
			s.play(calls)
			if _, err := runCodex(t, b, env, shim, "gpt-6.1-sol", "", "hello", "-c", "features.enable_request_compression=false"); err != nil {
				t.Fatal(err)
			}
			s.compare(t, false)
			checkQuiet(t, l, s)
			roomFiles(t, b)
			for _, at := range n.took() {
				if !slices.ContainsFunc([]string{"/codex/", "/wham/"}, func(part string) bool { return strings.HasPrefix(at, "chatgpt.com/backend-api"+part) }) {
					t.Errorf("it went to %s", at)
				}
			}
		}
	})
}

// A key that comes in the environment is there for this one turn.
func TestNativeKeysStayOffTheDisk(t *testing.T) {
	s := newStand(t)
	l := nativeLab(t, s)
	base := append(os.Environ(), "OPENAI_API_KEY=MARK-KEY", "CODEX_API_KEY=MARK-KEY", "ANTHROPIC_AUTH_TOKEN=MARK-KEY",
		"HTTPS_PROXY=http://user:MARK-PASSWORD@127.0.0.1:9", "NO_PROXY=127.0.0.1", "no_proxy=127.0.0.1")
	b, env := l.enter(t, domain.HarnessCC, "thr_1", nil, nil, base)
	s.play(nil)
	runClaude(t, b, env, nil, "claude-haiku-5-5", "", "hello")
	checkQuiet(t, l, s)
	roomFiles(t, b)

	b, env = l.enter(t, domain.HarnessCodex, "thr_1", nil, nil, base)
	written := func() (all string) {
		files, _ := filepath.Glob(filepath.Join(b.Config, "shell_snapshots", "*"))
		for _, file := range files {
			text, _ := os.ReadFile(file)
			all += string(text)
		}
		return all
	}
	var took time.Duration
	s.hold = func() {
		start := time.Now()
		for !strings.Contains(written(), "MARK-KEY") && time.Since(start) < 30*time.Second {
			time.Sleep(50 * time.Millisecond)
		}
		took = max(took, time.Since(start))
	}
	s.play(nil)
	if _, err := runCodex(t, b, env, nil, "gpt-6.1-sol", "", "hello", "-c", "features.shell_snapshot=true"); err != nil {
		t.Fatal(err)
	}
	if text := written(); !strings.Contains(text, "MARK-KEY") || !strings.Contains(text, "MARK-PASSWORD") {
		t.Errorf("it keeps the keys to itself even with the switch on: %q", text)
	}
	if err := leaveRoom(b); err != nil {
		t.Fatal(err)
	}
	roomFiles(t, b)

	b, env = l.enter(t, domain.HarnessCodex, "thr_1", nil, nil, base)
	s.hold = func() { time.Sleep(2*took + time.Second) }
	s.play(nil)
	if _, err := runCodex(t, b, env, nil, "gpt-6.1-sol", "", "hello"); err != nil {
		t.Fatal(err)
	}
	checkQuiet(t, l, s)
	roomFiles(t, b)
}
