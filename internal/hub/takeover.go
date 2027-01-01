package hub

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// begun is what else a turn started with, for whoever has to go on with it.
type begun struct {
	parts  []quotaPart      // in order, including this session
	words  []domain.Message // as they stand in the conversation
	said   domain.MessageID // the one a page knows the turn by
	assets []string
	mark   int64 // the last step its session took before
	goesOn bool  // it was taken over with something done already, which only that note tells
	// unanswered is why Alex breaks it off itself, see leaveUnanswered.
	unanswered string
}

// A family shares its account across machines. Remember the whole chain for
// this one request, not the session: a new sentence or a due wait begins anew.
type quotaPart struct {
	Session domain.SessionID   `json:"session"`
	Mark    int64              `json:"mark"`
	kind    domain.HarnessKind // only spent in this round; a due wait starts another
}

func (b begun) spent(kind domain.HarnessKind) bool {
	return slices.ContainsFunc(b.parts, func(p quotaPart) bool { return p.kind == kind })
}

// A successor must see even the first executor's actions, and stay where
// they took place. The middle executor may not have taken any steps.
func (b begun) actions(ctx context.Context, h *Hub) ([]domain.ToolRun, error) {
	var all []domain.ToolRun
	for _, part := range b.parts {
		runs, err := h.store.ActsAfter(ctx, part.Session, part.Mark)
		if err != nil {
			return nil, err
		}
		all = append(all, runs...)
	}
	return all, nil
}

// An automatic continuation carries step references across its wait.
// The note is built from storage only after checking current access.
func (req SendRequest) quotaNote() *turnInput {
	if req.taken != nil || len(req.afterQuota) == 0 {
		return req.taken
	}
	return &turnInput{begun: begun{parts: req.afterQuota}}
}

