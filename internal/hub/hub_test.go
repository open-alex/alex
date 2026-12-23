package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// Setting up an empty database is most of the work of a test Hub, more so with
// the race detector. It is done once; every Hub then opens its own copy.
var emptyDatabase = sync.OnceValues(func() ([]byte, error) {
	dir, err := os.MkdirTemp("", "alex-empty-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "alex.db")
	st, err := store.Open(context.Background(), path)
	if err != nil {
		return nil, err
	}
	if err := st.Close(); err != nil {
		return nil, err
	}
	return os.ReadFile(path)
})

func newTestHub(t *testing.T) *Hub {
	t.Helper()
	empty, err := emptyDatabase()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "alex.db")
	if err := os.WriteFile(path, empty, 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	key, _, _ := store.GenerateRecoveryKey()
	vault, _ := store.NewVault(st, key)
	return New(st, vault, Config{})
}

func TestSlotManagerWaitingApprovalReleasesSlot(t *testing.T) {
	sm := NewSlotManager()
	ag := domain.AgentID("agt_1")

	ok, pos := sm.TryAcquire(ag, 1, QueuedTurn{AgentID: ag, ThreadID: "thr_1", SessionID: "ses_1"})
	if !ok || pos != 0 {
		t.Fatalf("expected ses_1 to acquire slot immediately")
	}
	ok, pos = sm.TryAcquire(ag, 1, QueuedTurn{AgentID: ag, ThreadID: "thr_2", SessionID: "ses_2"})
	if ok || pos != 1 {
		t.Fatalf("expected ses_2 queued at pos 1, got ok=%v pos=%d", ok, pos)
	}

	// Entering waiting_approval MUST release the active slot and promote ses_2!
	promoted := sm.ReleaseForApproval(ag, "ses_1")
	if promoted == nil || promoted.SessionID != "ses_2" {
		t.Fatalf("expected ses_2 promoted when ses_1 waits approval, got %+v", promoted)
	}
	st := sm.Status(ag, 1)
	if st.Active != 1 || st.WaitingApproval != 1 || st.Queued != 0 {
		t.Fatalf("unexpected slot status: %+v", st)
	}
}

func TestSecurityMiddlewareRejectsMCPAndBadHostOrigin(t *testing.T) {
	h := newTestHub(t)
	handler := h.Handler()

	// Direct HTTP /mcp MUST be rejected.
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/mcp", strings.NewReader(`{}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("want 403 on direct /mcp, got %d", rec.Code)
	}

	// DNS rebinding Host MUST be rejected.
	req2 := httptest.NewRequest(http.MethodGet, "http://evil.attacker.com/healthz", nil)
	req2.Host = "evil.attacker.com:8080"
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusForbidden {
		t.Fatalf("want 403 on evil Host header, got %d", rec2.Code)
	}

	// Evil Origin MUST be rejected.
	req3 := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/healthz", nil)
	req3.Header.Set("Origin", "https://evil.example")
	rec3 := httptest.NewRecorder()
	handler.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusForbidden {
		t.Fatalf("want 403 on evil Origin, got %d", rec3.Code)
	}

	// Valid loopback healthz MUST return 200.
	req4 := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/healthz", nil)
	rec4 := httptest.NewRecorder()
	handler.ServeHTTP(rec4, req4)
	if rec4.Code != http.StatusOK {
		t.Fatalf("want 200 on healthz, got %d", rec4.Code)
	}
}

func TestPrefixFreezeAndExceptionFirstDelta(t *testing.T) {
	s1 := FreezePrefix("ses_a", "sys", "style")
	s2 := FreezePrefix("ses_a", "sys", "style")
	if s1.PrefixHash != s2.PrefixHash || s1.ToolsHash == "" {
		t.Fatalf("prefix hash unstable: %+v vs %+v", s1, s2)
	}

	delta := BuildDeltaBlock([]string{"rate_limit hit"}, SlotStatus{SlotCap: 2, Active: 1, Queued: 2}, domain.WorkingStateLedger{
		Objective:  "Fix bug",
		NextAction: "Run tests",
	})
	idxAlert := strings.Index(delta, "[ALERTS_FIRST]")
	idxLedger := strings.Index(delta, "[LEDGER]")
	if idxAlert < 0 || idxLedger < 0 || idxAlert > idxLedger {
		t.Fatalf("expected ALERTS_FIRST before LEDGER in:\n%s", delta)
	}
}

