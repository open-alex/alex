package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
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

// BudgetState is what the usage records do not say, kept across restarts.
type BudgetState struct {
	DailyDate string `json:"daily_date"`
	// What the day had cost when the owner let automatic work go on. It stops
	// again once another full limit is spent, not after the very next turn.
	ResumedAtUSD            float64 `json:"resumed_at_usd,omitempty"`
	PauseTold               bool    `json:"pause_told,omitempty"`
	ConsecutiveUsageUnknown int     `json:"consecutive_usage_unknown"`
	TodayUsageUnknownCount  int     `json:"today_usage_unknown_count"`
}

// BudgetStatus is worked out when it is read, so a new limit, a new day, a late
// report and a change of language count at once.
type BudgetStatus struct {
	BudgetConfig
	BudgetState
	DailySpendUSD float64 `json:"daily_spend_usd"`
	CostReports   int64   `json:"cost_reports"`
	CostRecords   int64   `json:"cost_records"`
	Paused        bool    `json:"paused"`
	PauseReason   string  `json:"pause_reason,omitempty"`
}

func budgetStatus(cfg BudgetConfig, st BudgetState, spent store.CostSummary) BudgetStatus {
	out := BudgetStatus{BudgetConfig: cfg, BudgetState: st, DailySpendUSD: spent.CostUSD, CostReports: spent.CostReports, CostRecords: spent.CostRecords}
	if limit := cfg.DailyCostLimitUSD; limit > 0 && spent.CostUSD-st.ResumedAtUSD >= limit {
		out.Paused = true
		out.PauseReason = say.T("今天已经花了 %s，每天的上限是 %s", dollars(spent.CostUSD), dollars(limit))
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

// budgetManager guards the saved state, and remembers which running turns have
// reported any usage.
type budgetManager struct {
	mu       sync.Mutex
	reported map[domain.SessionID]bool
}

func (h *Hub) todayDateStr() string {
	return h.now().Local().Format("2006-01-02")
}

// spentToday adds up what the usage records of the owner's day say.
func (h *Hub) spentToday(ctx context.Context) store.CostSummary {
	now := h.now().Local()
	midnight := func(day int) time.Time { return time.Date(now.Year(), now.Month(), day, 0, 0, 0, 0, now.Location()) }
	sum, err := h.store.SpendingBetween(ctx, midnight(now.Day()), midnight(now.Day()+1))
	if err != nil {
		log.Printf("alex hub: what today cost: %v", err)
	}
	return sum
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
	was, limit := h.GetBudgetConfig(ctx).DailyCostLimitUSD, cfg.DailyCostLimitUSD
	if err := h.store.SetSystemState(ctx, budgetConfigKey, string(b)); err != nil {
		return BudgetStatus{}, err
	}
	out, err := h.changeBudget(ctx, true, func(st *BudgetState, spent store.CostSummary) {
		// A new limit is about the whole day. One that was raised, and not by
		// enough, must not stop what the owner has let go on.
		if limit != was && (limit < was || spent.CostUSD < limit) {
			st.ResumedAtUSD = 0
		}
		st.PauseTold = budgetStatus(cfg, *st, spent).Paused
	})
	h.bus.Publish("budget.updated", cfg)
	return out, err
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

// changeBudget saves what change makes of the state. What the day cost is added up from
// all its reports, so only for the owner to see, or if there is a limit to hold it against.
func (h *Hub) changeBudget(ctx context.Context, shown bool, change func(st *BudgetState, spent store.CostSummary)) (BudgetStatus, error) {
	h.budget.mu.Lock()
	defer h.budget.mu.Unlock()
	cfg, st := h.GetBudgetConfig(ctx), h.loadBudgetStateLocked(ctx)
	var spent store.CostSummary
	if shown || cfg.DailyCostLimitUSD > 0 {
		spent = h.spentToday(ctx)
	}
	before := st
	if spent.CostUSD > 0 {
		// The records may say less than when the day was resumed: an older program
		// counted some turns twice.
		st.ResumedAtUSD = min(st.ResumedAtUSD, spent.CostUSD)
	}
	change(&st, spent)
	if st != before {
		b, err := json.Marshal(st)
		if err != nil {
			return BudgetStatus{}, err
		}
		if err := h.store.SetSystemState(ctx, budgetStateKey, string(b)); err != nil {
			return BudgetStatus{}, err
		}
	}
	return budgetStatus(cfg, st, spent), nil
}

// GetBudgetStatus returns the limits, what was counted, and whether automatic work is stopped.
func (h *Hub) GetBudgetStatus(ctx context.Context) BudgetStatus {
	h.budget.mu.Lock()
	st := h.loadBudgetStateLocked(ctx)
	h.budget.mu.Unlock()
	return budgetStatus(h.GetBudgetConfig(ctx), st, h.spentToday(ctx))
}

// IsBudgetPaused reports whether scheduled tasks and missions have to wait.
func (h *Hub) IsBudgetPaused(ctx context.Context) (bool, string) {
	if h.GetBudgetConfig(ctx).DailyCostLimitUSD <= 0 {
		return false, ""
	}
	st := h.GetBudgetStatus(ctx)
	return st.Paused, st.PauseReason
}

// ResumeBudget lets automatic work go on for another full limit today.
func (h *Hub) ResumeBudget(ctx context.Context) (BudgetStatus, error) {
	out, err := h.changeBudget(ctx, true, func(st *BudgetState, spent store.CostSummary) { st.ResumedAtUSD, st.PauseTold = spent.CostUSD, false })
	if err == nil {
		h.bus.Publish("budget.resumed", out)
	}
	return out, err
}

// noteUsageReported is called with every report that was recorded. The one that
// reaches the daily limit publishes budget.paused and leaves an alert.
func (h *Hub) noteUsageReported(ctx context.Context, session domain.SessionID) error {
	cfg, told := h.GetBudgetConfig(ctx), false
	out, err := h.changeBudget(ctx, false, func(st *BudgetState, spent store.CostSummary) {
		h.budget.reported[session] = true
		st.ConsecutiveUsageUnknown = 0
		paused := budgetStatus(cfg, *st, spent).Paused
		told, st.PauseTold = st.PauseTold, paused
	})
	if err != nil || !out.Paused || told {
		return err
	}
	h.mu.Lock()
	h.alerts = append(h.alerts, "budget paused: "+out.PauseReason)
	if len(h.alerts) > 5 {
		h.alerts = h.alerts[len(h.alerts)-5:]
	}
	h.mu.Unlock()
	h.bus.Publish("budget.paused", out)
	return nil
}

// noteTurnEnded counts the answers that came without any usage.
func (h *Hub) noteTurnEnded(ctx context.Context, session domain.SessionID, answered bool) error {
	_, err := h.changeBudget(ctx, false, func(st *BudgetState, _ store.CostSummary) {
		if answered && !h.budget.reported[session] {
			st.ConsecutiveUsageUnknown++
			st.TodayUsageUnknownCount++
		}
		delete(h.budget.reported, session)
	})
	return err
}
