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

	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/store"
)

// One read model for the Web, the owner DM and instantaneous status answers.
type ProgressItem struct {
	reviewNote
	Recorded   bool                `json:"recorded,omitempty"`
	SignIn     bool                `json:"sign_in,omitempty"` // it fails again until someone has signed in on its device
	Delay      *turnDelay          `json:"delay,omitempty"`
	Unsent     *unsentWords        `json:"unsent,omitempty"`
	Matter     string              `json:"matter,omitempty"` // joins the actions on the owner's desk
	Mission    domain.MissionID    `json:"mission_id,omitempty"`
	WaitID     domain.TriggerID    `json:"wait_id,omitempty"`
	Thread     domain.ThreadID     `json:"thread_id,omitempty"`
	Approval   domain.ApprovalID   `json:"approval_id,omitempty"`
	Trigger    domain.TriggerID    `json:"trigger_id,omitempty"` // the scheduled task it is about
	Name       string              `json:"trigger_name,omitempty"`
	Path       string              `json:"path,omitempty"` // where the owner sees to that task
	Title      string              `json:"title"`
	Detail     string              `json:"detail"`
	Generation string              `json:"generation,omitempty"`
	Phase      string              `json:"phase"`
	Step       string              `json:"step,omitempty"`    // what the executor said last, see lastSaid
	Project    string              `json:"project,omitempty"` // tells apart what has the same name
	Since      time.Time           `json:"since"`
	AskAt      *time.Time          `json:"ask_at,omitempty"`
	NextCheck  *time.Time          `json:"next_check,omitempty"`
	Evidence   []store.CheckResult `json:"evidence,omitempty"`
	Verified   bool                `json:"verified,omitempty"` // done, and the receipts prove it
	Unassigned bool                `json:"unassigned,omitempty"`
	Notice     *PageNotice         `json:"notice,omitempty"`
	Message    string              `json:"message_id,omitempty"` // whose failure it is, to say that the owner has seen it
	Limit      string              `json:"limit,omitempty"`      // the turn that waits for its quota, to call that off
	GroupAsk   *groupAskView       `json:"group_ask,omitempty"`
	Choice     *choiceView         `json:"choice,omitempty"`

	// What it takes to close a goal that waits for the owner's word: the version
	// of it he saw, and what he named as proof that it is done.
	Goal     *goalBrief       `json:"goal,omitempty"` // it is being pursued, see pursue.go
	Revision int              `json:"revision,omitempty"`
	Criteria []string         `json:"criteria,omitempty"`
	Checked  []int            `json:"checked,omitempty"`
	ResultID domain.MessageID `json:"result_id,omitempty"`
	Holds    []string         `json:"holds,omitempty"` // what waits for this one to be done

	// What it changed and has not committed, and what the owner can do about it.
	Files    []string `json:"files,omitempty"`
	Recheck  string   `json:"recheck,omitempty"`  // the answer that has them checked as they are
	Checking bool     `json:"checking,omitempty"` // that is going on, and can be stopped

	Outcome   string     `json:"outcome,omitempty"` // what came of it in a sentence, see showOutcomes
	OutcomeAt time.Time  `json:"outcome_at,omitzero"`
	Live      string     `json:"live,omitempty"` // live, queued, or none if nothing says that its change is
	LiveAt    *time.Time `json:"live_at,omitempty"`

	Copy         domain.SessionID `json:"copy,omitempty"` // has a copy with changes that are not in his directory
	CopyReadOnly bool             `json:"copy_read_only,omitempty"`
	queuedAt     time.Time        // first pending mission instruction, before a device takes it
	stopTarget   domain.ThreadID  // single task named in a stop choice
	changed      time.Time        // most recent recorded edit
	staged       bool             // verified in the rehearsal environment only
	integrated   bool             // committed without a production receipt
	uncommitted  bool             // the checkout may have no file list on older devices
	told         string           // the detail, as long as it is only what it was told to do
}

func (it ProgressItem) choiceID() string {
	if it.Choice == nil {
		return ""
	}
	return it.Choice.ID
}

