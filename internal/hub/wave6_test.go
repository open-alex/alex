package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

func TestWave6CapabilitiesAndTelemetryUsageEndpoints(t *testing.T) {
	ctx := context.Background()
	h := newTestHub(t)

	if err := h.store.RecordUsage(ctx, domain.UsageEvent{
		SessionID:    "ses_1",
		ThreadID:     "thr_1",
		NodeID:       "nod_1",
		Harness:      domain.HarnessCodex,
		Model:        "gpt-5.4",
		InputTokens:  500,
		OutputTokens: 100,
		CostUSD:      0.05,
		PrefixReused: true,
		CreatedAt:    h.now().Add(-time.Hour),
	}); err != nil {
		t.Fatalf("RecordUsage: %v", err)
	}

	handler := h.Handler()

	// GET /api/v1/capabilities
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9740/api/v1/capabilities", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("capabilities status=%d body=%s", rec.Code, rec.Body.String())
	}
	var capResp struct {
		Capabilities []struct {
			Harness string `json:"harness"`
		} `json:"capabilities"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &capResp); err != nil {
		t.Fatalf("decode capabilities: %v", err)
	}
	if len(capResp.Capabilities) != 4 {
		t.Fatalf("expected 4 harness matrices, got %d", len(capResp.Capabilities))
	}

	// POST rejected on /api/v1/capabilities
	reqPost := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:9740/api/v1/capabilities", nil)
	recPost := httptest.NewRecorder()
	handler.ServeHTTP(recPost, reqPost)
	if recPost.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 on POST capabilities, got %d", recPost.Code)
	}

	// GET /api/v1/telemetry/usage?range=7d
	reqU := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9740/api/v1/telemetry/usage?range=7d", nil)
	recU := httptest.NewRecorder()
	handler.ServeHTTP(recU, reqU)
	if recU.Code != http.StatusOK {
		t.Fatalf("telemetry/usage status=%d body=%s", recU.Code, recU.Body.String())
	}
	var usageResp store.TelemetryUsageReport
	if err := json.Unmarshal(recU.Body.Bytes(), &usageResp); err != nil {
		t.Fatalf("decode usage: %v", err)
	}
	if usageResp.Range != "7d" || usageResp.Totals.Runs != 1 || len(usageResp.Daily) != 7 {
		t.Fatalf("unexpected usage payload: %+v", usageResp)
	}
}

func TestWave6EnrichedThreadsNodesAndDeltaStripping(t *testing.T) {
	ctx := context.Background()
	h := newTestHub(t)

	ag, per, err := h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatalf("EnsureDefaults: %v", err)
	}
	node := domain.Node{
		ID:     "nod_mbp",
		Name:   "MBP-Pro",
		Status: domain.NodeOnline,
	}
	if err := h.store.UpsertNode(ctx, node); err != nil {
		t.Fatalf("UpsertNode: %v", err)
	}
	chat, err := h.store.UpsertChat(ctx, domain.Chat{
		Channel:        "web",
		ExternalChatID: "main",
		AgentID:        ag.ID,
		PersonaID:      per.ID,
	})
	if err != nil {
		t.Fatalf("UpsertChat: %v", err)
	}
	rawTitle := "修复权限模式 <alex_delta>{\"secret\":1}</alex_delta> 映射"
	th, err := h.store.CreateThread(ctx, domain.Thread{
		ChatID:       chat.ID,
		AgentID:      ag.ID,
		PersonaID:    per.ID,
		TargetNodeID: node.ID,
		Title:        rawTitle,
		Status:       "open",
		SlotState:    domain.SlotIdle,
	}, store.ByOwner)
	if err != nil {
		t.Fatalf("CreateThread: %v", err)
	}
	sess, err := h.store.CreateSession(ctx, domain.Session{
		ThreadID:       th.ID,
		NodeID:         node.ID,
		Harness:        domain.HarnessCodex,
		Model:          "gpt-5.4",
		Effort:         "high",
		PermissionMode: "accept_edits", // from before the three tiers
		CWD:            "/tmp/repo",
		Status:         domain.SessionCompleted,
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	handler := h.Handler()

	// GET /api/v1/threads includes latest_session + cleaned Title
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9740/api/v1/threads", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("threads status=%d body=%s", rec.Code, rec.Body.String())
	}
	var threadsResp struct {
		Threads []struct {
			ID            string `json:"ID"`
			Title         string `json:"Title"`
			LatestSession *struct {
				SessionID      string `json:"session_id"`
				NodeID         string `json:"node_id"`
				NodeName       string `json:"node_name"`
				Harness        string `json:"harness"`
				Model          string `json:"model"`
				Effort         string `json:"effort"`
				PermissionMode string `json:"permission_mode"`
				CWD            string `json:"cwd"`
				Status         string `json:"status"`
			} `json:"latest_session"`
		} `json:"threads"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &threadsResp); err != nil {
		t.Fatalf("decode threads: %v", err)
	}
	if len(threadsResp.Threads) != 1 {
		t.Fatalf("expected 1 thread, got %d", len(threadsResp.Threads))
	}
	gotTh := threadsResp.Threads[0]
	if strings.Contains(gotTh.Title, "alex_delta") || gotTh.Title != "修复权限模式 映射" {
		t.Fatalf("expected stripped title, got %q", gotTh.Title)
	}
	if gotTh.LatestSession == nil || gotTh.LatestSession.SessionID != string(sess.ID) || gotTh.LatestSession.NodeName != "MBP-Pro" || gotTh.LatestSession.PermissionMode != "auto" {
		t.Fatalf("unexpected latest_session: %+v", gotTh.LatestSession)
	}

	// GET /api/v1/nodes/{id} includes cleaned thread_title and title
	reqN := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9740/api/v1/nodes/"+string(node.ID), nil)
	recN := httptest.NewRecorder()
	handler.ServeHTTP(recN, reqN)
	if recN.Code != http.StatusOK {
		t.Fatalf("node detail status=%d body=%s", recN.Code, recN.Body.String())
	}
	var nodeResp struct {
		Sessions []struct {
			ID          string `json:"ID"`
			ThreadTitle string `json:"thread_title"`
			Title       string `json:"title"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(recN.Body.Bytes(), &nodeResp); err != nil {
		t.Fatalf("decode node detail: %v", err)
	}
	if len(nodeResp.Sessions) != 1 || nodeResp.Sessions[0].ThreadTitle != "修复权限模式 映射" || nodeResp.Sessions[0].Title != "修复权限模式 映射" {
		t.Fatalf("unexpected node sessions payload: %+v", nodeResp.Sessions)
	}
}

func TestWave6CleanThreadTitleTruncatedDelta(t *testing.T) {
	got := feishu.CleanThreadTitle("任务总结 <alex_delta>{\"truncated\":true")
	if got != "任务总结" {
		t.Fatalf("expected unclosed delta stripped, got %q", got)
	}
}

func TestWave6IsValidNodeBearerRejectsEmptyHash(t *testing.T) {
	ctx := context.Background()
	h := newTestHub(t)

	if err := h.store.UpsertNode(ctx, domain.Node{
		ID:            "nod_nohash",
		Name:          "nohash",
		AuthTokenHash: "",
		Status:        domain.NodeOnline,
	}); err != nil {
		t.Fatalf("UpsertNode empty hash: %v", err)
	}
	reqEmpty := httptest.NewRequest(http.MethodGet, "/api/v1/assets/ast_1", nil)
	reqEmpty.Header.Set("Authorization", "Bearer some-token")
	reqEmpty.Header.Set("X-Alex-Node-ID", "nod_nohash")
	if isValidNodeBearer(h, reqEmpty) {
		t.Fatal("expected node with empty AuthTokenHash to be rejected")
	}

	rawTok := "tok_valid_123"
	if err := h.store.UpsertNode(ctx, domain.Node{
		ID:            "nod_valid",
		Name:          "valid",
		AuthTokenHash: store.HashToken(rawTok),
		Status:        domain.NodeOnline,
	}); err != nil {
		t.Fatalf("UpsertNode valid hash: %v", err)
	}
	reqOK := httptest.NewRequest(http.MethodGet, "/api/v1/assets/ast_1", nil)
	reqOK.Header.Set("Authorization", "Bearer "+rawTok)
	reqOK.Header.Set("X-Alex-Node-ID", "nod_valid")
	if !isValidNodeBearer(h, reqOK) {
		t.Fatal("expected valid bearer token to pass")
	}
	reqBad := httptest.NewRequest(http.MethodGet, "/api/v1/assets/ast_1", nil)
	reqBad.Header.Set("Authorization", "Bearer wrong")
	reqBad.Header.Set("X-Alex-Node-ID", "nod_valid")
	if isValidNodeBearer(h, reqBad) {
		t.Fatal("expected wrong bearer token to be rejected")
	}
}

func TestWave6ToolEventBusIncludesHumanizedLabels(t *testing.T) {
	ctx := context.Background()
	h := newTestHub(t)

	ag, per, err := h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatalf("EnsureDefaults: %v", err)
	}
	node := domain.Node{ID: "nod_ev", Name: "ev", Status: domain.NodeOnline}
	if err := h.store.UpsertNode(ctx, node); err != nil {
		t.Fatalf("UpsertNode: %v", err)
	}
	chat, err := h.store.UpsertChat(ctx, domain.Chat{Channel: "web", ExternalChatID: "ev", AgentID: ag.ID, PersonaID: per.ID})
	if err != nil {
		t.Fatalf("UpsertChat: %v", err)
	}
	th, err := h.store.CreateThread(ctx, domain.Thread{ChatID: chat.ID, AgentID: ag.ID, PersonaID: per.ID, TargetNodeID: node.ID, Title: "ev", Status: "open", SlotState: domain.SlotIdle}, store.ByOwner)
	if err != nil {
		t.Fatalf("CreateThread: %v", err)
	}
	sess, err := h.store.CreateSession(ctx, domain.Session{ThreadID: th.ID, NodeID: node.ID, Harness: domain.HarnessCodex, Status: domain.SessionRunning})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	ch, unsub := h.bus.Subscribe()
	defer unsub()

	startPayload, _ := json.Marshal(map[string]any{"id": "trn_1", "tool": "mcp__alex__alex_kb_search", "kind": "tool"})
	h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: sess.ID, EventType: protocol.EventToolStarted, Payload: startPayload})
	donePayload, _ := json.Marshal(map[string]any{"id": "trn_1", "tool": "commandExecution", "kind": "command", "status": "ok"})
	h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: sess.ID, EventType: protocol.EventToolCompleted, Payload: donePayload})

	ev1 := <-ch
	ev2 := <-ch

	p1, ok := ev1.Payload.(map[string]any)
	if !ok || p1["display_name"] != "检索知识库" || p1["is_internal"] != true {
		t.Fatalf("unexpected tool.started payload: %+v", ev1.Payload)
	}
	p2, ok := ev2.Payload.(map[string]any)
	if !ok || p2["display_name"] != "运行命令" || p2["is_internal"] != false {
		t.Fatalf("unexpected tool.completed payload: %+v", ev2.Payload)
	}
}
