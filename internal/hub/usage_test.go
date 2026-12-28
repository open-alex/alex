package hub

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// spent has the device report what an executor says it used.
func (d *stopDevice) spent(cmd protocol.DispatchCommandParams, used map[string]any) {
	d.t.Helper()
	d.event(cmd.SessionID, protocol.EventUsageReported, ending(cmd, used))
}

// footer is what stands under a conversation.
func footer(t *testing.T, h *Hub, tid domain.ThreadID) store.SessionUsageSummary {
	t.Helper()
	w := webCall(t, h, "GET", "/api/v1/threads/"+string(tid), nil, nil)
	var v struct {
		Usage store.SessionUsageSummary `json:"session_usage"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	return v.Usage
}

// wantSpent checks the three places that show a cost: under the conversation, on
// the usage page and in the day's budget.
func wantSpent(t *testing.T, h *Hub, tid domain.ThreadID, turns, input int64, usd float64) {
	t.Helper()
	foot := footer(t, h, tid)
	rep, err := h.store.GetTelemetryUsage(t.Context(), "7d", h.now().Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	day := h.GetBudgetStatus(t.Context()).DailySpendUSD
	if foot.Turns != turns || foot.InputTokens != input || rep.Totals.InputTokens != input {
		t.Errorf("%d turns with %d tokens in, %d on the usage page; want %d with %d", foot.Turns, foot.InputTokens, rep.Totals.InputTokens, turns, input)
	}
	for where, got := range map[string]float64{"conversation": foot.CostUSD, "usage page": rep.Totals.TotalCostUSD, "budget": day} {
		if math.Abs(got-usd) > 1e-9 {
			t.Errorf("$%.4f on the %s, want $%.4f", got, where, usd)
		}
	}
}

// spend has a turn cost this much, from an executor that prices every request.
func spend(t *testing.T, h *Hub, usd float64) BudgetStatus {
	t.Helper()
	if err := h.store.RecordUsage(t.Context(), domain.UsageEvent{Harness: domain.HarnessPi, CostUSD: usd, CreatedAt: h.now()}); err != nil {
		t.Fatal(err)
	}
	if err := h.noteUsageReported(t.Context(), "ses"); err != nil {
		t.Fatal(err)
	}
	return h.GetBudgetStatus(t.Context())
}

func claudeSaid(total float64) map[string]any {
	return map[string]any{"input_tokens": 10, "output_tokens": 5, "cost_usd": total}
}

// Old devices wrote zero even when the executor supplied no price. The
// presence flag can disambiguate a numeric zero, never supply one by itself.
func TestUsageCostPresenceFromDevice(t *testing.T) {
	h, mac := ownerDesk(t)
	chat(t, h, "核对用量", map[string]string{"harness": "pi"})
	cmd := mac.dispatched(1)
	for i, tc := range []struct {
		name   string
		fields map[string]any
		usd    float64
		known  bool
	}{
		{"old zero", map[string]any{"cost_usd": 0}, 0, false},
		{"old priced", map[string]any{"cost_usd": 0.25}, 0.25, true},
		{"reported zero", map[string]any{"cost_usd": 0, "cost_reported": true}, 0, true},
		{"unknown", map[string]any{"cost_usd": 0, "cost_reported": false}, 0, false},
		{"flag only", map[string]any{"cost_reported": true}, 0, false},
		{"null", map[string]any{"cost_usd": nil, "cost_reported": true}, 0, false},
		{"string", map[string]any{"cost_usd": "0", "cost_reported": true}, 0, false},
		{"invalid flag", map[string]any{"cost_usd": 0, "cost_reported": "true"}, 0, false},
		{"negative", map[string]any{"cost_usd": -2, "cost_reported": true}, 0, false},
		{"new priced", map[string]any{"cost_usd": 0.5, "cost_reported": true}, 0.5, true},
	} {
		tc.fields["input_tokens"] = i + 1
		mac.spent(cmd, tc.fields)
		var usd float64
		var known bool
		err := h.store.Reader().QueryRowContext(t.Context(), "SELECT cost_usd,cost_reported FROM usage_events WHERE command_id=? AND input_tokens=?", cmd.CommandID, i+1).Scan(&usd, &known)
		if err != nil || usd != tc.usd || known != tc.known {
			t.Errorf("%s: got (%g,%t), want (%g,%t): %v", tc.name, usd, known, tc.usd, tc.known, err)
		}
	}
	mac.done(cmd)
	if day := h.GetBudgetStatus(t.Context()).DailySpendUSD; day != 0.75 {
		t.Errorf("invalid amounts changed the budget: %g", day)
	}
}

// Claude says after every turn what the whole conversation has cost, also after one
// the owner stopped. A turn that had to be killed says nothing, or only what its
// requests took in: the next total goes on from the one before it, and what the
// killed turn cost is in none. Recorded with Claude 2.1.354 on 2026-12-23.
func TestCostAfterAStoppedTurn(t *testing.T) {
	type said struct {
		in, read, write, out int64
		usd                  float64
	}
	killed := []said{{2, 14552, 12116, 4, 0.0635784}, {}, {4, 26760, 344, 341, 0.0774864}}
	for name, turns := range map[string][]said{
		"stopped":                          {{2, 0, 26662, 13, 0.133578}, {4, 26662, 101, 236, 0.1441514}, {4, 26763, 382, 230, 0.15603}},
		"killed":                           killed,
		"killed, but its request is known": {killed[0], {4, 26668, 92, 0, 0}, killed[2]},
	} {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			var res SendResult
			var native domain.SessionID
			var reports, input int64
			var usd float64
			for i, u := range turns {
				if i == 0 {
					res = chat(t, h, "看一下 README", map[string]string{"harness": "cc"})
				} else {
					tell(t, h, res.ThreadID, "再看一遍", nil)
				}
				cmd := mac.dispatched(i + 1)
				if i == 0 {
					native = cmd.SessionID
				} else if cmd.SessionID != native {
					t.Fatal("not the same native session, this case shows nothing")
				}
				if i == 1 {
					mustStop(t, h, res.ThreadID, "正在停止")
				}
				if u != (said{}) {
					mac.spent(cmd, map[string]any{"input_tokens": u.in, "cached_tokens": u.read, "cache_write": u.write, "output_tokens": u.out, "cost_usd": u.usd})
					reports, input, usd = reports+1, input+u.in+u.read+u.write, max(usd, u.usd)
				}
				if i == 1 {
					mac.killed(cmd)
				} else {
					mac.done(cmd)
				}
				wantSpent(t, h, res.ThreadID, reports, input, usd)
			}
		})
	}
}

// What the first executor used does not vanish when another one takes over.
func TestCostAfterAnotherExecutorTakesOver(t *testing.T) {
	h, mac := ownerDesk(t)
	res := chat(t, h, "看一下 README", map[string]string{"harness": "cc"})
	cmd := mac.dispatched(1)
	mac.spent(cmd, map[string]any{"input_tokens": 1000, "output_tokens": 10, "cost_usd": 0.5})
	mac.done(cmd)
	for i, used := range []map[string]any{
		{"input_tokens": 20, "output_tokens": 1},
		{"input_tokens": 25, "cached_tokens": 18, "output_tokens": 3}, // the conversation's, as Antigravity counts
	} {
		mustSend(t, h, map[string]any{"prompt": "再看", "thread_id": res.ThreadID, "node": "mac", "harness": "agy"})
		cmd = mac.dispatched(i + 2)
		mac.spent(cmd, used)
		mac.done(cmd)
	}
	wantSpent(t, h, res.ThreadID, 3, 1000+20+5+18, 0.5)
}

// A new native session counts from nothing, however large its first total is.
func TestCostAfterStartingOver(t *testing.T) {
	h, mac := ownerDesk(t)
	res := chat(t, h, "看一下 README", map[string]string{"harness": "cc"})
	cmd := mac.dispatched(1)
	mac.spent(cmd, claudeSaid(0.30))
	mac.done(cmd)
	mustSend(t, h, map[string]any{"prompt": "从头来", "thread_id": res.ThreadID, "harness": "cc", "force_new_session": true})
	next := mac.dispatched(2)
	if next.SessionID == cmd.SessionID {
		t.Fatal("still the same native session, this case shows nothing")
	}
	mac.spent(next, claudeSaid(0.40))
	mac.done(next)
	wantSpent(t, h, res.ThreadID, 2, 20, 0.70)
}

// A total that is smaller than the one before began again. The usage page counts
// how often that happened, as it also is what a changed way of counting looks like.
func TestCostAfterTheTotalBeganAgain(t *testing.T) {
	h, mac := ownerDesk(t)
	res := chat(t, h, "看一下 README", map[string]string{"harness": "cc"})
	for i, total := range []float64{0.30, 0.05, 0.08} {
		if i > 0 {
			tell(t, h, res.ThreadID, "再看一遍", nil)
		}
		cmd := mac.dispatched(i + 1)
		mac.spent(cmd, claudeSaid(total))
		mac.done(cmd)
	}
	wantSpent(t, h, res.ThreadID, 3, 30, 0.38)
	if w := webCall(t, h, "GET", "/api/v1/telemetry/usage?range=7d", nil, nil); !strings.Contains(w.Body.String(), `"restarts":1`) {
		t.Fatalf("%s", w.Body)
	}
}

// The daily limit stops automatic work at what was really spent, and going on
// lasts for another full limit.
func TestBudgetCountsEachClaudeTurnOnce(t *testing.T) {
	h, mac := ownerDesk(t)
	if _, err := h.UpdateBudgetConfig(t.Context(), BudgetConfig{DailyCostLimitUSD: 0.35}); err != nil {
		t.Fatal(err)
	}
	res := chat(t, h, "看一下 README", map[string]string{"harness": "cc"})
	n := 0
	turn := func(paused bool, day float64, totals ...float64) {
		t.Helper()
		if n++; n > 1 {
			tell(t, h, res.ThreadID, "再看一遍", nil)
		}
		cmd := mac.dispatched(n)
		for _, total := range totals {
			mac.spent(cmd, claudeSaid(total))
		}
		mac.done(cmd)
		if st := h.GetBudgetStatus(t.Context()); st.Paused != paused || math.Abs(st.DailySpendUSD-day) > 1e-9 {
			t.Fatalf("after turn %d: paused %t at $%.2f, want %t at $%.2f", n, st.Paused, st.DailySpendUSD, paused, day)
		}
	}
	turn(false, 0.10, 0.10)
	turn(false, 0.20, 0.20)
	turn(false, 0.30, 0.30)
	turn(true, 0.40, 0.33, 0.40) // work it had left running got a report of its own
	if _, err := h.ResumeBudget(t.Context()); err != nil {
		t.Fatal(err)
	}
	turn(false, 0.70, 0.70)
	turn(true, 0.80, 0.80)
}

// What was spent counts from the moment it was reported: the Hub may start again before
// the turn ends, and a report may come after its end.
func TestBudgetCountsWhateverWasReported(t *testing.T) {
	for name, play := range map[string]func(*Hub, *stopDevice, protocol.DispatchCommandParams) *Hub{
		"the Hub starts again before the turn ends": func(h *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams) *Hub {
			mac.spent(cmd, claudeSaid(0.12))
			h = rebootHub(t, h, mac, cmd.SessionID)
			mac.done(cmd)
			return h
		},
		"the report comes after the end": func(h *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams) *Hub {
			mac.done(cmd)
			mac.spent(cmd, claudeSaid(0.12))
			return h
		},
	} {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			if _, err := h.UpdateBudgetConfig(t.Context(), BudgetConfig{DailyCostLimitUSD: 0.10}); err != nil {
				t.Fatal(err)
			}
			chat(t, h, "看一下 README", map[string]string{"harness": "cc"})
			h = play(h, mac, mac.dispatched(1))
			if st := h.GetBudgetStatus(t.Context()); !st.Paused || math.Abs(st.DailySpendUSD-0.12) > 1e-9 {
				t.Fatalf("paused %t at $%.2f", st.Paused, st.DailySpendUSD)
			}
		})
	}
}

// The day is the owner's, and a total that runs on past midnight belongs to the new
// day only with what was added there.
func TestBudgetDayBeginsAtLocalMidnight(t *testing.T) {
	h, mac := ownerDesk(t)
	now := time.Date(2026, 12, 23, 23, 50, 0, 0, time.Local)
	h.SetClock(func() time.Time { return now })
	res := chat(t, h, "看一下 README", map[string]string{"harness": "cc"})
	for i, total := range []float64{0.10, 0.25} {
		if i > 0 {
			now = now.Add(20 * time.Minute)
			tell(t, h, res.ThreadID, "再看一遍", nil)
		}
		cmd := mac.dispatched(i + 1)
		mac.spent(cmd, claudeSaid(total))
		mac.done(cmd)
	}
	if st := h.GetBudgetStatus(t.Context()); math.Abs(st.DailySpendUSD-0.15) > 1e-9 || st.DailyDate != "2026-12-24" {
		t.Fatalf("$%.2f on %s, want $0.15", st.DailySpendUSD, st.DailyDate)
	}
}

// A new limit is about the whole day, also when automatic work was allowed to go on
// before. Only a limit that was raised, and not by enough, leaves that as it is.
func TestNewLimitCountsAtOnce(t *testing.T) {
	h, mac := ownerDesk(t)
	set := func(limit float64, paused bool) {
		t.Helper()
		if st, err := h.UpdateBudgetConfig(t.Context(), BudgetConfig{DailyCostLimitUSD: limit}); err != nil || st.Paused != paused {
			t.Fatalf("limit $%.2f: paused %t, want %t (%v)", limit, st.Paused, paused, err)
		}
	}
	resume := func() {
		t.Helper()
		if st, err := h.ResumeBudget(t.Context()); err != nil || st.Paused {
			t.Fatalf("%+v %v", st, err)
		}
	}
	set(0.35, false)
	chat(t, h, "看一下 README", map[string]string{"harness": "cc"})
	cmd := mac.dispatched(1)
	mac.spent(cmd, claudeSaid(0.40))
	mac.done(cmd)
	resume()
	set(0.35, false) // saved once more as it was
	set(0.20, true)
	resume()
	set(0.30, false)
	set(1, false)
	set(0.40, true)
}

// How full the context is: what the running executor said last, or nothing.
func TestContextShowsOnlyWhatWasReported(t *testing.T) {
	h, mac := ownerDesk(t)
	res := chat(t, h, "看一下 README", map[string]string{"harness": "cc"})
	cmd := mac.dispatched(1)
	for _, tokens := range []int64{30_000, 50_000} { // two requests of one turn
		mac.spent(cmd, map[string]any{"input_tokens": tokens, "output_tokens": 5, "context_tokens": tokens, "context_window": 200_000})
	}
	mac.done(cmd)
	if u := footer(t, h, res.ThreadID); u.LatestInputTokens != 50_000 || u.ContextWindow != 200_000 || u.ContextRatio != 0.25 {
		t.Fatalf("%+v, want 50000 of 200000", u)
	}
	mustSend(t, h, map[string]any{"prompt": "再看", "thread_id": res.ThreadID, "node": "mac", "harness": "agy"})
	cmd = mac.dispatched(2)
	mac.spent(cmd, map[string]any{"input_tokens": 9000, "output_tokens": 5})
	mac.done(cmd)
	if u := footer(t, h, res.ThreadID); u.Turns != 3 || u.LatestInputTokens != 0 || u.ContextWindow != 0 || u.ContextRatio != 0 {
		t.Fatalf("%+v, want three reports and no context for an executor that does not say", u)
	}
}

// These sessions are reporting labels, not one ongoing Claude conversation.
func TestCostOfIndependentQuestions(t *testing.T) {
	h := newTestHub(t)
	prices := make(chan any, 5)
	mac := newStopDevice(t, h, "costs", func(d *stopDevice, _ *domain.Node) {
		d.version = "test"
		d.answer = func(m protocol.WireMessage) any {
			if m.Method != protocol.MethodAskOnce {
				return nil
			}
			return map[string]any{"text": "OK", "model": "small", "input_tokens": 10, "cost_usd": <-prices}
		}
	})
	candidate := ClassifierCandidate{ModelCandidate: domain.ModelCandidate{Harness: domain.HarnessCC, Model: "small"}}
	for _, purpose := range []domain.SessionID{classifierKey, titleKey} {
		for _, cost := range []any{0.20, 0.30, 0, nil, "wrong"} {
			prices <- cost
			_, err := askExecutor(t.Context(), h, mac.id, candidate, purpose, "核对这句话", 3*time.Second)
			if (err != nil) != (cost == "wrong") {
				t.Fatalf("price %v: %v", cost, err)
			}
		}
		summary, err := h.store.GetThreadUsageSummary(t.Context(), "", purpose)
		if err != nil || summary.CostUSD != 0.50 || summary.CostReports != 3 || summary.Turns != 5 {
			t.Fatalf("%s: %+v %v", purpose, summary, err)
		}
	}
	if got := h.GetBudgetStatus(t.Context()); got.DailySpendUSD != 1 || got.CostReports != 6 || got.CostRecords != 10 {
		t.Fatalf("budget %+v", got)
	}
}

func TestCostOfGroupRooms(t *testing.T) {
	g := newGroupTown(t, func(q protocol.OutsiderParams) protocol.OutsiderResult {
		result := repeats(q)
		price := 0.2
		switch wordsOf(q) {
		case "核对第二份":
			price = 0.4
		case "核对第三份":
			price = 0.6
			result.Ref = "new-room"
		case "核对第四份":
			price = 0.7
			result.Ref = "new-room"
		}
		result.CostUSD = &price
		return result
	})
	onlyThese(t, g.h, domain.HarnessCC)
	first := g.ask(saying{text: "核对第一份"})
	g.hears(first, "答：核对第一份")
	original := g.question(1).Turn
	if original.Harness != domain.HarnessCC {
		t.Fatalf("want cumulative price test with Claude, got %s", original.Harness)
	}
	for i, words := range []string{"核对第二份", "核对第三份", "核对第四份"} {
		id := g.ask(saying{text: words, root: first})
		g.hears(id, "答："+words)
		if got := g.question(i + 2).Turn.SessionID; got != original.SessionID {
			t.Fatal("expected one logical session")
		}
	}
	sum, err := g.h.store.GetThreadUsageSummary(t.Context(), original.ThreadID, original.SessionID)
	if err != nil || sum.CostReports != 4 || math.Abs(sum.CostUSD-1.1) > 1e-8 {
		t.Fatalf("%+v %v", sum, err)
	}
	var leaked int
	if err := g.h.store.Reader().QueryRowContext(t.Context(), `SELECT count(*) FROM usage_events WHERE cost_scope LIKE '%new-room%' OR cost_scope LIKE '%ref_%'`).Scan(&leaked); err != nil || leaked != 0 {
		t.Fatalf("raw executor reference in ledger: %d %v", leaked, err)
	}
}
