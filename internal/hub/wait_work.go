package hub

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// One piece of work can begin once another is done: a conversation, whether it has a goal
// or not, or a goal. That is the same wait as for a commit or a time, and only what it
// looks at is different.

// waitThread is the kind of wait for a conversation.
const waitThread = "thread"

func (q waitRequest) forWork() bool { return q.Kind == waitThread || q.Kind == "mission" }

// early tells whether the owner's word on the first piece of work is not waited for. He has
// to say so where it is, and what was registered before 2026-12-26 never did.
func (q waitRequest) early() bool { return q.Kind == waitThread || q.Kind == "mission" && q.Early }

// workState is how far the first piece of work is.
type workState struct {
	title   string
	path    string // of its page
	thread  domain.ThreadID
	mission domain.MissionID // its open goal
	closed  bool             // the goal of this conversation is, which may have gone on since

	done    bool
	his     bool   // he has confirmed it
	goesOn  bool   // it is at work, or he has been asked there what comes next
	broke   bool   // it will not be done unless he has it go on
	gone    bool   // it will not be done at all
	dropped bool   // he does not want it any more, and what comes after it does not wait for it
	note    string // what he reads of it, if it is not simply at work or done
}

func (h *Hub) checkWork(ctx context.Context, q waitRequest) conditionStatus {
	w, err := workOf(ctx, h, q)
	if err != nil {
		return conditionStatus{note: say.T("暂时读不到要等的那一件")}
	}
	return conditionStatus{ready: w.done, note: w.note, ask: w.broke || w.gone, goesOn: w.goesOn, way: w.wayOn()}
}

func (w *workState) atWork()             { w.goesOn = true }
func (w *workState) asksHim(note string) { w.goesOn, w.note = true, note }
func (w *workState) breaks(note string)  { w.broke, w.note = true, note }
func (w *workState) stands(note string)  { w.note = note }

var errNoWork = say.Errorf("没有找到要等的那一件，先用 alex_thread_list 或 alex_mission_status 核对编号")

// copyLooked is how long a device may take to say what a turn left in its copy.
const copyLooked = 20 * time.Second

// workOf reads how far the work is that a wait is for. What counts is the latest turn: he
// may have said more there since, and what is still in line has to be done as well.
func workOf(ctx context.Context, h *Hub, q waitRequest) (w workState, err error) {
	var goal domain.Mission
	if q.Kind == waitThread {
		th, err := h.store.GetThread(ctx, q.After)
		if err != nil {
			return w, err
		}
		w.thread, w.title, w.path = th.ID, feishu.CleanThreadTitle(th.Title), "/c/"+string(th.ID)
		if w.gone, err = h.store.Archived(ctx, th.ID); err != nil {
			return w, err
		}
		if goal, err = openGoal(ctx, h, th.MissionID); err != nil {
			return w, err
		}
		if goal.ID == "" && th.MissionID != "" {
			m, revs, err := h.store.GetMission(ctx, th.MissionID)
			if err != nil {
				return w, err
			}
			if w.dropped, err = droppedByHim(ctx, h, m); err != nil {
				return w, err
			}
			w.closed = m.Status == domain.MissionCompleted || w.dropped
			w.his = m.Status == domain.MissionCompleted && len(revs) > 0 && revs[len(revs)-1].AuthorID != alexAuthor
		}
	} else {
		m, revs, err := h.store.GetMission(ctx, q.Mission)
		if err != nil {
			return w, err
		}
		goal, w.title, w.path = m, m.Title, "/missions/"+string(m.ID)
		if w.dropped, err = droppedByHim(ctx, h, m); err != nil {
			return w, err
		}
		w.gone, w.done = m.Status == domain.MissionArchived && !w.dropped, m.Status == domain.MissionCompleted || w.dropped
		w.his = w.done && len(revs) > 0 && revs[len(revs)-1].AuthorID != alexAuthor
	}
	w.title = cmp.Or(plainLabel(w.title, 60), say.T("没有名字的那条"))
	if w.gone {
		w.note = say.T("《%s》已经归档，不会再做完", w.title)
	}
	if w.gone || w.done {
		return w, nil
	}
	if goal.ID == "" {
		return w, w.lookAt(ctx, h)
	}
	w.mission = goal.ID
	if err = w.lookAtGoal(ctx, h, goal); err == nil && w.done && q.Released {
		if c, e := h.store.Control(ctx, goal.ID); e != nil || !c.VerifiedJob() || c.Job.Step != "release" {
			w.done, err = false, e
			w.asksHim(say.T("《%s》还没有部署", w.title))
		}
	}
	if err == nil && w.done && endsByItself(ctx, h, goal.ID) { // it is about to be closed, and he is not asked to confirm it
		w.mission = ""
	}
	return w, err
}