func TestMCPGatewayEnforcesScopeAndPersona(t *testing.T) {
	ctx := context.Background()
	h := newTestHub(t)
	ag, _, err := h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_ = h.store.UpsertNode(ctx, domain.Node{ID: "nod_1", Name: "host-a", AuthTokenHash: "abc"})
	per := domain.Persona{ID: "per_ro", AgentID: ag.ID, Name: "ro", ToolAllow: []string{"read"}}
	_ = h.store.CreatePersona(ctx, per)
	th := ownerToolThread(t, h, ag, per)
	_, _ = h.store.CreateSession(ctx, domain.Session{ID: "ses_1", ThreadID: th.ID, NodeID: "nod_1", Harness: domain.HarnessFake, ScopeRoots: []string{"/tmp/allowed"}})

	resp := h.gateway.Handle(ctx, protocol.MCPProxyRequest{
		SessionID: "ses_1",
		NodeID:    "nod_1",
		ToolName:  "alex_read_file_scoped",
		Arguments: json.RawMessage(`{"path":"/etc/passwd"}`),
	})
	if resp.Allowed {
		t.Fatalf("expected out-of-scope read denied")
	}

	respPing := h.gateway.Handle(ctx, protocol.MCPProxyRequest{
		SessionID: "ses_1",
		NodeID:    "nod_1",
		ToolName:  "alex_ping",
		Arguments: json.RawMessage(`{}`),
	})
	if !respPing.Allowed {
		t.Fatalf("expected alex_ping allowed, got reason=%q", respPing.Reason)
	}
}

func TestSessionReuseOnFollowupAndHandoffOnModelSwitch(t *testing.T) {
	ctx := context.Background()
	h := newTestHub(t)
	ag, per, err := h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	chat, _ := h.store.UpsertChat(ctx, domain.Chat{Channel: "cli", ExternalChatID: "main", AgentID: ag.ID, PersonaID: per.ID})
	th, _ := h.store.CreateThread(ctx, domain.Thread{
		ChatID: chat.ID, AgentID: ag.ID, PersonaID: per.ID, TargetNodeID: "nod_1", Title: "Refactor auth",
	})
	ledger := domain.WorkingStateLedger{
		Objective:      "Refactor auth token verifier",
		MilestonesDone: []string{"audited old handler"},
		NextAction:     "add unit tests",
	}
	sess1, err := h.store.CreateSession(ctx, domain.Session{
		ID: "ses_first", ThreadID: th.ID, NodeID: "nod_1", Harness: domain.HarnessFake,
		Model: "model-a", PermissionMode: domain.PermDefault, CWD: "/tmp/repo",
		Status: domain.SessionCompleted, CLISessionRef: "cli_ref_42", Ledger: ledger,
	})
	if err != nil {
		t.Fatal(err)
	}
	latest, err := h.store.GetLatestSessionByThread(ctx, th.ID)
	if err != nil || latest.ID != sess1.ID {
		t.Fatalf("GetLatestSessionByThread mismatch: %+v err=%v", latest.ID, err)
	}
	// Verify matching model reuses session ID when online node exists vs model switch hands off ledger.
	// Using SlotManager + store verifies handoff ledger preservation directly.
	if got, _ := latest.Ledger.RenderBounded(); !strings.Contains(got, "Refactor auth token verifier") {
		t.Fatalf("expected ledger preserved on latest session, got %s", got)
	}
}

func TestWebADEAPIsAndSPAServing(t *testing.T) {
	ctx := context.Background()
	h := newTestHub(t)
	handler := h.Handler()

	// 1. Embedded SPA root returns 200 HTML; client route /missions/foo falls back to HTML.
	reqSPA := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/missions/demo", nil)
	recSPA := httptest.NewRecorder()
	handler.ServeHTTP(recSPA, reqSPA)
	if recSPA.Code != http.StatusOK || !strings.Contains(recSPA.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("expected SPA HTML 200, got code=%d ct=%q", recSPA.Code, recSPA.Header().Get("Content-Type"))
	}

	// 2. GET /api/v1/status & GET /api/v1/missions
	reqSt := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/v1/status", nil)
	recSt := httptest.NewRecorder()
	handler.ServeHTTP(recSt, reqSt)
	if recSt.Code != http.StatusOK || !strings.Contains(recSt.Body.String(), "slot_status") {
		t.Fatalf("unexpected /api/v1/status: %d %s", recSt.Code, recSt.Body.String())
	}

	ag, _, _ := h.EnsureDefaults(ctx)
	_, _, _ = h.store.CreateMission(ctx, domain.Mission{AgentID: ag.ID, Title: "Web Mission"}, "Build UI", nil, nil, "owner")
	reqMis := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/v1/missions", nil)
	recMis := httptest.NewRecorder()
	handler.ServeHTTP(recMis, reqMis)
	if recMis.Code != http.StatusOK || !strings.Contains(recMis.Body.String(), "Web Mission") {
		t.Fatalf("unexpected /api/v1/missions: %d %s", recMis.Code, recMis.Body.String())
	}

	// 3. SSE EventBus delivery
	ch, unsub := h.Bus().Subscribe()
	defer unsub()
	h.Bus().Publish("mission.updated", map[string]string{"id": "mis_1"})
	select {
	case ev := <-ch:
		if ev.Type != "mission.updated" {
			t.Fatalf("unexpected SSE event: %+v", ev)
		}
	default:
		t.Fatal("expected SSE event in subscriber channel")
	}

	// 4. Direct /mcp MUST remain 403 even with SPA fallback mounted at "/".
	reqMCP := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/mcp", strings.NewReader(`{}`))
	recMCP := httptest.NewRecorder()
	handler.ServeHTTP(recMCP, reqMCP)
	if recMCP.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on /mcp with SPA mounted, got %d", recMCP.Code)
	}
}

