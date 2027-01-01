package hub

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/store"
)

// reached says how far a change got that passed every step of its project. None
// of these steps pushes, and whoever reads it should not have to guess.
func reached(ctx context.Context, h *Hub, c store.MissionControl) string {
	var text string
	switch c.Job.Finish {
	case "verify":
		text = say.T("检查通过，改动还没有提交")
	case "staging":
		text = say.T("演练站已更新到这个版本，没有推送")
	default:
		text = say.T("检查通过，已提交到 %s 的 %s，没有推送", nameOfDevice(ctx, h, c.Node), cmp.Or(c.Job.Change.Branch, say.T("目标分支")))
	}
	if files := slices.Concat(c.Job.Paths, c.Job.Agreed); len(files) > 0 { // somebody else may have had a hand in one of them
		slices.Sort(files)
		text += say.T("（%s）", store.Names(slices.Compact(files)))
	}
	var exam []string
	for _, ev := range c.Evidence { // it is checked again to be committed
		exam = append(exam, ev.Exam...)
	}
	if slices.Sort(exam); len(exam) > 0 {
		text += say.T("。这次也改了检查要用的 %s", store.Names(slices.Compact(exam)))
	}
	if len(c.Unseen) > 0 {
		text += say.T("。之后有一轮没能从头看到尾，它改过的文件没有检查")
	}
	return text
}

// tellResult puts on record how far a change got and says so in the conversation
// it was made in, also where the owner reads that in Feishu.
func tellResult(ctx context.Context, h *Hub, mid domain.MissionID, op store.ControlChange) error {
	c, err := h.store.ChangeControl(ctx, mid, op)
	if err != nil {
		return err
	}
	h.publishControl(mid)
	h.checkSoon(mid, c)
	for _, tid := range op.Listeners() {
		followUpInFeishu(ctx, h, tid, "check-"+c.Generation+alsoIn(tid, c.Thread), op.Tell)
	}
	return nil
}

// alsoIn tells apart what the same news is called in another conversation.
func alsoIn(tid, own domain.ThreadID) string {
	if tid == own {
		return ""
	}
	return "-" + string(tid)
}

// goalState tells the model that a goal only waits for its owner's word, and what
// to do if this is it. It cannot decide so itself.
func goalState(ctx context.Context, h *Hub, mid domain.MissionID) string {
	m, revs, err := h.store.GetMission(ctx, mid)
	if err != nil || m.Status != domain.MissionActive || len(revs) == 0 {
		return ""
	}
	rev := revs[len(revs)-1]
	state := strings.TrimSpace(pursuitState(ctx, h, m) + "\n" + goalControlState(ctx, h, m, rev))
	if rev.AuthorID != alexAuthor && len(rev.Milestones) > 0 {
		return strings.TrimSpace(state + "\n" + milestoneInstruction(rev.Milestones))
	}
	return state
}

// pursuitState tells the model what becomes of the goal after this turn, and which of his
// words change that.
func pursuitState(ctx context.Context, h *Hub, m domain.Mission) string {
	r := pursuitOf(ctx, h, m.ID)
	if r == nil {
		return ""
	}
	head := fmt.Sprintf("[目标推进] 第 %d 轮。", r.Round)
	switch r.State {
	case goalPaused:
		return head + "已暂停，这一轮做完不会自己接着推。本人要接着推这个目标，就用 " + ownerRequestTool + " 的 goal（goal 不用填）；他说的是别的事就照办，不要替他恢复。"
	case goalMet:
		return head + "在等本人确认是否做完。他还要接着推或者加了要求，用 " + ownerRequestTool + " 的 goal（goal 不用填）恢复。"
	case goalAsks:
		return head + "停下来等本人：" + plainLabel(r.Reason, 200) + "他这句话就是答复，照着做，之后 Alex 会接着推。他说先不推了，用 " + ownerRequestTool + " 的 pause_goal。"
	}
	return head + "本人中途说的话照办，目标不变，这一轮完了 Alex 会自己接着推，不用在这一轮里全做完。他要先停一停、先别推了，用 " + ownerRequestTool + " 的 pause_goal。"
}

