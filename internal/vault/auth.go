// Package vault implements Access Token authentication (SHA-256 hashed), browser session
// cookies with CSRF tokens, per-node revocable pairing credentials, and XChaCha20-Poly1305
// AEAD secret encryption with tenant/space AAD binding.
package vault

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

const (
	tokenRandomBytes    = 32
	defaultSessionTTL   = 30 * 24 * time.Hour
	ephemeralSessionTTL = 12 * time.Hour
	defaultPairingTTL   = 10 * time.Minute
	maxTokenNameLen     = 128
	maxUserAgentLen     = 256
	maxClientIPLen      = 64
	accessTokenPrefix   = "alex_tok_"
	pairingTokenPrefix  = "alex_pair_"
	nodeTokenPrefix     = "alex_node_"
	sessionCookiePrefix = "alex_ses_"
	ephemeralRunPrefix  = "run-mcp:"
)

// HashSecret computes an irreversible SHA-256 hex digest for credential storage.
func HashSecret(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func randomSecret(prefix string) (string, error) {
	buf := make([]byte, tokenRandomBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("vault.random_secret: %w", err)
	}
	return prefix + base64.RawURLEncoding.EncodeToString(buf), nil
}

// AuthService manages hashed access tokens, sessions, and per-node credentials.
type AuthService struct {
	repo domain.AuthRepo
	now  func() time.Time
}

// NewAuthService creates an AuthService backed by a domain.AuthRepo.
func NewAuthService(repo domain.AuthRepo) *AuthService {
	return &AuthService{
		repo: repo,
		now:  func() time.Time { return time.Now().UTC() },
	}
}

// IssuedAccessToken carries a newly created access token's metadata and one-time plaintext secret.
type IssuedAccessToken struct {
	Record domain.AccessTokenRecord
	Token  string
}

// CreateAccessToken validates name and scopes, persists a hashed access token, and returns its record and one-time plaintext.
func (a *AuthService) CreateAccessToken(ctx context.Context, scope domain.AuthScope, name string, scopes []string, ttl time.Duration) (IssuedAccessToken, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > maxTokenNameLen {
		return IssuedAccessToken{}, fmt.Errorf("token name must be 1-%d bytes: %w", maxTokenNameLen, domain.ErrInvalidInput)
	}
	if ttl < 0 {
		return IssuedAccessToken{}, fmt.Errorf("ttl must not be negative: %w", domain.ErrInvalidInput)
	}
	cleaned, err := normalizeScopes(scopes)
	if err != nil {
		return IssuedAccessToken{}, err
	}
	raw, err := randomSecret(accessTokenPrefix)
	if err != nil {
		return IssuedAccessToken{}, err
	}
	now := a.now()
	var exp *time.Time
	if ttl > 0 {
		t := now.Add(ttl)
		exp = &t
	}
	rec := domain.AccessTokenRecord{
		ID:        domain.NewID(),
		TenantID:  scope.TenantID,
		UserID:    scope.UserID,
		Name:      name,
		TokenHash: HashSecret(raw),
		Scopes:    cleaned,
		ExpiresAt: exp,
		CreatedAt: now,
	}
	if err := a.repo.CreateAccessToken(ctx, rec); err != nil {
		return IssuedAccessToken{}, fmt.Errorf("vault.create_access_token: %w", err)
	}
	return IssuedAccessToken{Record: rec, Token: raw}, nil
}

// CreateRunAccessToken issues and persists an ephemeral hashed per-run MCP access token
// together with its immutable RunMCPCapability snapshot so constraints survive Hub restarts.
func (a *AuthService) CreateRunAccessToken(ctx context.Context, scope domain.AuthScope, capability domain.RunMCPCapability, ttl time.Duration) (IssuedAccessToken, error) {
	capability.RunID = strings.TrimSpace(capability.RunID)
	if capability.RunID == "" {
		return IssuedAccessToken{}, fmt.Errorf("run_id is required for run access token: %w", domain.ErrInvalidInput)
	}
	if len(domain.AllowedVisibilities(capability.Visibility)) == 0 {
		return IssuedAccessToken{}, fmt.Errorf("invalid run token visibility %q: %w", capability.Visibility, domain.ErrInvalidInput)
	}
	if ttl <= 0 {
		return IssuedAccessToken{}, fmt.Errorf("run token ttl must be positive: %w", domain.ErrInvalidInput)
	}
	mcpScope := "mcp:" + string(capability.Visibility)
	cleaned, err := normalizeScopes([]string{mcpScope})
	if err != nil {
		return IssuedAccessToken{}, err
	}
	raw, err := randomSecret(accessTokenPrefix)
	if err != nil {
		return IssuedAccessToken{}, err
	}
	now := a.now()
	exp := now.Add(ttl)
	capCopy := capability
	if capability.AllowedTools != nil {
		capCopy.AllowedTools = append([]string(nil), capability.AllowedTools...)
	}
	rec := domain.AccessTokenRecord{
		ID:            domain.NewID(),
		TenantID:      scope.TenantID,
		UserID:        scope.UserID,
		Name:          ephemeralRunPrefix + capability.RunID,
		TokenHash:     HashSecret(raw),
		Scopes:        cleaned,
		RunCapability: &capCopy,
		ExpiresAt:     &exp,
		CreatedAt:     now,
	}
	if err := a.repo.CreateAccessToken(ctx, rec); err != nil {
		return IssuedAccessToken{}, fmt.Errorf("vault.create_run_access_token: %w", err)
	}
	return IssuedAccessToken{Record: rec, Token: raw}, nil
}

// IssueAccessToken creates a new hashed access token for scope and returns the plaintext once.
func (a *AuthService) IssueAccessToken(ctx context.Context, scope domain.AuthScope, name string, scopes []string, ttl time.Duration) (string, error) {
	if len(scopes) == 0 {
		scopes = []string{ScopeAll}
	}
	issued, err := a.CreateAccessToken(ctx, scope, name, scopes, ttl)
	if err != nil {
		return "", err
	}
	return issued.Token, nil
}

// Scope constants for explicit token capability whitelisting.
const (
	ScopeAll             = "*"
	ScopeAPIFull         = "api:full"
	ScopeChannelBridge   = "channel:bridge"
	ScopeEventsIngest    = "events:ingest"
	ScopeMCPPrivate      = "mcp:private"
	ScopeMCPSpace        = "mcp:space"
	ScopeMCPExternalSafe = "mcp:external_safe"
)

func isValidScope(sc string) bool {
	switch sc {
	case ScopeAll, ScopeAPIFull, ScopeChannelBridge, ScopeEventsIngest, ScopeMCPPrivate, ScopeMCPSpace, ScopeMCPExternalSafe:
		return true
	default:
		return false
	}
}

func normalizeScopes(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return []string{ScopeAPIFull}, nil
	}
	out := make([]string, 0, len(raw))
	for _, s := range raw {
		sc := strings.TrimSpace(s)
		if !isValidScope(sc) {
			return nil, fmt.Errorf("unknown token scope %q: %w", sc, domain.ErrInvalidInput)
		}
		if !slices.Contains(out, sc) {
			out = append(out, sc)
		}
	}
	return out, nil
}

