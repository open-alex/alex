package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

// WaitInfo is display data, never a dispatch request. A fired wait tells us
// only that the work was resumed, not that its result was verified.
type WaitInfo struct {
	ID        domain.TriggerID `json:"id"`
	Mission   domain.MissionID `json:"mission_id"`
	Thread    domain.ThreadID  `json:"thread_id,omitempty"`
	DependsOn domain.MissionID `json:"depends_on,omitempty"`
	Kind      string           `json:"kind"`
	State     string           `json:"state"`
	Title     string           `json:"title"`
	Project   string           `json:"project,omitempty"`
	Target    string           `json:"target"`
	Action    string           `json:"action"`
	Commit    string           `json:"commit,omitempty"`
	Branch    string           `json:"branch,omitempty"`
	Count     int              `json:"count"`
	Last      *time.Time       `json:"last_at,omitempty"`
	Next      *time.Time       `json:"next_at,omitempty"`
	Note      string           `json:"note,omitempty"`
}

const projectSetupGoal = "确定项目目标和验收标准"
const legacyWakeLead = "登记的等待条件已满足。按原要求继续未完成的工作，不再重复登记同一个等待。原要求为「"

func (w WaitInfo) matches(item *store.MissionMailboxItem) bool {
	if item.WaitID != "" {
		return item.WaitID == w.ID
	}
	return w.Last != nil && item.EnqueuedAt.Equal(*w.Last) && (w.Thread == "" || item.ThreadID == w.Thread)
}

func originalInstruction(raw string) string {
	if s, ok := strings.CutPrefix(raw, legacyWakeLead); ok && strings.HasSuffix(s, "」。") {
		return strings.TrimSuffix(s, "」。")
	}
	return raw
}

// A label is presentation metadata. It never changes a trigger or its
// condition, and old receipts can be annotated without replaying a command.
func waitSubjectKey(id domain.TriggerID) string { return "wait_subject:" + string(id) }

func branchLabel(ref string) string {
	return strings.TrimPrefix(strings.TrimPrefix(ref, "refs/remotes/"), "refs/heads/")
}

var holdSuffix = regexp.MustCompile(`(?i)[，,。 ]*(?:先\s*)?hold\s*住[，,。 ]*$`)
var afterBranch = regexp.MustCompile(`^[，,。 ]*(?:之后|以后|后)?[，,。 ]*(?:再|就)?`)

// Remove only the recognized wait clause. The action can occur on either
// side of the clause and can itself contain the word 等.
func gitAction(instruction, commit string) string {
	loc := commitWait.FindStringSubmatchIndex(instruction)
	if loc == nil || !strings.EqualFold(instruction[loc[2]:loc[3]], commit) {
		return strings.ReplaceAll(instruction, commit, "目标提交")
	}
	before := strings.Trim(holdSuffix.ReplaceAllString(instruction[:loc[0]], ""), "，,。 ")
	after := strings.Trim(afterBranch.ReplaceAllString(instruction[loc[1]:], ""), "，,。 ")
	if after == "开始" || continueAfterWait.MatchString(after) && continueAfterWait.FindString(after) == after {
		after = ""
	}
	switch {
	case before != "" && after != "":
		return before + "，" + after
	case before != "":
		return before
	case after != "":
		return after
	default:
		return "继续原对话中的工作"
	}
}

func waitAction(m domain.Mission, tr domain.Trigger, q waitRequest) (string, string) {
	instruction := originalInstruction(tr.Prompt)
	title := originalInstruction(m.Title)
	if strings.HasPrefix(title, legacyWakeLead) {
		title = originalInstruction(m.Ledger.Objective)
	}
	if title == "" || strings.HasPrefix(title, legacyWakeLead) {
		title = instruction
	}
	action := instruction
	if continueAfterWait.MatchString(instruction) && title != instruction && !strings.HasPrefix(title, "登记的等待条件") && !commitWait.MatchString(instruction) {
		action = title
	}
	if q.Kind == "git" && q.Commit != "" && strings.Contains(action, q.Commit) {
		action = gitAction(instruction, q.Commit)
		if strings.Contains(title, q.Commit) {
			title = action
		}
	}
	if q.Kind == "check" && title == instruction && continueAfterWait.MatchString(instruction) {
		title = "检查通过后继续原任务"
		action = "回到原对话继续执行"
	}
	return plainLabel(title, 90), plainLabel(action, 130)
}

