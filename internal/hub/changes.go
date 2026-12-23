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
	if err = askChanges(ctx, h, sess, protocol.MethodTurnChanges, &out); err != nil {
		// A directory of its own on this very machine can be read without the device.
		if rec, e := h.findWorktreeForSession(ctx, sess); e == nil {
			return node.DiffWorktree(ctx, rec)
		}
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

// undoTurn has the device put back what the last turn changed. It worked only
// if the device names what it put back.
func undoTurn(ctx context.Context, h *Hub, sess domain.Session) (out protocol.TurnUndone, err error) {
	err = askChanges(ctx, h, sess, protocol.MethodTurnUndo, &out)
	switch {
	case errors.Is(err, errNodeOffline):
		err = say.Errorf("设备 %s 不在线，等它连上再撤销", nameOfDevice(ctx, h, sess.NodeID))
	case errors.Is(err, errOldDevice):
		err = say.Errorf("这台设备的程序旧，升级后可撤销")
	case err != nil && !forOwner(err):
		err = say.Errorf("没能确认改回来了（%w），请先看看文件", err)
	case err == nil && len(out.Files) == 0:
		err = say.Errorf("设备没有说改回了哪些文件，请先核对")
	}
	return out, err
}

func askChanges(ctx context.Context, h *Hub, sess domain.Session, method string, out any) error {
	// The device gives up after 20 seconds and says so itself.
	raw, err := h.nodes.callRPC(ctx, sess.NodeID, method, protocol.TurnChangesRequest{SessionID: sess.ID}, 25*time.Second)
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