// droppedByHim tells whether that is why it was put away.
func droppedByHim(ctx context.Context, h *Hub, m domain.Mission) (bool, error) {
	if m.Status != domain.MissionArchived {
		return false, nil
	}
	c, err := h.store.Control(ctx, m.ID)
	return c.Dropped, err
}

func endsByItself(ctx context.Context, h *Hub, mid domain.MissionID) bool {
	_, revs, err := h.store.GetMission(ctx, mid)
	return err == nil && len(revs) > 0 && revs[len(revs)-1].AuthorID == alexAuthor
}

// lookAt judges a conversation by its latest turn.
func (w *workState) lookAt(ctx context.Context, h *Hub) error {
	his, dropped := w.his, w.dropped
	w.his, w.dropped = false, false // unless nothing was said there since
	th, err := h.store.GetThread(ctx, w.thread)
	if err != nil {
		return err
	}
	_, busy, err := underWay(ctx, h, w.thread)
	said, e := h.store.Followups(ctx, w.thread)
	asked, e2 := h.store.ChoicesIn(ctx, w.thread)
	_, checked, e3 := beingChecked(ctx, h, w.thread)
	_, held, e4 := heldIn(ctx, h, w.thread)
	turns, e5 := lastTurns(ctx, h, `t.id=?`, w.thread)
	quota, waits, e6 := limitWaitIn(ctx, h, w.thread)
	if err = cmp.Or(err, e, e2, e3, e4, e5, e6); err != nil {
		return err
	}
	if waits && !quota.Over { // whatever else is in line there comes after that
		w.asksHim(say.T("《%s》%s", w.title, quota.why(ctx, h)))
		return nil
	}
	inLine := slices.ContainsFunc(said, func(f store.Followup) bool { return f.Status != store.FollowupUnsent })
	switch state, where := whereAt(ctx, h, th); {
	case th.Status == "waiting_approval":
		w.asksHim(say.T("《%s》在等你批准", w.title))
		return nil
	case state == "in_terminal":
		w.stands(say.T("《%s》接到终端里了，交回来才接着算", w.title))
		return nil
	case state == "offline" && (busy || inLine):
		w.asksHim(say.T("《%s》没有进展：%s", w.title, where)) // it goes on by itself once the device is back
		return nil
	case busy || inLine || checked.Uncommitted.Open():
		w.atWork()
		return nil
	case len(turns) == 0:
		w.stands(say.T("《%s》还没有安排下一步", w.title))
		return nil
	}
	last := turns[0]
	if w.closed && last.settled { // however that turn ended
		w.his, w.dropped, w.done = his, dropped, true
		return nil
	}
	left := store.ChoiceState("") // how the last question of that turn ended
	for _, c := range asked {
		if c.State == store.ChoiceOpen || c.State == store.ChoicePicked && c.Request != "" {
			w.asksHim(say.T("《%s》在等你选一个做法", w.title))
			return nil
		}
		if c.Turn == last.turn {
			left = c.State
		}
	}
	switch left {
	case store.ChoiceDismissed:
		w.breaks(say.T("《%s》问你的问题先放着了，没做完", w.title))
		return nil
	case store.ChoiceStopped:
		w.breaks(say.T("《%s》被停下了，没做完", w.title))
		return nil
	case store.ChoiceClosed:
		w.breaks(say.T("《%s》问你的问题还没答，没做完", w.title))
		return nil
	}
	switch last.status {
	case "completed":
	case "interrupted":
		w.breaks(say.T("《%s》被停下了，没做完", w.title))
		return nil
	case "outcome_unknown":
		w.breaks(say.T("《%s》断开了，不知道做完没有", w.title))
		return nil
	case "failed", "paused_quota":
		if waits {
			last.limits = quota.Round - 1
		}
		why, _, _ := last.words()
		w.breaks(say.T("《%s》没做完：%s", w.title, why))
		return nil
	default:
		w.atWork()
		return nil
	}
	if held.Uncommitted.Open() {
		w.asksHim(say.T("《%s》的改动还没提交，在等你看", w.title))
		return nil
	}
	copies, err := h.store.CopiesOfThread(ctx, w.thread)
	if err != nil {
		return err
	}
	if len(copies) > 0 {
		if back, raw := backWordOf(ctx, h, w.thread); raw != "" && back.Waits {
			w.atWork()
			return nil
		}
		said, _ := h.placing.Load(lookedAfter(w.thread))
		if said != last.turn {
			if since := h.now().Sub(last.ended); since >= copyLooked || since < 0 {
				refreshCopy(ctx, h, th, last.turn)
				w.asksHim(say.T("《%s》的工作区还在核对", w.title))
			} else {
				w.atWork()
			}
			return nil
		}
		if left, there := leftInCopy(ctx, h, w.thread); there {
			for _, f := range left.all() {
				sess, ok := f.session(ctx, h, w.thread)
				if !ok {
					continue
				}
				if applyIssue(ctx, h, sess) != "" || !h.nodes.IsOnline(sess.NodeID) || !f.published(ctx, h, sess) {
					w.asksHim(say.T("《%s》的改动还在副本里，尚未核实交付", w.title))
					return nil
				}
			}
		}
	}
	w.done = true
	return nil
}

