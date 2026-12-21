package hub

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

func TestBudgetDailyCapAndUsageUnknownAutoPause(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	h.SetClock(func() time.Time { return now })

	sub, unsub := h.Bus().Subscribe()
	defer unsub()

	// Configure daily limit $1.00 and max consecutive usage_unknown = 3.
	st, err := h.UpdateBudgetConfig(ctx, BudgetConfig{
		DailyCostLimitUSD:          1.0,
		MaxConsecutiveUsageUnknown: 3,
	})
	if err != nil || st.Paused {
		t.Fatalf("unexpected initial budget: %+v err=%v", st, err)
	}

	// 2 consecutive usage_unknown -> still active.
	_, p1 := h.RecordTurnUsageAccounting(ctx, false, 0)
	_, p2 := h.RecordTurnUsageAccounting(ctx, false, 0)
	if p1 || p2 {
		t.Fatal("expected active before 3rd consecutive usage_unknown")
	}
	// A known-usage turn resets the consecutive counter.
	sReset, pReset := h.RecordTurnUsageAccounting(ctx, true, 0.25)
	if pReset || sReset.ConsecutiveUsageUnknown != 0 || sReset.DailySpendUSD != 0.25 {
		t.Fatalf("expected reset on known usage, got %+v", sReset)
	}
	// Now 3 consecutive usage_unknown -> auto-paused!
	h.RecordTurnUsageAccounting(ctx, false, 0)
	h.RecordTurnUsageAccounting(ctx, false, 0)
	sPaused, justPaused := h.RecordTurnUsageAccounting(ctx, false, 0)
	if !justPaused || !sPaused.Paused || !strings.Contains(sPaused.PauseReason, "usage_unknown") {
		t.Fatalf("expected auto-pause on 3rd usage_unknown, got %+v justPaused=%v", sPaused, justPaused)
	}

	// Verify budget.paused SSE event was emitted.
	var sawPaused bool
	for drain := true; drain; {
		select {
		case ev := <-sub:
			if ev.Type == "budget.paused" {
				sawPaused = true
			}
		default:
			drain = false
		}
	}
	if !sawPaused {
		t.Fatal("expected budget.paused SSE event")
	}

	// Mission mailbox dispatch MUST be paused when budget is paused.
	ag, _, _ := h.EnsureDefaults(ctx)
	m, _, _ := h.Store().CreateMission(ctx, domain.Mission{AgentID: ag.ID, Title: "Budget Gated"}, "Goal", nil, nil, "owner")
	res, err := h.InstructMission(ctx, m.ID, MissionInstructRequest{Instruction: "should wait for budget resume"})
	if err != nil {
		t.Fatalf("InstructMission should queue safely while budget paused: %v", err)
	}
	if res.Dispatched {
		t.Fatalf("expected mission dispatch blocked while budget paused, got %+v", res)
	}

	// Resume clears pause and resets consecutive counter.
	resumed, err := h.ResumeBudget(ctx)
	if err != nil || resumed.Paused || resumed.ConsecutiveUsageUnknown != 0 {
		t.Fatalf("unexpected resumed budget: %+v err=%v", resumed, err)
	}

	// Daily USD cap auto-pause.
	sCap, justCap := h.RecordTurnUsageAccounting(ctx, true, 0.80)
	if !justCap || !sCap.Paused || !strings.Contains(sCap.PauseReason, "daily cost limit") {
		t.Fatalf("expected daily cost cap pause, got %+v justCap=%v", sCap, justCap)
	}

	// Day rollover clears cost-limit pause automatically.
	now = now.Add(24 * time.Hour)
	nextDay := h.GetBudgetStatus(ctx)
	if nextDay.Paused || nextDay.DailySpendUSD != 0 {
		t.Fatalf("expected cost pause cleared on day rollover, got %+v", nextDay)
	}
}

