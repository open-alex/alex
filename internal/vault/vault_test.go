package vault_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/fsroot"
	"github.com/open-alex/alex/internal/store/sqlite"
	"github.com/open-alex/alex/internal/vault"
)

func TestVaultAuthAndNodePairing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "alex.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	auth := vault.NewAuthService(st.Auth())
	scope := domain.DefaultAuthScope()

	// Access token lifecycle.
	tok, err := auth.IssueAccessToken(ctx, scope, "owner-cli", []string{"*"}, time.Hour)
	if err != nil {
		t.Fatalf("IssueAccessToken: %v", err)
	}
	gotScope, err := auth.AuthenticateBearer(ctx, tok)
	if err != nil || gotScope != scope {
		t.Fatalf("AuthenticateBearer got %+v err=%v", gotScope, err)
	}

	// Browser session + CSRF enforcement + InspectSession + server-side Logout.
	sess, err := auth.LoginWithToken(ctx, tok, vault.LoginOptions{UserAgent: "TestAgent/1.0", ClientIP: "203.0.113.7"})
	if err != nil {
		t.Fatalf("LoginWithToken: %v", err)
	}
	if !sess.Persistent || sess.AccessTokenID == "" {
		t.Fatalf("expected persistent session bound to access token, got %+v", sess)
	}
	info, err := auth.InspectSession(ctx, sess.SessionToken)
	if err != nil || info.CSRFToken != sess.CSRFToken || info.AccessTokenID != sess.AccessTokenID {
		t.Fatalf("InspectSession got %+v err=%v", info, err)
	}
	if _, err := auth.AuthenticateSession(ctx, sess.SessionToken, "wrong-csrf", true); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for wrong CSRF, got %v", err)
	}
	if got, err := auth.AuthenticateSession(ctx, sess.SessionToken, sess.CSRFToken, true); err != nil || got != scope {
		t.Fatalf("expected valid session, got %+v err=%v", got, err)
	}
	if err := auth.Logout(ctx, sess.SessionToken); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	if _, err := auth.AuthenticateSession(ctx, sess.SessionToken, sess.CSRFToken, false); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expected logged-out session to fail with ErrUnauthorized, got %v", err)
	}

	// Token creation, ephemeral filtering, and atomic cascade session revocation.
	webIssued, err := auth.CreateAccessToken(ctx, scope, "web-remote", []string{vault.ScopeAPIFull}, 0)
	if err != nil {
		t.Fatalf("CreateAccessToken: %v", err)
	}
	if _, err := auth.CreateAccessToken(ctx, scope, "bad-scope", []string{"root:god"}, 0); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for unknown scope, got %v", err)
	}
	webSess1, err := auth.LoginWithToken(ctx, webIssued.Token, vault.LoginOptions{})
	if err != nil {
		t.Fatalf("LoginWithToken web1: %v", err)
	}
	webSess2, err := auth.LoginWithToken(ctx, webIssued.Token, vault.LoginOptions{Ephemeral: true})
	if err != nil || webSess2.Persistent {
		t.Fatalf("LoginWithToken web2 ephemeral: got %+v err=%v", webSess2, err)
	}
	ownerSess, err := auth.LoginWithToken(ctx, tok, vault.LoginOptions{})
	if err != nil {
		t.Fatalf("LoginWithToken owner: %v", err)
	}
	if _, err := auth.IssueAccessToken(ctx, scope, "run-mcp:run-1", []string{vault.ScopeMCPPrivate}, time.Hour); err != nil {
		t.Fatalf("IssueAccessToken run-mcp: %v", err)
	}
	visibleToks, err := auth.ListAccessTokens(ctx, scope, false)
	if err != nil || len(visibleToks) != 2 {
		t.Fatalf("ListAccessTokens(includeEphemeral=false) got %d err=%v", len(visibleToks), err)
	}
	allToks, err := auth.ListAccessTokens(ctx, scope, true)
	if err != nil || len(allToks) != 3 {
		t.Fatalf("ListAccessTokens(includeEphemeral=true) got %d err=%v", len(allToks), err)
	}
	cascaded, err := auth.RevokeAccessToken(ctx, scope, webIssued.Record.ID)
	if err != nil || cascaded != 2 {
		t.Fatalf("RevokeAccessToken expected 2 cascaded sessions, got %d err=%v", cascaded, err)
	}
	if _, err := auth.AuthenticateBearer(ctx, webIssued.Token); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expected revoked bearer token unauthorized, got %v", err)
	}
	if _, err := auth.AuthenticateSession(ctx, webSess1.SessionToken, webSess1.CSRFToken, false); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expected cascaded session 1 unauthorized, got %v", err)
	}
	if _, err := auth.AuthenticateSession(ctx, webSess2.SessionToken, webSess2.CSRFToken, false); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expected cascaded session 2 unauthorized, got %v", err)
	}
	if _, err := auth.AuthenticateSession(ctx, ownerSess.SessionToken, ownerSess.CSRFToken, false); err != nil {
		t.Fatalf("unrelated owner session must stay valid, got %v", err)
	}
	if n, err := auth.RevokeAllSessions(ctx, scope, ownerSess.SessionToken); err != nil || n != 0 {
		t.Fatalf("RevokeAllSessions keeping current: n=%d err=%v", n, err)
	}
	if err := auth.RevokeSessionByID(ctx, scope, ownerSess.SessionID); err != nil {
		t.Fatalf("RevokeSessionByID: %v", err)
	}

	// Restricted MCP tokens must NOT be able to mint interactive browser sessions.
	extTok, err := auth.IssueAccessToken(ctx, scope, "ext-bot", []string{vault.ScopeMCPExternalSafe}, time.Hour)
	if err != nil {
		t.Fatalf("IssueAccessToken external_safe: %v", err)
	}
	if _, err := auth.LoginWithToken(ctx, extTok, vault.LoginOptions{}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden logging in with external_safe token, got %v", err)
	}
	runTok, err := auth.IssueAccessToken(ctx, scope, "run-mcp", []string{vault.ScopeMCPPrivate}, time.Hour)
	if err != nil {
		t.Fatalf("IssueAccessToken mcp:private: %v", err)
	}
	if _, err := auth.LoginWithToken(ctx, runTok, vault.LoginOptions{}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden logging in with run-scoped mcp:private token, got %v", err)
	}

	// Single-use pairing token -> revocable per-node credential (tenant-scoped).
	pairTok, _, err := auth.CreatePairingToken(ctx, scope, "remote-node-1", 5*time.Minute)
	if err != nil {
		t.Fatalf("CreatePairingToken: %v", err)
	}
	nodeTok, _, err := auth.ExchangePairingToken(ctx, pairTok, "node-mbp")
	if err != nil {
		t.Fatalf("ExchangePairingToken: %v", err)
	}
	if _, _, err := auth.ExchangePairingToken(ctx, pairTok, "node-mbp-2"); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expected reused pairing token to fail with ErrUnauthorized, got %v", err)
	}
	nodeID, tenantID, err := auth.AuthenticateNode(ctx, nodeTok)
	if err != nil || nodeID != "node-mbp" || tenantID != scope.TenantID {
		t.Fatalf("AuthenticateNode got (%q, %q) err=%v", nodeID, tenantID, err)
	}
	otherScope := domain.AuthScope{TenantID: "other-tenant", UserID: "u2"}
	if err := st.Auth().RevokeNodeCredential(ctx, otherScope, "node-mbp", time.Now().UTC()); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected cross-tenant RevokeNodeCredential to return ErrNotFound, got %v", err)
	}
	if err := st.Auth().RevokeNodeCredential(ctx, scope, "node-mbp", time.Now().UTC()); err != nil {
		t.Fatalf("RevokeNodeCredential: %v", err)
	}
	if _, _, err := auth.AuthenticateNode(ctx, nodeTok); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expected revoked node cred to fail with ErrUnauthorized, got %v", err)
	}
}

