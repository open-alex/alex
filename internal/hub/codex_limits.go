package hub

import (
	"context"
	"database/sql"
	"errors"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

const chatNetworkKey = "chat-network:"

// codexLimits tells whether Codex may go online by itself in a turn of session
// to. changed is why the prior session cannot go on with it: a native process
// retains its startup profile across turns and steering.
func codexLimits(ctx context.Context, h *Hub, req SendRequest, prior *domain.Session, to domain.Session, ownTalk bool) (network bool, changed string, err error) {
	if to.Harness != domain.HarnessCodex {
		return false, "", nil
	}
	// A channel name, prompt or client-supplied flag cannot opt into networking.
	// Where Codex has to ask first, the device lets it ask for that as well.
	network = ownTalk &&
		(to.PermissionMode == domain.PermDefault || to.PermissionMode == domain.PermAcceptEdits) &&
		req.missionItemID == "" && !req.coordinator && to.CWD == "." && len(req.ScopeRoots) == 0
	if prior != nil && prior.Harness == domain.HarnessCodex {
		was, err := h.store.GetSystemState(ctx, chatNetworkKey+string(prior.ID))
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return false, "", err
		}
		if (was == "1") != network {
			changed = say.T("联网权限变了")
		}
	}
	return network, changed, nil
}

// asksThere refuses a turn in which the owner wants Codex to ask first, on a
// device whose program would let it write and run commands without a word.
func asksThere(node domain.Node, harness domain.HarnessKind, mode domain.PermissionMode) error {
	if harness != domain.HarnessCodex || mode != domain.PermDefault || canAsk(node, harness) {
		return nil
	}
	return refusal(say.T("%s 上的 Alex 版本旧，Codex 在那里不会先问你再动手。先更新这台设备，或者在网页上换一档权限再发", node.Name))
}
