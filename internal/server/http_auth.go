package server

import (
	"context"
	"crypto/subtle"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/vault"
)

// ParseTrustedProxies parses IP addresses or CIDRs (e.g. "127.0.0.1", "198.51.100.10/32")
// whose X-Forwarded-For / X-Real-IP / X-Forwarded-Proto headers may be trusted.
func ParseTrustedProxies(raw []string) ([]netip.Prefix, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	out := make([]netip.Prefix, 0, len(raw))
	for _, item := range raw {
		s := strings.TrimSpace(item)
		if s == "" {
			continue
		}
		if strings.Contains(s, "/") {
			pfx, err := netip.ParsePrefix(s)
			if err != nil {
				return nil, fmt.Errorf("invalid trusted_proxy CIDR %q: %w", s, err)
			}
			out = append(out, pfx.Masked())
			continue
		}
		addr, err := netip.ParseAddr(s)
		if err != nil {
			return nil, fmt.Errorf("invalid trusted_proxy IP %q: %w", s, err)
		}
		addr = addr.Unmap()
		out = append(out, netip.PrefixFrom(addr, addr.BitLen()))
	}
	return out, nil
}

func (s *Server) isTrustedProxyAddr(addr netip.Addr) bool {
	if !addr.IsValid() || len(s.cfg.TrustedProxies) == 0 {
		return false
	}
	unmapped := addr.Unmap()
	for _, pfx := range s.cfg.TrustedProxies {
		if pfx.Contains(unmapped) {
			return true
		}
	}
	return false
}

func parseRemoteAddr(r *http.Request) (netip.Addr, string) {
	host := clientIP(r)
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, host
	}
	return addr.Unmap(), addr.Unmap().String()
}

// resolveClientIP returns the peer IP, consulting X-Forwarded-For (rightmost untrusted hop)
// or X-Real-IP ONLY when the direct TCP peer belongs to Config.TrustedProxies.
func (s *Server) resolveClientIP(r *http.Request) string {
	remoteAddr, remoteStr := parseRemoteAddr(r)
	if !s.isTrustedProxyAddr(remoteAddr) {
		return remoteStr
	}
	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		parts := strings.Split(xff, ",")
		for _, part := range slices.Backward(parts) {
			cand := strings.TrimSpace(part)
			if addr, err := netip.ParseAddr(cand); err == nil {
				unmapped := addr.Unmap()
				if !s.isTrustedProxyAddr(unmapped) {
					return unmapped.String()
				}
			}
		}
	}
	if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
		if addr, err := netip.ParseAddr(xri); err == nil {
			return addr.Unmap().String()
		}
	}
	return remoteStr
}

func (s *Server) shouldUseSecureCookie(r *http.Request) bool {
	if s.cfg.SecureCookie || r.TLS != nil {
		return true
	}
	remoteAddr, _ := parseRemoteAddr(r)
	if s.isTrustedProxyAddr(remoteAddr) {
		proto := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0])
		return strings.EqualFold(proto, "https")
	}
	return false
}

type channelPrincipalCtxKey struct{}

// channelPrincipal binds an authenticated bridge Bearer token to its owning ChannelInstance row
// so Hub authoritatively enforces instance config (source_channel, mask_id, p2p_mode) and verified
// owner_external_id checks without trusting bridge-supplied routing or identity claims.
type channelPrincipal struct {
	InstanceID      string
	PluginID        string
	SourceTag       string
	MaskID          string
	P2PMode         string
	DefaultSpaceID  string
	OwnerExternalID string
	IsSystemDefault bool
	AccessPolicy    domain.ChannelAccessPolicy
}

func withChannelPrincipal(ctx context.Context, cp *channelPrincipal) context.Context {
	return context.WithValue(ctx, channelPrincipalCtxKey{}, cp)
}

func channelPrincipalFromCtx(ctx context.Context) *channelPrincipal {
	if v, ok := ctx.Value(channelPrincipalCtxKey{}).(*channelPrincipal); ok {
		return v
	}
	return nil
}