func (h *Hub) waitInfo(ctx context.Context, missions []domain.Mission, controls map[domain.MissionID]store.MissionControl) ([]WaitInfo, error) {
	triggers, e := h.store.ListTriggers(ctx)
	if e != nil {
		return nil, e
	}
	projects, e := h.store.ListProjects(ctx)
	if e != nil {
		return nil, e
	}
	names := map[domain.MissionID]string{}
	for _, p := range projects {
		for _, id := range p.MissionIDs {
			names[id] = p.Name
		}
	}
	all := map[domain.MissionID]domain.Mission{}
	for _, m := range missions {
		all[m.ID] = m
	}
	find := func(id domain.MissionID) domain.Mission {
		if m, ok := all[id]; ok {
			return m
		}
		m, _, _ := h.store.GetMission(ctx, id)
		all[id] = m
		return m
	}
	manual, e := h.store.IntervenedWaits(ctx)
	if e != nil {
		return nil, e
	}
	out := []WaitInfo{}
	for i := len(triggers) - 1; i >= 0; i-- {
		tr := triggers[i]
		if tr.Kind != "condition" {
			continue
		}
		var q waitRequest
		if json.Unmarshal([]byte(tr.ScheduleExpr), &q) != nil {
			q = waitRequest{}
		}
		m := find(tr.MissionID)
		control := controls[tr.MissionID]
		x := WaitInfo{ID: tr.ID, Mission: tr.MissionID, Project: names[tr.MissionID], Kind: q.Kind, Thread: q.Thread, Count: tr.RunCount, Last: tr.LastRunAt}
		x.Title, x.Action = waitAction(m, tr, q)
		switch {
		case manual[tr.ID]:
			x.State = "intervened"
			x.Count = 0
		case tr.RunCount > 0:
			x.State = "met"
		case tr.PausedByRestore:
			x.State = "paused"
		case tr.Enabled && control.WaitID == tr.ID && control.Revision == m.CurrentRevisionNo && m.Status == domain.MissionActive:
			x.State = "waiting"
			x.Note = plainLabel(tr.LastError, 140)
			if !tr.NextRunAt.IsZero() {
				next := tr.NextRunAt
				x.Next = &next
			}
		case !tr.Enabled:
			x.State = "cancelled"
		default:
			x.State = "inactive"
		}
		h.describeWait(ctx, &x, q, tr.Prompt, find)
		out = append(out, x)
	}
	return out, nil
}

func (h *Hub) describeWait(ctx context.Context, x *WaitInfo, q waitRequest, prompt string, find func(domain.MissionID) domain.Mission) {
	switch q.Kind {
	case "mission":
		dep := find(q.Mission)
		target := plainLabel(dep.Title, 85)
		if target == "" {
			target = "前置事项"
		} else {
			x.DependsOn = dep.ID
		}
		// A pasted dependency ID is an address, not the display name.
		if q.Mission != "" {
			x.Title = strings.ReplaceAll(x.Title, string(q.Mission), target)
			x.Action = strings.ReplaceAll(x.Action, string(q.Mission), target)
		}
		x.Target = "「" + target + "」完成"
		if q.Released {
			x.Target = "「" + target + "」发布并通过健康检查"
		}
	case "git":
		x.Commit = q.Commit
		x.Branch = branchLabel(q.Branch)
		subject := strings.TrimSpace(q.Subject)
		if subject == "" {
			subject, _ = h.store.GetSystemState(ctx, waitSubjectKey(x.ID))
		}
		if subject == "" {
			subject = "目标代码变更"
		}
		if q.Commit != "" && strings.Contains(prompt, q.Commit) && x.Title == x.Action {
			x.Title = shorten(x.Action, 40) + " · " + plainLabel(subject, 48)
		}
		if x.Title == "" || strings.Contains(x.Title, q.Commit) && q.Commit != "" {
			x.Title = "等待代码进入 " + x.Branch
		}
		x.Target = fmt.Sprintf("「%s」进入 %s", plainLabel(subject, 95), x.Branch)
	case "check":
		switch q.Check {
		case "regression":
			x.Target = "当前提交的本机完整回归通过"
		case "ci":
			x.Target = "项目的 CI 检查通过"
		default:
			x.Target = "检查「" + plainLabel(q.Check, 64) + "」通过"
		}
	case "time":
		if !q.At.IsZero() {
			x.Target = q.At.Local().Format("2006-01-02 15:04:05")
		}
	}
	if x.Target == "" {
		x.Target = "等待条件详情暂不可用"
	}
}

// Very early releases wrote an internally generated command with owner
// attribution. Match the message through the durable mailbox and the exact
// trigger transaction. User-entered text alone must never change attribution.
func (h *Hub) legacyWaitNotice(ctx context.Context, it store.MissionMailboxItem) string {
	if it.ControlRevision != 0 || it.AuthorID != "owner" || !strings.HasPrefix(it.RequestID, "control-") || originalInstruction(it.Instruction) == it.Instruction || it.EnqueuedAt.IsZero() {
		return ""
	}
	var w WaitInfo
	var raw string
	err := h.store.Reader().QueryRowContext(ctx, `SELECT id,schedule_expr FROM triggers
  WHERE kind='condition' AND mission_id=? AND enabled=0 AND run_count=1
  AND last_run_at=? AND prompt=?`, it.MissionID, it.EnqueuedAt.UTC().Format(time.RFC3339Nano), it.Instruction).Scan(&w.ID, &raw)
	var q waitRequest
	if err != nil || json.Unmarshal([]byte(raw), &q) != nil || q.Thread != it.ThreadID || q.Thread == "" {
		return ""
	}
	h.describeWait(ctx, &w, q, it.Instruction, func(id domain.MissionID) domain.Mission {
		m, _, _ := h.store.GetMission(ctx, id)
		return m
	})
	return "条件已满足，继续执行。" + w.Target
}
