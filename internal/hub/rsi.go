package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/say"
)

const rsiFoundKey = "rsi_found"

// ApprovalKindRSIProposal marks what the patrol of an older version asked the
// owner to approve, although nothing happened after it.
const ApprovalKindRSIProposal = domain.ApprovalKind("rsi_proposal")

// RSIProposal is something Alex noticed about itself in its own counters. It is
// there to read, and nothing waits for an answer to it.
type RSIProposal struct {
	Version        string     `json:"version,omitempty"`
	ID             string     `json:"id,omitempty"`
	QuietUntil     *time.Time `json:"quiet_until,omitempty"`
	Kind           string     `json:"kind"` // "prefix_reuse" | "circuit_breaker" | "budget" | "error_spike"
	Severity       string     `json:"severity"`
	Title          string     `json:"title"`
	Evidence       string     `json:"evidence"`
	Recommendation string     `json:"recommendation"`
	CreatedAt      time.Time  `json:"created_at"`
}

// ListRSIProposals returns what the last patrol found.
func (h *Hub) ListRSIProposals(ctx context.Context) ([]RSIProposal, error) {
	h.rsiMu.Lock()
	defer h.rsiMu.Unlock()
	shown, _, err := patrolNotices(ctx, h)
	return shown, err
}

func savedNotices(ctx context.Context, h *Hub) ([]RSIProposal, error) {
	found := []RSIProposal{}
	raw, err := h.store.GetSystemState(ctx, rsiFoundKey)
	if errors.Is(err, sql.ErrNoRows) {
		return found, nil
	}
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal([]byte(raw), &found); err != nil {
		return nil, err
	}
	for i := range found {
		// Older versions saved the raw failure, which might have come from
		// a group or a different owner. Never replay it on the patrol card.
		if found[i].Kind == "circuit_breaker" {
			found[i].Evidence = say.T("执行器正在冷却，暂缓接收新任务。")
		}
		if found[i].ID == "" {
			// Old circuit notices did not store the device identifier.
			source := ""
			if found[i].Kind == "circuit_breaker" {
				source = found[i].Title
			}
			found[i].ID = noticeID(found[i].Kind, source)
		}
	}
	return found, nil
}

// RunRSIPatrol looks at usage, resting executors, the budget and recent
// failures as they are now. It asks no model.
func (h *Hub) RunRSIPatrol(ctx context.Context) ([]RSIProposal, error) {
	h.rsiMu.Lock()
	defer h.rsiMu.Unlock()
	now := h.now()
	found := []RSIProposal{}
	add := func(kind, source, severity, title, evidence, advice string) {
		found = append(found, RSIProposal{ID: noticeID(kind, source), Kind: kind, Severity: severity, Title: title, Evidence: evidence, Recommendation: advice, CreatedAt: now})
	}
	sum, err := h.store.GetTelemetrySummary(ctx)
	if err != nil {
		return nil, err
	}
	if sum.EventCount >= 3 && sum.PrefixReuseRate < 0.5 {
		add("prefix_reuse", "", "warn", say.T("输入缓存用得少"), say.T("%d 条用量记录里，发生缓存读取的占 %.0f%%。", sum.EventCount, sum.PrefixReuseRate*100),
			say.T("每轮都在变的内容可能排在了固定内容前面，相同的部分会重复计费。"))
	}
	h.circuit.mu.RLock()
	resting := maps.Clone(h.circuit.entries)
	h.circuit.mu.RUnlock()
	for _, key := range slices.Sorted(maps.Keys(resting)) {
		node, harness, _ := strings.Cut(key, "|")
		if h.circuit.IsBlocked(domain.NodeID(node), domain.HarnessKind(harness)) {
			add("circuit_breaker", key, "warn", say.T("%s 上的 %s 暂时不派活", nameOfDevice(ctx, h, domain.NodeID(node)), feishu.FriendlyHarnessName(harness)), say.T("执行器正在冷却，暂缓接收新任务。"),
				say.T("检查它的登录和额度，或先换一个执行器。"))
		}
	}
	if b := h.GetBudgetStatus(ctx); b.Paused || b.TodayUsageUnknownCount >= 2 {
		// A usage record can omit its price. A turn with no usage record
		// at all is counted separately and must not be priced as free.
		evidence := say.T("今天还没有上报费用。")
		switch {
		case b.CostReports > 0 && b.CostReports < b.CostRecords:
			evidence = say.T("今天有 %d/%d 条用量记录上报费用，合计 $%.4f。", b.CostReports, b.CostRecords, b.DailySpendUSD)
		case b.CostReports > 0:
			evidence = say.T("今天已上报费用 $%.4f。", b.DailySpendUSD)
		}
		if b.TodayUsageUnknownCount > 0 {
			evidence += say.T("另有 %d 次没有用量记录。", b.TodayUsageUnknownCount)
		}
		cause := ""
		advice := say.T("请核对执行器的用量记录和账单。")
		if b.Paused {
			cause = "paused" // a missing price must not suppress a later hard budget stop
			evidence += say.T("自动派发已停下。")
			advice = say.T("核对每日上限，再决定要不要恢复自动派发。")
		}
		add("budget", cause, "critical", say.T("花费需要看一眼"), evidence, advice)
	}
	failed, err := failedTurns(ctx, h)
	if err != nil {
		return nil, err
	}
	failed = slices.DeleteFunc(failed, func(f failedTurn) bool { return !f.waits })
	if len(failed) > 0 {
		add("error_spike", "", "info", say.T("有任务没做完"), say.T("%d 件，还在「等你」里。", len(failed)), say.T("到「进度」里看原因和下一步。"))
	}
	raw, err := json.Marshal(found)
	if err != nil {
		return nil, err
	}
	if err := h.store.SetSystemState(ctx, rsiFoundKey, string(raw)); err != nil {
		return nil, err
	}
	shown, _, err := patrolNotices(ctx, h)
	return shown, err
}

// ResolveRSIProposal answers a page that was opened before 2026-12-23.
func (h *Hub) ResolveRSIProposal(context.Context, string, bool, string, string) (RSIProposal, error) {
	return RSIProposal{}, say.Errorf("巡检结果不用批准。刷新页面就能看到这次的结果。")
}
