package hub

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/store"
)

// ownerRequestTool is how the model does what the owner asks of Alex itself.
// The model decides what a sentence means. Everything here only checks who said
// it, does it once, and tells the owner what was done.
const ownerRequestTool = "alex_owner_request"

// Where the owner said a sentence. Work begun outside the browser on Alex's own
// machine stays out of delivery, see observeProject.
const (
	entryWeb    = "web"
	entryRemote = "web-remote"
	entryFeishu = "feishu"
)

// receiptSender marks what Alex tells the owner about a request it carried out.
const receiptSender = "hub-receipt"

// noteOwnerWord keeps who said a message. Only Send calls it, with what the
// connector proved; a prompt, a channel name or a tool can never reach it.
//
// What the owner says where work waits for him is the answer. The wait is over
// then, or the work could run twice, and the model is told what was answered.
func noteOwnerWord(ctx context.Context, h *Hub, req SendRequest, th domain.Thread, msg domain.Message, owner bool, said string) (aside string) {
	if msg.SenderType != "user" {
		return ""
	}
	entry := req.ownerEntry
	if entry == "" && owner {
		switch {
		case said == "feishu":
			entry = entryFeishu
		case req.remoteWebOwner:
			entry = entryRemote
		case said == "web" || req.ownerBinding == webOwner:
			entry = entryWeb
		}
	}
	if entry == "" {
		return ""
	}
	_ = h.store.MarkOwnerWord(ctx, msg.ID, entry)
	if req.missionItemID != "" || req.PermissionMode == domain.PermPlan || th.MissionID == "" {
		return ""
	}
	if c, err := h.store.Control(ctx, th.MissionID); err == nil && c.WaitID != "" && asksOwner(h, c, th.ID) {
		if _, err = h.answerControl(ctx, th.MissionID, ownerAnswer{Generation: c.Generation}, true); err == nil {
			return answeredWait(ctx, h, c.WaitID)
		}
	}
	return ""
}

// asksOwner tells whether work waits for the owner's answer in a conversation.
func asksOwner(h *Hub, c store.MissionControl, tid domain.ThreadID) bool {
	return c.Thread == tid && (c.Asked || !c.AskAt.IsZero() && !h.now().Before(c.AskAt))
}

// answeredWait tells the model which question the owner's words answer.
func answeredWait(ctx context.Context, h *Hub, id domain.TriggerID) string {
	tr, err := h.store.GetTrigger(ctx, id)
	if err != nil {
		return ""
	}
	return "\n\n[Alex 的记录] 这句话答复的是一直没等到的条件「" + plainLabel(tr.Name, 160) + "」，满足后本来要做：" + plainLabel(tr.Prompt, 300) + "。原等待已结束。要再等，用 " + ownerRequestTool + " 的 extend_wait。"
}

// answerAsked hands a sentence said on this machine to the work that waits for
// the owner's answer there. Which work asks is on record. What the sentence
// means is up to the model.
func answerAsked(ctx context.Context, h *Hub, req SendRequest) (SendResult, bool, error) {
	if req.ThreadID == "" || req.PermissionMode == domain.PermPlan || req.PermissionMode == domain.PermBypass || req.remoteWebOwner || len(req.AssetIDs) > 0 {
		return SendResult{}, false, nil
	}
	th, err := h.store.GetThread(ctx, req.ThreadID)
	if err != nil || th.MissionID == "" || !h.localProfileAllowed(ctx, th) {
		return SendResult{}, false, nil
	}
	m, _, err := h.store.GetMission(ctx, th.MissionID)
	if err != nil || m.Status == domain.MissionCompleted || m.Status == domain.MissionArchived {
		return SendResult{}, false, err
	}
	c, err := h.store.Control(ctx, th.MissionID)
	if err != nil {
		return SendResult{}, true, err
	}
	if !asksOwner(h, c, th.ID) {
		return SendResult{}, false, nil
	}
	answer, err := h.answerControl(ctx, th.MissionID, ownerAnswer{Generation: c.Generation, Instruction: req.Prompt, entry: entryWeb}, false)
	if err != nil {
		return SendResult{}, true, err
	}
	if isRecheck(c, req.Prompt) {
		res, err := h.receipt(ctx, req, th.MissionID, answer)
		return res, true, err
	}
	return SendResult{ChatID: th.ChatID, ThreadID: th.ID, Queued: true, StatusText: answer}, true, nil
}

