package server_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/server"
	"github.com/open-alex/alex/internal/store/fsroot"
	"github.com/open-alex/alex/internal/store/sqlite"
	"github.com/open-alex/alex/internal/vault"
)

type bearerRT struct {
	base  http.RoundTripper
	token string
}

func (b bearerRT) RoundTrip(r *http.Request) (*http.Response, error) {
	req := r.Clone(r.Context())
	req.Header.Set("Authorization", "Bearer "+b.token)
	return b.base.RoundTrip(req)
}

func TestRunMCPCapabilityPersistsAcrossServerRestartAndFailsClosed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	scope := domain.DefaultAuthScope()
	homeDir := t.TempDir()
	home, err := fsroot.ResolveHome(homeDir)
	if err != nil {
		t.Fatalf("ResolveHome: %v", err)
	}
	hubRoot, err := home.OpenHub("default", true)
	if err != nil {
		t.Fatalf("OpenHub: %v", err)
	}
	t.Cleanup(func() { _ = hubRoot.Close() })

	dbPath := filepath.Join(homeDir, "hubs", "default", "db", "alex.db")
	st, err := sqlite.Open(ctx, dbPath, obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	auth := vault.NewAuthService(st.Auth())

	issued, err := auth.CreateRunAccessToken(ctx, scope, domain.RunMCPCapability{
		RunID:                  "run-persist-1",
		SpaceID:                domain.SeedDefaultSpaceID,
		Visibility:             domain.VisibilitySpace,
		AllowedToolsRestricted: true,
		AllowedTools:           []string{"alex_context_search"},
	}, time.Hour)
	if err != nil {
		t.Fatalf("CreateRunAccessToken: %v", err)
	}
	legacyTok, err := auth.IssueAccessToken(ctx, scope, "run-mcp:legacy-no-cap", []string{vault.ScopeMCPPrivate}, time.Hour)
	if err != nil {
		t.Fatalf("IssueAccessToken legacy: %v", err)
	}

	// Construct a brand-new Server instance (simulating Hub restart with zero in-memory token map).
	metrics := obs.NewMetrics()
	tracer := obs.NewLocalTracer(128)
	eng := engine.NewService(st, metrics)
	srv := server.New(server.Config{HubID: "default", ListenAddr: "127.0.0.1:0"}, hubRoot, st, eng, auth, metrics, tracer)
	t.Cleanup(srv.Close)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	// 1. Legacy run-mcp:* token lacking persisted capability MUST fail closed with 401.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/mcp", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+legacyTok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("legacy mcp request: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for legacy run token missing capability, got %d", resp.StatusCode)
	}

	// 2. Persisted run token preserves AllowedTools restriction after restart.
	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "restart-check", Version: "1.0.0"}, nil)
	sess, err := client.Connect(ctx, &sdkmcp.StreamableClientTransport{
		Endpoint:             ts.URL + "/mcp",
		DisableStandaloneSSE: true,
		HTTPClient:           &http.Client{Transport: bearerRT{base: http.DefaultTransport, token: issued.Token}},
	}, nil)
	if err != nil {
		t.Fatalf("connect persisted run MCP: %v", err)
	}
	tools, err := sess.ListTools(ctx, &sdkmcp.ListToolsParams{})
	_ = sess.Close()
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(tools.Tools) != 1 || tools.Tools[0].Name != "alex_context_search" {
		t.Fatalf("expected persisted single allowed tool alex_context_search, got %+v", tools.Tools)
	}

	// 2b. Fail-closed ToolProfile: unrestricted run token whose Run record is absent MUST NOT expose alex_admin_* tools.
	unrestrictedNoRun, err := auth.CreateRunAccessToken(ctx, scope, domain.RunMCPCapability{
		RunID:      "run-missing-in-db",
		SpaceID:    domain.SeedDefaultSpaceID,
		Visibility: domain.VisibilityPrivate,
	}, time.Hour)
	if err != nil {
		t.Fatalf("CreateRunAccessToken unrestricted: %v", err)
	}
	sessNoRun, err := client.Connect(ctx, &sdkmcp.StreamableClientTransport{
		Endpoint:             ts.URL + "/mcp",
		DisableStandaloneSSE: true,
		HTTPClient:           &http.Client{Transport: bearerRT{base: http.DefaultTransport, token: unrestrictedNoRun.Token}},
	}, nil)
	if err != nil {
		t.Fatalf("connect unrestricted missing-run MCP: %v", err)
	}
	noRunTools, err := sessNoRun.ListTools(ctx, &sdkmcp.ListToolsParams{})
	_ = sessNoRun.Close()
	if err != nil {
		t.Fatalf("ListTools missing-run: %v", err)
	}
	for _, tl := range noRunTools.Tools {
		if strings.HasPrefix(tl.Name, "alex_admin_") {
			t.Fatalf("fail-closed violation: missing run record exposed admin tool %q", tl.Name)
		}
	}

	// 3. Revoking by run_id immediately invalidates the run token.
	n, err := st.Auth().RevokeAccessTokenByRunID(ctx, scope, "run-persist-1", time.Now().UTC())
	if err != nil || n != 1 {
		t.Fatalf("RevokeAccessTokenByRunID got n=%d err=%v", n, err)
	}
	req2, _ := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/mcp", strings.NewReader(`{}`))
	req2.Header.Set("Authorization", "Bearer "+issued.Token)
	req2.Header.Set("Content-Type", "application/json")
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatalf("revoked mcp request: %v", err)
	}
	_ = resp2.Body.Close()
	if resp2.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 after RevokeAccessTokenByRunID, got %d", resp2.StatusCode)
	}
}
