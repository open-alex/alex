package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/store"
)

const stallInterval = time.Hour
const conditionInterval = time.Minute

type waitRequest struct {
	Kind        string                `json:"kind"`
	At          time.Time             `json:"at,omitempty"`
	Mission     domain.MissionID      `json:"mission_id,omitempty"`
	Released    bool                  `json:"released,omitempty"`
	Commit      string                `json:"commit,omitempty"`
	Subject     string                `json:"subject,omitempty"`
	Branch      string                `json:"branch,omitempty"`
	Check       string                `json:"check,omitempty"`
	Instruction string                `json:"instruction"`
	Deadline    time.Time             `json:"deadline,omitempty"`
	Thread      domain.ThreadID       `json:"thread_id,omitempty"`
	AnswerOnly  bool                  `json:"answer_only,omitempty"` // the instruction is a question, so the wake may not change anything
	Times       int                   `json:"times,omitempty"`       // how often in all, if the owner said
	Nth         int                   `json:"nth,omitempty"`         // which of them this is, from the second on
	Permission  domain.PermissionMode `json:"permission,omitempty"`  // of the turn that put it off. Alex sets it, see registerWait
	made        bool                  // the mission is there for nothing else
	replaces    domain.TriggerID      // the wait this one takes over from
	extended    bool                  // the same condition with more time
	id          domain.TriggerID      // of the wait it was read from
	name        string                // what it waits for, in words
}
type ownerAnswer struct {
	Generation  string                `json:"generation"`
	WaitSeconds int64                 `json:"wait_seconds,omitempty"`
	Instruction string                `json:"instruction,omitempty"`
	tier        domain.PermissionMode // picked with it in the conversation, or what the wait was put off with
}

func (h *Hub) controlMission(w http.ResponseWriter, r *http.Request, mid domain.MissionID, action string) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !h.ownerWorkspace(r) {
		http.Error(w, say.T("请在本人网页处理事项"), http.StatusForbidden)
		return
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384))
	dec.DisallowUnknownFields()
	var receipt string
	var err error
	if action == "wait" {
		var q waitRequest
		if dec.Decode(&q) != nil {
			http.Error(w, say.T("请检查等待条件"), http.StatusBadRequest)
			return
		}
		q.Permission = "" // it goes by the conversation, and nobody can say otherwise
		if receipt, err = h.registerWait(r.Context(), mid, q); err == nil {
			err = askedOnPage(r.Context(), h, mid)
		}
	} else {
		var q ownerAnswer
		if dec.Decode(&q) != nil {
			http.Error(w, say.T("请检查答复"), http.StatusBadRequest)
			return
		}
		receipt, err = h.answerControl(r.Context(), mid, q, action == "cancel-wait")
	}
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, store.ErrStaleControl) {
			code = http.StatusConflict
		}
		http.Error(w, err.Error(), code)
		return
	}
	writeJSON(w, 200, map[string]any{"mission_id": mid, "receipt": receipt})
}

var gitObject = regexp.MustCompile(`^[a-fA-F0-9]{7,64}$`)
var branchText = regexp.MustCompile(`^refs/(heads|remotes)/[a-zA-Z0-9_./-]+$`)
var checkName = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

