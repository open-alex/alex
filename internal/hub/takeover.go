package hub

import (
	"context"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// begun is what else a turn started with, for whoever has to go on with it.
type begun struct {
	words  []domain.Message // as they stand in the conversation
	assets []string
	mark   int64 // the last step its session took before
	goesOn bool  // it was taken over with something done already, which only that note tells
}

// noteBegun is called before a turn can go out. A turn that was taken over is
// not handed on again.
func noteBegun(ctx context.Context, h *Hub, id domain.SessionID, req SendRequest, words []domain.Message) {
	mark, _ := h.store.LastStep(ctx, id)
	goesOn := false
	if req.taken != nil {
		acts, err := h.store.ActsAfter(ctx, req.switchedFrom, req.taken.mark)
		goesOn = err != nil || len(acts) > 0
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	turn := h.turnPrompt[id]
	turn.begun = begun{words: words, assets: req.AssetIDs, mark: mark, goesOn: goesOn}
	if req.taken != nil {
		turn.proposalKey = req.taken.proposalKey
		h.handoffDepth[id] = 1
	}
	h.turnPrompt[id] = turn
}

// noteSteps is how many steps the note for the next executor has room for.
const noteSteps = 40

// unclear is how a step ends whose turn broke off before the executor told its
// result. It may have been done, in part or in full.
const unclear = string(domain.SessionOutcomeUnknown)

// openSteps names those of which nobody knows whether they were done.
func openSteps(acts []domain.ToolRun) string {
	var open []string
	for _, run := range acts {
		if run.Status == unclear {
			open = append(open, "「"+feishuTruncatePlain(scrub(stepName(run)), 40)+"」")
		}
	}
	return strings.Join(open[:min(3, len(open))], say.T("、"))
}

// whyAlone tells why nobody but the owner may decide about going on with a turn
// that hit its limit, or returns "" if another executor may.
func whyAlone(ctx context.Context, h *Hub, th domain.Thread, sess domain.Session, input turnInput, acts []domain.ToolRun) (string, error) {
	earlier, err := knownRounds(ctx, h, handoff{thread: th, said: input.words[0].ID}, nil)
	if err != nil {
		return "", err
	}
	mine := h.verifiedOwner(ctx, input.ownerBinding)
	if input.ownerBinding == "" { // a schedule, or somebody else
		mine = h.localProfileAllowed(ctx, th)
	}
	switch {
	case openSteps(acts) != "":
		return say.T("停下的时候%s还没有结果，不知道做没做成。先核对一下，再说「继续」", openSteps(acts)), nil
	case !mine:
		return say.T("这段对话不是你本人发起的"), nil
	case byOthers(ctx, h, SendRequest{ThreadID: th.ID, by: input.by, ownerBinding: input.ownerBinding}):
		return say.T("这句不是本人说的，请稍后再试"), nil
	case slices.ContainsFunc(acts, func(run domain.ToolRun) bool { return run.Kind == "agent" }):
		return say.T("这一轮还派了别的助手去做，不知道它们做到了哪一步"), nil
	case len(acts) > noteSteps:
		return say.T("这一轮已经做了 %d 步，交代不完，换过去容易重复做", len(acts)), nil
	case len(acts) > 0 && sess.WorktreePath != "":
		return say.T("改动在单独的一份工作副本里，别的执行器接不上"), nil
	case len(earlier) > 0 && !h.verifiedOwner(ctx, input.ownerBinding):
		return say.T("这段对话之前的内容不能交给另一个执行器"), nil
	}
	knows := input.ownerBinding
	if knows == "" {
		knows, _ = whoseTask(ctx, h, input.by, th)
	}
	return whyNoNote(ctx, h, sess, sharesProfile(ctx, h, knows))
}

// whyNoNote tells what keeps the steps of a turn from whoever takes it over. It
// would begin again without them. shared tells whether that one may know of the owner.
func whyNoNote(ctx context.Context, h *Hub, from domain.Session, shared bool) (string, error) {
	revision, err := h.knowledgeGeneration(ctx)
	if err != nil {
		return "", err
	}
	if forget, err := mustForget(ctx, h, from, revision); err != nil {
		return "", err
	} else if forget {
		return say.T("做的时候有记忆或个人档案被删掉，做过哪些步骤不能再转告别的执行器"), nil
	}
	known, err := knownSessions(ctx, h, handoff{thread: domain.Thread{ID: from.ThreadID}, shared: shared})
	if err != nil || known[from.ID] {
		return "", err
	}
	return say.T("做的时候个人档案关掉了，做过哪些步骤不能再转告别的执行器"), nil
}

// needsNote is the same check at the moment the turn goes out to that one.
func needsNote(ctx context.Context, h *Hub, req SendRequest, prior *domain.Session, shared bool) error {
	if req.taken == nil || prior == nil {
		return nil
	}
	why, err := whyNoNote(ctx, h, *prior, shared)
	if err == nil && why != "" {
		err = refusal(why)
	}
	return err
}

// successor finds who goes on with a turn that hit its limit. If somebody could
// but must not, it tells why. All sessions of one executor share an account, so
// the same one on another device is no way out.
func successor(ctx context.Context, h *Hub, th domain.Thread, sess domain.Session, input turnInput) (node domain.Node, cand domain.ModelCandidate, dir, why string, err error) {
	if input.onlyTool != "" { // it did nothing but use that tool
		node, cand, err = whoHolds(ctx, h, sess.NodeID, sess.Harness)
		if err == nil && node.ID != sess.NodeID && input.onlyTool == protocol.HistoryTool {
			err = ErrNoCapable // that history is on the other device
		}
		return node, cand, "", "", err
	}
	acts, err := h.store.ActsAfter(ctx, sess.ID, input.mark)
	if err != nil {
		return node, cand, "", "", err
	}
	among, err := successors(ctx, h, sess)
	if err != nil {
		return node, cand, "", "", err
	}
	find := func(among spots, fits func(domain.ModelCandidate, domain.Node) bool) (domain.Node, domain.ModelCandidate, error) {
		n, c, _, err := h.resolveTierCandidateExcluding(ctx, sess.Tier, "", "", input.labels, func(c domain.ModelCandidate, n domain.Node) bool {
			return c.Harness != sess.Harness && fits(c, n)
		}, domain.Session{NodeID: sess.NodeID}, among)
		return n, c, err
	}
	_, other, none := find(among, func(domain.ModelCandidate, domain.Node) bool { return true })
	why, err = whyAlone(ctx, h, th, sess, input, acts)
	if err != nil || why != "" && (none == nil || slices.ContainsFunc(acts, func(run domain.ToolRun) bool { return run.Status == unclear })) {
		return node, cand, "", why, err
	}
	if none != nil {
		return node, cand, "", "", none
	}
	// What was done so far is on that device.
	near := among
	if len(acts) > 0 {
		near = spots{sess.NodeID: {dir: sess.CWD}}
	}
	unfit := func(c domain.ModelCandidate, n domain.Node) string {
		return cannotTakeOver(c.Harness, n, sess.PermissionMode)
	}
	node, cand, err = find(near, func(c domain.ModelCandidate, n domain.Node) bool { return unfit(c, n) == "" })
	if err == nil {
		return node, cand, among[node.ID].dir, "", nil
	}
	if n, c, e := find(near, func(domain.ModelCandidate, domain.Node) bool { return true }); e == nil {
		return node, cand, "", say.T("能接手的只有 %s，%s", feishuFriendlyHarnessName(string(c.Harness)), unfit(c, n)), nil
	}
	return node, cand, "", say.T("这一轮已经在%s上动过手，能接手的 %s 不在这台设备上", nameOfDevice(ctx, h, sess.NodeID), feishuFriendlyHarnessName(string(other.Harness))), nil
}

// cannotTakeOver says what keeps an executor from working under the same
// permission. Where the owner wants to be asked first, it has to be able to.
func cannotTakeOver(kind domain.HarnessKind, n domain.Node, mode domain.PermissionMode) string {
	if kind == domain.HarnessPi {
		return say.T("它在 Alex 里只能聊天，不能动手")
	}
	if mode == domain.PermBypass && !takesFull(n, kind) {
		return say.T("%s 限定了目录，不能用「完全放开」", n.Name)
	}
	if kind == domain.HarnessAgy && mode != domain.PermBypass && offersFull(n, kind) {
		return say.T("当前 agy 不支持设备要求的目录隔离，请使用可限制工作区的执行器。")
	}
	if mode == domain.PermPlan || mode == domain.PermBypass {
		return ""
	}
	switch {
	case kind == domain.HarnessCodex && mode == domain.PermDefault && !canAsk(n, kind):
		return say.T("%s 上的 Alex 版本旧，还不能让它先问你再动手", n.Name)
	case kind == domain.HarnessAgy && mode == domain.PermDefault, kind == domain.HarnessCC && !canAsk(n, kind):
		return say.T("它碰到要你批准的步骤不会停下来问")
	}
	return ""
}

func canAsk(n domain.Node, kind domain.HarnessKind) bool {
	return slices.ContainsFunc(n.Harnesses, func(on domain.NodeHarness) bool { return on.Harness == kind && on.Capabilities["asks"] == true })
}

// aside is what Alex adds below a failure.
func aside(ctx context.Context, h *Hub, th domain.Thread, sess domain.Session, text string) string {
	_, _ = h.store.AppendMessage(ctx, domain.Message{ChatID: th.ChatID, ThreadID: th.ID, SessionID: sess.ID, SenderType: "system", SenderID: "hub", Direction: "internal", Content: text})
	return text
}

// stepName is what the owner and the next executor know a step by.
func stepName(run domain.ToolRun) string {
	for _, name := range []string{run.Target, run.InputPreview, run.Tool} {
		if name = strings.TrimSpace(name); name != "" {
			return name
		}
	}
	return run.Kind
}
