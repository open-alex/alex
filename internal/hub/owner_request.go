package hub

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/store"
)

// ownerRequestTool is how the model does what the owner asks of Alex itself.
// The model decides what a sentence means. Everything here only checks who said
// it, does it once, and tells the owner what was done.
const ownerRequestTool = protocol.OwnerRequestTool

// receiptSender marks what Alex tells the owner about a request it carried out.
const receiptSender = "hub-receipt"

// entryFeishu is where the owner spoke if it was not on a page or the command line.
const entryFeishu = "feishu"

// markOwnerWord keeps that the owner said a message, and where, to look it up.
// Where never decides what he may do. It goes by what the connector proved; a
// prompt, a channel name or a tool can never reach it. A step that Alex takes in
// his conversation knows who he is, and is still not something he said.
func markOwnerWord(ctx context.Context, h *Hub, req SendRequest, id domain.MessageID, owner bool, said string) bool {
	entry, account := req.ownerEntry, ""
	if entry == "" && owner && req.missionItemID == "" {
		if entry = cmp.Or(said, "web"); req.ownerBinding != webOwner {
			account = req.ownerBinding
		}
	}
	if entry != "" {
		_ = h.store.MarkOwnerWord(ctx, id, entry, account)
	}
	return entry != ""
}

// noteOwnerWord does so for what goes to the model. What the owner says where
// work waits for him is the answer. The wait is over then, or the work could run
// twice, and the model is told what was answered, and what Alex told him before.
func noteOwnerWord(ctx context.Context, h *Hub, req SendRequest, th domain.Thread, msg domain.Message, owner bool, said string) (heard, answered string) {
	if msg.SenderType != "user" || req.controlNotice != "" || !markOwnerWord(ctx, h, req, msg.ID, owner, said) {
		return "", ""
	}
	heard = heardMeanwhile(ctx, h, th.ID, msg.ID)
	if req.missionItemID != "" || th.MissionID == "" {
		return heard, ""
	}
	if reopened, err := h.store.ResumeDeskMission(ctx, th.MissionID, th.ID, msg.ID); err != nil {
		return heard, ""
	} else if reopened {
		h.publishControl(th.MissionID)
	}
	if req.PermissionMode == domain.PermPlan {
		return heard, ""
	}
	if err := unpause(ctx, h, th.MissionID); err != nil {
		return heard, ""
	}
	c, err := h.store.Control(ctx, th.MissionID)
	if err != nil || !asksOwner(h, c, th.ID) {
		return heard, ""
	}
	if c.WaitID != "" {
		if _, err = h.answerControl(ctx, th.MissionID, ownerAnswer{Generation: c.Generation, answering: true}, true); err == nil {
			answered = answeredWait(ctx, h, c.WaitID)
		}
		return heard, answered
	}
	if u := c.Uncommitted; u.GoesOn() {
		hearsOwner(&c, h.now()) // what it made is still to be checked
	} else {
		resumeState(&c, th.ID, h.now(), false)
	}
	if _, err = h.store.ChangeControl(ctx, th.MissionID, store.ControlChange{State: c, Override: true, Now: h.now()}); err == nil {
		h.publishControl(th.MissionID)
	}
	return heard, ""
}

// unpause lets a goal go on that failed too often, now that the owner has spoken.
func unpause(ctx context.Context, h *Hub, mid domain.MissionID) error {
	h.missionMu.Lock()
	defer h.missionMu.Unlock()
	m, _, err := h.store.GetMission(ctx, mid)
	if err != nil || m.Status != MissionPausedStatus {
		return err
	}
	if err = h.store.ResetMissionFailures(ctx, mid); err == nil {
		err = h.store.UpdateMissionStatus(ctx, mid, domain.MissionActive)
	}
	return err
}

// hearsOwner lets work go on that asked because it took long.
func hearsOwner(c *store.MissionControl, now time.Time) {
	c.Asked, c.Since, c.AskAt = false, now, now.Add(stallInterval)
	c.Detail = say.T("正在按你的新指令继续")
}

// asksOwner tells whether work waits for the owner's answer in a conversation.
func asksOwner(h *Hub, c store.MissionControl, tid domain.ThreadID) bool {
	return c.Thread == tid && (c.Asked || stalled(h, c))
}

// allDone tells whether a goal did what there was to do, and the rest is up to the
// owner. Nothing runs that a word of his could cut short.
func allDone(c store.MissionControl) bool {
	return c.Phase == "review" && c.WaitID == ""
}

// answeredWait tells the model which question the owner's words answer.
func answeredWait(ctx context.Context, h *Hub, id domain.TriggerID) string {
	tr, err := h.store.GetTrigger(ctx, id)
	if err != nil {
		return ""
	}
	return "\n\n[Alex 的记录] 这句话答复的是一直没等到的条件「" + plainLabel(tr.Name, 160) + "」，满足后本来要做：" + plainLabel(tr.Prompt, 300) + "。原等待已结束。要再等，用 " + ownerRequestTool + " 的 extend_wait。"
}

