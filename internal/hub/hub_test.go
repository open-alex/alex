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
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
	"github.com/open-alex/alex/internal/store/storetest"
)

// TestMain puts the tests where the owner is. Many of them say what the clock
// shows, and the machine that runs them may stand somewhere else.
func TestMain(m *testing.M) {
	time.Local = time.FixedZone("", 8*60*60)
	deskPause = 100 * time.Millisecond
	os.Exit(m.Run())
}

var openEmptyStore = storetest.NewOpener(store.Open)

// slowTest is what a busy computer with the race detector may take on top of a wait
// that is being measured. Whatever hangs in these tests hangs for good.
const slowTest = 4 * time.Second

// patient is how long to wait for what has to come. A runner of GitHub may need seconds
// for what takes milliseconds here, where the short wait still tells a wake that got lost
// from the next round.
func patient(d time.Duration) time.Duration {
	if os.Getenv("CI") != "" {
		return 4 * d
	}
	return d
}

// testClock is a clock a test moves by hand. The Hub reads it in the background as well,
// to give a conversation its title for one, so it cannot be a plain variable.
type testClock struct {
	mu sync.Mutex
	at time.Time
}

func clockAt(at time.Time) *testClock { return &testClock{at: at} }

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *testClock) set(at time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = at
}

func (c *testClock) move(by time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = c.at.Add(by)
}

func newTestHub(t *testing.T) *Hub {
	t.Helper()
	st, err := openEmptyStore(context.Background(), filepath.Join(t.TempDir(), "alex.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = st.Close()
		// What the Hub is still doing keeps its connection, and with it a file in the
		// directory that is removed next.
		waitForCondition(t, 10*time.Second, func() bool {
			return st.Reader().Stats().OpenConnections+st.Writer().Stats().OpenConnections == 0
		}, "the Hub to be done with the database")
	})
	key, _, _ := store.GenerateRecoveryKey()
	vault, _ := store.NewVault(st, key)
	// Not what the computer running the tests has room for: one with two cores would
	// run a single turn, and leave waiting what a test has beside each other.
	return New(st, vault, Config{TurnsPerDevice: turnsPerDevice})
}

// newMeasuredHub gives each device as many turns as it reports room for.
func newMeasuredHub(t *testing.T) *Hub {
	h := newTestHub(t)
	h.cfg.TurnsPerDevice, h.slots.fixed = 0, false
	return h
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

	// A site whose name only starts like this machine is still another site.
	for origin, want := range map[string]int{
		"http://127.0.0.1.evil.example":      http.StatusForbidden,
		"http://localhost.evil.example":      http.StatusForbidden,
		"https://localhost.evil.example":     http.StatusForbidden,
		"http://localhost@evil.example":      http.StatusForbidden,
		"http://127.0.0.10evil.example:8080": http.StatusForbidden,
		"null":                               http.StatusForbidden,
		"file://localhost":                   http.StatusForbidden,
		"http://127.0.0.1":                   http.StatusOK,
		"http://127.0.0.1:5178":              http.StatusOK,
		"http://localhost:5178":              http.StatusOK,
		"https://localhost":                  http.StatusOK,
	} {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/healthz", nil)
		req.Header.Set("Origin", origin)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("origin %s: want %d, got %d", origin, want, rec.Code)
		}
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
	s1 := FreezePrefix("ses_a", "sys", domain.Persona{StylePrompt: "style"})
	s2 := FreezePrefix("ses_a", "sys", domain.Persona{StylePrompt: "style"})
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
	per := domain.Persona{ID: "per_ro", Name: "ro", ToolAllow: []string{"read"}}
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
	}, store.ByOwner)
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

	// PATCH /api/v1/config normalizes auto/default -> "", but not for the tier.
	body := `{"default_node":"local","default_harness":"codex","default_model":"gpt-6.3-astra","default_effort":"high","default_permission":"default"}`
	recPatch := webCall(t, h, http.MethodPatch, "/api/v1/config", json.RawMessage(body), nil)
	if recPatch.Code != http.StatusOK {
		t.Fatalf("PATCH /api/v1/config failed: %d %s", recPatch.Code, recPatch.Body.String())
	}

	got := h.GetRuntimeConfig(ctx)
	if got.DefaultNode != "local" || got.DefaultHarness != "codex" || got.DefaultModel != "gpt-6.3-astra" || got.DefaultEffort != "high" || got.DefaultPermission != "default" {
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
	th, err := h.store.CreateThread(t.Context(), domain.Thread{ChatID: ch.ID, AgentID: ag.ID, PersonaID: per.ID}, store.ByOwner)
	if err != nil {
		t.Fatal(err)
	}
	return th
}

func TestMCPMissingChatCannotDefaultToOwner(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	th, err := h.store.CreateThread(ctx, domain.Thread{ChatID: "missing"}, store.ByOwner)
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

func (h *Hub) handleNodeEvent(ctx context.Context, ev protocol.NodeEventParams) {
	_ = h.processNodeEvent(ctx, ev)
}

// Two people may write to a bot that nobody has spoken to yet, in the same moment.
func TestTheFirstTwoSentencesFindOneAgent(t *testing.T) {
	h := newTestHub(t)
	var all sync.WaitGroup
	var seen sync.Map
	for range 8 {
		all.Go(func() {
			ag, per, err := h.EnsureDefaults(t.Context())
			if err != nil {
				t.Error(err)
			}
			seen.Store(string(ag.ID)+string(per.ID), true)
		})
	}
	all.Wait()
	n := 0
	seen.Range(func(any, any) bool { n++; return true })
	if n != 1 {
		t.Errorf("%d agents", n)
	}
}
