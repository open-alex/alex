package server_test

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/server"
	"github.com/open-alex/alex/internal/store/fsroot"
	"github.com/open-alex/alex/internal/store/sqlite"
	"github.com/open-alex/alex/internal/vault"
)

type stubIconChannelController struct {
	defaultSVG []byte
	variantSVG map[string][]byte
}

func (c *stubIconChannelController) ListPlugins() []domain.ChannelPluginDescriptor {
	return []domain.ChannelPluginDescriptor{
		{
			ID:      "chatdemo",
			Name:    "Chat Demo",
			Version: "1.0.0",
			Builtin: true,
		},
	}
}

func (c *stubIconChannelController) HasPlugin(pluginID string) bool {
	return pluginID == "chatdemo"
}

func (c *stubIconChannelController) PluginIcon(pluginID, variant string) (string, []byte, bool) {
	if pluginID != "chatdemo" {
		return "", nil, false
	}
	if variant != "" {
		if raw, ok := c.variantSVG[variant]; ok {
			return "image/svg+xml", raw, true
		}
	}
	return "image/svg+xml", c.defaultSVG, true
}

func (c *stubIconChannelController) InstanceIconVariant(pluginID string, cfg map[string]any) string {
	if pluginID != "chatdemo" {
		return ""
	}
	if v, ok := cfg["brand"].(string); ok {
		return v
	}
	return ""
}

func (c *stubIconChannelController) LiveStats(string) (domain.ChannelLiveStats, bool) {
	return domain.ChannelLiveStats{}, false
}

func (c *stubIconChannelController) SyncInstance(context.Context, domain.ChannelInstance) error {
	return nil
}

func (c *stubIconChannelController) StopInstance(context.Context, string) error {
	return nil
}

func (c *stubIconChannelController) TestInstance(context.Context, domain.ChannelInstance, bool, string) (domain.ChannelTestResult, error) {
	return domain.ChannelTestResult{OK: true}, nil
}

func (c *stubIconChannelController) StartWizard(context.Context, string, string) (domain.ChannelWizardSession, error) {
	return domain.ChannelWizardSession{}, domain.ErrNotFound
}

func (c *stubIconChannelController) PollWizard(context.Context, string, string) (domain.ChannelWizardPollResult, error) {
	return domain.ChannelWizardPollResult{}, domain.ErrNotFound
}

func (c *stubIconChannelController) SecretKeys(string) []string { return nil }
func (c *stubIconChannelController) SetDefaultWebURL(string)    {}

