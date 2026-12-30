package hub

import (
	"cmp"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

var errInTerminal = say.Errorf("这条对话已经转到终端里继续，Alex 不往里写。要在这里接着说，先打开对话点「交还给 Alex」")

// detaches names the session a request takes over for a terminal, or is empty.
func detaches(r *http.Request) domain.SessionID {
	path, ok := strings.CutPrefix(r.URL.Path, "/api/v1/sessions/")
	sid, is := strings.CutSuffix(path, "/detach")
	if !ok || !is || strings.Contains(sid, "/") || r.Method != http.MethodPost {
		return ""
	}
	return domain.SessionID(sid)
}

// fromItsDevice says whether the device that ran a session is the one asking, by
// the credentials it signs in with. It has no other way in from another computer.
func (h *Hub) fromItsDevice(r *http.Request, sid domain.SessionID) bool {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if sid == "" || !ok || token == "" {
		return false
	}
	sess, err := h.store.GetSession(r.Context(), sid)
	if err != nil {
		return false
	}
	n, err := h.store.GetNode(r.Context(), sess.NodeID)
	return err == nil && n.AuthTokenHash != "" && subtle.ConstantTimeCompare([]byte(store.HashToken(token)), []byte(n.AuthTokenHash)) == 1
}

func terminalRoutes(h *Hub, mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/sessions/{id}/detach", func(w http.ResponseWriter, r *http.Request) {
		h.handleDetach(w, r, domain.SessionID(r.PathValue("id")))
	})
	mux.HandleFunc("POST /api/v1/sessions/{id}/handback", func(w http.ResponseWriter, r *http.Request) {
		ctx, sid := context.WithoutCancel(r.Context()), domain.SessionID(r.PathValue("id"))
		if err := endTakeoverTerminals(ctx, h, sid); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		sess, err := handBack(ctx, h, sid)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, http.StatusOK, sess)
	})
}

// handBack lets Alex go on with a conversation that was taken over. The program
// in the terminal and Alex's own open the same record, so the next turn knows
// what was said there.
func handBack(ctx context.Context, h *Hub, sid domain.SessionID) (domain.Session, error) {
	sess, err := h.store.GetSession(ctx, sid)
	if err != nil {
		return sess, err
	}
	ctx, release := hold(ctx, h, sess.ThreadID) // nothing new begins meanwhile
	defer release()
	if sess, err = h.store.GetSession(ctx, sid); err != nil || sess.Status != domain.SessionDetachedExternal {
		return sess, err
	}
	th, err := h.store.GetThread(ctx, sess.ThreadID)
	if err != nil {
		return sess, err
	}
	// The turn that ran when it was taken over may not have stopped yet.
	slot := domain.SlotReleased
	if sess.Status = leftAt(ctx, h, sess.ThreadID); stillAtIt(ctx, h, sess) {
		slot, sess.Status = domain.SlotActive, domain.SessionRunning
	}
	if err = endTakeover(ctx, h, sess, sess.Status, slot, string(sess.Status)); err != nil {
		return sess, err
	}
	_, err = h.store.AppendMessage(ctx, domain.Message{ChatID: th.ChatID, ThreadID: th.ID, SessionID: sid, SenderType: "system", SenderID: "hub", Direction: "outbound",
		Content: say.T("这条对话交还给 Alex 了，可以在这里接着说。终端里说的没有显示在这里，但 Alex 是从同一份记录往下接的。")})
	sendHeld(ctx, h, th.ID)
	h.bus.Publish("thread.updated", map[string]any{"thread_id": th.ID})
	return sess, err
}