func TestVaultXChaCha20AADScopeBinding(t *testing.T) {
	t.Parallel()
	key, err := vault.GenerateMasterKey()
	if err != nil {
		t.Fatalf("GenerateMasterKey: %v", err)
	}
	sealed, err := vault.EncryptSecret(key, []byte("super-secret-value"), "default", "work", "prod_api_key")
	if err != nil {
		t.Fatalf("EncryptSecret: %v", err)
	}
	plain, err := vault.DecryptSecret(key, sealed, "default", "work", "prod_api_key")
	if err != nil || string(plain) != "super-secret-value" {
		t.Fatalf("DecryptSecret got %q err=%v", string(plain), err)
	}
	// Attempting to decrypt work secret under personal space must fail.
	if _, err := vault.DecryptSecret(key, sealed, "default", "personal", "prod_api_key"); !errors.Is(err, vault.ErrDecryptFailed) {
		t.Fatalf("expected ErrDecryptFailed on cross-space AAD mismatch, got %v", err)
	}
	// Delimiter injection in AAD segments must be rejected.
	if _, err := vault.EncryptSecret(key, []byte("val"), "default", "a|b", "c"); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for pipe delimiter in space_id, got %v", err)
	}
}

func TestFileSecretStoreRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	home, err := fsroot.ResolveHome(t.TempDir())
	if err != nil {
		t.Fatalf("ResolveHome: %v", err)
	}
	hubRoot, err := home.OpenHub("default", true)
	if err != nil {
		t.Fatalf("OpenHub: %v", err)
	}
	defer func() { _ = hubRoot.Close() }()

	store, err := vault.OpenFileSecretStore(hubRoot)
	if err != nil {
		t.Fatalf("OpenFileSecretStore: %v", err)
	}
	scope := domain.DefaultAuthScope()
	if err := store.PutSecret(ctx, scope, "work", "feishu_app_secret", "Feishu bot secret", []byte("sec-123")); err != nil {
		t.Fatalf("PutSecret: %v", err)
	}
	list, err := store.ListSecrets(ctx, scope, "work")
	if err != nil || len(list) != 1 || list[0].Name != "feishu_app_secret" {
		t.Fatalf("ListSecrets got %+v err=%v", list, err)
	}
	plain, err := store.ResolveSecret(ctx, scope, "work", "feishu_app_secret")
	if err != nil || string(plain) != "sec-123" {
		t.Fatalf("ResolveSecret got %q err=%v", string(plain), err)
	}
	if _, err := store.ResolveSecret(ctx, scope, "personal", "feishu_app_secret"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for wrong space, got %v", err)
	}
	if err := store.DeleteSecret(ctx, scope, "work", "feishu_app_secret"); err != nil {
		t.Fatalf("DeleteSecret: %v", err)
	}
}

