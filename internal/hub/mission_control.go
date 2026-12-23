package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

const stallInterval = time.Hour
const conditionInterval = time.Minute

type waitRequest struct {
	Kind        string           `json:"kind"`
	At          time.Time        `json:"at,omitempty"`
	Mission     domain.MissionID `json:"mission_id,omitempty"`
	Released    bool             `json:"released,omitempty"`
	Commit      string           `json:"commit,omitempty"`
	Subject     string           `json:"subject,omitempty"`
	Branch      string           `json:"branch,omitempty"`
	Check       string           `json:"check,omitempty"`
	Instruction string           `json:"instruction"`
	Deadline    time.Time        `json:"deadline,omitempty"`
	Thread      domain.ThreadID  `json:"thread_id,omitempty"`
	AnswerOnly  bool             `json:"answer_only,omitempty"` // the instruction is a question, so the wake may not change anything
	remote      bool
	replaces    domain.TriggerID // the wait this one takes over from
}
type ownerAnswer struct {
	Generation  string `json:"generation"`
	WaitSeconds int64  `json:"wait_seconds,omitempty"`
	Instruction string `json:"instruction,omitempty"`
	entry       string // where the verified owner said it
}

func (h *Hub) controlMission(w http.ResponseWriter, r *http.Request, mid domain.MissionID, action string) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !h.ownerWorkspace(r) {
		http.Error(w, "请在本人网页处理事项", http.StatusForbidden)
		return
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384))
	dec.DisallowUnknownFields()
	var receipt string
	var err error
	if action == "wait" {
		var q waitRequest
		if dec.Decode(&q) != nil {
			http.Error(w, "请检查等待条件", http.StatusBadRequest)
			return
		}
		receipt, err = h.registerWait(r.Context(), mid, q)
	} else {
		var q ownerAnswer
		if dec.Decode(&q) != nil {
			http.Error(w, "请检查答复", http.StatusBadRequest)
			return
		}
		q.entry = entryWeb
		if isWebOwner(r) {
			q.entry = entryRemote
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
		return "", fmt.Errorf("只能给进行中的事项登记等待")
	}
	now := h.now()
	c, err := h.store.Control(ctx, mid)
	if err != nil {
		return "", err
	}
	if c.WaitID != q.replaces {
		return "", fmt.Errorf("已有等待，请先取消或调整原等待")
	}
	if c.Phase == "checking" || c.Phase == "closing" || c.Phase == "repairing" {
		return "", fmt.Errorf("正在核对本次交付，暂时不能替换为等待条件")
	}
	c.Job, c.Evidence, c.Command = nil, nil, ""
	c.RemoteWait = q.remote
	if q.Thread != "" {
		th, e := h.store.GetThread(ctx, q.Thread)
		if e != nil || th.MissionID != mid || !h.localProfileAllowed(ctx, th) {
			return "", fmt.Errorf("对话不属于这个事项")
		}
		c.Thread = q.Thread
	}
	all, err := h.store.HostedProjects(ctx)
	if err != nil {
		return "", err
	}
	project, bound := h.boundProject(ctx, mid, all)
	if bound {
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
	text := q.Instruction
	q.Instruction = ""
	raw, _ := json.Marshal(q)
	tr := &domain.Trigger{ID: domain.TriggerID(domain.NewID("trg")), AgentID: m.AgentID, MissionID: mid, Kind: "condition", Name: desc, ScheduleExpr: string(raw), Prompt: text, Enabled: true, TargetNode: string(c.Node), NextRunAt: due}
	if _, err = h.store.ChangeControl(ctx, mid, store.ControlChange{State: c, Wait: tr, FinishWait: q.replaces, Now: now}); err != nil {
		return "", err
	}
	h.publishControl(mid)
	when := "每 60 秒检查一次"
	if q.Kind == "time" {
		when = "到点自动继续"
	}
	return fmt.Sprintf("已登记等待，条件是%s。%s，不调用模型。到 %s 仍没有进展会问你，可以指定再等多久或直接发指令。", desc, when, c.AskAt.Local().Format("01-02 15:04:05")), nil
}

// waitTerms refuses a condition that cannot come true and says what the others
// mean and when to look first. m may still be without an ID.
func waitTerms(ctx context.Context, h *Hub, m domain.Mission, q *waitRequest, project store.HostedProject, bound bool) (desc string, due time.Time, err error) {
	now := h.now()
	fail := func(format string, args ...any) (string, time.Time, error) {
		return "", due, fmt.Errorf(format, args...)
	}
	q.Instruction = strings.TrimSpace(q.Instruction)
	if q.Instruction == "" || len(q.Instruction) > 6000 || (!q.Deadline.IsZero() && !q.Deadline.After(now)) {
		return fail("请给出条件满足后要做的事和有效的时间")
	}
	due = now.Add(conditionInterval)
	switch q.Kind {
	case "time":
		if !q.At.After(now) {
			return fail("请指定未来的时间")
		}
		return q.At.Local().Format("2006-01-02 15:04:05"), q.At, nil
	case "mission":
		target, _, e := h.store.GetMission(ctx, q.Mission)
		if e != nil || q.Mission == m.ID || target.AgentID != m.AgentID {
			return fail("请选择另一个事项")
		}
		desc = "「" + target.Title + "」完成"
		if q.Released {
			desc = "「" + target.Title + "」部署并通过健康回读"
		}
		// Refuse a dependency cycle rather than wait for a condition that cannot occur.
		for seen := map[domain.MissionID]bool{m.ID: true}; ; {
			if seen[target.ID] {
				return fail("这会让事项互相等待")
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
			return fail("该事项还没有登记可检查的仓库")
		}
		if q.Kind == "git" {
			if !gitObject.MatchString(q.Commit) || !branchText.MatchString(q.Branch) || strings.Contains(q.Branch, "..") {
				return fail("请指定提交和完整分支引用")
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
			return "「" + cmp.Or(q.Subject, "目标代码变更") + "」进入 " + branchLabel(q.Branch), due, nil
		}
		if !checkName.MatchString(q.Check) {
			return fail("请指定节点上已登记的检查名")
		}
		if q.Check == "regression" {
			if project.CIProbe != "regression" || project.Check != "regression" {
				return fail("该项目未使用完整回归作为 CI 来源")
			}
			return "当前提交的本机完整回归通过", due, nil
		}
		return "检查「" + q.Check + "」通过", due, nil
	}
	return fail("请选择等待时间、事项、提交或登记的检查")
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
			return conditionStatus{note: "暂时无法读取关联事项"}
		}
		if target.Status == domain.MissionArchived {
			return conditionStatus{ask: true, note: "「" + target.Title + "」已归档，这个等待条件不会再满足"}
		}
		if target.Status != domain.MissionCompleted || !q.Released {
			return conditionStatus{ready: target.Status == domain.MissionCompleted}
		}
		// Require the same current evidence as the handover, not just an old
		// success receipt. Task reports can still change after a release.
		f, err := h.deliveryFacts(ctx, target)
		if err != nil {
			return conditionStatus{note: "暂时无法核对前置事项的交付记录"}
		}
		if !f.control.VerifiedJob() || f.control.Job.Step != "release" {
			return conditionStatus{ask: true, note: "「" + target.Title + "」已完成但没有本次发布的健康回执，除非重新打开，这个等待条件不会再满足"}
		}
		if f.unchecked() > 0 {
			return conditionStatus{ask: true, note: "前置事项的验收条件未核对完，请重新打开并核对。"}
		}
		if f.open > 0 {
			return conditionStatus{note: fmt.Sprintf("前置事项已有发布回执，仍有 %d 个子任务未完成", f.open)}
		}
		return conditionStatus{ready: f.verified, note: f.control.Detail}
	case "git", "check":
		projects, e := h.store.HostedProjects(ctx)
		if e != nil {
			return conditionStatus{note: "暂时无法核对项目策略"}
		}
		project, ok := h.boundProject(ctx, mid, projects)
		if !ok || project.NodeID != c.Node || project.Repository != c.CWD || (q.Check == "regression" && project.CIProbe != "regression") {
			return conditionStatus{note: "项目的检查范围已改变，请核对"}
		}
		raw, e := h.nodes.callRPC(ctx, c.Node, protocol.MethodProjectProbe, protocol.ProjectProbe{Kind: q.Kind, Repository: c.CWD, Commit: q.Commit, Branch: q.Branch, Name: q.Check}, 6*time.Second)
		if e != nil {
			return conditionStatus{note: store.RedactAndBoundPreview(e.Error(), 300)}
		}
		var result protocol.ProbeResult
		if json.Unmarshal(raw, &result) != nil {
			return conditionStatus{note: "检查结果无法识别"}
		}
		if q.Kind == "git" && q.Subject == "" && result.Subject != "" && c.WaitID != "" {
			key := waitSubjectKey(c.WaitID)
			if existing, _ := h.store.GetSystemState(ctx, key); existing == "" {
				_ = h.store.SetSystemState(ctx, key, plainLabel(result.Subject, 95))
			}
		}
		return conditionStatus{ready: result.Ready, note: result.Detail}
	}
	return conditionStatus{note: "未知条件"}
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
		if other := next[c.Node]; c.WaitID != "" && other != "" && all[other].Phase == "closing" {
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
				if midTurn(ctx, h, c.Thread) {
					return // its conversation cannot take the wake yet, look again next time
				}
				if err = h.resumeControlled(ctx, mid, c, ownerAnswer{Instruction: tr.Prompt}, true, status.note); err == nil {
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
		followUpInFeishu(ctx, h, c.Thread, "ask-"+c.Generation, "一直在等的条件还没满足："+cmp.Or(why, c.Detail)+"。\n\n要再等多久、改做什么或者不等了，直接在这里说。")
	}
}

// midTurn reports whether something runs or is lined up in a conversation. A
// wait can come true while the turn that registered it is still finishing.
func midTurn(ctx context.Context, h *Hub, tid domain.ThreadID) bool {
	if tid == "" {
		return false
	}
	th, err := h.store.GetThread(ctx, tid)
	return err == nil && slices.Contains([]string{"starting", "running", "queued", "waiting_approval"}, th.Status)
}

func controlItem(c store.MissionControl, body string) store.MissionMailboxItem {
	return store.MissionMailboxItem{Instruction: body, NodeName: string(c.Node), Harness: string(c.Harness), CWD: c.CWD, ThreadID: c.Thread, AuthorID: "owner"}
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
	c.Attempt = 0
	c.Since = now
	c.AskAt = now.Add(stallInterval)
	c.Asked = false
	if repair {
		c.Phase = "repairing"
		c.Detail = "已收到你的处理意见，继续核对上次未通过的改动"
		return
	}
	c.Command, c.Job, c.Evidence = "", nil, nil
	c.Phase = "queued"
	c.Detail = "已收到你的处理意见"
	if met {
		c.Detail = "条件已满足，继续执行"
	}
}

func (h *Hub) resumeControlled(ctx context.Context, mid domain.MissionID, c store.MissionControl, q ownerAnswer, met bool, evidence string) error {
	now := h.now()
	next := controlItem(c, q.Instruction)
	next.OwnerEntry = q.entry
	if met {
		next.AuthorID = "condition"
		if evidence == "" {
			evidence = c.Detail
		}
		next.Reason = store.RedactAndBoundPreview(evidence, 360)
	}
	resumeState(&c, c.Thread, now, met)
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
		c.Phase = "review"
		c.Detail = "等待已取消。可以直接交代下一步。"
		c.Asked = true
		c.AskAt = time.Time{}
		_, err = h.store.ChangeControl(ctx, mid, store.ControlChange{State: c, FinishWait: c.WaitID, Now: now})
		if err == nil {
			h.publishControl(mid)
		}
		return c.Detail, err
	}
	if !c.Asked && (c.AskAt.IsZero() || now.Before(c.AskAt)) {
		return "", store.ErrStaleControl
	}
	if q.WaitSeconds != 0 {
		if c.AskAt.IsZero() {
			return "", fmt.Errorf("当前没有仍在运行的步骤或等待条件，请直接给出处理意见")
		}
		if q.Instruction != "" || q.WaitSeconds <= 0 || q.WaitSeconds > int64((time.Duration(1<<63-1))/time.Second) {
			return "", fmt.Errorf("请指定有效的等待时长，或输入处理意见")
		}
		c.AskAt = now.Add(time.Second * time.Duration(q.WaitSeconds))
		c.Asked = false
		_, err = h.store.ChangeControl(ctx, mid, store.ControlChange{State: c, Now: now})
		if err == nil {
			h.publishControl(mid)
		}
		return "已延长等待，到 " + c.AskAt.Local().Format("01-02 15:04:05") + " 仍未推进会再问你。", err
	}
	if q.Instruction == "" || len(q.Instruction) > 6000 {
		return "", fmt.Errorf("请填写处理意见")
	}
	if isRecheck(c, q.Instruction) {
		if !retryableSnapshot(c) {
			return "", fmt.Errorf("原工作区需要核对，不能直接重复检查")
		}
		c.Since, c.AskAt, c.Asked, c.Rechecks = now, now.Add(stallInterval), false, 0
		resetCheck(&c)
		if _, err = h.store.ChangeControl(ctx, mid, store.ControlChange{State: c, Now: now}); err != nil {
			return "", err
		}
		h.publishControl(mid)
		return "已安排重新检查原快照，不重复执行之前的对话。工作区如有变化会停止。", nil
	}
	if handled, e := h.interveneRunning(ctx, mid, c, q); handled {
		return "已将这条指令发往正在执行的原会话。", e
	}
	if err = h.resumeControlled(ctx, mid, c, q, false, ""); err != nil {
		return "", err
	}
	return "已把这条指令交给原事项。", nil
}

const durationAmount = `\s*([0-9]+|[一二三四五六七八九十两半]+)\s*个?\s*(秒钟?|分钟?|小时|天)`

// "延长" only prolongs a wait that is already there. Anywhere else it is about
// the code, as in "把有效期延长 7 天".
var durationPhrase = regexp.MustCompile(`(?:等待|等|推迟|延后)` + durationAmount)
var durationReply = regexp.MustCompile(`^(?:(?:请|那就|继续|再|就)\s*)*(?:等待|等|延长|推迟|延后)` + durationAmount + `[。！! ]*$`)

// The code is to do the waiting: "重试间隔改成等 3 秒", "实现订单超时：等 30 分钟".
var durationInCode = regexp.MustCompile(`(?:间隔|重试|超时|过期|有效期|延迟|轮询)[^，,。；;：:]*(?:成|为|到)\s*等|(?:间隔|超时|过期|有效期)(?:时间|时长)?\s*(?:推迟|延后)|` +
	`(?:^|[，,。；;])\s*(?:(?:请|帮我|给我|麻烦|先|再|你)\s*)*(?:实现|支持|新增|增加|添加|加|开发|写|改)[^，,。；;：:了完好]*[：:]\s*(?:等|推迟|延后)`)
var commitWait = regexp.MustCompile(`(?i)(?:等|等待)\s*([a-f0-9]{7,40})\s*(?:推到|进入|合入|到达|合并到)\s*([a-zA-Z0-9_./-]+)`)

// "等" also closes a list, as in "告警、慢查询等事项". It asks for a wait at the
// start of a clause, after a few short words, or right before CI or the item.
var waitAsked = regexp.MustCompile(`(?i)(?:^|[，,。；;：:先请就要得再还都那我你后住来在完好])\s*等|等(?:待|到|着)?\s*(?:ci\b|前一件)|推迟|延后`)
var ciName = regexp.MustCompile(`(?i)\bci\b`)

func requestedWait(text string) time.Duration {
	m := durationPhrase.FindStringSubmatch(text)
	if m == nil {
		m = durationReply.FindStringSubmatch(text)
	}
	if m == nil {
		return 0
	}

	unit := time.Second
	switch m[2] {
	case "分钟", "分":
		unit = time.Minute
	case "小时":
		unit = time.Hour
	case "天":
		unit = 24 * time.Hour
	}
	if m[1] == "半" {
		return unit / 2
	}
	n, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		part := func(v string) int64 {
			if v == "" {
				return 0
			}
			if v == "两" {
				return 2
			}
			if len([]rune(v)) != 1 {
				return -1
			}
			for i, r := range []rune("零一二三四五六七八九") {
				if string(r) == v {
					return int64(i)
				}
			}
			return -1
		}
		left, right, ten := strings.Cut(m[1], "十")
		if !ten {
			n = part(left)
		} else {
			if left == "" {
				left = "一"
			}
			if part(left) < 1 || (right != "" && part(right) < 1) {
				return 0
			}
			n = 10*part(left) + part(right)
		}
	}
	if n <= 0 || n > int64(time.Duration(1<<63-1)/unit) {
		return 0
	}
	return time.Duration(n) * unit
}