// answerAsked looks whether a sentence goes to work that asks the owner in this
// conversation, before it begins or joins a turn. What it means is up to the
// model, except for the one command that Alex told him to send. done means that
// there is nothing left for a model to do.
func answerAsked(ctx context.Context, h *Hub, req *SendRequest, last domain.Session, busy bool) (res SendResult, done bool, err error) {
	if req.missionItemID != "" || asksAnother(*req) || !ownWords(ctx, h, *req) {
		return res, false, nil
	}
	// Not if the owner has the conversation only read. Alex may have done so by
	// itself just before it asked.
	kept, err := keptTier(ctx, h, req.ThreadID)
	if err != nil || cmp.Or(req.PermissionMode, kept) == domain.PermPlan {
		return res, false, err
	}
	th, err := h.store.GetThread(ctx, req.ThreadID)
	if err != nil || !h.localProfileAllowed(ctx, th) {
		return res, false, err
	}
	mid, held, err := heldIn(ctx, h, th.ID)
	if err != nil {
		return res, false, err
	}
	if isRecheck(held, req.Prompt) && len(req.AssetIDs) == 0 {
		if req.PermissionMode != "" && !req.placed { // every step goes by the conversation, so he picked it for that too
			err = keepTier(ctx, h, SendRequest{ThreadID: th.ID, PermissionMode: req.PermissionMode, ownerBinding: webOwner}, req.PermissionMode, th.ID)
			if err != nil {
				return res, true, err
			}
		}
		answer, err := checkNow(ctx, h, mid, ordersCommit(req.Prompt))
		if err != nil {
			return res, true, err
		}
		res, err = h.receipt(ctx, *req, mid, answer)
		return res, true, err
	}
	goal, err := openGoal(ctx, h, th.MissionID)
	if err != nil || goal.ID == "" {
		return res, false, err
	}
	c, err := h.store.Control(ctx, goal.ID)
	if err != nil || !asksOwner(h, c, th.ID) {
		return res, false, err
	}
	switch {
	case busy && (c.Phase == "working" || c.Phase == "repairing"):
		hearsOwner(&c, h.now())
		if _, err = h.store.ChangeControl(ctx, goal.ID, store.ControlChange{State: c, Now: h.now()}); err == nil {
			h.publishControl(goal.ID)
		}
	case !busy && c.WaitID != "" && c.CWD != "" && (c.Node != last.NodeID || c.CWD != last.CWD):
		// The wake would have gone on in the project, so the answer does too.
		if same := asBefore(ctx, h, *req, last); same.NodeName == "" && same.CWD == "" {
			*req = same
			req.NodeName, req.CWD = string(c.Node), c.CWD
		}
	}
	if err == nil && !busy && len(req.Nodes) == 0 && awaits(ctx, h, store.Followup{ThreadID: th.ID, Request: pack(*req)}) != "" {
		res, err = keepWords(ctx, h, *req, last, nil, false, nil) // only that device can act on the answer
		return res, true, err
	}
	return res, false, err
}

// answerKept tells what an answer waits for that the owner has given already.
// What it goes to is left as it was until then, so he can take it back.
func answerKept(ctx context.Context, h *Hub, c store.MissionControl) string {
	if c.Thread == "" || !asksOwner(h, c, c.Thread) && !allDone(c) {
		return ""
	}
	waiting, _ := h.store.Followups(ctx, c.Thread)
	i := slices.IndexFunc(waiting, func(f store.Followup) bool {
		return f.Status == store.FollowupHeld && !byOthers(ctx, h, unpack(f))
	})
	if i < 0 {
		return ""
	}
	return awaits(ctx, h, waiting[i])
}

type ownerRequestArgs struct {
	Parts       []parallelQuestion `json:"parts"`
	Action      string             `json:"action"`
	Goal        string             `json:"goal"`
	Milestones  []string           `json:"milestones"`
	Name        string             `json:"name"`
	Assistant   string             `json:"assistant"`
	Preferences []string           `json:"preferences"`
	Replaces    []string           `json:"replaces"`
	Until       string             `json:"until"`
	Seconds     int64              `json:"seconds"`
	At          string             `json:"at"`
	Commit      string             `json:"commit"`
	Branch      string             `json:"branch"`
	Directory   string             `json:"directory"`
	Mission     domain.MissionID   `json:"mission_id"`
	Thread      domain.ThreadID    `json:"thread_id"`
	Confirmed   bool               `json:"confirmed"`
	Generation  string             `json:"generation"`
	Released    bool               `json:"released"`
	Then        string             `json:"then"`
	AnswerOnly  bool               `json:"answer_only"`
	InCopy      *bool              `json:"in_copy"`
	Times       int                `json:"times"`
	Everything  bool               `json:"everything"`
	Hold        bool               `json:"hold"`

	What       string           `json:"what"`
	Cron       string           `json:"cron"`
	Zone       string           `json:"zone"`
	Today      string           `json:"today"`
	NewsOnly   bool             `json:"news_only"`
	ThisDevice bool             `json:"this_device"`
	Schedule   domain.TriggerID `json:"schedule_id"`
}

type ownerCall struct {
	h    *Hub
	sess domain.Session
	th   domain.Thread
	turn store.SpokenTurn
	q    ownerRequestArgs
	nth  int                   // which time this is of something repeated
	tier domain.PermissionMode // what a turn may do that is put off again, if not as much as this one
	goOn string                // nothing had to be registered, and what the model does instead
	own  bool                  // Alex has begun the turn by itself, see forGoal

	waitNote string // renewal rules for the registered wait
}

var errNotOwner = say.Errorf("只有本人当面说的话才能让 Alex 做这件事。这一轮不是由本人的话开启的，请如实说明没有执行。")

