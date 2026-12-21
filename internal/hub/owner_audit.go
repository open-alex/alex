package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

// Match short owner requests only. Any extra action, quote, or attachment
// stays on the normal conversation path.
var (
	completionQuestion = regexp.MustCompile(`^(?:(?:请|帮我|再|核对一下|确认一下|看看)\s*)*(?:这个|这件|当前|上一个|那个)?(?:事项|任务|目标|事情|项目|交付)(?:是|真的|已经|都|算|现在|到底|否|还|彻底|全部|真|有|没有|\s)*(?:完结|做完|完成|收尾|交付|验收通过)(?:了|了吗|吗|没有|没|了没|了没有|了吗呀|呢|嘛)?[?？。！! ]*$`)
	reasonQuestion     = regexp.MustCompile(`^(?:(?:上次|之前|当时|这次|这个事项|这个任务)\s*)*(?:为什么(?:要)?改(?:了|的)?|为啥(?:要)?改|改动原因|怎么决定的)(?:[、，,。？? ]*(?:现在|目前|当前)?(?:卡在?哪(?:里)?(?:了)?|卡点|下一步(?:呢|做什么|怎么办)?|进展如何))*[?？。！! ]*$`)
	coverageRequest    = regexp.MustCompile(`(?i)^(?:(?:请|麻烦|帮我|给我|继续|今晚|睡前|先|你来|都)\s*)*(?:cover|接手|接管|跟进|照看|托管|推进|处理)\s*(?:现在|目前|当前)?\s*(?:的)?\s*(?:所有|全部|剩下|还剩|这些|手头)(?:的)?\s*(?:(?:还)?(?:没|没有|未)(?:完成|完结|做完|收尾))?(?:的)?(?:事项|任务|工作|事情)(?:吧|了)?(?:[，,。 ]*(?:我(?:先|要|准备|去)?(?:去)?睡(?:觉)?了|我先休息了|明早给我清单|明天给我结果|我去睡了))*[。！! ]*$`)
)

func plainLabel(text string, size int) string {
	text = strings.Join(strings.Fields(store.RedactAndBoundPreview(text, 1200)), " ")
	return strings.NewReplacer("[", "［", "]", "］", "<", "＜", ">", "＞", "|", "｜", "*", "＊", "`", "｀").Replace(shorten(text, size))
}

