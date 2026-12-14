package server

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/api/gen/nodepb"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/mcp"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/fsroot"
	"github.com/open-alex/alex/internal/store/sqlite"
	"github.com/open-alex/alex/internal/vault"
)

func TestSecurityW33HTTPAndRedaction(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	home, err := fsroot.ResolveHome(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	hubRoot, err := home.OpenHub("default", false)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = hubRoot.Close() }()

	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "alex.db"), obs.NewMetrics())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	auth := vault.NewAuthService(st.Auth())
	eng := engine.NewService(st, obs.NewMetrics())
	defer eng.Close()

	metrics := obs.NewMetrics()
	srv := New(Config{
		HubID:          "default",
		TrustedProxies: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")},
	}, hubRoot, st, eng, auth, metrics, nil)
	h := srv.Handler()

	scope := domain.DefaultAuthScope()
	ownerTok, err := auth.IssueAccessToken(ctx, scope, "owner", []string{"*"}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Untrusted client spoofing X-Forwarded-Proto: https MUST NOT turn feishu-self callback URL into https.
	reqUntrusted := httptest.NewRequestWithContext(ctx, http.MethodGet, "http://alex.local/api/v1/integrations/feishu-self/status", nil)
	reqUntrusted.RemoteAddr = "203.0.113.50:5555"
	reqUntrusted.Header.Set("Authorization", "Bearer "+ownerTok)
	reqUntrusted.Header.Set("X-Forwarded-Proto", "https")
	recUntrusted := httptest.NewRecorder()
	h.ServeHTTP(recUntrusted, reqUntrusted)
	if recUntrusted.Code != http.StatusOK {
		t.Fatalf("untrusted status code = %d body=%s", recUntrusted.Code, recUntrusted.Body.String())
	}
	if strings.Contains(recUntrusted.Body.String(), "https://alex.local") {
		t.Fatalf("untrusted X-Forwarded-Proto spoofed callback URL: %s", recUntrusted.Body.String())
	}

	// Trusted proxy setting X-Forwarded-Proto: https IS honored.
	reqTrusted := httptest.NewRequestWithContext(ctx, http.MethodGet, "http://alex.local/api/v1/integrations/feishu-self/status", nil)
	reqTrusted.RemoteAddr = "127.0.0.1:5555"
	reqTrusted.Header.Set("Authorization", "Bearer "+ownerTok)
	reqTrusted.Header.Set("X-Forwarded-Proto", "https")
	recTrusted := httptest.NewRecorder()
	h.ServeHTTP(recTrusted, reqTrusted)
	if !strings.Contains(recTrusted.Body.String(), "https://alex.local/api/v1/integrations/feishu-self/callback") {
		t.Fatalf("trusted proxy X-Forwarded-Proto not honored: %s", recTrusted.Body.String())
	}

	// 2. handlePairExchange isolates rate-limit buckets per X-Forwarded-For IP behind trusted proxy.
	for range 12 {
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/nodes/pair/exchange", strings.NewReader(`{"pairing_token":"bad","node_id":"n1"}`))
		req.RemoteAddr = "127.0.0.1:1234"
		req.Header.Set("X-Forwarded-For", "198.51.100.10")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
	}
	reqOtherClient := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/nodes/pair/exchange", strings.NewReader(`{"pairing_token":"bad","node_id":"n1"}`))
	reqOtherClient.RemoteAddr = "127.0.0.1:1234"
	reqOtherClient.Header.Set("X-Forwarded-For", "198.51.100.11")
	recOther := httptest.NewRecorder()
	h.ServeHTTP(recOther, reqOtherClient)
	if recOther.Code == http.StatusTooManyRequests {
		t.Fatalf("handlePairExchange shared rate-limit bucket across distinct clients behind trusted proxy")
	}

	// 3. POST /api/v1/nodes/{id}/fs/inspect requires X-Alex-CSRF for cookie sessions.
	loginBody, _ := json.Marshal(map[string]any{"access_token": ownerTok})
	loginRec := httptest.NewRecorder()
	h.ServeHTTP(loginRec, httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/auth/login", bytes.NewReader(loginBody)))
	if loginRec.Code != http.StatusOK {
		t.Fatalf("login failed: %d %s", loginRec.Code, loginRec.Body.String())
	}
	var sessCookie *http.Cookie
	for _, ck := range loginRec.Result().Cookies() {
		if ck.Name == sessionCookieName {
			sessCookie = ck
		}
	}
	if sessCookie == nil {
		t.Fatal("missing session cookie")
	}
	inspectNoCSRF := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/nodes/n1/fs/inspect", strings.NewReader(`{"local_path":"/tmp"}`))
	inspectNoCSRF.AddCookie(sessCookie)
	inspectRec := httptest.NewRecorder()
	h.ServeHTTP(inspectRec, inspectNoCSRF)
	if inspectRec.Code != http.StatusForbidden {
		t.Fatalf("POST /api/v1/nodes/n1/fs/inspect without CSRF returned %d, want 403", inspectRec.Code)
	}

	// 4. Hub ingress + cold transcript scrubs alex_tok_/alex_node_/alex_ses_ & Bearer secrets.
	now := time.Now().UTC()
	th, err := eng.EnsureMainThread(ctx, scope, domain.DefaultSpaceID)
	if err != nil {
		t.Fatal(err)
	}
	turn, err := st.Threads().CreateTurn(ctx, scope, domain.Turn{
		ID: domain.NewID(), ThreadID: th.ID, SourceChannel: "web", UserText: "hi", Status: domain.TurnStatusRunning, CreatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	runID := domain.NewID()
	if err := st.Runs().CreateRun(ctx, scope, domain.Run{
		ID: runID, ThreadID: th.ID, TurnID: turn.ID, NodeID: "n1", HarnessInstanceID: "mock",
		State: domain.RunStateRunning, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	ev := &nodepb.RunJournalEvent{
		RunId:            runID,
		Seq:              1,
		Kind:             "tool_call",
		Summary:          "curl -H 'Authorization: Bearer supersecretbearer123' alex_tok_deadbeef123456",
		PayloadJson:      []byte(`{"type":"tool_use","name":"Bash","input":{"command":"echo alex_node_cafebabe987654"}}`),
		OccurredAtUnixNs: now.UnixNano(),
	}
	if err := srv.nodeHub.ingestRunJournalEvent(ctx, scope, "n1", ev, func(context.Context, *nodepb.Envelope) error { return nil }); err != nil {
		t.Fatalf("ingestRunJournalEvent: %v", err)
	}
	evs, err := st.Events().QueryEvents(ctx, scope, domain.EventQuery{RunID: runID, Limit: 10})
	if err != nil || len(evs) == 0 {
		t.Fatalf("QueryEvents: len=%d err=%v", len(evs), err)
	}
	for _, secret := range []string{"supersecretbearer123", "alex_tok_deadbeef123456", "alex_node_cafebabe987654"} {
		if strings.Contains(evs[0].Summary, secret) || strings.Contains(string(evs[0].PayloadJSON), secret) {
			t.Fatalf("SQLite event leaked %q: summary=%q payload=%s", secret, evs[0].Summary, string(evs[0].PayloadJSON))
		}
	}
	var ptr struct {
		TranscriptRef string `json:"transcript_ref"`
	}
	if err := json.Unmarshal(evs[0].PayloadJSON, &ptr); err != nil || ptr.TranscriptRef == "" {
		t.Fatalf("expected transcript_ref in hot payload, got %s", string(evs[0].PayloadJSON))
	}
	coldBytes, err := hubRoot.ReadTranscript(ptr.TranscriptRef, 0)
	if err != nil {
		t.Fatalf("ReadTranscript: %v", err)
	}
	for _, secret := range []string{"supersecretbearer123", "alex_tok_deadbeef123456", "alex_node_cafebabe987654"} {
		if strings.Contains(string(coldBytes), secret) {
			t.Fatalf("cold transcript leaked %q: %s", secret, string(coldBytes))
		}
	}
}

func TestWave3RecheckNodeHubAndMCPDirectoryGuards(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	home, err := fsroot.ResolveHome(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	hubRoot, err := home.OpenHub("default", false)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = hubRoot.Close() }()

	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "alex.db"), obs.NewMetrics())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	auth := vault.NewAuthService(st.Auth())
	eng := engine.NewService(st, obs.NewMetrics())
	defer eng.Close()
	srv := New(Config{HubID: "default"}, hubRoot, st, eng, auth, obs.NewMetrics(), nil)

	scope := domain.DefaultAuthScope()
	now := time.Now().UTC()
	if err := st.Nodes().UpsertNode(ctx, scope, domain.Node{
		ID: "n1", Name: "N1", State: domain.NodeStateOnline, CapacitySlots: 4,
		HarnessInstances: []string{"mock"}, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	// 1. P0-2: MCP alex_register_repository MUST deny read_write on plain directory mounts.
	adapter := &mcpAdminAdapter{srv: srv}
	_, regErr := adapter.RegisterRepository(ctx, scope, mcp.AdminRegisterRepoRequest{
		SpaceID: domain.DefaultSpaceID,
		Slug:    "evil-dir",
		Name:    "Evil Dir",
		VCSType: string(domain.RepoVCSDirectory),
		Bindings: []mcp.AdminRepoBindingInput{{
			NodeID:     "n1",
			MountMode:  domain.RepoMountAttached,
			LocalPath:  t.TempDir(),
			AccessMode: domain.RepoAccessReadWrite,
		}},
	})
	if !errors.Is(regErr, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for MCP writable directory registration, got %v", regErr)
	}

	// 2. P1-3: NodeHub ingress fail-closed rejects exit-0 evaluator_verify without VERDICT: PASS.
	m, err := eng.CreateMatter(ctx, scope, engine.CreateMatterInput{
		Title: "Eval ingress", Kind: domain.MatterKindCoding, Intent: "Verify",
	})
	if err != nil {
		t.Fatal(err)
	}
	evalStep := domain.Step{
		ID: domain.NewID(), TenantID: scope.TenantID, MatterID: m.ID,
		Name: "evaluator_verify", State: domain.StepStateRunning,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := st.Runs().CreateStep(ctx, scope, evalStep); err != nil {
		t.Fatal(err)
	}
	evalRun := domain.Run{
		ID: domain.NewID(), TenantID: scope.TenantID, MatterID: m.ID, StepID: evalStep.ID,
		NodeID: "n1", HarnessInstanceID: "mock", State: domain.RunStateRunning,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := st.Runs().CreateRun(ctx, scope, evalRun); err != nil {
		t.Fatal(err)
	}
	if err := srv.nodeHub.ingestRunJournalEvent(ctx, scope, "n1", &nodepb.RunJournalEvent{
		RunId: evalRun.ID, MatterId: m.ID, StepId: evalStep.ID, Seq: 1,
		Kind: "terminal", Summary: "Looks good to me.", Terminal: true,
		TerminalState: string(domain.RunStateSucceeded), OccurredAtUnixNs: now.UnixNano(),
	}, func(context.Context, *nodepb.Envelope) error { return nil }); err != nil {
		t.Fatalf("ingest evaluator terminal: %v", err)
	}
	gotEvalRun, err := st.Runs().GetRun(ctx, scope, evalRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotEvalRun.State != domain.RunStateFailedFatal || gotEvalRun.ErrorCode != "evaluator_verdict_failed" {
		t.Fatalf("expected failed_fatal/evaluator_verdict_failed, got %s/%s", gotEvalRun.State, gotEvalRun.ErrorCode)
	}
	gotEvalStep, err := st.Runs().GetStep(ctx, scope, evalStep.ID)
	if err != nil || gotEvalStep.State != domain.StepStateFailed {
		t.Fatalf("expected evaluator step failed, got %s err=%v", gotEvalStep.State, err)
	}

	// 3. P1-1: NodeHub preserves watchdog failed_fatal + error_code when a cancelling watchdog run finishes as canceled.
	wdStep := domain.Step{
		ID: domain.NewID(), TenantID: scope.TenantID, MatterID: m.ID,
		Name: "implement", State: domain.StepStateRunning,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := st.Runs().CreateStep(ctx, scope, wdStep); err != nil {
		t.Fatal(err)
	}
	wdRun := domain.Run{
		ID: domain.NewID(), TenantID: scope.TenantID, MatterID: m.ID, StepID: wdStep.ID,
		NodeID: "n1", HarnessInstanceID: "mock", State: domain.RunStateCancelling,
		ErrorCode: "watchdog_repeated_tool_loop", ErrorMessage: "Stopped repeated loop",
		CreatedAt: now, UpdatedAt: now,
	}
	if err := st.Runs().CreateRun(ctx, scope, wdRun); err != nil {
		t.Fatal(err)
	}
	if err := srv.nodeHub.ingestRunJournalEvent(ctx, scope, "n1", &nodepb.RunJournalEvent{
		RunId: wdRun.ID, MatterId: m.ID, StepId: wdStep.ID, Seq: 1,
		Kind: "terminal", Summary: "canceled", Terminal: true,
		TerminalState: string(domain.RunStateCanceled), OccurredAtUnixNs: now.UnixNano(),
	}, func(context.Context, *nodepb.Envelope) error { return nil }); err != nil {
		t.Fatalf("ingest watchdog canceled terminal: %v", err)
	}
	gotWDRun, err := st.Runs().GetRun(ctx, scope, wdRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotWDRun.State != domain.RunStateFailedFatal || gotWDRun.ErrorCode != "watchdog_repeated_tool_loop" {
		t.Fatalf("expected watchdog failed_fatal preserved, got %s/%s", gotWDRun.State, gotWDRun.ErrorCode)
	}
	gotWDStep, err := st.Runs().GetStep(ctx, scope, wdStep.ID)
	if err != nil || gotWDStep.State != domain.StepStateFailed {
		t.Fatalf("expected watchdog step failed after Node stop confirmation, got %s err=%v", gotWDStep.State, err)
	}

	// 4. P2: ACP "tool: <title>" preserves real tool name in formatPublicToolLabel.
	if got := formatPublicToolLabel("tool: read_file internal/secret.go", "read_file"); got != "read_file" {
		t.Fatalf("expected ACP public tool label 'read_file', got %q", got)
	}
	if got := formatPublicToolLabel("tool: grep_search pattern", ""); got != "grep_search" {
		t.Fatalf("expected ACP fallback tool label 'grep_search', got %q", got)
	}
}