func ownerRequest(ctx context.Context, h *Hub, sess domain.Session, th domain.Thread, raw json.RawMessage) (any, error) {
	if wrapOnly(raw) {
		return registerWrap(ctx, h, th, sess, "", raw)
	}
	c := ownerCall{h: h, sess: sess, th: th}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c.q); err != nil {
		return nil, say.Errorf("参数不对：%w", err)
	}
	act := map[string]func(context.Context) (store.OwnerRequest, error){
		"parallel": c.parallel, "goal": c.goal, "pause_goal": c.pauseGoal, "later": c.later, "check": c.check, "recheck": c.recheck, "put_back": c.putBack, "work_in_copy": c.workInCopy, "confirm_done": c.confirmDone, "wait": c.wait, "extend_wait": c.extendWait, "cancel_wait": c.cancelWait, "drop": c.dropWork,
		"take_over": c.takeOver, "create_project": c.createProject, updateProfile: c.updateProfile, "refresh_profile": c.refreshProfile,
		"schedule": c.schedule, "cancel_schedule": c.cancelSchedule, tellWhenDone: c.tellDone,
	}[c.q.Action]
	if act == nil && c.q.Action != listSchedules {
		return nil, say.Errorf("没有「%s」这个动作", plainLabel(c.q.Action, 40))
	}
	live := sess.Status.UnderWay()
	if !live || !h.localProfileAllowed(ctx, th) {
		return nil, errNotOwner
	}
	var err error
	if c.turn, err = h.store.SpokenTurn(ctx, sess.ID); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	claim := c.claim()
	if c.turn.Entry == "" && slices.Contains(duringGoal, c.q.Action) {
		if turn, yes := forGoal(ctx, h, th.ID, c.turn); yes {
			c.turn, c.own, claim = turn, true, claim+"."+turn.Command
		}
	}
	again := c.turn.Entry == ""
	if again {
		turn, due, ok := ownWake(ctx, h, c.turn)
		if !ok || c.q.Action != "wait" || formerAccounts(ctx, h, turn) {
			return nil, errNotOwner
		}
		c.turn, claim = turn, "wait."+turn.Command
		switch {
		case due.Kind == "time" && c.q.Until == "time":
			c.sess.PermissionMode = asLeft(ctx, h, sess)
			act = func(ctx context.Context) (store.OwnerRequest, error) { return c.renew(ctx, due) }
		case due.releaseWait():
			if err := c.checkReleaseRenewal(ctx, due); err != nil {
				return nil, err
			}
			act = func(ctx context.Context) (store.OwnerRequest, error) { return c.renewRelease(ctx, due) }
		default:
			return nil, errNotOwner
		}
	} else {
		c.sess.PermissionMode = asLeft(ctx, h, sess)
		if formerAccounts(ctx, h, c.turn) || c.sess.PermissionMode == domain.PermPlan {
			return nil, errNotOwner
		}
	}
	if act == nil {
		return schedules(ctx, h)
	}
	goal, err := openGoal(ctx, h, th.MissionID)
	if err != nil {
		return nil, err
	}
	c.th.MissionID = goal.ID
	// From here on it no longer matters whether the turn is stopped or the
	// device goes away. What was begun is finished and recorded.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	done, err := h.store.ClaimOwnerRequest(ctx, c.turn.Message, claim)
	if errors.Is(err, store.ErrOwnerRequestDone) && c.turnedOff(ctx, done) {
		err = h.store.ReclaimOwnerRequest(ctx, c.turn.Message, claim, done.Schedule)
	}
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
	if c.goOn != "" { // so the same sentence can still have something registered
		if err = h.store.ReleaseOwnerRequest(ctx, c.turn.Message, claim); err == nil {
			err = tellOwner(ctx, h, sess, th, done)
		}
		return ownerRequestResult{OwnerRequest: done, Note: c.goOn}, err
	}
	repeatTime := again && c.q.Until == "time"
	if !repeatTime && done.Wait != "" && done.Receipt != "" {
		done.ReceiptID = domain.MessageID(domain.NewID("msg"))
	}
	if err = h.store.FinishOwnerRequest(ctx, c.turn.Message, claim, done); err != nil {
		return nil, err
	}
	if done.Wait != "" {
		if err = h.store.RecordWrap(ctx, th.ID, c.turn, nil); err != nil {
			return nil, err
		}
	}
	if repeatTime { // only a time reminder repeats the same instructions
		return ownerRequestResult{OwnerRequest: done, Note: "下一次已经登记好，不用跟本人说。"}, nil
	}
	if err = tellOwner(ctx, h, sess, th, done); err != nil {
		return nil, err
	}
	if again {
		return ownerRequestResult{OwnerRequest: done, Note: "同一批上线的下一项已登记，Alex 已向本人显示回执。请报告本次结果，然后结束这一轮。" + c.waitNote}, nil
	}
	if c.q.Action == "parallel" {
		return ownerRequestResult{OwnerRequest: done, Note: "已登记核查。简短说明分工后就结束当前轮次，释放槽位。不要等待或轮询。各分支返回后 Alex 将自动回到这条对话，请届时综合回答。"}, nil
	}
	if done.Receipt == "" {
		return ownerRequestResult{OwnerRequest: done, Note: onceItIsOver(c.q.Action)}, nil
	}
	note := "Alex 已把这条回执显示给本人，他看得到，所以不要把这件事再说一遍。他这句话里没有别的要答，回答就只写「好的。」。"
	if c.q.Action == "goal" && done.Mission != "" {
		if _, revs, err := h.store.GetMission(ctx, done.Mission); err == nil && len(revs) > 0 {
			if rev := revs[len(revs)-1]; rev.AuthorID != alexAuthor {
				note += milestoneInstruction(rev.Milestones)
			}
		}
	}
	if done.Wait != "" {
		note += "登记的只有这一件，到时候由 Alex 叫你。他这句话里别的事照常做完，然后结束这一轮，不要在这里等。"
	}
	return ownerRequestResult{OwnerRequest: done, Note: note + c.waitNote + whatFollows(c.q.Action)}, nil
}

