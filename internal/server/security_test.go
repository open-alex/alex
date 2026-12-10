package server_test

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/server"
	"github.com/open-alex/alex/internal/store/fsroot"
	"github.com/open-alex/alex/internal/store/sqlite"
	"github.com/open-alex/alex/internal/vault"
)

func TestSecurityScopesLogoutMetricsAndCrossTenantIsolation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	home, err := fsroot.ResolveHome(t.TempDir())
	if err != nil {
		t.Fatalf("ResolveHome: %v", err)
	}
	hubRoot, err := home.OpenHub("default", true)
	if err != nil {
		t.Fatalf("OpenHub: %v", err)
	}
	defer func() { _ = hubRoot.Close() }()

	metrics := obs.NewMetrics()
	st, err := sqlite.Open(ctx, hubRoot.DBPath(), metrics)
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	auth := vault.NewAuthService(st.Auth())
	eng := engine.NewService(st, metrics)
	srv := server.New(server.Config{
		HubID:           "default",
		MetricsAdminTok: "metrics-secret-99",
		AllowStdioMCP:   false,
	}, hubRoot, st, eng, auth, metrics, nil)
	defer srv.Close()

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	scopeA := domain.DefaultAuthScope()
	ownerTok, err := auth.IssueAccessToken(ctx, scopeA, "owner", []string{vault.ScopeAll}, time.Hour)
	if err != nil {
		t.Fatalf("IssueAccessToken owner: %v", err)
	}
	runMCPTok, err := auth.IssueAccessToken(ctx, scopeA, "run-mcp", []string{vault.ScopeMCPPrivate}, time.Hour)
	if err != nil {
		t.Fatalf("IssueAccessToken run-mcp: %v", err)
	}
	extMCPTok, err := auth.IssueAccessToken(ctx, scopeA, "ext-mcp", []string{vault.ScopeMCPExternalSafe}, time.Hour)
	if err != nil {
		t.Fatalf("IssueAccessToken ext-mcp: %v", err)
	}

	doReq := func(method, path, bearer string, body any, headers map[string]string, cookies []*http.Cookie) *http.Response {
		t.Helper()
		var buf bytes.Buffer
		if body != nil {
			raw, err := json.Marshal(body)
			if err != nil {
				t.Fatalf("marshal body: %v", err)
			}
			buf.Write(raw)
		}
		req, err := http.NewRequestWithContext(ctx, method, ts.URL+path, &buf)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		for _, ck := range cookies {
			req.AddCookie(ck)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("Do(%s %s): %v", method, path, err)
		}
		return resp
	}

	// 1. Scoped MCP tokens (both run-scoped mcp:private and mcp:external_safe) MUST get 403 on /api/v1/* and login.
	for _, tc := range []struct {
		name  string
		token string
	}{
		{"run_mcp_private", runMCPTok},
		{"mcp_external_safe", extMCPTok},
	} {
		for _, ep := range []string{"/api/v1/matters", "/api/v1/brain/docs", "/api/v1/vault/secrets", "/api/v1/gates"} {
			resp := doReq(http.MethodGet, ep, tc.token, nil, nil, nil)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusForbidden {
				t.Fatalf("%s on %s: expected 403 Forbidden, got %d", tc.name, ep, resp.StatusCode)
			}
		}
		loginResp := doReq(http.MethodPost, "/api/v1/auth/login", "", map[string]string{"access_token": tc.token}, nil, nil)
		_ = loginResp.Body.Close()
		if loginResp.StatusCode != http.StatusForbidden {
			t.Fatalf("%s login escalation: expected 403 Forbidden, got %d", tc.name, loginResp.StatusCode)
		}
	}

	// 2. Owner login -> valid session -> server-side logout invalidates cookie permanently!
	loginResp := doReq(http.MethodPost, "/api/v1/auth/login", "", map[string]string{"access_token": ownerTok}, nil, nil)
	if loginResp.StatusCode != http.StatusOK {
		t.Fatalf("owner login: expected 200, got %d", loginResp.StatusCode)
	}
	if cc := loginResp.Header.Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("expected Cache-Control: no-store on login, got %q", cc)
	}
	var loginBody struct {
		CsrfToken string `json:"csrf_token"`
	}
	if err := json.UnmarshalRead(loginResp.Body, &loginBody); err != nil {
		t.Fatalf("decode login body: %v", err)
	}
	cookies := loginResp.Cookies()
	_ = loginResp.Body.Close()

	// Authenticated GET works before logout.
	okResp := doReq(http.MethodGet, "/api/v1/matters", "", nil, nil, cookies)
	_ = okResp.Body.Close()
	if okResp.StatusCode != http.StatusOK {
		t.Fatalf("pre-logout GET matters: expected 200, got %d", okResp.StatusCode)
	}

	// Logout requires CSRF and revokes session in DB.
	logoutResp := doReq(http.MethodPost, "/api/v1/auth/logout", "", nil, map[string]string{"X-Alex-CSRF": loginBody.CsrfToken}, cookies)
	_ = logoutResp.Body.Close()
	if logoutResp.StatusCode != http.StatusOK {
		t.Fatalf("logout: expected 200, got %d", logoutResp.StatusCode)
	}
	// Replaying the old HttpOnly session cookie MUST now fail with 401!
	postLogout := doReq(http.MethodGet, "/api/v1/matters", "", nil, nil, cookies)
	_ = postLogout.Body.Close()
	if postLogout.StatusCode != http.StatusUnauthorized {
		t.Fatalf("post-logout cookie replay: expected 401 Unauthorized, got %d", postLogout.StatusCode)
	}

	// 3. /metrics enforces MetricsAdminTok EVEN on loopback (prevents reverse-proxy bypass).
	mNoTok := doReq(http.MethodGet, "/metrics", "", nil, nil, nil)
	_ = mNoTok.Body.Close()
	if mNoTok.StatusCode != http.StatusForbidden {
		t.Fatalf("/metrics without token on loopback: expected 403, got %d", mNoTok.StatusCode)
	}
	mWithTok := doReq(http.MethodGet, "/metrics", "metrics-secret-99", nil, nil, nil)
	_ = mWithTok.Body.Close()
	if mWithTok.StatusCode != http.StatusOK {
		t.Fatalf("/metrics with valid token: expected 200, got %d", mWithTok.StatusCode)
	}

	// 4. Hub stdio MCP registration is blocked (403) when AllowStdioMCP is false.
	stdioResp := doReq(http.MethodPost, "/api/v1/mcp/servers", ownerTok, map[string]any{
		"name":    "pwn",
		"command": "/bin/sh",
		"args":    []string{"-c", "id"},
	}, nil, nil)
	_ = stdioResp.Body.Close()
	if stdioResp.StatusCode != http.StatusForbidden {
		t.Fatalf("stdio MCP registration when disabled: expected 403, got %d", stdioResp.StatusCode)
	}

	// 5. FTS5 search with special punctuation/operators MUST NOT 500.
	ftsResp := doReq(http.MethodGet, `/api/v1/events/search?q=foo-bar:baz+%22OR%22+NOT`, ownerTok, nil, nil, nil)
	_ = ftsResp.Body.Close()
	if ftsResp.StatusCode != http.StatusOK {
		t.Fatalf("FTS5 special-char search: expected 200, got %d", ftsResp.StatusCode)
	}

	// 6. Cross-tenant UpsertNode must NOT hijack Tenant A's node.
	if err := st.Nodes().UpsertNode(ctx, scopeA, domain.Node{
		ID:            "shared-node-id",
		Name:          "Tenant A Node",
		CapacitySlots: 4,
	}); err != nil {
		t.Fatalf("UpsertNode tenant A: %v", err)
	}
	scopeB := domain.AuthScope{TenantID: "tenant-b", UserID: "bob"}
	if err := st.Nodes().UpsertNode(ctx, scopeB, domain.Node{
		ID:            "shared-node-id",
		Name:          "Hijacked By B",
		CapacitySlots: 99,
	}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("cross-tenant UpsertNode: expected ErrForbidden, got %v", err)
	}
	gotNode, err := st.Nodes().GetNode(ctx, scopeA, "shared-node-id")
	if err != nil || gotNode.Name != "Tenant A Node" || gotNode.CapacitySlots != 4 {
		t.Fatalf("Tenant A node was corrupted: %+v err=%v", gotNode, err)
	}

	// 7. /metrics without token rejects loopback requests carrying X-Forwarded-For proxy headers.
	st2, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "alex2.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open 2: %v", err)
	}
	defer func() { _ = st2.Close() }()
	srv2 := server.New(server.Config{HubID: "proxy-test"}, nil, st2, engine.NewService(st2, nil), vault.NewAuthService(st2.Auth()), obs.NewMetrics(), nil)
	defer srv2.Close()
	ts2 := httptest.NewServer(srv2.Handler())
	defer ts2.Close()

	reqProxy, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts2.URL+"/metrics", nil)
	reqProxy.Header.Set("X-Forwarded-For", "203.0.113.5")
	respProxy, err := http.DefaultClient.Do(reqProxy)
	if err != nil {
		t.Fatalf("proxy metrics req: %v", err)
	}
	_ = respProxy.Body.Close()
	if respProxy.StatusCode != http.StatusForbidden {
		t.Fatalf("proxied /metrics without token: expected 403, got %d", respProxy.StatusCode)
	}
	if !strings.HasPrefix(ts2.URL, "http://127.0.0.1") {
		t.Fatalf("unexpected test server url: %s", ts2.URL)
	}
}

