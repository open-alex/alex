package server

import (
	"context"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/fsroot"
	"github.com/open-alex/alex/internal/store/sqlite"
	"github.com/open-alex/alex/internal/vault"
)

func TestFeishuSSOFlowAndOwnerGuard(t *testing.T) {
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
	srv := New(Config{
		HubID:        "default",
		PublicWebURL: "https://alex.example.com",
	}, hubRoot, st, eng, auth, metrics, nil)
	defer srv.Close()

	scope := domain.DefaultAuthScope()
	cfgJSON, _ := json.Marshal(map[string]any{
		"brand":         "feishu",
		"app_id":        "cli_test_app",
		"owner_open_id": "ou_owner_exact",
	})
	now := time.Now().UTC()
	if err := st.Channels().CreateChannelInstance(ctx, domain.ChannelInstance{
		ID:          "ch-feishu-1",
		TenantID:    scope.TenantID,
		OwnerUserID: scope.UserID,
		PluginID:    "feishu",
		InstanceKey: "personal",
		DisplayName: "Feishu Personal",
		Mode:        domain.ChannelModeManaged,
		Enabled:     true,
		ConfigJSON:  cfgJSON,
		Status:      domain.ChannelStatusConnected,
		CreatedAt:   now,
		UpdatedAt:   now,
	}); err != nil {
		t.Fatalf("CreateChannelInstance: %v", err)
	}
	secName := domain.ChannelSecretName("feishu", "personal", "app_secret")
	if err := srv.secrets.PutSecret(ctx, scope, domain.ReservedChannelSecretSpace, secName, "test secret", []byte("sec_123")); err != nil {
		t.Fatalf("PutSecret: %v", err)
	}

	var returnedOpenID string
	srv.feishuSSOExchange = func(_ context.Context, _ *feishuSSOProvider, _ string) (string, error) {
		return returnedOpenID, nil
	}

	h := srv.Handler()

	// 1. Status endpoint reports enabled=true and callback_url.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/auth/feishu/status", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status code = %d, want 200", rec.Code)
	}
	var stResp struct {
		Enabled     bool   `json:"enabled"`
		CallbackURL string `json:"callback_url"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &stResp); err != nil {
		t.Fatalf("unmarshal status: %v", err)
	}
	if !stResp.Enabled || stResp.CallbackURL != "https://alex.example.com/api/v1/auth/feishu/callback" {
		t.Fatalf("unexpected sso status: %+v", stResp)
	}

	// 2. Start SSO flow preserves safe relative next path.
	startRec := httptest.NewRecorder()
	h.ServeHTTP(startRec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/auth/feishu/start?next=%2F%3Ft%3Dth-9", nil))
	if startRec.Code != http.StatusFound {
		t.Fatalf("start code = %d, want 302", startRec.Code)
	}
	loc := startRec.Header().Get("Location")
	parsedLoc, err := url.Parse(loc)
	if err != nil || parsedLoc.Host != "open.feishu.cn" {
		t.Fatalf("unexpected authorize redirect: %q", loc)
	}
	state := parsedLoc.Query().Get("state")
	if state == "" {
		t.Fatalf("missing oauth state in redirect: %q", loc)
	}
	var stateCookie1 *http.Cookie
	for _, ck := range startRec.Result().Cookies() {
		if ck.Name == feishuSSOStateCookie {
			stateCookie1 = ck
		}
	}
	if stateCookie1 == nil || !stateCookie1.HttpOnly || stateCookie1.Value != state {
		t.Fatalf("expected HttpOnly %s cookie matching state, got %+v", feishuSSOStateCookie, stateCookie1)
	}

	// 2b. Callback without bound state cookie is rejected with 403 (Login CSRF guard).
	csrfRec := httptest.NewRecorder()
	h.ServeHTTP(csrfRec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/auth/feishu/callback?code=c0&state="+url.QueryEscape(state), nil))
	if csrfRec.Code != http.StatusForbidden {
		t.Fatalf("missing state cookie callback code = %d, want 403", csrfRec.Code)
	}

	// 3. Non-owner open_id is strictly rejected with 403 and no session cookie.
	returnedOpenID = "ou_intruder"
	badReq := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/auth/feishu/callback?code=c1&state="+url.QueryEscape(state), nil)
	badReq.AddCookie(stateCookie1)
	badRec := httptest.NewRecorder()
	h.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusForbidden {
		t.Fatalf("intruder callback code = %d, want 403", badRec.Code)
	}
	for _, ck := range badRec.Result().Cookies() {
		if ck.Name == sessionCookieName {
			t.Fatalf("expected no session cookie on rejected sso, got %+v", ck)
		}
	}

	// 4. Owner open_id succeeds, mints HttpOnly session cookie, and redirects to /?t=th-9.
	startRec2 := httptest.NewRecorder()
	h.ServeHTTP(startRec2, httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/auth/feishu/start?next=%2F%3Ft%3Dth-9", nil))
	parsedLoc2, _ := url.Parse(startRec2.Header().Get("Location"))
	state2 := parsedLoc2.Query().Get("state")
	var stateCookie2 *http.Cookie
	for _, ck := range startRec2.Result().Cookies() {
		if ck.Name == feishuSSOStateCookie {
			stateCookie2 = ck
		}
	}

	returnedOpenID = "ou_owner_exact"
	okReq := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/auth/feishu/callback?code=c2&state="+url.QueryEscape(state2), nil)
	if stateCookie2 != nil {
		okReq.AddCookie(stateCookie2)
	}
	okRec := httptest.NewRecorder()
	h.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusFound {
		t.Fatalf("owner callback code = %d, want 302 (body=%s)", okRec.Code, okRec.Body.String())
	}
	if gotNext := okRec.Header().Get("Location"); gotNext != "/?t=th-9" {
		t.Fatalf("owner redirect = %q, want /?t=th-9", gotNext)
	}
	var sessCookie *http.Cookie
	for _, ck := range okRec.Result().Cookies() {
		if ck.Name == sessionCookieName {
			sessCookie = ck
		}
	}
	if sessCookie == nil || !sessCookie.HttpOnly || sessCookie.Value == "" {
		t.Fatalf("expected valid HttpOnly session cookie, got %+v", sessCookie)
	}

	// 5. Issued cookie authenticates GET /api/v1/auth/session cleanly.
	sessReq := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/auth/session", nil)
	sessReq.AddCookie(sessCookie)
	sessRec := httptest.NewRecorder()
	h.ServeHTTP(sessRec, sessReq)
	if sessRec.Code != http.StatusOK || !strings.Contains(sessRec.Body.String(), `"csrf_token"`) {
		t.Fatalf("session check failed: code=%d body=%s", sessRec.Code, sessRec.Body.String())
	}

	// 6. Open redirect guard sanitizes external next values.
	if got := sanitizeRelativeNext("//evil.example/phish"); got != "/" {
		t.Fatalf("expected open redirect sanitized to /, got %q", got)
	}
	if got := sanitizeRelativeNext("https://evil.example"); got != "/" {
		t.Fatalf("expected absolute URL sanitized to /, got %q", got)
	}
}