func goalControlState(ctx context.Context, h *Hub, m domain.Mission, rev domain.MissionRevision) string {
	c, err := h.store.Control(ctx, m.ID)
	if err == nil && c.LeftHalf() && c.WaitID == "" && !c.Uncommitted.Open() {
		return "[事项状态] " + leftInLine(ctx, h, c) + "只有这句话就是说这件不做了，才用 " + ownerRequestTool + " 的 drop，有排在它后面的就不再等它。提问、催进度、要你接着做和别的要求都不算。"
	}
	if err != nil || c.Revision != m.CurrentRevisionNo || rev.AuthorID == alexAuthor {
		return ""
	}
	goal := "[事项状态] 目标「" + plainLabel(rev.Goal, 160) + "」"
	const rest = "提问、催进度和新要求都不算。"
	if c.WaitID != "" {
		return ""
	}
	if u := c.Uncommitted; u.Open() {
		if u.GoesOn() {
			return ""
		}
		return goal + "有改动还没有提交，文件都在工作区里：" + store.Names(u.Files) + "。" + u.Why +
			"本人要你继续时，在这些文件上接着做，改完这一轮就会检查提交。只有这句话就是要把现有的改动直接查完提交，才用 " + ownerRequestTool + " 的 check；只是要再查一遍，用 recheck。" +
			"只有这句话就是在说目标做完了，才用 confirm_done，generation 填 " + c.Mark() + "。" + rest
	}
	generation := c.Generation
	if r := c.Reached; r != nil {
		generation = r.Generation
		c.Return()
	}
	if c.Phase != "review" || !c.VerifiedJob() {
		return ""
	}
	commit := c.Evidence[len(c.Evidence)-1].Commit
	return goal + reached(ctx, h, c) + "，提交号 " + commit[:min(12, len(commit))] +
		"。它在等本人确认是否做完，你不能替他决定。只有这句话就是在说它做完了，才用 " + ownerRequestTool + " 的 confirm_done，generation 填 " + generation + "。" + rest
}

// check has the files of this conversation checked and committed as they are.
func (c *ownerCall) check(ctx context.Context) (store.OwnerRequest, error) {
	return c.checks(ctx, true)
}

func (c *ownerCall) recheck(ctx context.Context) (store.OwnerRequest, error) {
	return c.checks(ctx, false)
}

func (c *ownerCall) checks(ctx context.Context, commit bool) (store.OwnerRequest, error) {
	if commit {
		if back, err := c.commitsBack(ctx); back || err != nil {
			return store.OwnerRequest{Mission: c.th.MissionID}, err
		}
	}
	mid, _, err := heldIn(ctx, c.h, c.th.ID)
	if err != nil {
		return store.OwnerRequest{}, err
	}
	if mid == "" {
		if copies, _ := c.h.store.CopiesOfThread(ctx, c.th.ID); len(copies) > 0 {
			if !commit {
				return store.OwnerRequest{}, say.Errorf("改动还在副本里，原目录没有待检查的文件。请在副本里重新检查，不提交，也不应用到原目录。")
			}
			return store.OwnerRequest{}, say.Errorf("改动还在副本里，原目录没有待检查的文件。仅要求提交时，在副本里检查并用 Git 只提交本次改动，无需应用到原目录。只有本人明确要求应用到原目录并提交时，才先用 put_back，再用 check。")
		}
		// It tells the owner what it hears. What this turn has changed is not on record before it ends.
		return store.OwnerRequest{}, say.Errorf("这里只管以前留下没提交的改动，现在没有。这一轮刚改的，等你答完 Alex 会自己检查，本人要提交的话通过就提交，结果由 Alex 告诉他。不用再要求，也别跟他说没有认出改动")
	}
	receipt, err := checkNow(ctx, c.h, mid, commit)
	return store.OwnerRequest{Mission: mid, Receipt: receipt}, err
}

