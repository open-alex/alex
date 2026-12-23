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

func claudeSaid(total float64) map[string]any {
	return map[string]any{"input_tokens": 10, "output_tokens": 5, "cost_usd": total}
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