// noteBegun is called before a turn can go out.
func noteBegun(ctx context.Context, h *Hub, sess domain.Session, req SendRequest, words []domain.Message) {
	id := sess.ID
	mark, _ := h.store.LastStep(ctx, id)
	var parts []quotaPart
	goesOn := false
	if previous := req.quotaNote(); previous != nil {
		parts = slices.Clone(previous.parts)
		acts, err := previous.actions(ctx, h)
		goesOn = err != nil || len(acts) > 0
	}
	// Going on in the same native session does not split its work in two.
	if n := len(parts); n > 0 && parts[n-1].Session == id {
		parts[n-1].kind = sess.Harness
	} else {
		parts = append(parts, quotaPart{Session: id, Mark: mark, kind: sess.Harness})
	}
	var said domain.MessageID
	if n := len(words); n > 0 {
		said = h.store.CameOf(ctx, words[n-1].ID)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	turn := h.turnPrompt[id]
	turn.begun = begun{parts: parts, words: words, said: said, assets: req.AssetIDs, mark: mark, goesOn: goesOn}
	if req.taken != nil {
		turn.proposalKey = req.taken.proposalKey
	}
	h.turnPrompt[id] = turn
}

// noteSteps is how many steps the note for the next executor has room for.
const noteSteps = 40

// openSteps names those of which nobody knows whether they were done.
func openSteps(acts []domain.ToolRun) string {
	var open []string
	for _, run := range acts {
		if run.Status == feishu.Unclear {
			open = append(open, "「"+feishu.TruncatePlain(scrub(stepName(run)), 40)+"」")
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
	previous := req.quotaNote()
	if previous == nil || prior == nil {
		return nil
	}
	for _, part := range previous.parts {
		from := *prior
		if part.Session != from.ID {
			var err error
			from, err = h.store.GetSession(ctx, part.Session)
			if err != nil {
				return err
			}
		}
		if from.ThreadID != prior.ThreadID {
			return errFollowupGone
		}
		why, err := whyNoNote(ctx, h, from, shared)
		if err != nil {
			return err
		}
		if why != "" {
			return feishu.RefusalError(why)
		}
	}
	return nil
}

// successor finds who goes on with a turn that hit its limit. If somebody could
// but must not, it tells why. All sessions of one executor share an account, so
// the same one on another device is no way out.
func successor(ctx context.Context, h *Hub, th domain.Thread, sess domain.Session, input turnInput) (node domain.Node, cand domain.ModelCandidate, dir, why string, err error) {
	if input.onlyTool != "" { // it did nothing but use that tool
		node, cand, err = whoHolds(ctx, h, sess.NodeID, sess.Harness)
		if input.spent(cand.Harness) || !anyOf(input.nodes).has(node.ID) {
			err = ErrNoCapable
		}
		if err == nil && node.ID != sess.NodeID && input.onlyTool == protocol.HistoryTool {
			err = ErrNoCapable // that history is on the other device
		}
		return node, cand, "", "", err
	}
	if sess.Tier == "" { // he named it, and the others are those of the default tier
		if held, err := h.store.GetSystemState(ctx, historyThread(th.ID)); held != "" {
			return node, cand, "", "", ErrNoCapable // not everyone can be held to reading the history, see readersLimit
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return node, cand, "", "", err
		}
	}
	acts, err := input.actions(ctx, h)
	if err != nil {
		return node, cand, "", "", err
	}
	among := spots{sess.NodeID: {dir: sess.CWD}}
	if input.missionItemID == "" && (len(sess.ScopeRoots) == 0 || slices.Equal(sess.ScopeRoots, []string{sess.CWD})) {
		if among, err = successors(ctx, h, sess); err != nil {
			return node, cand, "", "", err
		}
	}
	permitted := anyOf(input.nodes)
	find := func(among spots, fits func(domain.ModelCandidate, domain.Node) bool) (domain.Node, domain.ModelCandidate, error) {
		n, c, _, err := pickExcluding(h, readChoices(ctx, h), sess.Tier, "", "", modelPick{}, input.labels, func(c domain.ModelCandidate, n domain.Node) bool {
			return permitted.has(n.ID) && !input.spent(c.Harness) && fits(c, n)
		}, domain.Session{NodeID: sess.NodeID}, among)
		return n, c, err
	}
	_, other, none := find(among, func(domain.ModelCandidate, domain.Node) bool { return true })
	why, err = whyAlone(ctx, h, th, sess, input, acts)
	if err != nil || why != "" && (none == nil || slices.ContainsFunc(acts, func(run domain.ToolRun) bool { return run.Status == feishu.Unclear })) {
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
	by := vouched(whoSays(ctx, h, SendRequest{by: input.by, ownerBinding: input.ownerBinding}), false)
	unfit := func(c domain.ModelCandidate, n domain.Node) string {
		mode := sess.PermissionMode
		if mode == domain.PermBypass && input.by.mayNarrowFull(input.picked, input.placed) && !h.acceptsFull(n, c.Harness, by) {
			mode = domain.PermAuto
		}
		return cannotTakeOver(c.Harness, n, mode)
	}
	node, cand, err = find(near, func(c domain.ModelCandidate, n domain.Node) bool { return unfit(c, n) == "" })
	if err == nil {
		return node, cand, among[node.ID].dir, "", nil
	}
	if n, c, e := find(near, func(domain.ModelCandidate, domain.Node) bool { return true }); e == nil {
		return node, cand, "", say.T("能接手的只有 %s，%s", feishu.FriendlyHarnessName(string(c.Harness)), unfit(c, n)), nil
	}
	return node, cand, "", say.T("这一轮已经在%s上动过手，能接手的 %s 不在这台设备上", nameOfDevice(ctx, h, sess.NodeID), feishu.FriendlyHarnessName(string(other.Harness))), nil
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
	if kind == domain.HarnessAgy && mode != domain.PermBypass && limited(n) {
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

// A direct instruction on a goal can change executor without changing
// devices. Automated steps and hosted changes have separate receipts.
func mayRelayMission(ctx context.Context, h *Hub, th domain.Thread, sess domain.Session, id string, input turnInput) bool {
	if input.ownerEntry == "" || !h.verifiedOwner(ctx, input.ownerBinding) || input.coordinator || sess.WorktreePath != "" || h.held(ctx, th.MissionID) {
		return false
	}
	if paused, _ := h.IsBudgetPaused(ctx); paused {
		return false
	}
	last, _, err := h.store.LastTurn(ctx, th.ID)
	it := last.Item
	if err != nil || last.Source != "mission" || last.State != "sent" || it.ID != id || it.SessionID != sess.ID || it.OwnerEntry != input.ownerEntry || it.Others || it.Advance != nil || it.ControlRevision != 0 || it.BoundedRound != 0 || it.ResultID != "" || it.WaitID != "" || it.Restored || it.StopAt != nil {
		return false
	}
	var plain bool
	return h.store.Reader().QueryRowContext(ctx, `SELECT project_id='' AND files='' FROM instructions WHERE id=?`, id).Scan(&plain) == nil && plain
}
