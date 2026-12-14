package server

import (
	"bufio"
	"context"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/open-alex/alex/api/gen/nodepb"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/fsroot"
	"github.com/open-alex/alex/internal/store/sqlite"
	"github.com/open-alex/alex/internal/vault"
)

func gatherMetricValue(t *testing.T, m *obs.Metrics, name string) float64 {
	t.Helper()
	fams, err := m.Registry.Gather()
	if err != nil {
		t.Fatalf("Gather metrics: %v", err)
	}
	for _, fam := range fams {
		if fam.GetName() != name || len(fam.GetMetric()) == 0 {
			continue
		}
		met := fam.GetMetric()[0]
		if met.Counter != nil {
			return met.Counter.GetValue()
		}
		if met.Gauge != nil {
			return met.Gauge.GetValue()
		}
	}
	return 0
}

func TestSSESlowConsumerEmitsResyncAndIncrementsMetric(t *testing.T) {
	t.Parallel()
	metrics := obs.NewMetrics()
	b := newSSEBroker(metrics)
	defer b.CloseAll()

	sub, unsub := b.subscribe("default", "sess-slow", "tok-1", "")
	defer unsub()

	// Fill the 256-slot buffer plus 10 overflow frames without reading.
	for i := range 266 {
		b.Publish("default", "run.progress", map[string]int{"seq": i})
	}
	if got := gatherMetricValue(t, metrics, "alex_sse_dropped_events_total"); got != 10 {
		t.Fatalf("SSEDroppedEvents metric = %v, want 10", got)
	}
	select {
	case <-sub.resyncCh:
	default:
		t.Fatal("expected resyncCh signaled on buffer overflow")
	}
	if dropped := b.takeDropped(sub); dropped != 10 {
		t.Fatalf("takeDropped = %d, want 10", dropped)
	}
	if droppedAgain := b.takeDropped(sub); droppedAgain != 0 {
		t.Fatalf("second takeDropped = %d, want 0", droppedAgain)
	}
}

