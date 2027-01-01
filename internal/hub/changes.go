package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// changesOf is what the work of a session changed in the files of its device: of
// all its turns, or only of the last one.
func changesOf(ctx context.Context, h *Hub, sess domain.Session, of string) (out node.WorktreeDiff, err error) {
	if sess.WorktreePath == "" || of == protocol.LastTurn {
		return readChanges(ctx, h, sess, of)
	}
	ctx, unlock := once(ctx, h, leftCopies+string(sess.ThreadID))
	defer unlock()
	out, err = readChanges(ctx, h, sess, of)
	if err == nil && out.Isolated {
		lookedInCopy(ctx, h, sess, out)
	}
	return out, err
}

func readChanges(ctx context.Context, h *Hub, sess domain.Session, of string) (out node.WorktreeDiff, err error) {
	err = askChanges(ctx, h, sess, protocol.MethodTurnChanges, protocol.TurnUndoRequest{SessionID: sess.ID, Of: of}, &out)
	if err != nil {
		// Local fallback is for unavailable devices, never a refusal.
		if rec, ok := h.within(ctx, sess, err); ok {
			if out, err = node.DiffWorktree(ctx, rec); err == nil {
				err = out.AddLosses(ctx)
			}
			return out, err
		}
	} else if sess.WorktreePath != "" && !out.Isolated && of != protocol.LastTurn && h.AtRest(ctx, sess.ThreadID) {
		return out, forgetCopy(ctx, h, sess) // it went some other way
	}
	switch {
	case errors.Is(err, errNodeOffline):
		err = say.Errorf("设备 %s 不在线，等它连上再看", nameOfDevice(ctx, h, sess.NodeID))
	case errors.Is(err, errOldDevice):
		err = say.Errorf("这台设备的程序旧，升级后可看")
	case errors.Is(err, errNoReply):
		err = say.Errorf("设备 %s 忙不过来，没有答上来。文件没有动", nameOfDevice(ctx, h, sess.NodeID))
	case err != nil && !forOwner(err):
		err = say.Errorf("设备没能列出改动（%w），可以再试一次", err)
	}
	return out, err
}

// undoTurn has the device put back what the last turn changed. Without a turn
// it only says what that would be. It worked only if the device says so.
func undoTurn(ctx context.Context, h *Hub, sess domain.Session, turn string) (out protocol.TurnUndone, err error) {
	if turn != "" {
		ctx = context.WithoutCancel(ctx) // the device goes on, even if nobody waits for the answer
	}
	err = askChanges(ctx, h, sess, protocol.MethodTurnUndo, protocol.TurnUndoRequest{SessionID: sess.ID, Turn: turn}, &out)
	switch {
	case errors.Is(err, errNodeOffline):
		err = say.Errorf("设备 %s 不在线，等它连上再撤销", nameOfDevice(ctx, h, sess.NodeID))
	case errors.Is(err, errOldDevice):
		err = say.Errorf("这台设备的程序旧，升级后可撤销")
	case err != nil && !forOwner(err) && turn == "":
		err = say.Errorf("设备没能算出要改回哪些文件（%w），可以再试一次", err)
	case err != nil && !forOwner(err):
		err = say.Errorf("没能确认改回来了（%w），请先看看文件", err)
	case err == nil && out.Turn == "", err == nil && turn != "" && !out.Done:
		err = say.Errorf("设备没有说改回来了，请先核对")
	}
	if err == nil && out.Done {
		sayFiles(ctx, h, sess, tookBack(out))
		there := out
		there.Dir = cmp.Or(out.Dir, sess.CWD) // an older device does not say
		lookAfterUndo(ctx, h, sess, there.Dir)
		noteUndone(ctx, h, sess, there)
		_, _ = callOffLimitWait(ctx, h, sess.ThreadID, "") // it would do the same once more
	}
	return out, err
}

func tookBack(done protocol.TurnUndone) string {
	said := []string{say.T("上面这次改动撤销了：%s 已经改回那之前的样子", namesOf(slices.Concat(done.Back, done.Removed)))}
	if done.Committed {
		said = append(said, say.T("那次提交还在，改回来的内容还没有提交"))
	}
	if done.AsideFiles > 0 {
		said = append(said, say.T("撤销前的样子留在设备上的 %s 里", done.Aside))
	}
	return strings.Join(said, say.T("。"))
}

func askChanges(ctx context.Context, h *Hub, sess domain.Session, method string, q protocol.TurnUndoRequest, out any) error {
	wait := 25 * time.Second // the device gives up after 20 and says so itself
	if q.Turn != "" || method == protocol.MethodPutBack || method == protocol.MethodDropCopy {
		wait = 2*time.Minute + wait // but not on what it has begun
	}
	q.Copy = sess.WorktreePath
	raw, err := h.nodes.callRPC(ctx, sess.NodeID, method, q, wait)
	var said *protocol.WireError
	if errors.As(err, &said) { // without the name of the request in front
		return said
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

// forOwner tells whether the owner can read an error of a device as it is.
func forOwner(err error) bool {
	var said *protocol.WireError
	return say.Ours(err) || errors.As(err, &said) && said.Ours
}