func (cp *channelPrincipal) isVerifiedOwner(externalID string) bool {
	if cp == nil {
		return false
	}
	owner := strings.TrimSpace(cp.OwnerExternalID)
	cand := strings.TrimSpace(externalID)
	if owner == "" || cand == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(owner), []byte(cand)) == 1
}

// isChannelBridgeAllowedEndpoint enforces a default-deny endpoint allowlist for channel-bound
// bridge Bearer tokens (Opus A10 P2-1), preventing a leaked bridge token from invoking owner
// management endpoints (matters, vault, auth, settings, nodes, frontdesk, inbox, MCP servers).
func isChannelBridgeAllowedEndpoint(r *http.Request) bool {
	if r == nil {
		return false
	}
	switch r.Pattern {
	case "POST /api/v1/events",
		"GET /api/v1/events/stream",
		"POST /api/v1/channels/route",
		"POST /api/v1/channels/assistant/reply",
		"GET /api/v1/channels/bindings",
		"PATCH /api/v1/channels/bindings",
		"POST /api/v1/channels/bindings/reset",
		"GET /api/v1/channels/bindings/threads",
		"POST /api/v1/channels/message-refs",
		"POST /api/v1/channels/live-cards",
		"PATCH /api/v1/channels/live-cards/{id}",
		"GET /api/v1/channels/live-cards/reconcile",
		"POST /api/v1/channels/instances/{id}/heartbeat",
		"POST /api/v1/attachments",
		"POST /api/v1/threads/{id}/turns",
		"POST /api/v1/threads/{id}/promote",
		"POST /api/v1/runs/{id}/cancel",
		"GET /api/v1/runs/{id}/transcript",
		"POST /api/v1/gates/{id}/resolve",
		"GET /api/v1/nodes":
		return true
	default:
		return false
	}
}

