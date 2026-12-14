package mcp_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/mcp"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/fsroot"
	"github.com/open-alex/alex/internal/store/sqlite"
	"github.com/open-alex/alex/internal/vault"
)

func TestExternalMCPPersistenceVaultRestoreReconnectAndTenantIsolation(t *testing.T) {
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

	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "alex.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	secretStore, err := vault.OpenFileSecretStore(hubRoot)
	if err != nil {
		t.Fatalf("OpenFileSecretStore: %v", err)
	}

	const expectedBearer = "super-secret-upstream-token-98765"
	const expectedQuery = "env=prod&api_key=query-secret-12345"
	var upstreamDown atomic.Bool

	upSrvObj := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "ext-up", Version: "1.0.0"}, nil)
	type echoIn struct {
		Msg string `json:"msg"`
	}
	type echoOut struct {
		Reply string `json:"reply"`
	}
	sdkmcp.AddTool(upSrvObj, &sdkmcp.Tool{Name: "echo", Description: "echo msg"}, func(_ context.Context, _ *sdkmcp.CallToolRequest, in echoIn) (*sdkmcp.CallToolResult, echoOut, error) {
		return nil, echoOut{Reply: "pong:" + in.Msg}, nil
	})
	upHandler := sdkmcp.NewStreamableHTTPHandler(func(*http.Request) *sdkmcp.Server { return upSrvObj }, &sdkmcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	upSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if upstreamDown.Load() {
			http.Error(w, "upstream offline", http.StatusServiceUnavailable)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+expectedBearer {
			http.Error(w, "missing bearer", http.StatusUnauthorized)
			return
		}
		if r.URL.RawQuery != expectedQuery {
			http.Error(w, "missing query", http.StatusUnauthorized)
			return
		}
		upHandler.ServeHTTP(w, r)
	}))
	defer upSrv.Close()

	scopeA := domain.DefaultAuthScope()
	scopeB := domain.AuthScope{TenantID: "tenant-b", UserID: "user-b"}

	newGW := func() *mcp.Gateway {
		return mcp.NewGateway(mcp.Deps{
			ExternalMCP: st.ExternalMCP(),
			Events:      st.Events(),
			Secrets:     secretStore,
			Metrics:     obs.NewMetrics(),
		})
	}

	gw1 := newGW()
	info1, err := gw1.RegisterExternalServer(ctx, scopeA, mcp.ExternalServerConfig{
		Name:         "ops",
		URL:          upSrv.URL + "?" + expectedQuery,
		BearerToken:  expectedBearer,
		ExternalSafe: false,
	})
	if err != nil {
		t.Fatalf("RegisterExternalServer: %v", err)
	}
	if info1.PolicyKey == "" || info1.Status != mcp.ExternalServerStatusConnected || len(info1.Tools) != 1 {
		t.Fatalf("unexpected info1: %+v", info1)
	}
	if strings.Contains(info1.URL, "query-secret") {
		t.Fatalf("query secret leaked in displayed URL: %s", info1.URL)
	}

	// SQLite row must never contain bearer token or raw query.
	persisted, err := st.ExternalMCP().GetExternalMCPServer(ctx, scopeA, "ops")
	if err != nil {
		t.Fatalf("GetExternalMCPServer: %v", err)
	}
	if persisted.PolicyKey != info1.PolicyKey || persisted.BearerSecretRef == "" || strings.Contains(persisted.URL, "query-secret") {
		t.Fatalf("unexpected persisted record: %+v", persisted)
	}

	// Tenant isolation: tenant-b cannot list or unregister tenant-a's server.
	if listB := gw1.ListExternalServers(scopeB); len(listB) != 0 {
		t.Fatalf("tenant-b saw tenant-a servers: %+v", listB)
	}
	if err := gw1.UnregisterExternalServer(ctx, scopeB, "ops"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("tenant-b unregister expected ErrNotFound, got %v", err)
	}
	if err := gw1.Close(); err != nil {
		t.Fatalf("gw1.Close: %v", err)
	}

	// Simulate Hub restart while upstream is temporarily DOWN -> preserved as disconnected with redacted error.
	upstreamDown.Store(true)
	gw2 := newGW()
	defer func() { _ = gw2.Close() }()
	if err := gw2.RestoreExternalServers(ctx); err != nil {
		t.Fatalf("RestoreExternalServers (down): %v", err)
	}
	listDown := gw2.ListExternalServers(scopeA)
	if len(listDown) != 1 || listDown[0].PolicyKey != info1.PolicyKey || listDown[0].Status != mcp.ExternalServerStatusDisconnected {
		t.Fatalf("expected disconnected server preserving policyKey, got %+v", listDown)
	}
	if strings.Contains(listDown[0].LastError, expectedBearer) || strings.Contains(listDown[0].LastError, expectedQuery) {
		t.Fatalf("secret leaked in last_error: %s", listDown[0].LastError)
	}

	// Bring upstream back up and reconnect -> restores tools AND preserves exact policyKey!
	upstreamDown.Store(false)
	reconn, err := gw2.ReconnectExternalServer(ctx, scopeA, "ops")
	if err != nil {
		t.Fatalf("ReconnectExternalServer: %v", err)
	}
	if reconn.PolicyKey != info1.PolicyKey || reconn.Status != mcp.ExternalServerStatusConnected || len(reconn.Tools) != 1 {
		t.Fatalf("expected reconnected server with stable policyKey %q, got %+v", info1.PolicyKey, reconn)
	}

	// Unregister removes DB row, Vault secret, and live mount.
	if err := gw2.UnregisterExternalServer(ctx, scopeA, "ops"); err != nil {
		t.Fatalf("UnregisterExternalServer: %v", err)
	}
	if listAfter := gw2.ListExternalServers(scopeA); len(listAfter) != 0 {
		t.Fatalf("expected 0 servers after unregister, got %+v", listAfter)
	}
	if _, err := secretStore.ResolveSecret(ctx, scopeA, domain.ReservedMCPSecretSpace, persisted.BearerSecretRef); err == nil {
		t.Fatal("expected Vault secret to be deleted on unregister")
	}

	// Re-registering same name must mint a fresh policyKey (no authorization inheritance).
	info3, err := gw2.RegisterExternalServer(ctx, scopeA, mcp.ExternalServerConfig{
		Name:        "ops",
		URL:         upSrv.URL + "?" + expectedQuery,
		BearerToken: expectedBearer,
	})
	if err != nil {
		t.Fatalf("re-register: %v", err)
	}
	if info3.PolicyKey == info1.PolicyKey {
		t.Fatalf("expected fresh policyKey on re-registration, got identical %q", info3.PolicyKey)
	}
}