// IsEphemeralRunToken reports whether a token name designates an auto-minted per-run MCP token.
func IsEphemeralRunToken(name string) bool {
	return strings.HasPrefix(name, ephemeralRunPrefix)
}

// HasScope reports whether granted includes "*" or an exact match for any of required.
func HasScope(granted []string, required ...string) bool {
	if slices.Contains(granted, ScopeAll) {
		return true
	}
	for _, req := range required {
		if req != "" && slices.Contains(granted, req) {
			return true
		}
	}
	return false
}

// AuthenticateBearer validates a raw Bearer token and returns its AuthScope.
func (a *AuthService) AuthenticateBearer(ctx context.Context, rawToken string) (domain.AuthScope, error) {
	scope, _, err := a.AuthenticateBearerWithScopes(ctx, rawToken)
	return scope, err
}

// AuthenticateBearerWithScopes validates a raw Bearer token and returns both its AuthScope and granted scopes.
func (a *AuthService) AuthenticateBearerWithScopes(ctx context.Context, rawToken string) (domain.AuthScope, []string, error) {
	rec, err := a.AuthenticateBearerRecord(ctx, rawToken)
	if err != nil {
		return domain.AuthScope{}, nil, err
	}
	return domain.AuthScope{TenantID: rec.TenantID, UserID: rec.UserID}, rec.Scopes, nil
}

