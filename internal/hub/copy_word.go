package hub

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// backWord is that the owner has said to put back what a conversation did in its copy.
// The turn that he said it to still works there, and may have to bring the two together
// first, so it is done when that is over.
type backWord struct {
	Session domain.SessionID `json:"session_id"` // has the copy
	Entry   string           `json:"entry"`
}

func backKey(tid domain.ThreadID) string { return "put-back:" + string(tid) }

func (c *ownerCall) putBack(ctx context.Context) (store.OwnerRequest, error) {
	var none store.OwnerRequest
	copies, err := c.h.store.CopiesOfThread(ctx, c.th.ID)
	if err != nil {
		return none, err
	}
	i := slices.IndexFunc(copies, func(s domain.Session) bool {
		return s.NodeID == c.sess.NodeID && s.WorktreePath == c.sess.WorktreePath
	})
	switch {
	case len(copies) == 0:
		return none, say.Errorf("这条对话没有副本，它改的文件本来就在用户的目录里。说的是别的对话，请本人到那条对话里说")
	case i < 0 && len(copies) > 1:
		return none, say.Errorf("这条对话有几份副本，请本人在网页上打开它，选一份放回去")
	}
	raw, _ := json.Marshal(backWord{copies[max(i, 0)].ID, c.turn.Entry})
	return none, c.h.store.SetSystemState(ctx, backKey(c.th.ID), string(raw))
}

// backAsked takes the word once the conversation is at rest: another executor may go on
// with the turn.
func backAsked(ctx context.Context, h *Hub, tid domain.ThreadID) (w backWord, asked bool) {
	raw, err := h.store.GetSystemState(ctx, backKey(tid))
	if err != nil || raw == "" || !h.AtRest(ctx, tid) {
		return w, false
	}
	return w, json.Unmarshal([]byte(raw), &w) == nil && h.store.SetSystemState(ctx, backKey(tid), "") == nil
}

func (w backWord) happen(ctx context.Context, h *Hub, done bool) {
	sess, err := h.store.GetSession(ctx, w.Session)
	if err != nil {
		return
	}
	var res node.WorktreeMergeResult
	var said domain.MessageID
	if err = say.Errorf("这一轮没有做完"); done {
		res, said, err = putBack(ctx, h, sess, protocol.TurnUndoRequest{SessionID: sess.ID})
	}
	switch {
	case err == nil && said == "": // nothing has gone, and a page would have said why
		said = sayFiles(ctx, h, sess, cameBack(res))
	case err != nil:
		said = sayFiles(ctx, h, sess, say.T("没有放回去：%s。改动还在副本里，要放的话再说一次。", err))
	}
	if w.Entry == entryFeishu && said != "" { // the card of the turn is closed by now
		_, _ = h.store.CreateOutbox(ctx, domain.OutboxEntry{Channel: "feishu", IdempotencyKey: noticePrefix + string(said), Status: "pending", PayloadJSON: noticeState{Say: said, Back: true}.String(), CreatedAt: h.now()})
	}
}
