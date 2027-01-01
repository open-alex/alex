package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/store"
)

// WaitInfo is display data, never a dispatch request. A fired wait tells us
// only that the work was resumed, not that its result was verified.
type WaitInfo struct {
	ID        domain.TriggerID `json:"id"`
	Mission   domain.MissionID `json:"mission_id"`
	Thread    domain.ThreadID  `json:"thread_id,omitempty"`
	DependsOn domain.MissionID `json:"depends_on,omitempty"`
	After     domain.ThreadID  `json:"after_thread_id,omitempty"` // a conversation that has to be done first
	Broke     bool             `json:"broke,omitempty"`           // what it waits for will not be done unless he does something
	Kind      string           `json:"kind"`
	State     string           `json:"state"`
	Title     string           `json:"title"`
	Project   string           `json:"project,omitempty"`
	Target    string           `json:"target"`
	Plain     string           `json:"plain,omitempty"` // how that stands, where the target is only good for a program
	Short     string           `json:"short,omitempty"` // the same in a word, for a narrow column
	Action    string           `json:"action"`
	Commit    string           `json:"commit,omitempty"`
	Branch    string           `json:"branch,omitempty"`
	Release   bool             `json:"release,omitempty"` // it waits for what comes of the release
	Count     int              `json:"count"`
	Last      *time.Time       `json:"last_at,omitempty"`
	Next      *time.Time       `json:"next_at,omitempty"`
	Note      string           `json:"note,omitempty"`
	Way       string           `json:"way,omitempty"`   // how that gets done after all
	Early     bool             `json:"early,omitempty"` // it begins once other work is done, without his word on that
	published string           // see releaseOf
	ended     bool             // it is over, whichever way
	board     string           // owner desk reads the same board as the wake
	work      bool             // it waits for other work
	goesOn    bool             // and that is under way

	Origin *store.WaitOrigin `json:"origin,omitempty"` // only the authenticated owner's page
}

var projectSetupGoal = say.Later("确定项目目标和验收标准")

const legacyWakeLead = "登记的等待条件已满足。按原要求继续未完成的工作，不再重复登记同一个等待。原要求为「"

func (w WaitInfo) liveBeforeWake() bool {
	return w.State == "waiting" && w.Release && w.published == releaseLive
}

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

// instructionSummary is what the owner reads of an instruction. What the Hub
// sends back for repair is written for the assistant and full of its log.
func instructionSummary(item store.MissionMailboxItem) string {
	if item.AuthorID == "coordinator" && item.Advance == nil {
		return say.T("上次独立检查未通过。请核对修复结果和最新验收记录。")
	}
	return originalInstruction(item.Instruction)
}

// A label is presentation metadata. It never changes a trigger or its
// condition, and old receipts can be annotated without replaying a command.
func waitSubjectKey(id domain.TriggerID) string { return "wait_subject:" + string(id) }

func branchLabel(ref string) string {
	return strings.TrimPrefix(strings.TrimPrefix(ref, "refs/remotes/"), "refs/heads/")
}

// onItsWay is what the owner reads of a commit that is not where it is waited for yet. Alex
// only looks whether it is there, and does not merge or release it.
func onItsWay(q waitRequest) (plain, short string) {
	if q.Kind == waitRelease {
		return say.T("改好了，排队上线"), say.T("排队上线")
	}
	return say.T("改好了，等它进 %s，由你或别的任务合入", branchLabel(q.Branch)), say.T("等合入")
}

// waitAction says what a wait belongs to and what happens once it is met. A
// commit's ID is an address, not a name.
func waitAction(m domain.Mission, tr domain.Trigger, q waitRequest) (title, action string) {
	action = originalInstruction(tr.Prompt)
	title = originalInstruction(m.Title)
	if strings.HasPrefix(title, legacyWakeLead) {
		title = originalInstruction(m.Ledger.Objective)
	}
	if title == "" || strings.HasPrefix(title, legacyWakeLead) {
		title = action
	}
	if q.Commit != "" {
		title = strings.ReplaceAll(title, q.Commit, say.T("目标提交"))
		action = strings.ReplaceAll(action, q.Commit, say.T("目标提交"))
	}
	return plainLabel(title, 90), plainLabel(action, 130)
}

// titleOf is the name of a mission. The first one it got may be the words that woke it, or
// have the address of a commit in it, and then what it waited for last knows a better one.
func titleOf(m domain.Mission, last WaitInfo) string {
	if m.CurrentRevisionNo == 1 && last.Title != "" && (strings.HasPrefix(m.Title, legacyWakeLead) || last.Commit != "" && strings.Contains(m.Title, last.Commit)) {
		return last.Title
	}
	return m.Title
}

// projectNames says which project each mission belongs to.
func projectNames(ctx context.Context, h *Hub) (map[domain.MissionID]string, error) {
	projects, err := h.store.ListProjects(ctx)
	names := map[domain.MissionID]string{}
	for _, p := range projects {
		for _, id := range p.MissionIDs {
			names[id] = p.Name
		}
	}
	return names, err
}

