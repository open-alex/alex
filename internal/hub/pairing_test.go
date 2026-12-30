package hub

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
	"github.com/open-alex/alex/internal/testprog"
	"github.com/open-alex/alex/internal/version"
)

func newPairingTestHub(t *testing.T, cfg Config) (*Hub, *httptest.Server, *time.Time) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	h := New(st, nil, cfg)
	h.SetClock(func() time.Time { return now })
	if _, _, err := h.EnsureDefaults(ctx); err != nil {
		t.Fatalf("ensure defaults: %v", err)
	}
	ts := httptest.NewServer(h.Handler())
	t.Cleanup(ts.Close)
	return h, ts, &now
}

func TestPairingTokenLifecycleAndAtomicInvalidation(t *testing.T) {
	relDir := t.TempDir()
	// Use a runnable POSIX script as the mock alex binary so `alex version` passes inside install.sh.
	mockBin := "#!/bin/sh\nif [ \"${1:-}\" = \"version\" ]; then echo \"alex 0.2.0\"; exit 0; fi\n" +
		"if [ \"${1:-}\" = \"node\" ]; then echo \"ran: $* token=${ALEX_BOOTSTRAP_TOKEN:-unset}\"; exit 0; fi\nexit 1\n"
	binName := "alex-" + runtime.GOOS + "-" + runtime.GOARCH
	binPath := filepath.Join(relDir, binName)
	if err := testprog.WriteFile(binPath, []byte(mockBin), 0o755); err != nil {
		t.Fatalf("write mock bin: %v", err)
	}
	sum := sha256.Sum256([]byte(mockBin))
	wantSHA := hex.EncodeToString(sum[:])

	h, ts, now := newPairingTestHub(t, Config{
		ReleasesDir:                relDir,
		DisableSelfBinaryBootstrap: true,
	})

	// 1. Create pairing token returns 201, no-store, bootstrap_token, and NO phantom node row.
	createBody := `{"node_name":"Mac mini","node_id":"mac-mini","ttl_seconds":600}`
	resp, err := postAsOwner(ts.URL+"/api/v1/nodes/pair/tokens", createBody)
	if err != nil {
		t.Fatalf("create pair token: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("want 201, got %d: %s", resp.StatusCode, string(b))
	}
	if !strings.Contains(resp.Header.Get("Cache-Control"), "no-store") {
		t.Fatalf("missing no-store Cache-Control header: %q", resp.Header.Get("Cache-Control"))
	}
	var tokResp struct {
		PairingToken              string                   `json:"pairing_token"`
		BootstrapToken            string                   `json:"bootstrap_token"`
		InstallBootstrapAvailable bool                     `json:"install_bootstrap_available"`
		AvailableTargets          []domain.BootstrapTarget `json:"available_targets"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&tokResp); err != nil {
		t.Fatalf("decode token resp: %v", err)
	}
	if !strings.HasPrefix(tokResp.PairingToken, "alex_pair_") || !strings.HasPrefix(tokResp.BootstrapToken, "alex_boot_") {
		t.Fatalf("unexpected token prefixes: %+v", tokResp)
	}
	if !tokResp.InstallBootstrapAvailable || len(tokResp.AvailableTargets) != 1 || tokResp.AvailableTargets[0].SHA256 != wantSHA {
		t.Fatalf("unexpected targets: %+v", tokResp)
	}
	if nodes, _ := h.Store().ListNodes(context.Background()); len(nodes) != 0 {
		t.Fatalf("expected zero phantom nodes before exchange, got %d", len(nodes))
	}

	// 2. Query-string tokens must be rejected (400 query_token_forbidden).
	for _, path := range []string{
		"/api/v1/nodes/pair/install.sh?token=" + tokResp.BootstrapToken,
		"/api/v1/nodes/pair/install.sh?bootstrap_token=" + tokResp.BootstrapToken,
		"/api/v1/nodes/pair/binary/" + runtime.GOOS + "/" + runtime.GOARCH + "?pairing_token=" + tokResp.PairingToken,
	} {
		qResp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatalf("query token req %s: %v", path, err)
		}
		b, _ := io.ReadAll(qResp.Body)
		_ = qResp.Body.Close()
		if qResp.StatusCode != http.StatusBadRequest || !strings.Contains(string(b), "query_token_forbidden") {
			t.Fatalf("path %s want 400 query_token_forbidden, got %d: %s", path, qResp.StatusCode, string(b))
		}
	}

	// 3. Bootstrap token must NEVER succeed on /exchange (401).
	badExch, _ := http.Post(ts.URL+"/api/v1/nodes/pair/exchange", "application/json",
		strings.NewReader(`{"pairing_token":"`+tokResp.BootstrapToken+`","node_id":"evil"}`))
	_ = badExch.Body.Close()
	if badExch.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bootstrap token on /exchange want 401, got %d", badExch.StatusCode)
	}

	// 4. install.sh contains zero secrets, never leaks untrusted Host header, and runs end-to-end.
	shReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/nodes/pair/install.sh", nil)
	shReq.Header.Set("Authorization", "Bearer "+tokResp.BootstrapToken)
	shResp, err := http.DefaultClient.Do(shReq)
	if err != nil {
		t.Fatalf("GET install.sh: %v", err)
	}
	scriptBytes, _ := io.ReadAll(shResp.Body)
	_ = shResp.Body.Close()
	if shResp.StatusCode != http.StatusOK {
		t.Fatalf("GET install.sh want 200, got %d: %s", shResp.StatusCode, string(scriptBytes))
	}
	script := string(scriptBytes)
	if strings.Contains(script, tokResp.BootstrapToken) || strings.Contains(script, tokResp.PairingToken) {
		t.Fatalf("secret token leaked inside install.sh")
	}
	if !strings.Contains(script, "DEFAULT_HUB_URL=''") {
		t.Fatalf("expected empty DEFAULT_HUB_URL when public_hub_url unset:\n%s", script)
	}
	if strings.Contains(script, "127.0.0.1") {
		t.Fatalf("Host header leaked into install.sh:\n%s", script)
	}

	installDir := t.TempDir()
	cmd := exec.Command("sh", "-c", script)
	cmd.Env = append(os.Environ(),
		"ALEX_BOOTSTRAP_TOKEN="+tokResp.BootstrapToken,
		"ALEX_HUB_URL="+ts.URL,
		"ALEX_INSTALL_DIR="+installDir,
		"ALEX_NODE_ID=mac-mini", "ALEX_NODE_NAME=Lin's $Mac", "ALEX_NODE_ALLOW_UPDATE=1",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("install.sh execution failed: %v\n%s", err, string(out))
	}
	if next := "'" + installDir + `/alex' node install --node-id 'mac-mini' --name 'Lin'\''s $Mac' --hub-url '` + ts.URL + "' --allow-update\n"; !strings.Contains(string(out), next) {
		t.Errorf("it does not give the next command, %s in\n%s", next, out)
	}
	installedPath := filepath.Join(installDir, "alex")
	if got, err := os.ReadFile(installedPath); err != nil || string(got) != mockBin {
		t.Fatalf("installed binary mismatch: err=%v len=%d", err, len(got))
	}

	// A device that is paired already: the same script goes on to install the program as a
	// service, keeps the old one, and does not hand the token on to it.
	cmd = exec.Command("sh", "-c", script)
	cmd.Env = append(os.Environ(), "ALEX_BOOTSTRAP_TOKEN="+tokResp.BootstrapToken, "ALEX_HUB_URL="+ts.URL,
		"ALEX_INSTALL_DIR="+installDir, "ALEX_UPDATE_NODE=nod_office", "ALEX_NODE_ALLOW_UPDATE=1")
	out, err = cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "ran: node install --node-id nod_office --allow-update token=unset\n") {
		t.Fatalf("update of a paired device: %v\n%s", err, out)
	}
	if got, err := os.ReadFile(installedPath + ".previous"); err != nil || string(got) != mockBin {
		t.Errorf("the program from before is not kept: %v", err)
	}

	// 5. Exchange succeeds once and returns alex_node_ token.
	exchBody := `{"pairing_token":"` + tokResp.PairingToken + `","node_id":"mac-mini","node_name":"Mac mini"}`
	exResp, err := http.Post(ts.URL+"/api/v1/nodes/pair/exchange", "application/json", strings.NewReader(exchBody))
	if err != nil {
		t.Fatalf("exchange: %v", err)
	}
	var exch struct {
		NodeID    string `json:"node_id"`
		NodeName  string `json:"node_name"`
		NodeToken string `json:"node_token"`
	}
	if err := json.NewDecoder(exResp.Body).Decode(&exch); err != nil {
		t.Fatalf("decode exchange: %v", err)
	}
	_ = exResp.Body.Close()
	if exResp.StatusCode != http.StatusOK || exch.NodeID != "mac-mini" || !strings.HasPrefix(exch.NodeToken, "alex_node_") {
		t.Fatalf("unexpected exchange result status=%d body=%+v", exResp.StatusCode, exch)
	}

	// 6. Second exchange with same pairing token MUST return 401.
	exResp2, _ := http.Post(ts.URL+"/api/v1/nodes/pair/exchange", "application/json", strings.NewReader(exchBody))
	_ = exResp2.Body.Close()
	if exResp2.StatusCode != http.StatusUnauthorized {
		t.Fatalf("reused pairing token want 401, got %d", exResp2.StatusCode)
	}

	// 7. Atomic invalidation: bootstrap token MUST return 401 immediately after exchange.
	postReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/nodes/pair/install.sh", nil)
	postReq.Header.Set("Authorization", "Bearer "+tokResp.BootstrapToken)
	postResp, _ := http.DefaultClient.Do(postReq)
	_ = postResp.Body.Close()
	if postResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bootstrap token after exchange want 401, got %d", postResp.StatusCode)
	}

	// 8. Re-pairing same node name rotates auth_token_hash cleanly, once the owner chose it.
	oldNode, err := h.Store().GetNodeByName(context.Background(), "Mac mini")
	if err != nil {
		t.Fatalf("get node: %v", err)
	}
	resp2, _ := postAsOwner(ts.URL+"/api/v1/nodes/pair/tokens", `{"node_name":"Mac mini","node_id":"mac-mini","replace":true}`)
	var tokResp2 struct {
		PairingToken string `json:"pairing_token"`
	}
	_ = json.NewDecoder(resp2.Body).Decode(&tokResp2)
	_ = resp2.Body.Close()
	exResp3, _ := http.Post(ts.URL+"/api/v1/nodes/pair/exchange", "application/json",
		strings.NewReader(`{"pairing_token":"`+tokResp2.PairingToken+`","node_id":"mac-mini","node_name":"Mac mini"}`))
	var exch3 struct {
		NodeToken string `json:"node_token"`
	}
	_ = json.NewDecoder(exResp3.Body).Decode(&exch3)
	_ = exResp3.Body.Close()
	if exResp3.StatusCode != http.StatusOK {
		t.Fatalf("re-pair exchange want 200, got %d", exResp3.StatusCode)
	}
	newNode, err := h.Store().GetNodeByName(context.Background(), "Mac mini")
	if err != nil {
		t.Fatalf("get re-paired node: %v", err)
	}
	if newNode.AuthTokenHash == oldNode.AuthTokenHash {
		t.Fatalf("expected auth_token_hash to rotate on re-pair")
	}

	// 9. Expired token rejected on both /exchange and /install.sh.
	respExp, _ := postAsOwner(ts.URL+"/api/v1/nodes/pair/tokens", `{"node_name":"late","ttl_seconds":60}`)
	var tokExp struct {
		PairingToken   string `json:"pairing_token"`
		BootstrapToken string `json:"bootstrap_token"`
	}
	_ = json.NewDecoder(respExp.Body).Decode(&tokExp)
	_ = respExp.Body.Close()
	*now = now.Add(61 * time.Second)
	expExch, _ := http.Post(ts.URL+"/api/v1/nodes/pair/exchange", "application/json",
		strings.NewReader(`{"pairing_token":"`+tokExp.PairingToken+`","node_id":"late"}`))
	_ = expExch.Body.Close()
	if expExch.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expired pairing token want 401, got %d", expExch.StatusCode)
	}
	expBootReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/nodes/pair/install.sh", nil)
	expBootReq.Header.Set("Authorization", "Bearer "+tokExp.BootstrapToken)
	expBootResp, _ := http.DefaultClient.Do(expBootReq)
	_ = expBootResp.Body.Close()
	if expBootResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expired bootstrap token want 401, got %d", expBootResp.StatusCode)
	}
}

func TestPairingDegradedWhenNoReleasesAndTamperCheck(t *testing.T) {
	_, ts, _ := newPairingTestHub(t, Config{
		ReleasesDir:                t.TempDir(),
		DisableSelfBinaryBootstrap: true,
	})
	resp, err := postAsOwner(ts.URL+"/api/v1/nodes/pair/tokens", `{"node_name":"bare"}`)
	if err != nil {
		t.Fatalf("create degraded token: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out struct {
		InstallBootstrapAvailable bool   `json:"install_bootstrap_available"`
		BootstrapToken            string `json:"bootstrap_token"`
		DegradedReason            string `json:"degraded_reason"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if out.InstallBootstrapAvailable || out.BootstrapToken != "" || out.DegradedReason != "no_matching_releases" {
		t.Fatalf("unexpected degraded response: %+v", out)
	}

	// Tamper check on binary download (409 conflict).
	relDir := t.TempDir()
	binPath := filepath.Join(relDir, "alex-"+runtime.GOOS+"-"+runtime.GOARCH)
	_ = testprog.WriteFile(binPath, []byte("original-content-12345"), 0o755)
	h2, ts2, _ := newPairingTestHub(t, Config{ReleasesDir: relDir, DisableSelfBinaryBootstrap: true})
	r2, _ := postAsOwner(ts2.URL+"/api/v1/nodes/pair/tokens", `{"node_name":"tamp"}`)
	var o2 struct {
		BootstrapToken string `json:"bootstrap_token"`
	}
	_ = json.NewDecoder(r2.Body).Decode(&o2)
	_ = r2.Body.Close()

	// Warmed artifact cache now holds original hash; tamper file contents keeping same size & mtime.
	info, _ := os.Stat(binPath)
	_ = testprog.WriteFile(binPath, []byte("tampered-content-12345"), 0o755)
	_ = os.Chtimes(binPath, info.ModTime(), info.ModTime())
	_ = h2
	req, _ := http.NewRequest(http.MethodGet, ts2.URL+"/api/v1/nodes/pair/binary/"+runtime.GOOS+"/"+runtime.GOARCH, nil)
	req.Header.Set("Authorization", "Bearer "+o2.BootstrapToken)
	dlResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("download tampered: %v", err)
	}
	b, _ := io.ReadAll(dlResp.Body)
	_ = dlResp.Body.Close()
	if dlResp.StatusCode != http.StatusConflict || !strings.Contains(string(b), "artifact_integrity_failed") {
		t.Fatalf("want 409 artifact_integrity_failed, got %d: %s", dlResp.StatusCode, string(b))
	}
}

func TestDynamicPublicHubURLHostAndOriginGuard(t *testing.T) {
	h, _, _ := newPairingTestHub(t, Config{})
	if _, err := h.UpdateRuntimeConfig(context.Background(), domain.RuntimeConfig{
		PublicHubURL: "https://hub.tailnet.ts.net:9740",
	}); err != nil {
		t.Fatalf("update config: %v", err)
	}
	handler := h.Handler()

	// Configured public_hub_url Host and Origin are allowed.
	reqOK := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	reqOK.Host = "hub.tailnet.ts.net:9740"
	reqOK.Header.Set("Origin", "https://hub.tailnet.ts.net:9740")
	recOK := httptest.NewRecorder()
	handler.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("want 200 for configured public_hub_url, got %d: %s", recOK.Code, recOK.Body.String())
	}

	// Attacker Host MUST still be rejected (403).
	reqEvilHost := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	reqEvilHost.Host = "evil.example:9740"
	recEvilHost := httptest.NewRecorder()
	handler.ServeHTTP(recEvilHost, reqEvilHost)
	if recEvilHost.Code != http.StatusForbidden {
		t.Fatalf("want 403 for evil Host, got %d", recEvilHost.Code)
	}

	// Attacker Origin MUST still be rejected (403).
	reqEvilOrig := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	reqEvilOrig.Host = "127.0.0.1:9740"
	reqEvilOrig.Header.Set("Origin", "https://evil.example")
	recEvilOrig := httptest.NewRecorder()
	handler.ServeHTTP(recEvilOrig, reqEvilOrig)
	if recEvilOrig.Code != http.StatusForbidden {
		t.Fatalf("want 403 for evil Origin, got %d", recEvilOrig.Code)
	}

	// Invalid public_hub_url rejected.
	if _, err := h.UpdateRuntimeConfig(context.Background(), domain.RuntimeConfig{
		PublicHubURL: "ftp://bad.example",
	}); err == nil {
		t.Fatalf("expected error for invalid scheme")
	}
}