func (h *Hub) waitIntent(ctx context.Context, req SendRequest, th domain.Thread, project store.HostedProject) (SendResult, bool, error) {
	var none SendResult
	text := strings.TrimSpace(req.Prompt)
	mid := th.MissionID
	if mid != "" {
		c, err := h.store.Control(ctx, mid)
		if err != nil {
			return none, true, err
		}
		cancel := strings.TrimRight(text, "。！!") == "取消等待" && c.WaitID != ""
		extend := durationReply.MatchString(text)
		asked := (c.Asked || (!c.AskAt.IsZero() && !h.now().Before(c.AskAt))) && c.Thread == th.ID
		if asked && req.remoteWebOwner && !cancel && !extend {
			// An answer would send the next turn into delivery. End the wait, so
			// the work cannot run twice, and treat the reply as ordinary chat.
			if c.WaitID != "" {
				if _, err = h.answerControl(ctx, mid, ownerAnswer{Generation: c.Generation}, true); err != nil {
					return none, true, err
				}
			}
			asked = false
		}
		if cancel || asked {
			q := ownerAnswer{Generation: c.Generation, Instruction: text}
			if extend {
				d := requestedWait(text)
				if d <= 0 {
					return none, true, fmt.Errorf("请给出正数时长")
				}
				q = ownerAnswer{Generation: c.Generation, WaitSeconds: int64(d / time.Second)}
			}
			answer, e := h.answerControl(ctx, mid, q, cancel)
			if e != nil {
				return none, true, e
			}
			if q.WaitSeconds > 0 || cancel || isRecheck(c, q.Instruction) {
				res, e := h.receipt(ctx, req, mid, answer)
				return res, true, e
			}
			return SendResult{ChatID: th.ChatID, ThreadID: th.ID, Queued: true, StatusText: answer}, true, nil
		}
	}
	if !waitAsked.MatchString(text) && !commitWait.MatchString(text) && !durationPhrase.MatchString(text) {
		return none, false, nil
	}
	if strings.ContainsAny(text, "?？\n「」“”`") || strings.Contains(text, "不用等") || strings.Contains(text, "不要等") || strings.Contains(text, "别等") || strings.Contains(text, "不等") {
		return none, false, nil
	}
	lower := strings.ToLower(text)
	var q waitRequest
	switch {
	case commitWait.MatchString(text):
		data := commitWait.FindStringSubmatch(text)
		branch := strings.TrimSuffix(data[2], ".")
		if branch == "origin" {
			branch += "/" + project.Branch
		}
		if !strings.HasPrefix(branch, "refs/") {
			if strings.HasPrefix(branch, "origin/") {
				branch = "refs/remotes/" + branch
			} else {
				branch = "refs/heads/" + branch
			}
		}
		q.Kind = "git"
		q.Commit = data[1]
		q.Branch = branch
	case ciName.MatchString(text) && strings.Contains(text, "等") && (strings.Contains(text, "接着") || strings.Contains(text, "继续") || strings.Contains(text, "再")):
		q.Kind = "check"
		q.Check = "ci"
		if project.CIProbe != "" {
			q.Check = project.CIProbe
		}
	case durationPhrase.MatchString(text) && !durationInCode.MatchString(text) && (strings.Contains(text, "后") || strings.Contains(text, "再") || strings.Contains(lower, "hold") || strings.Contains(text, "等到")):
		d := requestedWait(text)
		if d <= 0 {
			return none, false, nil
		}
		q.Kind = "time"
		q.At = h.now().Add(d)
		if d > stallInterval {
			q.Deadline = q.At
		}
	case strings.Contains(text, "事项") || strings.Contains(text, "前一件"):
		list, e := h.store.ProgressMissions(ctx)
		if e != nil {
			return none, true, e
		}
		var found []string
		for _, m := range list {
			if m.ID == mid || m.Status == domain.MissionArchived {
				continue
			}
			predecessor := strings.Contains(text, "前一件") && m.Status == domain.MissionActive
			if predecessor && project.ID != "" {
				w, e := h.store.MissionWorkspace(ctx, m.ID, m.CurrentRevisionNo)
				if e != nil {
					return none, true, e
				}
				predecessor = w.ProjectID == project.ID
			}
			if strings.Contains(text, string(m.ID)) || strings.Contains(text, m.Title) || predecessor {
				found = append(found, fmt.Sprintf("- [%s](/missions/%s)", plainLabel(m.Title, 48), m.ID))
				q.Kind = "mission"
				q.Mission = m.ID
				q.Released = strings.Contains(text, "发完版") || strings.Contains(text, "发布完成") || strings.Contains(text, "部署成功")
			}
		}
		if len(found) == 0 {
			return none, false, nil
		}
		if len(found) > 1 {
			// It says to wait, so do not start. Ask instead of losing the words.
			res, e := h.receipt(ctx, req, mid, "还没开始等，因为有几件事项都对得上。请写明等哪一件的名称。\n\n"+strings.Join(found, "\n"))
			return res, true, e
		}
	default:
		return none, false, nil
	}
	if (q.Kind == "git" || q.Kind == "check") && project.ID == "" {
		return none, false, nil
	}
	q.Instruction = text
	if mid == "" {
		ag, _, e := h.EnsureDefaults(ctx)
		if e != nil {
			return none, true, e
		}
		var milestones []string
		if project.ID != "" {
			milestones = projectMilestones(project.ProjectPolicy)
		}
		m, _, e := h.store.CreateLinkedMission(ctx, domain.Mission{AgentID: ag.ID, Title: shorten(text, 48)}, text, nil, milestones, "owner", project.ID, th.ID)
		if e != nil {
			return none, true, e
		}
		mid = m.ID
	}
	if th.ID == "" {
		ag, per, e := h.EnsureDefaults(ctx)
		if e != nil {
			return none, true, e
		}
		ch, e := h.store.UpsertChat(ctx, domain.Chat{AgentID: ag.ID, PersonaID: per.ID, Channel: "web", ExternalChatID: "main"})
		if e != nil {
			return none, true, e
		}
		th, e = h.store.CreateThread(ctx, domain.Thread{ChatID: ch.ID, AgentID: ag.ID, PersonaID: per.ID, MissionID: mid, Title: shorten(text, 48), Status: "completed", SlotState: domain.SlotReleased})
		if e != nil {
			return none, true, e
		}
		req.ThreadID = th.ID
	}
	q.Thread = th.ID
	q.remote = req.remoteWebOwner
	receipt, err := h.registerWait(ctx, mid, q)
	if err != nil {
		return none, true, err
	}
	res, err := h.receipt(ctx, req, mid, receipt)
	return res, true, err
}