func (h *Hub) registerWait(ctx context.Context, mid domain.MissionID, q waitRequest) (string, error) {
	m, _, err := h.store.GetMission(ctx, mid)
	if err != nil || m.Status != domain.MissionActive {
		return "", say.Errorf("只能给进行中的事项登记等待")
	}
	now := h.now()
	c, err := h.store.Control(ctx, mid)
	if err != nil {
		return "", err
	}
	if c.WaitID != q.replaces {
		return "", say.Errorf("已有等待，请先取消或调整原等待")
	}
	if c.Phase == "checking" || c.Phase == "closing" || c.Phase == "repairing" {
		return "", say.Errorf("正在核对本次交付，暂时不能替换为等待条件")
	}
	job := workUnderCheck(c)
	c.SetAside()
	c.PutOff = c.PutOff || q.made
	c.Reminder = q.Kind == "time" && q.AnswerOnly && (q.made || c.Reminder)
	if q.Thread != "" {
		th, e := h.store.GetThread(ctx, q.Thread)
		if e != nil || th.MissionID != mid || !h.localProfileAllowed(ctx, th) {
			return "", say.Errorf("对话不属于这个事项")
		}
		c.Thread = q.Thread
	}
	if q.Permission == "" {
		q.Permission = tierOf(ctx, h, SendRequest{ThreadID: c.Thread})
	}
	if q.made { // and there is no other goal than this
		c.Permission = q.Permission
	}
	all, err := h.store.HostedProjects(ctx)
	if err != nil {
		return "", err
	}
	project, bound := h.boundProject(ctx, mid, all)
	at := c             // where what is still being checked was made
	if q.Thread != "" { // wherever the conversation is by then, and whoever he talks to there
		c.Node, c.CWD, c.Harness = "", "", ""
	}
	if bound && !c.Reminder {
		c.Node, c.CWD = project.NodeID, project.Repository
	}
	desc, due, err := waitTerms(ctx, h, m, &q, project, bound)
	if err != nil {
		return "", err
	}
	c.Revision = m.CurrentRevisionNo
	c.Since = now
	c.AskAt = now.Add(stallInterval)
	c.Asked = false
	c.Detail = desc
	c.Phase = "waiting"
	if !q.Deadline.IsZero() {
		c.AskAt = q.Deadline
	}
	if q.Kind == "time" {
		c.AskAt = time.Time{} // it comes by itself, there is nothing to ask about
	}
	text := q.Instruction
	q.Instruction = ""
	raw, _ := json.Marshal(q)
	tr := &domain.Trigger{ID: domain.TriggerID(domain.NewID("trg")), AgentID: m.AgentID, MissionID: mid, Kind: "condition", Name: desc, ScheduleExpr: string(raw), Prompt: text, Enabled: true, TargetNode: string(c.Node), NextRunAt: due}
	if _, err = h.store.ChangeControl(ctx, mid, store.ControlChange{State: c, Wait: tr, FinishWait: q.replaces, Now: now}); err != nil {
		return "", err
	}
	h.publishControl(mid)
	if job != nil {
		if err = setApart(ctx, h, m, project.ID, at, *job); err != nil {
			return "", err
		}
	}
	if q.Kind == "time" {
		return timeReceipt(now, q, text), nil
	}
	when := say.T("每 60 秒检查一次")
	receipt := say.Later("已登记等待，条件是%s。%s，不调用模型。到 %s 仍没有进展会问你，可以指定再等多久或直接发指令。")
	if q.extended {
		receipt = say.Later("已延长等待，条件是%s。%s，不调用模型。到 %s 仍没有进展会问你，可以指定再等多久或直接发指令。")
	}
	return say.T(receipt, desc, when, c.AskAt.Local().Format("01-02 15:04:05")), nil
}

