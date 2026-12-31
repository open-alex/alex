package hub

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/store"
)

func newTestFeishuHub(t *testing.T) (*Hub, *store.Vault) {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "alex.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	key, _, err := store.GenerateRecoveryKey()
	if err != nil {
		t.Fatalf("gen key: %v", err)
	}
	vault, err := store.NewVault(st, key)
	if err != nil {
		t.Fatalf("new vault: %v", err)
	}
	h := New(st, vault, Config{HomeDir: t.TempDir()})
	t.Cleanup(func() { h.StopFeishu(context.Background()) })
	return h, vault
}

func TestFeishuRegistrationAndVaultAndUnbind(t *testing.T) {
	var pollStep atomic.Int32
	var larkSwitched atomic.Bool
	var confirmed, granted atomic.Value
	confirmed.Store("cli_test_app_123")
	granted.Store([]string{"im:message", "im.message.receive_v1"})

	feishuMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != feishu.RegistrationEndpointPath {
			http.NotFound(w, r)
			return
		}
		_ = r.ParseForm()
		switch r.Form.Get("action") {
		case "begin":
			if r.Form.Get("archetype") != "PersonalAgent" {
				t.Errorf("expected archetype=PersonalAgent, got %q", r.Form.Get("archetype"))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"device_code":               "dev-code-123",
				"verification_uri_complete": "https://open.feishu.cn/page/launcher?user_code=ALEX-9X",
				"user_code":                 "ALEX-9X",
				"interval":                  5,
				"expires_in":                600,
			})
		case "poll":
			n := pollStep.Add(1)
			if n == 1 {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": "authorization_pending"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error":     "authorization_pending",
				"user_info": map[string]any{"tenant_brand": "lark"},
			})
		}
	}))
	defer feishuMock.Close()

	larkMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("action") == "begin" {
			_ = json.NewEncoder(w).Encode(map[string]any{"device_code": "dev-code-123", "verification_uri_complete": "https://open.larksuite.com/page/launcher?user_code=ALEX-9Y"})
			return
		}
		if r.Form.Get("action") == "poll" && r.Form.Get("device_code") == "dev-code-123" {
			larkSwitched.Store(true)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"client_id":     confirmed.Load(),
				"client_secret": "super-secret-never-leak",
				"user_info": map[string]any{
					"open_id":      "ou_owner_abc",
					"tenant_brand": "lark",
				},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer larkMock.Close()

	apps := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		has := []map[string]string{}
		for _, one := range granted.Load().([]string) {
			has = append(has, map[string]string{"scope": one, "event_type": one})
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "tenant_access_token": "made-up", "expire": 7200})
		case "/open-apis/application/v6/applications/cli_test_app_123/app_versions":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"items": []any{
				map[string]any{"version": "1.0.2", "status": 4, "scopes": []any{}}, // a draft
				map[string]any{"version": "1.0.1", "status": 1, "publish_time": "200", "scopes": has, "event_infos": has},
				map[string]any{"version": "1.0.0", "status": 1, "publish_time": "100", "scopes": []any{}},
			}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer apps.Close()

	h, vault := newTestFeishuHub(t)
	h.feishuMgr.mu.Lock()
	h.feishuMgr.openBaseURL = apps.URL
	h.feishuMgr.regBaseURL = feishuMock.URL
	h.feishuMgr.regLarkURL = larkMock.URL
	h.feishuMgr.regHTTPClient = feishuMock.Client()
	h.feishuMgr.mu.Unlock()

	ctx := context.Background()
	// The bot before this one had another number.
	if _, err := h.UpdateFeishuConfig(ctx, domain.FeishuConfig{AppID: "cli_before", BotOpenID: "ou_bot_before"}); err != nil {
		t.Fatal(err)
	}
	start, err := startRegistration(ctx, h, "Alex Bot", "feishu", "", "")
	if err != nil {
		t.Fatalf("start registration: %v", err)
	}
	if !strings.HasPrefix(start.QRSVG, "<svg") {
		t.Fatalf("expected SVG QR, got %q", start.QRSVG[:min(40, len(start.QRSVG))])
	}
	parsed, err := url.Parse(start.CreateURL)
	if err != nil {
		t.Fatalf("parse create_url: %v", err)
	}
	addonsB64 := parsed.Query().Get("addons")
	rawGz, err := base64.RawURLEncoding.DecodeString(addonsB64)
	if err != nil {
		t.Fatalf("decode addons: %v", err)
	}
	gz, err := gzip.NewReader(bytes.NewReader(rawGz))
	if err != nil {
		t.Fatalf("gzip addons: %v", err)
	}
	addonsJSON, _ := io.ReadAll(gz)
	_ = gz.Close()
	if !strings.Contains(string(addonsJSON), "im.message.receive_v1") {
		t.Fatalf("addons missing im.message.receive_v1: %s", string(addonsJSON))
	}

	// Poll 1: pending
	p1, err := h.PollFeishuRegistration(ctx, start.SessionID)
	if err != nil || p1.Status != "pending" {
		t.Fatalf("expected pending, got %+v err=%v", p1, err)
	}
	// Poll 2: auto-switches to Lark domain and completes
	p2, err := h.PollFeishuRegistration(ctx, start.SessionID)
	if err != nil || p2.Status != "completed" {
		t.Fatalf("expected completed, got %+v err=%v", p2, err)
	}
	if !larkSwitched.Load() {
		t.Fatalf("expected cross-region switch to lark endpoint")
	}
	if p2.AppID != "cli_test_app_123" || p2.OwnerOpenID != "ou_owner_abc" || p2.Brand != "lark" {
		t.Fatalf("unexpected completed view: %+v", p2)
	}
	if got := h.GetFeishuConfig(ctx).BotOpenID; got == "ou_bot_before" {
		t.Fatal("the new bot would miss every mention in a group")
	}
	viewBytes, _ := json.Marshal(p2)
	if strings.Contains(string(viewBytes), "super-secret-never-leak") {
		t.Fatalf("AppSecret leaked in poll response JSON!")
	}
	sec, _, err := vault.GetSecret(ctx, feishu.AppSecretVaultKey)
	if err != nil || sec != "super-secret-never-leak" {
		t.Fatalf("expected AppSecret encrypted in Vault, got %q err=%v", sec, err)
	}

	// A bot made before lacks what one made today asks for. Confirming once more
	// adds it to the same bot and leaves its name alone.
	asks := feishu.DefaultALEXBotAddons()
	all := slices.Concat(asks.Scopes.Tenant, asks.Events.Items.Tenant)
	again := func() (feishu.RegistrationPollView, error) {
		t.Helper()
		var start feishu.RegistrationStartView
		w := webCall(t, h, http.MethodPost, "/api/v1/channels/feishu/register/start", map[string]bool{"again": true}, nil)
		if err := json.Unmarshal(w.Body.Bytes(), &start); w.Code != http.StatusOK || err != nil {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		if u, _ := url.Parse(start.CreateURL); u.Query().Get("clientID") != "cli_test_app_123" || u.Query().Has("createOnly") {
			t.Fatalf("Feishu would make another application: %s", start.CreateURL)
		}
		return h.PollFeishuRegistration(ctx, start.SessionID)
	}
	waitForCondition(t, 10*time.Second, func() bool { return len(h.FeishuStatus(ctx).Lacks) == len(all)-2 }, "the page to know what is lacking")
	if p, err := again(); err != nil || p.Status != "completed" || !slices.Contains(p.Lacks, "im:message.group_msg") || slices.Contains(p.Lacks, "im:message") {
		t.Fatalf("Feishu gave nothing, and it is not said: %+v %v", p, err)
	}
	granted.Store(all)
	if p, err := again(); err != nil || p.Status != "completed" || p.DisplayName != "Alex Bot" || len(p.Lacks) != 0 {
		t.Fatalf("%+v %v", p, err)
	}
	if left := h.FeishuStatus(ctx).Lacks; len(left) != 0 {
		t.Fatalf("still lacking %v", left)
	}
	confirmed.Store("cli_other")
	if _, err := again(); err == nil || !strings.Contains(err.Error(), "另一个应用") || h.GetFeishuConfig(ctx).AppID != "cli_test_app_123" {
		t.Fatalf("another bot was taken for this one: %v", err)
	}

	// Unbind erases secret from Vault
	if err := h.UnbindFeishu(ctx); err != nil {
		t.Fatalf("unbind: %v", err)
	}
	cfg := h.GetFeishuConfig(ctx)
	if cfg.HasAppSecret || cfg.AppID != "" {
		t.Fatalf("expected cleared config & Vault after unbind, got %+v", cfg)
	}
}