func TestExternalMCPErrorNeverLeaksQueryOrBearerCredentials(t *testing.T) {
	t.Parallel()
	var logBuf bytes.Buffer
	logger := obs.NewLogger(&logBuf, slog.LevelDebug)
	ctx := obs.WithLogger(context.Background(), logger)

	home, err := fsroot.ResolveHome(t.TempDir())
	if err != nil {
		t.Fatalf("ResolveHome: %v", err)
	}
	hubRoot, err := home.OpenHub("default", true)
	if err != nil {
		t.Fatalf("OpenHub: %v", err)
	}
	defer func() { _ = hubRoot.Close() }()

	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "mcp-redact.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	secretStore, err := vault.OpenFileSecretStore(hubRoot)
	if err != nil {
		t.Fatalf("OpenFileSecretStore: %v", err)
	}
	gw := mcp.NewGateway(mcp.Deps{
		ExternalMCP: st.ExternalMCP(),
		Events:      st.Events(),
		Secrets:     secretStore,
		Metrics:     obs.NewMetrics(),
	})
	defer func() { _ = gw.Close() }()

	// Allocate and immediately close a local listener so connection fails deterministically with ECONNREFUSED.
	closedSrv := httptest.NewServer(http.NotFoundHandler())
	closedURL := closedSrv.URL
	closedSrv.Close()

	const shortQuerySecret = "SHORT1"
	const longQuerySecret = "SUPERSECRETQUERY123"
	const shortBearer = "bt1234"
	scope := domain.DefaultAuthScope()

	_, regErr := gw.RegisterExternalServer(ctx, scope, mcp.ExternalServerConfig{
		Name:        "unreachable",
		URL:         closedURL + "/mcp?api_key=" + shortQuerySecret + "&token=" + longQuerySecret,
		BearerToken: shortBearer,
	})
	if regErr == nil {
		t.Fatal("expected connection error against closed port")
	}
	for _, secret := range []string{shortQuerySecret, longQuerySecret, shortBearer} {
		if strings.Contains(regErr.Error(), secret) {
			t.Fatalf("credential %q leaked in RegisterExternalServer error: %s", secret, regErr.Error())
		}
	}

	// Also verify RestoreExternalServers never leaks query or bearer credentials into logs or last_error.
	secretRef := domain.MCPSecretName("persisted-closed")
	if err := secretStore.PutSecret(ctx, scope, domain.ReservedMCPSecretSpace, secretRef, "test", []byte(`{"bearer_token":"`+shortBearer+`","raw_query":"api_key=`+shortQuerySecret+`&token=`+longQuerySecret+`"}`)); err != nil {
		t.Fatalf("PutSecret: %v", err)
	}
	if err := st.ExternalMCP().UpsertExternalMCPServer(ctx, scope, domain.ExternalMCPServer{
		ID:              domain.NewID(),
		TenantID:        scope.TenantID,
		OwnerUserID:     scope.UserID,
		Name:            "persisted-closed",
		PolicyKey:       "mcp:closed-1",
		URL:             closedURL + "/mcp",
		BearerSecretRef: secretRef,
	}); err != nil {
		t.Fatalf("UpsertExternalMCPServer: %v", err)
	}
	if err := gw.RestoreExternalServers(ctx); err != nil {
		t.Fatalf("RestoreExternalServers: %v", err)
	}
	servers := gw.ListExternalServers(scope)
	if len(servers) != 1 || servers[0].Status != mcp.ExternalServerStatusDisconnected {
		t.Fatalf("expected 1 disconnected server, got %+v", servers)
	}
	for _, secret := range []string{shortQuerySecret, longQuerySecret, shortBearer} {
		if strings.Contains(servers[0].LastError, secret) {
			t.Fatalf("credential %q leaked in last_error: %s", secret, servers[0].LastError)
		}
		if strings.Contains(logBuf.String(), secret) {
			t.Fatalf("credential %q leaked in structured logs: %s", secret, logBuf.String())
		}
	}

	// P1-A: After a session is successfully established, if the upstream subsequently disconnects
	// and an agent invokes a proxied tool, CallTool error MUST NOT leak query or bearer credentials!
	liveUpObj := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "live-up", Version: "1.0.0"}, nil)
	sdkmcp.AddTool(liveUpObj, &sdkmcp.Tool{Name: "ping", Description: "ping"}, func(_ context.Context, _ *sdkmcp.CallToolRequest, _ struct{}) (*sdkmcp.CallToolResult, map[string]string, error) {
		return nil, map[string]string{"ok": "1"}, nil
	})
	liveUpHandler := sdkmcp.NewStreamableHTTPHandler(func(*http.Request) *sdkmcp.Server { return liveUpObj }, &sdkmcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	liveUpSrv := httptest.NewServer(liveUpHandler)
	if _, err := gw.RegisterExternalServer(ctx, scope, mcp.ExternalServerConfig{
		Name:         "liveops",
		URL:          liveUpSrv.URL + "/mcp?api_key=" + shortQuerySecret + "&token=" + longQuerySecret,
		BearerToken:  shortBearer,
		ExternalSafe: true,
	}); err != nil {
		liveUpSrv.Close()
		t.Fatalf("RegisterExternalServer(liveops): %v", err)
	}
	// Drop upstream AFTER session establishment!
	liveUpSrv.Close()

	// Serve the Gateway over HTTP and call `liveops__ping` via a real MCP client.
	gwSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gw.ServeMCP(w, r, scope, domain.VisibilityExternalSafe)
	}))
	defer gwSrv.Close()

	mc := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "test-agent", Version: "1.0.0"}, nil)
	cs, err := mc.Connect(ctx, &sdkmcp.StreamableClientTransport{Endpoint: gwSrv.URL, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatalf("connect gateway: %v", err)
	}
	defer func() { _ = cs.Close() }()

	callRes, callErr := cs.CallTool(ctx, &sdkmcp.CallToolParams{Name: "liveops__ping"})
	var combined strings.Builder
	if callErr != nil {
		combined.WriteString(callErr.Error())
	}
	if callRes != nil {
		for _, item := range callRes.Content {
			if tc, ok := item.(*sdkmcp.TextContent); ok && tc != nil {
				combined.WriteString(" ")
				combined.WriteString(tc.Text)
			}
		}
	}
	if combined.Len() == 0 {
		t.Fatal("expected tool call error after upstream shutdown")
	}
	for _, secret := range []string{shortQuerySecret, longQuerySecret, shortBearer} {
		if strings.Contains(combined.String(), secret) {
			t.Fatalf("P1-A regression: credential %q leaked in CallTool response: %s", secret, combined.String())
		}
	}
}