// waitTerms refuses a condition that cannot come true and says what the others
// mean and when to look first. m may still be without an ID.
func waitTerms(ctx context.Context, h *Hub, m domain.Mission, q *waitRequest, project store.HostedProject, bound bool) (desc string, due time.Time, err error) {
	now := h.now()
	fail := func(err error) (string, time.Time, error) { return "", due, err }
	q.Instruction = strings.TrimSpace(q.Instruction)
	if q.Instruction == "" || len(q.Instruction) > 6000 || (!q.Deadline.IsZero() && !q.Deadline.After(now)) {
		return fail(say.Errorf("请给出条件满足后要做的事和有效的时间"))
	}
	due = now.Add(conditionInterval)
	switch q.Kind {
	case "time":
		if !q.At.After(now) {
			return fail(say.Errorf("请指定未来的时间"))
		}
		return q.At.Local().Format("01-02 15:04"), q.At, nil
	case "mission":
		target, _, e := h.store.GetMission(ctx, q.Mission)
		if e != nil || q.Mission == m.ID || target.AgentID != m.AgentID {
			return fail(say.Errorf("请选择另一个事项"))
		}
		desc = say.T("「%s」完成", target.Title)
		if q.Released {
			desc = say.T("「%s」部署并通过健康回读", target.Title)
		}
		// Refuse a dependency cycle rather than wait for a condition that cannot occur.
		for seen := map[domain.MissionID]bool{m.ID: true}; ; {
			if seen[target.ID] {
				return fail(say.Errorf("这会让事项互相等待"))
			}
			seen[target.ID] = true
			next, e := h.store.Control(ctx, target.ID)
			if e != nil {
				return "", due, e
			}
			if next.WaitID == "" {
				break
			}
			tr, e := h.store.GetTrigger(ctx, next.WaitID)
			if e != nil {
				return "", due, e
			}
			var spec waitRequest
			if json.Unmarshal([]byte(tr.ScheduleExpr), &spec) != nil || spec.Kind != "mission" {
				break
			}
			target, _, e = h.store.GetMission(ctx, spec.Mission)
			if e != nil {
				return "", due, e
			}
		}
		return desc, due, nil
	case "git", "check":
		if !bound {
			return fail(say.Errorf("该事项还没有登记可检查的仓库"))
		}
		if q.Kind == "git" {
			if !gitObject.MatchString(q.Commit) || !branchText.MatchString(q.Branch) || strings.Contains(q.Branch, "..") {
				return fail(say.Errorf("请指定提交和完整分支引用"))
			}
			q.Subject = plainLabel(q.Subject, 95)
			if q.Subject == "" && h.nodes.IsOnline(project.NodeID) {
				timed, stop := context.WithTimeout(ctx, 1200*time.Millisecond)
				result, e := h.nodes.callRPC(timed, project.NodeID, protocol.MethodProjectProbe, protocol.ProjectProbe{Kind: "git", Repository: project.Repository, Commit: q.Commit, Branch: q.Branch}, time.Second)
				stop()
				var info protocol.ProbeResult
				if e == nil && json.Unmarshal(result, &info) == nil {
					q.Subject = plainLabel(info.Subject, 95)
				}
			}
			return say.T("「%s」进入 %s", cmp.Or(q.Subject, say.T("目标代码变更")), branchLabel(q.Branch)), due, nil
		}
		if !checkName.MatchString(q.Check) {
			return fail(say.Errorf("请指定设备上已登记的检查名"))
		}
		if q.Check == "regression" {
			if project.CIProbe != "regression" || project.Check != "regression" {
				return fail(say.Errorf("该项目未使用完整回归作为 CI 来源"))
			}
			return say.T("当前提交的本机完整回归通过"), due, nil
		}
		return say.T("检查「%s」通过", q.Check), due, nil
	}
	return fail(say.Errorf("请选择等待时间、事项、提交或登记的检查"))
}

func (h *Hub) publishControl(mid domain.MissionID) {
	h.bus.Publish("mission.updated", map[string]any{"mission_id": mid})
}

// Read each condition once. A transient gap (for example a revised task
// report) keeps polling. A frozen gap needs a decision from the owner.
type conditionStatus struct {
	ready bool
	note  string
	ask   bool
}