func TestSSESlowConsumerHTTPStreamReceivesSystemResync(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "sse-resync.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	metrics := obs.NewMetrics()
	auth := vault.NewAuthService(st.Auth())
	eng := engine.NewService(st, metrics)
	srv := New(Config{HubID: "test"}, nil, st, eng, auth, metrics, obs.NewLocalTracer(32))
	defer srv.Close()

	tok, err := auth.IssueAccessToken(ctx, domain.DefaultAuthScope(), "sse-owner", []string{vault.ScopeAPIFull}, time.Hour)
	if err != nil {
		t.Fatalf("IssueAccessToken: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, ts.URL+"/api/v1/events/stream", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Do SSE: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	// Wait until subscriber is registered, then publish large frames until the 256-slot buffer
	// overflows (saturating the loopback TCP buffer while this client hasn't started reading yet).
	deadline := time.Now().Add(2 * time.Second)
	for gatherMetricValue(t, metrics, "alex_sse_clients_active") < 1 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	pad := strings.Repeat("x", 8*1024)
	for i := 0; i < 2000 && gatherMetricValue(t, metrics, "alex_sse_dropped_events_total") == 0; i++ {
		srv.broker.Publish(domain.DefaultTenantID, "run.progress", map[string]any{"i": i, "pad": pad})
	}
	if gatherMetricValue(t, metrics, "alex_sse_dropped_events_total") == 0 {
		t.Fatal("failed to trigger SSE buffer overflow")
	}

	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64*1024), 256*1024)
	foundResync := false
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var env struct {
			Event string `json:"event"`
			Data  struct {
				Reason  string `json:"reason"`
				Dropped int64  `json:"dropped"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &env); err == nil && env.Event == "system.resync" {
			if env.Data.Reason != "buffer_overflow" || env.Data.Dropped <= 0 {
				t.Fatalf("unexpected resync payload: %+v", env)
			}
			foundResync = true
			break
		}
	}
	if !foundResync {
		t.Fatal("expected SSE stream to receive system.resync frame after buffer overflow")
	}
}

func TestExternalMCPHTTPDeleteAndReconnectRoutes(t *testing.T) {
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

	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "mcp-http.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	metrics := obs.NewMetrics()
	auth := vault.NewAuthService(st.Auth())
	eng := engine.NewService(st, metrics)
	srv := New(Config{HubID: "test"}, hubRoot, st, eng, auth, metrics, obs.NewLocalTracer(32))
	defer srv.Close()

	tok, err := auth.IssueAccessToken(ctx, domain.DefaultAuthScope(), "owner", []string{vault.ScopeAPIFull}, time.Hour)
	if err != nil {
		t.Fatalf("IssueAccessToken: %v", err)
	}

	upSrvObj := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "up", Version: "1.0.0"}, nil)
	sdkmcp.AddTool(upSrvObj, &sdkmcp.Tool{Name: "ping", Description: "ping"}, func(_ context.Context, _ *sdkmcp.CallToolRequest, _ struct{}) (*sdkmcp.CallToolResult, map[string]string, error) {
		return nil, map[string]string{"ok": "true"}, nil
	})
	upHandler := sdkmcp.NewStreamableHTTPHandler(func(*http.Request) *sdkmcp.Server { return upSrvObj }, &sdkmcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	upSrv := httptest.NewServer(upHandler)
	defer upSrv.Close()

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	doJSON := func(method, path string, body string) *http.Response {
		t.Helper()
		var rdr *strings.Reader
		if body != "" {
			rdr = strings.NewReader(body)
		} else {
			rdr = strings.NewReader("")
		}
		req, rErr := http.NewRequestWithContext(ctx, method, ts.URL+path, rdr)
		if rErr != nil {
			t.Fatalf("NewRequest: %v", rErr)
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		res, doErr := http.DefaultClient.Do(req)
		if doErr != nil {
			t.Fatalf("Do(%s %s): %v", method, path, doErr)
		}
		return res
	}

	// 1. Register
	res1 := doJSON(http.MethodPost, "/api/v1/mcp/servers", `{"name":"ops","url":"`+upSrv.URL+`"}`)
	defer func() { _ = res1.Body.Close() }()
	if res1.StatusCode != http.StatusCreated {
		t.Fatalf("register status = %d, want 201", res1.StatusCode)
	}
	var dto1 struct {
		PolicyKey string `json:"policy_key"`
		Status    string `json:"status"`
	}
	if err := json.UnmarshalRead(res1.Body, &dto1); err != nil {
		t.Fatalf("decode register: %v", err)
	}

	// 2. Reconnect preserves policy_key
	res2 := doJSON(http.MethodPost, "/api/v1/mcp/servers/ops/reconnect", "")
	defer func() { _ = res2.Body.Close() }()
	if res2.StatusCode != http.StatusOK {
		t.Fatalf("reconnect status = %d, want 200", res2.StatusCode)
	}
	var dto2 struct {
		PolicyKey string `json:"policy_key"`
		Status    string `json:"status"`
	}
	if err := json.UnmarshalRead(res2.Body, &dto2); err != nil {
		t.Fatalf("decode reconnect: %v", err)
	}
	if dto2.PolicyKey != dto1.PolicyKey || dto2.Status != "connected" {
		t.Fatalf("expected preserved policy_key %q and connected, got %+v", dto1.PolicyKey, dto2)
	}

	// 3. Delete
	res3 := doJSON(http.MethodDelete, "/api/v1/mcp/servers/ops", "")
	defer func() { _ = res3.Body.Close() }()
	if res3.StatusCode != http.StatusNoContent {
		t.Fatalf("delete status = %d, want 204", res3.StatusCode)
	}

	// 4. Delete again returns 404
	res4 := doJSON(http.MethodDelete, "/api/v1/mcp/servers/ops", "")
	defer func() { _ = res4.Body.Close() }()
	if res4.StatusCode != http.StatusNotFound {
		t.Fatalf("second delete status = %d, want 404", res4.StatusCode)
	}
}

func TestHandleStartRunOutboxConsumesSecretGrantOnlyAfterNodeAck(t *testing.T) {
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

	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "ack-secret.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	secretStore, err := vault.OpenFileSecretStore(hubRoot)
	if err != nil {
		t.Fatalf("OpenFileSecretStore: %v", err)
	}
	scope := domain.DefaultAuthScope()
	if err := secretStore.PutSecret(ctx, scope, domain.DefaultSpaceID, "PROD_KEY", "deploy key", []byte("s3cr3t-v4lu3-9999")); err != nil {
		t.Fatalf("PutSecret: %v", err)
	}

	metrics := obs.NewMetrics()
	auth := vault.NewAuthService(st.Auth())
	eng := engine.NewService(st, metrics)
	defer eng.Close()
	hub := NewNodeHub("test", st, auth, eng, metrics, newSSEBroker(metrics), nil)
	hub.SetSecretStore(secretStore)
	defer hub.Close()

	// Seed Matter, Step, and two Runs (Run 1 will be rejected by Node; Run 2 will be accepted).
	m, err := eng.CreateMatter(ctx, scope, engine.CreateMatterInput{SpaceID: domain.DefaultSpaceID, Title: "deploy", Intent: "release"})
	if err != nil {
		t.Fatalf("CreateMatter: %v", err)
	}
	step := domain.Step{ID: domain.NewID(), TenantID: scope.TenantID, MatterID: m.ID, Name: "deploy", State: domain.StepStateRunning}
	if err := st.Runs().CreateStep(ctx, scope, step); err != nil {
		t.Fatalf("CreateStep: %v", err)
	}
	g, err := eng.RequestSecretGrant(ctx, scope, m.ID, domain.DefaultSpaceID, "PROD_KEY", "need deploy key")
	if err != nil {
		t.Fatalf("RequestSecretGrant: %v", err)
	}
	if _, err := eng.ResolveGate(ctx, scope, g.ID, "approve_once", "ok"); err != nil {
		t.Fatalf("ResolveGate: %v", err)
	}

	// Register a fake live node session on hub.
	sessDone := make(chan struct{})
	sess := &nodeSession{
		nodeID:   "node-1",
		tenantID: scope.TenantID,
		sendCh:   make(chan *nodepb.Envelope, 8),
		done:     sessDone,
		pending:  make(map[string]chan *nodepb.CommandAck),
	}
	hub.mu.Lock()
	hub.sessions["node-1"] = sess
	hub.mu.Unlock()

	dispatchWithAck := func(runID string, accepted bool, rejectReason string) map[string]string {
		t.Helper()
		if err := st.Runs().CreateRun(ctx, scope, domain.Run{
			ID: runID, MatterID: m.ID, StepID: step.ID, NodeID: "node-1", HarnessInstanceID: "mock", State: domain.RunStateQueued,
		}); err != nil {
			t.Fatalf("CreateRun(%s): %v", runID, err)
		}
		payloadBytes, err := json.Marshal(engine.DispatchStartRunPayload{
			TenantID: scope.TenantID, UserID: scope.UserID, MatterID: m.ID, StepID: step.ID,
			RunID: runID, NodeID: "node-1", HarnessInstanceID: "mock", Prompt: "deploy",
		})
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
		gotEnvCh := make(chan map[string]string, 1)
		go func() {
			env := <-sess.sendCh
			cmd := env.GetStartRun()
			gotEnvCh <- cmd.GetSecretEnv()
			sess.deliverAck(&nodepb.CommandAck{CommandId: cmd.CommandId, RunId: runID, Accepted: accepted, RejectReason: rejectReason})
		}()
		if err := hub.HandleStartRunOutbox(ctx, domain.OutboxTask{ID: domain.NewID(), TenantID: scope.TenantID, PayloadJSON: payloadBytes}); err != nil {
			t.Fatalf("HandleStartRunOutbox(%s): %v", runID, err)
		}
		return <-gotEnvCh
	}

	// 1. Node rejects first dispatch (capacity_full): secret MUST remain unconsumed!
	env1 := dispatchWithAck("run-rej-1", false, "capacity_full")
	if env1["PROD_KEY"] != "s3cr3t-v4lu3-9999" {
		t.Fatalf("expected PROD_KEY injected on attempt 1, got %v", env1)
	}
	pendingAfterRej, err := eng.PeekApprovedSecrets(ctx, scope, m.ID)
	if err != nil || len(pendingAfterRej) != 1 {
		t.Fatalf("expected grant preserved after Node reject, got %+v err=%v", pendingAfterRej, err)
	}

	// 2. Node accepts retry dispatch: secret MUST be injected AND atomically consumed!
	env2 := dispatchWithAck("run-acc-2", true, "")
	if env2["PROD_KEY"] != "s3cr3t-v4lu3-9999" {
		t.Fatalf("expected PROD_KEY injected on accepted retry, got %v", env2)
	}
	pendingAfterAcc, err := eng.PeekApprovedSecrets(ctx, scope, m.ID)
	if err != nil || len(pendingAfterAcc) != 0 {
		t.Fatalf("expected grant consumed after Node ACK, got %+v err=%v", pendingAfterAcc, err)
	}

	// 3. Parallel DAG steps on the same Matter: strictly ONE step receives the one-time secret (P1-1).
	stepA := domain.Step{ID: domain.NewID(), TenantID: scope.TenantID, MatterID: m.ID, Name: "parallel-a", State: domain.StepStateRunning}
	stepB := domain.Step{ID: domain.NewID(), TenantID: scope.TenantID, MatterID: m.ID, Name: "parallel-b", State: domain.StepStateRunning}
	for _, stp := range []domain.Step{stepA, stepB} {
		if err := st.Runs().CreateStep(ctx, scope, stp); err != nil {
			t.Fatalf("CreateStep(%s): %v", stp.Name, err)
		}
	}
	g2, err := eng.RequestSecretGrant(ctx, scope, m.ID, domain.DefaultSpaceID, "PROD_KEY", "parallel once")
	if err != nil {
		t.Fatalf("RequestSecretGrant #2: %v", err)
	}
	if _, err := eng.ResolveGate(ctx, scope, g2.ID, "approve_once", "ok"); err != nil {
		t.Fatalf("ResolveGate #2: %v", err)
	}
	for _, pair := range [][2]string{{"run-par-a", stepA.ID}, {"run-par-b", stepB.ID}} {
		if err := st.Runs().CreateRun(ctx, scope, domain.Run{
			ID: pair[0], MatterID: m.ID, StepID: pair[1], NodeID: "node-1", HarnessInstanceID: "mock", State: domain.RunStateQueued,
		}); err != nil {
			t.Fatalf("CreateRun(%s): %v", pair[0], err)
		}
	}
	var injectedCount int
	var mu sync.Mutex
	responderDone := make(chan struct{})
	go func() {
		defer close(responderDone)
		for range 2 {
			env := <-sess.sendCh
			cmd := env.GetStartRun()
			mu.Lock()
			if cmd.GetSecretEnv()["PROD_KEY"] == "s3cr3t-v4lu3-9999" {
				injectedCount++
			}
			mu.Unlock()
			sess.deliverAck(&nodepb.CommandAck{CommandId: cmd.CommandId, RunId: cmd.RunId, Accepted: true})
		}
	}()
	var wg sync.WaitGroup
	for _, pair := range [][2]string{{"run-par-a", stepA.ID}, {"run-par-b", stepB.ID}} {
		wg.Add(1)
		go func(runID, stepID string) {
			defer wg.Done()
			pb, _ := json.Marshal(engine.DispatchStartRunPayload{
				TenantID: scope.TenantID, UserID: scope.UserID, MatterID: m.ID, StepID: stepID,
				RunID: runID, NodeID: "node-1", HarnessInstanceID: "mock", Prompt: "parallel",
			})
			if err := hub.HandleStartRunOutbox(ctx, domain.OutboxTask{ID: domain.NewID(), TenantID: scope.TenantID, PayloadJSON: pb}); err != nil {
				t.Errorf("HandleStartRunOutbox(%s): %v", runID, err)
			}
		}(pair[0], pair[1])
	}
	wg.Wait()
	<-responderDone
	if injectedCount != 1 {
		t.Fatalf("parallel DAG steps injected one-time secret %d times, want strictly 1", injectedCount)
	}

	// 4. Post-send disconnect (outcome_unknown) must consume grant so subsequent runs NEVER re-inject (P1-1).
	g3, err := eng.RequestSecretGrant(ctx, scope, m.ID, domain.DefaultSpaceID, "PROD_KEY", "post-send once")
	if err != nil {
		t.Fatalf("RequestSecretGrant #3: %v", err)
	}
	if _, err := eng.ResolveGate(ctx, scope, g3.ID, "approve_once", "ok"); err != nil {
		t.Fatalf("ResolveGate #3: %v", err)
	}
	stepC := domain.Step{ID: domain.NewID(), TenantID: scope.TenantID, MatterID: m.ID, Name: "post-send", State: domain.StepStateRunning}
	if err := st.Runs().CreateStep(ctx, scope, stepC); err != nil {
		t.Fatalf("CreateStep(post-send): %v", err)
	}
	if err := st.Runs().CreateRun(ctx, scope, domain.Run{
		ID: "run-unknown-1", MatterID: m.ID, StepID: stepC.ID, NodeID: "node-1", HarnessInstanceID: "mock", State: domain.RunStateQueued,
	}); err != nil {
		t.Fatalf("CreateRun(unknown): %v", err)
	}
	pbUnknown, _ := json.Marshal(engine.DispatchStartRunPayload{
		TenantID: scope.TenantID, UserID: scope.UserID, MatterID: m.ID, StepID: stepC.ID,
		RunID: "run-unknown-1", NodeID: "node-1", HarnessInstanceID: "mock", Prompt: "deploy",
	})
	go func() {
		// Read the frame (already transmitted on wire!) then close the session without sending ACK.
		<-sess.sendCh
		close(sessDone)
	}()
	if err := hub.HandleStartRunOutbox(ctx, domain.OutboxTask{ID: domain.NewID(), TenantID: scope.TenantID, PayloadJSON: pbUnknown}); err != nil {
		t.Fatalf("HandleStartRunOutbox(unknown): %v", err)
	}
	if rem, err := eng.PeekApprovedSecrets(ctx, scope, m.ID); err != nil || len(rem) != 0 {
		t.Fatalf("expected grant consumed after post-send outcome_unknown, got %+v err=%v", rem, err)
	}
}
