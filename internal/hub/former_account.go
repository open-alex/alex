package hub

import (
	"cmp"
	"context"
	"slices"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/store"
)

// formerly tells whether something was proved to be the owner's by a Feishu
// account that is not his any more.
func formerly(ctx context.Context, h *Hub, binding string) bool {
	return binding != "" && !h.verifiedOwner(ctx, binding)
}

func former(ctx context.Context, h *Hub, route *OutboxPayload) bool {
	return route != nil && formerly(ctx, h, route.OwnerScope)
}

// accountGone is why words such an account said do not go out by themselves.
var accountGone = say.Later("飞书已经不再绑定说这句话的账号")

// stillHis is asked before a turn begins that had to wait. If the account that
// proved it to be the owner's is not his any more, its words are kept for him.
func stillHis(ctx context.Context, h *Hub, turn string) error {
	account, err := h.store.AskedBy(ctx, turn)
	if err != nil || !formerly(ctx, h, account) {
		return err
	}
	words, err := h.store.FollowupsOf(ctx, turn)
	live, e := h.store.LiveTurns(ctx, "")
	if err = cmp.Or(err, e); err != nil {
		return err
	}
	if i := slices.IndexFunc(live, func(d store.Delivery) bool { return d.Item.ID == turn }); i >= 0 && len(words) == 0 {
		if f, err := asFollowup(ctx, h, live[i].Item, ""); err == nil {
			f.Status, f.Turn = store.FollowupSent, turn
			_, _ = h.store.MoveFollowup(ctx, f, store.FollowupHeld)
		}
	}
	return say.Errorf(accountGone)
}

// lostOwner tells whether a turn under way was begun, or added to, by such an
// account. It finishes its work, as anybody's would.
func lostOwner(ctx context.Context, h *Hub, session domain.SessionID) bool {
	turn, err := h.store.SpokenTurn(ctx, session)
	return err == nil && formerAccounts(ctx, h, turn)
}

func formerAccounts(ctx context.Context, h *Hub, turn store.SpokenTurn) bool {
	return slices.ContainsFunc(turn.Accounts, func(a string) bool { return formerly(ctx, h, a) })
}
