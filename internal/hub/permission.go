package hub

import (
	"context"
	"database/sql"
	"errors"

	"github.com/open-alex/alex/internal/domain"
)

// tierOf is the tier the next turn gets: the one that came with it, or the one
// the owner left its conversation with, or the one from the settings. What cannot
// be read asks first.
func tierOf(ctx context.Context, h *Hub, req SendRequest) domain.PermissionMode {
	if req.PermissionMode != "" {
		return domain.NormalizePermissionMode(req.PermissionMode)
	}
	if req.ThreadID != "" {
		last, err := h.store.GetLatestSessionByThread(ctx, req.ThreadID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return domain.PermDefault
		}
		// Nobody can choose a tier in Feishu. Alex itself read something there.
		if left := asLeft(ctx, h, last); err == nil && (left != domain.PermPlan || byOthers(ctx, h, req) || !startedInFeishu(ctx, h, req.ThreadID)) {
			return left
		}
	}
	return domain.NormalizePermissionMode(domain.PermissionMode(h.GetRuntimeConfig(ctx).DefaultPermission))
}

// startedInFeishu tells whether a conversation is the owner's own there. In
// groups everything stays read-only.
func startedInFeishu(ctx context.Context, h *Hub, id domain.ThreadID) bool {
	th, err := h.store.GetThread(ctx, id)
	if err != nil {
		return false
	}
	chat, err := h.store.GetChat(ctx, th.ChatID)
	return err == nil && chat.Channel == "feishu" && h.localProfileAllowed(ctx, th)
}

// widens refuses a sentence that brings a wider tier than it would get without,
// unless it comes from the owner's page. A program can send one too, in the
// middle of its own turn.
func widens(ctx context.Context, h *Hub, req SendRequest) error {
	asked := req.PermissionMode
	req.PermissionMode = ""
	if asked == "" || req.ownerBinding == webOwner || !narrower(tierOf(ctx, h, req), asked) {
		return nil
	}
	return errWider
}

// noWider keeps one conversation from doing things through another that it may
// not do itself.
func noWider(ctx context.Context, h *Hub, from domain.Session, to domain.ThreadID) domain.PermissionMode {
	tier := tierOf(ctx, h, SendRequest{ThreadID: to})
	if narrower(from.PermissionMode, tier) {
		tier = domain.NormalizePermissionMode(from.PermissionMode)
	}
	return tier
}