func TestDeleteNodeOnlineRequiresForce(t *testing.T) {
	h, ts, _ := newPairingTestHub(t, Config{DisableSelfBinaryBootstrap: true})

	// Pair a node via /tokens + /exchange.
	r1, err := postAsOwner(ts.URL+"/api/v1/nodes/pair/tokens", `{"node_name":"del-test","node_id":"del-test"}`)
	if err != nil {
		t.Fatalf("create pair token: %v", err)
	}
	var tok struct {
		PairingToken string `json:"pairing_token"`
	}
	_ = json.NewDecoder(r1.Body).Decode(&tok)
	_ = r1.Body.Close()

	r2, err := http.Post(ts.URL+"/api/v1/nodes/pair/exchange", "application/json",
		strings.NewReader(`{"pairing_token":"`+tok.PairingToken+`","node_id":"del-test","node_name":"del-test"}`))
	if err != nil {
		t.Fatalf("exchange: %v", err)
	}
	var exch struct {
		NodeID    string `json:"node_id"`
		NodeToken string `json:"node_token"`
	}
	_ = json.NewDecoder(r2.Body).Decode(&exch)
	_ = r2.Body.Close()

	// Connect over WS so the node is live/online.
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws/node"
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer "+exch.NodeToken)
	hdr.Set("X-Alex-Node-ID", exch.NodeID)
	hdr.Set("X-Alex-Node-Name", "del-test")
	conn, resp, err := websocket.Dial(context.Background(), wsURL, &websocket.DialOptions{HTTPHeader: hdr})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "done") }()
	register(t, conn, `{"protocol_version":1}`)
	conn.CloseRead(t.Context()) // a device keeps reading, and so learns that it was removed

	// Wait briefly until Hub marks it online.
	deadline := time.Now().Add(2 * time.Second)
	for !h.Nodes().IsOnline(domain.NodeID(exch.NodeID)) && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	if !h.Nodes().IsOnline(domain.NodeID(exch.NodeID)) {
		t.Fatalf("expected node online before delete")
	}

	// DELETE without force=true must return 409 Conflict.
	reqNoForce, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/v1/nodes/"+exch.NodeID, nil)
	recNoForce, err := http.DefaultClient.Do(fromHisPage(reqNoForce))
	if err != nil {
		t.Fatalf("delete no force: %v", err)
	}
	_ = recNoForce.Body.Close()
	if recNoForce.StatusCode != http.StatusConflict {
		t.Fatalf("want 409 deleting online node without force, got %d", recNoForce.StatusCode)
	}

	// DELETE with ?force=true disconnects and removes node.
	reqForce, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/v1/nodes/"+exch.NodeID+"?force=true", nil)
	recForce, err := http.DefaultClient.Do(fromHisPage(reqForce))
	if err != nil {
		t.Fatalf("delete force: %v", err)
	}
	_ = recForce.Body.Close()
	if recForce.StatusCode != http.StatusOK {
		t.Fatalf("want 200 force deleting online node, got %d", recForce.StatusCode)
	}
	if h.Nodes().IsOnline(domain.NodeID(exch.NodeID)) {
		t.Fatalf("expected node disconnected after force delete")
	}
	if nodes, _ := h.Store().ListNodes(context.Background()); len(nodes) != 0 {
		t.Fatalf("expected 0 nodes after delete, got %d", len(nodes))
	}
}