// waitFacts is what the words of some waits need to know. It is read for all of them in one
// go, however many they are.
type waitFacts struct {
	missions map[domain.MissionID]domain.Mission
	threads  map[domain.ThreadID]domain.Thread
	states   map[string]string
	replaced map[domain.TriggerID]bool // he said what to do instead
}

func readWaitFacts(ctx context.Context, h *Hub, list []domain.Trigger, asked []waitRequest, known []domain.Mission) (f waitFacts, err error) {
	f = waitFacts{missions: map[domain.MissionID]domain.Mission{}, threads: map[domain.ThreadID]domain.Thread{}}
	for _, m := range known {
		f.missions[m.ID] = m
	}
	var missions []domain.MissionID
	var threads []domain.ThreadID
	var keys []string
	var ids []domain.TriggerID
	for i, q := range asked {
		for _, id := range []domain.MissionID{list[i].MissionID, q.Mission} {
			if _, ok := f.missions[id]; id != "" && !ok {
				missions = append(missions, id)
			}
		}
		if q.After != "" {
			threads = append(threads, q.After)
		}
		keys = append(keys, waitReleaseKey(list[i].ID), waitSubjectKey(list[i].ID))
		ids = append(ids, list[i].ID)
	}
	if len(missions) > 0 {
		more, err := h.store.MissionsNamed(ctx, missions)
		if err != nil {
			return f, err
		}
		for _, m := range more {
			f.missions[m.ID] = m
		}
	}
	if len(threads) > 0 {
		named, err := h.store.ThreadsNamed(ctx, threads)
		if err != nil {
			return f, err
		}
		for _, th := range named {
			f.threads[th.ID] = th
		}
	}
	if f.states, err = h.store.StatesNamed(ctx, keys); err != nil {
		return f, err
	}
	f.replaced, err = h.store.IntervenedWaits(ctx, ids...)
	return f, err
}

// describeWaits says of each of these triggers what it waits for and how that stands. Whoever
// asks picks them, as those that ended stay on record: see Store.OpenWaits.
func describeWaits(ctx context.Context, h *Hub, list []domain.Trigger, missions []domain.Mission, controls map[domain.MissionID]store.MissionControl, names map[domain.MissionID]string) ([]WaitInfo, error) {
	out := []WaitInfo{}
	if len(list) == 0 {
		return out, nil
	}
	asked := make([]waitRequest, len(list))
	for i, tr := range list {
		if json.Unmarshal([]byte(tr.ScheduleExpr), &asked[i]) != nil {
			asked[i] = waitRequest{}
		}
	}
	facts, err := readWaitFacts(ctx, h, list, asked, missions)
	if err != nil {
		return nil, err
	}
	boards := readBoards(h.cfg.HomeDir)
	for i, tr := range list {
		q, m := asked[i], facts.missions[tr.MissionID]
		control := controls[tr.MissionID]
		x := WaitInfo{ID: tr.ID, Mission: tr.MissionID, Project: names[tr.MissionID], Kind: q.Kind, Thread: q.Thread, Count: tr.RunCount, Last: tr.LastRunAt, work: q.forWork(), Early: q.early(), board: q.Board,
			published: releaseOf(facts.states[waitReleaseKey(tr.ID)], q, boards), ended: tr.LastRunAt != nil || !tr.Enabled && !tr.PausedByRestore}
		x.Title, x.Action = waitAction(m, tr, q)
		if n := q.count(); n != "" {
			x.Action += " · " + n
		}
		switch {
		case facts.replaced[tr.ID]:
			x.State = "intervened"
			x.Count = 0
		case tr.RunCount > 0:
			x.State = "met"
		case tr.PausedByRestore:
			x.State = "paused"
		case tr.Enabled && control.WaitID == tr.ID && control.Revision == m.CurrentRevisionNo && m.Status == domain.MissionActive:
			x.State = "waiting"
			x.Note = plainLabel(tr.LastError, 140)
			if x.Early {
				first := h.checkCondition(ctx, tr.MissionID, control, q)
				x.Note, x.Broke, x.goesOn, x.Way = plainLabel(first.note, 140), first.ask, first.goesOn, first.way
			} else if !tr.NextRunAt.IsZero() {
				next := tr.NextRunAt
				x.Next = &next
			}
		case !tr.Enabled:
			x.State = "cancelled"
		default:
			x.State = "inactive"
		}
		describeWait(h, &x, q, tr.Prompt, facts)
		if x.State == "waiting" && (q.Kind == "git" || q.Kind == waitRelease) {
			x.Plain, x.Short = onItsWay(q)
			if x.liveBeforeWake() {
				x.Plain, x.Short = say.T("「%s」已上线", q.Subject), say.T("已上线")
			}
		}
		out = append(out, x)
	}
	return out, nil
}