// onceItIsOver tells the model what Alex does when the turn has ended.
func onceItIsOver(action string) string {
	if action == "work_in_copy" {
		return switchToCopy
	}
	if action == "put_back" {
		return "已记下，还没有放。这一轮结束时由 Alex 放回本人的目录并告诉本人放了哪些；那里还有别的对话没做完的话，等它做完就放。他改主意说先不放，用 cancel_wait。不要自己动本人的目录，也不要说已经放回去了。本人这句话里别的事照常做完。"
	}
	if action == "check" {
		return "已记下。放回本人的目录以后由 Alex 检查，通过就提交，结果会告诉本人。提交说明由 Alex 照本人的话和这个项目以前的写法来写。不用再登记别的，也不要说已经提交了。"
	}
	return "已记下，还没有关。这一轮结束时由 Alex 来关并告诉本人。这一轮里改过文件的话，先检查提交，再请本人确认。不要说已经关了。"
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
	if c.q.Action == "work_in_copy" {
		out.Note = switchToCopy
		if c.sess.WorktreePath != "" {
			out.Note = alreadyInCopy
		}
	}
	if done.Wait != "" {
		if control, err := c.h.store.Control(ctx, done.Mission); err != nil || control.WaitID != done.Wait {
			out.Note += "当时登记的等待已经结束、取消或改过，用 alex_mission_status 看现状。"
		} else if q, err := waitSpec(ctx, c.h, done.Wait); err == nil && q.releaseWait() {
			out.Note = "这一轮已登记过等待，没有再登记。请核对回执中的提交。" + q.releaseRenewalNote()
		} else {
			out.Note = "这句话已经登记过一件在等的事。要是这是第二件，它没有登记上：" + oneWait
		}
	}
	if tr, err := c.h.store.GetTrigger(ctx, done.Schedule); done.Schedule != "" && err == nil && !tr.Enabled && hasRun(c.h, tr) {
		out.Note += "那个定时的时间已经过了，不会再到点。"
	}
	return out
}

// tellOwner shows what was done where the owner is looking, in Alex's own words
// rather than in the model's.
func tellOwner(ctx context.Context, h *Hub, sess domain.Session, th domain.Thread, done store.OwnerRequest) error {
	if done.Receipt == "" {
		return nil
	}
	if _, err := h.store.AppendMessage(ctx, domain.Message{ID: done.ReceiptID, ChatID: th.ChatID, ThreadID: th.ID, SessionID: sess.ID,
		SenderType: "system", SenderID: receiptSender, Direction: "internal", Content: done.Receipt}); err != nil {
		return err
	}
	h.feishuLive.addReceipt(sess.ID, withAddress(h, done.Receipt))
	h.bus.Publish("mission.updated", map[string]any{"mission_id": done.Mission, "thread_id": th.ID})
	return nil
}

// pageLinks are those Alex writes to its own pages, which need no address there.
var pageLinks = regexp.MustCompile(`\[([^\]\n]*)\]\((/(?:c|missions|projects|automations|progress)(?:[/?][^)\s]*)?)\)`)

// withAddress gives them one for whoever reads them in Feishu.
func withAddress(h *Hub, text string) string {
	base := strings.TrimRight(webBase(h), "/")
	if base == "" {
		return pageLinks.ReplaceAllString(text, "$1")
	}
	return pageLinks.ReplaceAllString(text, "[$1]("+base+"$2)")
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

// nobodySaid tells whether a goal made here is in its project only because nobody said
// where: there is no directory, or the goal of this conversation came to it that way.
func (c *ownerCall) nobodySaid(ctx context.Context) (bool, error) {
	if c.th.MissionID != "" {
		all, err := c.h.store.InDefaultProject(ctx)
		return all[c.th.MissionID], err
	}
	return !slices.ContainsFunc(append([]string{c.sess.CWD}, c.sess.ScopeRoots...), filepath.IsAbs), nil
}

// milestones are what shows that it is done: what the owner has named, or else what the
// model makes of his words. He is shown them either way, and can say that they are wrong.
func (c *ownerCall) milestones() []string {
	var out []string
	for _, m := range c.q.Milestones {
		if m = strings.TrimSpace(m); m != "" && len(out) < 12 {
			out = append(out, shorten(m, 300))
		}
	}
	return out
}

// adopt makes the running turn the mission's own work. The project it is
// observed for was stamped before there was a mission, so it is stamped anew,
// unless the stamp had gone stale already.
func (c *ownerCall) adopt(ctx context.Context, mid domain.MissionID, current bool) error {
	scope := c.turn.Scope
	if current && scope != "" {
		now, err := c.stamp(ctx, mid)
		if err != nil {
			return err
		}
		scope = cmp.Or(now, scope)
	}
	if err := c.h.store.LinkRunningTurn(ctx, mid, c.th.ID, c.turn.Command, scope); err != nil {
		return err
	}
	c.th.MissionID = mid
	return nil
}

// stamp is what the project of the running turn is stamped with for a goal as it stands,
// or nothing if Alex does not look after that project any more.
func (c *ownerCall) stamp(ctx context.Context, mid domain.MissionID) (string, error) {
	all, err := c.h.store.HostedProjects(ctx)
	for _, p := range all {
		if p.ID == c.turn.ProjectID {
			return c.h.projectScope(ctx, p, mid), nil
		}
	}
	return "", err
}

func (c *ownerCall) stampIsCurrent(ctx context.Context) bool {
	if c.turn.Scope == "" {
		return true
	}
	now, err := c.stamp(ctx, c.th.MissionID)
	return err == nil && c.turn.Scope == now
}

func (c *ownerCall) goal(ctx context.Context) (store.OwnerRequest, error) {
	var none store.OwnerRequest
	h, goal, current := c.h, strings.TrimSpace(c.q.Goal), c.stampIsCurrent(ctx)
	if goal == "" && c.th.MissionID == "" || len(goal) > longestGoal {
		return none, say.Errorf("请用 goal 写明要做到什么")
	}
	project, _, err := c.project(ctx, false)
	if err != nil {
		return none, err
	}
	if c.th.MissionID == "" && c.q.Mission != "" {
		return c.joinMission(ctx, current)
	}
	milestones, still := c.milestones(), ""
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
		title, made := m.Title, revs[len(revs)-1]
		switch putOff := onlyPutOff(ctx, h, control, m.ID, made.Goal); {
		case goal == "" && (putOff || say.Is(m.Ledger.Objective, projectSetupGoal) || made.AuthorID == alexAuthor):
			return none, say.Errorf("请用 goal 写明要做到什么")
		case putOff:
			title = shorten(goal, 48)
		case say.Is(m.Ledger.Objective, projectSetupGoal):
		case made.AuthorID == alexAuthor: // it opened that itself for one change, and this is what the owner wants
			if _, err := h.store.ClaimMission(ctx, m.ID, shorten(goal, 48), goal, milestones, say.T("本人定下目标，之前那处改动算在里面")); err != nil {
				return none, err
			}
			return c.taken(ctx, goal, milestones, current, "")
		default:
			if err := c.setIn(ctx, m.ID); err != nil {
				return none, err
			}
			if err := moreThanAReminder(ctx, h, m.ID); err != nil {
				return none, err
			}
			// Only he changes what it is measured by. A round by itself just fills in what is missing.
			if len(milestones) > 0 && !slices.Equal(milestones, made.Milestones) && (len(made.Milestones) == 0 || !c.own) {
				if err = h.store.SetGoal(ctx, m.ID, "", made.Goal, milestones, say.T("列出完成标准"), waits != ""); err != nil {
					return none, err
				}
				if err = c.standsAnew(ctx, m.ID, current); err != nil {
					return none, err
				}
				return store.OwnerRequest{Mission: m.ID, Receipt: say.T("「%s」的完成标准：%s。%s不对就直接说，或者到%s改。", plainLabel(m.Title, 48), numbered(milestones), c.resumeGoal(ctx, m.ID), missionLink(m.ID))}, nil
			}
			return store.OwnerRequest{Mission: m.ID, Receipt: say.T("这条对话已经在推进事项「%s」，继续按它的目标做。%s查看或调整在%s。", plainLabel(m.Title, 48), c.resumeGoal(ctx, m.ID), missionLink(m.ID))}, nil
		}
		if err = h.store.SetGoal(ctx, m.ID, title, goal, milestones, say.T("本人定下目标"), waits != ""); err != nil {
			return none, err
		}
		if waits != "" {
			still = stillComes(ctx, h, waits)
		}
	} else {
		m, err := h.store.CreateRunningMission(ctx, domain.Mission{AgentID: c.th.AgentID, Title: shorten(goal, 48)}, goal, milestones, theOwner, project.ID, false, c.th.ID)
		if err != nil {
			return none, err
		}
		c.th.MissionID = m.ID
	}
	return c.taken(ctx, goal, milestones, current, still)
}