type ownerRequestArgs struct {
	Action      string           `json:"action"`
	Goal        string           `json:"goal"`
	Milestones  []string         `json:"milestones"`
	Name        string           `json:"name"`
	Preferences []string         `json:"preferences"`
	Until       string           `json:"until"`
	Seconds     int64            `json:"seconds"`
	At          string           `json:"at"`
	Commit      string           `json:"commit"`
	Branch      string           `json:"branch"`
	Mission     domain.MissionID `json:"mission_id"`
	Released    bool             `json:"released"`
	Then        string           `json:"then"`
	AnswerOnly  bool             `json:"answer_only"`
	Times       int              `json:"times"`
}

type ownerCall struct {
	h    *Hub
	sess domain.Session
	th   domain.Thread
	turn store.SpokenTurn
	q    ownerRequestArgs
	nth  int // which time this is of something repeated
}

var errNotOwner = say.Errorf("只有本人当面说的话才能让 Alex 做这件事。这一轮不是由本人的话开启的，请如实说明没有执行。")

func ownerRequest(ctx context.Context, h *Hub, sess domain.Session, th domain.Thread, raw json.RawMessage) (any, error) {
	c := ownerCall{h: h, sess: sess, th: th}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c.q); err != nil {
		return nil, say.Errorf("参数不对：%w", err)
	}
	act := map[string]func(context.Context) (store.OwnerRequest, error){
		"goal": c.goal, "wait": c.wait, "extend_wait": c.extendWait, "cancel_wait": c.cancelWait,
		"take_over": c.takeOver, "create_project": c.createProject, updateProfile: c.updateProfile, "refresh_profile": c.refreshProfile,
	}[c.q.Action]
	if act == nil {
		return nil, say.Errorf("没有「%s」这个动作", plainLabel(c.q.Action, 40))
	}
	live := sess.Status == domain.SessionStarting || sess.Status == domain.SessionRunning || sess.Status == domain.SessionWaitingApproval
	if !live || !h.localProfileAllowed(ctx, th) {
		return nil, errNotOwner
	}
	var err error
	if c.turn, err = h.store.SpokenTurn(ctx, sess.ID); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	claim := c.q.Action
	turn, due, again := ownWake(ctx, h, c.turn)
	if again = again && c.turn.Entry == "" && claim == "wait" && c.q.Until == "time"; again {
		c.turn, claim = turn, "wait."+turn.Command
		act = func(ctx context.Context) (store.OwnerRequest, error) { return c.renew(ctx, due) }
	} else if c.turn.Entry == "" || sess.PermissionMode == domain.PermPlan {
		return nil, errNotOwner
	}
	// From here on it no longer matters whether the turn is stopped or the
	// device goes away. What was begun is finished and recorded.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	done, err := h.store.ClaimOwnerRequest(ctx, c.turn.Message, claim)
	if errors.Is(err, store.ErrOwnerRequestDone) {
		return c.repeated(ctx, done), nil
	}
	if errors.Is(err, store.ErrOwnerRequestOpen) {
		return nil, say.Errorf("%w。先用 alex_mission_status 核对，不要再办一次", err)
	}
	if err != nil {
		return nil, err
	}
	if done, err = act(ctx); err != nil {
		if e := h.store.ReleaseOwnerRequest(ctx, c.turn.Message, claim); e != nil {
			return nil, errors.Join(err, e)
		}
		return nil, err
	}
	if err = h.store.FinishOwnerRequest(ctx, c.turn.Message, claim, done); err != nil {
		return nil, err
	}
	if again { // he has been told when he asked
		return ownerRequestResult{OwnerRequest: done, Note: "下一次已经登记好，不用跟本人说。"}, nil
	}
	if err = tellOwner(ctx, h, sess, th, done); err != nil {
		return nil, err
	}
	note := "Alex 已把这条回执显示给本人，不用照抄。"
	if done.Wait != "" {
		note += "登记的只有这一件，到时候由 Alex 叫你。他这句话里别的事照常做完，然后结束这一轮，不要在这里等。"
	}
	return ownerRequestResult{OwnerRequest: done, Note: note}, nil
}

