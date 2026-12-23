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

func handBackRoute(h *Hub, mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/sessions/{id}/handback", func(w http.ResponseWriter, r *http.Request) {
		sess, err := handBack(context.WithoutCancel(r.Context()), h, domain.SessionID(r.PathValue("id")))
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
	if err != nil || sess.Status != domain.SessionDetachedExternal {
		return sess, err
	}
	open, err := h.store.OpenDeliveries(ctx)
	if err != nil {
		return sess, err
	}
	slot := domain.SlotReleased
	sess.Status = domain.SessionCompleted
	// The turn that ran when it was taken over may still be at it.
	if i := slices.IndexFunc(open, func(d store.Delivery) bool { return d.Item.SessionID == sid }); i >= 0 && !isEnding(h, sess.ThreadID) {
		slot, sess.Status = domain.SlotActive, domain.SessionRunning
		h.slots.restore(sess.NodeID, sid, open[i].ExclusiveKey, false)
	}
	if err = h.store.UpdateSessionStatusOnly(ctx, sid, sess.Status); err == nil {
		err = h.store.UpdateThreadState(ctx, sid, slot, string(sess.Status))
	}
	th, e := h.store.GetThread(ctx, sess.ThreadID)
	if err = cmp.Or(err, e); err != nil {
		return sess, err
	}
	_, err = h.store.AppendMessage(ctx, domain.Message{ChatID: th.ChatID, ThreadID: th.ID, SessionID: sid, SenderType: "system", SenderID: "hub", Direction: "outbound",
		Content: say.T("这条对话交还给 Alex 了，可以在这里接着说。终端里说的没有显示在这里，但 Alex 是从同一份记录往下接的。")})
	h.bus.Publish("thread.updated", map[string]any{"thread_id": th.ID})
	return sess, err
}

func (h *Hub) handleDetach(w http.ResponseWriter, r *http.Request, sid domain.SessionID) {
	var body struct {
		Reason string `json:"reason"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	sess, err := h.store.GetSession(r.Context(), sid)
	// The button on the page and the command in the terminal both take it over.
	if err == nil && sess.Status != domain.SessionDetachedExternal {
		sess, err = h.DetachSession(r.Context(), sid, body.Reason)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, sess)
}

// asksInVain voids what a turn asks after the owner stopped it or went on in a
// terminal, and reports whether it did.
func asksInVain(ctx context.Context, h *Hub, a domain.Approval) bool {
	if errors.Is(stoppedBefore(ctx, h, a.SessionID), store.ErrStopped) {
		_, _ = h.store.ExpireApproval(ctx, a.ID, a.Status, "stopped", h.now())
		return true
	}
	sess, err := h.store.GetSession(ctx, a.SessionID)
	if err != nil || sess.Status != domain.SessionDetachedExternal {
		return false
	}
	retireApprovals(ctx, h, sess.ID, sess.Status)
	return true
}
