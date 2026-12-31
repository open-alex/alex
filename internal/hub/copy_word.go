package hub

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// backWord is that the owner has said to put back what a conversation did in its copy.
// The turn that he said it to still works there, and may have to bring the two together
// first, so it is done when that is over. While others are at work in his directory it
// waits for them too.
type backWord struct {
	Session  domain.SessionID `json:"session_id"` // has the copy
	Entry    string           `json:"entry"`
	Keep     bool             `json:"keep,omitempty"`     // the copy stays
	Agreed   string           `json:"agreed,omitempty"`   // the key of what he saw, which may be out of date by then
	Commit   domain.MessageID `json:"commit,omitempty"`   // where he said that it is to be checked and committed then
	Waits    bool             `json:"waits,omitempty"`    // for others, and he has been told
	Own      bool             `json:"own,omitempty"`      // started by bringBack
	Explicit bool             `json:"explicit,omitempty"` // he also asked for a local application
}

const backWords = "put-back:"

var waitsForOthers = say.Later("还有别的对话在你的目录里没做完，也可能在等你批准。等它做完就自动放回去，不用再说一次；先不放了，说一声就行。")

func (w backWord) keep(ctx context.Context, h *Hub, tid domain.ThreadID) error {
	raw, _ := json.Marshal(w)
	return h.store.SetSystemState(ctx, backWords+string(tid), string(raw))
}

func backWordOf(ctx context.Context, h *Hub, tid domain.ThreadID) (w backWord, raw string) {
	raw, err := h.store.GetSystemState(ctx, backWords+string(tid))
	if err != nil || json.Unmarshal([]byte(raw), &w) != nil {
		return backWord{}, ""
	}
	return w, raw
}

// choseCopies holds the conversations that he had work in a copy with 「在副本里改」, which
// says that he looks at what they did before it goes back. It is of that copy, not of the
// next one.
const choseCopies = "chose-copy:"

func choseCopy(ctx context.Context, h *Hub, tid domain.ThreadID) bool {
	v, _ := h.store.GetSystemState(ctx, choseCopies+string(tid))
	return v != ""
}

// forgetCopy is for a copy that has gone back or is not there any more.
func forgetCopy(ctx context.Context, h *Hub, sess domain.Session) error {
	noteApplication(ctx, h, sess, "")
	_, err := h.store.TakeSystemState(ctx, choseCopies+string(sess.ThreadID), "1")
	// These executors would otherwise keep working in a removed checkout
	// or lose the conversation on the first turn back in the original.
	if !resumesInCopy(sess.Harness) && sess.WorktreePath != "" {
		err = errors.Join(err, h.store.SetSystemState(ctx, noResumeKey(sess.ID), say.Later("副本已移除，原执行器会话不能换目录续聊")))
	}
	err = errors.Join(err, h.store.ForgetWorktree(ctx, sess))
	w, _ := backWordOf(ctx, h, sess.ThreadID)
	if of, e := h.store.GetSession(ctx, w.Session); e == nil && of.WorktreePath == "" {
		staysInCopy(ctx, h, sess.ThreadID)
	}
	return err
}

// bringBack has what a conversation is about to change put into the owner's directory
// when its turn is over, and dealt with as if it had been changed there. It waited for
// another piece of work so that the two would not be at it together. The copy it has is
// only because the other one was, when he said so. What it did there before he has to see.
func bringBack(ctx context.Context, h *Hub, tid domain.ThreadID, entry string) {
	copies, err := h.store.CopiesOfThread(ctx, tid)
	if err != nil || len(copies) != 1 {
		return
	}
	if _, there := leftInCopy(ctx, h, tid); there {
		return
	}
	if _, asked := backWordOf(ctx, h, tid); asked == "" {
		_ = backWord{Session: copies[0].ID, Own: true, Entry: entry}.keep(ctx, h, tid)
	}
}