// lookAtGoal does so for a goal. It is done when nothing but the owner's word is missing.
func (w *workState) lookAtGoal(ctx context.Context, h *Hub, m domain.Mission) error {
	c, err := h.store.Control(ctx, m.ID)
	box, e := h.store.MissionMailboxProgress(ctx, m)
	busy, e2 := h.store.MissionBusy(ctx, m.ID)
	if err = cmp.Or(err, e, e2); err != nil {
		return err
	}
	last, current := box.Latest, cmp.Or(box.Running, box.Queued, box.Latest)
	if w.thread = cmp.Or(w.thread, c.Thread); w.thread == "" && current != nil {
		w.thread = current.ThreadID
	}
	switch goal := pursuitNow(ctx, h, m); {
	case goal == nil || goal.State == goalMet:
	case goal.active() && !goal.His:
		w.atWork()
		return nil
	default:
		w.asksHim(say.T("《%s》：%s", w.title, goal.Reason))
		return nil
	}
	tracked := c.Phase != "" && c.Revision == m.CurrentRevisionNo
	unsent := last != nil && last.Status == "failed" && last.SessionID == "" && !c.Since.After(settledAt(*last))
	switch {
	case c.WaitID != "":
		w.asksHim(say.T("《%s》自己也在等", w.title)) // and asks him there if that does not come
		return nil
	case unsent && !busy:
		w.breaks(say.T("《%s》没做完：%s", w.title, neverSent(ctx, h, *last).why))
		return nil
	case w.thread != "":
		if err = w.lookAt(ctx, h); err != nil {
			return err
		}
	}
	atIt := busy || box.Queued != nil || len(c.Unseen) > 0 || c.Gone != nil ||
		tracked && !c.Asked && slices.Contains([]string{"queued", "checking", "closing", "repairing"}, c.Phase)
	if atIt && (w.note == "" || w.broke) { // maybe in another conversation
		w.done, w.broke, w.note = false, false, ""
		w.atWork()
		return nil
	}
	if !w.done && w.thread != "" {
		return nil
	}
	w.done = false
	f, err := h.deliveryFacts(ctx, m)
	if err != nil {
		return err
	}
	switch {
	case m.Status == MissionPausedStatus:
		w.breaks(say.T("《%s》连续几次没做完，已自动暂停", w.title))
	case box.Review != nil:
		w.breaks(say.T("《%s》断开了，不知道做完没有", w.title))
	case c.Held() || c.Blind != nil:
		w.asksHim(say.T("《%s》的改动还没提交，在等你看", w.title))
	case c.LeftHalf() && c.Phase == "working": // it is just being found out whether he has had it finished
		w.atWork()
	case c.LeftHalf():
		w.breaks(say.T("《%s》没做完", w.title))
	case f.open > 0:
		w.stands(say.T("《%s》还有 %d 个子任务没完成", w.title, f.open))
	case !tracked && last == nil:
		w.stands(say.T("《%s》还没有安排下一步", w.title))
	case c.Dropped: // and is about to be put away
		w.atWork()
	case awaitsWord(ctx, h, m, c), !c.Asked && !stalled(h, c) && c.Job == nil && len(c.Evidence) == 0 && onlyReplied(ctx, h, w.thread, current):
		w.done = true
	case c.Asked && c.Job == nil && c.AskAt.IsZero(): // he has called off what it waited for
		w.stands(say.T("《%s》还没有安排下一步", w.title))
	default:
		w.asksHim(say.T("《%s》在等你处理", w.title))
	}
	return nil
}