// channelOwnsThread verifies that threadID belongs to the channel instance's sourceTag via either
// direct SourceChannel provenance or an active ChannelBinding (Opus A11.4 ownership enforcement).
func (s *Server) channelOwnsThread(ctx context.Context, scope domain.AuthScope, sourceTag, threadID string) (bool, error) {
	sourceTag = strings.TrimSpace(sourceTag)
	threadID = strings.TrimSpace(threadID)
	if sourceTag == "" || threadID == "" || s.store == nil {
		return false, nil
	}
	th, err := s.store.Threads().GetThread(ctx, scope, threadID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	if strings.TrimSpace(th.SourceChannel) == sourceTag {
		return true, nil
	}
	bindings, err := s.store.Routing().ListChannelBindingsByThread(ctx, scope, threadID)
	if err != nil {
		return false, err
	}
	for _, b := range bindings {
		if strings.TrimSpace(b.Channel) == sourceTag {
			return true, nil
		}
	}
	if m, found, mErr := s.store.Matters().GetMatterByThread(ctx, scope, threadID); mErr == nil && found {
		if strings.TrimSpace(m.SourceChannel) == sourceTag {
			return true, nil
		}
		if m.OriginThreadID != "" && m.OriginThreadID != threadID {
			return s.channelOwnsThread(ctx, scope, sourceTag, m.OriginThreadID)
		}
	}
	return false, nil
}

// channelOwnsMatter verifies that matterID belongs to the channel instance's sourceTag.
func (s *Server) channelOwnsMatter(ctx context.Context, scope domain.AuthScope, sourceTag, matterID string) (bool, error) {
	sourceTag = strings.TrimSpace(sourceTag)
	matterID = strings.TrimSpace(matterID)
	if sourceTag == "" || matterID == "" || s.store == nil {
		return false, nil
	}
	m, err := s.store.Matters().GetMatter(ctx, scope, matterID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	if strings.TrimSpace(m.SourceChannel) == sourceTag {
		return true, nil
	}
	if m.OriginThreadID != "" {
		if ok, tErr := s.channelOwnsThread(ctx, scope, sourceTag, m.OriginThreadID); tErr != nil || ok {
			return ok, tErr
		}
	}
	if m.ThreadID != "" {
		return s.channelOwnsThread(ctx, scope, sourceTag, m.ThreadID)
	}
	return false, nil
}

// resolveSystemDefaultChannelTag returns the canonical source_channel tag of the single
// System Default Notification Bot for scope, or "" if none is configured/enabled/paired.
// It NEVER drifts silently to another bot when the default bot is disabled or unpaired.
func (s *Server) resolveSystemDefaultChannelTag(ctx context.Context, scope domain.AuthScope) string {
	if s.store == nil || scope.TenantID == "" {
		return ""
	}
	if scope.UserID == "" {
		scope.UserID = domain.DefaultOwnerUserID
	}
	inst, found, err := s.store.Channels().GetSystemDefaultChannelInstance(ctx, scope)
	if err != nil || !found {
		return ""
	}
	if !inst.Enabled || strings.TrimSpace(inst.OwnerExternalID) == "" {
		return ""
	}
	return inst.SourceChannelTag()
}

func isUnboundSourceChannel(ch string) bool {
	switch strings.ToLower(strings.TrimSpace(ch)) {
	case "", "web", "frontdesk", "system", "timer", "engine", "mcp", "permission_gate", "inbox_reply":
		return true
	default:
		return false
	}
}

func (s *Server) lookupChannelPrincipal(ctx context.Context, scope domain.AuthScope, tokenID string) (*channelPrincipal, error) {
	if s.store == nil || strings.TrimSpace(tokenID) == "" {
		return nil, nil
	}
	inst, err := s.store.Channels().GetChannelInstanceByHubTokenID(ctx, scope, tokenID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return nil, nil
		}
		return nil, err
	}
	cfg := make(map[string]any)
	if len(inst.ConfigJSON) > 0 {
		_ = json.Unmarshal(inst.ConfigJSON, &cfg) //nolint:errcheck // best-effort parse; empty map falls back safely
	}
	ownerExt := strings.TrimSpace(inst.OwnerExternalID)
	if ownerExt == "" {
		if raw, ok := cfg["owner_open_id"].(string); ok {
			ownerExt = strings.TrimSpace(raw)
		}
	}
	defaultSpace := ""
	if raw, ok := cfg["default_space_id"].(string); ok {
		defaultSpace = strings.TrimSpace(raw)
	}
	return &channelPrincipal{
		InstanceID:      inst.ID,
		PluginID:        strings.TrimSpace(inst.PluginID),
		SourceTag:       inst.SourceChannelTag(),
		MaskID:          strings.TrimSpace(inst.MaskID),
		P2PMode:         normalizedChannelP2PMode(cfg),
		DefaultSpaceID:  defaultSpace,
		OwnerExternalID: ownerExt,
		IsSystemDefault: inst.IsSystemDefault,
		AccessPolicy:    domain.NormalizeChannelAccessPolicy(inst.AccessPolicy),
	}, nil
}

type callerAuth struct {
	sessionID     string
	accessTokenID string
	rawSession    string
	scopes        []string
}

func (s *Server) resolveCallerAuth(ctx context.Context, r *http.Request, scope domain.AuthScope) callerAuth {
	if raw := extractBearer(r.Header.Get("Authorization")); raw != "" {
		if rec, err := s.auth.AuthenticateBearerRecord(ctx, raw); err == nil {
			return callerAuth{
				accessTokenID: rec.ID,
				scopes:        rec.Scopes,
			}
		}
	}
	ck, err := r.Cookie(sessionCookieName)
	if err != nil || strings.TrimSpace(ck.Value) == "" {
		return callerAuth{scopes: []string{vault.ScopeAPIFull}}
	}
	info, err := s.auth.InspectSession(ctx, ck.Value)
	if err != nil {
		return callerAuth{scopes: []string{vault.ScopeAPIFull}}
	}
	scopes := []string{vault.ScopeAPIFull}
	if info.AccessTokenID != "" {
		if tok, getErr := s.auth.GetAccessTokenByID(ctx, scope, info.AccessTokenID); getErr == nil {
			scopes = tok.Scopes
		}
	}
	return callerAuth{
		sessionID:     info.SessionID,
		accessTokenID: info.AccessTokenID,
		rawSession:    ck.Value,
		scopes:        scopes,
	}
}

func (s *Server) handleGetSession(w http.ResponseWriter, r *http.Request) {
	ck, err := r.Cookie(sessionCookieName)
	if err != nil || strings.TrimSpace(ck.Value) == "" {
		writeJSONError(w, http.StatusUnauthorized, "no active session")
		return
	}
	info, err := s.auth.InspectSession(r.Context(), ck.Value)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, "invalid or expired session")
		return
	}
	var tokenIDPtr *string
	if info.AccessTokenID != "" {
		tid := info.AccessTokenID
		tokenIDPtr = &tid
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, openapi.SessionInfoResponse{
		Authenticated: true,
		SessionId:     info.SessionID,
		AccessTokenId: tokenIDPtr,
		CsrfToken:     info.CSRFToken,
		CreatedAt:     info.CreatedAt,
		ExpiresAt:     info.ExpiresAt,
	})
}