// goesBack tells whether what a conversation has in its copy goes to his directory once
// the next turn of it is over, without another word of his. said is what that is to do.
// What broke off there goes back once he has had it finished, and stays until then.
func goesBack(ctx context.Context, h *Hub, tid domain.ThreadID, said domain.MessageID) bool {
	w, _ := backWordOf(ctx, h, tid)
	switch {
	case !w.Own:
		return w.Waits
	case leftOpen(ctx, h, tid):
		return false
	}
	if quota, waits, _ := limitWaitIn(ctx, h, tid); waits {
		return quota.Next == said
	}
	return wouldFinish(ctx, h, tid, halfInLine(ctx, h, tid), said)
}

// brokeInCopy is for work that nobody goes on with by itself any more. He sees what is in
// the copy, as after any other turn that did not come to its end. If it waited its turn, it
// goes back after all once he has had it finished.
func brokeInCopy(ctx context.Context, h *Hub, tid domain.ThreadID) {
	if len(halfInLine(ctx, h, tid).Half) == 0 {
		staysInCopy(ctx, h, tid)
	}
}

// staysInCopy is for what he does not have finished, or takes as it is.
func staysInCopy(ctx context.Context, h *Hub, tid domain.ThreadID) {
	if w, raw := backWordOf(ctx, h, tid); w.Own {
		_, _ = h.store.TakeSystemState(ctx, backWords+string(tid), raw)
	}
}

func (c *ownerCall) putBack(ctx context.Context) (store.OwnerRequest, error) {
	var none store.OwnerRequest
	copies, err := c.h.store.CopiesOfThread(ctx, c.th.ID)
	if err != nil {
		return none, err
	}
	i := slices.IndexFunc(copies, func(s domain.Session) bool {
		return s.NodeID == c.sess.NodeID && s.WorktreePath == c.sess.WorktreePath
	})
	switch {
	case len(copies) == 0:
		return none, say.Errorf("这条对话没有副本，它改的文件本来就在用户的目录里。说的是别的对话，请本人到那条对话里说")
	case i < 0 && len(copies) > 1:
		return none, say.Errorf("这条对话有几份副本，请本人在网页上打开它，选一份放回去")
	}
	if w, _ := backWordOf(ctx, c.h, c.th.ID); w.Own && goesBack(ctx, c.h, c.th.ID, c.turn.Message) { // it does, and more
		w.Explicit = true
		return none, w.keep(ctx, c.h, c.th.ID)
	}
	return none, backWord{Session: copies[max(i, 0)].ID, Entry: c.turn.Entry}.keep(ctx, c.h, c.th.ID)
}

// commitsBack has what is to be put back checked and committed then. It reports whether
// anything is.
func (c *ownerCall) commitsBack(ctx context.Context) (bool, error) {
	w, asked := backWordOf(ctx, c.h, c.th.ID)
	if asked == "" || w.Own && !goesBack(ctx, c.h, c.th.ID, c.turn.Message) {
		return false, nil
	}
	sess, err := c.h.store.GetSession(ctx, w.Session)
	if err != nil {
		return true, err
	}
	if _, _, _, hosted := hostedFor(ctx, c.h, sess, append([]string{sess.CWD}, sess.ScopeRoots...)); !hosted {
		return true, say.Errorf("改动会放回去，但这个目录不归 Alex 检查和提交。告诉本人放回去以后要另外提交")
	}
	if w.Own { // it is checked anyway, and committed unless he wants to see it first
		return true, nil
	}
	w.Commit = c.turn.Message
	return true, w.keep(ctx, c.h, c.th.ID)
}

// leavesCopy is that he would rather not have it put back after all.
func (c *ownerCall) leavesCopy(ctx context.Context) (done store.OwnerRequest, meant bool, err error) {
	raw, err := c.h.store.GetSystemState(ctx, backWords+string(c.th.ID))
	if err != nil {
		return done, false, nil // there is none
	}
	if meant, err = c.h.store.TakeSystemState(ctx, backWords+string(c.th.ID), raw); meant {
		done = store.OwnerRequest{Mission: c.th.MissionID, Receipt: say.T("先不放回去了，改动还在副本里。")}
	}
	return done, meant, err
}