func (w workState) link() string { return "[" + say.T("《%s》", w.title) + "](" + w.path + ")" }

// target is what a wait for this work waits for, in words.
func (q waitRequest) target(title string) string {
	switch {
	case q.early() && q.Released:
		return say.T("《%s》部署好", title)
	case q.early():
		return say.T("《%s》那条做完", title)
	case q.Released:
		return say.T("你确认《%s》已经部署好", title)
	}
	return say.T("你确认《%s》做完", title)
}

// workReceipt is what he reads once a wait for this work is registered.
func workReceipt(q waitRequest, w workState) (text string) {
	switch {
	case !q.early() && q.Released:
		text = say.T("在等你确认%s已经部署好，你确认了就开始这一件。", w.link())
	case !q.early():
		text = say.T("在等你确认%s做完，你确认了就开始这一件。", w.link())
	case w.broke:
		return say.T("在等%s那条做完。不过%s。", w.link(), w.note) + w.wayOn() + say.T(orElse)
	case q.Released:
		text = say.T("在等%s部署好，部署好就开始这一件。它要是没做成，我会来问你。", w.link())
	case w.mission != "":
		text = say.T("在等%s那条做完，做完就开始这一件，不用等你确认。它要是没做成，我会来问你。", w.link())
	default:
		text = say.T("在等%s那条做完，做完就开始这一件。它要是没做成，我会来问你。", w.link())
	}
	if !q.Deadline.IsZero() {
		text += say.T("到 %s 还没做完也会问你。", q.Deadline.Local().Format("01-02 15:04"))
	}
	return text
}

var orElse = say.Later("要现在就开始，或者不做了，在这里说一声。")

// wayOn tells how work that broke off gets done after all, and the next one with it.
func (w workState) wayOn() string {
	if !w.broke {
		return ""
	}
	return say.T("让它接着做，它做完这一件就开始。")
}

// brokeWords ask him in the conversation that waits, because the first one is not done.
func brokeWords(w workState) string { return behindIt(w.note) + w.wayOn() + say.T(orElse) }

func behindIt(note string) string { return say.T("%s。这一件在等它，还没开始。", note) }

// startNotice stands in the conversation where the next one begins.
func startNotice(w workState) string {
	switch {
	case w.dropped:
		return say.T("《%s》你说不做了，现在开始这一件。", w.title)
	case w.his:
		return say.T("你确认《%s》做完了，现在开始这一件。", w.title)
	case w.mission != "":
		return say.T("《%s》那条做完了，你还没确认，现在开始这一件。", w.title)
	}
	return say.T("《%s》那条做完了，现在开始这一件。", w.title)
}