func (h *Hub) checkCondition(ctx context.Context, mid domain.MissionID, c store.MissionControl, q waitRequest) conditionStatus {
	switch q.Kind {
	case "time":
		return conditionStatus{ready: !h.now().Before(q.At)}
	case "mission":
		target, _, e := h.store.GetMission(ctx, q.Mission)
		if e != nil {
			return conditionStatus{note: say.T("暂时无法读取关联事项")}
		}
		if target.Status == domain.MissionArchived {
			return conditionStatus{ask: true, note: say.T("「%s」已归档，这个等待条件不会再满足", target.Title)}
		}
		if target.Status != domain.MissionCompleted || !q.Released {
			return conditionStatus{ready: target.Status == domain.MissionCompleted}
		}
		// Require the same current evidence as the handover, not just an old
		// success receipt. Task reports can still change after a release.
		f, err := h.deliveryFacts(ctx, target)
		if err != nil {
			return conditionStatus{note: say.T("暂时无法核对前置事项的交付记录")}
		}
		if !f.control.VerifiedJob() || f.control.Job.Step != "release" {
			return conditionStatus{ask: true, note: say.T("「%s」已完成但没有本次发布的健康回执，除非重新打开，这个等待条件不会再满足", target.Title)}
		}
		if f.unchecked() > 0 {
			return conditionStatus{ask: true, note: say.T("前置事项的验收条件未核对完，请重新打开并核对。")}
		}
		if f.open > 0 {
			return conditionStatus{note: say.T("前置事项已有发布回执，仍有 %d 个子任务未完成", f.open)}
		}
		return conditionStatus{ready: f.verified, note: f.control.Detail}
	case "git", "check":
		projects, e := h.store.HostedProjects(ctx)
		if e != nil {
			return conditionStatus{note: say.T("暂时无法核对项目策略")}
		}
		project, ok := h.boundProject(ctx, mid, projects)
		if !ok || project.NodeID != c.Node || project.Repository != c.CWD || (q.Check == "regression" && project.CIProbe != "regression") {
			return conditionStatus{note: say.T("项目的检查范围已改变，请核对")}
		}
		raw, e := h.nodes.callRPC(ctx, c.Node, protocol.MethodProjectProbe, protocol.ProjectProbe{Kind: q.Kind, Repository: c.CWD, Commit: q.Commit, Branch: q.Branch, Name: q.Check}, 6*time.Second)
		if e != nil {
			return conditionStatus{note: store.RedactAndBoundPreview(e.Error(), 300)}
		}
		var result protocol.ProbeResult
		if json.Unmarshal(raw, &result) != nil {
			return conditionStatus{note: say.T("检查结果无法识别")}
		}
		if q.Kind == "git" && q.Subject == "" && result.Subject != "" && c.WaitID != "" {
			key := waitSubjectKey(c.WaitID)
			if existing, _ := h.store.GetSystemState(ctx, key); existing == "" {
				_ = h.store.SetSystemState(ctx, key, plainLabel(result.Subject, 95))
			}
		}
		return conditionStatus{ready: result.Ready, note: result.Detail}
	}
	return conditionStatus{note: say.T("未知条件")}
}

func (h *Hub) tickControls(ctx context.Context) {
	all, err := h.store.Controls(ctx)
	if err != nil {
		return
	}
	// A self-upgrade restarts its local node. Never dispatch a second
	// check in the same tick as the release that would interrupt it.
	next := firstProjectJobs(all, h.now())
	for mid, c := range all {
		if ctx.Err() != nil {
			return
		}
		// Neither does a goal go on over a change from its conversation that is
		// still being checked.
		if other := next[c.Node]; c.WaitID != "" && other != "" && (all[other].Phase == "closing" || all[other].Apart && all[other].Thread == c.Thread) {
			continue
		}
		h.tickControl(ctx, mid, c)
		if next[c.Node] == mid {
			h.pollProjectJob(ctx, mid, c)
		}
	}
}

func firstProjectJobs(all map[domain.MissionID]store.MissionControl, now time.Time) map[domain.NodeID]domain.MissionID {
	first := make(map[domain.NodeID]domain.MissionID)
	priority := map[string]int{"release": 3, "integrate": 2, "check": 1}
	for id, c := range all {
		if c.Job == nil || controlHeld(c, now) || (c.Phase != "checking" && c.Phase != "closing") {
			continue
		}
		prior := all[first[c.Node]].Job
		if prior == nil || priority[c.Job.Step] > priority[prior.Step] || priority[c.Job.Step] == priority[prior.Step] && c.Job.ID < prior.ID {
			first[c.Node] = id
		}
	}
	return first
}

