package hub

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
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

	for range 5 {
		if st, just := h.RecordTurnUsageAccounting(ctx, false, 0); just || st.Paused {
			t.Fatalf("stopped for want of usage numbers: %+v", st)
		}
	}
	if _, err := h.UpdateBudgetConfig(ctx, BudgetConfig{DailyCostLimitUSD: 1, MaxConsecutiveUsageUnknown: 3}); err != nil {
		t.Fatal(err)
	}
	if st, just := h.RecordTurnUsageAccounting(ctx, false, 0); just || st.Paused || st.ConsecutiveUsageUnknown != 6 || st.TodayUsageUnknownCount != 6 {
		t.Fatalf("%+v", st)
	}
	if st, _ := h.RecordTurnUsageAccounting(ctx, true, 0.25); st.Paused || st.ConsecutiveUsageUnknown != 0 || st.DailySpendUSD != 0.25 {
		t.Fatalf("%+v", st)
	}

	st, just := h.RecordTurnUsageAccounting(ctx, true, 0.80)
	if !just || !st.Paused || st.PauseReason != "今天已经花了 $1.05，每天的上限是 $1.00" || announced() != 1 {
		t.Fatalf("%+v just=%v", st, just)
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
	if st, just := h.RecordTurnUsageAccounting(ctx, true, 0.75); just || st.Paused || st.DailySpendUSD != 1.8 {
		t.Fatalf("stopped again at once: %+v", st)
	}
	if st, just := h.RecordTurnUsageAccounting(ctx, true, 0.5); !just || !st.Paused {
		t.Fatalf("went on without end: %+v", st)
	}

	// A higher limit is the other way to go on.
	if st, err := h.UpdateBudgetConfig(ctx, BudgetConfig{DailyCostLimitUSD: 9, MaxConsecutiveUsageUnknown: 3}); err != nil || st.Paused {
		t.Fatalf("%+v %v", st, err)
	}
	if st, just := h.RecordTurnUsageAccounting(ctx, true, 20); !just || !st.Paused {
		t.Fatalf("%+v", st)
	}
	now = now.Add(24 * time.Hour)
	if st := h.GetBudgetStatus(ctx); st.Paused || st.DailySpendUSD != 0 || st.ResumedAtUSD != 0 {
		t.Fatalf("a new day starts at nothing: %+v", st)
	}
}

// What a look at the Hub's own counters turns up is there to read. Nothing
// happens after agreeing to it, so nobody is asked to.
func TestPatrolTellsWithoutAsking(t *testing.T) {
	h, cmds := ownerSite(t)
	ctx := t.Context()
	for range 3 {
		if err := h.store.RecordUsage(ctx, domain.UsageEvent{SessionID: "ses_rsi", ThreadID: "thr_rsi", NodeID: "nod_rsi", Harness: domain.HarnessCC, Model: "model-x", InputTokens: 100}); err != nil {
			t.Fatal(err)
		}
		h.circuit.RecordFailure("nod_rsi", domain.HarnessCC, domain.ErrRateLimit, "429")
	}
	for range 2 { // it says what is so now, not only what is new
		found, err := h.RunRSIPatrol(ctx)
		if err != nil || len(found) != 2 {
			t.Fatalf("%+v %v", found, err)
		}
		if shown, err := h.ListRSIProposals(ctx); err != nil || !reflect.DeepEqual(shown, found) {
			t.Fatalf("the page shows %+v, not %+v: %v", shown, found, err)
		}
	}
	if p := board(t, h); len(p.Owner) != 0 {
		t.Fatalf("waits for the owner: %+v", p.Owner)
	}
	if list, err := h.store.ListApprovals(ctx, ""); err != nil || len(list) != 0 {
		t.Fatalf("%+v %v", list, err)
	}
	h.circuit.RecordSuccess("nod_rsi", domain.HarnessCC)
	speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "查一下慢查询"}, viaLocal)
	fails(t, h, nextDispatch(t, cmds), domain.ErrProtocol, "broken pipe")
	found, err := h.RunRSIPatrol(ctx)
	if err != nil || len(found) != 3 || !strings.HasPrefix(found[1].Title, "TestNode ") || found[2].Kind != "error_spike" || !strings.HasPrefix(found[2].Evidence, "1 件") {
		t.Fatalf("says something else than what is so now: %+v %v", found, err)
	}
}

// An older version put them up for approval.
func TestOldPatrolRequestsAreWithdrawn(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	old, err := h.store.CreateApproval(ctx, domain.Approval{Kind: ApprovalKindRSIProposal, Payload: `{"id":"rsi_1","title":"Prompt cache prefix reuse below 50%"}`, CreatedAt: h.now(), ExpiresAt: h.now().Add(24 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	h.expireApprovals(ctx)
	if p := board(t, h); len(p.Owner) != 0 {
		t.Fatalf("waits for the owner: %+v", p.Owner)
	}
	if list, err := h.store.ListApprovals(ctx, "pending"); err != nil || len(list) != 0 {
		t.Fatalf("%+v %v", list, err)
	}
	if err := h.ResolveApproval(ctx, old.ID, true, "owner", ""); err == nil {
		t.Fatal("still takes an answer")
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
