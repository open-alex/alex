package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/store"
)

func plainLabel(text string, size int) string {
	text = strings.Join(strings.Fields(store.RedactAndBoundPreview(text, max(1200, size))), " ")
	return strings.NewReplacer("[", "［", "]", "］", "<", "＜", ">", "＞", "|", "｜", "*", "＊", "`", "｀").Replace(shorten(text, size))
}

// auditAnswer says from the records how far a mission got, what it was changed
// for and what is still missing.
func (h *Hub) auditAnswer(ctx context.Context, mid domain.MissionID) (string, error) {
	p, err := h.progress(ctx)
	if err != nil {
		return "", err
	}
	m, revs, err := h.store.GetMission(ctx, mid)
	if err != nil {
		return "", err
	}
	if len(revs) == 0 || revs[len(revs)-1].RevisionNo != m.CurrentRevisionNo {
		return "", store.ErrStaleControl
	}
	rev := revs[len(revs)-1]
	f, err := h.deliveryFacts(ctx, m)
	if err != nil {
		return "", err
	}
	c, open, checks, verified := f.control, f.open, f.checks, f.verified
	before := c // how far it had got, while a turn runs that has changed nothing yet
	if c.Job != nil || c.Leftover() != "" || !before.Return() || !before.VerifiedJob() {
		before = store.MissionControl{}
	} else {
		checks = before.DeliveryChecklist()
	}
	title := m.Title
	verdict := say.T("尚未完结")
	next := say.T("请核对验收条件，或告诉我还需要做什么。")
	switch {
	case m.Status == domain.MissionArchived:
		verdict = say.T("已归档，未确认交付")
		next = say.T("如要继续，请先恢复该事项。")
	case m.Status == domain.MissionCompleted && verified:
		verdict = f.completionDetail()
		next = say.T("项目要求的每一步都有回执。")
	case m.Status == domain.MissionCompleted:
		verdict = say.T("已标记完成，缺少完整的独立验收证据")
		next = say.T("如需继续核验，请重新打开事项。")
	default:
		for _, lane := range [][]ProgressItem{p.Doing, p.Waiting, p.Owner, p.Replied, p.Idle, p.Interrupted} {
			for _, row := range lane {
				if row.Mission != mid {
					continue
				}
				if row.Title != "" && row.Approval == "" {
					title = row.Title
				}
				next = plainLabel(row.Detail, 160)
				if row.Phase == "confirm" {
					verdict = say.T("等你确认是否做完")
				}
				if row.NextCheck != nil {
					next += say.T("。下次检查 %s。", row.NextCheck.Local().Format("01-02 15:04:05"))
				}
				if row.AskAt != nil && !h.now().Before(*row.AskAt) {
					next += say.T(" 可以指定再等多久，或直接告诉我怎么做。")
				}
			}
		}
		if at, err := h.store.CompletedBeforeResume(ctx, m); err != nil {
			return "", err
		} else if !at.IsZero() {
			verdict = say.T("本人于 %s 已标记完成，因本人再次发话，事项已重新打开", at.Local().Format("2006-01-02 15:04:05"))
		}
		if before.Job != nil {
			verdict += " · " + reached(ctx, h, before)
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "**%s** · [%s](/missions/%s)\n\n", verdict, plainLabel(title, 70), mid)
	b.WriteString(say.T("**决策记录** · 第 %d 版 · %s\n\n", rev.RevisionNo, rev.CreatedAt.Local().Format("2006-01-02 15:04")))
	if len(revs) > 1 {
		b.WriteString(say.T("- 原目标 · %s\n", plainLabel(revs[len(revs)-2].Goal, 140)))
	}
	b.WriteString(say.T("- 当前目标 · %s\n", plainLabel(originalInstruction(rev.Goal), 180)))
	reason := rev.Reason
	if reason == "" || reason == "initial mission creation" {
		reason = say.T("记录中没有单独说明修改原因")
	}
	b.WriteString(say.T("- 原因 · %s\n\n", plainLabel(reason, 200)))
	// This is attributed public progress, never an acceptance receipt.
	// Restrict the lookup to the actual reply to the verified command.
	if c.Command != "" && c.Thread != "" {
		var explanation string
		err := h.store.Reader().QueryRowContext(ctx, `SELECT t.progress_before FROM instructions i
			JOIN messages r ON r.id=json_extract(i.item,'$.reply_message_id') AND r.session_id=i.session_id
			JOIN tool_runs t ON t.message_id=r.id AND t.thread_id=r.thread_id AND t.session_id=r.session_id
			WHERE i.id=? AND r.thread_id=? AND r.sender_type='assistant' AND r.recalled=0
			AND t.kind<>'thinking' AND trim(t.progress_before)<>'' ORDER BY t.rowid DESC LIMIT 1`, c.Command, c.Thread).Scan(&explanation)
		if err == nil {
			b.WriteString(say.T("[执行时的公开说明](/c/%s) · %s\n\n", c.Thread, plainLabel(explanation, 220)))
		}
	}
	if len(checks) != 0 {
		b.WriteString(say.T("**完成清单**\n\n"))
		for _, ev := range checks {
			label := say.T("未满足")
			if ev.Missing {
				label = say.T("无法判断")
			} else if ev.Passed {
				label = say.T("已满足")
			}
			fmt.Fprintf(&b, "- %s · %s · %s\n", ev.Step, label, plainLabel(ev.Detail, 110))
		}
		b.WriteString("\n")
	}
	if rev.AuthorID != alexAuthor && len(rev.Milestones) > 0 {
		b.WriteString(say.T("**人工验收条件**\n\n"))
		for i, goal := range rev.Milestones {
			status := say.T("待核对")
			if f.checked[i] {
				status = say.T("已勾选")
			}
			fmt.Fprintf(&b, "- %s · %s\n", plainLabel(goal, 140), status)
		}
		b.WriteString("\n")
	} else if len(checks) == 0 {
		b.WriteString(say.T("没有独立检查记录。仅有对话回复无法确认交付。\n\n"))
	}
	if left := c.Leftover(); left != "" {
		fmt.Fprintf(&b, "%s\n\n", left)
	}
	if open > 0 {
		b.WriteString(say.T("还有 %d 个子任务未完成。\n\n", open))
	}
	b.WriteString(say.T("**当前情况与下一步**\n\n%s", next))
	if c.Thread != "" {
		b.WriteString(say.T("\n\n[查看原对话](/c/%s)", c.Thread))
	}
	return b.String(), nil
}

// MissionDelivery is the probe-derived delivery verdict for the current
// revision. A completed status or a reply never verifies a mission on its
// own: every step pinned by the policy needs a passing receipt, no subtask
// may be open and every acceptance condition must be checked.
type MissionDelivery struct {
	Verified  bool                `json:"verified"`
	Passed    int                 `json:"passed"`
	Steps     int                 `json:"steps"`
	OpenTasks int                 `json:"open_tasks,omitempty"`
	Unchecked int                 `json:"unchecked,omitempty"`
	Checklist []store.CheckResult `json:"checklist,omitempty"`

	// Why the goal cannot be called done right now. Saying so is refused until then.
	Unfinished string `json:"unfinished,omitempty"`
	// What stays uncommitted if it is, and the state in which he was told so. He
	// has to say it again then, with that state.
	Leftover   string `json:"leftover,omitempty"`
	Generation string `json:"generation,omitempty"`

	Ended string `json:"ended,omitempty"` // what became of it, if it was closed without his word and there was nothing to check
}

type deliveryFacts struct {
	control    store.MissionControl
	checked    map[int]bool
	open       int
	milestones int
	checks     []store.CheckResult
	verified   bool
	small      bool   // opened by Alex for one change
	reached    string // by the checks, if they all passed
	word       string // what the owner said to close it
}

// Read the current revision, receipts and task count in one SQLite snapshot.
// The progress page also uses this query for its recent completions, so avoid
// loading every task report and historical revision.
func (h *Hub) deliveryFacts(ctx context.Context, m domain.Mission) (deliveryFacts, error) {
	var f deliveryFacts
	var control, checked string
	err := h.store.Reader().QueryRowContext(ctx, `SELECT coalesce(w.control_json,''),
		CASE WHEN w.revision=m.current_revision_no THEN w.checked_json ELSE '[]' END,
		json_array_length(r.milestones_json), r.author_id=?,
		(SELECT count(*) FROM tasks WHERE mission_id=m.id AND status<>'done')
		FROM missions m JOIN mission_revisions r ON r.id=m.current_revision_id
			AND r.mission_id=m.id AND r.revision_no=m.current_revision_no
		LEFT JOIN mission_workspace w ON w.mission_id=m.id
		WHERE m.id=? AND m.current_revision_no=? AND m.status=?`, alexAuthor, m.ID, m.CurrentRevisionNo, m.Status).
		Scan(&control, &checked, &f.milestones, &f.small, &f.open)
	if err != nil {
		return f, err
	}
	if f.control, err = store.ParseControl(control); err != nil {
		return f, err
	}
	if f.control.Revision != m.CurrentRevisionNo {
		f.control = store.MissionControl{}
	}
	var indices []int
	if err := json.Unmarshal([]byte(checked), &indices); err != nil {
		return f, err
	}
	f.checked = make(map[int]bool, len(indices))
	for _, i := range indices {
		if i >= 0 && i < f.milestones {
			f.checked[i] = true
		}
	}
	f.checks = f.control.DeliveryChecklist()
	if f.control.VerifiedJob() {
		f.reached = reached(ctx, h, f.control)
	}
	if id := f.control.Word; id != "" {
		_ = h.store.Reader().QueryRowContext(ctx, `SELECT content FROM messages WHERE id=? AND recalled=0`, id).Scan(&f.word)
	}
	f.verified = m.Status == domain.MissionCompleted && f.control.VerifiedJob() && f.open == 0 && f.unchecked() == 0
	return f, nil
}

func (f deliveryFacts) unchecked() int {
	return f.milestones - len(f.checked)
}

func (f deliveryFacts) completionDetail() string {
	detail := f.howItEnded()
	if left := f.control.Leftover(); left != "" {
		detail += say.T(" · 确认时%s", left)
	}
	return detail
}

func (f deliveryFacts) howItEnded() string {
	word := say.T("你已确认做完")
	if f.word != "" {
		word = say.T("你说「%s」，确认做完", plainLabel(f.word, 60))
	}
	switch {
	case f.verified && f.control.Phase == "done" && f.small: // closed by its checks, and that was one step of who knows how many
		return say.T("这一处改动%s", f.reached)
	case f.verified && f.control.Phase == "done":
		return f.reached
	case f.verified:
		return word + " · " + f.reached
	}
	if ended := f.ended(); ended != "" {
		return ended
	}
	detail := say.T("已标记完成，未核实独立交付")
	if f.word != "" {
		detail = word + say.T("，未核实独立交付")
	}
	if f.open > 0 {
		detail += say.T(" · %d 个子任务未完成", f.open)
	}
	if n := f.unchecked(); n > 0 {
		detail += say.T(" · %d 条验收条件未勾选", n)
	}
	return detail
}

// ended is what became of a thing that was closed without his word and with nothing to check.
func (f deliveryFacts) ended() string {
	if f.control.Reminder || f.control.Phase == "over" {
		return f.control.Detail
	}
	return ""
}

// Counts are safe for read-only viewers. Step details carry commits and
// summaries, so only the owner workspace receives the checklist itself.
func (f deliveryFacts) public(owner bool) MissionDelivery {
	d := MissionDelivery{Verified: f.verified, Steps: len(f.checks), OpenTasks: f.open, Unchecked: f.unchecked(), Unfinished: f.control.Unfinished()}
	if d.Leftover = f.control.Leftover(); d.Leftover != "" {
		d.Generation = f.control.Generation
	}
	for _, ev := range f.checks {
		if ev.Passed && !ev.Missing {
			d.Passed++
		}
	}
	if owner {
		d.Checklist, d.Ended = f.checks, f.ended()
	}
	return d
}