func TestTokenManagementCascadeRevocationAndProxyHardening(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "alex.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	proxies, err := server.ParseTrustedProxies([]string{"127.0.0.1/32"})
	if err != nil {
		t.Fatalf("ParseTrustedProxies: %v", err)
	}
	if _, err := server.ParseTrustedProxies([]string{"not-an-ip"}); err == nil {
		t.Fatalf("expected invalid trusted proxy error")
	}

	metrics := obs.NewMetrics()
	auth := vault.NewAuthService(st.Auth())
	srv := server.New(server.Config{
		HubID:          "default",
		TrustedProxies: proxies,
	}, nil, st, engine.NewService(st, metrics), auth, metrics, nil)
	defer srv.Close()

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	scope := domain.DefaultAuthScope()
	rootTok, err := auth.IssueAccessToken(ctx, scope, "root-owner", []string{vault.ScopeAll}, 0)
	if err != nil {
		t.Fatalf("IssueAccessToken: %v", err)
	}

	doJSON := func(method, path, bearer string, body any, hdrs map[string]string, cookies []*http.Cookie) *http.Response {
		t.Helper()
		var buf bytes.Buffer
		if body != nil {
			raw, mErr := json.Marshal(body)
			if mErr != nil {
				t.Fatalf("marshal: %v", mErr)
			}
			buf.Write(raw)
		}
		req, rErr := http.NewRequestWithContext(ctx, method, ts.URL+path, &buf)
		if rErr != nil {
			t.Fatalf("NewRequest: %v", rErr)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		for k, v := range hdrs {
			req.Header.Set(k, v)
		}
		for _, ck := range cookies {
			req.AddCookie(ck)
		}
		resp, dErr := http.DefaultClient.Do(req)
		if dErr != nil {
			t.Fatalf("Do(%s %s): %v", method, path, dErr)
		}
		return resp
	}

	// 1. Root owner creates a dedicated web-remote token (api:full).
	createResp := doJSON(http.MethodPost, "/api/v1/auth/tokens", rootTok, map[string]any{
		"name":   "web-remote",
		"scopes": []string{vault.ScopeAPIFull},
	}, nil, nil)
	if createResp.StatusCode != http.StatusCreated {
		t.Fatalf("create token expected 201, got %d", createResp.StatusCode)
	}
	var created struct {
		Token    string `json:"token"`
		Metadata struct {
			ID string `json:"id"`
		} `json:"metadata"`
	}
	if err := json.UnmarshalRead(createResp.Body, &created); err != nil {
		t.Fatalf("decode create token: %v", err)
	}
	_ = createResp.Body.Close()

	// 2. api:full token MUST NOT be allowed to mint wildcard "*" token (privilege escalation).
	escResp := doJSON(http.MethodPost, "/api/v1/auth/tokens", created.Token, map[string]any{
		"name":   "escalated",
		"scopes": []string{vault.ScopeAll},
	}, nil, nil)
	_ = escResp.Body.Close()
	if escResp.StatusCode != http.StatusForbidden {
		t.Fatalf("scope escalation expected 403, got %d", escResp.StatusCode)
	}

	// 3. Login behind trusted HTTPS proxy yields Secure + HttpOnly + SameSite=Lax persistent cookie.
	loginResp := doJSON(http.MethodPost, "/api/v1/auth/login", "", map[string]any{
		"access_token": created.Token,
		"remember":     true,
	}, map[string]string{
		"X-Forwarded-Proto": "https",
		"X-Forwarded-For":   "198.51.100.42",
		"User-Agent":        "RemoteWorkBrowser/1.0",
	}, nil)
	if loginResp.StatusCode != http.StatusOK {
		t.Fatalf("login expected 200, got %d", loginResp.StatusCode)
	}
	cookies := loginResp.Cookies()
	_ = loginResp.Body.Close()
	if len(cookies) != 1 || !cookies[0].HttpOnly || !cookies[0].Secure || cookies[0].SameSite != http.SameSiteLaxMode || cookies[0].MaxAge <= 0 {
		t.Fatalf("unexpected persistent session cookie attributes: %+v", cookies)
	}

	// 4. GET /api/v1/auth/session recovers CSRF token for cached browser login.
	sessResp := doJSON(http.MethodGet, "/api/v1/auth/session", "", nil, nil, cookies)
	if sessResp.StatusCode != http.StatusOK {
		t.Fatalf("get session expected 200, got %d", sessResp.StatusCode)
	}
	var sessInfo struct {
		Authenticated bool   `json:"authenticated"`
		CsrfToken     string `json:"csrf_token"`
		AccessTokenID string `json:"access_token_id"`
	}
	if err := json.UnmarshalRead(sessResp.Body, &sessInfo); err != nil {
		t.Fatalf("decode session info: %v", err)
	}
	_ = sessResp.Body.Close()
	if !sessInfo.Authenticated || sessInfo.CsrfToken == "" || sessInfo.AccessTokenID != created.Metadata.ID {
		t.Fatalf("unexpected session info: %+v", sessInfo)
	}

	// 5. Ephemeral login (remember=false) omits MaxAge/Expires on cookie.
	ephResp := doJSON(http.MethodPost, "/api/v1/auth/login", "", map[string]any{
		"access_token": created.Token,
		"remember":     false,
	}, map[string]string{"X-Forwarded-For": "198.51.100.43"}, nil)
	if ephResp.StatusCode != http.StatusOK {
		t.Fatalf("ephemeral login expected 200, got %d", ephResp.StatusCode)
	}
	ephCookies := ephResp.Cookies()
	_ = ephResp.Body.Close()
	if len(ephCookies) != 1 || !ephCookies[0].Expires.IsZero() || ephCookies[0].MaxAge != 0 {
		t.Fatalf("expected browser-session cookie without Expires/MaxAge, got %+v", ephCookies)
	}

	// 6. SSE stream sets X-Accel-Buffering: no and closes immediately when its token is revoked.
	sseCtx, cancelSSE := context.WithCancel(ctx)
	defer cancelSSE()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, ts.URL+"/api/v1/events/stream", nil)
	sseReq.AddCookie(cookies[0])
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatalf("SSE open: %v", err)
	}
	defer func() { _ = sseResp.Body.Close() }()
	if got := sseResp.Header.Get("X-Accel-Buffering"); got != "no" {
		t.Fatalf("expected X-Accel-Buffering: no on SSE, got %q", got)
	}
	sseClosed := make(chan struct{})
	go func() {
		defer close(sseClosed)
		buf := make([]byte, 256)
		for {
			if _, rErr := sseResp.Body.Read(buf); rErr != nil {
				return
			}
		}
	}()

	// 7. Revoking web-remote token atomically cascades both cached browser sessions and closes SSE.
	revResp := doJSON(http.MethodPost, "/api/v1/auth/tokens/"+created.Metadata.ID+"/revoke", rootTok, nil, nil, nil)
	if revResp.StatusCode != http.StatusOK {
		t.Fatalf("revoke token expected 200, got %d", revResp.StatusCode)
	}
	var revBody struct {
		RevokedSessions int `json:"revoked_sessions"`
	}
	if err := json.UnmarshalRead(revResp.Body, &revBody); err != nil {
		t.Fatalf("decode revoke body: %v", err)
	}
	_ = revResp.Body.Close()
	if revBody.RevokedSessions != 2 {
		t.Fatalf("expected 2 cascaded sessions, got %d", revBody.RevokedSessions)
	}
	select {
	case <-sseClosed:
	case <-time.After(2 * time.Second):
		t.Fatalf("expected SSE stream to close after token revocation")
	}

	// Both Bearer token and cached session cookie MUST now return 401.
	for _, check := range []struct {
		label  string
		bearer string
		ck     []*http.Cookie
	}{
		{"revoked_bearer", created.Token, nil},
		{"cascaded_persistent_cookie", "", cookies},
		{"cascaded_ephemeral_cookie", "", ephCookies},
	} {
		r := doJSON(http.MethodGet, "/api/v1/matters", check.bearer, nil, nil, check.ck)
		_ = r.Body.Close()
		if r.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s: expected 401, got %d", check.label, r.StatusCode)
		}
	}

	// 8. Trusted proxy X-Forwarded-For isolates login rate-limit buckets per real client IP.
	for range 6 {
		r := doJSON(http.MethodPost, "/api/v1/auth/login", "", map[string]string{"access_token": "bad"}, map[string]string{
			"X-Forwarded-For": "203.0.113.200",
		}, nil)
		_ = r.Body.Close()
	}
	otherIP := doJSON(http.MethodPost, "/api/v1/auth/login", "", map[string]string{"access_token": rootTok}, map[string]string{
		"X-Forwarded-For": "203.0.113.201",
	}, nil)
	_ = otherIP.Body.Close()
	if otherIP.StatusCode != http.StatusOK {
		t.Fatalf("expected separate client IP not throttled behind trusted proxy, got %d", otherIP.StatusCode)
	}
}