// Polling a condition does not consume model tokens or reset the stall
// clock. A satisfied condition wins even while its question is open.
func (h *Hub) tickControl(ctx context.Context, mid domain.MissionID, c store.MissionControl) {
	if h.settleIdleTurn(ctx, mid, c) {
		return
	}
	if answerKept(ctx, h, c) != "" { // or it would be done with the answer and without it
		return
	}
	now := h.now()
	if c.WaitID != "" {
		tr, err := h.store.GetTrigger(ctx, c.WaitID)
		if err != nil || tr.Kind != "condition" || tr.MissionID != mid || !tr.Enabled || tr.PausedByRestore {
			return
		}
		if !now.Before(tr.NextRunAt) {
			var q waitRequest
			if json.Unmarshal([]byte(tr.ScheduleExpr), &q) != nil {
				return
			}
			status := h.checkCondition(ctx, mid, c, q)
			if status.ready {
				if midTurn(ctx, h, c.Thread) { // it cannot take the wake yet, look again next time
					ringMeanwhile(ctx, h, tr.ID)
					return
				}
				if err = h.resumeControlled(ctx, mid, c, ownerAnswer{Instruction: tr.Prompt, tier: q.Permission}, true, status.note); err == nil {
					h.publishControl(mid)
				}
				return
			}
			// Keep polling without a model call so a reopened goal still
			// resumes, but ask the owner once per new reason instead of
			// waiting out the stall clock. An owner extension is respected.
			if h.store.RecordTriggerExecution(ctx, tr.ID, now.Add(conditionInterval), status.note, 0, 0) == nil && status.ask && status.note != tr.LastError && !c.Asked {
				askOwner(ctx, h, mid, c, status.note)
				return
			}
		}
	}
	if !c.Asked && !c.AskAt.IsZero() && !now.Before(c.AskAt) {
		askOwner(ctx, h, mid, c, "")
	}
}

// askOwner makes work wait for the owner's answer. The page shows the question.
// Who registered the wait in Feishu is asked there.
func askOwner(ctx context.Context, h *Hub, mid domain.MissionID, c store.MissionControl, why string) {
	c.Asked = true
	c, err := h.store.ChangeControl(ctx, mid, store.ControlChange{State: c, Now: h.now()})
	if err != nil {
		return
	}
	h.publishControl(mid)
	if c.WaitID != "" {
		followUpInFeishu(ctx, h, c.Thread, "ask-"+c.Generation, say.T("一直在等的条件还没满足：%s。\n\n要再等多久、改做什么或者不等了，直接在这里说。", cmp.Or(why, c.Detail)))
	}
}

// midTurn reports whether something runs or is lined up in a conversation that a
// goal has to wait for. A wait can come true while the turn that registered it is
// still finishing.
func midTurn(ctx context.Context, h *Hub, tid domain.ThreadID) bool {
	if tid == "" {
		return false
	}
	th, err := h.store.GetThread(ctx, tid)
	if err != nil || !atWork(th) {
		return false
	}
	turns, _, _ := underWay(ctx, h, tid)
	return !goesPast(ctx, h, SendRequest{ThreadID: tid, by: speaker{Name: itself}}, turns)
}

func atWork(th domain.Thread) bool {
	return slices.Contains([]string{"starting", "running", "queued", "waiting_approval"}, th.Status)
}

func controlItem(c store.MissionControl, body string) store.MissionMailboxItem {
	it := store.MissionMailboxItem{Instruction: body, NodeName: string(c.Node), Harness: string(c.Harness), CWD: c.CWD, ThreadID: c.Thread, AuthorID: "owner"}
	if c.Apart {
		it.ThreadID = "" // a conversation of its own
	}
	return it
}

// The checkout left by a failed check belongs to the original instruction.
// Retain that one snapshot when the owner resumes its repair. The node and
// Hub will compare the pre-turn tree again before accepting any new files.
func resumeState(c *store.MissionControl, thread domain.ThreadID, now time.Time, met bool) {
	job := c.Job
	repair := !met && c.WaitID == "" && thread != "" && c.Thread == thread &&
		(c.Phase == "review" || c.Phase == "repairing") && job != nil && job.Step == "check" &&
		job.Change.Repository == c.CWD && job.Change.After != "" && job.Change.Conflict == "" &&
		!job.Change.DirtyStart && c.Attempt > 0
	c.Thread = thread
	c.Reminder = c.Reminder && met
	c.Since = now
	c.AskAt = now.Add(stallInterval)
	c.Asked = false
	if repair {
		c.Attempt = 0
		c.Phase = "repairing"
		c.Detail = say.T("已收到你的处理意见，继续核对上次未通过的改动")
		return
	}
	c.SetAside()
	c.Phase = "queued"
	c.Detail = say.T("已收到你的处理意见")
	if met {
		c.Detail = say.T("条件已满足，继续执行")
	}
}

