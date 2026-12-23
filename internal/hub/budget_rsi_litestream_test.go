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
	"github.com/open-alex/alex/internal/say"
)

// Turns that report no usage are pointed out and stop nothing. Only a daily limit
// the owner set, once it is reached, stops automatic work.
func TestBudgetStopsOnlyAtTheDailyLimit(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	t.Cleanup(func() { say.Use("") })
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.Local)
	h.SetClock(func() time.Time { return now })
	sub, unsub := h.Bus().Subscribe()
	defer unsub()
	announced := func() (n int) {
		for {
			select {
			case ev := <-sub:
				if ev.Type == "budget.paused" {
					n++
				}
			default:
				return n
			}
		}
	}

	silent := func() BudgetStatus {
		t.Helper()
		if err := h.noteTurnEnded(ctx, "ses", true); err != nil {
			t.Fatal(err)
		}
		return h.GetBudgetStatus(ctx)
	}
	for range 5 {
		if st := silent(); st.Paused {
			t.Fatalf("stopped for want of usage numbers: %+v", st)
		}
	}
	if _, err := h.UpdateBudgetConfig(ctx, BudgetConfig{DailyCostLimitUSD: 1, MaxConsecutiveUsageUnknown: 3}); err != nil {
		t.Fatal(err)
	}
	if st := silent(); st.Paused || st.ConsecutiveUsageUnknown != 6 || st.TodayUsageUnknownCount != 6 {
		t.Fatalf("%+v", st)
	}
	if st := spend(t, h, 0.25); st.Paused || st.ConsecutiveUsageUnknown != 0 || st.DailySpendUSD != 0.25 {
		t.Fatalf("%+v", st)
	}

	st := spend(t, h, 0.80)
	if !st.Paused || st.PauseReason != "今天已经花了 $1.05，每天的上限是 $1.00" || announced() != 1 {
		t.Fatalf("%+v", st)
	}
	say.Use("en")
	if got := h.GetBudgetStatus(ctx).PauseReason; got != "$1.05 spent today, and the daily limit is $1.00" {
		t.Fatal(got)
	}
	say.Use("")
	ag, _, _ := h.EnsureDefaults(ctx)
	m, _, _ := h.Store().CreateMission(ctx, domain.Mission{AgentID: ag.ID, Title: "Budget Gated"}, "Goal", nil, nil, "owner")
	if res, err := h.InstructMission(ctx, m.ID, MissionInstructRequest{Instruction: "should wait for budget resume"}); err != nil || res.Dispatched {
		t.Fatalf("a mission has to wait: %+v %v", res, err)
	}

	// Going on lasts for another full limit. It must not end with the next turn.
	if st, err := h.ResumeBudget(ctx); err != nil || st.Paused {
		t.Fatalf("%+v %v", st, err)
	}
	if st := spend(t, h, 0.75); st.Paused || st.DailySpendUSD != 1.8 || announced() != 0 {
		t.Fatalf("stopped again at once: %+v", st)
	}
	if st := spend(t, h, 0.5); !st.Paused || announced() != 1 {
		t.Fatalf("went on without end: %+v", st)
	}

	// A higher limit is the other way to go on.
	if st, err := h.UpdateBudgetConfig(ctx, BudgetConfig{DailyCostLimitUSD: 9, MaxConsecutiveUsageUnknown: 3}); err != nil || st.Paused {
		t.Fatalf("%+v %v", st, err)
	}
	if st := spend(t, h, 20); !st.Paused || announced() != 1 {
		t.Fatalf("%+v", st)
	}
	now = now.Add(24 * time.Hour)
	if st := h.GetBudgetStatus(ctx); st.Paused || st.DailySpendUSD != 0 || st.ResumedAtUSD != 0 {
		t.Fatalf("a new day starts at nothing: %+v", st)
	}
}

// The day may have been resumed at more than its records now say: an older
// program counted some turns twice.
func TestResumingAtMoreThanWasSpentStillHoldsTheLimit(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	if _, err := h.UpdateBudgetConfig(ctx, BudgetConfig{DailyCostLimitUSD: 3, MaxConsecutiveUsageUnknown: 3}); err != nil {
		t.Fatal(err)
	}
	old, _ := json.Marshal(BudgetState{DailyDate: h.todayDateStr(), ResumedAtUSD: 6})
	if err := h.Store().SetSystemState(ctx, budgetStateKey, string(old)); err != nil {
		t.Fatal(err)
	}
	if st := spend(t, h, 2); st.Paused {
		t.Fatalf("resumed, and stopped before another full limit: %+v", st)
	}
	if st := spend(t, h, 3); !st.Paused {
		t.Fatalf("another full limit is spent: %+v", st)
	}
}

// A clock that ran ahead for a while leaves reports of days to come.
func TestADayDoesNotCountWhatIsDatedAfterIt(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.Local)
	h.SetClock(func() time.Time { return now.AddDate(0, 1, 0) })
	if _, err := h.UpdateBudgetConfig(ctx, BudgetConfig{DailyCostLimitUSD: 1, MaxConsecutiveUsageUnknown: 3}); err != nil {
		t.Fatal(err)
	}
	if st := spend(t, h, 1.5); !st.Paused {
		t.Fatalf("%+v", st)
	}
	for range 3 {
		h.SetClock(func() time.Time { return now })
		if st := h.GetBudgetStatus(ctx); st.Paused || st.DailySpendUSD != 0 {
			t.Fatalf("%s counts a report of next month: %+v", now.Format("01-02"), st)
		}
		now = now.AddDate(0, 0, 1)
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