type ownerRequestResult struct {
	store.OwnerRequest
	Repeated bool   `json:"repeated,omitempty"`
	Note     string `json:"note"`
}

// repeated answers an action the same sentence already led to. What was done
// may have been undone since, and the model must not claim otherwise.
func (c *ownerCall) repeated(ctx context.Context, done store.OwnerRequest) ownerRequestResult {
	out := ownerRequestResult{OwnerRequest: done, Repeated: true, Note: "这句话已经办过这件事，没有再办一次。要办第二件，请本人再说一句。"}
	if done.Wait != "" {
		if control, err := c.h.store.Control(ctx, done.Mission); err != nil || control.WaitID != done.Wait {
			out.Note += "当时登记的等待已经结束、取消或改过，用 alex_mission_status 看现状。"
		} else {
			out.Note = "这句话已经登记过一件在等的事。要是这是第二件，它没有登记上：" + oneWait
		}
	}
	return out
}

// tellOwner shows what was done where the owner is looking, in Alex's own words
// rather than in the model's.
func tellOwner(ctx context.Context, h *Hub, sess domain.Session, th domain.Thread, done store.OwnerRequest) error {
	if _, err := h.store.AppendMessage(ctx, domain.Message{ChatID: th.ChatID, ThreadID: th.ID, SessionID: sess.ID,
		SenderType: "system", SenderID: receiptSender, Direction: "internal", Content: done.Receipt}); err != nil {
		return err
	}
	h.feishuLive.addReceipt(sess.ID, done.Receipt)
	h.bus.Publish("mission.updated", map[string]any{"mission_id": done.Mission, "thread_id": th.ID})
	return nil
}

func missionLink(mid domain.MissionID) string { return say.T("[事项页](/missions/%s)", string(mid)) }

// project is the hosted project this conversation works in. What is put off in a
// conversation that has no directory is done in the default one.
func (c *ownerCall) project(ctx context.Context, byDefault bool) (store.HostedProject, bool, error) {
	all, err := c.h.store.HostedProjects(ctx)
	if err != nil {
		return store.HostedProject{}, false, err
	}
	if c.th.MissionID != "" {
		p, ok := c.h.boundProject(ctx, c.th.MissionID, all)
		return p, ok, nil
	}
	paths := slices.DeleteFunc(append([]string{c.sess.CWD}, c.sess.ScopeRoots...), func(p string) bool { return !filepath.IsAbs(p) })
	if len(paths) > 0 {
		p, ok := store.MatchProject(all, c.sess.NodeID, paths)
		return p, ok, nil
	}
	if !byDefault {
		return store.HostedProject{}, false, nil
	}
	p, ok := store.MatchProject(all, "", nil)
	return p, ok, nil
}

func (c *ownerCall) milestones(p store.HostedProject, hosted bool, fallback []string) []string {
	var out []string
	for _, m := range c.q.Milestones {
		if m = strings.TrimSpace(m); m != "" && len(out) < 12 {
			out = append(out, shorten(m, 300))
		}
	}
	switch {
	case len(out) > 0:
		return out
	case hosted:
		return projectMilestones(p.ProjectPolicy)
	}
	return fallback
}

// adopt makes the running turn the mission's own work. The project it is
// observed for was stamped before there was a mission, so it is stamped anew,
// unless the stamp had gone stale already.
func (c *ownerCall) adopt(ctx context.Context, mid domain.MissionID, current bool) error {
	scope := c.turn.Scope
	if current && scope != "" {
		all, err := c.h.store.HostedProjects(ctx)
		if err != nil {
			return err
		}
		for _, p := range all {
			if p.ID == c.turn.ProjectID {
				scope = c.h.projectScope(ctx, p, mid)
			}
		}
	}
	if err := c.h.store.LinkRunningTurn(ctx, mid, c.th.ID, c.turn.Command, scope); err != nil {
		return err
	}
	c.th.MissionID = mid
	return nil
}

