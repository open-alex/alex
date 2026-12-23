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

// startedInKey keeps, for a session nobody chose a directory for, the one its
// device has put it in.
const startedInKey = "started-in:"

// ownPlace is where a turn works, if not in the chosen directory itself.
type ownPlace struct {
	dir   string           // the copy the conversation has
	from  domain.SessionID // which session has it so far, if another one takes over
	apart bool             // it is to get one
}

// copyFor finds the copy a conversation works in. It stays with it, whatever else
// changes from one turn to the next, or its work would be out of sight.
func copyFor(last *domain.Session, next domain.Session, wanted bool) (p ownPlace, err error) {
	switch {
	case last != nil && last.WorktreePath != "" && last.NodeID == next.NodeID && last.CWD == next.CWD:
		return ownPlace{dir: last.WorktreePath, from: last.ID}, nil
	case !wanted || next.PermissionMode == domain.PermPlan:
		return p, nil
	case next.CWD == "" || next.CWD == ".":
		return p, say.Errorf("要在副本里改，先选一个目录")
	}
	return ownPlace{apart: true}, nil
}

// putBack brings what a conversation did in its copy to the owner's directory.
// The files are the device's; only one that is not there leaves it to the Hub,
// if they are on the same disk.
func putBack(ctx context.Context, h *Hub, sess domain.Session, q protocol.TurnUndoRequest) (res node.WorktreeMergeResult, err error) {
	ctx = context.WithoutCancel(ctx) // the device goes on, even if nobody waits for the answer
	err = askChanges(ctx, h, sess, protocol.MethodPutBack, q, &res)
	if rec, ok := h.within(ctx, sess, err); ok {
		res, err = node.MergeWorktree(ctx, rec, q.Keep, q.Agreed)
	}
	switch {
	case err != nil:
		return res, h.sayCopy(ctx, sess, err, say.Later("没能确认放回去了（%w），请先看看文件"))
	case res.Cleaned:
		err = h.store.ForgetWorktree(ctx, sess)
	}
	if res.Cleaned || len(res.Files) > 0 || res.MergedCommit || res.AppliedPatch {
		sayFiles(ctx, h, sess, cameBack(res))
	}
	return res, err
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
	sayFiles(ctx, h, sess, said)
	return h.store.ForgetWorktree(ctx, sess)
}

// sayFiles leaves a line in the conversation about what became of its files. The
// answer above it goes on speaking of them as they were.
func sayFiles(ctx context.Context, h *Hub, sess domain.Session, text string) {
	if th, err := h.store.GetThread(ctx, sess.ThreadID); err == nil {
		_, _ = h.store.AppendMessage(ctx, domain.Message{ChatID: th.ChatID, ThreadID: th.ID, SessionID: sess.ID, SenderType: "system", SenderID: "hub", Direction: "internal", Content: text})
	}
}

// within finds the copy on this disk, for a device that cannot be asked.
func (h *Hub) within(ctx context.Context, sess domain.Session, refused error) (node.WorktreeRecord, bool) {
	if !errors.Is(refused, errNodeOffline) && !errors.Is(refused, errOldDevice) {
		return node.WorktreeRecord{}, false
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

// cameBack tells the owner what is in his directory now, and what is not.
func cameBack(res node.WorktreeMergeResult) string {
	var said []string
	switch {
	case len(res.Files) > 0:
		said = append(said, say.T("放回去了 %d 个文件", len(res.Files)))
	case res.MergedCommit || res.AppliedPatch || len(res.CopiedFiles) > 0:
		said = append(said, say.T("改动已经放回去了"))
	case len(res.Left) == 0:
		said = append(said, say.T("没有需要放回去的改动"))
	}
	if len(res.Both) > 0 {
		said = append(said, say.T("%s 两边都改过，改的不是同一处，已经合到一起", listed(res.Both)))
	}
	if len(res.Left) > 0 {
		said = append(said, say.T("%s 没有放回去，因为你的目录里也改过同一处，或者那里已经有别的内容。你的文件没有动，副本也还留着", listed(res.Left)))
	}
	if res.Commits > 0 {
		said = append(said, say.T("副本里的 %d 个提交只带回了内容，没有带提交记录", res.Commits))
	}
	if res.Problem != "" {
		said = append(said, say.T("副本还留着：%s", res.Problem))
	}
	return strings.Join(said, say.T("。"))
}

func listed(files []string) string {
	const some = 5
	if len(files) > some {
		return say.T("%s 等 %d 个文件", strings.Join(files[:some], say.T("、")), len(files))
	}
	return strings.Join(files, say.T("、"))
}
