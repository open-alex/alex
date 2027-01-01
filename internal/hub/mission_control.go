package hub

import (
	"cmp"
	"context"
	"database/sql"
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

const stallInterval = store.StallAfter
const conditionInterval = time.Minute
const ciStart = 10 * time.Minute // a run shows up within seconds of a push

// waitRelease is the kind of wait for what comes of the release of a commit. The one for a
// commit to get into a branch says nothing of that.
const waitRelease = "release"

type waitRequest struct {
	Kind        string                `json:"kind"`
	At          time.Time             `json:"at,omitempty"`
	Mission     domain.MissionID      `json:"mission_id,omitempty"`
	After       domain.ThreadID       `json:"after_thread_id,omitempty"` // the conversation it waits for, see waitThread
	Early       bool                  `json:"early,omitempty"`           // of a mission: his word that it is done is not waited for
	Released    bool                  `json:"released,omitempty"`
	Commit      string                `json:"commit,omitempty"`
	Subject     string                `json:"subject,omitempty"`
	Branch      string                `json:"branch,omitempty"`
	Node        domain.NodeID         `json:"node_id,omitempty"`    // that has the repository of the commit. Alex sets both, see findCommit
	Repository  string                `json:"repository,omitempty"` // what was registered before 2026-12-30 has none
	Board       string                `json:"board,omitempty"`      // that has the release of the commit, see waitRelease. Alex sets it
	Check       string                `json:"check,omitempty"`
	Instruction string                `json:"instruction"`
	Deadline    time.Time             `json:"deadline,omitempty"`
	Thread      domain.ThreadID       `json:"thread_id,omitempty"`
	AnswerOnly  bool                  `json:"answer_only,omitempty"` // the instruction is a question, so the wake may not change anything
	InCopy      bool                  `json:"in_copy,omitempty"`     // he wants to see what it changed before that goes to his directory
	Entry       string                `json:"entry,omitempty"`       // where he said it
	Times       int                   `json:"times,omitempty"`       // how often in all, if the owner said
	Nth         int                   `json:"nth,omitempty"`         // which of them this is, from the second on
	Permission  domain.PermissionMode `json:"permission,omitempty"`  // of the turn that put it off. Alex sets it, see registerWait
	Proved      bool                  `json:"proved,omitempty"`      // see speaker. Alex sets this as well
	made        bool                  // the mission is there for nothing else
	replaces    domain.TriggerID      // the wait this one takes over from
	extended    bool                  // the same condition with more time
	id          domain.TriggerID      // of the wait it was read from
	forMission  domain.MissionID      // the mission of that trigger, not the mission it waits for
	name        string                // what it waits for, in words
}
type ownerAnswer struct {
	Generation  string                `json:"generation"`
	WaitSeconds int64                 `json:"wait_seconds,omitempty"`
	Instruction string                `json:"instruction,omitempty"`
	tier        domain.PermissionMode // what the wait was put off with
	proved      bool                  // see speaker
	answering   bool                  // replying to the pending question consumes the wait as this turn starts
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
		q.Node, q.Repository, q.Board = "", "", ""
		q.Proved = byHisHand(h, r)
		if q.Kind == "mission" && !q.Early {
			err = isHisToConfirm(r.Context(), h, q.Mission)
		}
		if err == nil {
			receipt, err = h.registerWait(r.Context(), mid, q)
		}
		if err == nil {
			err = askedOnPage(r.Context(), h, mid)
		}
	} else {
		var q ownerAnswer
		if dec.Decode(&q) != nil {
			http.Error(w, say.T("请检查答复"), http.StatusBadRequest)
			return
		}
		q.proved = byHisHand(h, r)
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

// resumesInLine matches the same instruction and predecessor. He may give
// that wait more time. Another request in the same conversation is separate.
func (q waitRequest) resumesInLine(was waitRequest) bool {
	return q.forWork() && q.Kind == was.Kind && q.Thread == was.Thread &&
		q.Mission == was.Mission && q.After == was.After && q.Early == was.Early && q.Released == was.Released &&
		q.Instruction == was.Instruction && q.AnswerOnly == was.AnswerOnly && q.InCopy == was.InCopy
}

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
	was := c
	c.Uncommitted, c.Unseen = nil, nil // that goes on by itself
	c.SetAside()
	c.PutOff, c.Dropped = c.PutOff || q.made, false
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
	if q.resumesInLine(cancelledInLine(ctx, h, mid, c)) {
		c.HalfDone = store.HalfDone{}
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
	var first workState
	if q.forWork() {
		if first, err = workOf(ctx, h, q); err != nil {
			return "", err
		}
	}
	tr := &domain.Trigger{ID: domain.TriggerID(domain.NewID("trg")), AgentID: m.AgentID, MissionID: mid, Kind: "condition", Name: desc, ScheduleExpr: string(raw), Prompt: text, Enabled: true, TargetNode: string(c.Node), NextRunAt: due}
	if q.early() && first.broke { // he is told right away, so that is not asked again
		tr.LastError = first.note
	}
	if _, err = h.store.ChangeControl(ctx, mid, store.ControlChange{State: c, Wait: tr, FinishWait: q.replaces, Now: now}); err != nil {
		return "", err
	}
	waitsForCommit(ctx, h, mid, c.Thread, q)
	h.publishControl(mid)
	if was.Uncommitted.Open() {
		if err = setApart(ctx, h, m, project.ID, was); err != nil {
			return "", err
		}
	}
	if q.Kind == "time" {
		return timeReceipt(now, q, text), nil
	}
	if q.forWork() {
		if h.checkCondition(ctx, mid, c, q).ready { // and it begins with the next look at that
			return doneAlready(first), nil
		}
		return workReceipt(q, first), nil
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
	case "mission", waitThread:
		desc, err = workTerms(ctx, h, m, *q)
		return desc, due, err
	case "git":
		if q.Repository == "" {
			sess, err := lastIn(ctx, h, q.Thread)
			if err != nil {
				return fail(err)
			}
			if err = findCommit(ctx, h, q, sess, "", project); err != nil {
				return fail(err)
			}
		}
		return say.T("「%s」进入 %s", cmp.Or(q.Subject, say.T("目标代码变更")), branchLabel(q.Branch)), due, nil
	case waitRelease:
		if !gitObject.MatchString(q.Commit) {
			return fail(say.Errorf("请写明提交号，至少 7 位"))
		}
		if q.Board == "" {
			it, ok := findRelease(readBoards(h.cfg.HomeDir), q.Commit)
			if !ok {
				return fail(say.Errorf("没有登记：发布记录里没有这个提交。先把它交给项目的发版工具，排上了再等"))
			}
			q.Board, q.Subject = it.Board, plainLabel(it.Title, 95)
		}
		return say.T("「%s」的发布结果", q.Subject), due, nil
	case "check":
		if q.Check == protocol.CheckCI {
			if q.Repository == "" {
				sess, err := lastIn(ctx, h, q.Thread)
				if err != nil {
					return fail(err)
				}
				if err = findCI(ctx, h, q, sess, project); err != nil {
					return fail(err)
				}
			}
			return ciWords(*q), due, nil
		}
		if !bound {
			return fail(say.Errorf("该事项还没有登记可检查的仓库"))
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

func lastIn(ctx context.Context, h *Hub, tid domain.ThreadID) (domain.Session, error) {
	if tid == "" {
		return domain.Session{}, nil
	}
	sess, err := h.store.GetLatestSessionByThread(ctx, tid)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return sess, err
}

func ciWords(q waitRequest) string {
	if q.Commit == "" {
		return say.T("项目的 CI 检查通过")
	}
	return say.T("「%s」（%s）的 CI 通过", cmp.Or(q.Subject, say.T("目标代码变更")), q.Commit[:min(9, len(q.Commit))])
}

func (h *Hub) publishControl(mid domain.MissionID) {
	h.bus.Publish("mission.updated", map[string]any{"mission_id": mid})
}

// Read each condition once. A transient gap (for example a revised task
// report) keeps polling. A frozen gap needs a decision from the owner.
type conditionStatus struct {
	ready  bool
	note   string
	ask    bool
	goesOn bool // that it is not true yet is nothing to ask about, see workState
	way    string
}

func (h *Hub) checkCondition(ctx context.Context, mid domain.MissionID, c store.MissionControl, q waitRequest) conditionStatus {
	switch q.Kind {
	case "time":
		return conditionStatus{ready: !h.now().Before(q.At)}
	case waitThread:
		return h.checkWork(ctx, q)
	case "mission":
		target, _, e := h.store.GetMission(ctx, q.Mission)
		if e != nil {
			return conditionStatus{note: say.T("暂时无法读取关联事项")}
		}
		if q.early() && target.Status != domain.MissionCompleted {
			return h.checkWork(ctx, q)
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
	case waitRelease:
		return checkRelease(ctx, h, c, q)
	case "git", "check":
		node, repository := q.Node, q.Repository
		if repository == "" {
			projects, e := h.store.HostedProjects(ctx)
			if e != nil {
				return conditionStatus{note: say.T("暂时无法核对项目策略")}
			}
			project, ok := h.boundProject(ctx, mid, projects)
			if !ok || project.NodeID != c.Node || project.Repository != c.CWD || (q.Check == "regression" && project.CIProbe != "regression") {
				return conditionStatus{note: say.T("项目的检查范围已改变，请核对")}
			}
			node, repository = c.Node, c.CWD
		}
		kind := q.Kind
		if q.Check == protocol.CheckCI && q.Commit != "" {
			kind = protocol.ProbeCI
		}
		raw, e := h.nodes.callRPC(ctx, node, protocol.MethodProjectProbe, protocol.ProjectProbe{Kind: kind, Repository: repository, Commit: q.Commit, Branch: q.Branch, Name: q.Check}, 6*time.Second)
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
		if result.Idle && h.now().Sub(c.Since) > ciStart { // a branch may be left out of what the CI runs on
			return conditionStatus{ask: true, note: say.T("%s。等了 %d 分钟还没有开始，这个分支可能不会触发 CI", result.Detail, int(ciStart/time.Minute))}
		}
		return conditionStatus{ready: result.Ready, ask: result.Failed, note: result.Detail}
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
	next := firstProjectJobs(all)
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

func firstProjectJobs(all map[domain.MissionID]store.MissionControl) map[domain.NodeID]domain.MissionID {
	first := make(map[domain.NodeID]domain.MissionID)
	rank := func(id domain.MissionID) (int, string) {
		j := all[id].Job
		if j == nil || all[id].Uncommitted.Look {
			return 0, string(id) // it is still to be looked at
		}
		return map[string]int{"release": 3, "integrate": 2, "check": 1}[j.Step], j.ID
	}
	for id, c := range all {
		u := c.Uncommitted
		if !u.Open() || u.Hold != "" || c.Phase != "checking" && c.Phase != "closing" {
			continue
		}
		step, job := rank(id)
		if best, other := rank(first[u.Node]); first[u.Node] == "" || step > best || step == best && job < other {
			first[u.Node] = id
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
	now, u := h.now(), c.Uncommitted
	switch {
	case c.Gone != nil && len(c.Unseen) == 0:
		if !checkoutBusy(ctx, h, mid, c.Node, c.CWD) {
			_ = settleGone(ctx, h, mid, c, nil, *c.Gone)
		}
		return
	case len(c.Unseen) > 0 || u.Open() && (u.Look || u.Hold == "" && c.Job == nil || u.Hold == store.HoldAfter && !u.ComesAfter(beside(ctx, h, mid, u.Node, u.Change.Repository))):
		if seeAgain(ctx, h, mid, c) {
			return
		}
	case u.Open() && u.Hold == store.HoldKept && saidMore(ctx, h, mid, c), u.Open() && u.Hold == store.HoldLimit && settleHalf(ctx, h, mid):
		return
	case u.Open() && u.Hold != "" && (now.Second() < 10 || c.Blind != nil) && watchHeld(ctx, h, mid, c):
		return
	}
	if answerKept(ctx, h, c) != "" { // or it would be done with the answer and without it
		return
	}
	why := ""
	if c.WaitID != "" {
		tr, err := h.store.GetTrigger(ctx, c.WaitID)
		if err != nil || tr.Kind != "condition" || tr.MissionID != mid || !tr.Enabled || tr.PausedByRestore {
			return
		}
		var q waitRequest
		if json.Unmarshal([]byte(tr.ScheduleExpr), &q) != nil {
			return
		}
		if q.early() || !now.Before(tr.NextRunAt) { // how far other work is, is on record here
			status := h.checkCondition(ctx, mid, c, q)
			if status.ready {
				if midTurn(ctx, h, c.Thread) { // it cannot take the wake yet, look again next time
					ringMeanwhile(ctx, h, tr.ID)
					return
				}
				if err = h.resumeControlled(ctx, mid, c, ownerAnswer{Instruction: tr.Prompt, tier: q.Permission, proved: q.Proved}, true, status.note); err == nil {
					h.publishControl(mid)
				}
				return
			}
			// Keep polling without a model call so a reopened goal still
			// resumes, but ask the owner once per new reason instead of
			// waiting out the stall clock. An owner extension is respected.
			fresh := status.note != tr.LastError
			if (fresh || !q.early()) && h.store.RecordTriggerExecution(ctx, tr.ID, now.Add(conditionInterval), status.note, 0, 0) == nil && status.ask && fresh && !c.Asked {
				askOwner(ctx, h, mid, c, status.note)
				return
			}
			if status.goesOn && q.Deadline.IsZero() {
				keepWaiting(ctx, h, mid, c)
				return
			}
			if q.early() {
				why = status.note
			}
		}
	}
	if !c.Asked && stalled(h, c) {
		askOwner(ctx, h, mid, c, why)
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
	if c.WaitID == "" {
		return
	}
	text := say.T("一直在等的条件还没满足：%s。\n\n要再等多久、改做什么或者不等了，直接在这里说。", cmp.Or(why, c.Detail))
	if q, err := waitSpec(ctx, h, c.WaitID); err == nil && q.early() && why != "" {
		if first, err := workOf(ctx, h, q); err == nil && (first.broke || first.gone) {
			text = brokeWords(first)
		}
	}
	followUpInFeishu(ctx, h, c.Thread, "ask-"+c.Generation, text)
}

// midTurn reports whether something runs or is lined up in a conversation that a
// goal has to wait for. A wait can come true while the turn that registered it is
// still finishing.
func midTurn(ctx context.Context, h *Hub, tid domain.ThreadID) bool {
	if tid == "" {
		return false
	}
	if waitsIn(ctx, h, []domain.ThreadID{tid}) {
		return true // and goes on with that first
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

// resumeState has a goal go on, because the owner says so or because what it
// waited for has come true. What is not committed stays where it is on record.
func resumeState(c *store.MissionControl, thread domain.ThreadID, now time.Time, met bool) {
	c.SetAside()
	c.Attempt, c.Thread, c.Since, c.AskAt, c.Asked = 0, thread, now, now.Add(stallInterval), false
	c.Reminder = c.Reminder && met
	c.Phase, c.Detail = "queued", say.T("已收到你的处理意见")
	if met {
		c.Detail = say.T("条件已满足，继续执行")
	}
}

func (h *Hub) resumeControlled(ctx context.Context, mid domain.MissionID, c store.MissionControl, q ownerAnswer, met bool, evidence string) error {
	now := h.now()
	next := controlItem(c, q.Instruction)
	next.Proved = q.proved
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

// answerControl takes what the owner says on the page of a goal. Where the goal
// has a conversation of his, that is the same as saying it there.
func (h *Hub) answerControl(ctx context.Context, mid domain.MissionID, q ownerAnswer, cancel bool) (string, error) {
	c, err := h.store.Control(ctx, mid)
	if err != nil {
		return "", err
	}
	q.Instruction = strings.TrimSpace(q.Instruction)
	number := "answer-" + q.Generation
	if !cancel && q.Generation != "" && q.Instruction != "" {
		if told, err := answeredBefore(ctx, h, mid, number, q); told != "" || err != nil {
			return told, err
		}
	}
	if c.Generation == "" || c.Generation != q.Generation {
		return "", store.ErrStaleControl
	}
	now := h.now()
	if cancel {
		if c.WaitID == "" {
			return "", store.ErrStaleControl
		}
		receipt := say.T("等待已取消。可以直接交代下一步。")
		if !c.Return() {
			c.Phase, c.Detail, c.Asked, c.AskAt = "review", receipt, true, time.Time{}
			if !q.answering && c.PutOff && !c.LeftHalf() && endsByItself(ctx, h, mid) {
				// Only the automatic start was cancelled. No turn has begun yet,
				// so keep the original request until he resumes or drops it.
				asked, _, _, e := h.store.WaitAsked(ctx, c.WaitID)
				if e != nil {
					return "", e
				}
				if asked != "" {
					c.Half = []domain.MessageID{asked}
				}
			}
		}
		_, err = h.store.ChangeControl(ctx, mid, store.ControlChange{State: c, FinishWait: c.WaitID, Now: now})
		if err == nil {
			h.publishControl(mid)
		}
		return receipt, err
	}
	if !c.Asked && !allDone(c) && !stalled(h, c) {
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
	th, err := h.store.GetThread(ctx, c.Thread)
	if err == nil && th.MissionID == mid && h.localProfileAllowed(ctx, th) {
		req := SendRequest{ThreadID: th.ID, Channel: "web", Prompt: q.Instruction, ExternalMsgID: number, by: speaker{Name: theOwner, Proved: q.proved}, ownerBinding: webOwner, answers: true}
		if res, kept, err := keepNextStep(ctx, h, c, req); kept || err != nil {
			return whereItWent(res), err
		}
		res, err := h.Send(ctx, req)
		return whereItWent(res), err
	}
	if isRecheck(c, q.Instruction) {
		return checkNow(ctx, h, mid, ordersCommit(q.Instruction))
	}
	if err = h.resumeControlled(ctx, mid, c, q, false, ""); err != nil {
		return "", err
	}
	return say.T("已把这条指令交给原事项。"), nil
}

// keepNextStep stores what the owner wants next of a goal that did all there was to
// do, if only a device can do it that is away. What a goal asks him is kept
// wherever he answers, see answerAsked. In a conversation this would be refused,
// and stay where he typed it.
func keepNextStep(ctx context.Context, h *Hub, c store.MissionControl, req SendRequest) (res SendResult, kept bool, err error) {
	if c.Asked || !allDone(c) || isRecheck(c, req.Prompt) || awaits(ctx, h, store.Followup{ThreadID: req.ThreadID, Request: pack(req)}) == "" {
		return res, false, nil
	}
	if _, busy, err := underWay(ctx, h, req.ThreadID); err != nil || busy {
		return res, false, err
	}
	last, err := h.store.GetLatestSessionByThread(ctx, req.ThreadID)
	if err == nil {
		res, err = keepWords(ctx, h, req, last, nil, false, nil)
	}
	return res, err == nil, err
}

// whereItWent tells the page of a goal what became of an answer.
func whereItWent(res SendResult) string {
	switch {
	case res.Steered:
		return say.T("已把这句话加进正在做的那一轮。")
	case res.RouteAction == "receipt":
		return res.StatusText
	case res.Held:
		return say.T("已记下这条指令。%s", res.StatusText)
	}
	return say.T("已把这条指令交给原事项。")
}

// answeredBefore knows an answer that arrives a second time by its number. The
// same number with other words is not the same answer, and must not get lost.
func answeredBefore(ctx context.Context, h *Hub, mid domain.MissionID, number string, q ownerAnswer) (string, error) {
	var said string
	var tid domain.ThreadID
	if f, err := h.store.FollowupBy(ctx, "", number); err == nil && f.Status != store.FollowupDropped {
		said, tid = f.Text, f.ThreadID
	} else if m, err := h.store.GetMessageByExternalID(ctx, number); err == nil && !m.Recalled {
		said, tid = m.Content, m.ThreadID
	} else if items, err := h.store.ListMissionMailbox(ctx, mid); err == nil {
		for _, it := range items {
			if it.RequestID == "control-"+q.Generation && it.OwnerEntry != "" {
				said = it.Instruction
			}
		}
	}
	if said == "" {
		return "", nil
	}
	if said != q.Instruction {
		return "", say.Errorf("%w。之前已经答过「%s」，这句没有交出去，要补充请在原对话里说", store.ErrStaleControl, plainLabel(said, 48))
	}
	var res SendResult
	if tid != "" {
		var err error
		if res, _, err = saidBefore(ctx, h, &SendRequest{ThreadID: tid, Prompt: said, ExternalMsgID: number, ownerBinding: webOwner}); err != nil {
			return "", err
		}
	}
	return whereItWent(res), nil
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
	if revised || slices.Contains([]string{"", "queued", "review", "checking", "closing"}, c.Phase) {
		c.Since = now
		c.AskAt = now.Add(stallInterval)
		c.Asked = false
	}
	c.Revision = m.CurrentRevisionNo
	c.Thread = th.ID
	c.Node = sess.NodeID
	c.CWD = sess.CWD
	c.Harness = sess.Harness
	c.Apart, c.Dropped = false, false // he has said something more since
	if c.Phase != "repairing" {
		c.SetAside()
		c.Phase = "working"
		c.Detail = say.T("正在执行当前指令")
	}
	_, _ = h.store.ChangeControl(ctx, th.MissionID, store.ControlChange{State: c, Now: now})
}

func (h *Hub) held(ctx context.Context, mid domain.MissionID) bool {
	c, err := h.store.Control(ctx, mid)
	return err != nil || controlHeld(h, c)
}

func controlHeld(h *Hub, c store.MissionControl) bool {
	return c.WaitID != "" || c.Asked || stalled(h, c)
}

// Turn completion and goal acceptance are different receipts. Stop the
// running clock as soon as every instruction on this goal has settled. The
// same reconciliation also handles a restart between delivery and projection.
func (h *Hub) settleIdleTurn(ctx context.Context, mid domain.MissionID, c store.MissionControl) bool {
	ring(ctx, h, mid, c)
	reminder := c.Reminder && c.Job == nil && !c.Uncommitted.Open()
	if reminder && c.Phase == "review" && c.Asked && c.WaitID == "" { // he does not want it any more
		busy, err := h.store.MissionBusy(ctx, mid)
		return err == nil && !busy && reminderIsOver(ctx, h, mid, c, say.T("已取消提醒"))
	}
	again := c.PutOff && !c.Reminder && c.Phase == "review" && !c.Asked && c.Job == nil && !c.Uncommitted.Open() // what has kept it open may be settled by now
	if c.Thread == "" || !again && c.Phase != "working" && c.Phase != "repairing" && c.Phase != "queued" || c.WaitID != "" {
		return false
	}
	var status, delivery, author, wait, reply string
	// What others asked neither ends the owner's turn nor holds up its result.
	err := h.store.Reader().QueryRowContext(ctx, `WITH his AS (SELECT rowid AS at,status,delivery,source,item FROM instructions WHERE mission_id=? AND json_extract(item,'$.others') IS NULL)
		SELECT status,delivery,
		coalesce(json_extract(item,'$.author_id'),''), coalesce(json_extract(item,'$.wait_id'),''), coalesce(json_extract(item,'$.reply_message_id'),'')
		FROM his WHERE json_extract(item,'$.thread_id')=? AND status<>'cancelled'
		AND NOT EXISTS(SELECT 1 FROM his WHERE status IN ('pending','in_flight') OR source='mission' AND status='needs_review' OR delivery IN ('queued','sent'))
		AND NOT EXISTS(SELECT 1 FROM threads t WHERE t.mission_id=? AND t.status IN ('starting','running','queued','waiting_approval') AND NOT `+store.TheirTurn+`)
		ORDER BY at DESC LIMIT 1`, mid, c.Thread, mid).Scan(&status, &delivery, &author, &wait, &reply)
	over := []string{"done", "failed", "interrupted", "needs_review"} // the last if its device lost it
	if err != nil || !slices.Contains(over, status) || (delivery != "" && !slices.Contains(over, delivery)) {
		return false
	}
	if reminder && status != "failed" && delivery != "failed" {
		return reminderIsOver(ctx, h, mid, c, say.T("已提醒"))
	}
	left := c.LeftHalf()
	if left && status == "done" && reply != "" && !c.Uncommitted.Open() { // an answer alone does not finish it
		var known bool
		if c, known = settleInLine(ctx, h, mid, c); !known {
			return false
		}
	}
	if again && left == c.LeftHalf() {
		over := false
		if status == "done" && reply != "" || c.Dropped {
			over, _ = answeredInTurn(ctx, h, mid, c)
		}
		return over
	}
	op, repair := store.ControlChange{Now: h.now()}, c.Phase == "repairing"
	if c.Rest(op.Now, op.Now.Add(stallInterval)) { // nothing was changed since
		if u := c.Uncommitted; repair && u.Open() && !u.GoesOn() { // he was not told yet that it had to be repaired
			m, _, e := h.store.GetMission(ctx, mid)
			if e != nil {
				return false
			}
			op.Tell, op.Also = heldText(ctx, h, c, m), u.Threads
		}
		op.State = c
		return tellResult(ctx, h, mid, op) == nil
	}
	if (status == "done" && reply != "" || c.Dropped) && c.PutOff {
		if over, later := answeredInTurn(ctx, h, mid, c); over || later {
			return over
		}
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
	case c.LeftHalf():
		c.Detail = leftInLine(ctx, h, c)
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