func (h *Hub) auditAnswer(ctx context.Context, mid domain.MissionID, why bool) (string, error) {
	p, err := h.progress(ctx)
	if err != nil {
		return "", err
	}
	if mid == "" {
		var choices []string
		seen := map[domain.MissionID]bool{}
		for _, lane := range []struct {
			name string
			list []ProgressItem
		}{{"等你", p.Owner}, {"正在做", p.Doing}, {"等条件", p.Waiting}, {"刚完成", p.Done}, {"已回复", p.Replied}, {"待开始", p.Idle}} {
			for _, row := range lane.list {
				if row.Mission == "" || seen[row.Mission] {
					continue
				}
				seen[row.Mission] = true
				mid = row.Mission
				if len(choices) < 8 {
					choices = append(choices, fmt.Sprintf("- %s · [%s](/missions/%s) · %s", lane.name, plainLabel(row.Title, 48), row.Mission, plainLabel(row.Detail, 80)))
				}
			}
		}
		if len(choices) == 0 {
			return "当前对话没有关联事项，也没有可核对的交付记录。可以从[进度页](/progress)查看未关联的对话。", nil
		}
		if len(choices) > 1 {
			return "当前对话还没关联具体事项。请从对应的原对话追问，或打开事项逐项核对。\n\n" + strings.Join(choices, "\n") + "\n\n[查看全部进度](/progress)", nil
		}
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
	title := m.Title
	verdict := "尚未完结"
	next := "请核对验收条件，或告诉我还需要做什么。"
	switch {
	case m.Status == domain.MissionArchived:
		verdict = "已归档，未确认交付"
		next = "如要继续，请先恢复该事项。"
	case m.Status == domain.MissionCompleted && verified:
		verdict = "已核验完结"
		next = "本次约定的交付步骤均有回执。"
	case m.Status == domain.MissionCompleted:
		verdict = "已标记完成，缺少完整的独立验收证据"
		next = "如需继续核验，请重新打开事项。"
	default:
		for _, lane := range [][]ProgressItem{p.Doing, p.Waiting, p.Owner, p.Replied, p.Idle} {
			for _, row := range lane {
				if row.Mission != mid {
					continue
				}
				if row.Title != "" && row.Approval == "" {
					title = row.Title
				}
				next = plainLabel(row.Detail, 160)
				if row.Approval != "" {
					next = "操作需要你批准或拒绝。"
				}
				if row.NextCheck != nil {
					next += "。下次检查 " + row.NextCheck.Local().Format("01-02 15:04:05") + "。"
				}
				if row.AskAt != nil && !h.now().Before(*row.AskAt) {
					next += " 可以指定再等多久，或直接告诉我怎么做。"
				}
			}
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "**%s** · [%s](/missions/%s)\n\n", verdict, plainLabel(title, 70), mid)
	if why || len(revs) > 1 {
		fmt.Fprintf(&b, "**决策记录** · 第 %d 版 · %s\n\n", rev.RevisionNo, rev.CreatedAt.Local().Format("2006-01-02 15:04"))
		if len(revs) > 1 {
			fmt.Fprintf(&b, "- 原目标 · %s\n", plainLabel(revs[len(revs)-2].Goal, 140))
		}
		fmt.Fprintf(&b, "- 当前目标 · %s\n", plainLabel(originalInstruction(rev.Goal), 180))
		reason := rev.Reason
		if reason == "" || reason == "initial mission creation" {
			reason = "记录中没有单独说明修改原因"
		}
		fmt.Fprintf(&b, "- 原因 · %s\n\n", plainLabel(reason, 200))
		// This is attributed public progress, never an acceptance receipt.
		// Restrict the lookup to the actual reply to the verified command.
		if why && c.Command != "" && c.Thread != "" {
			var explanation string
			err := h.store.Reader().QueryRowContext(ctx, `SELECT t.progress_before FROM instructions i
				JOIN messages r ON r.id=json_extract(i.item,'$.reply_message_id') AND r.session_id=i.session_id
				JOIN tool_runs t ON t.message_id=r.id AND t.thread_id=r.thread_id AND t.session_id=r.session_id
				WHERE i.id=? AND r.thread_id=? AND r.sender_type='assistant' AND r.recalled=0
				AND t.kind<>'thinking' AND trim(t.progress_before)<>'' ORDER BY t.rowid DESC LIMIT 1`, c.Command, c.Thread).Scan(&explanation)
			if err == nil {
				fmt.Fprintf(&b, "[执行时的公开说明](/c/%s) · %s\n\n", c.Thread, plainLabel(explanation, 220))
			}
		}
	}
	if len(checks) != 0 {
		b.WriteString("**完成清单**\n\n")
		for _, ev := range checks {
			label := "未满足"
			if ev.Missing {
				label = "无法判断"
			} else if ev.Passed {
				label = "已满足"
			}
			fmt.Fprintf(&b, "- %s · %s · %s\n", ev.Step, label, plainLabel(ev.Detail, 110))
		}
		b.WriteString("\n")
	}
	if !c.AutoClose && len(rev.Milestones) > 0 {
		b.WriteString("**人工验收条件**\n\n")
		for i, goal := range rev.Milestones {
			status := "待核对"
			if f.checked[i] {
				status = "已勾选"
			}
			fmt.Fprintf(&b, "- %s · %s\n", plainLabel(goal, 140), status)
		}
		b.WriteString("\n")
	} else if len(checks) == 0 {
		b.WriteString("没有独立检查记录。仅有对话回复无法确认交付。\n\n")
	}
	if open > 0 {
		fmt.Fprintf(&b, "还有 %d 个子任务未完成。\n\n", open)
	}
	if c.AutoClose && f.unchecked() > 0 {
		fmt.Fprintf(&b, "还有 %d 条验收条件未勾选。\n\n", f.unchecked())
	}
	fmt.Fprintf(&b, "**当前情况与下一步**\n\n%s", next)
	if c.Thread != "" {
		fmt.Fprintf(&b, "\n\n[查看原对话](/c/%s)", c.Thread)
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
}

type deliveryFacts struct {
	control    store.MissionControl
	checked    map[int]bool
	open       int
	milestones int
	checks     []store.CheckResult
	verified   bool
}

// Read the current revision, receipts and task count in one SQLite snapshot.
// The progress page also uses this query for its recent completions, so avoid
// loading every task report and historical revision.
func (h *Hub) deliveryFacts(ctx context.Context, m domain.Mission) (deliveryFacts, error) {
	var f deliveryFacts
	var control, checked string
	err := h.store.Reader().QueryRowContext(ctx, `SELECT coalesce(w.control_json,''),
		CASE WHEN w.revision=m.current_revision_no THEN w.checked_json ELSE '[]' END,
		json_array_length(r.milestones_json),
		(SELECT count(*) FROM tasks WHERE mission_id=m.id AND status<>'done')
		FROM missions m JOIN mission_revisions r ON r.id=m.current_revision_id
			AND r.mission_id=m.id AND r.revision_no=m.current_revision_no
		LEFT JOIN mission_workspace w ON w.mission_id=m.id
		WHERE m.id=? AND m.current_revision_no=? AND m.status=?`, m.ID, m.CurrentRevisionNo, m.Status).
		Scan(&control, &checked, &f.milestones, &f.open)
	if err != nil {
		return f, err
	}
	if control != "" {
		if err := json.Unmarshal([]byte(control), &f.control); err != nil {
			return f, err
		}
		if f.control.Revision != m.CurrentRevisionNo {
			f.control = store.MissionControl{}
		}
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
	f.verified = m.Status == domain.MissionCompleted && f.control.VerifiedJob() && f.open == 0 && f.unchecked() == 0
	return f, nil
}

func (f deliveryFacts) unchecked() int {
	return f.milestones - len(f.checked)
}

func (f deliveryFacts) completionDetail() string {
	if f.verified {
		if f.control.Detail == "" {
			return "已核验完结"
		}
		return "已核验完结 · " + f.control.Detail
	}
	detail := "已标记完成，未核实独立交付"
	if f.open > 0 {
		detail += fmt.Sprintf(" · %d 个子任务未完成", f.open)
	}
	if n := f.unchecked(); n > 0 {
		detail += fmt.Sprintf(" · %d 条验收条件未勾选", n)
	}
	return detail
}

// Counts are safe for read-only viewers. Step details carry commits and
// summaries, so only the owner workspace receives the checklist itself.
func (f deliveryFacts) public(owner bool) MissionDelivery {
	d := MissionDelivery{Verified: f.verified, Steps: len(f.checks), OpenTasks: f.open, Unchecked: f.unchecked()}
	for _, ev := range f.checks {
		if ev.Passed && !ev.Missing {
			d.Passed++
		}
	}
	if owner {
		d.Checklist = f.checks
	}
	return d
}