func (c *ownerCall) stampIsCurrent(ctx context.Context) bool {
	if c.turn.Scope == "" {
		return true
	}
	all, err := c.h.store.HostedProjects(ctx)
	return err == nil && slices.ContainsFunc(all, func(p store.HostedProject) bool {
		return p.ID == c.turn.ProjectID && c.turn.Scope == c.h.projectScope(ctx, p, c.th.MissionID)
	})
}

func (c *ownerCall) goal(ctx context.Context) (store.OwnerRequest, error) {
	var none store.OwnerRequest
	h, goal, current := c.h, strings.TrimSpace(c.q.Goal), c.stampIsCurrent(ctx)
	if goal == "" || len(goal) > 6000 {
		return none, say.Errorf("请用 goal 写明要做到什么")
	}
	project, hosted, err := c.project(ctx, false)
	if err != nil {
		return none, err
	}
	if c.th.MissionID == "" && c.q.Mission != "" {
		return c.joinMission(ctx, current)
	}
	milestones, still := c.milestones(project, hosted, []string{say.T("目标已落实"), say.T("交付结果已核验")}), ""
	if c.th.MissionID != "" {
		m, revs, err := h.store.GetMission(ctx, c.th.MissionID)
		if err != nil {
			return none, err
		}
		if err := openMission(m); err != nil {
			return none, err
		}
		control, err := h.store.Control(ctx, m.ID)
		waits, e := toCome(ctx, h, m.ID, control)
		if err = cmp.Or(err, e); err != nil {
			return none, err
		}
		// What is only there for a project or for something put off has no goal yet.
		title := m.Title
		if onlyPutOff(ctx, h, control, m.ID, revs[len(revs)-1].Goal) {
			title = shorten(goal, 48)
		} else if !say.Is(m.Ledger.Objective, projectSetupGoal) {
			if err := moreThanAReminder(ctx, h, m.ID); err != nil {
				return none, err
			}
			return store.OwnerRequest{Mission: m.ID, Receipt: say.T("这条对话已经在推进事项「%s」，继续按它的目标做。查看或调整在%s。", plainLabel(m.Title, 48), missionLink(m.ID))}, nil
		}
		if err = h.store.SetGoal(ctx, m.ID, title, goal, milestones, say.T("本人定下目标"), waits != ""); err != nil {
			return none, err
		}
		if waits != "" {
			still = stillComes(ctx, h, waits)
		}
	} else {
		m, err := h.store.CreateRunningMission(ctx, domain.Mission{AgentID: c.th.AgentID, Title: shorten(goal, 48)}, goal, milestones, project.ID, c.th.ID)
		if err != nil {
			return none, err
		}
		c.th.MissionID = m.ID
	}
	mid := c.th.MissionID
	if err := c.adopt(ctx, mid, current); err != nil {
		return none, err
	}
	h.trackMissionTurn(ctx, c.th, c.sess)
	receipt := say.T("已接手目标「%s」。完成标准是：%s。进度记在%s，可以在那里修改或归档。", inFull(goal), inFull(strings.Join(milestones, say.T("；"))), missionLink(mid))
	return store.OwnerRequest{Mission: mid, Receipt: andThen(receipt, still)}, nil
}

func openMission(m domain.Mission) error {
	switch m.Status {
	case domain.MissionActive:
		return nil
	case MissionPausedStatus:
		return say.Errorf("事项「%s」连续失败后已暂停，请本人先在事项页恢复", plainLabel(m.Title, 48))
	}
	return say.Errorf("事项「%s」已结束，请本人先在事项页重新打开，或者换一条新对话", plainLabel(m.Title, 48))
}