func resumeText(text string) string {
	return legacyWakeLead + text + "」。"
}

// A bare continuation supplies timing, not a new deliverable. Use the
// current revision (not the first title or an earlier tool's output).
var continueAfterWait = regexp.MustCompile(`(?:再开始|继续|接着|接续)(?:做|执行|推进|处理|工作)?(?:原来的?|原)?(?:任务|工作)?[吧。！! ]*$`)
var auditAction = regexp.MustCompile(`修复|修正|整改|修改|补齐|补上|提交|部署|发版|变更|写入|落地|执行|处理|解决|更新`)

// These name the whole, not one piece of work.
var overallProgress = []string{"现在在做什么", "正在做什么", "哪些做了", "哪些还没做", "哪些还没完成", "整体进度", "进展如何", "哪些在跑", "有没有需要我", "有哪些等我", "还有哪些任务", "当前任务进度", "现在的进度", "目前的进度"}

// mentionsProgress is looser than asksProgress on purpose. Here a wrong yes only
// makes a woken turn read-only; a wrong no hands a question write access.
func mentionsProgress(text string) bool {
	text = strings.ToLower(strings.TrimSpace(text))
	size := len([]rune(text))
	if size > 80 || hasWorkInstruction(text) {
		return false
	}
	for _, phrase := range overallProgress {
		if strings.Contains(text, phrase) {
			return true
		}
	}
	for _, word := range []string{"status", "进度", "进展", "跑完", "还在跑", "怎么样了", "好了吗", "当前状态", "任务状态"} {
		if size <= 64 && strings.Contains(text, word) {
			return true
		}
	}
	return false
}