func TestRSIPatrolGatedByApprovalAndNoSelfMod(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()

	// Seed low prefix reuse + open circuit breaker + alert.
	for range 3 {
		_ = h.Store().RecordUsage(ctx, domain.UsageEvent{
			SessionID:    "ses_rsi",
			ThreadID:     "thr_rsi",
			NodeID:       "nod_rsi",
			Harness:      domain.HarnessCC,
			Model:        "model-x",
			InputTokens:  100,
			PrefixReused: false,
		})
	}
	for range 3 {
		h.Circuit().RecordFailure("nod_rsi", domain.HarnessCC, domain.ErrRateLimit, "429")
	}
	h.mu.Lock()
	h.alerts = append(h.alerts, "ses_rsi: rate limit")
	h.mu.Unlock()

	created, err := h.RunRSIPatrol(ctx)
	if err != nil {
		t.Fatalf("RunRSIPatrol: %v", err)
	}
	if len(created) < 3 {
		t.Fatalf("expected >=3 proposals (prefix_reuse, circuit_breaker, error_spike), got %+v", created)
	}
	// Running patrol again MUST NOT duplicate pending proposals of the same kind.
	dup, err := h.RunRSIPatrol(ctx)
	if err != nil || len(dup) != 0 {
		t.Fatalf("expected 0 duplicate pending proposals, got %d err=%v", len(dup), err)
	}

	// Every proposal MUST be gated by Approval(kind="rsi_proposal").
	aprs, err := h.Store().ListApprovals(ctx, "pending")
	if err != nil || len(aprs) < 3 {
		t.Fatalf("expected pending rsi_proposal approvals, got %d err=%v", len(aprs), err)
	}
	var sawKind bool
	for _, a := range aprs {
		if a.Kind == ApprovalKindRSIProposal {
			sawKind = true
		}
	}
	if !sawKind {
		t.Fatal("missing ApprovalKindRSIProposal approval record")
	}

	// Resolve one proposal via HTTP endpoint.
	handler := h.Handler()
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:9740/api/v1/rsi/proposals/"+created[0].ID+"/resolve", bytes.NewBufferString(`{"approved":true,"resolver":"owner","note":"ack"}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("resolve RSI proposal HTTP %d: %s", rec.Code, rec.Body.String())
	}
	var resolved RSIProposal
	if err := json.Unmarshal(rec.Body.Bytes(), &resolved); err != nil {
		t.Fatal(err)
	}
	if resolved.Status != "approved" || resolved.Resolver != "owner" {
		t.Fatalf("unexpected resolved proposal: %+v", resolved)
	}
}

func TestLitestreamConfigExcludesSAG2AndGracefulProbe(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()

	if _, err := RenderLitestreamYAML("/tmp/hub/cache/sag2.db", LitestreamConfig{ReplicaURL: "file:///tmp/rep"}); err == nil {
		t.Fatal("expected RenderLitestreamYAML to refuse sag2.db")
	}

	outsidePath := filepath.Join(t.TempDir(), "escape.yml")
	if _, err := h.SaveLitestreamConfig(ctx, LitestreamConfig{
		Enabled:    true,
		ReplicaURL: "file://" + filepath.Join(t.TempDir(), "replica"),
		ConfigPath: outsidePath,
	}); err == nil {
		t.Fatal("expected SaveLitestreamConfig to reject path outside hub dir")
	}

	st, err := h.SaveLitestreamConfig(ctx, LitestreamConfig{
		Enabled:    true,
		ReplicaURL: "file://" + filepath.Join(t.TempDir(), "replica"),
	})
	if err != nil {
		t.Fatalf("SaveLitestreamConfig: %v", err)
	}
	if !st.ConfigExists || len(st.ExcludedPaths) == 0 || !strings.Contains(st.ExcludedPaths[0], "sag2.db") {
		t.Fatalf("unexpected litestream status: %+v", st)
	}
	raw, err := os.ReadFile(st.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "alex.db") || !strings.Contains(string(raw), "EXCLUDED") {
		t.Fatalf("unexpected litestream.yml content:\n%s", string(raw))
	}
}