// AuthenticateBearerRecord validates a raw Bearer token and returns the underlying token record.
func (a *AuthService) AuthenticateBearerRecord(ctx context.Context, rawToken string) (domain.AccessTokenRecord, error) {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" {
		return domain.AccessTokenRecord{}, domain.ErrUnauthorized
	}
	rec, err := a.repo.GetAccessTokenByHash(ctx, HashSecret(rawToken))
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return domain.AccessTokenRecord{}, domain.ErrUnauthorized
		}
		return domain.AccessTokenRecord{}, fmt.Errorf("vault.auth_bearer: %w", err)
	}
	if rec.RevokedAt != nil {
		return domain.AccessTokenRecord{}, domain.ErrUnauthorized
	}
	if rec.ExpiresAt != nil && a.now().After(*rec.ExpiresAt) {
		return domain.AccessTokenRecord{}, domain.ErrUnauthorized
	}
	return rec, nil
}

// LoginOptions configures browser session lifetime and audit metadata on token login.
// The zero value issues a persistent 30-day cached browser session.
type LoginOptions struct {
	Ephemeral bool
	UserAgent string
	ClientIP  string
}

// SessionIssued carries a newly minted browser session secret and CSRF token.
type SessionIssued struct {
	SessionID     string
	AccessTokenID string
	SessionToken  string
	CSRFToken     string
	ExpiresAt     time.Time
	Persistent    bool
	Scope         domain.AuthScope
}

// SessionInfo describes an authenticated browser session returned on session inspection.
type SessionInfo struct {
	SessionID     string
	AccessTokenID string
	CSRFToken     string
	CreatedAt     time.Time
	ExpiresAt     time.Time
	Scope         domain.AuthScope
}

// LoginWithToken exchanges a full-API Access Token for an opaque browser session and CSRF token.
// Scoped tokens such as mcp:external_safe or run-scoped mcp:private are rejected to prevent elevation.
func (a *AuthService) LoginWithToken(ctx context.Context, rawAccessToken string, opts LoginOptions) (SessionIssued, error) {
	rec, err := a.AuthenticateBearerRecord(ctx, rawAccessToken)
	if err != nil {
		return SessionIssued{}, err
	}
	if !HasScope(rec.Scopes, ScopeAPIFull) {
		return SessionIssued{}, fmt.Errorf("token lacks interactive login scope: %w", domain.ErrForbidden)
	}
	scope := domain.AuthScope{TenantID: rec.TenantID, UserID: rec.UserID}
	return a.IssueSessionForScope(ctx, scope, rec.ID, opts)
}