// A mention of "进度" or "跑完" does not turn a work request into a question.
func hasWorkInstruction(text string) bool {
	if strings.ContainsAny(text, "「」“”`\n") {
		return true
	}
	for _, action := range []string{"等到", "之后", "再开始", "帮我改", "帮我修", "继续执行", "先不要", "先别", "修复", "调整", "增加", "实现", "接着做", "再继续", "再检查", "改一下", "git status", "进度页", "进度条"} {
		if strings.Contains(text, action) {
			return true
		}
	}
	return strings.Contains(text, "等") && (strings.Contains(text, "跑完") || strings.Contains(strings.ToLower(text), "ci"))
}

func inquiryWake(goal, instruction string) bool {
	inquiry := func(s string) bool {
		s = strings.TrimSpace(s)
		if strings.Contains(s, "审计") && !hasWorkInstruction(s) && !asksForGoal(s) && !auditAction.MatchString(s) {
			return true
		}
		return mentionsProgress(s) || completionQuestion.MatchString(s) || reasonQuestion.MatchString(s)
	}
	return inquiry(instruction) || (inquiry(goal) && continueAfterWait.MatchString(instruction))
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
	now := h.now()
	if c.Revision != m.CurrentRevisionNo || c.Phase == "" || c.Phase == "queued" || c.Phase == "review" {
		c.Since = now
		c.AskAt = now.Add(stallInterval)
		c.Asked = false
	}
	c.Revision = m.CurrentRevisionNo
	c.Thread = th.ID
	c.Node = sess.NodeID
	c.CWD = sess.CWD
	c.Harness = sess.Harness
	if c.Phase != "repairing" {
		c.Command, c.Job, c.Evidence, c.Attempt = "", nil, nil, 0
		c.Phase = "working"
		c.Detail = "正在执行当前指令"
	}
	_, _ = h.store.ChangeControl(ctx, th.MissionID, store.ControlChange{State: c, Now: now})
}