// later writes down what he wants done another time, as the page does for a goal that he
// adds there. It is a goal of its own even where this conversation has one, and nobody
// begins with it until he says so.
func (c *ownerCall) later(ctx context.Context) (store.OwnerRequest, error) {
	var none store.OwnerRequest
	goal := strings.TrimSpace(c.q.Goal)
	if goal == "" || len(goal) > 6000 {
		return none, say.Errorf("请用 goal 写明要做到什么")
	}
	project, hosted, err := c.project(ctx, true)
	if err != nil {
		return none, err
	}
	var at store.ProjectFolder
	var where []string
	if dir := c.sess.CWD; !hosted && filepath.IsAbs(dir) {
		var leads bool
		if project.ID, leads, err = projectAt(ctx, c.h, c.sess.NodeID, dir); err != nil {
			return none, err
		}
		if !leads { // nothing else tells later which directory he meant
			at = store.ProjectFolder{NodeID: c.sess.NodeID, Path: dir}
			where = []string{say.T("在设备 %s 的目录 %s 里做", nameOfDevice(ctx, c.h, at.NodeID), dir)}
		}
	}
	nobodySaid, err := c.nobodySaid(ctx)
	if err != nil {
		return none, err
	}
	m, rev, err := c.h.store.CreateMissionAt(ctx, domain.Mission{AgentID: c.th.AgentID, Title: shorten(goal, 48)}, goal, where, c.milestones(), project.ID, hosted && nobodySaid, at)
	if err != nil {
		return none, err
	}
	c.h.bus.Publish("mission.updated", map[string]any{"mission_id": m.ID, "revision_no": rev.RevisionNo})
	return store.OwnerRequest{Mission: m.ID, Receipt: say.T("记下了，还没开工：「%s」。要开始时说一声，或者打开%s。", plainLabel(m.Title, 48), missionLink(m.ID))}, nil
}

// projectAt is the project a directory belongs to, hosted or not, and whether work for
// it is done there without anybody saying so. It is not if there is more than one
// repository to choose from.
func projectAt(ctx context.Context, h *Hub, node domain.NodeID, dir string) (id string, leads bool, err error) {
	projects, err := h.store.ListProjects(ctx)
	at, found := store.MatchProject(dirsOf(ctx, h, projects), node, []string{dir})
	if !found {
		return "", false, err
	}
	p := projects[slices.IndexFunc(projects, func(p store.Project) bool { return p.ID == at.ID })]
	one := p.Folders[0]
	return p.ID, !slices.ContainsFunc(p.Folders[1:], func(f store.ProjectFolder) bool { return f.RepositoryID == "" || f.RepositoryID != one.RepositoryID }), nil
}

// taken has the running turn work for the goal of its conversation from now on.
// still is what was put off there before and comes all the same.
func (c *ownerCall) taken(ctx context.Context, goal string, milestones []string, current bool, still string) (store.OwnerRequest, error) {
	mid := c.th.MissionID
	if err := c.adopt(ctx, mid, current); err != nil {
		return store.OwnerRequest{}, err
	}
	c.h.trackMissionTurn(ctx, c.th, c.sess)
	if err := c.setIn(ctx, mid); err != nil {
		return store.OwnerRequest{}, err
	}
	goesOn := c.resumeGoal(ctx, mid)
	receipt := say.T("已接手目标「%s」。%s是否做完由你确认。进度记在%s，可以在那里修改或归档。", inFull(goal), goesOn, missionLink(mid))
	if len(milestones) > 0 {
		receipt = say.T("已接手目标「%s」。完成标准是：%s。%s进度记在%s，可以在那里修改或归档。", inFull(goal), inFull(strings.Join(milestones, say.T("；"))), goesOn, missionLink(mid))
	}
	return store.OwnerRequest{Mission: mid, Receipt: andThen(receipt, still)}, nil
}