func (h *Hub) resumeControlled(ctx context.Context, mid domain.MissionID, c store.MissionControl, q ownerAnswer, met bool, evidence string) error {
	now := h.now()
	next := controlItem(c, q.Instruction)
	if !met {
		next.OwnerEntry = "web"
	} else {
		next.AuthorID, next.Permission = "condition", q.tier
		if evidence == "" {
			evidence = c.Detail
		}
		next.Reason = store.RedactAndBoundPreview(evidence, 360)
	}
	resumeState(&c, c.Thread, now, met)
	if w, err := waitSpec(ctx, h, c.WaitID); met && err == nil && w.tellsHim() {
		c.AskAt = time.Time{} // it cannot stall before it goes out, however long its device is away
	}
	if _, err := h.store.ChangeControl(ctx, mid, store.ControlChange{State: c, FinishWait: c.WaitID, Enqueue: &next, Override: !met, Now: now}); err != nil {
		return err
	}
	h.publishControl(mid)
	// The intent is durable. The regular drain retries if the node is offline.
	h.drainPendingMissions(ctx)
	return nil
}

func (h *Hub) answerControl(ctx context.Context, mid domain.MissionID, q ownerAnswer, cancel bool) (string, error) {
	c, err := h.store.Control(ctx, mid)
	if err != nil {
		return "", err
	}
	if c.Generation == "" || c.Generation != q.Generation {
		return "", store.ErrStaleControl
	}
	now := h.now()
	q.Instruction = strings.TrimSpace(q.Instruction)
	if cancel {
		if c.WaitID == "" {
			return "", store.ErrStaleControl
		}
		receipt := say.T("等待已取消。可以直接交代下一步。")
		if !c.Return() {
			c.Phase, c.Detail, c.Asked, c.AskAt = "review", receipt, true, time.Time{}
		}
		_, err = h.store.ChangeControl(ctx, mid, store.ControlChange{State: c, FinishWait: c.WaitID, Now: now})
		if err == nil {
			h.publishControl(mid)
		}
		return receipt, err
	}
	ended := c.Phase == "review" && c.WaitID == "" // nothing runs that an instruction could cut short
	if !c.Asked && !ended && (c.AskAt.IsZero() || now.Before(c.AskAt)) {
		return "", store.ErrStaleControl
	}
	if q.WaitSeconds != 0 {
		if c.AskAt.IsZero() {
			return "", say.Errorf("当前没有仍在运行的步骤或等待条件，请直接给出处理意见")
		}
		if q.Instruction != "" || q.WaitSeconds <= 0 || q.WaitSeconds > int64((time.Duration(1<<63-1))/time.Second) {
			return "", say.Errorf("请指定有效的等待时长，或输入处理意见")
		}
		c.AskAt = now.Add(time.Second * time.Duration(q.WaitSeconds))
		c.Asked = false
		_, err = h.store.ChangeControl(ctx, mid, store.ControlChange{State: c, Now: now})
		if err == nil {
			h.publishControl(mid)
		}
		return say.T("已延长等待，到 %s 仍未推进会再问你。", c.AskAt.Local().Format("01-02 15:04:05")), err
	}
	if q.Instruction == "" || len(q.Instruction) > 6000 {
		return "", say.Errorf("请填写处理意见")
	}
	if q.tier != "" { // every step goes by the conversation
		if err = keepTier(ctx, h, SendRequest{ThreadID: c.Thread, PermissionMode: q.tier, ownerBinding: webOwner}, q.tier, c.Thread); err != nil {
			return "", err
		}
		if c, err = h.store.Control(ctx, mid); err != nil { // the goal may do more by now
			return "", err
		}
	}
	if isRecheck(c, q.Instruction) {
		if !retryableSnapshot(c) {
			return "", say.Errorf("原工作区需要核对，不能直接重复检查")
		}
		c.Since, c.AskAt, c.Asked, c.Rechecks = now, now.Add(stallInterval), false, 0
		resetCheck(&c)
		if _, err = h.store.ChangeControl(ctx, mid, store.ControlChange{State: c, Now: now}); err != nil {
			return "", err
		}
		h.publishControl(mid)
		return say.T("已安排重新检查原快照，不重复执行之前的对话。工作区如有变化会停止。"), nil
	}
	if _, busy, _ := underWay(ctx, h, c.Thread); busy && (c.Phase == "working" || c.Phase == "repairing") {
		return tellRunning(ctx, h, mid, c, q)
	}
	if err = h.resumeControlled(ctx, mid, c, q, false, ""); err != nil {
		return "", err
	}
	return say.T("已把这条指令交给原事项。"), nil
}