// joinMission goes on with an earlier goal from a new conversation.
func (c *ownerCall) joinMission(ctx context.Context, current bool) (store.OwnerRequest, error) {
	var none store.OwnerRequest
	m, _, err := c.h.store.GetMission(ctx, c.q.Mission)
	if err != nil {
		return none, say.Errorf("没有找到这个事项，先用 alex_mission_status 核对编号")
	}
	if err := openMission(m); err != nil {
		return none, err
	}
	control, err := c.h.store.Control(ctx, m.ID)
	if err != nil {
		return none, err
	}
	if controlHeld(control, c.h.now()) || control.Job != nil {
		return none, say.Errorf("事项「%s」正在等条件、等本人答复或核对交付，请在它的原对话里处理", plainLabel(m.Title, 48))
	}
	if err := c.adopt(ctx, m.ID, current); err != nil {
		return none, err
	}
	c.h.trackMissionTurn(ctx, c.th, c.sess)
	return store.OwnerRequest{Mission: m.ID, Receipt: say.T("这条对话已接上事项「%s」，进度记在%s。", plainLabel(m.Title, 48), missionLink(m.ID))}, nil
}

func (c *ownerCall) moment() (time.Time, error) {
	now := c.h.now()
	if c.q.At != "" {
		at, err := time.Parse(time.RFC3339, c.q.At)
		if err != nil || !at.After(now) {
			return at, say.Errorf("at 要写成带时区的将来时刻，现在是 %s", now.Local().Format(time.RFC3339))
		}
		return at, nil
	}
	if c.q.Seconds <= 0 || c.q.Seconds > int64(365*24*time.Hour/time.Second) {
		return now, say.Errorf("请用 seconds 写明从现在起等多少秒，或用 at 写明时刻")
	}
	return now.Add(time.Duration(c.q.Seconds) * time.Second), nil
}

func (c *ownerCall) condition(p store.HostedProject, hosted bool) (waitRequest, error) {
	q := waitRequest{Instruction: strings.TrimSpace(c.q.Then), AnswerOnly: c.q.AnswerOnly, Thread: c.th.ID, remote: c.turn.Entry != entryWeb}
	if q.Instruction == "" {
		return q, say.Errorf("请用 then 写明条件满足后要做的事，要能单独看懂")
	}
	switch c.q.Until {
	case "time":
		at, err := c.moment()
		if err != nil {
			return q, err
		}
		q.Kind, q.At, q.Times, q.Nth = "time", at, c.q.Times, c.nth
		if at.Sub(c.h.now()) > stallInterval {
			q.Deadline = at
		}
	case "commit":
		q.Kind, q.Commit, q.Branch = "git", c.q.Commit, c.q.Branch
		branch := cmp.Or(strings.TrimPrefix(strings.TrimPrefix(q.Branch, "origin"), "/"), p.Branch)
		switch {
		case strings.HasPrefix(q.Branch, "refs/"):
		case q.Branch == "origin" || strings.HasPrefix(q.Branch, "origin/"):
			q.Branch = "refs/remotes/origin/" + branch
		default:
			q.Branch = "refs/heads/" + branch
		}
	case "ci":
		q.Kind, q.Check = "check", cmp.Or(p.CIProbe, "ci")
	case "mission":
		if q.Kind, q.Mission, q.Released = "mission", c.q.Mission, c.q.Released; q.Mission == "" {
			return q, say.Errorf("请用 mission_id 写明等哪个事项，编号可以用 alex_mission_status 查")
		}
	default:
		return q, say.Errorf("until 只能是 time、commit、ci 或 mission")
	}
	if !hosted && (q.Kind == "git" || q.Kind == "check") {
		return q, say.Errorf("这条对话没有关联能检查提交和 CI 的项目，登记不了这种等待。可以改等一段时间")
	}
	return q, nil
}

// oneWait is for the model. A mission waits for one thing, and so does the
// conversation it has.
var oneWait = say.Later("一条对话一次只能等一件。原来那件照常，不要为了这件去取消它，也不要跟本人说这件已经登记好。如实告诉他这件没登记上，两件都要的话，请他在新对话里再说这一件（飞书里发 /new 加上要说的话）。他要是其实想改原来那件的时间，用 extend_wait。")