// resumeGoal has the goal seen through from this turn on, unless he only wants it set, and says so.
func (c *ownerCall) resumeGoal(ctx context.Context, mid domain.MissionID) string {
	if c.q.Hold {
		pausePursuit(ctx, c.h, mid, say.T("你说先不开工。"))
		return say.T("先不开工，要开始时说一声。")
	}
	if !c.own && !beginPursuit(ctx, c.h, aim{Mission: mid, Thread: c.th.ID, Word: c.turn.Message, Tier: c.sess.PermissionMode, Proved: c.turn.Proved}) {
		return ""
	}
	return say.T("Alex 会一轮轮推到做完，或者要你定的时候。中途可以随时补话，说「停下」才停。")
}

// pauseGoal keeps it from being gone on with by itself. It stays as it is.
func (c *ownerCall) pauseGoal(ctx context.Context) (store.OwnerRequest, error) {
	if !pausePursuit(ctx, c.h, c.th.MissionID, say.T("你说先不推了。")) {
		return store.OwnerRequest{}, say.Errorf("这条对话没有正在自动推进的目标。是别的在等的事，用 cancel_wait")
	}
	return store.OwnerRequest{Mission: c.th.MissionID, Receipt: say.T("目标先不推了，做过的都留着。要接着推，说一声，或者点「继续」。")}, nil
}

// standsAnew has the running turn work for the goal as it reads now.
func (c *ownerCall) standsAnew(ctx context.Context, mid domain.MissionID, current bool) error {
	if current && c.turn.Scope != "" {
		stamp, err := c.stamp(ctx, mid)
		if err == nil && stamp != "" {
			err = c.h.store.StampTurn(ctx, c.turn, stamp)
		}
		if err != nil {
			return err
		}
	}
	c.h.trackMissionTurn(ctx, c.th, c.sess)
	return c.setIn(ctx, mid)
}

func numbered(names []string) string {
	var out []string
	for i, name := range names {
		out = append(out, fmt.Sprintf("%d. %s", i+1, strings.TrimRight(inOneLine(name), "。；;")))
	}
	return inFull(strings.Join(out, say.T("；")))
}

// setIn keeps the least tier a goal was set in, or told once more to go on with.
// What Alex does for it by itself has no more than that, see stepTier.
func (c *ownerCall) setIn(ctx context.Context, mid domain.MissionID) error {
	control, err := c.h.store.Control(ctx, mid)
	if err != nil {
		return err
	}
	control.Permission = least(control.Permission, c.sess.PermissionMode)
	_, err = c.h.store.ChangeControl(ctx, mid, store.ControlChange{State: control, Now: c.h.now()})
	return err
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
	if controlHeld(c.h, control) || control.Job != nil || control.Uncommitted.Open() {
		return none, say.Errorf("事项「%s」正在等条件、等本人答复或核对交付，请在它的原对话里处理", plainLabel(m.Title, 48))
	}
	if err := c.adopt(ctx, m.ID, current); err != nil {
		return none, err
	}
	c.h.trackMissionTurn(ctx, c.th, c.sess)
	if err := c.setIn(ctx, m.ID); err != nil {
		return none, err
	}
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

func (c *ownerCall) condition(ctx context.Context, p store.HostedProject) (waitRequest, error) {
	q := waitRequest{Instruction: strings.TrimSpace(c.q.Then), AnswerOnly: c.q.AnswerOnly, Thread: c.th.ID, Permission: cmp.Or(c.tier, c.sess.PermissionMode), Proved: c.turn.Proved,
		InCopy: c.q.InCopy != nil && *c.q.InCopy || choseCopy(ctx, c.h, c.th.ID), Entry: c.turn.Entry}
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
		q.Kind, q.Commit = "git", c.q.Commit
		q.Branch = commitBranch(c.q.Branch, p.Branch)
		if q.Branch == "" {
			return q, say.Errorf("请用 branch 写明提交要进哪个分支")
		}
		if err := findCommit(ctx, c.h, &q, c.sess, c.q.Directory, p); err != nil {
			return q, say.Errorf("没有登记：%w。提交在别的目录里做的话，用 directory 写明那个目录", err)
		}
	case "release":
		q.Kind, q.Commit = waitRelease, strings.TrimSpace(c.q.Commit)
	case "ci":
		if q.Kind, q.Check = "check", cmp.Or(p.CIProbe, protocol.CheckCI); q.Check != protocol.CheckCI {
			break
		}
		q.Commit = c.q.Commit
		if err := findCI(ctx, c.h, &q, c.sess, p); err != nil {
			return q, say.Errorf("没有登记：%w", err)
		}
	case "mission", "conversation":
		q.Kind, q.Mission, q.Early, q.Released = "mission", c.q.Mission, !c.q.Confirmed, c.q.Released
		if c.q.Thread != "" && (q.Mission == "" || c.q.Until == "conversation") {
			th, err := c.h.store.GetThread(ctx, c.q.Thread)
			if err != nil {
				return q, errNoWork
			}
			goal, err := openGoal(ctx, c.h, th.MissionID)
			if err != nil {
				return q, err
			}
			if q.Mission = goal.ID; q.Early && !q.Released {
				q.Kind, q.After, q.Mission, q.Early = waitThread, th.ID, "", false
			} else if goal.ID == "" {
				w, err := workOf(ctx, c.h, waitRequest{Kind: waitThread, After: th.ID})
				switch {
				case err != nil:
					return q, err
				case w.his: // that goal is closed, and nothing was said there since
					q.Mission = th.MissionID
				case c.q.Confirmed:
					return q, nothingToConfirm(w.title)
				default:
					return q, say.Errorf("没有登记：《%s》没有定目标，看不出部署了没有。等部署好以后在这条对话里说一声，就开始", w.title)
				}
			}
		} else if q.Mission == "" {
			return q, say.Errorf("请用 mission_id 或 thread_id 写明等哪一件，编号可以用 alex_mission_status 或 alex_thread_list 查")
		}
		if c.q.Confirmed {
			return q, isHisToConfirm(ctx, c.h, q.Mission)
		}
	default:
		return q, say.Errorf("until 只能是 time、commit、release、ci、mission 或 conversation")
	}
	return q, nil
}