// sayWhatHolds tells a task what waits for it, and what waits for a task that
// cannot go on by itself why that is.
func sayWhatHolds(p *Progress, missions []domain.Mission) {
	names := make(map[domain.MissionID]string, len(missions))
	for _, m := range missions {
		names[m.ID] = plainLabel(m.Title, 85)
	}
	lanes := [][]ProgressItem{p.Owner, p.Interrupted, p.Doing, p.Waiting, p.Idle}
	for i := range p.Conditions {
		w := &p.Conditions[i]
		if w.State != "waiting" || w.DependsOn == "" && w.After == "" {
			continue
		}
		var note string
		for n, lane := range lanes {
			for j := range lane {
				if it := &lane[j]; it.WaitID != w.ID && (w.DependsOn != "" && it.Mission == w.DependsOn || w.After != "" && it.Thread == w.After) {
					it.Holds = append(it.Holds, w.Title)
					if n < 2 || it.Phase == "idle" {
						note = whyStuck(*it, names[it.Mission])
					}
				}
			}
		}
		if note == "" || w.Early { // which says so already
			continue
		}
		w.Note = note
		for _, lane := range lanes {
			for j := range lane {
				if lane[j].WaitID == w.ID {
					lane[j].Detail += " · " + note
				}
			}
		}
	}
}

func whyStuck(it ProgressItem, name string) string {
	switch {
	case it.Approval != "":
		return say.T("「%s」在等你批准", name)
	case it.Phase == "confirm":
		return say.T("「%s」在等你确认做完", name)
	case it.Phase == "failed":
		return say.T("「%s」没做完，在等你处理", name)
	case it.Phase == "idle":
		return say.T("「%s」还没有安排下一步", name)
	}
	return say.T("「%s」在等你处理", name)
}

func describeWait(h *Hub, x *WaitInfo, q waitRequest, prompt string, facts waitFacts) {
	switch q.Kind {
	case waitThread:
		name := say.T("没有名字的那条")
		if th, ok := facts.threads[q.After]; ok {
			name, x.After = cmp.Or(plainLabel(feishu.CleanThreadTitle(th.Title), 60), name), th.ID
		}
		if q.After != "" {
			x.Title = strings.ReplaceAll(x.Title, string(q.After), name)
			x.Action = strings.ReplaceAll(x.Action, string(q.After), name)
		}
		x.Target = q.target(name)
	case "mission":
		dep := facts.missions[q.Mission]
		target := plainLabel(dep.Title, 60)
		if target == "" {
			target = say.T("前置事项")
		} else {
			x.DependsOn = dep.ID
		}
		// A pasted dependency ID is an address, not the display name.
		if q.Mission != "" {
			x.Title = strings.ReplaceAll(x.Title, string(q.Mission), target)
			x.Action = strings.ReplaceAll(x.Action, string(q.Mission), target)
		}
		x.Target = q.target(target)
	case "git":
		x.Commit = q.Commit
		x.Branch = branchLabel(q.Branch)
		subject := strings.TrimSpace(q.Subject)
		if subject == "" {
			subject = facts.states[waitSubjectKey(x.ID)]
		}
		if subject == "" {
			subject = say.T("目标代码变更")
		}
		if q.Commit != "" && strings.Contains(prompt, q.Commit) && x.Title == x.Action {
			x.Title = shorten(x.Action, 40) + " · " + plainLabel(subject, 48)
		}
		if x.Title == "" || strings.Contains(x.Title, q.Commit) && q.Commit != "" {
			x.Title = plainLabel(subject, 90)
		}
		x.Target = say.T("「%s」进入 %s", plainLabel(subject, 95), x.Branch)
	case waitRelease:
		x.Commit, x.Release = q.Commit, true
		x.Target = say.T("「%s」的发布结果", q.Subject)
		if x.State == "met" {
			switch x.published {
			case releaseLive:
				x.Target = say.T("「%s」已上线", q.Subject)
			case releaseFailed:
				x.Target = say.T("「%s」没过检查，没有上线", q.Subject)
			case releaseHeld:
				x.Target = say.T("「%s」被扣住，没有上线", q.Subject)
			}
		}
	case "check":
		switch q.Check {
		case "regression":
			x.Target = say.T("当前提交的本机完整回归通过")
		case protocol.CheckCI:
			x.Target = ciWords(q)
		default:
			x.Target = say.T("检查「%s」通过", plainLabel(q.Check, 64))
		}
	case "time":
		if !q.At.IsZero() {
			x.Target = clock(h.now(), q.At)
		}
	}
	if x.Target == "" {
		x.Target = say.T("等待条件详情暂不可用")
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
	facts, err := readWaitFacts(ctx, h, []domain.Trigger{{ID: w.ID}}, []waitRequest{q}, nil)
	if err != nil {
		return ""
	}
	describeWait(h, &w, q, it.Instruction, facts)
	return say.T("条件已满足，继续执行。%s", w.Target)
}