func TestChannelPluginIconEndpointAndHeaders(t *testing.T) {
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

	ctrl := &stubIconChannelController{
		defaultSVG: []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><circle r="10"/></svg>`),
		variantSVG: map[string][]byte{
			"intl": []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><rect width="20" height="20"/></svg>`),
		},
	}
	auth := vault.NewAuthService(st.Auth())
	eng := engine.NewService(st, metrics)
	srv := server.New(server.Config{
		HubID:      "default",
		ListenAddr: "127.0.0.1:0",
		Channels:   ctrl,
	}, hubRoot, st, eng, auth, metrics, nil)
	defer srv.Close()

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	tok, err := auth.IssueAccessToken(ctx, domain.DefaultAuthScope(), "owner", []string{vault.ScopeAll}, 0)
	if err != nil {
		t.Fatalf("IssueAccessToken: %v", err)
	}

	doReq := func(method, path, bearer string, body []byte) *http.Response {
		t.Helper()
		var rdr io.Reader
		if body != nil {
			rdr = bytes.NewReader(body)
		}
		req, rErr := http.NewRequestWithContext(ctx, method, ts.URL+path, rdr)
		if rErr != nil {
			t.Fatalf("NewRequest: %v", rErr)
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, dErr := ts.Client().Do(req)
		if dErr != nil {
			t.Fatalf("Do %s %s: %v", method, path, dErr)
		}
		return resp
	}

	// Anonymous access is denied.
	anon := doReq(http.MethodGet, "/api/v1/channels/plugins/chatdemo/icon", "", nil)
	_ = anon.Body.Close()
	if anon.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous icon request expected 401, got %d", anon.StatusCode)
	}

	// Plugin descriptor publishes versioned icon_url.
	plugResp := doReq(http.MethodGet, "/api/v1/channels/plugins", tok, nil)
	defer func() { _ = plugResp.Body.Close() }()
	var plugins []struct {
		ID      string `json:"id"`
		IconURL string `json:"icon_url"`
	}
	if err := json.UnmarshalRead(plugResp.Body, &plugins); err != nil {
		t.Fatalf("decode plugins: %v", err)
	}
	if len(plugins) != 1 || !strings.HasPrefix(plugins[0].IconURL, "/api/v1/channels/plugins/chatdemo/icon?v=") {
		t.Fatalf("unexpected plugin icon_url: %+v", plugins)
	}

	// Fetching the icon returns SVG bytes isolated with sandbox CSP.
	iconResp := doReq(http.MethodGet, plugins[0].IconURL, tok, nil)
	iconBody, err := io.ReadAll(iconResp.Body)
	_ = iconResp.Body.Close()
	if err != nil {
		t.Fatalf("read icon body: %v", err)
	}
	if iconResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", iconResp.StatusCode)
	}
	if got := iconResp.Header.Get("Content-Type"); got != "image/svg+xml" {
		t.Fatalf("unexpected Content-Type: %q", got)
	}
	if got := iconResp.Header.Get("Content-Security-Policy"); !strings.Contains(got, "sandbox") || !strings.Contains(got, "default-src 'none'") {
		t.Fatalf("unexpected CSP header: %q", got)
	}
	if got := iconResp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("unexpected X-Content-Type-Options: %q", got)
	}
	if !bytes.Equal(iconBody, ctrl.defaultSVG) {
		t.Fatalf("unexpected icon bytes: %q", string(iconBody))
	}

	// Instance DTO resolves plugin-selected icon variant.
	createPayload := []byte(`{"plugin_id":"chatdemo","display_name":"Intl Bot","mode":"managed","config":{"brand":"intl"}}`)
	createResp := doReq(http.MethodPost, "/api/v1/channels/instances", tok, createPayload)
	defer func() { _ = createResp.Body.Close() }()
	if createResp.StatusCode != http.StatusCreated {
		t.Fatalf("create instance expected 201, got %d", createResp.StatusCode)
	}
	var created struct {
		Instance struct {
			IconURL string `json:"icon_url"`
		} `json:"instance"`
	}
	if err := json.UnmarshalRead(createResp.Body, &created); err != nil {
		t.Fatalf("decode created instance: %v", err)
	}
	if !strings.Contains(created.Instance.IconURL, "variant=intl") {
		t.Fatalf("expected variant=intl in instance icon_url, got %q", created.Instance.IconURL)
	}
	varResp := doReq(http.MethodGet, created.Instance.IconURL, tok, nil)
	varBody, err := io.ReadAll(varResp.Body)
	_ = varResp.Body.Close()
	if err != nil {
		t.Fatalf("read variant body: %v", err)
	}
	if !bytes.Equal(varBody, ctrl.variantSVG["intl"]) {
		t.Fatalf("unexpected variant icon bytes: %q", string(varBody))
	}

	// Unknown plugin returns 404; malformed variant returns 400.
	missing := doReq(http.MethodGet, "/api/v1/channels/plugins/unknown/icon", tok, nil)
	_ = missing.Body.Close()
	if missing.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown plugin icon expected 404, got %d", missing.StatusCode)
	}
	badVar := doReq(http.MethodGet, "/api/v1/channels/plugins/chatdemo/icon?variant=../etc", tok, nil)
	_ = badVar.Body.Close()
	if badVar.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid variant expected 400, got %d", badVar.StatusCode)
	}
}