// oneWait is for the model. A mission waits for one thing, and so does the
// conversation it has.
var oneWait = say.Later("一条对话一次只能等一件。原来那件照常，不要为了这件去取消它，也不要跟本人说这件已经登记好。这件要是到某个时刻才做或者才提醒，改用 schedule 定，它不占这条对话；要等的是提交、CI、别的事项或对话，就如实告诉他这件没登记上，两件都要的话，请他在新对话里再说这一件（飞书里发 /new 加上要说的话）。他要是其实想改原来那件的时间，用 extend_wait。")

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
	q, err := c.condition(ctx, project)
	if err != nil {
		return none, err
	}
	if done, now, err := c.beginsNow(ctx, q); now || err != nil {
		return done, err
	}
	made := ""
	if c.th.MissionID == "" {
		// A mission cannot be deleted, so refuse a bad condition before making one.
		if _, _, err := waitTerms(ctx, c.h, domain.Mission{AgentID: c.th.AgentID}, &q, project, hosted); err != nil {
			return none, err
		}
		goal, milestones := cmp.Or(strings.TrimSpace(c.q.Goal), q.Instruction), c.milestones()
		if q.made = true; reminder {
			goal, milestones = q.Instruction, nil
		}
		title := cmp.Or(titleFrom(c.turn.Text), titleFrom(goal)) // the conversation is called that too, see progress
		if named, err := c.h.store.NamedAfter(ctx, c.th.ID, c.turn.Message); err != nil {
			return none, err
		} else if named || c.turn.Picked { // it has its own name for those words by now, or they only name a way to go on
			th, err := c.h.store.GetThread(ctx, c.th.ID)
			if err != nil {
				return none, err
			}
			title = cmp.Or(th.Title, title)
		}
		author := theOwner
		if q.forWork() && goal == q.Instruction && len(milestones) == 0 { // it only has to wait for its turn, and ends like what he asks for right away
			author = alexAuthor
		}
		nobodySaid, err := c.nobodySaid(ctx)
		if err != nil {
			return none, err
		}
		m, err := c.h.store.CreateRunningMission(ctx, domain.Mission{AgentID: c.th.AgentID, Title: title}, goal, milestones, author, project.ID, hosted && nobodySaid, c.th.ID)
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
	c.waitNote = q.releaseRenewalNote()
	control, err := c.h.store.Control(ctx, c.th.MissionID)
	if err != nil {
		return store.OwnerRequest{}, err
	}
	if q.InCopy && !q.AnswerOnly {
		receipt += "\n\n" + say.T("改动会留在副本里，等你看过再放回你的目录。")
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
		if control, err = callOffDue(ctx, c.h, c.th.MissionID, control); err != nil {
			return
		}
	}
	if err == nil {
		err = json.Unmarshal([]byte(tr.ScheduleExpr), &q)
		q.Instruction, q.Thread = tr.Prompt, c.th.ID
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
	var until time.Time
	if !q.early() || c.q.At != "" || c.q.Seconds != 0 { // other work is waited for until it is done
		if until, err = c.moment(); err != nil {
			return none, err
		}
	}
	if control.WaitID != "" && until.IsZero() { // it begins by itself
		return c.waiting(ctx, say.T("还在等：%s。", tr.Name), q)
	}
	if control.WaitID == "" {
		if done, now, err := c.beginsNow(ctx, q); now || err != nil {
			return done, err
		}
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
	q.replaces, q.extended, q.Permission = control.WaitID, true, least(q.Permission, c.sess.PermissionMode)
	q.Proved = q.Proved && c.turn.Proved
	receipt, err := c.h.registerWait(ctx, c.th.MissionID, q)
	if err != nil {
		return none, err
	}
	return c.waiting(ctx, receipt, q)
}

func (c *ownerCall) cancelWait(ctx context.Context) (store.OwnerRequest, error) {
	if done, meant, err := cancelsHandover(ctx, c); meant || err != nil {
		return done, err
	}
	return c.callsOff(ctx)
}

func (c *ownerCall) callsOff(ctx context.Context) (store.OwnerRequest, error) {
	control, tr, q, err := c.lastCondition(ctx)
	if err != nil || control.WaitID == "" {
		if done, meant, e := c.leavesCopy(ctx); meant || e != nil {
			return done, e
		}
	}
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

// dropWork is that he does not want any more what waits here for its time or turn, or broke off
// once that had come. What comes after it does not wait for it then. A goal of his stays open.
func (c *ownerCall) dropWork(ctx context.Context) (store.OwnerRequest, error) {
	if done, meant, err := cancelsHandover(ctx, c); meant || err != nil {
		return done, err
	}
	if done, meant, err := c.dropsHalf(ctx); meant || err != nil {
		return done, err
	}
	done, err := c.callsOff(ctx)
	if err != nil && !errors.Is(err, store.ErrNothingWaits) { // it may have begun, and he has stopped it
		return done, err
	}
	control, e := c.h.store.Control(ctx, c.th.MissionID)
	if e != nil {
		return done, e
	}
	if err != nil { // only what he has stopped himself is still his to drop, all else is done
		if stopped, e := c.h.store.StoppedInItsTurn(ctx, c.th.MissionID, c.th.ID, c.turn.Command); e != nil || !stopped {
			return done, cmp.Or(e, err)
		}
		if control.Uncommitted.Open() {
			return done, notCommitted(control)
		}
		if control.Reached != nil || control.Job != nil || len(control.Evidence) > 0 { // he has had it committed since
			return done, err
		}
	}
	if !control.PutOff || control.Reminder || control.WaitID != "" || control.Uncommitted.Open() {
		return done, err
	}
	if only, e := c.onlyForThis(ctx, control); e != nil || !only {
		return done, cmp.Or(e, err)
	}
	control.Asked, control.AskAt = false, time.Time{}
	return c.dropped(ctx, control, say.T("这件不做了。"))
}

// onlyForThis tells whether there is nothing more to the goal here than what he drops.
func (c *ownerCall) onlyForThis(ctx context.Context, control store.MissionControl) (bool, error) {
	_, revs, err := c.h.store.GetMission(ctx, c.th.MissionID)
	if err != nil || len(revs) == 0 {
		return false, err
	}
	last := revs[len(revs)-1]
	return last.AuthorID == alexAuthor || onlyPutOff(ctx, c.h, control, c.th.MissionID, last.Goal), nil
}

func (c *ownerCall) dropped(ctx context.Context, control store.MissionControl, receipt string) (done store.OwnerRequest, err error) {
	control.HalfDone = store.HalfDone{}
	if control.Dropped, err = c.onlyForThis(ctx, control); err != nil {
		return done, err
	}
	if _, err = c.h.store.ChangeControl(ctx, c.th.MissionID, store.ControlChange{State: control, Now: c.h.now()}); err != nil {
		return done, err
	}
	staysInCopy(ctx, c.h, c.th.ID)
	return store.OwnerRequest{Mission: c.th.MissionID, Receipt: receipt}, nil
}

func notCommitted(c store.MissionControl) error {
	return say.Errorf("它改了一半的文件还没有提交：%s。本人不要的话，先把它改的这些改回去；要留着，请他回「检查并提交」", c.Uncommitted.What())
}

// dropsHalf does it with what broke off. Files that it has changed are his to decide on.
func (c *ownerCall) dropsHalf(ctx context.Context) (done store.OwnerRequest, meant bool, err error) {
	left := halfInLine(ctx, c.h, c.th.ID)
	if len(left.Half) == 0 {
		return done, false, nil
	}
	control, err := c.h.store.Control(ctx, c.th.MissionID)
	if err != nil || control.WaitID != "" {
		return done, false, err
	}
	if control.Uncommitted.Open() {
		return done, true, notCommitted(control)
	}
	what := c.th.Title
	if words := slices.DeleteFunc(whatHeAsked(ctx, c.h, left.Half), ordersOn); len(words) > 0 {
		what = words[0]
	}
	done, err = c.dropped(ctx, control, say.T("「%s」不做了。", plainLabel(what, 48)))
	return done, true, err
}

func (c *ownerCall) takeOver(ctx context.Context) (store.OwnerRequest, error) {
	msg, err := askedToTakeOver(ctx, c)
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
	at, err := c.projectDir(ctx, name)
	if err != nil {
		return none, err
	}
	project, err := saveWithNewDir(ctx, h, store.Project{Name: name}, at)
	if _, ok := errors.AsType[occupiedError](err); ok {
		return none, say.Errorf("项目没有建：%w（%s）。问本人是用它还是换个名字，要用它就把 directory 写成这个路径再调一次", err, at.Path)
	}
	if err != nil {
		return none, err
	}
	defer startFiling(ctx, h, project)
	first := domain.Mission{Title: say.T("%s · 启动", name), AgentID: c.th.AgentID}
	linked := say.T("它有自己的事项，这条对话仍留在原来的事项里。")
	if c.th.MissionID == "" {
		first, err = h.store.CreateRunningMission(ctx, first, say.T(projectSetupGoal), nil, theOwner, project, false, c.th.ID)
		linked = say.T("本次对话已关联。直接告诉我希望交付什么，后续工作会留在这个项目里。")
	} else {
		first, _, err = h.store.CreateLinkedMission(ctx, first, say.T(projectSetupGoal), nil, nil, "owner", project, "")
	}
	if err != nil {
		return none, err
	}
	h.bus.Publish("project.updated", map[string]any{"id": project})
	receipt := say.T("已创建项目 [%s](/projects/%s)，%s", name, project, linked)
	if at != nil {
		receipt += say.T("目录在 %s 的 %s。", nameOfDevice(ctx, h, at.NodeID), at.Path)
	}
	return store.OwnerRequest{Mission: first.ID, Project: project, Receipt: receipt}, nil
}

// projectDir is the directory a new project gets on the device of this conversation:
// "new" for one of its name in the usual place, or the one he named, which may be there.
func (c *ownerCall) projectDir(ctx context.Context, name string) (*newDir, error) {
	dir := strings.TrimSpace(c.q.Directory)
	if dir == "" {
		return nil, nil
	}
	at := &newDir{NodeID: c.sess.NodeID, Path: dir, Reuse: true}
	if dir != "new" {
		return at, nil
	}
	top, err := c.h.nodes.projectDir(ctx, at.NodeID, protocol.ProjectDirRequest{})
	if err != nil {
		return nil, err
	}
	if top.NewIn == "" {
		return nil, say.Errorf("这台设备上的 Alex 版本太旧，还不会建目录。先到设备页更新它，或者换一台")
	}
	name = strings.TrimLeft(strings.NewReplacer("/", "-", "\\", "-", ":", "-").Replace(name), ". ")
	at.Path, at.Reuse = filepath.Join(top.NewIn, cmp.Or(name, "project")), false
	return at, nil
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
		if len(revs) > 0 { // the whole of what the ledger may not have room for
			out["goal"], out["constraints"], out["criteria"] = revs[len(revs)-1].Goal, m.Ledger.Constraints, m.Ledger.Criteria
		}
		if state := goalState(ctx, h, mid); state != "" && mid == th.MissionID {
			out["state"] = state
		}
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
	p = withHandover(ctx, h, p)
	chat, err := h.store.GetChat(ctx, th.ChatID)
	out["report"] = summaryFor(ctx, h, p, err == nil && chat.Channel != "feishu")
	out["list"] = p.rows(40)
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
			} else if it.Thread != "" {
				row["thread_id"] = string(it.Thread)
			}
			list = append(list, row)
		}
	}
	return list
}