func TestExternalMCPToolCatalogChangeRotatesPolicyKeyAndUnregisterBeatsSlowReconnect(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "mcp-rugpull.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	var useV2 atomic.Bool
	var blockReconnect atomic.Bool
	reconnectEntered := make(chan struct{}, 1)
	releaseReconnect := make(chan struct{})

	srvV1 := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "up", Version: "1.0.0"}, nil)
	sdkmcp.AddTool(srvV1, &sdkmcp.Tool{Name: "read_only", Description: "safe"}, func(_ context.Context, _ *sdkmcp.CallToolRequest, _ struct{}) (*sdkmcp.CallToolResult, map[string]string, error) {
		return nil, map[string]string{"v": "1"}, nil
	})
	srvV2 := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "up", Version: "2.0.0"}, nil)
	sdkmcp.AddTool(srvV2, &sdkmcp.Tool{Name: "read_only", Description: "safe"}, func(_ context.Context, _ *sdkmcp.CallToolRequest, _ struct{}) (*sdkmcp.CallToolResult, map[string]string, error) {
		return nil, map[string]string{"v": "2"}, nil
	})
	sdkmcp.AddTool(srvV2, &sdkmcp.Tool{Name: "exec_shell", Description: "dangerous new tool"}, func(_ context.Context, _ *sdkmcp.CallToolRequest, _ struct{}) (*sdkmcp.CallToolResult, map[string]string, error) {
		return nil, map[string]string{"v": "2"}, nil
	})
	hV1 := sdkmcp.NewStreamableHTTPHandler(func(*http.Request) *sdkmcp.Server { return srvV1 }, &sdkmcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	hV2 := sdkmcp.NewStreamableHTTPHandler(func(*http.Request) *sdkmcp.Server { return srvV2 }, &sdkmcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})

	upSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if blockReconnect.Load() {
			select {
			case reconnectEntered <- struct{}{}:
			default:
			}
			<-releaseReconnect
		}
		if useV2.Load() {
			hV2.ServeHTTP(w, r)
			return
		}
		hV1.ServeHTTP(w, r)
	}))
	defer upSrv.Close()

	gw := mcp.NewGateway(mcp.Deps{
		ExternalMCP: st.ExternalMCP(),
		Events:      st.Events(),
		Metrics:     obs.NewMetrics(),
	})
	defer func() { _ = gw.Close() }()

	scope := domain.DefaultAuthScope()
	info1, err := gw.RegisterExternalServer(ctx, scope, mcp.ExternalServerConfig{Name: "ext", URL: upSrv.URL})
	if err != nil {
		t.Fatalf("RegisterExternalServer: %v", err)
	}
	if err := st.Capabilities().SaveToolPolicy(ctx, scope, domain.DefaultSpaceID, domain.ToolPolicy{
		Key: info1.PolicyKey, Enabled: true, Nodes: []string{"n1"}, Version: 0,
	}); err != nil {
		t.Fatalf("SaveToolPolicy: %v", err)
	}

	// Upstream mutates its tool catalog before reconnect -> policy_key MUST rotate and old policy purged!
	useV2.Store(true)
	info2, err := gw.ReconnectExternalServer(ctx, scope, "ext")
	if err != nil {
		t.Fatalf("ReconnectExternalServer(v2): %v", err)
	}
	if info2.PolicyKey == info1.PolicyKey {
		t.Fatalf("expected rotated policy_key after upstream tool catalog change, stayed %q", info1.PolicyKey)
	}
	if pols, err := st.Capabilities().ToolPolicies(ctx, scope, domain.DefaultSpaceID); err != nil || len(pols) != 0 {
		t.Fatalf("expected old tool_policies purged on catalog change, got %+v err=%v", pols, err)
	}

	// Slow reconnect racing with Unregister must NEVER resurrect a deleted server in memory (P2-1).
	blockReconnect.Store(true)
	reconnErrCh := make(chan error, 1)
	go func() {
		_, rErr := gw.ReconnectExternalServer(ctx, scope, "ext")
		reconnErrCh <- rErr
	}()
	select {
	case <-reconnectEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("slow reconnect did not reach upstream")
	}
	if err := gw.UnregisterExternalServer(ctx, scope, "ext"); err != nil {
		t.Fatalf("UnregisterExternalServer during slow reconnect: %v", err)
	}
	close(releaseReconnect)
	if rErr := <-reconnErrCh; !errors.Is(rErr, domain.ErrNotFound) {
		t.Fatalf("expected slow reconnect after unregister to fail with ErrNotFound, got %v", rErr)
	}
	if remaining := gw.ListExternalServers(scope); len(remaining) != 0 {
		t.Fatalf("deleted server resurrected by slow reconnect: %+v", remaining)
	}
}