func TestInstallPackagesSayWhichBuildTheyAre(t *testing.T) {
	first, home := t.TempDir(), t.TempDir()
	source := filepath.Join(t.TempDir(), "main.go")
	if err := os.WriteFile(source, []byte("package main\n\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pack := func(dir, platform, number, commit string) {
		t.Helper()
		file := filepath.Join(dir, "alex-"+platform)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if commit == "" {
			if err := os.WriteFile(file, []byte("no build information"), 0o600); err != nil {
				t.Fatal(err)
			}
			return
		}
		flags := "-X github.com/open-alex/alex/internal/version.Version=" + number + " -X github.com/open-alex/alex/internal/version.Commit=" + commit
		if out, err := exec.Command("go", "build", "-ldflags", flags, "-o", file, source).CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	old := strings.Repeat("1", 40)
	releases := filepath.Join(home, "releases")
	pack(first, "linux-amd64", "3.0.5", old)
	pack(releases, "linux-amd64", version.Version, version.Commit)
	pack(first, "linux-arm64", "3.0.5", old)
	pack(releases, "linux-arm64", "3.0.6", strings.Repeat("2", 40))
	pack(first, "darwin-amd64", "", "")
	_, ts, _ := newPairingTestHub(t, Config{HomeDir: home, ReleasesDir: first, DisableSelfBinaryBootstrap: true})

	resp, err := postAsOwner(ts.URL+"/api/v1/nodes/pair/tokens", `{"node_name":"Mac mini"}`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var made struct {
		BootstrapToken   string                   `json:"bootstrap_token"`
		AvailableTargets []domain.BootstrapTarget `json:"available_targets"`
	}
	if err = json.NewDecoder(resp.Body).Decode(&made); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, p := range made.AvailableTargets {
		got[p.GOOS+"/"+p.GOARCH] = p.Version + " " + p.Commit
		if p.GOOS+p.GOARCH == "linuxamd64" {
			own, err := os.ReadFile(filepath.Join(releases, "alex-linux-amd64"))
			if sum := sha256.Sum256(own); err != nil || hex.EncodeToString(sum[:]) != p.SHA256 {
				t.Errorf("an older package is offered although the Hub's own build is there: %v", err)
			}
		}
	}
	want := map[string]string{
		"linux/amd64":  version.Version + " " + version.Commit,
		"linux/arm64":  "3.0.5 " + old,
		"darwin/amd64": " ",
	}
	if !maps.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}

	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/nodes/pair/install.sh", nil)
	req.Header.Set("Authorization", "Bearer "+made.BootstrapToken)
	script, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = script.Body.Close() }()
	body, _ := io.ReadAll(script.Body)
	for platform, release := range map[string]string{"linux/arm64": "'3.0.5'", "darwin/amd64": "'(unknown version)'"} {
		if !regexp.MustCompile(regexp.QuoteMeta(platform) + `\).* RELEASE_VERSION=` + regexp.QuoteMeta(release)).Match(body) {
			t.Errorf("the script does not install %s as %s", platform, release)
		}
	}
}

// fromHisPage makes a request over a real connection come from the owner's page.
func fromHisPage(r *http.Request) *http.Request {
	r.Header.Set("X-Alex-Web", "1")
	r.Header.Set("Origin", "http://"+r.URL.Host)
	return r
}

func postAsOwner(url, body string) (*http.Response, error) {
	r, err := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	return http.DefaultClient.Do(fromHisPage(r))
}