func (h *Hub) held(ctx context.Context, mid domain.MissionID) bool {
	c, err := h.store.Control(ctx, mid)
	return err != nil || controlHeld(c, h.now())
}

func controlHeld(c store.MissionControl, now time.Time) bool {
	return c.WaitID != "" || c.Asked || (!c.AskAt.IsZero() && !now.Before(c.AskAt))
}

// A running native Codex turn can receive an owner correction immediately.
// Other executors retain the instruction in the durable FIFO and consume it
// at their next safe turn boundary.
func (h *Hub) interveneRunning(ctx context.Context, mid domain.MissionID, c store.MissionControl, q ownerAnswer) (bool, error) {
	if c.Thread == "" || c.WaitID != "" || (c.Phase != "working" && c.Phase != "repairing") {
		return false, nil
	}
	sess, err := h.store.GetLatestSessionByThread(ctx, c.Thread)
	if err != nil || sess.Status != domain.SessionRunning || !hearsMidTurn(sess.Harness) || stopNote(ctx, h, c.Thread) != "" {
		return false, nil
	}
	if !h.nodes.IsOnline(sess.NodeID) {
		return false, nil
	}
	th, err := h.store.GetThread(ctx, c.Thread)
	if err != nil || th.MissionID != mid || !h.localProfileAllowed(ctx, th) {
		return true, fmt.Errorf("原对话目前无法接收干预")
	}
	now := h.now()
	c.Asked = false
	c.Since = now
	c.AskAt = now.Add(stallInterval)
	c.Detail = "正在按你的新指令继续"
	c, err = h.store.ChangeControl(ctx, mid, store.ControlChange{State: c, Now: now})
	if err != nil {
		return true, err
	}
	msg, err := h.store.AppendMessage(ctx, domain.Message{ThreadID: th.ID, ChatID: th.ChatID, SessionID: sess.ID, SenderID: "web", SenderType: "user", Direction: "inbound", Content: q.Instruction})
	if err == nil {
		if q.entry != "" {
			_ = h.store.MarkOwnerWord(ctx, msg.ID, q.entry)
		}
		err = h.nodes.SendSteer(ctx, sess.NodeID, protocol.SteerTurnParams{CommandID: "intervene_" + string(msg.ID), SessionID: sess.ID, Prompt: q.Instruction})
	}
	if err != nil {
		c.Asked = true
		c.Detail = "这条干预的送达结果不确定，请核对原对话"
		_, _ = h.store.ChangeControl(ctx, mid, store.ControlChange{State: c, Now: now})
	}
	h.publishControl(mid)
	return true, err
}

