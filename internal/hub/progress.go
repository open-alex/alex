package hub

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/store"
)

// One read model for the Web, the owner DM and instantaneous status answers.
type ProgressItem struct {
	Mission    domain.MissionID    `json:"mission_id,omitempty"`
	WaitID     domain.TriggerID    `json:"wait_id,omitempty"`
	Thread     domain.ThreadID     `json:"thread_id,omitempty"`
	Approval   domain.ApprovalID   `json:"approval_id,omitempty"`
	Trigger    domain.TriggerID    `json:"trigger_id,omitempty"` // a scheduled task that did not run when it should have
	Name       string              `json:"trigger_name,omitempty"`
	Path       string              `json:"path,omitempty"` // where the owner sees to that task
	Title      string              `json:"title"`
	Detail     string              `json:"detail"`
	Generation string              `json:"generation,omitempty"`
	Phase      string              `json:"phase"`
	Since      time.Time           `json:"since"`
	AskAt      *time.Time          `json:"ask_at,omitempty"`
	NextCheck  *time.Time          `json:"next_check,omitempty"`
	Evidence   []store.CheckResult `json:"evidence,omitempty"`
	Verified   bool                `json:"verified,omitempty"` // done, and the receipts prove it
	Unassigned bool                `json:"unassigned,omitempty"`
	Notice     *PageNotice         `json:"notice,omitempty"`

	news string // the notice about it, if that is not about an approval or a turn
}
type Progress struct {
	Conditions  []WaitInfo     `json:"conditions"`
	Replied     []ProgressItem `json:"replied"`
	Idle        []ProgressItem `json:"idle"`
	Interrupted []ProgressItem `json:"interrupted"`
	Summary     string         `json:"summary"`
	CanAnswer   bool           `json:"can_answer"`
	Doing       []ProgressItem `json:"doing"`
	Owner       []ProgressItem `json:"owner"`
	Waiting     []ProgressItem `json:"waiting"`
	Done        []ProgressItem `json:"done"`
	Recent      []ProgressItem `json:"recent"`
	EndedToday  int            `json:"-"` // conversations, more of them than Recent holds
}

