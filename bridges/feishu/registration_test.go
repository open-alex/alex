package feishu

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json/v2"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"
)

func TestEncodeAddonsRoundTrip(t *testing.T) {
	t.Parallel()
	addons := DefaultAlexBotAddons()
	encoded, err := EncodeAddons(addons)
	if err != nil {
		t.Fatalf("EncodeAddons failed: %v", err)
	}
	rawGzip, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatalf("base64url decode failed: %v", err)
	}
	gz, err := gzip.NewReader(bytes.NewReader(rawGzip))
	if err != nil {
		t.Fatalf("gzip reader failed: %v", err)
	}
	defer func() { _ = gz.Close() }()
	plain, err := io.ReadAll(gz)
	if err != nil {
		t.Fatalf("gunzip read failed: %v", err)
	}
	var decoded AppAddons
	if err := json.Unmarshal(plain, &decoded); err != nil {
		t.Fatalf("json unmarshal failed: %v", err)
	}
	if decoded.Events == nil || decoded.Events.Items == nil || len(decoded.Events.Items.Tenant) == 0 {
		t.Fatalf("expected tenant events in decoded addons, got %+v", decoded)
	}
	if decoded.Callbacks == nil || len(decoded.Callbacks.Items) == 0 || decoded.Callbacks.Items[0] != "card.action.trigger" {
		t.Fatalf("expected card.action.trigger callback, got %+v", decoded.Callbacks)
	}
}

func TestBotRegistrationFlowAndConfigPersistence(t *testing.T) {
	t.Parallel()
	var polls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != registrationEndpointPath {
			http.NotFound(w, r)
			return
		}
		if err := r.ParseForm(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.Form.Get("action") {
		case "begin":
			_ = json.MarshalWrite(w, map[string]any{
				"device_code":               "dev_123",
				"verification_uri_complete": "https://open.feishu.cn/app/registration?token=abc",
				"interval":                  1,
				"expires_in":                60,
			})
		case "poll":
			n := polls.Add(1)
			if n == 1 {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.MarshalWrite(w, map[string]any{"error": "authorization_pending"})
				return
			}
			_ = json.MarshalWrite(w, map[string]any{
				"client_id":     "cli_alex_bot",
				"client_secret": "sec_top_secret",
				"user_info": map[string]any{
					"open_id":      "ou_owner_999",
					"tenant_brand": "feishu",
				},
			})
		default:
			http.Error(w, "unknown action", http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	addons := DefaultAlexBotAddons()
	sess, err := StartBotRegistration(context.Background(), RegistrationOptions{
		AccountsDomain: srv.URL,
		CreateOnly:     true,
		Preset:         AppPreset{Name: "Alex Bot", Desc: "Personal Hub"},
		Addons:         &addons,
		HTTPClient:     srv.Client(),
	})
	if err != nil {
		t.Fatalf("StartBotRegistration failed: %v", err)
	}
	sess.Interval = 5 * time.Millisecond

	parsed, err := url.Parse(sess.QRURL)
	if err != nil {
		t.Fatalf("parse QRURL failed: %v", err)
	}
	q := parsed.Query()
	if q.Get("createOnly") != "true" || q.Get("name") != "Alex Bot" || q.Get("addons") == "" {
		t.Fatalf("unexpected QRURL query params: %s", sess.QRURL)
	}

	res, err := sess.Poll(context.Background(), nil)
	if err != nil {
		t.Fatalf("Poll failed: %v", err)
	}
	if res.AppID != "cli_alex_bot" || res.AppSecret != "sec_top_secret" || res.OwnerOpenID != "ou_owner_999" {
		t.Fatalf("unexpected registration result: %+v", res)
	}

	tmpHome := t.TempDir()
	cfg := Config{
		AppID:               res.AppID,
		AppSecret:           res.AppSecret,
		Brand:               res.TenantBrand,
		OwnerOpenID:         res.OwnerOpenID,
		HubURL:              "http://127.0.0.1:9740",
		RequireGroupMention: true,
	}
	if err := SaveInstanceConfig(tmpHome, "personal", cfg); err != nil {
		t.Fatalf("SaveInstanceConfig personal failed: %v", err)
	}
	workCfg := cfg
	workCfg.AppID = "cli_work_bot"
	workCfg.Brand = "lark"
	if err := SaveInstanceConfig(tmpHome, "work", workCfg); err != nil {
		t.Fatalf("SaveInstanceConfig work failed: %v", err)
	}
	loaded, err := LoadInstanceConfig(tmpHome, "personal")
	if err != nil {
		t.Fatalf("LoadInstanceConfig personal failed: %v", err)
	}
	if loaded.AppID != cfg.AppID || loaded.AppSecret != cfg.AppSecret || !loaded.RequireGroupMention {
		t.Fatalf("loaded personal config mismatch: %+v", loaded)
	}
	loadedWork, err := LoadInstanceConfig(tmpHome, "work")
	if err != nil || loadedWork.AppID != "cli_work_bot" || loadedWork.Brand != "lark" {
		t.Fatalf("loaded work config mismatch: %+v err=%v", loadedWork, err)
	}
	if err := SaveInstanceConfig(tmpHome, "../escape", cfg); err == nil {
		t.Fatalf("expected invalid instance key traversal to fail")
	}
}
