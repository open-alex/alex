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
func changesOf(ctx context.Context, h *Hub, sess domain.Session) (node.WorktreeDiff, error) {
	var out node.WorktreeDiff
	if rec, err := h.findWorktreeForSession(ctx, sess); err == nil {
		return node.DiffWorktree(ctx, rec)
	}
	// The device gives up after 20 seconds and says so itself.
	raw, err := h.nodes.callRPC(ctx, sess.NodeID, protocol.MethodTurnChanges, protocol.TurnChangesRequest{SessionID: sess.ID}, 25*time.Second)
	if err == nil {
		return out, json.Unmarshal(raw, &out)
	}
	var said *protocol.WireError
	switch {
	case errors.Is(err, errOldDevice):
		return out, say.Errorf("这台设备的程序旧，升级后可看")
	case errors.Is(err, errNodeOffline):
		return out, say.Errorf("设备 %s 不在线，等它连上再看", nameOfDevice(ctx, h, sess.NodeID))
	case errors.As(err, &said) && said.Ours:
		return out, said
	}
	return out, say.Errorf("设备没能列出改动（%w），可以再试一次", err)
}
