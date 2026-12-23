package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/open-alex/alex/internal/say"
)

const (
	budgetConfigKey = "budget_config"
	budgetStateKey  = "budget_state"

	DefaultMaxConsecutiveUsageUnknown = 3
)

// BudgetConfig holds what the owner allows. Reaching the daily limit stops
// automatic work. Turns in a row that report no usage are only pointed out.
type BudgetConfig struct {
	DailyCostLimitUSD          float64 `json:"daily_cost_limit_usd"`
	MaxConsecutiveUsageUnknown int     `json:"max_consecutive_usage_unknown"`
}

// BudgetState is what has been counted, kept across restarts.
type BudgetState struct {
	DailyDate     string  `json:"daily_date"`
	DailySpendUSD float64 `json:"daily_spend_usd"`
	// What the day had cost when the owner let automatic work go on. It stops
	// again once another full limit is spent, not after the very next turn.
	ResumedAtUSD            float64 `json:"resumed_at_usd,omitempty"`
	ConsecutiveUsageUnknown int     `json:"consecutive_usage_unknown"`
	TodayUsageUnknownCount  int     `json:"today_usage_unknown_count"`
}

// BudgetStatus is worked out from the two when it is read, so a new limit, a new
// day and a change of language count at once.
type BudgetStatus struct {
	BudgetConfig
	BudgetState
	Paused      bool   `json:"paused"`
	PauseReason string `json:"pause_reason,omitempty"`
}

func budgetStatus(cfg BudgetConfig, st BudgetState) BudgetStatus {
	out := BudgetStatus{BudgetConfig: cfg, BudgetState: st}
	if limit := cfg.DailyCostLimitUSD; limit > 0 && st.DailySpendUSD-st.ResumedAtUSD >= limit {
		out.Paused = true
		out.PauseReason = say.T("今天已经花了 %s，每天的上限是 %s", dollars(st.DailySpendUSD), dollars(limit))
	}
	return out
}

// dollars shows cents, and more digits only where cents would read as nothing.
func dollars(v float64) string {
	if v < 0.1 {
		return "$" + strings.TrimSuffix(strings.TrimSuffix(strconv.FormatFloat(v, 'f', 4, 64), "0"), "0")
	}
	return fmt.Sprintf("$%.2f", v)
}

func errBudgetPaused(reason string) error {
	return say.Errorf("自动任务先停着：%s", reason)
}

type budgetManager struct {
	mu    sync.Mutex
	turns map[string]map[string]float64 // what each report added, by session of the running turn
}

func (h *Hub) ensureBudget() *budgetManager {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.budget == nil {
		h.budget = &budgetManager{turns: map[string]map[string]float64{}}
	}
	return h.budget
}

func (h *Hub) todayDateStr() string {
	return h.now().Local().Format("2006-01-02")
}

// GetBudgetConfig returns the saved limits, or the defaults.
func (h *Hub) GetBudgetConfig(ctx context.Context) BudgetConfig {
	cfg := BudgetConfig{
		MaxConsecutiveUsageUnknown: DefaultMaxConsecutiveUsageUnknown,
	}
	if raw, err := h.store.GetSystemState(ctx, budgetConfigKey); err == nil && raw != "" {
		var saved BudgetConfig
		if json.Unmarshal([]byte(raw), &saved) == nil {
			cfg.DailyCostLimitUSD = saved.DailyCostLimitUSD
			if saved.MaxConsecutiveUsageUnknown > 0 {
				cfg.MaxConsecutiveUsageUnknown = saved.MaxConsecutiveUsageUnknown
			}
		}
	}
	return cfg
}

// UpdateBudgetConfig saves new limits and returns where that leaves things.
func (h *Hub) UpdateBudgetConfig(ctx context.Context, cfg BudgetConfig) (BudgetStatus, error) {
	if cfg.DailyCostLimitUSD < 0 {
		return BudgetStatus{}, fmt.Errorf("daily_cost_limit_usd must be >= 0")
	}
	if cfg.MaxConsecutiveUsageUnknown <= 0 {
		cfg.MaxConsecutiveUsageUnknown = DefaultMaxConsecutiveUsageUnknown
	}
	b, err := json.Marshal(cfg)
	if err != nil {
		return BudgetStatus{}, err
	}
	if err := h.store.SetSystemState(ctx, budgetConfigKey, string(b)); err != nil {
		return BudgetStatus{}, err
	}
	h.bus.Publish("budget.updated", cfg)
	return h.GetBudgetStatus(ctx), nil
}