// IssueSessionForScope mints a browser session cookie and CSRF token for an already-verified owner AuthScope
// (used by LoginWithToken and verified owner SSO callbacks such as Feishu WebView OAuth).
func (a *AuthService) IssueSessionForScope(ctx context.Context, scope domain.AuthScope, accessTokenID string, opts LoginOptions) (SessionIssued, error) {
	if strings.TrimSpace(scope.TenantID) == "" || strings.TrimSpace(scope.UserID) == "" {
		return SessionIssued{}, domain.ErrUnauthorized
	}
	sessionTok, err := randomSecret(sessionCookiePrefix)
	if err != nil {
		return SessionIssued{}, err
	}
	csrfTok, err := randomSecret("csrf_")
	if err != nil {
		return SessionIssued{}, err
	}
	now := a.now()
	ttl := defaultSessionTTL
	if opts.Ephemeral {
		ttl = ephemeralSessionTTL
	}
	exp := now.Add(ttl)
	sessionID := domain.NewID()
	if err := a.repo.CreateSession(ctx, domain.SessionRecord{
		ID:            sessionID,
		TenantID:      scope.TenantID,
		UserID:        scope.UserID,
		AccessTokenID: strings.TrimSpace(accessTokenID),
		SessionHash:   HashSecret(sessionTok),
		CSRFToken:     csrfTok,
		UserAgent:     truncateASCII(strings.TrimSpace(opts.UserAgent), maxUserAgentLen),
		ClientIP:      truncateASCII(strings.TrimSpace(opts.ClientIP), maxClientIPLen),
		ExpiresAt:     exp,
		CreatedAt:     now,
	}); err != nil {
		return SessionIssued{}, fmt.Errorf("vault.issue_session: %w", err)
	}
	return SessionIssued{
		SessionID:     sessionID,
		AccessTokenID: strings.TrimSpace(accessTokenID),
		SessionToken:  sessionTok,
		CSRFToken:     csrfTok,
		ExpiresAt:     exp,
		Persistent:    !opts.Ephemeral,
		Scope:         scope,
	}, nil
}

// InspectSession validates a browser session cookie and returns its metadata and CSRF token.
func (a *AuthService) InspectSession(ctx context.Context, rawSessionToken string) (SessionInfo, error) {
	if strings.TrimSpace(rawSessionToken) == "" {
		return SessionInfo{}, domain.ErrUnauthorized
	}
	rec, err := a.repo.GetSessionByHash(ctx, HashSecret(rawSessionToken))
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return SessionInfo{}, domain.ErrUnauthorized
		}
		return SessionInfo{}, fmt.Errorf("vault.inspect_session: %w", err)
	}
	if rec.RevokedAt != nil || a.now().After(rec.ExpiresAt) {
		return SessionInfo{}, domain.ErrUnauthorized
	}
	return SessionInfo{
		SessionID:     rec.ID,
		AccessTokenID: rec.AccessTokenID,
		CSRFToken:     rec.CSRFToken,
		CreatedAt:     rec.CreatedAt,
		ExpiresAt:     rec.ExpiresAt,
		Scope:         domain.AuthScope{TenantID: rec.TenantID, UserID: rec.UserID},
	}, nil
}

// AuthenticateSession validates a browser session cookie and optionally verifies the CSRF header.
func (a *AuthService) AuthenticateSession(ctx context.Context, rawSessionToken, csrfHeader string, requireCSRF bool) (domain.AuthScope, error) {
	info, err := a.InspectSession(ctx, rawSessionToken)
	if err != nil {
		return domain.AuthScope{}, err
	}
	if requireCSRF && subtle.ConstantTimeCompare([]byte(info.CSRFToken), []byte(csrfHeader)) != 1 {
		return domain.AuthScope{}, domain.ErrForbidden
	}
	return info.Scope, nil
}

// GetAccessTokenByID returns one access token belonging to scope by its ID in O(1).
func (a *AuthService) GetAccessTokenByID(ctx context.Context, scope domain.AuthScope, tokenID string) (domain.AccessTokenRecord, error) {
	tokenID = strings.TrimSpace(tokenID)
	if tokenID == "" {
		return domain.AccessTokenRecord{}, domain.ErrNotFound
	}
	return a.repo.GetAccessTokenByID(ctx, scope, tokenID)
}

