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

// Claude says after every turn what the whole conversation has cost. A turn the
// owner stopped has no total, at most the input of its requests. Its cost shows in the
// next total if Claude kept it.
func TestCostAfterAStoppedTurn(t *testing.T) {
	for _, input := range []int64{0, 24_146} {
		h, mac := ownerDesk(t)
		res := chat(t, h, "看一下 README", map[string]string{"harness": "cc"})
		first := mac.dispatched(1)
		mac.spent(first, claudeSaid(0.10))
		mac.done(first)

		tell(t, h, res.ThreadID, "再看一遍", nil)
		stopped, turns := mac.dispatched(2), int64(1)
		mustStop(t, h, res.ThreadID, "正在停止")
		if input > 0 {
			mac.spent(stopped, map[string]any{"input_tokens": input})
			turns++
		}
		mac.killed(stopped)
		wantSpent(t, h, res.ThreadID, turns, 10+input, 0.10)

		tell(t, h, res.ThreadID, "只看第一段", nil)
		third := mac.dispatched(3)
		if third.SessionID != first.SessionID {
			t.Fatal("not the same native session, this case shows nothing")
		}
		mac.spent(third, claudeSaid(0.25))
		mac.done(third)
		wantSpent(t, h, res.ThreadID, turns+1, 20+input, 0.25)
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