// confirmDone closes the goal of this conversation because the owner says it is
// done. That is the model's reading of one sentence, so the sentence goes on
// record with it. The turn that he said it to may still change files. So the goal
// is closed when that is over, and only if nothing more has to be checked.
func (c *ownerCall) confirmDone(ctx context.Context) (store.OwnerRequest, error) {
	var none store.OwnerRequest
	mid := c.th.MissionID
	if mid == "" {
		return none, say.Errorf("这条对话里没有进行中的目标，不用确认")
	}
	control, err := c.h.store.Control(ctx, mid)
	if err != nil {
		return none, err
	}
	word := store.Word{Message: c.turn.Message, Thread: c.th.ID, Command: c.turn.Command, Generation: c.q.Generation, Leave: true, Only: true}
	if err = complete(ctx, c.h, mid, word); errors.Is(err, store.ErrStaleControl) {
		return none, say.Errorf("generation 对不上，这个目标可能有了新进展。先用 alex_mission_status 核对现在做到哪一步，本人的话仍是这个意思再确认")
	}
	if err != nil {
		return none, err
	}
	out, left := store.OwnerRequest{Mission: mid}, control.Leftover()
	if left != "" && (control.Told == "" || control.Told == c.turn.Message) {
		control.Told = c.turn.Message
		out.Receipt = say.T("目标还没有关。%s。算做完以后它们留在设备上不动，不会检查也不会提交。确定要这样，再说一次。", left)
		if control.Uncommitted.Open() {
			out.Receipt = say.T("目标还没有关。%s。算做完以后它们留在设备上不动，不会检查也不会提交。确定要这样，再说一次；要检查提交，回「%s」。", left, say.T(recheckWord(control)))
		}
	} else {
		control.Word = c.turn.Message
	}
	_, err = c.h.store.ChangeControl(ctx, mid, store.ControlChange{State: control, Now: c.h.now()})
	return out, err
}

func complete(ctx context.Context, h *Hub, mid domain.MissionID, word store.Word) error {
	m, revs, err := h.store.GetMission(ctx, mid)
	if err != nil {
		return err
	}
	all := make([]int, len(revs[len(revs)-1].Milestones))
	for i := range all {
		all[i] = i
	}
	h.missionMu.Lock()
	defer h.missionMu.Unlock()
	return h.store.ChangeMission(ctx, mid, store.MissionChange{Action: "complete", Checked: &all, Revision: m.CurrentRevisionNo, Word: &word})
}

// closeOnWord closes the goal that the owner called done in the turn that is over
// now. If that turn changed something, the record has dropped his word already,
// and he is asked again once it is checked.
func closeOnWord(ctx context.Context, h *Hub, th domain.Thread, sess domain.Session, command, outcome string) error {
	goal, err := openGoal(ctx, h, th.MissionID)
	if err != nil || goal.ID == "" {
		return err
	}
	c, err := h.store.Control(ctx, goal.ID)
	if err != nil || c.Word == "" {
		return err
	}
	out := store.OwnerRequest{Mission: goal.ID}
	why := say.Errorf("这一轮没有做完")
	if outcome == "done" {
		why = complete(ctx, h, goal.ID, store.Word{Message: c.Word, Thread: th.ID, Command: command, Generation: c.Generation, Leave: c.Told != ""})
	}
	if why != nil {
		c.Word = ""
		if _, err = h.store.ChangeControl(ctx, goal.ID, store.ControlChange{State: c, Now: h.now()}); err != nil {
			return err
		}
		out.Receipt = say.T("目标「%s」还没有关：%s。要关的话再说一次。", plainLabel(goal.Title, 48), why)
		return tellOwner(ctx, h, sess, th, out)
	}
	m, revs, err := h.store.GetMission(ctx, goal.ID)
	if err != nil {
		return err
	}
	f, err := h.deliveryFacts(ctx, m)
	if err != nil {
		return err
	}
	out.Receipt = say.T("目标「%s」已算做完。%s。不对的话，在%s重新打开。", plainLabel(m.Title, 48), f.completionDetail(), missionLink(m.ID))
	if named := revs[len(revs)-1].Milestones; len(named) > 0 {
		out.Receipt += say.T("完成标准也都算达到：%s。", inFull(strings.Join(named, say.T("；"))))
	}
	return tellOwner(ctx, h, sess, th, out)
}
