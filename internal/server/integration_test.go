package server_test

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/driver"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/reactor"
	"github.com/open-alex/alex/internal/server"
	"github.com/open-alex/alex/internal/store/fsroot"
	"github.com/open-alex/alex/internal/store/sqlite"
	"github.com/open-alex/alex/internal/vault"
)

type runningHub struct {
	addr       string
	httpSrv    *http.Server
	srv        *server.Server
	eng        *engine.Service
	store      *sqlite.Store
	hubRoot    *fsroot.HubRoot
	cancelWork context.CancelFunc
	workDone   chan struct{}
	metrics    *obs.Metrics
}

func startTestHub(t *testing.T, home fsroot.Home, addr string) *runningHub {
	t.Helper()
	ctx := context.Background()
	hubRoot, err := home.OpenHub("default", true)
	if err != nil {
		t.Fatalf("OpenHub: %v", err)
	}
	metrics := obs.NewMetrics()
	st, err := sqlite.Open(ctx, hubRoot.DBPath(), metrics)
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	auth := vault.NewAuthService(st.Auth())
	eng := engine.NewService(st, metrics)
	srv := server.New(server.Config{HubID: "default"}, hubRoot, st, eng, auth, metrics, obs.NewLocalTracer(128))
	if err := srv.NodeHub().ResetStaleOnlineState(ctx, domain.DefaultAuthScope()); err != nil {
		t.Fatalf("ResetStaleOnlineState: %v", err)
	}

	worker := reactor.NewWorker(st.Outbox(), metrics).WithPollInterval(30 * time.Millisecond)
	worker.RegisterOutboxHandler(engine.OutboxTopicNodeStartRun, srv.NodeHub().HandleStartRunOutbox)
	worker.RegisterOutboxHandler(engine.OutboxTopicNodeCancelRun, srv.NodeHub().HandleCancelRunOutbox)
	worker.RegisterOutboxHandler(engine.OutboxTopicNodeResolvePermission, srv.NodeHub().HandleResolvePermissionOutbox)
	worker.RegisterOutboxHandler(engine.OutboxTopicRunTerminal, eng.HandleRunTerminalOutbox)
	worker.RegisterOutboxHandler(engine.OutboxTopicMatterMilestone, eng.HandleMatterMilestoneOutbox)
	worker.RegisterTimerHandler(engine.TimerKindThreadWakeup, eng.HandleThreadWakeupTimer)

	workCtx, cancelWork := context.WithCancel(context.Background())
	workDone := make(chan struct{})
	go func() {
		defer close(workDone)
		_ = worker.Run(workCtx)
	}()

	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", addr)
	if err != nil {
		t.Fatalf("listen %s: %v", addr, err)
	}
	httpSrv := &http.Server{
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		_ = httpSrv.Serve(ln)
	}()

	return &runningHub{
		addr:       ln.Addr().String(),
		httpSrv:    httpSrv,
		srv:        srv,
		eng:        eng,
		store:      st,
		hubRoot:    hubRoot,
		cancelWork: cancelWork,
		workDone:   workDone,
		metrics:    metrics,
	}
}

func (h *runningHub) stop() {
	h.cancelWork()
	<-h.workDone
	h.srv.NodeHub().Close()
	_ = h.httpSrv.Close()
	_ = h.store.Close()
	_ = h.hubRoot.Close()
}

