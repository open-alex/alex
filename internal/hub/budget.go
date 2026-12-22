package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
)

const (
	budgetConfigKey = "budget_config"
	budgetStateKey  = "budget_state"

	DefaultMaxConsecutiveUsageUnknown = 3
)

// ErrBudgetPaused is returned when background work (Mission mailbox / Triggers) is blocked by a budget pause.
var ErrBudgetPaused = errors.New("budget auto-paused")

// BudgetConfig defines hard daily spend limits and consecutive usage_unknown auto-pause thresholds (P1).
type BudgetConfig struct {
	DailyCostLimitUSD          float64 `json:"daily_cost_limit_usd"`
	MaxConsecutiveUsageUnknown int     `json:"max_consecutive_usage_unknown"`
}

// BudgetState tracks daily spend and consecutive usage_unknown turns across restarts.
type BudgetState struct {
	DailyDate               string  `json:"daily_date"`
	DailySpendUSD           float64 `json:"daily_spend_usd"`
	ConsecutiveUsageUnknown int     `json:"consecutive_usage_unknown"`
	TodayUsageUnknownCount  int     `json:"today_usage_unknown_count"`
	Paused                  bool    `json:"paused"`
	PauseReason             string  `json:"pause_reason,omitempty"`
	PausedAt                string  `json:"paused_at,omitempty"`
}

// BudgetStatus combines persisted configuration and live daily state.
type BudgetStatus struct {
	BudgetConfig
	BudgetState
	Warning string `json:"warning,omitempty"`
}

type budgetManager struct {
	mu           sync.Mutex
	turnSawUsage map[string]bool
	turnCostUSD  map[string]float64
}

func (h *Hub) ensureBudget() *budgetManager {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.budget == nil {
		h.budget = &budgetManager{
			turnSawUsage: make(map[string]bool),
			turnCostUSD:  make(map[string]float64),
		}
	}
	return h.budget
}

func (h *Hub) todayDateStr() string {
	return h.now().Local().Format("2006-01-02")
}

// GetBudgetConfig returns persisted budget policy with safe defaults.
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

// UpdateBudgetConfig persists new budget limits and returns current BudgetStatus.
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
		st.DailyDate = today
		st.DailySpendUSD = 0
		st.TodayUsageUnknownCount = 0
		// Clear cost-limit pause automatically at day rollover; keep usage_unknown pause until explicit resume.
		if st.Paused && st.ConsecutiveUsageUnknown == 0 {
			st.Paused = false
			st.PauseReason = ""
			st.PausedAt = ""
		}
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

// GetBudgetStatus returns combined budget limits, spend, usage_unknown counter, and pause status.
func (h *Hub) GetBudgetStatus(ctx context.Context) BudgetStatus {
	bm := h.ensureBudget()
	bm.mu.Lock()
	st := h.loadBudgetStateLocked(ctx)
	bm.mu.Unlock()
	cfg := h.GetBudgetConfig(ctx)
	res := BudgetStatus{
		BudgetConfig: cfg,
		BudgetState:  st,
	}
	if st.Paused {
		res.Warning = "budget paused: " + st.PauseReason
	}
	return res
}

// IsBudgetPaused reports whether background automated tasks should pause due to budget policy.
func (h *Hub) IsBudgetPaused(ctx context.Context) (bool, string) {
	st := h.GetBudgetStatus(ctx)
	return st.Paused, st.PauseReason
}

// ResumeBudget clears a budget pause and resets consecutive usage_unknown tracking.
func (h *Hub) ResumeBudget(ctx context.Context) (BudgetStatus, error) {
	bm := h.ensureBudget()
	bm.mu.Lock()
	st := h.loadBudgetStateLocked(ctx)
	st.Paused = false
	st.PauseReason = ""
	st.PausedAt = ""
	st.ConsecutiveUsageUnknown = 0
	err := h.saveBudgetStateLocked(ctx, st)
	bm.mu.Unlock()
	if err != nil {
		return BudgetStatus{}, err
	}
	h.bus.Publish("budget.resumed", st)
	return h.GetBudgetStatus(ctx), nil
}

// noteTurnUsage records usage reported during an active session turn.
func (h *Hub) noteTurnUsage(sessionID string, costUSD float64) {
	bm := h.ensureBudget()
	bm.mu.Lock()
	bm.turnSawUsage[sessionID] = true
	if costUSD > 0 {
		bm.turnCostUSD[sessionID] = costUSD
	}
	bm.mu.Unlock()
}

func (h *Hub) consumeTurnUsage(sessionID string) (sawUsage bool, costUSD float64) {
	bm := h.ensureBudget()
	bm.mu.Lock()
	sawUsage = bm.turnSawUsage[sessionID]
	costUSD = bm.turnCostUSD[sessionID]
	delete(bm.turnSawUsage, sessionID)
	delete(bm.turnCostUSD, sessionID)
	bm.mu.Unlock()
	return sawUsage, costUSD
}

// RecordTurnUsageAccounting updates daily spend and consecutive usage_unknown counters.
// Auto-pauses background Triggers and Mission mailbox dispatch when limits are breached,
// emitting a `budget.paused` SSE event and appending a Hub alert.
func (h *Hub) RecordTurnUsageAccounting(ctx context.Context, usageKnown bool, costUSD float64) (BudgetStatus, bool) {
	cfg := h.GetBudgetConfig(ctx)
	bm := h.ensureBudget()
	bm.mu.Lock()
	st := h.loadBudgetStateLocked(ctx)
	justPaused := false

	if usageKnown {
		st.ConsecutiveUsageUnknown = 0
		if costUSD > 0 {
			st.DailySpendUSD += costUSD
		}
		if !st.Paused && cfg.DailyCostLimitUSD > 0 && st.DailySpendUSD >= cfg.DailyCostLimitUSD {
			st.Paused = true
			st.PauseReason = fmt.Sprintf("daily cost limit reached ($%.4f >= $%.4f)", st.DailySpendUSD, cfg.DailyCostLimitUSD)
			st.PausedAt = h.now().Format("2006-01-02T15:04:05Z07:00")
			justPaused = true
		}
	} else {
		st.ConsecutiveUsageUnknown++
		st.TodayUsageUnknownCount++
		if !st.Paused && cfg.MaxConsecutiveUsageUnknown > 0 && st.ConsecutiveUsageUnknown >= cfg.MaxConsecutiveUsageUnknown {
			st.Paused = true
			st.PauseReason = fmt.Sprintf("consecutive usage_unknown limit reached (%d/%d)", st.ConsecutiveUsageUnknown, cfg.MaxConsecutiveUsageUnknown)
			st.PausedAt = h.now().Format("2006-01-02T15:04:05Z07:00")
			justPaused = true
		}
	}
	_ = h.saveBudgetStateLocked(ctx, st)
	bm.mu.Unlock()

	out := BudgetStatus{BudgetConfig: cfg, BudgetState: st}
	if st.Paused {
		out.Warning = "budget paused: " + st.PauseReason
	}
	if justPaused {
		h.mu.Lock()
		h.alerts = append(h.alerts, "budget paused: "+st.PauseReason)
		if len(h.alerts) > 5 {
			h.alerts = h.alerts[len(h.alerts)-5:]
		}
		h.mu.Unlock()
		h.bus.Publish("budget.paused", out)
	}
	return out, justPaused
}