func (s *Server) handleListAccessTokens(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	includeEphemeral := strings.EqualFold(r.URL.Query().Get("include_ephemeral"), "true") ||
		r.URL.Query().Get("include_ephemeral") == "1"
	tokens, err := s.auth.ListAccessTokens(r.Context(), scope, includeEphemeral)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	sessions, err := s.auth.ListSessions(r.Context(), scope, false)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	activeCounts := make(map[string]int, len(sessions))
	for _, sess := range sessions {
		if sess.AccessTokenID != "" {
			activeCounts[sess.AccessTokenID]++
		}
	}
	caller := s.resolveCallerAuth(r.Context(), r, scope)
	out := make([]openapi.AccessTokenDTO, 0, len(tokens))
	for _, rec := range tokens {
		isCur := caller.accessTokenID != "" && rec.ID == caller.accessTokenID
		out = append(out, accessTokenToDTO(rec, activeCounts[rec.ID], isCur))
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleCreateAccessToken(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req openapi.CreateAccessTokenRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	var reqScopes []string
	if req.Scopes != nil {
		reqScopes = *req.Scopes
	}
	if len(reqScopes) == 0 {
		reqScopes = []string{vault.ScopeAPIFull}
	}
	caller := s.resolveCallerAuth(r.Context(), r, scope)
	for _, sc := range reqScopes {
		trimmed := strings.TrimSpace(sc)
		if !vault.HasScope(caller.scopes, trimmed) {
			s.metrics.SecurityDenials.WithLabelValues("token_scope_escalation").Inc()
			writeJSONError(w, http.StatusForbidden, "cannot mint scope broader than caller credentials")
			return
		}
	}
	var ttl time.Duration
	if req.TtlSeconds != nil {
		if *req.TtlSeconds < 0 {
			writeJSONError(w, http.StatusBadRequest, "ttl_seconds must be >= 0")
			return
		}
		ttl = time.Duration(*req.TtlSeconds) * time.Second
	}
	issued, err := s.auth.CreateAccessToken(r.Context(), scope, req.Name, reqScopes, ttl)
	if err != nil {
		code := http.StatusInternalServerError
		if errors.Is(err, domain.ErrInvalidInput) {
			code = http.StatusBadRequest
		}
		writeJSONError(w, code, err.Error())
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, openapi.CreateAccessTokenResponse{
		Token:    issued.Token,
		Metadata: accessTokenToDTO(issued.Record, 0, false),
	})
}

func (s *Server) handleRevokeAccessToken(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	tokenID := strings.TrimSpace(r.PathValue("id"))
	if tokenID == "" {
		writeJSONError(w, http.StatusBadRequest, "token id required")
		return
	}
	cascaded, err := s.auth.RevokeAccessToken(r.Context(), scope, tokenID)
	if err != nil {
		code := http.StatusInternalServerError
		if errors.Is(err, domain.ErrNotFound) {
			code = http.StatusNotFound
		} else if errors.Is(err, domain.ErrInvalidInput) {
			code = http.StatusBadRequest
		}
		writeJSONError(w, code, err.Error())
		return
	}
	s.broker.DisconnectByAccessToken(scope.TenantID, tokenID)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, openapi.RevokeAccessTokenResponse{
		Status:          "revoked",
		TokenId:         tokenID,
		RevokedSessions: int(cascaded),
	})
}

func (s *Server) handleListSessions(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	includeInactive := strings.EqualFold(r.URL.Query().Get("include_inactive"), "true") ||
		r.URL.Query().Get("include_inactive") == "1"
	sessions, err := s.auth.ListSessions(r.Context(), scope, includeInactive)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	tokens, err := s.auth.ListAccessTokens(r.Context(), scope, false)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	tokenNames := make(map[string]string, len(tokens))
	for _, t := range tokens {
		tokenNames[t.ID] = t.Name
	}
	caller := s.resolveCallerAuth(r.Context(), r, scope)
	out := make([]openapi.SessionDTO, 0, len(sessions))
	for _, sess := range sessions {
		dto := openapi.SessionDTO{
			Id:        sess.ID,
			IsCurrent: caller.sessionID != "" && sess.ID == caller.sessionID,
			CreatedAt: sess.CreatedAt,
			ExpiresAt: sess.ExpiresAt,
			RevokedAt: sess.RevokedAt,
		}
		if sess.AccessTokenID != "" {
			tid := sess.AccessTokenID
			dto.AccessTokenId = &tid
			if name, ok := tokenNames[tid]; ok && name != "" {
				n := name
				dto.TokenName = &n
			}
		}
		if sess.UserAgent != "" {
			ua := sess.UserAgent
			dto.UserAgent = &ua
		}
		if sess.ClientIP != "" {
			ip := sess.ClientIP
			dto.ClientIp = &ip
		}
		out = append(out, dto)
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleRevokeSession(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	sessionID := strings.TrimSpace(r.PathValue("id"))
	if sessionID == "" {
		writeJSONError(w, http.StatusBadRequest, "session id required")
		return
	}
	if err := s.auth.RevokeSessionByID(r.Context(), scope, sessionID); err != nil {
		code := http.StatusInternalServerError
		if errors.Is(err, domain.ErrNotFound) {
			code = http.StatusNotFound
		} else if errors.Is(err, domain.ErrInvalidInput) {
			code = http.StatusBadRequest
		}
		writeJSONError(w, code, err.Error())
		return
	}
	s.broker.DisconnectBySession(scope.TenantID, sessionID)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, openapi.StatusResponse{Status: "revoked"})
}

func (s *Server) handleRevokeAllSessions(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req openapi.RevokeAllSessionsRequest
	if r.ContentLength != 0 {
		if err := readJSON(w, r, &req); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	caller := s.resolveCallerAuth(r.Context(), r, scope)
	var keepRaw, exceptID string
	if req.KeepCurrent != nil && *req.KeepCurrent && caller.rawSession != "" {
		keepRaw = caller.rawSession
		exceptID = caller.sessionID
	}
	revoked, err := s.auth.RevokeAllSessions(r.Context(), scope, keepRaw)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.broker.DisconnectAllSessions(scope.TenantID, exceptID)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, openapi.RevokeAllSessionsResponse{
		Status:          "revoked",
		RevokedSessions: int(revoked),
	})
}

func accessTokenToDTO(rec domain.AccessTokenRecord, activeSessions int, isCurrent bool) openapi.AccessTokenDTO {
	scopes := rec.Scopes
	if scopes == nil {
		scopes = []string{}
	}
	var curPtr *bool
	if isCurrent {
		v := true
		curPtr = &v
	}
	return openapi.AccessTokenDTO{
		Id:             rec.ID,
		Name:           rec.Name,
		Scopes:         scopes,
		ActiveSessions: activeSessions,
		Ephemeral:      vault.IsEphemeralRunToken(rec.Name),
		IsCurrent:      curPtr,
		ExpiresAt:      rec.ExpiresAt,
		RevokedAt:      rec.RevokedAt,
		CreatedAt:      rec.CreatedAt,
	}
}