// backAsked takes the word once the conversation is at rest: another executor may go on
// with the turn.
func backAsked(ctx context.Context, h *Hub, tid domain.ThreadID) (w backWord, asked bool) {
	raw, err := h.store.GetSystemState(ctx, backWords+string(tid))
	if err != nil || !h.AtRest(ctx, tid) {
		return w, false
	}
	mine, err := h.store.TakeSystemState(ctx, backWords+string(tid), raw)
	return w, err == nil && mine && json.Unmarshal([]byte(raw), &w) == nil
}

// backWaits tells whether a copy is put back as soon as others are done.
func backWaits(ctx context.Context, h *Hub, sess domain.Session) bool {
	w, _ := backWordOf(ctx, h, sess.ThreadID)
	return w.Waits && w.Session == sess.ID
}

// putBackWaiting tries again what waits for others to be done in his directory.
func putBackWaiting(ctx context.Context, h *Hub) {
	all, _ := h.store.SystemStates(ctx, backWords)
	for id, raw := range all {
		var w backWord
		if json.Unmarshal([]byte(raw), &w) != nil || !w.Waits {
			continue // its turn is not over
		}
		th, err := h.store.GetThread(ctx, domain.ThreadID(id))
		sess, gone := h.store.GetSession(ctx, w.Session)
		if err != nil || gone != nil || sess.WorktreePath == "" { // put back or dropped by hand
			_, _ = h.store.TakeSystemState(ctx, backWords+id, raw)
			continue
		}
		if !h.nodes.IsOnline(sess.NodeID) {
			continue
		}
		if w, asked := backAsked(ctx, h, th.ID); asked {
			w.happen(ctx, h, th, true)
		}
	}
}

func (w backWord) happen(ctx context.Context, h *Hub, th domain.Thread, done bool) {
	windingUp(h, th.ID, 1)
	defer func() {
		windingUp(h, th.ID, -1)
		goOn(ctx, h, th.ID, th.MissionID)
	}()
	sess, err := h.store.GetSession(ctx, w.Session)
	if err != nil {
		return
	}
	if w.Own {
		half := len(halfInLine(ctx, h, th.ID).Half) > 0
		if !done && !half && !waitsIn(ctx, h, []domain.ThreadID{th.ID}) { // for its quota, to go on then
			return // he sees what is in the copy, and has it go on or not
		}
		if _, err := openChoice(ctx, h, th.ID); !done || half || err == nil || leftOpen(ctx, h, th.ID) { // what it made is half of something until he has answered, or had it finished
			_ = w.keep(ctx, h, th.ID)
			return
		}
		in, err := changesOf(ctx, h, sess, protocol.AllTurns)
		if err != nil {
			said := sayFiles(ctx, h, sess, say.T("暂时无法核对副本"))
			noteApplication(ctx, h, sess, said)
			return
		}
		// A dependent turn that delivered through Git must not replay its
		// commit as new, uncommitted files in the user's checkout.
		if len(notInHisDirectory(in)) == 0 || !w.Explicit && (in.AheadCommits > 0 || in.SavedBranch != "") {
			return
		}
	}
	var res node.WorktreeMergeResult
	var said domain.MessageID
	if err = say.Errorf("这一轮没有做完"); done {
		res, said, err = putBack(ctx, h, sess, protocol.TurnUndoRequest{SessionID: sess.ID, Keep: w.Keep, Agreed: w.Agreed}, w)
	}
	var refused *protocol.WireError
	hears := !w.Own || len(res.Left) > 0 // else he hears of it when it is committed
	switch {
	case errors.As(err, &refused) && refused.Code == protocol.CodeInUse:
		if said, err = w.wait(ctx, h, sess); err != nil {
			return
		}
	case err != nil:
		hears = true
		said = sayFiles(ctx, h, sess, say.T("没有放回去：%s。改动还在副本里，要放的话再说一次。", err))
		if done {
			noteApplication(ctx, h, sess, said)
		}
	case said == "": // nothing has gone, and a page would have said why
		said = sayFiles(ctx, h, sess, cameBack(res))
	}
	if w.Entry == entryFeishu && said != "" && hears { // the card of the turn is closed by now
		_, _ = h.store.CreateOutbox(ctx, domain.OutboxEntry{Channel: "feishu", IdempotencyKey: noticePrefix + string(said), Status: "pending", PayloadJSON: noticeState{Say: said, Back: true}.String(), CreatedAt: h.now()})
	}
}