func TestRunAccessTokenPersistsCapabilityAcrossRestartAndRevokesByRunID(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "alex.db")
	st, err := sqlite.Open(ctx, dbPath, obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	scope := domain.DefaultAuthScope()
	auth1 := vault.NewAuthService(st.Auth())
	issued, err := auth1.CreateRunAccessToken(ctx, scope, domain.RunMCPCapability{
		RunID:                  "run-persist-1",
		ThreadID:               "th-1",
		TurnID:                 "turn-1",
		MatterID:               "m-1",
		SpaceID:                "work",
		AgentID:                "work-coder",
		Visibility:             domain.VisibilitySpace,
		AllowedToolsRestricted: true,
		AllowedTools:           []string{"alex_context_search"},
	}, time.Hour)
	if err != nil {
		t.Fatalf("CreateRunAccessToken: %v", err)
	}
	_ = st.Close()

	// Re-open database and AuthService to simulate Hub restart.
	st2, err := sqlite.Open(ctx, dbPath, obs.NewMetrics())
	if err != nil {
		t.Fatalf("reopen sqlite: %v", err)
	}
	defer func() { _ = st2.Close() }()
	auth2 := vault.NewAuthService(st2.Auth())
	rec, err := auth2.AuthenticateBearerRecord(ctx, issued.Token)
	if err != nil {
		t.Fatalf("AuthenticateBearerRecord after restart: %v", err)
	}
	if rec.RunCapability == nil || rec.RunCapability.RunID != "run-persist-1" || rec.RunCapability.SpaceID != "work" ||
		rec.RunCapability.Visibility != domain.VisibilitySpace || !rec.RunCapability.AllowedToolsRestricted ||
		len(rec.RunCapability.AllowedTools) != 1 || rec.RunCapability.AllowedTools[0] != "alex_context_search" {
		t.Fatalf("unexpected persisted RunCapability: %+v", rec.RunCapability)
	}
	if n, err := st2.Auth().RevokeAccessTokenByRunID(ctx, scope, "run-persist-1", time.Now().UTC()); err != nil || n != 1 {
		t.Fatalf("RevokeAccessTokenByRunID got n=%d err=%v", n, err)
	}
	if _, err := auth2.AuthenticateBearerRecord(ctx, issued.Token); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized after run token revocation, got %v", err)
	}
}