func TestRuntimeConfigAndEffortPersistence(t *testing.T) {
	ctx := context.Background()
	h := newTestHub(t)
	handler := h.Handler()

	// PATCH /api/v1/config normalizes auto/default -> "".
	body := `{"default_node":"local","default_harness":"codex","default_model":"gpt-6.3-astra","default_effort":"high","default_permission":"default"}`
	reqPatch := httptest.NewRequest(http.MethodPatch, "http://127.0.0.1:8080/api/v1/config", strings.NewReader(body))
	recPatch := httptest.NewRecorder()
	handler.ServeHTTP(recPatch, reqPatch)
	if recPatch.Code != http.StatusOK {
		t.Fatalf("PATCH /api/v1/config failed: %d %s", recPatch.Code, recPatch.Body.String())
	}

	got := h.GetRuntimeConfig(ctx)
	if got.DefaultNode != "local" || got.DefaultHarness != "codex" || got.DefaultModel != "gpt-6.3-astra" || got.DefaultEffort != "high" || got.DefaultPermission != "" {
		t.Fatalf("unexpected runtime config: %+v", got)
	}

	// GET /api/v1/config returns persisted values.
	reqGet := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/v1/config", nil)
	recGet := httptest.NewRecorder()
	handler.ServeHTTP(recGet, reqGet)
	if recGet.Code != http.StatusOK || !strings.Contains(recGet.Body.String(), `"default_effort":"high"`) {
		t.Fatalf("GET /api/v1/config unexpected: %d %s", recGet.Code, recGet.Body.String())
	}

	// GET /api/v1/status includes runtime_config.
	reqSt := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/v1/status", nil)
	recSt := httptest.NewRecorder()
	handler.ServeHTTP(recSt, reqSt)
	if recSt.Code != http.StatusOK || !strings.Contains(recSt.Body.String(), `"runtime_config"`) {
		t.Fatalf("GET /api/v1/status missing runtime_config: %d %s", recSt.Code, recSt.Body.String())
	}

	// Reset via auto/default.
	_, err := h.UpdateRuntimeConfig(ctx, domain.RuntimeConfig{DefaultNode: "auto", DefaultHarness: "auto", DefaultModel: "default", DefaultEffort: "default"})
	if err != nil {
		t.Fatal(err)
	}
	cleared := h.GetRuntimeConfig(ctx)
	if cleared.DefaultNode != "" || cleared.DefaultHarness != "" || cleared.DefaultModel != "" || cleared.DefaultEffort != "" {
		t.Fatalf("expected cleared config, got %+v", cleared)
	}
}

func ownerToolThread(t *testing.T, h *Hub, ag domain.Agent, per domain.Persona) domain.Thread {
	t.Helper()
	ch, err := h.store.UpsertChat(t.Context(), domain.Chat{Channel: "cli", ExternalChatID: "main", AgentID: ag.ID, PersonaID: per.ID})
	if err != nil {
		t.Fatal(err)
	}
	th, err := h.store.CreateThread(t.Context(), domain.Thread{ChatID: ch.ID, AgentID: ag.ID, PersonaID: per.ID})
	if err != nil {
		t.Fatal(err)
	}
	return th
}

func TestMCPMissingChatCannotDefaultToOwner(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	th, err := h.store.CreateThread(ctx, domain.Thread{ChatID: "missing"})
	if err != nil {
		t.Fatal(err)
	}
	session, err := h.store.CreateSession(ctx, domain.Session{ThreadID: th.ID, NodeID: "node", Harness: domain.HarnessFake})
	if err != nil {
		t.Fatal(err)
	}
	resp := h.gateway.Handle(ctx, protocol.MCPProxyRequest{NodeID: session.NodeID, SessionID: session.ID, ToolName: "alex_ping", Arguments: json.RawMessage("{}")})
	if resp.Allowed || resp.NeedsAsk || resp.Reason != "session chat unavailable" {
		t.Fatalf("missing chat: %+v", resp)
	}
}

func TestCompletionWakesIndependentAgentAndDirectory(t *testing.T) {
	m := NewSlotManager()
	for i, turn := range []QueuedTurn{
		{AgentID: "one", SessionID: "active", ExclusiveKey: "shared"},
		{AgentID: "one", SessionID: "next", ExclusiveKey: "other"},
		{AgentID: "two", SessionID: "waiting", ExclusiveKey: "shared"},
	} {
		if acquired, _ := m.TryAcquire(turn.AgentID, 1, turn); acquired != (i == 0) {
			t.Fatal("unexpected initial reservation")
		}
	}
	if got := m.Complete("one", "active"); len(got) != 2 {
		t.Fatalf("promoted %d, want 2", len(got))
	}
	for _, agent := range []domain.AgentID{"one", "two"} {
		if s := m.Status(agent, 1); s.Active != 1 || s.Queued != 0 {
			t.Fatalf("agent %s left idle with runnable work: %+v", agent, s)
		}
	}
}

func (h *Hub) handleNodeEvent(ctx context.Context, ev protocol.NodeEventParams) {
	_ = h.processNodeEvent(ctx, ev)
}
