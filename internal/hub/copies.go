package hub

import (
	"context"
	"errors"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// ownPlace is where a turn works, if not in the chosen directory itself.
type ownPlace struct {
	dir   string           // the copy the conversation has
	from  domain.SessionID // which session has it so far, if another one takes over
	apart bool             // it is to get one
}

// copyFor finds the copy a conversation has of a directory. It stays with it until
// it is put back or dropped, whatever else changes from one turn to the next and
// wherever it has been meanwhile, or its work would be out of sight. A new one can
// only be made of a repository.
func copyFor(copies []domain.Session, next domain.Session, wanted, git bool) (p ownPlace, err error) {
	for _, had := range copies {
		if had.NodeID == next.NodeID && had.CWD == next.CWD {
			return ownPlace{dir: had.WorktreePath, from: had.ID}, nil
		}
	}
	switch {
	case !wanted || next.PermissionMode == domain.PermPlan:
		return p, nil
	case next.CWD == "" || next.CWD == ".":
		return p, say.Errorf("要在副本里改，先选一个目录")
	case !git:
		return p, say.Errorf("%s 不是 Git 仓库，没法另开一份副本，所以没有发出去。取消「在副本里改」再发，会直接改这个目录里的文件", next.CWD)
	}
	return ownPlace{apart: true}, nil
}

// copyView is a copy of a conversation whose work is not in the owner's directory yet.
type copyView struct {
	SessionID    domain.SessionID `json:"session_id"` // to ask for it with
	NodeID       domain.NodeID    `json:"node_id"`
	NodeName     string           `json:"node_name"`
	CWD          string           `json:"cwd"`
	WorktreePath string           `json:"worktree_path"`
	Waits        bool             `json:"waits,omitempty"` // it is put back once others are done there
}

func copiesOf(ctx context.Context, h *Hub, tid domain.ThreadID) []copyView {
	out := []copyView{}
	list, _ := h.store.CopiesOfThread(ctx, tid)
	for _, c := range list {
		out = append(out, copyView{SessionID: c.ID, NodeID: c.NodeID, NodeName: nameOfDevice(ctx, h, c.NodeID), CWD: c.CWD, WorktreePath: c.WorktreePath, Waits: backWaits(ctx, h, c)})
	}
	return out
}

// putBack brings what a conversation did in its copy to the owner's directory.
// The files are the device's; only one that is not there leaves it to the Hub,
// if they are on the same disk. Then they wait for him, unless he wants them committed.
func putBack(ctx context.Context, h *Hub, sess domain.Session, q protocol.TurnUndoRequest, w backWord) (res node.WorktreeMergeResult, said domain.MessageID, err error) {
	ctx = context.WithoutCancel(ctx) // the device goes on, even if nobody waits for the answer
	err = askChanges(ctx, h, sess, protocol.MethodPutBack, q, &res)
	rec, here := h.within(ctx, sess, err)
	if here {
		res, err = node.MergeWorktree(ctx, rec, q.Keep, q.Agreed)
	}
	switch {
	case err != nil:
		return res, "", h.sayCopy(ctx, sess, err, say.Later("没能确认放回去了（%w），请先看看文件"))
	case res.Cleaned:
		err = forgetCopy(ctx, h, sess)
	}
	if res.Cleaned || len(res.Files) > 0 || len(res.Left) > 0 {
		said = sayFiles(ctx, h, sess, isBack(ctx, h, sess.ThreadID, res))
	}
	if len(res.Left) > 0 { // that is half of what he wants committed
		w.Commit, w.Own = "", false
		noteApplication(ctx, h, sess, said)
	} else {
		noteApplication(ctx, h, sess, "")
	}
	if len(res.Files) > 0 && !here {
		noteBack(ctx, h, sess, w)
	}
	switch {
	case res.Cleaned: // what is only half done there is on record with the rest now
		forgetHalfIn(ctx, h, sess.ThreadID)
	case err == nil:
		noteCopies(ctx, h, sess.ThreadID, "", false)
	}
	return res, said, err
}

func dropCopy(ctx context.Context, h *Hub, sess domain.Session, q protocol.TurnUndoRequest) error {
	var res node.WorktreeMergeResult
	ctx = context.WithoutCancel(ctx)
	err := askChanges(ctx, h, sess, protocol.MethodDropCopy, q, &res)
	if rec, ok := h.within(ctx, sess, err); ok {
		err = node.CleanWorktree(ctx, rec, q.Force, q.Agreed)
	}
	if err != nil {
		return h.sayCopy(ctx, sess, err, say.Later("没能确认副本已经删掉（%w），可以再试一次"))
	}
	said := say.T("副本丢掉了")
	if q.Force {
		said = say.T("副本丢掉了，里面没放回去的改动也一起没了")
	}
	if asked, _ := callOffLimitWait(ctx, h, sess.ThreadID, ""); asked != "" { // or it would go on in his directory
		said = say.T("%s。额度恢复后也不接着做了", said)
	}
	sayFiles(ctx, h, sess, said)
	forgetHalfIn(ctx, h, sess.ThreadID)
	return forgetCopy(ctx, h, sess)
}

// sayFiles leaves a line in the conversation about what became of its files. The
// answer above it goes on speaking of them as they were.
func sayFiles(ctx context.Context, h *Hub, sess domain.Session, text string) domain.MessageID {
	th, err := h.store.GetThread(ctx, sess.ThreadID)
	if err != nil {
		return ""
	}
	msg, _ := h.store.AppendMessage(ctx, domain.Message{ChatID: th.ChatID, ThreadID: th.ID, SessionID: sess.ID, SenderType: "system", SenderID: "hub", Direction: "internal", Content: text})
	h.bus.Publish("thread.updated", map[string]any{"thread_id": th.ID}) // also a page that has not asked for it
	return msg.ID
}

// within finds the copy on this disk, for a device that cannot be asked.
func (h *Hub) within(ctx context.Context, sess domain.Session, refused error) (node.WorktreeRecord, bool) {
	if !errors.Is(refused, errNodeOffline) && !errors.Is(refused, errOldDevice) {
		return node.WorktreeRecord{}, false
	}
	if sess.PermissionMode == domain.PermBypass {
		// A managed full-access turn may have worked outside its normal
		// directories. Only the live device can confirm that it still may.
		n, err := h.store.GetNode(ctx, sess.NodeID)
		if err != nil || limited(n) || h.nodes.managedCodex(sess.NodeID) {
			return node.WorktreeRecord{}, false
		}
	}
	rec, err := h.findWorktreeForSession(ctx, sess)
	return rec, err == nil
}

func (h *Hub) sayCopy(ctx context.Context, sess domain.Session, err error, unsure string) error {
	switch {
	case errors.Is(err, errNodeOffline):
		return say.Errorf("设备 %s 不在线，等它连上再来", nameOfDevice(ctx, h, sess.NodeID))
	case errors.Is(err, errOldDevice):
		return say.Errorf("这台设备的程序旧，升级后再来")
	case !forOwner(err):
		return say.Errorf(unsure, err)
	}
	return err
}

// isBack also says where what waits for its quota goes on then.
func isBack(ctx context.Context, h *Hub, tid domain.ThreadID, res node.WorktreeMergeResult) string {
	said := cameBack(res)
	if res.Cleaned && waitsIn(ctx, h, []domain.ThreadID{tid}) {
		said = say.T("%s。额度恢复后会在你的目录里接着做", said)
	}
	return said
}

// cameBack tells the owner what is in his directory now, and what is not.
func cameBack(res node.WorktreeMergeResult) string {
	var said []string
	switch {
	case len(res.Files) > 0:
		said = append(said, say.T("放回去了 %d 个文件", len(res.Files)))
	case len(res.Left) == 0:
		said = append(said, say.T("没有需要放回去的改动"))
	}
	if len(res.Less) > 0 {
		said = append(said, say.T("其中从你的目录里删掉 %d 个：%s", len(res.Less), namesOf(res.Less)))
	}
	if res.Aside != "" {
		said = append(said, say.T("你的文件原来的样子留在设备上的 %s 里", res.Aside))
	}
	if len(res.Both) > 0 {
		said = append(said, say.T("%s 两边都改过，改的不是同一处，已经合到一起", namesOf(res.Both)))
	}
	if len(res.Merged) > 0 {
		said = append(said, say.T("%s 两边改过同一处，放进去的是这条对话处理好的版本", namesOf(res.Merged)))
	}
	said = append(said, stayed(res)...)
	if res.Commits > 0 {
		said = append(said, say.T("副本里的 %d 个提交只带回了内容，没有带提交记录", res.Commits))
	}
	if res.Problem != "" {
		said = append(said, say.T("副本还留着：%s", res.Problem))
	}
	return strings.Join(said, say.T("。"))
}

// stayed names what has not gone, by what is in its way.
func stayed(res node.WorktreeMergeResult) (said []string) {
	files := map[string][]string{}
	for _, name := range res.Left {
		files[res.Why[name]] = append(files[res.Why[name]], name)
	}
	for _, name := range res.Left {
		why := res.Why[name]
		if names := files[why]; len(names) > 0 {
			said = append(said, say.T("%s 没有放回去：%s", namesOf(names), why))
			delete(files, why)
		}
	}
	if len(said) > 0 {
		said = append(said, say.T("没有放回去的还在副本里"))
	}
	return said
}

func namesOf(files []string) string {
	const some = 5
	if len(files) > some {
		return say.T("%s 等 %d 个文件", strings.Join(files[:some], say.T("、")), len(files))
	}
	return strings.Join(files, say.T("、"))
}