// checkFirst tells the model what it goes on from, and that nobody has vouched for it yet.
func checkFirst(w workState) string {
	text := "[Alex 的记录] 这一件接在《" + w.title + "》后面做"
	var at []string
	if w.thread != "" {
		at = append(at, "thread_id "+string(w.thread))
	}
	if w.mission != "" {
		at = append(at, "mission_id "+string(w.mission))
	}
	if len(at) > 0 {
		text += "（" + strings.Join(at, "，") + "）"
	}
	switch {
	case w.dropped:
		return text + "。本人说那件不做了，不会有它的结果。这一件要是少了它就做不成，停下来告诉本人差什么；用不上它的结果就直接做。"
	case w.his:
		return text + "，本人已经确认它做完了。先用 alex_thread_list 看它的结果，从那里接着做。"
	case w.mission != "":
		text += "。它自己说做完了，本人还没确认。"
	default:
		text += "。它自己说做完了，没有人核对过。"
	}
	text += "动手前先核对它的结果：用 alex_thread_list 看它最后怎么说、改了哪些文件，再看那些改动在不在你这里。没做好或者对不上，就停下来告诉本人差在哪，不要在上面接着做。"
	if w.mission != "" {
		text += "回答里写明《" + w.title + "》本人还没确认。"
	}
	return text
}

// notInACircle refuses a wait for work that waits for this one, by itself or through other
// work, or that is this one: neither could ever begin.
func notInACircle(ctx context.Context, h *Hub, own domain.MissionID, q waitRequest) error {
	first, seen := true, map[domain.MissionID]bool{}
	for at := q; at.forWork(); first = false {
		mid, tid := at.Mission, at.After
		if at.Kind == waitThread {
			th, err := h.store.GetThread(ctx, tid)
			if err != nil {
				return err
			}
			goal, err := openGoal(ctx, h, th.MissionID)
			if err != nil {
				return err
			}
			mid = goal.ID
		}
		c, err := h.store.Control(ctx, mid)
		if err != nil {
			return err
		}
		here := own != "" && mid == own || q.Thread != "" && (tid == q.Thread || tid == "" && c.Thread == q.Thread)
		switch {
		case here && first:
			return say.Errorf("没有登记：一件事不能等它自己做完")
		case here:
			return say.Errorf("没有登记：那一件也在等这一件，会变成互相等，谁都开始不了")
		case mid == "" || seen[mid] || c.WaitID == "":
			return nil
		}
		seen[mid] = true
		if at, err = waitSpec(ctx, h, c.WaitID); err != nil {
			return err
		}
	}
	return nil
}

// workTerms refuses to wait for work that cannot be waited for, and says what it is.
func workTerms(ctx context.Context, h *Hub, m domain.Mission, q waitRequest) (string, error) {
	if q.Kind == waitThread {
		th, err := h.store.GetThread(ctx, q.After)
		if err != nil {
			return "", errNoWork
		}
		if chat, err := h.store.GetChat(ctx, th.ChatID); err != nil || domain.IsExternalTrustDomain(chat.TrustDomain) {
			return "", errNoWork
		}
	} else if target, _, err := h.store.GetMission(ctx, q.Mission); err != nil || target.AgentID != m.AgentID {
		return "", errNoWork
	}
	if err := notInACircle(ctx, h, m.ID, q); err != nil {
		return "", err
	}
	w, err := workOf(ctx, h, q)
	if err != nil {
		return "", err
	}
	if w.gone {
		return "", say.Errorf("没有登记：%s。要等它的话，先把它恢复", w.note)
	}
	return q.target(w.title), nil
}

func nothingToConfirm(title string) error {
	return say.Errorf("没有登记：《%s》没有定目标，没有可以确认的事项。等看过以后在这条对话里说一声，就开始", title)
}