func (c *ownerCall) wait(ctx context.Context) (store.OwnerRequest, error) {
	var none store.OwnerRequest
	if control, err := c.h.store.Control(ctx, c.th.MissionID); c.th.MissionID != "" && err == nil {
		waits, _ := toCome(ctx, c.h, c.th.MissionID, control)
		if first, err := waitSpec(ctx, c.h, waits); err == nil {
			return none, say.Errorf("没有登记。这条对话里已经有一件事在等：%s。%s", c.waitsFor(first), say.T(oneWait))
		}
	}
	current := c.stampIsCurrent(ctx)
	reminder := c.q.Until == "time" && c.q.AnswerOnly
	project, hosted, err := c.project(ctx, !reminder)
	if err != nil {
		return none, err
	}
	q, err := c.condition(project, hosted)
	if err != nil {
		return none, err
	}
	made := ""
	if c.th.MissionID == "" {
		// A mission cannot be deleted, so refuse a bad condition before making one.
		if _, _, err := waitTerms(ctx, c.h, domain.Mission{AgentID: c.th.AgentID}, &q, project, hosted); err != nil {
			return none, err
		}
		goal, milestones := cmp.Or(strings.TrimSpace(c.q.Goal), q.Instruction), c.milestones(project, hosted, nil)
		if q.made = true; reminder {
			goal, milestones = q.Instruction, nil
		}
		title := shorten(cmp.Or(cleanThreadTitle(c.turn.Text), goal), 48) // he finds it again by what he said
		m, err := c.h.store.CreateRunningMission(ctx, domain.Mission{AgentID: c.th.AgentID, Title: title}, goal, milestones, project.ID, c.th.ID)
		if err != nil {
			return none, err
		}
		c.th.MissionID, made = m.ID, goal
	}
	receipt, err := c.h.registerWait(ctx, c.th.MissionID, q)
	if err != nil {
		return none, err
	}
	if err := c.adopt(ctx, c.th.MissionID, current); err != nil {
		return none, err
	}
	if made != "" && made != q.Instruction {
		receipt += "\n\n" + say.T("为它新建了事项，目标是：%s", inFull(made))
	}
	return c.waiting(ctx, receipt, q)
}

// inFull is for what the model wrote and Alex will act on later. The owner has
// to be able to see all of it, or something they never said could hide in the end.
func inFull(text string) string { return plainLabel(text, len(text)) }

// waitsFor puts into words what waits already.
func (c *ownerCall) waitsFor(q waitRequest) string {
	switch {
	case q.tellsHim():
		return say.T("%s 提醒「%s」", clock(c.h.now(), q.At), inFull(q.Instruction))
	case q.Kind == "time":
		return say.T("%s 接着做「%s」", clock(c.h.now(), q.At), inFull(q.Instruction))
	}
	return say.T("%s，然后做「%s」", q.name, inFull(q.Instruction))
}

func (c *ownerCall) waiting(ctx context.Context, receipt string, q waitRequest) (store.OwnerRequest, error) {
	control, err := c.h.store.Control(ctx, c.th.MissionID)
	if err != nil {
		return store.OwnerRequest{}, err
	}
	if q.Kind == "time" {
		if !q.AnswerOnly {
			receipt += "\n\n" + say.T("调整或取消在%s。", missionLink(c.th.MissionID))
		}
		return store.OwnerRequest{Mission: c.th.MissionID, Wait: control.WaitID, Receipt: receipt}, nil
	}
	then := say.T("到时接着做：")
	if q.AnswerOnly {
		then = say.T("到时只查看和回答，不改文件：")
	}
	return store.OwnerRequest{Mission: c.th.MissionID, Wait: control.WaitID,
		Receipt: say.T("%s\n\n%s%s\n\n调整或取消在%s。", receipt, then, inFull(q.Instruction), missionLink(c.th.MissionID))}, nil
}