// ListAccessTokens returns access tokens belonging to scope (newest first), filtering ephemeral run tokens in SQL.
func (a *AuthService) ListAccessTokens(ctx context.Context, scope domain.AuthScope, includeEphemeral bool) ([]domain.AccessTokenRecord, error) {
	all, err := a.repo.ListAccessTokens(ctx, scope, includeEphemeral, 500)
	if err != nil {
		return nil, fmt.Errorf("vault.list_access_tokens: %w", err)
	}
	if includeEphemeral {
		return all, nil
	}
	filtered := make([]domain.AccessTokenRecord, 0, len(all))
	for _, rec := range all {
		if !IsEphemeralRunToken(rec.Name) {
			filtered = append(filtered, rec)
		}
	}
	return filtered, nil
}

// PurgeExpiredEphemeralAccessTokens deletes old revoked/expired per-run MCP tokens in bounded batches.
func (a *AuthService) PurgeExpiredEphemeralAccessTokens(ctx context.Context, scope domain.AuthScope, retention time.Duration, limit int) (int64, error) {
	if retention < 0 {
		retention = 0
	}
	cutoff := a.now().Add(-retention)
	n, err := a.repo.PurgeExpiredEphemeralAccessTokens(ctx, scope, cutoff, limit)
	if err != nil {
		return 0, fmt.Errorf("vault.purge_ephemeral_access_tokens: %w", err)
	}
	return n, nil
}

// RevokeAccessToken revokes tokenID and cascades revocation to every active browser session issued from it.
func (a *AuthService) RevokeAccessToken(ctx context.Context, scope domain.AuthScope, tokenID string) (int64, error) {
	tokenID = strings.TrimSpace(tokenID)
	if tokenID == "" {
		return 0, fmt.Errorf("token_id required: %w", domain.ErrInvalidInput)
	}
	cascaded, err := a.repo.RevokeAccessToken(ctx, scope, tokenID, a.now())
	if err != nil {
		return 0, fmt.Errorf("vault.revoke_access_token: %w", err)
	}
	return cascaded, nil
}

// ListSessions returns browser sessions belonging to scope (newest first).
func (a *AuthService) ListSessions(ctx context.Context, scope domain.AuthScope, includeInactive bool) ([]domain.SessionRecord, error) {
	all, err := a.repo.ListSessions(ctx, scope)
	if err != nil {
		return nil, fmt.Errorf("vault.list_sessions: %w", err)
	}
	if includeInactive {
		return all, nil
	}
	now := a.now()
	active := make([]domain.SessionRecord, 0, len(all))
	for _, rec := range all {
		if rec.RevokedAt == nil && !now.After(rec.ExpiresAt) {
			active = append(active, rec)
		}
	}
	return active, nil
}

// RevokeSessionByID revokes one browser session within scope.
func (a *AuthService) RevokeSessionByID(ctx context.Context, scope domain.AuthScope, sessionID string) error {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return fmt.Errorf("session_id required: %w", domain.ErrInvalidInput)
	}
	if err := a.repo.RevokeSessionByID(ctx, scope, sessionID, a.now()); err != nil {
		return fmt.Errorf("vault.revoke_session: %w", err)
	}
	return nil
}

// RevokeAllSessions revokes every active browser session within scope, optionally keeping the caller's session token.
func (a *AuthService) RevokeAllSessions(ctx context.Context, scope domain.AuthScope, keepRawSessionToken string) (int64, error) {
	var exceptHash string
	if raw := strings.TrimSpace(keepRawSessionToken); raw != "" {
		exceptHash = HashSecret(raw)
	}
	n, err := a.repo.RevokeAllSessions(ctx, scope, exceptHash, a.now())
	if err != nil {
		return 0, fmt.Errorf("vault.revoke_all_sessions: %w", err)
	}
	return n, nil
}

func truncateASCII(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	// Back off to a valid UTF-8 rune boundary.
	for maxBytes > 0 && (s[maxBytes]&0xc0) == 0x80 {
		maxBytes--
	}
	return s[:maxBytes]
}