// isHisToConfirm refuses to wait for his word on what ends without it, see alexAuthor.
func isHisToConfirm(ctx context.Context, h *Hub, mid domain.MissionID) error {
	m, revs, err := h.store.GetMission(ctx, mid)
	if err != nil {
		return errNoWork
	}
	if len(revs) == 0 || revs[len(revs)-1].AuthorID == alexAuthor {
		return nothingToConfirm(plainLabel(m.Title, 60))
	}
	return nil
}

func doneAlready(w workState) string {
	if w.dropped {
		return say.T("%s那条你说不做了，不用等，现在就开始。", w.link())
	}
	if w.mission != "" {
		return say.T("%s那条已经做完了，你还没确认。不用等，现在就开始。", w.link())
	}
	return say.T("%s那条已经做完了，不用等，现在就开始。", w.link())
}

// beginsNow answers a wait for work that is done already. Nothing is registered, and the
// turn that asks goes on with it.
func (c *ownerCall) beginsNow(ctx context.Context, q waitRequest) (done store.OwnerRequest, now bool, err error) {
	if !q.forWork() || !c.h.checkCondition(ctx, "", store.MissionControl{}, q).ready {
		return done, false, nil
	}
	w, err := workOf(ctx, c.h, q)
	if err != nil {
		return done, false, err
	}
	if q.InCopy && !q.AnswerOnly {
		if _, err := c.requestCopy(ctx, checkFirst(w)); err != nil {
			return done, true, err
		}
		if c.sess.WorktreePath == "" {
			c.goOn = switchToCopy
			return done, true, nil
		}
	}
	done.Receipt = doneAlready(w)
	c.goOn = "没有登记等待，因为要等的那件已经做完了，本人也看到了这一句。这一轮就接着做他要的事，不要结束。" + checkFirst(w)
	return done, true, nil
}

// keepWaiting puts off the question why nothing happens, and takes it back, while the work
// that is waited for goes on.
func keepWaiting(ctx context.Context, h *Hub, mid domain.MissionID, c store.MissionControl) {
	now := h.now()
	if !c.Asked && c.AskAt.Sub(now) > 2*conditionInterval {
		return
	}
	c.Asked, c.AskAt = false, now.Add(stallInterval)
	if _, err := h.store.ChangeControl(ctx, mid, store.ControlChange{State: c, Now: now}); err == nil {
		h.publishControl(mid)
	}
}

// answeredInTurn closes what only had to wait for its turn once it has been answered and
// there is nothing to commit, as what he asks for right away would not be open either. later
// says that this cannot be told yet. What would keep the next one waiting keeps it open,
// unless he does not want it any more: what it left in its copy is there for him all the same.
func answeredInTurn(ctx context.Context, h *Hub, mid domain.MissionID, c store.MissionControl) (over, later bool) {
	if left, err := openTasks(ctx, h, mid); err != nil || left > 0 || c.LeftHalf() || !c.Dropped && !endsByItself(ctx, h, mid) {
		return false, err != nil
	}
	w := workState{thread: c.Thread}
	if err := w.lookAt(ctx, h); err != nil || w.goesOn && w.note == "" {
		return false, true
	}
	if !c.Dropped && !w.done { // use the same evidence as downstream waits
		return false, false
	}
	c.Phase, c.Detail, c.Asked, c.AskAt = "over", say.T("已回复。"), false, time.Time{}
	ends := domain.MissionCompleted
	if c.Dropped {
		ends, c.Detail = domain.MissionArchived, say.T("你说不做了。")
		if left, there := leftInCopy(ctx, h, c.Thread); there {
			if its, _ := h.store.BegunByLastWait(ctx, mid, left.First); its {
				for _, f := range left.all() {
					if sess, ok := f.session(ctx, h, c.Thread); ok {
						noteApplication(ctx, h, sess, "")
					}
				}
			}
		}
	}
	return tellResult(ctx, h, mid, store.ControlChange{State: c, Close: ends, Now: h.now()}) == nil, true
}