func (h *Hub) loadBudgetStateLocked(ctx context.Context) BudgetState {
	today := h.todayDateStr()
	st := BudgetState{DailyDate: today}
	if raw, err := h.store.GetSystemState(ctx, budgetStateKey); err == nil && raw != "" {
		_ = json.Unmarshal([]byte(raw), &st)
	}
	if st.DailyDate != today {
		st = BudgetState{DailyDate: today, ConsecutiveUsageUnknown: st.ConsecutiveUsageUnknown}
	}
	return st
}

func (h *Hub) saveBudgetStateLocked(ctx context.Context, st BudgetState) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return h.store.SetSystemState(ctx, budgetStateKey, string(b))
}

// GetBudgetStatus returns the limits, what was counted, and whether automatic work is stopped.
func (h *Hub) GetBudgetStatus(ctx context.Context) BudgetStatus {
	bm := h.ensureBudget()
	bm.mu.Lock()
	st := h.loadBudgetStateLocked(ctx)
	bm.mu.Unlock()
	return budgetStatus(h.GetBudgetConfig(ctx), st)
}

// IsBudgetPaused reports whether scheduled tasks and missions have to wait.
func (h *Hub) IsBudgetPaused(ctx context.Context) (bool, string) {
	st := h.GetBudgetStatus(ctx)
	return st.Paused, st.PauseReason
}

// ResumeBudget lets automatic work go on for another full limit today.
func (h *Hub) ResumeBudget(ctx context.Context) (BudgetStatus, error) {
	bm := h.ensureBudget()
	bm.mu.Lock()
	st := h.loadBudgetStateLocked(ctx)
	st.ResumedAtUSD = st.DailySpendUSD
	err := h.saveBudgetStateLocked(ctx, st)
	bm.mu.Unlock()
	if err != nil {
		return BudgetStatus{}, err
	}
	h.bus.Publish("budget.resumed", st)
	return h.GetBudgetStatus(ctx), nil
}

// noteTurnUsage keeps what a report added to the running turn. A device may send
// the same report again.
func (h *Hub) noteTurnUsage(sessionID, report string, costUSD float64) {
	bm := h.ensureBudget()
	bm.mu.Lock()
	defer bm.mu.Unlock()
	if bm.turns[sessionID] == nil {
		bm.turns[sessionID] = map[string]float64{}
	}
	bm.turns[sessionID][report] = costUSD
}

func (h *Hub) consumeTurnUsage(sessionID string) (sawUsage bool, costUSD float64) {
	bm := h.ensureBudget()
	bm.mu.Lock()
	defer bm.mu.Unlock()
	for _, usd := range bm.turns[sessionID] {
		sawUsage = true
		costUSD += usd
	}
	delete(bm.turns, sessionID)
	return sawUsage, costUSD
}

// RecordTurnUsageAccounting counts a finished turn. It reports true, publishes
// budget.paused and leaves an alert when this turn reached the daily limit.
func (h *Hub) RecordTurnUsageAccounting(ctx context.Context, usageKnown bool, costUSD float64) (BudgetStatus, bool) {
	cfg := h.GetBudgetConfig(ctx)
	bm := h.ensureBudget()
	bm.mu.Lock()
	st := h.loadBudgetStateLocked(ctx)
	before := budgetStatus(cfg, st)
	if usageKnown {
		st.ConsecutiveUsageUnknown = 0
		st.DailySpendUSD += max(costUSD, 0)
	} else {
		st.ConsecutiveUsageUnknown++
		st.TodayUsageUnknownCount++
	}
	_ = h.saveBudgetStateLocked(ctx, st)
	bm.mu.Unlock()

	out := budgetStatus(cfg, st)
	justPaused := out.Paused && !before.Paused
	if justPaused {
		h.mu.Lock()
		h.alerts = append(h.alerts, "budget paused: "+out.PauseReason)
		if len(h.alerts) > 5 {
			h.alerts = h.alerts[len(h.alerts)-5:]
		}
		h.mu.Unlock()
		h.bus.Publish("budget.paused", out)
	}
	return out, justPaused
}