// lastCondition is what the mission of this conversation waits for, or waited
// for until the owner answered, cancelled or replaced it.
func (c *ownerCall) lastCondition(ctx context.Context) (control store.MissionControl, tr domain.Trigger, q waitRequest, err error) {
	missing := say.Errorf("这条对话没有登记过等待")
	if c.th.MissionID == "" {
		return control, tr, q, missing
	}
	if control, err = c.h.store.Control(ctx, c.th.MissionID); err != nil {
		return
	}
	met := false
	if tr, met, err = c.h.store.LastWait(ctx, c.th.MissionID); errors.Is(err, sql.ErrNoRows) {
		err = missing
		return
	}
	if err == nil && met { // nobody may have begun with it yet
		if control, err = takeBack(ctx, c.h, c.th.MissionID, control); err != nil {
			return
		}
	}
	if err == nil {
		err = json.Unmarshal([]byte(tr.ScheduleExpr), &q)
		q.Instruction, q.Thread, q.remote = tr.Prompt, c.th.ID, c.turn.Entry != entryWeb
	}
	return
}

// extendWait gives a condition more time. What the owner says to a mission that
// asks him ends its wait, so the same condition may have to be registered again.
func (c *ownerCall) extendWait(ctx context.Context) (store.OwnerRequest, error) {
	var none store.OwnerRequest
	control, tr, q, err := c.lastCondition(ctx)
	if err != nil {
		return none, err
	}
	// Half an hour later than eight, or half an hour from now: only the time itself says which.
	if control.WaitID != "" && c.q.At == "" && q.Kind == "time" && q.At.After(c.h.now()) {
		return none, say.Errorf("还没改。它定在 %s。用 at 写明改到什么时刻：他说往后推多久，从这个时刻算起；他说从现在起多久，从现在 %s 算起", q.At.Local().Format(time.RFC3339), c.h.now().Local().Format(time.RFC3339))
	}
	until, err := c.moment()
	if err != nil {
		return none, err
	}
	if control.WaitID != "" && q.Kind != "time" {
		control.AskAt, control.Asked = until, false
		if _, err := c.h.store.ChangeControl(ctx, c.th.MissionID, store.ControlChange{State: control, Now: c.h.now()}); err != nil {
			return none, err
		}
		c.h.publishControl(c.th.MissionID)
		return store.OwnerRequest{Mission: c.th.MissionID, Wait: tr.ID, Receipt: say.T("已延长等待「%s」，到 %s 仍未推进会再问你。调整或取消在%s。", tr.Name, until.Local().Format("01-02 15:04:05"), missionLink(c.th.MissionID))}, nil
	}
	q.Deadline = until
	if q.Kind == "time" {
		q.At = until
		if until.Sub(c.h.now()) <= stallInterval {
			q.Deadline = time.Time{}
		}
	}
	q.replaces, q.extended = control.WaitID, true
	receipt, err := c.h.registerWait(ctx, c.th.MissionID, q)
	if err != nil {
		return none, err
	}
	return c.waiting(ctx, receipt, q)
}

func (c *ownerCall) cancelWait(ctx context.Context) (store.OwnerRequest, error) {
	control, tr, q, err := c.lastCondition(ctx)
	if err != nil {
		return store.OwnerRequest{}, err
	}
	if control.WaitID != "" {
		if _, err := c.h.answerControl(ctx, c.th.MissionID, ownerAnswer{Generation: control.Generation}, true); err != nil {
			return store.OwnerRequest{}, err
		}
	}
	receipt := say.T("已取消等待「%s」，不会再自动继续。可以直接交代下一步。", tr.Name)
	if control.Reminder {
		receipt = say.T("已取消 %s 的提醒。", clock(c.h.now(), q.At))
	}
	return store.OwnerRequest{Mission: c.th.MissionID, Receipt: receipt}, nil
}

func (c *ownerCall) takeOver(ctx context.Context) (store.OwnerRequest, error) {
	msg, err := takeOver(ctx, c.h, c.th.ID)
	if err != nil {
		return store.OwnerRequest{}, err
	}
	go c.h.drainPendingMissions(context.WithoutCancel(ctx))
	return store.OwnerRequest{Mission: c.th.MissionID, Receipt: msg}, nil
}

