package hub

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

const (
	askFirstKey    = "ask-first:"
	chatNetworkKey = "chat-network:"
)

// codexTurn is what Codex may do by itself in one turn.
type codexTurn struct{ network, asks bool }

// mark writes that down with the session, which keeps it.
func (c codexTurn) mark(marks map[string]string) {
	if c.network {
		marks[chatNetworkKey] = "1"
	}
	if c.asks {
		marks[askFirstKey] = "1"
	}
}

// codexLimits decides that for a turn of session to on a device. changed tells
// why the prior session cannot go on with it: a native process retains its
// startup profile across turns and steering.
func codexLimits(ctx context.Context, h *Hub, req SendRequest, prior *domain.Session, node domain.Node, to domain.Session, ownTalk bool) (c codexTurn, changed string, err error) {
	if to.Harness != domain.HarnessCodex {
		return c, "", nil
	}
	if c.asks, err = asksFirst(ctx, h, req, prior, to); err != nil {
		return c, "", err
	}
	if c.asks && !canAsk(node, to.Harness) {
		return c, "", refusal(say.T("这次轮到 Codex 来做，但 %s 上的 Alex 版本旧，还不能让它先问你再动手。先更新那台设备，或者在输入框里直接选 Codex", node.Name))
	}
	// A channel name, prompt or client-supplied flag cannot opt into networking.
	c.network = !c.asks && ownTalk &&
		(to.PermissionMode == domain.PermDefault || to.PermissionMode == domain.PermAcceptEdits) &&
		req.missionItemID == "" && !req.coordinator && to.CWD == "." && len(req.ScopeRoots) == 0
	if prior != nil && prior.Harness == domain.HarnessCodex {
		was, err := marked(ctx, h, chatNetworkKey, prior.ID)
		if err != nil {
			return c, "", err
		}
		if was != c.network {
			changed = say.T("联网权限变了")
		}
	}
	return c, changed, nil
}

// asksFirst tells whether Codex has to ask before it changes anything. Left to
// itself it writes and runs commands in its directory under permissions where
// others ask, and the owner did not choose that if Alex moved the conversation
// to it. That holds until the owner sets another permission or executor.
func asksFirst(ctx context.Context, h *Hub, req SendRequest, prior *domain.Session, to domain.Session) (bool, error) {
	if prior == nil || prior.PermissionMode != to.PermissionMode || to.PermissionMode == domain.PermPlan || to.PermissionMode == domain.PermBypass {
		return false, nil
	}
	if prior.Harness != domain.HarnessCodex {
		chosen := strings.TrimSpace(string(req.Harness))
		return req.taken != nil || to.Tier != "" && to.Tier == prior.Tier && (chosen == "" || strings.EqualFold(chosen, "auto")), nil
	}
	return marked(ctx, h, askFirstKey, prior.ID)
}

func marked(ctx context.Context, h *Hub, key string, id domain.SessionID) (bool, error) {
	mark, err := h.store.GetSystemState(ctx, key+string(id))
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return mark == "1", err
}
