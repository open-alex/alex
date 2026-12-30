package hub

import (
	"cmp"
	"context"
	"database/sql"
	"errors"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// A sentence that Alex put behind a running turn does not have to wait there. The
// owner can have it heard now, or have it begin a conversation of its own.

// cutIn tells an executor why its last turn ended early. What it was asked for before
// still stands.
const cutIn = "\n\n[Alex 的记录] 本人要你先听上面这句，所以上一轮中途停下了。这不是取消：先办这句，再把上一轮没做完的接着做完，除非这句改了原来的要求。停下时正在跑的那一步可能只做了一半，接着做之前先看一眼。上一轮要是已经做完，只办这句。"

// canCutIn tells whether a waiting sentence can be heard before the turn is over. A turn
// whose executor has not said yet what its session is called would lose what it was asked.
func canCutIn(ctx context.Context, h *Hub, f store.Followup, last domain.Session, turns []store.Delivery) bool {
	req := unpack(f)
	if f.Status != store.FollowupHeld || f.Now || f.Narrower || req.firing != nil || req.controlNotice != "" || len(turns) == 0 || !h.verifiedOwner(ctx, req.ownerBinding) {
		return false
	}
	cur := turns[len(turns)-1].Item
	return cur.SessionID == last.ID && last.CLISessionRef != "" && cur.StopAt == nil && !cutOff(h, cur) &&
		(last.Status == domain.SessionRunning || last.Status == domain.SessionWaitingApproval) && awaits(ctx, h, f) == ""
}

// canBeginApart tells whether a waiting sentence can go to a new conversation. What was
// said in a group stays there.
func canBeginApart(ctx context.Context, h *Hub, f store.Followup, th domain.Thread) bool {
	req := unpack(f)
	return (f.Status == store.FollowupHeld || f.Status == store.FollowupUnsent) && f.Again == "" && req.firing == nil && req.controlNotice == "" &&
		h.verifiedOwner(ctx, req.ownerBinding) && h.localProfileAllowed(ctx, th)
}

// sayNow has the running turn hear a sentence that waits. An executor that takes words in
// while it works gets them. Any other is stopped and goes on with them in its session.
func sayNow(ctx context.Context, h *Hub, id, by string) error {
	if !h.verifiedOwner(ctx, by) {
		return refusal(say.T("只有本人能改"))
	}
	f, err := h.store.FollowupBy(ctx, id, "")
	if errors.Is(err, sql.ErrNoRows) {
		return errFollowupGone
	}
	if err != nil {
		return err
	}
	ctx, release := hold(context.WithoutCancel(ctx), h, f.ThreadID)
	defer release()
	defer h.bus.Publish("thread.updated", map[string]any{"thread_id": f.ThreadID})
	f, err = h.store.FollowupBy(ctx, id, "")
	last, e := h.store.GetLatestSessionByThread(ctx, f.ThreadID)
	turns, _, e2 := underWay(ctx, h, f.ThreadID)
	if err = cmp.Or(err, e, e2); err != nil {
		return err
	}
	switch {
	case f.Status != store.FollowupHeld:
		return errFollowupGone
	case f.Now:
		return nil // tapped twice
	case !canCutIn(ctx, h, f, last, turns):
		return refusal(say.T("现在插不进去，它会照原来的顺序发"))
	}
	cur, req := turns[len(turns)-1].Item, unpack(f)
	if last.Status == domain.SessionRunning && hearsMidTurn(last.Harness) && len(req.AssetIDs) == 0 && !req.ForceNewSession && req.onlyTool == "" && !heldToOne(h, last.ID) && joins(ctx, h, req, last) {
		into := f
		into.Turn = cur.ID
		adding := req
		adding.adding = &into
		if res, err := h.startTurn(ctx, adding); err == nil {
			answerLater(ctx, h, req, res)
			return nil
		}
		if f, err = h.store.FollowupBy(ctx, id, ""); err != nil || f.Status != store.FollowupHeld {
			return err // the device has it, or is asked again whether it does
		}
	}
	waiting, err := h.store.Followups(ctx, f.ThreadID)
	if err != nil {
		return err
	}
	freeBehind(ctx, h, cur) // that stop is no reason to hold back the others
	was := f
	req.modelPrompt = cmp.Or(req.modelPrompt, req.Prompt) + cutIn
	f.Now, f.Past, f.Request = true, cur.ID, pack(req)
	if ok, err := h.store.MoveFollowup(ctx, f, store.FollowupHeld); err != nil || !ok {
		return cmp.Or(err, error(errFollowupGone))
	}
	if _, err = h.InterruptThread(ctx, f.ThreadID, "now"); err != nil {
		for _, w := range waiting {
			if w.ID == was.ID {
				w = was
			}
			if w.Status == store.FollowupHeld {
				_, _ = h.store.MoveFollowup(ctx, w, store.FollowupHeld)
			}
		}
		return err
	}
	sendHeld(ctx, h, f.ThreadID) // it may be over at once
	return nil
}

// beginApart takes a sentence that waits to a new conversation. The turn it waited for
// goes on as if it had not been said there.
func beginApart(ctx context.Context, h *Hub, id string, who SendRequest) (SendResult, error) {
	if !h.verifiedOwner(ctx, who.ownerBinding) {
		return SendResult{}, refusal(say.T("只有本人能改"))
	}
	f, err := h.store.FollowupBy(ctx, id, "")
	if errors.Is(err, sql.ErrNoRows) {
		return SendResult{}, errFollowupGone
	}
	if err != nil {
		return SendResult{}, err
	}
	held, release := hold(ctx, h, f.ThreadID) // so that it does not go out here meanwhile
	defer release()
	f, err = h.store.FollowupBy(ctx, id, "")
	th, e := h.store.GetThread(ctx, f.ThreadID)
	if err = cmp.Or(err, e); err != nil {
		return SendResult{}, err
	}
	if !canBeginApart(ctx, h, f, th) {
		return SendResult{}, errFollowupGone
	}
	was, err := h.store.GetLatestSessionByThread(ctx, f.ThreadID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return SendResult{}, err
	}
	before, err := cameBefore(ctx, h, domain.Message{ThreadID: f.ThreadID})
	if err != nil {
		return SendResult{}, err
	}
	said := unpack(f)
	next := store.Route{ID: domain.NewID("rte"), At: h.now(), Channel: "web", By: byOwner, Choice: decide.New, Sure: 1}
	next.Message = next.ID
	_ = mentionedWith(ctx, h, next.ID, f.Key) // the words already have it, a later move needs it
	req := SendRequest{Channel: "web", Prompt: f.Text, modelPrompt: cmp.Or(said.modelPrompt, said.Prompt) + before, AssetIDs: said.AssetIDs, ExternalMsgID: next.Message,
		NodeName: said.NodeName, Harness: said.Harness, Model: said.Model, Effort: said.Effort, CWD: said.CWD, Tier: cmp.Or(said.Tier, was.Tier),
		by: who.by, ownerBinding: who.ownerBinding, moved: true}
	// No more than it would have had here, which is what the page showed him, nor than the settings allow.
	stays := said
	stays.ThreadID = f.ThreadID
	stays.PermissionMode = turnTier(ctx, h, stays, f.At)
	req.PermissionMode = lesser(tierOf(ctx, h, stays), tierOf(ctx, h, req))
	req.PermissionMode = turnTier(ctx, h, req, f.At)
	next.Permission = req.PermissionMode
	if err = inDefaultProject(ctx, h, &req); err != nil {
		return SendResult{}, err
	}
	// First where it belongs. If that fails, it waits here as before.
	res, err := h.Send(ctx, req)
	if err != nil {
		return res, err
	}
	err = dropHere(held, h, id, say.T("这句在网页上另开了一条对话，结果在那边。"), say.T("你把这句话放到了新对话里"))
	next.ThreadID = res.ThreadID
	err = errors.Join(err, h.store.SaveRoute(ctx, next))
	if log, e := h.store.RouteFor(ctx, f.Key); e == nil && f.Key != "" {
		log.MovedTo = res.ThreadID
		err = errors.Join(err, h.store.SaveRoute(ctx, log))
	}
	res.RouteAction = "moved"
	return res, err
}