// Logout revokes an active browser session server-side.
func (a *AuthService) Logout(ctx context.Context, rawSessionToken string) error {
	rawSessionToken = strings.TrimSpace(rawSessionToken)
	if rawSessionToken == "" {
		return domain.ErrUnauthorized
	}
	if err := a.repo.RevokeSession(ctx, HashSecret(rawSessionToken), a.now()); err != nil && !errors.Is(err, domain.ErrNotFound) {
		return fmt.Errorf("vault.logout: %w", err)
	}
	return nil
}

// RevokeNode revokes active credentials for nodeID within scope.TenantID.
func (a *AuthService) RevokeNode(ctx context.Context, scope domain.AuthScope, nodeID string) error {
	if strings.TrimSpace(nodeID) == "" {
		return fmt.Errorf("node_id required: %w", domain.ErrInvalidInput)
	}
	return a.repo.RevokeNodeCredential(ctx, scope, nodeID, a.now())
}

// CreatePairingToken generates a single-use short-lived token to pair one Node.
func (a *AuthService) CreatePairingToken(ctx context.Context, scope domain.AuthScope, nodeName string, ttl time.Duration) (string, time.Time, error) {
	if ttl <= 0 {
		ttl = defaultPairingTTL
	}
	raw, err := randomSecret(pairingTokenPrefix)
	if err != nil {
		return "", time.Time{}, err
	}
	now := a.now()
	exp := now.Add(ttl)
	if err := a.repo.CreatePairingToken(ctx, domain.PairingToken{
		ID:        domain.NewID(),
		TenantID:  scope.TenantID,
		UserID:    scope.UserID,
		TokenHash: HashSecret(raw),
		NodeName:  nodeName,
		ExpiresAt: exp,
		CreatedAt: now,
	}); err != nil {
		return "", time.Time{}, fmt.Errorf("vault.create_pairing_token: %w", err)
	}
	return raw, exp, nil
}

// ExchangePairingToken consumes a one-time pairing token and mints a revocable per-node token.
func (a *AuthService) ExchangePairingToken(ctx context.Context, rawPairingToken, nodeID string) (string, domain.AuthScope, error) {
	if strings.TrimSpace(nodeID) == "" {
		return "", domain.AuthScope{}, fmt.Errorf("node_id required: %w", domain.ErrInvalidInput)
	}
	pt, err := a.repo.ConsumePairingToken(ctx, HashSecret(strings.TrimSpace(rawPairingToken)), a.now())
	if err != nil {
		return "", domain.AuthScope{}, err
	}
	rawNodeToken, err := randomSecret(nodeTokenPrefix)
	if err != nil {
		return "", domain.AuthScope{}, err
	}
	if err := a.repo.SaveNodeCredential(ctx, domain.NodeCredential{
		ID:        domain.NewID(),
		TenantID:  pt.TenantID,
		NodeID:    nodeID,
		TokenHash: HashSecret(rawNodeToken),
		CreatedAt: a.now(),
	}); err != nil {
		return "", domain.AuthScope{}, fmt.Errorf("vault.save_node_cred: %w", err)
	}
	return rawNodeToken, domain.AuthScope{TenantID: pt.TenantID, UserID: pt.UserID}, nil
}

// AuthenticateNode verifies a per-node credential token and returns (nodeID, tenantID).
func (a *AuthService) AuthenticateNode(ctx context.Context, rawNodeToken string) (string, string, error) {
	rawNodeToken = strings.TrimSpace(rawNodeToken)
	if rawNodeToken == "" {
		return "", "", domain.ErrUnauthorized
	}
	cred, err := a.repo.GetNodeCredentialByHash(ctx, HashSecret(rawNodeToken))
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return "", "", domain.ErrUnauthorized
		}
		return "", "", fmt.Errorf("vault.auth_node: %w", err)
	}
	if cred.RevokedAt != nil {
		return "", "", domain.ErrUnauthorized
	}
	return cred.NodeID, cred.TenantID, nil
}