type Progress struct {
	openGoals  map[domain.MissionID]int
	goalTitles map[domain.MissionID]string
	projects   map[domain.MissionID]string // that they belong to

	Workspaces  []ProgressItem `json:"workspaces,omitempty"`
	Home        []deskMatter   `json:"home,omitzero"` // same list without enabling the front desk agent or its other views
	Desk        []deskMatter   `json:"desk,omitzero"`
	Conditions  []WaitInfo     `json:"conditions"`            // see currentWaits
	EndedWaits  int            `json:"ended_waits,omitempty"` // how many are on record, see waitRoutes
	Replied     []ProgressItem `json:"replied"`
	Idle        []ProgressItem `json:"idle"`
	Interrupted []ProgressItem `json:"interrupted"`
	Shelved     []ProgressItem `json:"shelved,omitempty"` // did not get done, and nobody waits for them any more
	Summary     string         `json:"summary"`
	CanAnswer   bool           `json:"can_answer"`
	Doing       []ProgressItem `json:"doing"`
	Owner       []ProgressItem `json:"owner"`
	Waiting     []ProgressItem `json:"waiting"`
	Done        []ProgressItem `json:"done"`
	Recent      []ProgressItem `json:"recent"` // always empty; a page from before 2026-12-23 that is still open counts it
}

// doneShown is how long something counts as just done.
const doneShown = 24 * time.Hour

func (h *Hub) progress(ctx context.Context) (Progress, error) {
	return progressSince(ctx, h, h.now().Add(-doneShown))
}

