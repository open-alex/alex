package hub

import (
	"context"
	"database/sql"
	"errors"

	"github.com/open-alex/alex/internal/domain"
)

// tierOf is the tier a sentence gets that brings none: the one the owner left its
// conversation with, or the one from the settings. What cannot be read asks first.
func tierOf(ctx context.Context, h *Hub, req SendRequest) domain.PermissionMode {
	if req.ThreadID != "" {
		last, err := h.store.GetLatestSessionByThread(ctx, req.ThreadID)
		if err == nil {
			return asLeft(ctx, h, last)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return domain.PermDefault
		}
	}
	return domain.NormalizePermissionMode(domain.PermissionMode(h.GetRuntimeConfig(ctx).DefaultPermission))
}

// widens refuses a sentence that brings a wider tier than it would get without,
// unless it comes from the owner's page. A program can send one too, in the
// middle of its own turn.
func widens(ctx context.Context, h *Hub, req SendRequest) error {
	asked := req.PermissionMode
	if asked == "" || req.ownerBinding == webOwner || !narrower(tierOf(ctx, h, req), asked) {
		return nil
	}
	return errWider
}