func TestPrincipalBearerTokenAndStrictMode(t *testing.T) {
	h := newTestHub(t)
	h.cfg.ListenAddr = "0.0.0.0:9740"
	ctx := t.Context()
	owner := Principal{ID: "owner", Role: RoleOwner}

	if _, err := h.UpsertPrincipal(ctx, owner, Principal{
		ID:             "remote_collab",
		Role:           RoleCollaborator,
		TokenHash:      HashPrincipalToken("secret-tok-123"),
		AllowedPlugins: []string{"safe-pl"},
	}); err != nil {
		t.Fatal(err)
	}

	// Valid loopback owner with no header remains seamless by default.
	reqLoop := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9740/api/v1/plugins", nil)
	reqLoop.RemoteAddr = "127.0.0.1:54321"
	if p, err := h.ResolveRequestPrincipal(ctx, reqLoop); err != nil || p.Role != RoleOwner {
		t.Fatalf("expected seamless loopback owner, got %+v err=%v", p, err)
	}

	// Non-loopback caller without token MUST fail closed.
	reqExt := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9740/api/v1/plugins", nil)
	reqExt.RemoteAddr = "10.20.30.40:54321"
	if _, err := h.ResolveRequestPrincipal(ctx, reqExt); err == nil {
		t.Fatal("expected non-loopback unauthenticated request rejected")
	}

	// Token-protected principal without token or wrong token MUST fail closed.
	reqNoTok := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9740/api/v1/plugins", nil)
	reqNoTok.RemoteAddr = "127.0.0.1:54321"
	reqNoTok.Header.Set("X-Alex-Principal", "remote_collab")
	if _, err := h.ResolveRequestPrincipal(ctx, reqNoTok); err == nil {
		t.Fatal("expected missing bearer token rejected")
	}

	reqBadTok := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9740/api/v1/plugins", nil)
	reqBadTok.RemoteAddr = "127.0.0.1:54321"
	reqBadTok.Header.Set("X-Alex-Principal", "remote_collab")
	reqBadTok.Header.Set("Authorization", "Bearer wrong")
	if _, err := h.ResolveRequestPrincipal(ctx, reqBadTok); err == nil {
		t.Fatal("expected wrong bearer token rejected")
	}

	reqGoodTok := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9740/api/v1/plugins", nil)
	reqGoodTok.RemoteAddr = "10.20.30.40:54321"
	reqGoodTok.Header.Set("X-Alex-Principal", "remote_collab")
	reqGoodTok.Header.Set("Authorization", "Bearer secret-tok-123")
	if p, err := h.ResolveRequestPrincipal(ctx, reqGoodTok); err != nil || p.ID != "remote_collab" {
		t.Fatalf("expected valid token accepted, got %+v err=%v", p, err)
	}

	// Enabling strict mode rejects even loopback headerless requests.
	h.SetRequirePrincipalAuth(true)
	if _, err := h.ResolveRequestPrincipal(ctx, reqLoop); err == nil {
		t.Fatal("expected strict mode to reject headerless loopback request")
	}
}

func TestDailyPatrolSurvivesRestartAndExpiry(t *testing.T) {
	ctx := t.Context()
	h := newTestHub(t)
	now := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	h.SetClock(clock)
	h.alerts = []string{"qa"}
	if err := h.tickRSI(ctx); err != nil {
		t.Fatal(err)
	}
	list, err := h.ListRSIProposals(ctx)
	if err != nil || len(list) != 1 || list[0].Status != "pending" {
		t.Fatalf("initial: %v %v", list, err)
	}
	// Simulate losing the cache write, then restarting with a fresh scheduler.
	if err := h.store.SetSystemState(ctx, rsiProposalsKey, "[]"); err != nil {
		t.Fatal(err)
	}
	h = New(h.store, h.vault, Config{})
	h.SetClock(clock)
	h.alerts = []string{"qa"}
	now = now.Add(23 * time.Hour)
	if err := h.tickRSI(ctx); err != nil {
		t.Fatal(err)
	}
	last, _ := h.store.GetSystemState(ctx, rsiLastPatrolKey)
	if last != now.Add(-23*time.Hour).Format(time.RFC3339Nano) {
		t.Fatalf("early tick: %s", last)
	}
	now = now.Add(time.Hour)
	h.expireApprovals(ctx)
	if err := h.tickRSI(ctx); err != nil {
		t.Fatal(err)
	}
	after, err := h.ListRSIProposals(ctx)
	if err != nil || len(after) != 2 || after[0].ID != list[0].ID || after[0].Status != "expired" || after[1].Status != "pending" {
		t.Fatalf("after restart: %v %v", after, err)
	}
	if err := h.ResolveApproval(ctx, after[0].ApprovalID, true, "owner", ""); err == nil {
		t.Fatal("stale approval accepted")
	}
}