func TestFeishuTestConnectionAndErrorHint(t *testing.T) {
	openMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["app_secret"] == "bad-scope" {
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 99991663, "msg": "permission denied"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "tenant_access_token": "t-ok"})
		case "/open-apis/bot/v3/info":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"bot":  map[string]any{"app_name": "Alex Test Bot", "open_id": "ou_bot_77"},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer openMock.Close()

	h, _ := newTestFeishuHub(t)
	h.feishuMgr.mu.Lock()
	h.feishuMgr.openBaseURL = openMock.URL
	h.feishuMgr.regHTTPClient = openMock.Client()
	h.feishuMgr.mu.Unlock()

	ctx := context.Background()
	okRes := h.TestFeishuConnection(ctx, feishu.TestRequest{
		Brand:     "feishu",
		AppID:     "cli_ok",
		AppSecret: "good-secret",
	})
	if !okRes.OK || okRes.BotName != "Alex Test Bot" || okRes.BotOpenID != "ou_bot_77" {
		t.Fatalf("expected test connection ok, got %+v", okRes)
	}

	errRes := h.TestFeishuConnection(ctx, feishu.TestRequest{
		Brand:     "feishu",
		AppID:     "cli_ok",
		AppSecret: "bad-scope",
	})
	if errRes.OK || errRes.Code != 99991663 || !strings.Contains(errRes.Hint, "发布") {
		t.Fatalf("expected actionable Chinese hint for 99991663, got %+v", errRes)
	}
}