// wait has it tried again later, and says so once.
func (w backWord) wait(ctx context.Context, h *Hub, sess domain.Session) (said domain.MessageID, err error) {
	told := w.Waits
	w.Waits = true
	if err = w.keep(ctx, h, sess.ThreadID); err == nil && !told {
		said = sayFiles(ctx, h, sess, say.T(waitsForOthers))
	}
	return said, err
}

const (
	switchToCopy  = "还没有切换到副本，不要改文件。现在只说一句将改在副本里，然后结束这一轮。Alex 会在副本里接着做同一句话。"
	alreadyInCopy = "已经在副本里，接着在这里做，改动留在副本里，等本人看过再放回去。不要再切换。"
)

var copyTooLate = say.Later("这一轮已经改了你目录里的文件，不能再说只改在副本里。请先核对改动。")

// workInCopy is the owner's equivalent of ticking the copy box. The model
// must ask before writing: the running process cannot change its checkout.
func (c *ownerCall) workInCopy(ctx context.Context) (store.OwnerRequest, error) {
	return c.requestCopy(ctx, "")
}

func (c *ownerCall) requestCopy(ctx context.Context, check string) (none store.OwnerRequest, err error) {
	h, sess := c.h, c.sess
	h.mu.Lock()
	input := h.turnPrompt[sess.ID]
	_, mission := h.missionInFlight[sess.ID]
	h.mu.Unlock()
	if mission || input.text == "" {
		return none, say.Errorf("这轮工作已经开始，无法中途切换到副本。请停止改动并如实告知本人。")
	}
	if sess.WorktreePath != "" {
		if err := h.store.SetSystemState(ctx, choseCopies+string(c.th.ID), "1"); err != nil {
			return none, err
		}
		if w, raw := backWordOf(ctx, h, c.th.ID); raw != "" && w.Session == sess.ID || w.Own {
			if _, err := h.store.TakeSystemState(ctx, backWords+string(c.th.ID), raw); err != nil {
				return none, err
			}
		}
		c.goOn = alreadyInCopy
		return none, nil
	}
	acts, err := h.store.ActsAfter(ctx, sess.ID, input.mark)
	if err != nil {
		return none, err
	}
	if slices.ContainsFunc(acts, func(run domain.ToolRun) bool { return len(wrote(run)) != 0 }) {
		return none, say.Errorf(copyTooLate)
	}
	dir := given(sess.CWD)
	if dir == "" {
		// A name from a model cannot authorize a new directory.
		state, err := h.repoState(ctx)
		if err != nil {
			return none, err
		}
		for _, row := range state.Nodes {
			if row.Node == sess.NodeID {
				for _, repo := range row.Data.Copies {
					if repo.Path == c.q.Name && !repo.DiscoveryOnly {
						dir = repo.Path
					}
				}
			}
		}
		if dir == "" {
			return none, say.Errorf("没有选目录。请用 name 指定这台设备上已授权仓库的完整路径。仅发现的仓库要先请本人授权，不要直接改。")
		}
	}
	info, err := h.nodes.workdirInfo(ctx, sess.NodeID, dir)
	if err != nil {
		return none, err
	}
	if info.GitRoot == "" {
		return none, say.Errorf("%s 不是 Git 仓库，没法开副本。请如实告知本人，不要直接改。", dir)
	}
	to := going{Command: c.turn.Command, Node: string(sess.NodeID), Dir: dir, Copy: &info, Check: check,
		ModelCandidate: domain.ModelCandidate{Harness: sess.Harness, Model: sess.Model, Effort: sess.Effort}, Why: say.T("你要这件事在副本里改")}
	return none, to.keep(ctx, h, sess.ID)
}