// endTakeover writes that a takeover is over. If the turn that is to go on ends in the same moment,
// its end left the takeover alone, and nobody else would write that it is over.
func endTakeover(ctx context.Context, h *Hub, sess domain.Session, st domain.SessionStatus, slot domain.SlotState, status string) error {
	write := func(st domain.SessionStatus, slot domain.SlotState, status string) error {
		err := h.store.UpdateSessionStatusOnly(ctx, sess.ID, st)
		return cmp.Or(err, h.store.UpdateThreadState(ctx, sess.ID, slot, status))
	}
	if err := write(st, slot, status); err != nil || slot == domain.SlotReleased || stillAtIt(ctx, h, sess) {
		return err
	}
	if now, err := h.store.GetSession(ctx, sess.ID); err != nil || now.Status != st {
		return err
	}
	st = leftAt(ctx, h, sess.ThreadID)
	return write(st, domain.SlotReleased, string(st))
}

// leftAt is how a conversation stands after a takeover. It was answered only if its
// last turn was. What came of it in the terminal is not known here, so one that
// broke off or failed counts as stopped: the owner has seen to it.
func leftAt(ctx context.Context, h *Hub, tid domain.ThreadID) domain.SessionStatus {
	if last, _, err := h.store.LastTurn(ctx, tid); err == nil && last.State != "done" {
		return domain.SessionInterrupted
	}
	return domain.SessionCompleted
}

// stillAtIt tells whether a turn of a session is on a device and not ending.
func stillAtIt(ctx context.Context, h *Hub, sess domain.Session) bool {
	turns, err := h.store.LiveTurns(ctx, sess.ThreadID)
	return err == nil && !isEnding(h, sess.ThreadID) && slices.ContainsFunc(turns, func(d store.Delivery) bool {
		return d.State == "sent" && d.Item.SessionID == sess.ID
	})
}

var untilHandedBack = say.Later("对话转到终端里了，交还给 Alex 后就发")

// setAside is for a turn that has not begun when its conversation is taken over.
// What was said waits until the conversation is handed back, with the whole
// request if that is still there. A step of Alex's own ends like one the owner
// stopped. It returns store.ErrTakenOver if the words wait.
func setAside(ctx context.Context, h *Hub, tid domain.ThreadID, id string, req *SendRequest) error {
	ctx = context.WithoutCancel(ctx)
	turns, err := h.store.LiveTurns(ctx, tid)
	i := slices.IndexFunc(turns, func(d store.Delivery) bool { return d.Item.ID == id })
	if i < 0 {
		return cmp.Or(err, store.ErrStopped)
	}
	it := turns[i].Item
	if turns[i].Source == "chat" {
		if words, err := begunWith(ctx, h, it, req); err == nil {
			waitAgain(ctx, h, it, words)
			h.bus.Publish("thread.updated", map[string]any{"thread_id": tid})
			return cmp.Or(h.store.SettleDelivery(ctx, id, it.SessionID, "needs_review"), store.ErrTakenOver)
		}
	}
	_, err = stopTurn(ctx, h, turns[i], "taken over")
	return cmp.Or(err, store.ErrStopped)
}

// keptAside answers a sentence that met the takeover.
func keptAside(ctx context.Context, h *Hub, req SendRequest, res SendResult, id string, err error) (SendResult, error) {
	if errors.Is(err, store.ErrTakenOver) {
		err = setAside(ctx, h, res.ThreadID, id, &req)
	}
	if !errors.Is(err, store.ErrTakenOver) {
		return SendResult{}, err
	}
	res.Held, res.RouteAction, res.StatusText = true, "status_reply", say.T(untilHandedBack)
	return res, nil
}

// terminalMayBegin says how a turn ended that a takeover stopped.
func terminalMayBegin(ev protocol.NodeEventParams) string {
	if ev.EventType == protocol.EventSessionCompleted {
		return say.T("这一轮刚好做完，结果在上面。这条对话转到终端里继续了，Alex 不再往里写。")
	}
	return say.T("这一轮已停下。这条对话转到终端里继续了，Alex 不再往里写。")
}

func (h *Hub) handleDetach(w http.ResponseWriter, r *http.Request, sid domain.SessionID) {
	var body struct {
		Reason string `json:"reason"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	sess, err := h.DetachSession(r.Context(), sid, body.Reason)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, sess)
}
