package hub

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// changesOf is what the work of a session changed in the files of its device.
func changesOf(ctx context.Context, h *Hub, sess domain.Session) (out node.WorktreeDiff, err error) {
	err = askChanges(ctx, h, sess, protocol.MethodTurnChanges, protocol.TurnUndoRequest{SessionID: sess.ID}, &out)
	// A directory of its own on this very machine can be read without the device.
	if rec, e := h.findWorktreeForSession(ctx, sess); e == nil {
		if err != nil {
			out, err = node.DiffWorktree(ctx, rec)
		}
		if err == nil {
			err = out.AddLosses(ctx)
		}
		return out, err
	}
	switch {
	case errors.Is(err, errNodeOffline):
		err = say.Errorf("设备 %s 不在线，等它连上再看", nameOfDevice(ctx, h, sess.NodeID))
	case errors.Is(err, errOldDevice):
		err = say.Errorf("这台设备的程序旧，升级后可看")
	case err != nil && !forOwner(err):
		err = say.Errorf("设备没能列出改动（%w），可以再试一次", err)
	}
	return out, err
}

// undoTurn has the device put back what the last turn changed. Without a turn
// it only says what that would be. It worked only if the device says so.
func undoTurn(ctx context.Context, h *Hub, sess domain.Session, turn string, leave bool) (out protocol.TurnUndone, err error) {
	err = askChanges(ctx, h, sess, protocol.MethodTurnUndo, protocol.TurnUndoRequest{SessionID: sess.ID, Turn: turn, Leave: leave}, &out)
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
	return out, err
}

func askChanges(ctx context.Context, h *Hub, sess domain.Session, method string, q protocol.TurnUndoRequest, out any) error {
	wait := 25 * time.Second // the device gives up after 20 and says so itself
	if q.Turn != "" {
		wait = 2*time.Minute + wait // but not on what it has begun
	}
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
