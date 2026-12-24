package hub

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/open-alex/alex/internal/say"
)

// remoteSideEffectGETPrefixes lists GET routes that change Hub state, so a
// remote reader must not reach them without a token.
var remoteSideEffectGETPrefixes = []string{
	// Polling a Feishu registration stores the app credentials once it completes.
	"/api/v1/channels/feishu/register/",
}

// remoteSelfAuthenticatedPaths lists write routes that carry their own
// credential and must stay reachable for a machine that has no principal yet.
var remoteSelfAuthenticatedPaths = map[string]bool{
	// Authenticated by the single-use pairing token in the body.
	"/api/v1/nodes/pair/exchange": true,
}

func isRemoteReadRequest(r *http.Request) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
	default:
		return false
	}
	for _, p := range remoteSideEffectGETPrefixes {
		if strings.HasPrefix(r.URL.Path, p) {
			return false
		}
	}
	return true
}

// authorizeRemoteRequest makes a Hub that listens beyond loopback read-only
// for remote peers: a request whose peer address is not loopback may only
// read, unless it presents a registered principal and its token and that
// principal is not a viewer. Loopback peers and loopback-only Hubs are not
// touched. The peer address is the TCP peer; forwarding headers are ignored.
func (h *Hub) authorizeRemoteRequest(r *http.Request) error {
	if isWebOwner(r) || !h.isNonLoopbackListener() || isLoopbackRemoteAddr(r.RemoteAddr) {
		return nil
	}
	if isRemoteReadRequest(r) || remoteSelfAuthenticatedPaths[r.URL.Path] {
		return nil
	}
	p, err := h.ResolveRequestPrincipal(r.Context(), r)
	if err != nil {
		return fmt.Errorf("remote access is read-only without a principal token: %w", err)
	}
	// ResolveRequestPrincipal only accepts a remote peer with a matching token
	// hash; the check below keeps that true if its rules are relaxed later.
	if p.TokenHash == "" || extractBearerToken(r) == "" {
		return fmt.Errorf("remote access is read-only without a principal token: %w", ErrPrincipalForbidden)
	}
	if !p.canOperate() {
		return fmt.Errorf("%w: role %q is read-only on remote access", ErrPrincipalForbidden, p.Role)
	}
	return nil
}

// webAccess reports what this connection can do. No cookie is issued:
// every privileged request must pass the same principal check again.
func (h *Hub) webAccess(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Vary", "Authorization, X-Alex-Principal, X-Alex-Principal-Token, Cookie")
	if isWebOwner(r) {
		writeJSON(w, 200, map[string]any{"remote": true, "can_write": true, "role": RoleOwner, "id": "owner", "owner_session": true})
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !h.isNonLoopbackListener() || isLoopbackRemoteAddr(r.RemoteAddr) {
		writeJSON(w, http.StatusOK, map[string]any{"remote": false})
		return
	}
	if r.Header.Get("X-Alex-Principal") == "" && extractBearerToken(r) == "" {
		writeJSON(w, http.StatusOK, map[string]any{"remote": true, "can_write": false})
		return
	}
	p, err := h.ResolveRequestPrincipal(r.Context(), r)
	if err != nil || p.TokenHash == "" || extractBearerToken(r) == "" {
		http.Error(w, say.T("身份或令牌无效，请核对后重试。"), http.StatusUnauthorized)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"remote": true, "id": p.ID, "role": p.Role, "can_write": p.canOperate()})
}

func isOwner(h *Hub, r *http.Request) bool {
	who, err := h.ResolveRequestPrincipal(r.Context(), r)
	return err == nil && who.Role == RoleOwner
}

func (p Principal) canOperate() bool { return p.Role == RoleOwner || p.Role == RoleCollaborator }