// Turn completion and goal acceptance are different receipts. Stop the
// running clock as soon as every instruction on this goal has settled. The
// same reconciliation also handles a restart between delivery and projection.
func (h *Hub) settleIdleTurn(ctx context.Context, mid domain.MissionID, c store.MissionControl) bool {
	if c.Thread == "" || (c.Phase != "working" && c.Phase != "repairing" && c.Phase != "queued") || c.WaitID != "" {
		return false
	}
	var status, delivery, author, reply string
	err := h.store.Reader().QueryRowContext(ctx, `SELECT i.status,i.delivery,
		coalesce(json_extract(i.item,'$.author_id'),''), coalesce(json_extract(i.item,'$.reply_message_id'),'')
		FROM instructions i
		WHERE i.mission_id=? AND json_extract(i.item,'$.thread_id')=?
		AND NOT EXISTS(SELECT 1 FROM instructions WHERE mission_id=? AND (status IN ('pending','in_flight','needs_review') OR delivery IN ('queued','sent','needs_review')))
		AND NOT EXISTS(SELECT 1 FROM threads WHERE mission_id=? AND status IN ('starting','running','queued','waiting_approval','outcome_unknown'))
		ORDER BY i.rowid DESC LIMIT 1`, mid, c.Thread, mid, mid).Scan(&status, &delivery, &author, &reply)
	over := []string{"done", "failed", "interrupted"}
	if err != nil || !slices.Contains(over, status) || (delivery != "" && !slices.Contains(over, delivery)) {
		return false
	}
	// A settled turn may require review, but that alone must not lock
	// the FIFO. Explicit holds and the three-failure pause are separate.
	c.AskAt = time.Time{}
	c.Asked = false
	c.Phase = "review"
	switch {
	case status == "interrupted":
		c.Detail = "你停止了这一轮。想接着做，在原对话里说一声。"
	case status == "failed" || delivery == "failed":
		c.Detail = "本轮执行失败，请查看原对话后给出处理意见。"
	case reply == "":
		c.Detail = "本轮已结束，缺少回复回执，请核对原对话。"
	case author == "condition":
		c.Detail = "条件已满足，原会话已继续并回复。尚无独立交付回执，请核对结果。"
	default:
		c.Detail = "已收到回复，尚无独立交付回执。请核对结果或继续给出指令。"
	}
	if _, err = h.store.ChangeControl(ctx, mid, store.ControlChange{State: c, Now: h.now()}); err != nil {
		return false
	}
	h.publishControl(mid)
	return true
}
