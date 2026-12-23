package hub

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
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
