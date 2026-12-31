package hub

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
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

func TestPatrolCountsOnlyReportedCharges(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.Local)
	h.SetClock(func() time.Time { return now })
	for range 2 {
		if err := h.noteTurnEnded(ctx, "ses_no_usage", true); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want string) {
		t.Helper()
		found, err := h.RunRSIPatrol(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range found {
			if f.Kind != "budget" {
				continue
			}
			if f.Evidence != want+"另有 2 次没有用量记录。" || strings.Contains(f.Recommendation, "恢复") {
				t.Fatalf("unexpected patrol result: %+v", f)
			}
			return
		}
		t.Fatal("missing budget finding")
	}
	charge := func(amount float64, reported bool) {
		t.Helper()
		if err := h.store.RecordUsage(ctx, domain.UsageEvent{
			SessionID: "ses_cost", ThreadID: "thr_cost", NodeID: "nod_cost", Harness: domain.HarnessCC,
			CreatedAt: now, InputTokens: 10, PrefixReused: true, CostReported: reported, CostUSD: amount,
		}); err != nil {
			t.Fatal(err)
		}
	}
	check("今天还没有上报费用。")
	charge(0, true)
	check("今天已上报费用 $0.0000。")
	charge(0, false)
	check("今天有 1/2 条用量记录上报费用，合计 $0.0000。")
	charge(0.0025, false)
	check("今天有 2/3 条用量记录上报费用，合计 $0.0025。")
}

// Naming conversations and sorting sentences reads little from a cache, however well
// the conversations themselves do.
func TestPatrolJudgesTheCacheByConversations(t *testing.T) {
	h := newTestHub(t)
	note := func(session domain.SessionID, times int, cached bool) {
		t.Helper()
		for range times {
			if err := h.store.RecordUsage(t.Context(), domain.UsageEvent{SessionID: session, Harness: domain.HarnessFake, InputTokens: 10, PrefixReused: cached, CreatedAt: h.now()}); err != nil {
				t.Fatal(err)
			}
		}
	}
	warned := func() bool {
		t.Helper()
		found, err := h.RunRSIPatrol(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return slices.ContainsFunc(found, func(f RSIProposal) bool { return f.Kind == "prefix_reuse" })
	}
	note("ses_long", 3, true)
	for _, purpose := range []domain.SessionID{classifierKey, titleKey, "knowledge-learning", "feishu-archive"} {
		if note(purpose, 9, false); warned() {
			t.Errorf("%s counts as conversations that miss the cache", purpose)
		}
	}
	if note("ses_other", 4, false); !warned() {
		t.Error("nothing is said about conversations that do miss it")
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
	h = restarted(t, h)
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
		ID:        "remote_collab",
		Role:      RoleCollaborator,
		TokenHash: HashPrincipalToken("secret-tok-123"),
	}); err != nil {
		t.Fatal(err)
	}

	// Valid loopback owner with no header remains seamless by default.
	reqLoop := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9740/api/v1/principals", nil)
	reqLoop.RemoteAddr = "127.0.0.1:54321"
	if p, err := h.ResolveRequestPrincipal(ctx, reqLoop); err != nil || p.Role != RoleOwner {
		t.Fatalf("expected seamless loopback owner, got %+v err=%v", p, err)
	}

	// Non-loopback caller without token MUST fail closed.
	reqExt := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9740/api/v1/principals", nil)
	reqExt.RemoteAddr = "10.20.30.40:54321"
	if _, err := h.ResolveRequestPrincipal(ctx, reqExt); err == nil {
		t.Fatal("expected non-loopback unauthenticated request rejected")
	}

	// Token-protected principal without token or wrong token MUST fail closed.
	reqNoTok := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9740/api/v1/principals", nil)
	reqNoTok.RemoteAddr = "127.0.0.1:54321"
	reqNoTok.Header.Set("X-Alex-Principal", "remote_collab")
	if _, err := h.ResolveRequestPrincipal(ctx, reqNoTok); err == nil {
		t.Fatal("expected missing bearer token rejected")
	}

	reqBadTok := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9740/api/v1/principals", nil)
	reqBadTok.RemoteAddr = "127.0.0.1:54321"
	reqBadTok.Header.Set("X-Alex-Principal", "remote_collab")
	reqBadTok.Header.Set("Authorization", "Bearer wrong")
	if _, err := h.ResolveRequestPrincipal(ctx, reqBadTok); err == nil {
		t.Fatal("expected wrong bearer token rejected")
	}

	reqGoodTok := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9740/api/v1/principals", nil)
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