// progressSince counts as just done what was done since then.
func progressSince(ctx context.Context, h *Hub, since time.Time) (Progress, error) {
	p := Progress{Replied: []ProgressItem{}, Idle: []ProgressItem{}, Interrupted: []ProgressItem{}, Doing: []ProgressItem{}, Owner: []ProgressItem{}, Waiting: []ProgressItem{}, Done: []ProgressItem{}, Recent: []ProgressItem{}}
	missions, e := h.store.ProgressMissions(ctx, since)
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
	choices, e := h.store.OpenChoices(ctx, "")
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
	for _, it := range missed {
		if !hasSeen(ctx, h, it.Message) {
			p.Owner = append(p.Owner, it)
		}
	}
	waits, waiting, e := runsThatWait(ctx, h)
	limits, standsFor, e2 := runsAfterLimit(ctx, h, controls)
	if waits = append(waits, limits...); cmp.Or(e, e2) != nil {
		return p, cmp.Or(e, e2)
	}
	projects, e := projectNames(ctx, h)
	if e != nil {
		return p, e
	}
	shown := make([]domain.MissionID, len(missions))
	for i, m := range missions {
		shown[i] = m.ID
	}
	open, e := h.store.OpenWaits(ctx, shown)
	if e == nil {
		p.Conditions, e = describeWaits(ctx, h, open, missions, controls, projects)
	}
	if e != nil {
		return p, e
	}
	p.projects = projects
	awaited := make(map[domain.MissionID]bool)
	waitByID := make(map[domain.TriggerID]WaitInfo)
	latestWait := make(map[domain.MissionID]WaitInfo)
	for _, item := range p.Conditions {
		waitByID[item.ID] = item
		if item.State == "waiting" && !item.Early {
			awaited[item.DependsOn] = true
		}
		if _, ok := latestWait[item.Mission]; !ok {
			latestWait[item.Mission] = item
		}
	}
	failed, e := failedTurns(ctx, h)
	if e != nil {
		return p, e
	}
	failed = slices.DeleteFunc(failed, func(f failedTurn) bool { // the row of the task says it all, also when it was put away
		return f.Trigger != "" && slices.ContainsFunc(missed, func(it ProgressItem) bool { return it.Trigger == f.Trigger })
	})
	p.openGoals, p.goalTitles = make(map[domain.MissionID]int, len(missions)), make(map[domain.MissionID]string, len(missions))
	for _, m := range missions {
		p.goalTitles[m.ID] = m.Title
		if m.Status != domain.MissionCompleted && m.Status != domain.MissionArchived {
			p.openGoals[m.ID] = m.CurrentRevisionNo
		}
	}
	tm := map[domain.ThreadID]domain.Thread{}
	running := map[domain.MissionID]domain.Thread{}
	for _, r := range waits {
		if r.Mission == "" || r.Limit != "" { // or the card of the goal says how that goes
			p.Waiting = append(p.Waiting, r)
		}
	}
	needs := map[domain.MissionID]bool{}
	uncertain := map[domain.MissionID]domain.Thread{}
	broken := map[domain.MissionID][]failedTurn{}
	for _, a := range approvals {
		waiting[a.ThreadID] = true
	}
	for i, t := range threads {
		if p.openGoals[t.MissionID] == 0 { // what is said after a mission is closed is not for it any more
			t.MissionID, threads[i].MissionID = "", ""
		}
		tm[t.ID] = t
		// A stop retires the approval before the device reports the end.
		// Keep the turn visible without inventing a new approval from its status.
		if t.Status == "waiting_approval" && !waiting[t.ID] {
			if note := stopNote(ctx, h, t.ID); note != "" {
				waiting[t.ID] = true
				if t.MissionID != "" {
					running[t.MissionID] = t
				} else {
					p.Doing = append(p.Doing, ProgressItem{Thread: t.ID, Title: feishu.CleanThreadTitle(t.Title), Phase: "running", Detail: note, Unassigned: true, Since: t.UpdatedAt})
				}
				continue
			}
		}
		if t.MissionID != "" && !waiting[t.ID] && (t.Status == "outcome_unknown" || t.Status == "waiting_approval") {
			uncertain[t.MissionID] = t
		}
		if t.MissionID != "" && (t.Status == "running" || t.Status == "queued" || t.Status == "starting") {
			running[t.MissionID] = t
		}
	}
	for _, f := range failed {
		broken[f.Mission] = append(broken[f.Mission], f)
	}
	for _, a := range approvals {
		t := tm[a.ThreadID]
		if t.MissionID != "" {
			needs[t.MissionID] = true
		}
		title := feishu.CleanThreadTitle(t.Title)
		if title == "" {
			title = say.T("处理审批")
		}
		p.Owner = append(p.Owner, ProgressItem{Mission: t.MissionID, Thread: t.ID, Approval: a.ID, Title: title, Phase: "approval", Detail: whatToApprove(ctx, h, a), Since: a.CreatedAt})
	}
	for _, c := range choices {
		if p.openGoals[c.Mission] == 0 {
			c.Mission = ""
		}
		if t, ok := tm[c.Thread]; !ok || !atWork(t) { // with something else
			waiting[c.Thread] = true
			needs[c.Mission] = c.Mission != ""
		}
		p.Owner = append(p.Owner, ProgressItem{Mission: c.Mission, Thread: c.Thread, Title: cmp.Or(feishu.CleanThreadTitle(c.Title), say.T("等你选")), Phase: phaseChoice, Detail: say.T("要你选一个做法：%s", c.Question), Since: c.At, Choice: viewChoice(c), stopTarget: stopTarget(c)})
	}
	for _, m := range missions {
		if m.Status == domain.MissionArchived || needs[m.ID] {
			continue
		}
		r := ProgressItem{Mission: m.ID, Title: titleOf(m, latestWait[m.ID]), Since: m.UpdatedAt, Project: projects[m.ID]}
		if m.Status == domain.MissionCompleted {
			r.Phase = "done"
			f, err := h.deliveryFacts(ctx, m)
			if err != nil {
				r.Detail = say.T("已标记完成，暂时无法核对交付记录")
			} else {
				r.Detail = f.completionDetail()
				r.Evidence = f.checks
				r.Verified = f.verified
				r.uncommitted = f.control.Uncommitted.Open()
				if f.control.VerifiedJob() {
					r.staged = f.control.Job.Finish == "staging"
					r.integrated = f.control.Job.Finish == "commit"
				}
				r.Thread = f.control.Thread
			}
			p.Done = append(p.Done, r)
			continue
		}
		c, tracked := controls[m.ID]
		tracked = tracked && c.Phase != ""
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
		if at := askAt(h, c); !at.IsZero() {
			r.AskAt = &at
		}
		showUncommitted(ctx, h, c, &r)
		if c.WaitID != "" {
			if condition, ok := waitByID[c.WaitID]; ok {
				r.WaitID = c.WaitID
				r.NextCheck = condition.Next
				r.Detail = say.T("等待%s", condition.Target)
				if condition.work {
					r.Detail = say.T("在等%s", condition.Target)
				}
				if condition.goesOn { // nobody asks about that, see keepWaiting
					r.AskAt = nil
				}
				if condition.Plain != "" { // where the commit has got to is nothing he needs to follow
					r.Detail = condition.Plain
				} else if condition.Note != "" && condition.Early { // read just now
					r.Detail += " · " + condition.Note
				} else if condition.Note != "" {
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
				r.told = shorten(instructionSummary(*current), 100)
				r.Detail = r.told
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
		// A goal may be worked on in several conversations, and an answer in one
		// does not undo what broke off in another. A step that never got as far as
		// a conversation left its own record.
		ended := slices.IndexFunc(broken[m.ID], func(f failedTurn) bool { return f.waits })
		if ended < 0 {
			ended = slices.IndexFunc(broken[m.ID], func(f failedTurn) bool { return f.Thread == r.Thread })
		}
		var last failedTurn
		stuck := ended >= 0
		if stuck {
			last = broken[m.ID][ended]
		}
		if it := box.Latest; !stuck && it != nil && it.Status == "failed" && it.SessionID == "" && !c.Since.After(settledAt(*it)) {
			last, stuck = neverSent(ctx, h, *it), true
		}
		goal, criteria := pursuitNow(ctx, h, m), []store.MilestoneItem(nil)
		if goal != nil {
			criteria = criteriaOf(ctx, h, m.ID)
			r.Goal = &goalBrief{State: goal.State, Round: goal.Round, Limit: goal.Limit, Met: len(criteria) - len(missingOf(criteria)), Total: len(criteria)}
		}
		active := running[m.ID].ID != ""
		_, changeHis := changeIsHis(c)
		rests := goal != nil && !goal.active() && !active && !c.Uncommitted.Open() && c.WaitID == "" && box.Queued == nil && box.Running == nil
		calledOff := c.Asked && c.Phase == "review" && c.Job == nil && c.WaitID == "" && box.Queued == nil && !c.Uncommitted.Open()
		if calledOff && active {
			r.Detail = ""
		}
		kept := answerKept(ctx, h, c)
		// Alex has told him that the time had come, and nobody did the rest.
		rung := current != nil && current.Status == "failed" && !active && c.WaitID == "" && !rang(ctx, h, current.WaitID).IsZero()
		left := "" // to be told together with what else happened
		if text := c.Leftover(); text != "" && c.Uncommitted.GoesOn() && len(c.Unseen) == 0 {
			left = say.T(" · 之前的改动照常检查和提交")
		} else if text != "" {
			left = say.T(" · %s", text)
		}
		switch {
		case box.Review != nil:
			r.Thread, r.Phase, r.Generation = box.Review.ThreadID, "outcome_unknown", ""
			r.Detail = box.Review.Error
			if box.PreviousReview {
				r.Detail = say.T("旧版本执行结果待核对，当前版本无法派发")
			}
			r.Detail += left
			p.Interrupted = append(p.Interrupted, r)
		case uncertain[m.ID].ID != "" && !active && (uncertain[m.ID].Status != "outcome_unknown" || len(c.Unseen) > 0 || !c.Uncommitted.Open() && !awaitsWord(ctx, h, m, c)): // the device has been asked, then
			t := uncertain[m.ID]
			r.Thread, r.Phase, r.Generation = t.ID, t.Status, ""
			r.Detail = unresolvedReason(t.Status) + left
			if t.Status == "outcome_unknown" {
				p.Interrupted = append(p.Interrupted, r)
			} else {
				p.Owner = append(p.Owner, r)
			}
		case box.PreviousRunning != nil:
			r.Thread, r.Phase, r.Generation = box.PreviousRunning.ThreadID, "working", ""
			r.Detail = say.T("旧版本指令仍在执行，结束后再核对当前目标")
			if box.Queued != nil {
				r.Detail = say.T("旧版本指令仍在执行，新指令已排队")
			}
			p.Doing = append(p.Doing, r)
		case kept != "":
			r.Phase, r.Generation, r.AskAt = "offline", "", nil
			r.Detail = say.T("已收到你的答复。%s，等它回来就做", kept)
			p.Doing = append(p.Doing, r)
		case c.Blind != nil && len(c.Blind.Told) > 0 && !active:
			r.Phase, r.Detail = "review", blindText(ctx, h, c)
			p.Owner = append(p.Owner, r)
		case standsFor[m.ID] && !active && (!stuck || !last.waits) && c.WaitID == "" && (box.Queued == nil || comesAfterLimit(ctx, h, *box.Queued)) && box.Running == nil && !c.Uncommitted.GoesOn(): // when it goes on is all there is to say
		case m.Status == MissionPausedStatus && !active:
			r.Phase = "paused"
			r.Detail = say.T("连续 %d 次没做完，已自动暂停。", MissionMaxConsecutiveFailures)
			if why := lastFailure(last, box.Latest); why != "" {
				r.Detail += say.T("最后一次：%s。", why)
			}
			if left := c.Leftover(); left != "" {
				r.Detail += left + say.T("。")
			}
			r.Detail += say.T("想接着做，在原对话里说一声。")
			p.Owner = append(p.Owner, r)
		case goal.active() && !goal.His && !changeHis && !changeGoesOn(c) && c.WaitID == "":
			r.Thread = goal.Thread
			if detail := r.Detail; !r.Checking && r.Phase != "offline" {
				if r.Phase, r.Detail = "working", goal.words(criteria); c.Uncommitted.Open() {
					r.Detail += " · " + detail
				}
			}
			p.Doing = append(p.Doing, r)
		case rests && goal.State == goalAsks && !awaitsWord(ctx, h, m, c):
			r.Thread, r.Phase, r.Generation, r.Detail = goal.Thread, "review", "", goal.Reason
			p.Owner = append(p.Owner, r)
		case stuck && last.waits && !active:
			if !rung || last.limit {
				r.Detail = last.Detail
			}
			r.Thread, r.Phase, r.Since, r.Message = last.Thread, last.Phase, last.Since, last.Message
			r.Detail += left
			p.Owner = append(p.Owner, r)
		case rung && !stuck:
			r.Phase, r.Generation = "review", ""
			p.Owner = append(p.Owner, r)
		case awaitsWord(ctx, h, m, c):
			p.Owner = append(p.Owner, askWhetherDone(ctx, h, m, r, current, reached(ctx, h, c)))
		case rests && goal.State == goalMet:
			p.Owner = append(p.Owner, askWhetherDone(ctx, h, m, r, current, say.T("推到第 %d 轮，看起来做完了", goal.Round)))
		case rests:
			r.Phase, r.Generation, r.Detail = "idle", "", say.T("目标已暂停 · %s", goal.words(criteria))
			p.Idle = append(p.Idle, r)
		case calledOff && !active && c.LeftHalf():
			p.Owner = append(p.Owner, r)
		case calledOff && !active: // there was a wait, and the owner no longer wants it
			r.Phase = "idle"
			p.Idle = append(p.Idle, r)
		case c.Phase == "waiting" && waitByID[c.WaitID].liveBeforeWake() && c.Leftover() == "":
			// The wake still owns the next step, even between checks.
			r.AskAt = nil
			p.Waiting = append(p.Waiting, r)
		case c.Asked && !calledOff || stalled(h, c):
			if w := waitByID[c.WaitID]; w.Broke {
				r.Detail = behindIt(w.Note)
			} else if c.Phase != "review" {
				r.Detail = say.T("没有新进展 · %s", r.Detail)
			}
			p.Owner = append(p.Owner, r)
		case c.WaitID != "":
			p.Waiting = append(p.Waiting, r)
		case current != nil && current.Advance != nil && (current.Advance.State == "blocked" || current.Advance.State == "ready" || current.Advance.State == "paused"):
			r.Detail = current.Advance.Summary
			r.Phase = "review"
			p.Owner = append(p.Owner, r)
		case active || box.Queued != nil || box.Running != nil || tracked && (c.Phase == "checking" || c.Phase == "repairing" || c.Phase == "closing" || c.Phase == "queued" || c.Phase == "working" && c.Uncommitted.Open()):
			if !active && box.Running == nil && box.Queued != nil && c.Job == nil {
				r.queuedAt = box.Queued.EnqueuedAt
			}
			if r.Detail == "" {
				r.Detail = say.T("正在推进")
			}
			p.Doing = append(p.Doing, r)
		case stuck:
			r.Phase, r.Detail = "idle", say.T("上一轮没做完，还没有安排下一步。")
			p.Idle = append(p.Idle, r)
		case !tracked && current == nil && m.CurrentRevisionNo == 1 && say.Is(m.Ledger.Objective, projectSetupGoal):
			r.Phase = "idle"
			r.Detail = say.T("项目已创建，尚未安排工作。")
			p.Idle = append(p.Idle, r)
		case !tracked && box.Latest == nil:
			r.Phase, r.Detail = "idle", say.T("目标已记下，还没有安排下一步。")
			if m.CurrentRevisionNo > 1 {
				r.Detail = say.T("第 %d 版暂无执行指令，请在事项详情中安排下一步", m.CurrentRevisionNo)
			}
			p.Idle = append(p.Idle, r)
		case stoppedByOwner(ctx, h, r.Thread, current):
			r.Phase, r.Detail = "idle", say.T("你停止了上一轮，还没有安排下一步。")
			p.Idle = append(p.Idle, r)
		case goal.active() && goal.His && !active:
			r.Thread, r.Phase, r.Generation, r.Detail = goal.Thread, "review", "", goal.Reason
			p.Owner = append(p.Owner, r)
		case !c.LeftHalf() && c.Job == nil && len(c.Evidence) == 0 && (c.AskAt.IsZero() || c.Phase == "working") && onlyReplied(ctx, h, r.Thread, current):
			if awaited[m.ID] { // the next one starts from it, and nobody but the owner can tell whether it may
				p.Owner = append(p.Owner, askWhetherDone(ctx, h, m, r, current, say.T("已收到回复，没有独立检查过")))
				continue
			}
			// A reply is not an approval request. Preserve the unfinished
			// mission and its handover without claiming verified delivery.
			r.Phase, r.Generation = "replied", ""
			r.Detail = say.T("已收到回复，未核实独立交付。")
			if w, ok := latestWait[m.ID]; ok && current != nil && w.matches(current) {
				r.WaitID = w.ID
				if w.State == "met" && w.Kind != "git" {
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
			if r.Detail == "" || c.Phase == "working" {
				r.Detail = say.T("已有目标，等待你的下一步指令或验收")
			}
			p.Owner = append(p.Owner, r)
		}
	}
	broke, e := openEnds(ctx, h)
	if e != nil {
		return p, e
	}
	for _, t := range threads {
		if t.MissionID != "" || waiting[t.ID] {
			continue
		}
		r := ProgressItem{Thread: t.ID, Title: feishu.CleanThreadTitle(t.Title), Phase: t.Status, Unassigned: true, Since: t.UpdatedAt}
		switch t.Status {
		case "queued", "running", "starting":
			p.Doing = append(p.Doing, r)
		case "outcome_unknown":
			r.Detail, r.Message = say.T("会话已中断，执行结果未确认。不会自动重发。"), broke[t.ID].ask
			if !broke[t.ID].seen {
				p.Interrupted = append(p.Interrupted, r)
			}
		case "waiting_approval":
			r.Detail = say.T("未关联事项 · %s", unresolvedReason(t.Status))
			p.Owner = append(p.Owner, r)
		}
	}
	if e = showWhereAt(ctx, h, p.Doing, tm); e != nil {
		return p, e
	}
	answered, e := answeredTurns(ctx, h, since)
	if e != nil {
		return p, e
	}
	closed := map[string]bool{}
	for _, it := range p.Done {
		closed[string(it.Thread)+it.Title] = true
	}
	for _, it := range answered {
		if !waiting[it.Thread] && !closed[string(it.Thread)+it.Title] { // it stands there already, by what was done in it
			p.Done = append(p.Done, it)
		}
	}
	slices.SortStableFunc(p.Done, func(a, b ProgressItem) int { return b.Since.Compare(a.Since) })
	for _, f := range failed {
		if f.Mission == "" && f.waits && !waiting[f.Thread] {
			p.Owner = append(p.Owner, f.ProgressItem)
		}
	}
	asks, e := asksOnPage(ctx, h)
	if e != nil {
		return p, e
	}
	p.Owner = append(p.Owner, asks...)
	sayWhatHolds(&p, missions)
	if e = showCopies(ctx, h, &p); e != nil {
		return p, e
	}
	// A request to go ahead holds up a turn right now, so it comes first.
	slices.SortStableFunc(p.Owner, func(a, b ProgressItem) int {
		if (a.Approval != "") != (b.Approval != "") {
			return cmp.Compare(b.Approval, a.Approval)
		}
		return b.Since.Compare(a.Since)
	})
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

// lastFailure is why a goal failed the last time before it was paused.
func lastFailure(turn failedTurn, step *store.MissionMailboxItem) string {
	why := turn.why
	if why == "" && step != nil {
		why = store.RedactAndBoundPreview(step.Error, 200)
	}
	return strings.TrimRight(why, "。. ")
}

// showUncommitted lists what a goal changed and has not committed. While its
// device is away its check waits, and so does the clock.
func showUncommitted(ctx context.Context, h *Hub, c store.MissionControl, r *ProgressItem) {
	u := c.Uncommitted
	if !u.Open() {
		return
	}
	r.uncommitted = true
	r.Files = u.Files
	if c.Held() {
		r.Recheck = say.T(recheckWord(c))
		return
	}
	if c.Phase != "checking" && c.Phase != "closing" || c.Asked {
		return
	}
	r.Checking = c.Phase == "checking"
	since, there := h.nodes.since(u.Node)
	name := nameOfDevice(ctx, h, u.Node)
	switch {
	case !there:
		r.Phase, r.AskAt = "offline", nil
		r.Detail = say.T("%s 不在线，等它回来接着检查，这段时间不计时", name)
	case r.AskAt != nil && r.AskAt.After(c.AskAt):
		r.Detail += say.T(" · %s 在 %s 回来，从那时起重新计时", name, since.Local().Format("15:04"))
	}
}

func settledAt(it store.MissionMailboxItem) time.Time {
	if it.ProcessedAt != nil {
		return *it.ProcessedAt
	}
	return it.EnqueuedAt
}

func lastStatus(ctx context.Context, h *Hub, tid domain.ThreadID) string {
	if tid == "" {
		return ""
	}
	th, _ := h.store.GetThread(ctx, tid)
	return th.Status
}

func stoppedByOwner(ctx context.Context, h *Hub, tid domain.ThreadID, step *store.MissionMailboxItem) bool {
	ended := lastStatus(ctx, h, tid)
	return ended == "interrupted" || ended != "completed" && step != nil && step.Status == "interrupted"
}

// onlyReplied is for a goal whose last turn ended with an answer. One set in a
// conversation has no step of its own on record.
func onlyReplied(ctx context.Context, h *Hub, tid domain.ThreadID, step *store.MissionMailboxItem) bool {
	if step != nil && step.Status == "done" {
		return step.Advance == nil && step.ReplyID != ""
	}
	return lastStatus(ctx, h, tid) == "completed"
}

// awaitsWord tells whether everything that can be checked of a goal has been,
// so that only its owner's word is missing.
func awaitsWord(ctx context.Context, h *Hub, m domain.Mission, c store.MissionControl) bool {
	if !c.Asked || c.Phase != "review" || c.Uncommitted.Open() || !c.VerifiedJob() {
		return false
	}
	f, err := h.deliveryFacts(ctx, m)
	return err == nil && f.open == 0
}

func askWhetherDone(ctx context.Context, h *Hub, m domain.Mission, r ProgressItem, current *store.MissionMailboxItem, reached string) ProgressItem {
	r.Phase, r.Detail, r.Revision = "confirm", say.T("%s。等你确认是否做完。", reached), m.CurrentRevisionNo
	if _, revs, err := h.store.GetMission(ctx, m.ID); err == nil && len(revs) > 0 && revs[len(revs)-1].RevisionNo == r.Revision {
		r.Criteria = revs[len(revs)-1].Milestones
		if current != nil && r.Thread == current.ThreadID && current.ReplyID != "" && h.canReview(ctx, m, *current) {
			r.ResultID = current.ReplyID
		}
		if w, err := h.store.MissionWorkspace(ctx, m.ID, r.Revision); err == nil {
			for i := range r.Criteria {
				if slices.Contains(w.Checked, i) {
					r.Checked = append(r.Checked, i)
				}
			}
		}
	}
	return r
}

func unresolvedReason(status string) string {
	switch status {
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
	if p.CanAnswer = h.ownerWorkspace(r); !p.CanAnswer {
		p.Workspaces = nil
	} else {
		p = withHandover(r.Context(), h, p)
		if err := showOutcomes(r.Context(), h, &p); err != nil {
			http.Error(w, say.T("进度读取失败"), http.StatusInternalServerError)
			return
		}
		if err := showUnsent(r.Context(), h, &p); err != nil {
			http.Error(w, say.T("进度读取失败"), http.StatusInternalServerError)
			return
		}
		d := readDesk(r.Context(), h)
		showDelays(r.Context(), h, &p, d.On)
		if err := showDesk(r.Context(), h, d, &p); err != nil {
			http.Error(w, say.T("总台进度读取失败"), http.StatusInternalServerError)
			return
		}
		if !d.On {
			p.Home, p.Desk = p.Desk, nil
		}
	}
	p.Conditions = currentWaits(p)
	if p.EndedWaits, err = h.store.EndedWaits(r.Context()); err == nil && p.CanAnswer {
		err = showOrigins(r.Context(), h, p.Conditions)
	}
	if err != nil {
		http.Error(w, say.T("进度读取失败"), http.StatusInternalServerError)
		return
	}
	for i, it := range p.Owner {
		if p.CanAnswer {
			break
		}
		if it.Choice != nil {
			p.Owner[i].Detail = say.T("要你选一个做法")
		}
		p.Owner[i].GroupAsk, p.Owner[i].Choice = nil, nil // what was held back from a group is not for whoever else reads along here
	}
	for i := range p.Doing { // what to do is no answer to what it is doing
		if it := &p.Doing[i]; it.told != "" && it.Detail == it.told {
			it.Detail = say.T("正在做")
		}
	}
	p.Summary = summaryFor(r.Context(), h, p, false) // preview of the owner DM
	writeJSON(w, 200, p)
}

func (h *Hub) progressSummary(ctx context.Context, web bool) (text string, about []domain.ThreadID) {
	p, err := h.progress(ctx)
	if err != nil {
		return say.T("暂时无法读取任务进度，请稍后再试。"), nil
	}
	p = withHandover(ctx, h, p)
	return summaryFor(ctx, h, p, web), p.about()
}

// summaryFor writes the summary for a page of ours or for Feishu, where links
// need the whole address and requests already have a card with buttons.
func summaryFor(ctx context.Context, h *Hub, p Progress, web bool) string {
	link := func(path string) string { return path }
	if !web {
		showNotices(ctx, h, p.Owner)
		if base := webBase(h); base == "" {
			link = nil
		} else {
			link = func(path string) string { return base + path }
		}
	}
	return p.summaryText(link) + scheduleLines(ctx, h, web)
}

// whatToApprove names the step and where it would run. What Alex asks itself
// runs nowhere.
func whatToApprove(ctx context.Context, h *Hub, a domain.Approval) string {
	if a.NodeID == "" {
		return say.T("批准或拒绝：%s", approvalStep(a))
	}
	return say.T("批准或拒绝：%s · %s", approvalStep(a), nameOfDevice(ctx, h, a.NodeID))
}

// about lists the conversations a summary is there for. Those that only ended
// fill it up when there is nothing else to report.
func (p Progress) about() (ids []domain.ThreadID) {
	list := slices.Concat(p.Doing, p.Owner, p.Waiting, p.Done)
	if open := slices.DeleteFunc(slices.Clone(list), func(it ProgressItem) bool { return it.Unassigned && it.Phase == "replied" }); len(open) > 0 {
		list = open
	} else {
		list = slices.Concat(list, p.Interrupted, p.Replied)
		list = list[:min(3, len(list))]
	}
	for _, it := range list {
		if it.Thread != "" && !slices.Contains(ids, it.Thread) {
			ids = append(ids, it.Thread)
		}
	}
	return ids
}

// Keep the summary short without silently dropping a decision. Every row leads
// to its work, and a lane to the page that lists all of it. link is nil where no
// address is known.
func (p Progress) summaryText(link func(path string) string) string {
	lanes := []struct {
		key, label string
		items      []ProgressItem
	}{{"doing", say.T("正在做"), p.Doing}, {"owner", say.T("等你"), p.Owner}, {"waiting", say.T("等条件"), p.Waiting}, {"done", say.T("刚完成"), p.Done}}
	// What waits for the owner is what he can act on, so up to five of that are listed.
	// The other lanes share what is left of four rows, but each has one.
	const ownerRows, maxRows = 5, 4
	remaining, others := maxRows-min(len(p.Owner), ownerRows), 0
	shown := make([]int, len(lanes))
	for i, lane := range lanes {
		if lane.key == "owner" {
			shown[i] = min(len(lane.items), ownerRows)
		} else if len(lane.items) > 0 {
			others++
		}
	}
	remaining = max(remaining, others)
	for row := 0; row < maxRows && remaining > 0; row++ {
		for i, lane := range lanes {
			if lane.key != "owner" && remaining > 0 && len(lane.items) > row {
				shown[i]++
				remaining--
			}
		}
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
	} else {
		text.WriteString(say.T("有 %d 件在做，有 %d 件在等你。\n\n", len(p.Doing), len(p.Owner)))
	}
	for lane, v := range lanes {
		if len(v.items) == 0 {
			continue
		}
		fmt.Fprintf(&text, "**%s · %d**", v.label, len(v.items))
		if more := len(v.items) - shown[lane]; more > 0 {
			if link != nil {
				text.WriteString(say.T(" · [另有 %d 项，查看全部](%s)", more, link("/progress?show="+v.key)))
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
			}
			if link != nil {
				switch {
				case it.Mission != "" && it.Approval == "":
					title = fmt.Sprintf("[%s](%s)", title, link("/missions/"+string(it.Mission)))
				case it.Thread != "":
					title = fmt.Sprintf("[%s](%s)", title, link("/c/"+string(it.Thread)))
				case it.GroupAsk != nil:
					title = fmt.Sprintf("[%s](%s)", title, link("/progress?show=owner"))
				}
			}
			width := 52
			if v.key == "owner" { // enough to decide by
				width = 120
			}
			fmt.Fprintf(&text, "- %s · %s", title, plainLabel(it.Detail, width))
			if n := it.Notice; n != nil && n.At != nil && it.Approval != "" {
				text.WriteString(say.T("。批准按钮在 %s 发你的那张卡上", n.At.Local().Format("15:04")))
			}
			text.WriteByte('\n')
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
		if link != nil {
			label = fmt.Sprintf("[%s](%s)", label, link("/progress?show="+v.items[0].Phase))
		}
		preview = plainLabel(v.items[0].Title, 36)
		other = append(other, label)
	}
	if len(other) > 0 {
		if len(other) == 1 && remaining > 0 {
			other = append(other, preview)
		}
		text.WriteString(strings.Join(other, "　") + "\n\n")
	}
	return strings.TrimSpace(text.String())
}
