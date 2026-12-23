package hub

import (
	"cmp"
	"context"
	"errors"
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
	if c.Loose {
		text += say.T("。之后有一轮没做完，它改过的文件没有检查")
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
	if op.Tell != "" {
		followUpInFeishu(ctx, h, c.Thread, "check-"+c.Generation, op.Tell)
	}
	return nil
}

// notCommitted says in a conversation why a change that was made there is not
// committed.
func notCommitted(c store.MissionControl, m domain.Mission) string {
	text := say.T("%s 想接着做，在这里说一声。", c.Detail)
	if c.Apart {
		text = "「" + plainLabel(m.Title, 48) + "」" + text
	}
	return text
}

// goalState tells the model that a goal only waits for its owner's word, and what
// to do if this is it. It cannot decide so itself.
func goalState(ctx context.Context, h *Hub, mid domain.MissionID) string {
	m, revs, err := h.store.GetMission(ctx, mid)
	if err != nil || m.Status != domain.MissionActive || len(revs) == 0 || revs[len(revs)-1].AuthorID == alexAuthor {
		return ""
	}
	c, err := h.store.Control(ctx, mid)
	if err != nil || c.Revision != m.CurrentRevisionNo || c.WaitID != "" {
		return ""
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
	return "[事项状态] 目标「" + plainLabel(revs[len(revs)-1].Goal, 160) + "」" + reached(ctx, h, c) + "，提交号 " + commit[:min(12, len(commit))] +
		"。它在等本人确认是否做完，你不能替他决定。只有这句话就是在说它做完了，才用 " + ownerRequestTool + " 的 confirm_done，generation 填 " + generation + "。提问、催进度和新要求都不算。"
}

// confirmDone closes the goal of this conversation because the owner says it is
// done. That is the model's reading of one sentence, so the sentence goes on
// record with it.
func (c *ownerCall) confirmDone(ctx context.Context) (store.OwnerRequest, error) {
	var none store.OwnerRequest
	mid := c.th.MissionID
	if mid == "" {
		return none, say.Errorf("这条对话里没有进行中的目标，不用确认")
	}
	m, revs, err := c.h.store.GetMission(ctx, mid)
	if err != nil {
		return none, err
	}
	named := revs[len(revs)-1].Milestones
	all := make([]int, len(named))
	for i := range all {
		all[i] = i
	}
	c.h.missionMu.Lock()
	err = c.h.store.ChangeMission(ctx, mid, store.MissionChange{Action: "complete", Checked: &all, Revision: m.CurrentRevisionNo,
		Word: &store.Word{Message: c.turn.Message, Thread: c.th.ID, Command: c.turn.Command, Generation: c.q.Generation}})
	c.h.missionMu.Unlock()
	if errors.Is(err, store.ErrStaleControl) {
		return none, say.Errorf("generation 对不上，这个目标可能有了新进展。先用 alex_mission_status 核对现在做到哪一步，本人的话仍是这个意思再确认")
	}
	if err != nil {
		return none, err
	}
	if m, _, err = c.h.store.GetMission(ctx, mid); err != nil {
		return none, err
	}
	f, err := c.h.deliveryFacts(ctx, m)
	if err != nil {
		return none, err
	}
	receipt := say.T("目标「%s」已算做完。%s。不对的话，在%s重新打开。", plainLabel(m.Title, 48), f.completionDetail(), missionLink(mid))
	if len(named) > 0 {
		receipt += say.T("完成标准也都算达到：%s。", inFull(strings.Join(named, say.T("；"))))
	}
	return store.OwnerRequest{Mission: mid, Receipt: receipt}, nil
}