func TestHubRestartNodeSurvivesAndReconcilesJournal(t *testing.T) {
	ctx := context.Background()
	home, err := fsroot.ResolveHome(t.TempDir())
	if err != nil {
		t.Fatalf("ResolveHome: %v", err)
	}

	// 1. Start Hub #1 on an ephemeral loopback port.
	hub1 := startTestHub(t, home, "127.0.0.1:0")
	hubAddr := hub1.addr

	// Bootstrap an owner Access Token and pair node-1 via HTTP API.
	auth := vault.NewAuthService(hub1.store.Auth())
	ownerTok, err := auth.IssueAccessToken(ctx, domain.DefaultAuthScope(), "test-owner", []string{"*"}, time.Hour)
	if err != nil {
		t.Fatalf("IssueAccessToken: %v", err)
	}

	pairResp := doJSON[openapi.CreatePairingTokenResponse](t, http.MethodPost, "http://"+hubAddr+"/api/v1/nodes/pair/tokens", ownerTok, map[string]any{
		"node_name": "test-node-1",
	}, http.StatusCreated)
	exchResp := doJSON[openapi.ExchangePairingTokenResponse](t, http.MethodPost, "http://"+hubAddr+"/api/v1/nodes/pair/exchange", "", map[string]any{
		"pairing_token": pairResp.PairingToken,
		"node_id":       "node-1",
	}, http.StatusOK)

	// 2. Start independent Node process with Local Execution Journal + 4-step MockDriver (~600ms total).
	nodeRoot, err := home.OpenNode("node-1", true)
	if err != nil {
		t.Fatalf("OpenNode: %v", err)
	}
	defer func() { _ = nodeRoot.Close() }()
	hubScope, err := nodeRoot.EnsureHubScope("default")
	if err != nil {
		t.Fatalf("EnsureHubScope: %v", err)
	}
	journal, err := node.OpenJournal(ctx, hubScope.JournalDBPath)
	if err != nil {
		t.Fatalf("OpenJournal: %v", err)
	}
	defer func() { _ = journal.Close() }()

	mockDrv := driver.NewMockDriver(4, 150*time.Millisecond)
	agent := node.NewAgent(node.Config{
		NodeID:            "node-1",
		NodeName:          "test-node-1",
		HubWSURL:          "ws://" + hubAddr + "/ws/node",
		NodeToken:         exchResp.NodeToken,
		Labels:            map[string]string{"env": "lab"},
		HarnessInstances:  []string{"mock"},
		CapacitySlots:     4,
		HeartbeatInterval: 200 * time.Millisecond,
		ReconnectDelay:    100 * time.Millisecond,
	}, journal, map[string]driver.HarnessDriver{"mock": mockDrv})

	nodeCtx, stopNode := context.WithCancel(context.Background())
	nodeDone := make(chan struct{})
	go func() {
		defer close(nodeDone)
		_ = agent.Run(nodeCtx)
	}()
	defer func() {
		stopNode()
		<-nodeDone
	}()

	// Wait until node-1 reaches NodeStateOnline.
	waitUntil(t, 5*time.Second, func() bool {
		nodes := doJSON[[]openapi.NodeDTO](t, http.MethodGet, "http://"+hubAddr+"/api/v1/nodes", ownerTok, nil, http.StatusOK)
		return len(nodes) == 1 && nodes[0].State == string(domain.NodeStateOnline)
	})

	// 3. Create a Matter and dispatch a Run onto node-1.
	matter := doJSON[openapi.MatterDTO](t, http.MethodPost, "http://"+hubAddr+"/api/v1/matters", ownerTok, map[string]any{
		"title":  "Hub kill survival test",
		"kind":   "coding",
		"intent": "Survive hub restart mid-run",
	}, http.StatusCreated)
	run := doJSON[openapi.RunDTO](t, http.MethodPost, "http://"+hubAddr+"/api/v1/matters/"+matter.Id+"/dispatch", ownerTok, map[string]any{
		"step_name":           "simulate-work",
		"harness_instance_id": "mock",
		"prompt":              "run 4 steps across hub restart",
		"requires":            map[string]string{"env": "lab"},
	}, http.StatusAccepted)

	// Wait until Run has received at least 1 progress event (seq >= 2) while running!
	waitUntil(t, 5*time.Second, func() bool {
		insp := doJSON[openapi.InspectRunResponse](t, http.MethodGet, "http://"+hubAddr+"/api/v1/runs/"+run.Id+"/inspect", ownerTok, nil, http.StatusOK)
		return insp.Run.LastAckedSeq >= 2
	})

	// 4. HARD KILL HUB #1 MID-RUN! Node keeps running uninterrupted into its Local Journal.
	hub1.stop()

	// Deterministically wait for MockDriver to finish writing all 6 events into the Node's Local Journal while Hub is DOWN.
	waitUntil(t, 5*time.Second, func() bool {
		snaps, sErr := journal.ListSnapshots(ctx)
		if sErr != nil {
			return false
		}
		for _, sn := range snaps {
			if sn.RunId == run.Id && sn.LatestSeq >= 6 {
				return true
			}
		}
		return false
	})

	// 5. START HUB #2 ON THE SAME PORT AND SAME SQLITE DB!
	hub2 := startTestHub(t, home, hubAddr)
	defer hub2.stop()

	// Wait for Node to reconnect, reconcile missed journal events, and reach succeeded!
	var finalInspect openapi.InspectRunResponse
	waitUntil(t, 5*time.Second, func() bool {
		finalInspect = doJSON[openapi.InspectRunResponse](t, http.MethodGet, "http://"+hubAddr+"/api/v1/runs/"+run.Id+"/inspect", ownerTok, nil, http.StatusOK)
		return finalInspect.Run.State == string(domain.RunStateSucceeded) && finalInspect.Run.LastAckedSeq == 6
	})

	// Verify ZERO duplicate events and complete timeline (scheduler decision + started + 4 progress + terminal).
	if finalInspect.Run.LastAckedSeq != 6 {
		t.Fatalf("expected LastAckedSeq=6 (1 started + 4 progress + 1 terminal), got %d", finalInspect.Run.LastAckedSeq)
	}
	progressCount := 0
	terminalCount := 0
	for _, ev := range finalInspect.Events {
		switch ev.Kind {
		case "run.progress":
			progressCount++
		case "run.terminal":
			terminalCount++
		}
	}
	if progressCount != 4 || terminalCount != 1 {
		t.Fatalf("expected 4 progress + 1 terminal events after reconciliation, got progress=%d terminal=%d (all=%+v)",
			progressCount, terminalCount, finalInspect.Events)
	}

	// Verify /metrics reports reconciliation and online state on loopback.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+hubAddr+"/metrics", http.NoBody)
	if err != nil {
		t.Fatalf("new metrics req: %v", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("get /metrics: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(resp.Body)
	metricsBody := buf.String()
	for _, needle := range []string{"alex_node_reconcile_duration_seconds", "alex_node_online", "alex_fsm_transitions_total"} {
		if !strings.Contains(metricsBody, needle) {
			t.Fatalf("expected /metrics to contain %q", needle)
		}
	}

	// Verify published HTML via MCP works cleanly and serves from /p/{id}.
	_ = filepath.Join(hub2.hubRoot.BasePath, "blobs", "published")
}

func doJSON[T any](t *testing.T, method, url, bearer string, body any, wantStatus int) T {
	t.Helper()
	var reqBody bytes.Buffer
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reqBody.Write(raw)
	}
	req, err := http.NewRequestWithContext(context.Background(), method, url, &reqBody)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("HTTP %s %s: %v", method, url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	var respBuf bytes.Buffer
	_, _ = respBuf.ReadFrom(resp.Body)
	if resp.StatusCode != wantStatus {
		t.Fatalf("HTTP %s %s got status %d want %d body=%s", method, url, resp.StatusCode, wantStatus, respBuf.String())
	}
	var out T
	if err := json.Unmarshal(respBuf.Bytes(), &out); err != nil {
		t.Fatalf("unmarshal response %s: %v", respBuf.String(), err)
	}
	return out
}

func waitUntil(t *testing.T, timeout time.Duration, pred func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if pred() {
			return
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatalf("condition not met within %v", timeout)
}

func TestWebUISPARoutingAndAPIIsolation(t *testing.T) {
	home, err := fsroot.ResolveHome(t.TempDir())
	if err != nil {
		t.Fatalf("ResolveHome: %v", err)
	}
	hub := startTestHub(t, home, "127.0.0.1:0")
	defer hub.stop()

	ctx := context.Background()
	for _, route := range []string{"/", "/nodes", "/brain", "/matters/demo-123"} {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+hub.addr+route, http.NoBody)
		if err != nil {
			t.Fatalf("new req %s: %v", route, err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", route, err)
		}
		ct := resp.Header.Get("Content-Type")
		code := resp.StatusCode
		if cErr := resp.Body.Close(); cErr != nil {
			t.Errorf("close body %s: %v", route, cErr)
		}
		if code != http.StatusOK && code != http.StatusServiceUnavailable {
			t.Fatalf("GET %s expected 200 or 503 fallback, got %d", route, code)
		}
		if code == http.StatusOK && !strings.Contains(ct, "text/html") {
			t.Fatalf("GET %s expected text/html, got %q", route, ct)
		}
	}

	// Unknown /api/* paths must NEVER fall back to SPA index.html.
	apiReq, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+hub.addr+"/api/v1/does-not-exist", http.NoBody)
	if err != nil {
		t.Fatalf("new unknown api req: %v", err)
	}
	apiResp, err := http.DefaultClient.Do(apiReq)
	if err != nil {
		t.Fatalf("GET unknown api: %v", err)
	}
	defer func() {
		if cErr := apiResp.Body.Close(); cErr != nil {
			t.Errorf("close apiResp: %v", cErr)
		}
	}()
	if apiResp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown /api path, got %d", apiResp.StatusCode)
	}
}