func resumeText(text string) string {
	return legacyWakeLead + text + "」。"
}

func (h *Hub) trackMissionTurn(ctx context.Context, th domain.Thread, sess domain.Session) {
	if th.MissionID == "" {
		return
	}
	c, e := h.store.Control(ctx, th.MissionID)
	if e != nil || c.WaitID != "" {
		return
	}
	m, _, e := h.store.GetMission(ctx, th.MissionID)
	if e != nil || m.Status != domain.MissionActive {
		return
	}
	now, revised := h.now(), c.Revision != m.CurrentRevisionNo
	if revised || c.Phase == "" || c.Phase == "queued" || c.Phase == "review" {
		c.Since = now
		c.AskAt = now.Add(stallInterval)
		c.Asked = false
	}
	job := workUnderCheck(c)
	if job != nil && !revised && c.Node == sess.NodeID {
		again := *job
		again.Step = "check" // the device remembers what it has done of it
		job = &again
	} else {
		job = nil
	}
	c.Revision = m.CurrentRevisionNo
	c.Thread = th.ID
	c.Node = sess.NodeID
	c.CWD = sess.CWD
	c.Harness = sess.Harness
	c.Apart = false
	if c.Phase != "repairing" {
		c.SetAside()
		c.Job = job
		c.Phase = "working"
		c.Detail = say.T("正在执行当前指令")
	}
	_, _ = h.store.ChangeControl(ctx, th.MissionID, store.ControlChange{State: c, Now: now})
}

// workUnderCheck is what was made for a goal and is not tested and committed
// yet. A turn that comes in between adds to it, or leaves it as it is.
func workUnderCheck(c store.MissionControl) *protocol.ProjectJob {
	if !slices.Contains([]string{"checking", "closing", "working"}, c.Phase) {
		return nil
	}
	return c.Job
}

func (h *Hub) held(ctx context.Context, mid domain.MissionID) bool {
	c, err := h.store.Control(ctx, mid)
	return err != nil || controlHeld(c, h.now())
}

func controlHeld(c store.MissionControl, now time.Time) bool {
	return c.WaitID != "" || c.Asked || (!c.AskAt.IsZero() && !now.Before(c.AskAt))
}

// tellRunning says an instruction in the conversation the mission is working in,
// as if the owner had typed it there.
func tellRunning(ctx context.Context, h *Hub, mid domain.MissionID, c store.MissionControl, q ownerAnswer) (string, error) {
	th, err := h.store.GetThread(ctx, c.Thread)
	if err != nil || th.MissionID != mid || !h.localProfileAllowed(ctx, th) {
		return "", say.Errorf("原对话目前无法接收干预")
	}
	was, now := c, h.now()
	hearsOwner(&c, now)
	if c, err = h.store.ChangeControl(ctx, mid, store.ControlChange{State: c, Now: now}); err != nil {
		return "", err
	}
	res, err := h.Send(ctx, SendRequest{ThreadID: th.ID, Channel: "web", Prompt: q.Instruction, PermissionMode: q.tier, by: speaker{Name: theOwner}, ownerBinding: webOwner})
	if err != nil {
		c.Asked, c.Detail = true, was.Detail
		_, _ = h.store.ChangeControl(ctx, mid, store.ControlChange{State: c, Now: now})
	}
	h.publishControl(mid)
	if err != nil || res.Steered {
		return say.T("已将这条指令发往正在执行的原会话。"), err
	}
	return say.T("已记下这条指令。%s", res.StatusText), nil
}