func (h *Hub) progress(ctx context.Context) (Progress, error) {
	p := Progress{Replied: []ProgressItem{}, Idle: []ProgressItem{}, Interrupted: []ProgressItem{}, Doing: []ProgressItem{}, Owner: []ProgressItem{}, Waiting: []ProgressItem{}, Done: []ProgressItem{}, Recent: []ProgressItem{}}
	missions, e := h.store.ProgressMissions(ctx)
	if e != nil {
		return p, e
	}
	threads, e := h.store.ProgressThreads(ctx)
	if e != nil {
		return p, e
	}
	approvals, e := h.store.ListApprovals(ctx, "pending")
	if e != nil {
		return p, e
	}
	controls, e := h.store.Controls(ctx)
	if e != nil {
		return p, e
	}
	missed, e := missedItems(ctx, h)
	if e != nil {
		return p, e
	}
	p.Owner = append(p.Owner, missed...)
	waits, waiting, e := runsThatWait(ctx, h)
	if e != nil {
		return p, e
	}
	p.Conditions, e = h.waitInfo(ctx, missions, controls)
	if e != nil {
		return p, e
	}
	waitByID := make(map[domain.TriggerID]WaitInfo)
	latestWait := make(map[domain.MissionID]WaitInfo)
	for _, item := range p.Conditions {
		waitByID[item.ID] = item
		if _, ok := latestWait[item.Mission]; !ok {
			latestWait[item.Mission] = item
		}
	}
	tm := map[domain.ThreadID]domain.Thread{}
	running := map[domain.MissionID]domain.Thread{}
	for _, r := range waits {
		if r.Mission == "" { // or the card of the goal says how that goes
			p.Waiting = append(p.Waiting, r)
		}
	}
	needs := map[domain.MissionID]bool{}
	uncertain := map[domain.MissionID]domain.Thread{}
	for _, t := range threads {
		tm[t.ID] = t
		if t.MissionID != "" && !waiting[t.ID] && (t.Status == "outcome_unknown" || t.Status == "paused_quota" || t.Status == "waiting_approval") {
			uncertain[t.MissionID] = t
		}
		if t.MissionID != "" && (t.Status == "running" || t.Status == "queued" || t.Status == "starting") {
			running[t.MissionID] = t
		}
	}
	for _, a := range approvals {
		if a.Kind == ApprovalKindRSIProposal { // advice; nothing waits for it
			continue
		}
		t := tm[a.ThreadID]
		waiting[a.ThreadID] = true
		if t.MissionID != "" {
			needs[t.MissionID] = true
		}
		title := cleanThreadTitle(t.Title)
		if title == "" {
			title = say.T("处理审批")
		}
		p.Owner = append(p.Owner, ProgressItem{Mission: t.MissionID, Thread: t.ID, Approval: a.ID, Title: title, Phase: "approval", Detail: say.T("操作需要你的批准或拒绝"), Since: a.CreatedAt})
	}
	now := h.now()
	for _, m := range missions {
		if m.Status == domain.MissionArchived || needs[m.ID] {
			continue
		}
		r := ProgressItem{Mission: m.ID, Title: m.Title, Since: m.UpdatedAt}
		if last, ok := latestWait[m.ID]; ok && m.CurrentRevisionNo == 1 && last.Title != "" && (strings.HasPrefix(r.Title, legacyWakeLead) || last.Commit != "" && strings.Contains(r.Title, last.Commit)) {
			r.Title = last.Title
		}
		if m.Status == domain.MissionCompleted {
			r.Phase = "done"
			f, err := h.deliveryFacts(ctx, m)
			if err != nil {
				r.Detail = say.T("已标记完成，暂时无法核对交付记录")
			} else {
				r.Detail = f.completionDetail()
				r.Evidence = f.checks
				r.Verified = f.verified
				r.Thread = f.control.Thread
			}
			if len(p.Done) < 25 {
				p.Done = append(p.Done, r)
			}
			continue
		}
		c, tracked := controls[m.ID]
		if c.Revision != m.CurrentRevisionNo {
			c = store.MissionControl{}
			tracked = false
		}
		r.Generation = c.Generation
		r.Thread = c.Thread
		r.Detail = c.Detail
		r.Phase = c.Phase
		r.Evidence = c.DeliveryChecklist()
		if !c.Since.IsZero() {
			r.Since = c.Since
		}
		if !c.AskAt.IsZero() {
			r.AskAt = &c.AskAt
		}
		if c.WaitID != "" {
			if condition, ok := waitByID[c.WaitID]; ok {
				r.WaitID = c.WaitID
				r.NextCheck = condition.Next
				r.Detail = say.T("等待%s", condition.Target)
				if condition.Note != "" {
					r.Detail += say.T(" · 上次检查 · %s", condition.Note)
				}
				if condition.Title != "" {
					r.Title = condition.Title
				}
				if r.Thread == "" {
					r.Thread = condition.Thread
				}
			}
		}
		box, err := h.store.MissionMailboxProgress(ctx, m)
		if err != nil {
			return p, err
		}
		current := cmp.Or(box.Running, box.Queued, box.Latest)
		if current != nil {
			if r.Thread == "" {
				r.Thread = current.ThreadID
			}
			if r.Detail == "" {
				r.Detail = shorten(instructionSummary(*current), 100)
			}
		}
		if strings.HasPrefix(r.Title, legacyWakeLead) {
			if t, e := h.store.GetThread(ctx, r.Thread); e == nil && t.Title != "" {
				r.Title = t.Title
			}
		}
		if t, ok := running[m.ID]; ok && r.Thread == "" {
			r.Thread = t.ID
		}
		switch {
		case box.Review != nil:
			r.Thread, r.Phase, r.Generation = box.Review.ThreadID, "unknown", ""
			r.Detail = box.Review.Error
			if box.PreviousReview {
				r.Detail = say.T("旧版本执行结果待核对，当前版本无法派发")
			}
			p.Owner = append(p.Owner, r)
		case uncertain[m.ID].ID != "" && running[m.ID].ID == "":
			t := uncertain[m.ID]
			r.Thread, r.Phase, r.Generation = t.ID, t.Status, ""
			r.Detail = unresolvedReason(t.Status)
			p.Owner = append(p.Owner, r)
		case box.PreviousRunning != nil:
			r.Thread, r.Phase, r.Generation = box.PreviousRunning.ThreadID, "working", ""
			r.Detail = say.T("旧版本指令仍在执行，结束后再核对当前目标")
			if box.Queued != nil {
				r.Detail = say.T("旧版本指令仍在执行，新指令已排队")
			}
			p.Doing = append(p.Doing, r)
		case c.Asked || (!c.AskAt.IsZero() && !now.Before(c.AskAt)):
			if c.Phase != "review" {
				r.Detail = say.T("没有新进展 · %s", r.Detail)
			}
			p.Owner = append(p.Owner, r)
		case c.WaitID != "":
			p.Waiting = append(p.Waiting, r)
		case m.Status == MissionPausedStatus:
			r.Phase = "paused"
			r.Detail = say.T("已暂停，等待你的决定")
			p.Owner = append(p.Owner, r)
		case current != nil && current.Advance != nil && (current.Advance.State == "blocked" || current.Advance.State == "ready" || current.Advance.State == "paused"):
			r.Detail = current.Advance.Summary
			r.Phase = "review"
			p.Owner = append(p.Owner, r)
		case running[m.ID].ID != "" || box.Queued != nil || box.Running != nil || tracked && (c.Phase == "checking" || c.Phase == "repairing" || c.Phase == "closing" || c.Phase == "queued"):
			if r.Detail == "" {
				r.Detail = say.T("正在推进")
			}
			p.Doing = append(p.Doing, r)
		case !tracked && current == nil && m.CurrentRevisionNo == 1 && say.Is(m.Ledger.Objective, projectSetupGoal):
			r.Phase = "idle"
			r.Detail = say.T("项目已创建，尚未安排工作。")
			p.Idle = append(p.Idle, r)
		case tracked && c.Phase == "review" && c.Job == nil && len(c.Evidence) == 0 && current != nil && current.Advance == nil && current.Status == "done" && current.ReplyID != "" && c.AskAt.IsZero():
			// A reply is not an approval request. Preserve the unfinished
			// mission and its handover without claiming verified delivery.
			r.Phase, r.Generation = "replied", ""
			r.Detail = say.T("已收到回复，未核实独立交付。")
			if w, ok := latestWait[m.ID]; ok && w.matches(current) {
				r.WaitID = w.ID
				if w.State == "met" {
					r.Detail = say.T("%s · 已唤醒并收到回复，未核实独立交付。", w.Target)
				}
				if w.Last != nil {
					r.Since = *w.Last
				}
			}
			p.Replied = append(p.Replied, r)
		default:
			r.Phase = "review"
			r.Generation = ""
			if !tracked && m.CurrentRevisionNo > 1 && box.Latest == nil {
				r.Detail = say.T("第 %d 版暂无执行指令，请在事项详情中安排下一步", m.CurrentRevisionNo)
			} else if r.Detail == "" || c.Phase == "working" {
				r.Detail = say.T("已有目标，等待你的下一步指令或验收")
			}
			p.Owner = append(p.Owner, r)
		}
	}
	for i, r := range p.Doing {
		if t := tm[r.Thread]; t.Status == "queued" || t.Status == "running" || t.Status == "starting" {
			if state, text := whereAt(ctx, h, t); state != "running" {
				p.Doing[i].Phase, p.Doing[i].Detail = state, text
			}
		}
	}
	for _, t := range threads {
		if t.MissionID != "" || waiting[t.ID] {
			continue
		}
		r := ProgressItem{Thread: t.ID, Title: cleanThreadTitle(t.Title), Phase: t.Status, Unassigned: true, Since: t.UpdatedAt}
		switch t.Status {
		case "queued", "running", "starting":
			r.Phase, r.Detail = whereAt(ctx, h, t)
			p.Doing = append(p.Doing, r)
		case "outcome_unknown":
			r.Detail = say.T("会话已中断，执行结果未确认。不会自动重发。")
			p.Interrupted = append(p.Interrupted, r)
		case "waiting_approval", "paused_quota":
			r.Detail = say.T("未关联事项 · %s", unresolvedReason(t.Status))
			p.Owner = append(p.Owner, r)
		case "completed", "failed", "interrupted":
			if len(p.Recent) < 15 {
				r.Detail = map[string]string{"completed": say.T("已结束"), "failed": say.T("失败"), "interrupted": say.T("已停止")}[t.Status]
				p.Recent = append(p.Recent, r)
			}
		}
	}
	y, m, d := h.now().Local().Date()
	ended, err := h.store.EndedSince(ctx, time.Date(y, m, d, 0, 0, 0, 0, time.Local))
	if err != nil {
		return p, err
	}
	p.EndedToday = ended
	// What is being done comes before what waits for its turn or its device.
	slices.SortStableFunc(p.Doing, func(a, b ProgressItem) int {
		held := func(i ProgressItem) int {
			if i.Phase == "queued" || i.Phase == "offline" {
				return 1
			}
			return 0
		}
		return held(a) - held(b)
	})
	return p, nil
}