func (c *ownerCall) createProject(ctx context.Context) (store.OwnerRequest, error) {
	var none store.OwnerRequest
	h := c.h
	name := plainLabel(strings.Trim(strings.TrimSpace(c.q.Name), "「」“”\""), 70)
	if name == "" {
		name = say.T("新项目 %s", h.now().Local().Format("01-02 15:04:05"))
	}
	project, err := h.store.SaveProject(ctx, store.Project{Name: name})
	if err != nil {
		return none, err
	}
	first := domain.Mission{Title: say.T("%s · 启动", name), AgentID: c.th.AgentID}
	linked := say.T("它有自己的事项，这条对话仍留在原来的事项里。")
	if c.th.MissionID == "" {
		first, err = h.store.CreateRunningMission(ctx, first, say.T(projectSetupGoal), nil, project, c.th.ID)
		linked = say.T("本次对话已关联。直接告诉我希望交付什么，后续工作会留在这个项目里。")
	} else {
		first, _, err = h.store.CreateLinkedMission(ctx, first, say.T(projectSetupGoal), nil, nil, "owner", project, "")
	}
	if err != nil {
		return none, err
	}
	h.bus.Publish("project.updated", map[string]any{"id": project})
	return store.OwnerRequest{Mission: first.ID, Project: project, Receipt: say.T("已创建项目 [%s](/projects/%s)，%s", name, project, linked)}, nil
}

// missionReport answers how work stands, from the records alone: one mission, or
// everything if there is none or all is asked for.
func missionReport(ctx context.Context, h *Hub, th domain.Thread, mid domain.MissionID, all bool) (map[string]any, error) {
	out := map[string]any{"now": h.now().Local().Format(time.RFC3339)}
	if mid == "" && !all {
		mid = th.MissionID
	}
	if mid != "" {
		m, revs, err := h.store.GetMission(ctx, mid)
		if err != nil {
			return nil, err
		}
		report, err := h.auditAnswer(ctx, mid)
		if err != nil {
			return nil, err
		}
		ledger, tokens := m.Ledger.RenderBounded()
		out["mission_id"], out["title"], out["status"], out["revision_no"], out["revisions"] = m.ID, m.Title, m.Status, m.CurrentRevisionNo, len(revs)
		out["ledger"], out["ledger_tok"], out["report"] = ledger, tokens, report
		return out, nil
	}
	// Where the owner handed work over, that work is meant first.
	covered, err := h.coverageReport(ctx, th.ID)
	if err != nil {
		return nil, err
	}
	if covered != "" {
		out["handover"] = covered
		if !all {
			out["note"] = "这里只有交接时接下的工作，all=true 看全部"
			return out, nil
		}
	}
	p, err := h.progress(ctx)
	if err != nil {
		return nil, err
	}
	// The conversation that asks is running because it asks.
	p.Doing = slices.DeleteFunc(p.Doing, func(it ProgressItem) bool { return it.Unassigned && it.Thread == th.ID })
	chat, err := h.store.GetChat(ctx, th.ChatID)
	out["report"] = p.summaryText(err == nil && chat.Channel != "feishu")
	out["list"] = p.rows(40)
	if state := profileAnalysis(ctx, h); state != "" && err == nil && chat.Channel != "feishu" {
		out["profile_analysis"] = state
	}
	return out, nil
}

type progressLane struct {
	state string
	items []ProgressItem
}

func (p Progress) lanes() []progressLane {
	return []progressLane{{"正在做", p.Doing}, {"等你", p.Owner}, {"等条件", p.Waiting}, {"已回复", p.Replied}, {"待开始", p.Idle}, {"已中断", p.Interrupted}, {"刚完成", p.Done}}
}

// rows lists what the summary only counts, with the IDs the other tools take.
func (p Progress) rows(limit int) []map[string]string {
	list := []map[string]string{}
	for _, lane := range p.lanes() {
		for _, it := range lane.items {
			if len(list) == limit {
				return list
			}
			row := map[string]string{"state": lane.state, "title": plainLabel(it.Title, 60), "detail": plainLabel(it.Detail, 80)}
			if it.Mission != "" {
				row["mission_id"] = string(it.Mission)
			} else {
				row["thread_id"] = string(it.Thread)
			}
			list = append(list, row)
		}
	}
	return list
}