// Turn completion and goal acceptance are different receipts. Stop the
// running clock as soon as every instruction on this goal has settled. The
// same reconciliation also handles a restart between delivery and projection.
func (h *Hub) settleIdleTurn(ctx context.Context, mid domain.MissionID, c store.MissionControl) bool {
	ring(ctx, h, mid, c)
	reminder := c.Reminder && c.Job == nil
	if reminder && c.Phase == "review" && c.Asked && c.WaitID == "" { // he does not want it any more
		busy, err := h.store.MissionBusy(ctx, mid)
		return err == nil && !busy && reminderIsOver(ctx, h, mid, c, say.T("已取消提醒"))
	}
	if c.Thread == "" || (c.Phase != "working" && c.Phase != "repairing" && c.Phase != "queued") || c.WaitID != "" {
		return false
	}
	var status, delivery, stopped, author, wait, reply string
	// What others asked neither ends the owner's turn nor holds up its result.
	err := h.store.Reader().QueryRowContext(ctx, `WITH his AS (SELECT rowid AS at,status,delivery,item FROM instructions WHERE mission_id=? AND json_extract(item,'$.others') IS NULL)
		SELECT status,delivery,coalesce(json_extract(item,'$.stop_requested_at'),''),
		coalesce(json_extract(item,'$.author_id'),''), coalesce(json_extract(item,'$.wait_id'),''), coalesce(json_extract(item,'$.reply_message_id'),'')
		FROM his WHERE json_extract(item,'$.thread_id')=?
		AND NOT EXISTS(SELECT 1 FROM his WHERE status IN ('pending','in_flight','needs_review') OR delivery IN ('queued','sent','needs_review'))
		AND NOT EXISTS(SELECT 1 FROM threads t WHERE t.mission_id=? AND t.status IN ('starting','running','queued','waiting_approval','outcome_unknown') AND NOT `+store.TheirTurn+`)
		ORDER BY at DESC LIMIT 1`, mid, c.Thread, mid).Scan(&status, &delivery, &stopped, &author, &wait, &reply)
	over := []string{"done", "failed", "interrupted"}
	if err != nil || !slices.Contains(over, status) || (delivery != "" && !slices.Contains(over, delivery)) {
		return false
	}
	if reminder && status != "failed" && delivery != "failed" {
		return reminderIsOver(ctx, h, mid, c, say.T("已提醒"))
	}
	if job := workUnderCheck(c); status == "done" && stopped == "" && job != nil {
		now := h.now()
		c.Phase, c.CWD, c.Asked, c.Since, c.AskAt = "checking", job.Change.Repository, false, now, now.Add(stallInterval)
		c.Detail = say.T("正在独立检查候选改动")
		if _, err = h.store.ChangeControl(ctx, mid, store.ControlChange{State: c, Now: now}); err == nil {
			h.publishControl(mid)
		}
		return err == nil
	}
	if c.Return() { // nothing was changed since
		c.Loose = c.Loose || status != "done" || stopped != "" || delivery == "failed"
		if _, err = h.store.ChangeControl(ctx, mid, store.ControlChange{State: c, Now: h.now()}); err == nil {
			h.publishControl(mid)
		}
		return err == nil
	}
	// A settled turn may require review, but that alone must not lock
	// the FIFO. Explicit holds and the three-failure pause are separate.
	c.AskAt = time.Time{}
	c.Asked = false
	c.Phase = "review"
	switch {
	case status == "interrupted":
		c.Detail = say.T("你停止了这一轮。想接着做，在原对话里说一声。")
	case status == "failed" && !rang(ctx, h, domain.TriggerID(wait)).IsZero():
		c.Detail = say.T("到点告诉过你了，但这次没跑成。想接着做，在原对话里说一声。")
	case status == "failed" || delivery == "failed":
		c.Detail = say.T("这一轮没做完，原因在原对话里。看过以后可以说下一步。")
	case reply == "":
		c.Detail = say.T("本轮已结束，缺少回复回执，请核对原对话。")
	case author == "condition":
		c.Detail = say.T("条件已满足，原会话已继续并回复。尚无独立交付回执，请核对结果。")
	default:
		c.Detail = say.T("已收到回复，尚无独立交付回执。请核对结果或继续给出指令。")
	}
	if _, err = h.store.ChangeControl(ctx, mid, store.ControlChange{State: c, Now: h.now()}); err != nil {
		return false
	}
	h.publishControl(mid)
	return true
}