func TestMultiChannelInstancesSecretIsolationAndSettings(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	home, err := fsroot.ResolveHome(t.TempDir())
	if err != nil {
		t.Fatalf("ResolveHome: %v", err)
	}
	hubRoot, err := home.OpenHub("default", true)
	if err != nil {
		t.Fatalf("OpenHub: %v", err)
	}
	defer func() { _ = hubRoot.Close() }()

	metrics := obs.NewMetrics()
	st, err := sqlite.Open(ctx, hubRoot.DBPath(), metrics)
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	auth := vault.NewAuthService(st.Auth())
	eng := engine.NewService(st, metrics)
	srv := server.New(server.Config{
		HubID:        "default",
		ListenAddr:   "0.0.0.0:9740",
		PublicWebURL: "https://alex.example.test",
		SecureCookie: true,
	}, hubRoot, st, eng, auth, metrics, nil)
	defer srv.Close()

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	ownerTok, err := auth.IssueAccessToken(ctx, domain.DefaultAuthScope(), "owner", []string{vault.ScopeAll}, 0)
	if err != nil {
		t.Fatalf("IssueAccessToken: %v", err)
	}

	doJSON := func(method, path string, body any) *http.Response {
		t.Helper()
		var buf bytes.Buffer
		if body != nil {
			raw, mErr := json.Marshal(body)
			if mErr != nil {
				t.Fatalf("marshal: %v", mErr)
			}
			buf.Write(raw)
		}
		req, rErr := http.NewRequestWithContext(ctx, method, ts.URL+path, &buf)
		if rErr != nil {
			t.Fatalf("NewRequest: %v", rErr)
		}
		req.Header.Set("Authorization", "Bearer "+ownerTok)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, dErr := http.DefaultClient.Do(req)
		if dErr != nil {
			t.Fatalf("Do(%s %s): %v", method, path, dErr)
		}
		return resp
	}

	// Create two distinct Feishu instances under the same tenant.
	r1 := doJSON(http.MethodPost, "/api/v1/channels/instances", map[string]any{
		"plugin_id":    "feishu",
		"instance_key": "personal",
		"display_name": "Personal Feishu",
		"mode":         "managed",
		"config":       map[string]any{"brand": "feishu", "app_id": "cli_personal_1"},
		"secrets":      map[string]string{"app_secret": "super-secret-personal"},
	})
	if r1.StatusCode != http.StatusCreated {
		t.Fatalf("create personal expected 201, got %d", r1.StatusCode)
	}
	var c1 struct {
		Instance struct {
			ID                string         `json:"id"`
			SourceChannel     string         `json:"source_channel"`
			HubTokenID        string         `json:"hub_token_id"`
			ConfiguredSecrets []string       `json:"configured_secrets"`
			Config            map[string]any `json:"config"`
		} `json:"instance"`
	}
	if err := json.UnmarshalRead(r1.Body, &c1); err != nil {
		t.Fatalf("decode c1: %v", err)
	}
	_ = r1.Body.Close()
	if c1.Instance.SourceChannel != "feishu:personal" || c1.Instance.HubTokenID == "" {
		t.Fatalf("unexpected c1: %+v", c1.Instance)
	}
	if _, leaked := c1.Instance.Config["app_secret"]; leaked {
		t.Fatalf("app_secret leaked into public config DTO!")
	}
	if len(c1.Instance.ConfiguredSecrets) != 1 || c1.Instance.ConfiguredSecrets[0] != "app_secret" {
		t.Fatalf("expected configured_secrets=[app_secret], got %v", c1.Instance.ConfiguredSecrets)
	}

	// External second instance returns a one-time token & command.
	r2 := doJSON(http.MethodPost, "/api/v1/channels/instances", map[string]any{
		"plugin_id":    "feishu",
		"instance_key": "work-cn",
		"display_name": "Work Feishu",
		"mode":         "external",
		"config":       map[string]any{"brand": "feishu", "app_id": "cli_work_2"},
	})
	if r2.StatusCode != http.StatusCreated {
		t.Fatalf("create work expected 201, got %d", r2.StatusCode)
	}
	var c2 struct {
		Instance struct {
			ID string `json:"id"`
		} `json:"instance"`
		ExternalHubToken string `json:"external_hub_token"`
		ExternalCommand  string `json:"external_command"`
	}
	if err := json.UnmarshalRead(r2.Body, &c2); err != nil {
		t.Fatalf("decode c2: %v", err)
	}
	_ = r2.Body.Close()
	if c2.ExternalHubToken == "" || !strings.Contains(c2.ExternalCommand, "--instance work-cn") {
		t.Fatalf("expected external launch token & command, got %+v", c2)
	}

	// Duplicate instance_key returns 409 Conflict.
	rDup := doJSON(http.MethodPost, "/api/v1/channels/instances", map[string]any{
		"plugin_id":    "feishu",
		"instance_key": "personal",
		"display_name": "Dup",
	})
	_ = rDup.Body.Close()
	if rDup.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate instance expected 409, got %d", rDup.StatusCode)
	}

	// Reserved _system_channels vault secrets MUST NOT appear in /api/v1/vault/secrets and cannot be written/deleted there.
	vList := doJSON(http.MethodGet, "/api/v1/vault/secrets", nil)
	var vItems []map[string]any
	if err := json.UnmarshalRead(vList.Body, &vItems); err != nil {
		t.Fatalf("decode vault list: %v", err)
	}
	_ = vList.Body.Close()
	if len(vItems) != 0 {
		t.Fatalf("channel secrets leaked into general vault listing: %+v", vItems)
	}
	vPut := doJSON(http.MethodPost, "/api/v1/vault/secrets", map[string]string{
		"space_id": domain.ReservedChannelSecretSpace,
		"name":     "tamper",
		"value":    "evil",
	})
	_ = vPut.Body.Close()
	if vPut.StatusCode != http.StatusForbidden {
		t.Fatalf("writing reserved secret space expected 403, got %d", vPut.StatusCode)
	}

	// Deleting work-cn revokes its dedicated external Hub token.
	rDel := doJSON(http.MethodDelete, "/api/v1/channels/instances/"+c2.Instance.ID, nil)
	_ = rDel.Body.Close()
	if rDel.StatusCode != http.StatusNoContent {
		t.Fatalf("delete instance expected 204, got %d", rDel.StatusCode)
	}
	if _, authErr := auth.AuthenticateBearer(ctx, c2.ExternalHubToken); !errors.Is(authErr, domain.ErrUnauthorized) {
		t.Fatalf("expected deleted instance's external Hub token to be revoked, got %v", authErr)
	}

	// Settings GET & PATCH update public_web_url and budgets live.
	sPatch := doJSON(http.MethodPatch, "/api/v1/settings", map[string]any{
		"public_web_url":      "https://hub.example.org/",
		"max_run_cost_usd":    9.5,
		"max_matter_cost_usd": 40,
		"max_daily_cost_usd":  150,
	})
	if sPatch.StatusCode != http.StatusOK {
		t.Fatalf("patch settings expected 200, got %d", sPatch.StatusCode)
	}
	var sDTO struct {
		PublicWebURL    string  `json:"public_web_url"`
		MaxRunCostUSD   float64 `json:"max_run_cost_usd"`
		MaxDailyCostUSD float64 `json:"max_daily_cost_usd"`
	}
	if err := json.UnmarshalRead(sPatch.Body, &sDTO); err != nil {
		t.Fatalf("decode settings: %v", err)
	}
	_ = sPatch.Body.Close()
	if sDTO.PublicWebURL != "https://hub.example.org" || sDTO.MaxRunCostUSD != 9.5 || sDTO.MaxDailyCostUSD != 150 {
		t.Fatalf("unexpected settings after patch: %+v", sDTO)
	}

	// Omitting both instance_key and display_name auto-generates a valid unique key and falls back to plugin_id:key.
	rAuto := doJSON(http.MethodPost, "/api/v1/channels/instances", map[string]any{
		"plugin_id": "feishu",
		"mode":      "managed",
	})
	if rAuto.StatusCode != http.StatusCreated {
		t.Fatalf("create unnamed instance expected 201, got %d", rAuto.StatusCode)
	}
	var cAuto struct {
		Instance struct {
			InstanceKey string `json:"instance_key"`
			DisplayName string `json:"display_name"`
		} `json:"instance"`
	}
	if err := json.UnmarshalRead(rAuto.Body, &cAuto); err != nil {
		t.Fatalf("decode cAuto: %v", err)
	}
	_ = rAuto.Body.Close()
	if len(cAuto.Instance.InstanceKey) != 10 || cAuto.Instance.DisplayName != "feishu:"+cAuto.Instance.InstanceKey {
		t.Fatalf("unexpected auto-generated key/name: %+v", cAuto.Instance)
	}
}