func unresolvedReason(status string) string {
	switch status {
	case "paused_quota":
		return say.T("额度不足，等待恢复或切换执行器")
	case "waiting_approval":
		return say.T("操作等待审批")
	default:
		return say.T("执行结果待核对")
	}
}

func (h *Hub) progressHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	p, err := h.progress(r.Context())
	if err != nil {
		http.Error(w, say.T("进度读取失败"), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	p.Summary = p.summaryText(false) + scheduleLines(r.Context(), h, false) // Preview of the owner DM, without browser-relative links.
	p.CanAnswer = h.ownerWorkspace(r)
	showNotices(r.Context(), h, p.Owner)
	writeJSON(w, 200, p)
}

func (h *Hub) progressSummary(ctx context.Context, web bool) string {
	p, err := h.progress(ctx)
	if err != nil {
		return say.T("暂时无法读取任务进度，请稍后再试。")
	}
	return p.summaryText(web) + scheduleLines(ctx, h, web)
}

// Keep the summary short without silently dropping a decision. The web
// response links to the same lane the mobile page selects with ?show=.
func (p Progress) summaryText(web bool) string {
	lanes := []struct {
		key, label string
		items      []ProgressItem
	}{{"doing", say.T("正在做"), p.Doing}, {"owner", say.T("等你"), p.Owner}, {"waiting", say.T("等条件"), p.Waiting}, {"done", say.T("刚完成"), p.Done}}
	// Show one item per occupied lane before giving any lane a second
	// row. Recent, unrelated chats use only the remaining space.
	const maxRows = 4
	remaining := maxRows
	shown := make([]int, len(lanes))
	for row := 0; row < maxRows && remaining > 0; row++ {
		for i, lane := range lanes {
			if remaining > 0 && len(lane.items) > row {
				shown[i]++
				remaining--
			}
		}
	}
	// What ended today comes before the second of what may have ended long ago.
	if done := len(lanes) - 1; remaining == 0 && p.EndedToday > 0 && shown[done] > 1 {
		shown[done]--
		remaining++
	}
	var text strings.Builder
	if len(p.Doing) == 0 {
		text.WriteString(say.T("现在没有在做的事，"))
		if n := len(p.Owner); n > 0 {
			text.WriteString(say.T("有 %d 件在等你。\n\n", n))
		} else {
			text.WriteString(say.T("也没有在等你的。\n\n"))
		}
	} else if len(p.Owner) == 0 {
		text.WriteString(say.T("有 %d 件在做，没有在等你的。\n\n", len(p.Doing)))
	}
	for lane, v := range lanes {
		if len(v.items) == 0 {
			continue
		}
		fmt.Fprintf(&text, "**%s · %d**", v.label, len(v.items))
		if more := len(v.items) - shown[lane]; more > 0 {
			if web {
				text.WriteString(say.T(" · [另有 %d 项，查看全部](/progress?show=%s)", more, v.key))
			} else {
				text.WriteString(say.T(" · 另有 %d 项，可在进度页查看全部", more))
			}
		}
		text.WriteByte('\n')
		rows := v.items[:shown[lane]]
		counts := make(map[string]int)
		titles := make([]string, len(rows))
		for i, it := range rows {
			titles[i] = plainLabel(it.Title, 32)
			counts[titles[i]]++
		}
		for i, it := range rows {
			title := titles[i]
			if counts[title] > 1 {
				// Ordinal is the position on the page at query time. Keep
				// the direct target even if the next refresh changes order.
				title = say.T("%s · 第 %d 项", title, i+1)
				if !it.Since.IsZero() {
					title += " · " + it.Since.Local().Format("01-02 15:04")
				}
				if web {
					switch {
					case it.Mission != "":
						title = fmt.Sprintf("[%s](/missions/%s)", title, it.Mission)
					case it.Thread != "":
						title = fmt.Sprintf("[%s](/c/%s)", title, it.Thread)
					}
				}
			}
			fmt.Fprintf(&text, "- %s · %s\n", title, plainLabel(it.Detail, 52))
		}
		text.WriteByte('\n')
	}
	// Preserve the first-screen budget. Secondary states are linked
	// counts, not another list of long titles and machine identifiers.
	var other []string
	var preview string
	for _, v := range []struct {
		label string
		items []ProgressItem
	}{{say.T("已中断"), p.Interrupted}, {say.T("已回复"), p.Replied}, {say.T("待开始"), p.Idle}} {
		if len(v.items) == 0 {
			continue
		}
		label := fmt.Sprintf("%s · %d", v.label, len(v.items))
		if web {
			label = fmt.Sprintf("[%s](/progress?show=%s)", label, v.items[0].Phase)
		}
		preview = plainLabel(v.items[0].Title, 36)
		other = append(other, label)
	}
	if len(other) > 0 {
		if len(other) == 1 && remaining > 0 {
			other = append(other, preview)
		}
		text.WriteString(strings.Join(other, "　") + "\n\n")
		remaining--
	}
	if len(p.Recent) > 0 && (remaining > 0 || p.EndedToday > 0) {
		rows, label, all := p.Recent, say.T("最近结束的对话"), len(p.Recent)
		if p.EndedToday > 0 {
			rows, label, all = rows[:min(p.EndedToday, len(rows))], say.T("今天结束的对话"), p.EndedToday
		}
		rows = rows[:min(max(remaining, 0), len(rows))]
		fmt.Fprintf(&text, "**%s · %d**", label, all)
		switch more := all - len(rows); {
		case more == 0:
		case len(rows) == 0 && web:
			text.WriteString(say.T(" · [查看全部](/c)"))
		case len(rows) == 0:
			text.WriteString(say.T(" · 可在对话页查看"))
		case web:
			text.WriteString(say.T(" · [另有 %d 条，查看全部](/c)", more))
		default:
			text.WriteString(say.T(" · 另有 %d 条，可在对话页查看", more))
		}
		text.WriteByte('\n')
		for _, r := range rows {
			fmt.Fprintf(&text, "- %s · %s\n", plainLabel(r.Title, 55), plainLabel(r.Detail, 80))
		}
	}
	return strings.TrimSpace(text.String())
}
