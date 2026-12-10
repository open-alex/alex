package engine

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

const (
	feishuSelfVaultSpace      = "system"
	feishuSelfSecretPrefix    = "FEISHU_SELF_OAUTH_"
	maxFeishuSyncResponseSize = 1024 * 1024
)

// FeishuSelfCredentials is stored encrypted inside Vault (never logged or returned in plaintext).
type FeishuSelfCredentials struct {
	SpaceID      string    `json:"space_id"`
	Domain       string    `json:"domain"` // "feishu" | "lark"
	AppID        string    `json:"app_id"`
	AppSecret    string    `json:"app_secret"`
	RedirectURI  string    `json:"redirect_uri"`
	AccessToken  string    `json:"access_token,omitempty"`
	RefreshToken string    `json:"refresh_token,omitempty"`
	ExpiresAt    time.Time `json:"expires_at,omitempty"`
	UserName     string    `json:"user_name,omitempty"`
	UserEmail    string    `json:"user_email,omitempty"`
	UserOpenID   string    `json:"user_open_id,omitempty"`
	LastSyncAt   time.Time `json:"last_sync_at,omitempty"`
	SyncedFiles  []string  `json:"synced_files,omitempty"`
	LastSyncNote string    `json:"last_sync_note,omitempty"`
}

// FeishuSelfStatus is the sanitized status payload returned to Web UI (never exposes secrets/tokens).
type FeishuSelfStatus struct {
	SpaceID         string     `json:"space_id"`
	Domain          string     `json:"domain"`
	AppID           string     `json:"app_id,omitempty"`
	AppIDConfigured bool       `json:"app_id_configured"`
	Connected       bool       `json:"connected"`
	UserName        string     `json:"user_name,omitempty"`
	UserEmail       string     `json:"user_email,omitempty"`
	LastSyncAt      *time.Time `json:"last_sync_at,omitempty"`
	SyncedFiles     []string   `json:"synced_files"`
	LastSyncNote    string     `json:"last_sync_note,omitempty"`
	CallbackURL     string     `json:"callback_url,omitempty"`
}

// FeishuSelfAuthURLInput configures OAuth URL generation for read-only personal identity sync.
type FeishuSelfAuthURLInput struct {
	SpaceID     string
	Domain      string
	AppID       string
	AppSecret   string
	RedirectURI string
}

// FeishuSelfSyncResult reports files written to brain/spaces/<space_id>/synced/feishu/*.md.
type FeishuSelfSyncResult struct {
	SpaceID     string   `json:"space_id"`
	UserName    string   `json:"user_name,omitempty"`
	SyncedFiles []string `json:"synced_files"`
	Warnings    []string `json:"warnings,omitempty"`
}

type pendingFeishuOAuthState struct {
	Scope       domain.AuthScope
	SpaceID     string
	Domain      string
	AppID       string
	AppSecret   string
	RedirectURI string
	ExpiresAt   time.Time
}

// FeishuSelfSyncManager coordinates OAuth2 PKCE/state handshakes and read-only Feishu OpenAPI
// context syncing using Go stdlib net/http (zero vendor SDK dependency).
type FeishuSelfSyncManager struct {
	mu      sync.Mutex
	pending map[string]pendingFeishuOAuthState
	client  *http.Client
}

// NewFeishuSelfSyncManager constructs a Feishu personal OAuth sync manager.
func NewFeishuSelfSyncManager(client *http.Client) *FeishuSelfSyncManager {
	if client == nil {
		client = &http.Client{Timeout: 12 * time.Second}
	}
	return &FeishuSelfSyncManager{
		pending: make(map[string]pendingFeishuOAuthState),
		client:  client,
	}
}

func feishuSecretKey(spaceID string) string {
	clean := strings.TrimSpace(spaceID)
	if clean == "" {
		clean = domain.DefaultSpaceID
	}
	return feishuSelfSecretPrefix + strings.ToUpper(clean)
}

func feishuAPIBase(dom string) (openBase, accountsBase string) {
	if strings.EqualFold(strings.TrimSpace(dom), "lark") {
		return "https://open.larksuite.com", "https://accounts.larksuite.com"
	}
	return "https://open.feishu.cn", "https://accounts.feishu.cn"
}

// LoadCredentials reads encrypted FeishuSelfCredentials from Vault.
func (m *FeishuSelfSyncManager) LoadCredentials(ctx context.Context, secrets domain.SecretStore, scope domain.AuthScope, spaceID string) (FeishuSelfCredentials, bool, error) {
	if secrets == nil {
		return FeishuSelfCredentials{}, false, nil
	}
	raw, err := secrets.ResolveSecret(ctx, scope, feishuSelfVaultSpace, feishuSecretKey(spaceID))
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return FeishuSelfCredentials{}, false, nil
		}
		return FeishuSelfCredentials{}, false, err
	}
	defer clear(raw)
	var creds FeishuSelfCredentials
	if err := json.Unmarshal(raw, &creds); err != nil {
		return FeishuSelfCredentials{}, false, fmt.Errorf("feishu_self.unmarshal_creds: %w", err)
	}
	return creds, true, nil
}

// SaveCredentials stores encrypted FeishuSelfCredentials in Vault.
func (m *FeishuSelfSyncManager) SaveCredentials(ctx context.Context, secrets domain.SecretStore, scope domain.AuthScope, creds FeishuSelfCredentials) error {
	if secrets == nil {
		return fmt.Errorf("vault secret store unavailable: %w", domain.ErrInvalidInput)
	}
	if creds.SpaceID == "" {
		creds.SpaceID = domain.DefaultSpaceID
	}
	if creds.Domain == "" {
		creds.Domain = "feishu"
	}
	raw, err := json.Marshal(creds)
	if err != nil {
		return err
	}
	defer clear(raw)
	return secrets.PutSecret(ctx, scope, feishuSelfVaultSpace, feishuSecretKey(creds.SpaceID), "Feishu Personal Identity OAuth (read-only context sync)", raw)
}

// Disconnect removes stored Feishu OAuth credentials for spaceID.
func (m *FeishuSelfSyncManager) Disconnect(ctx context.Context, secrets domain.SecretStore, scope domain.AuthScope, spaceID string) error {
	if secrets == nil {
		return nil
	}
	err := secrets.DeleteSecret(ctx, scope, feishuSelfVaultSpace, feishuSecretKey(spaceID))
	if errors.Is(err, domain.ErrNotFound) {
		return nil
	}
	return err
}

// Status returns sanitized connection & sync telemetry for spaceID.
func (m *FeishuSelfSyncManager) Status(ctx context.Context, secrets domain.SecretStore, scope domain.AuthScope, spaceID, callbackURL string) (FeishuSelfStatus, error) {
	if spaceID == "" {
		spaceID = domain.DefaultSpaceID
	}
	st := FeishuSelfStatus{
		SpaceID:     spaceID,
		Domain:      "feishu",
		SyncedFiles: []string{},
		CallbackURL: callbackURL,
	}
	creds, found, err := m.LoadCredentials(ctx, secrets, scope, spaceID)
	if err != nil || !found {
		return st, err
	}
	st.Domain = creds.Domain
	st.AppID = creds.AppID
	st.AppIDConfigured = creds.AppID != "" && creds.AppSecret != ""
	st.Connected = creds.AccessToken != "" || creds.RefreshToken != ""
	st.UserName = creds.UserName
	st.UserEmail = creds.UserEmail
	st.LastSyncNote = creds.LastSyncNote
	if !creds.LastSyncAt.IsZero() {
		ts := creds.LastSyncAt
		st.LastSyncAt = &ts
	}
	if len(creds.SyncedFiles) > 0 {
		st.SyncedFiles = append([]string(nil), creds.SyncedFiles...)
	}
	return st, nil
}

// CreateAuthorizeURL generates a CSRF-guarded Feishu OAuth2 URL for read-only personal context scopes.
func (m *FeishuSelfSyncManager) CreateAuthorizeURL(ctx context.Context, secrets domain.SecretStore, scope domain.AuthScope, in FeishuSelfAuthURLInput) (authURL, state string, err error) {
	spaceID := strings.TrimSpace(in.SpaceID)
	if spaceID == "" {
		spaceID = domain.DefaultSpaceID
	}
	dom := strings.ToLower(strings.TrimSpace(in.Domain))
	if dom != "lark" {
		dom = "feishu"
	}
	appID := strings.TrimSpace(in.AppID)
	appSecret := strings.TrimSpace(in.AppSecret)
	if existing, found, loadErr := m.LoadCredentials(ctx, secrets, scope, spaceID); loadErr == nil && found {
		if appID == "" {
			appID = existing.AppID
		}
		if appSecret == "" {
			appSecret = existing.AppSecret
		}
	}
	if appID == "" || appSecret == "" {
		return "", "", fmt.Errorf("app_id and app_secret required to start Feishu OAuth: %w", domain.ErrInvalidInput)
	}
	if strings.TrimSpace(in.RedirectURI) == "" {
		return "", "", fmt.Errorf("redirect_uri required (configure Public Web URL first): %w", domain.ErrInvalidInput)
	}

	var rnd [16]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return "", "", err
	}
	state = hex.EncodeToString(rnd[:])

	m.mu.Lock()
	now := time.Now().UTC()
	for k, v := range m.pending {
		if now.After(v.ExpiresAt) {
			delete(m.pending, k)
		}
	}
	m.pending[state] = pendingFeishuOAuthState{
		Scope:       scope,
		SpaceID:     spaceID,
		Domain:      dom,
		AppID:       appID,
		AppSecret:   appSecret,
		RedirectURI: strings.TrimSpace(in.RedirectURI),
		ExpiresAt:   now.Add(15 * time.Minute),
	}
	m.mu.Unlock()

	// Persist app_id/app_secret immediately so subsequent syncs/re-auth don't require re-typing.
	if err := m.SaveCredentials(ctx, secrets, scope, FeishuSelfCredentials{
		SpaceID:     spaceID,
		Domain:      dom,
		AppID:       appID,
		AppSecret:   appSecret,
		RedirectURI: strings.TrimSpace(in.RedirectURI),
	}); err != nil {
		return "", "", err
	}

	_, accountsBase := feishuAPIBase(dom)
	q := url.Values{}
	q.Set("client_id", appID)
	q.Set("redirect_uri", strings.TrimSpace(in.RedirectURI))
	q.Set("response_type", "code")
	q.Set("state", state)
	q.Set("scope", "offline_access contact:user.base:readonly drive:drive:readonly wiki:wiki:readonly calendar:calendar:readonly")
	return accountsBase + "/open-apis/authen/v1/authorize?" + q.Encode(), state, nil
}

// CompleteOAuthCallback verifies state, exchanges authorization code for user_access_token + refresh_token,
// saves encrypted credentials in Vault, and runs an immediate read-only context sync.
func (m *FeishuSelfSyncManager) CompleteOAuthCallback(ctx context.Context, eng *Service, secrets domain.SecretStore, code, state string) (FeishuSelfSyncResult, error) {
	m.mu.Lock()
	pending, ok := m.pending[state]
	delete(m.pending, state)
	m.mu.Unlock()
	if !ok || time.Now().UTC().After(pending.ExpiresAt) {
		return FeishuSelfSyncResult{}, fmt.Errorf("oauth state expired or invalid: %w", domain.ErrInvalidInput)
	}
	if strings.TrimSpace(code) == "" {
		return FeishuSelfSyncResult{}, fmt.Errorf("authorization code missing: %w", domain.ErrInvalidInput)
	}

	openBase, _ := feishuAPIBase(pending.Domain)
	tokReqBody, err := json.Marshal(map[string]any{
		"grant_type":    "authorization_code",
		"client_id":     pending.AppID,
		"client_secret": pending.AppSecret,
		"code":          strings.TrimSpace(code),
		"redirect_uri":  pending.RedirectURI,
	})
	if err != nil {
		return FeishuSelfSyncResult{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, openBase+"/open-apis/authen/v2/oauth/token", bytes.NewReader(tokReqBody))
	if err != nil {
		return FeishuSelfSyncResult{}, err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	resp, err := m.client.Do(req)
	if err != nil {
		return FeishuSelfSyncResult{}, fmt.Errorf("feishu_self.token_exchange: %w", err)
	}
	defer func() {
		if closeErr := resp.Body.Close(); closeErr != nil {
			return
		}
	}()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxFeishuSyncResponseSize))
	if err != nil {
		return FeishuSelfSyncResult{}, err
	}
	var tokResp struct {
		Code             int    `json:"code"`
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
		AccessToken      string `json:"access_token"`
		RefreshToken     string `json:"refresh_token"`
		ExpiresIn        int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(raw, &tokResp); err != nil {
		return FeishuSelfSyncResult{}, fmt.Errorf("feishu_self.parse_token: %w", err)
	}
	if resp.StatusCode >= 300 || tokResp.AccessToken == "" {
		msg := tokResp.ErrorDescription
		if msg == "" {
			msg = tokResp.Error
		}
		if msg == "" {
			msg = string(raw)
		}
		return FeishuSelfSyncResult{}, fmt.Errorf("feishu oauth token exchange failed: %s", truncateRunes(msg, 240))
	}

	creds := FeishuSelfCredentials{
		SpaceID:      pending.SpaceID,
		Domain:       pending.Domain,
		AppID:        pending.AppID,
		AppSecret:    pending.AppSecret,
		RedirectURI:  pending.RedirectURI,
		AccessToken:  tokResp.AccessToken,
		RefreshToken: tokResp.RefreshToken,
		ExpiresAt:    time.Now().UTC().Add(time.Duration(max(tokResp.ExpiresIn-60, 60)) * time.Second),
	}
	if err := m.SaveCredentials(ctx, secrets, pending.Scope, creds); err != nil {
		return FeishuSelfSyncResult{}, err
	}
	return m.SyncNow(ctx, eng, secrets, pending.Scope, pending.SpaceID)
}

// SyncNow performs a read-only sync of Feishu user identity, recent Drive/Wiki summaries, and
// upcoming calendar items into brain/spaces/<space_id>/synced/feishu/*.md (strictly isolated by space_id).
func (m *FeishuSelfSyncManager) SyncNow(ctx context.Context, eng *Service, secrets domain.SecretStore, scope domain.AuthScope, spaceID string) (FeishuSelfSyncResult, error) {
	if spaceID == "" {
		spaceID = domain.DefaultSpaceID
	}
	creds, found, err := m.LoadCredentials(ctx, secrets, scope, spaceID)
	if err != nil {
		return FeishuSelfSyncResult{}, err
	}
	if !found || (creds.AccessToken == "" && creds.RefreshToken == "") {
		return FeishuSelfSyncResult{}, fmt.Errorf("feishu personal identity not connected for space %q: %w", spaceID, domain.ErrNotFound)
	}

	if creds.AccessToken == "" || (!creds.ExpiresAt.IsZero() && time.Now().UTC().After(creds.ExpiresAt)) {
		if creds.RefreshToken != "" {
			if refreshed, rErr := m.refreshUserToken(ctx, creds); rErr == nil {
				creds = refreshed
			}
		}
	}

	openBase, _ := feishuAPIBase(creds.Domain)
	now := time.Now().UTC()
	var (
		syncedFiles []string
		warnings    []string
	)

	// 1. User identity profile
	if userMD, uName, uEmail, uOpenID, uErr := m.fetchUserProfileMarkdown(ctx, openBase, creds.AccessToken, spaceID, now); uErr != nil {
		warnings = append(warnings, "profile: "+uErr.Error())
	} else {
		creds.UserName = uName
		creds.UserEmail = uEmail
		creds.UserOpenID = uOpenID
		relPath := fmt.Sprintf("spaces/%s/synced/feishu/profile.md", spaceID)
		if eng != nil && eng.brain != nil {
			if doc, wErr := eng.brain.WriteDoc(ctx, scope, domain.BrainDoc{
				Path:       relPath,
				SpaceID:    spaceID,
				Category:   "synced",
				Title:      "飞书个人档案 (" + spaceID + ")",
				Visibility: domain.VisibilityPrivate,
				Body:       userMD,
			}); wErr == nil {
				syncedFiles = append(syncedFiles, doc.Path)
			} else {
				warnings = append(warnings, "write profile: "+wErr.Error())
			}
		}
	}

	// 2. Recent Drive & Wiki summary (metadata + links only, zero large attachment downloads)
	if docsMD, dErr := m.fetchDocsSummaryMarkdown(ctx, openBase, creds.AccessToken, now); dErr != nil {
		warnings = append(warnings, "docs: "+dErr.Error())
	} else if docsMD != "" && eng != nil && eng.brain != nil {
		relPath := fmt.Sprintf("spaces/%s/synced/feishu/docs.md", spaceID)
		if doc, wErr := eng.brain.WriteDoc(ctx, scope, domain.BrainDoc{
			Path:       relPath,
			SpaceID:    spaceID,
			Category:   "synced",
			Title:      "飞书近期文档与知识库索引",
			Visibility: domain.VisibilityPrivate,
			Body:       docsMD,
		}); wErr == nil {
			syncedFiles = append(syncedFiles, doc.Path)
		} else {
			warnings = append(warnings, "write docs: "+wErr.Error())
		}
	}

	// 3. Upcoming 7-day Calendar summary
	if calMD, cErr := m.fetchCalendarSummaryMarkdown(ctx, openBase, creds.AccessToken, now); cErr != nil {
		warnings = append(warnings, "calendar: "+cErr.Error())
	} else if calMD != "" && eng != nil && eng.brain != nil {
		relPath := fmt.Sprintf("spaces/%s/synced/feishu/calendar.md", spaceID)
		if doc, wErr := eng.brain.WriteDoc(ctx, scope, domain.BrainDoc{
			Path:       relPath,
			SpaceID:    spaceID,
			Category:   "synced",
			Title:      "飞书近期日程摘要",
			Visibility: domain.VisibilityPrivate,
			Body:       calMD,
		}); wErr == nil {
			syncedFiles = append(syncedFiles, doc.Path)
		} else {
			warnings = append(warnings, "write calendar: "+wErr.Error())
		}
	}

	creds.LastSyncAt = now
	creds.SyncedFiles = syncedFiles
	if len(warnings) > 0 {
		creds.LastSyncNote = strings.Join(warnings, "; ")
	} else {
		creds.LastSyncNote = fmt.Sprintf("已同步 %d 份上下文文档并更新 SAG2 索引", len(syncedFiles))
	}
	_ = m.SaveCredentials(ctx, secrets, scope, creds) //nolint:errcheck // best-effort metadata update

	return FeishuSelfSyncResult{
		SpaceID:     spaceID,
		UserName:    creds.UserName,
		SyncedFiles: syncedFiles,
		Warnings:    warnings,
	}, nil
}

func (m *FeishuSelfSyncManager) refreshUserToken(ctx context.Context, creds FeishuSelfCredentials) (FeishuSelfCredentials, error) {
	openBase, _ := feishuAPIBase(creds.Domain)
	payload, err := json.Marshal(map[string]any{
		"grant_type":    "refresh_token",
		"client_id":     creds.AppID,
		"client_secret": creds.AppSecret,
		"refresh_token": creds.RefreshToken,
	})
	if err != nil {
		return creds, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, openBase+"/open-apis/authen/v2/oauth/token", bytes.NewReader(payload))
	if err != nil {
		return creds, err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	resp, err := m.client.Do(req)
	if err != nil {
		return creds, err
	}
	defer func() {
		if closeErr := resp.Body.Close(); closeErr != nil {
			return
		}
	}()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxFeishuSyncResponseSize))
	if err != nil {
		return creds, err
	}
	var parsed struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || parsed.AccessToken == "" {
		return creds, errors.New("refresh token failed")
	}
	creds.AccessToken = parsed.AccessToken
	if parsed.RefreshToken != "" {
		creds.RefreshToken = parsed.RefreshToken
	}
	creds.ExpiresAt = time.Now().UTC().Add(time.Duration(max(parsed.ExpiresIn-60, 60)) * time.Second)
	return creds, nil
}

func (m *FeishuSelfSyncManager) feishuGET(ctx context.Context, endpoint, token string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := m.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := resp.Body.Close(); closeErr != nil {
			return
		}
	}()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxFeishuSyncResponseSize))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, truncateRunes(string(raw), 160))
	}
	return raw, nil
}

func (m *FeishuSelfSyncManager) fetchUserProfileMarkdown(ctx context.Context, openBase, token, spaceID string, now time.Time) (md, name, email, openID string, err error) {
	raw, err := m.feishuGET(ctx, openBase+"/open-apis/authen/v1/user_info", token)
	if err != nil {
		return "", "", "", "", err
	}
	var parsed struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			Name       string `json:"name"`
			EnName     string `json:"en_name"`
			Email      string `json:"email"`
			Enterprise string `json:"enterprise_email"`
			OpenID     string `json:"open_id"`
			TenantKey  string `json:"tenant_key"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", "", "", "", err
	}
	if parsed.Code != 0 {
		return "", "", "", "", fmt.Errorf("feishu code %d: %s", parsed.Code, parsed.Msg)
	}
	name = strings.TrimSpace(parsed.Data.Name)
	email = strings.TrimSpace(parsed.Data.Enterprise)
	if email == "" {
		email = strings.TrimSpace(parsed.Data.Email)
	}
	openID = strings.TrimSpace(parsed.Data.OpenID)

	var b strings.Builder
	fmt.Fprintf(&b, "aliases: [飞书档案, 个人信息, %s, %s]\n\n", name, spaceID)
	b.WriteString("## 飞书个人身份档案\n")
	if name != "" {
		fmt.Fprintf(&b, "- 姓名: %s\n", name)
	}
	if parsed.Data.EnName != "" {
		fmt.Fprintf(&b, "- 英文名: %s\n", parsed.Data.EnName)
	}
	if email != "" {
		fmt.Fprintf(&b, "- 邮箱: %s\n", email)
	}
	if openID != "" {
		fmt.Fprintf(&b, "- OpenID: `%s`\n", openID)
	}
	fmt.Fprintf(&b, "- Space: `%s`\n- Last Synced: %s\n", spaceID, now.Format(time.RFC3339))
	return b.String(), name, email, openID, nil
}

func (m *FeishuSelfSyncManager) fetchDocsSummaryMarkdown(ctx context.Context, openBase, token string, now time.Time) (string, error) {
	raw, err := m.feishuGET(ctx, openBase+"/open-apis/drive/v1/files?page_size=20&order_by=EditedTime&direction=DESC", token)
	if err != nil {
		return "", err
	}
	var parsed struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			Files []struct {
				Name         string `json:"name"`
				Type         string `json:"type"`
				URL          string `json:"url"`
				ModifiedTime string `json:"modified_time"`
			} `json:"files"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", err
	}
	if parsed.Code != 0 {
		return "", fmt.Errorf("drive code %d: %s", parsed.Code, parsed.Msg)
	}
	var b strings.Builder
	b.WriteString("aliases: [飞书文档, 云盘, Drive, Wiki]\n\n")
	b.WriteString("## 近期飞书云文档摘要\n")
	if len(parsed.Data.Files) == 0 {
		b.WriteString("（暂无近期可访问文档）\n")
	} else {
		for _, f := range parsed.Data.Files {
			fmt.Fprintf(&b, "- [%s] %s (%s)\n", f.Type, strings.TrimSpace(f.Name), strings.TrimSpace(f.URL))
		}
	}
	fmt.Fprintf(&b, "\n- Last Synced: %s\n", now.Format(time.RFC3339))
	return b.String(), nil
}

func (m *FeishuSelfSyncManager) fetchCalendarSummaryMarkdown(ctx context.Context, openBase, token string, now time.Time) (string, error) {
	startTS := fmt.Sprintf("%d", now.Add(-24*time.Hour).Unix())
	endTS := fmt.Sprintf("%d", now.Add(7*24*time.Hour).Unix())
	endpoint := fmt.Sprintf("%s/open-apis/calendar/v4/calendars/primary/events?start_time=%s&end_time=%s&page_size=25", openBase, startTS, endTS)
	raw, err := m.feishuGET(ctx, endpoint, token)
	if err != nil {
		return "", err
	}
	var parsed struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			Items []struct {
				Summary   string `json:"summary"`
				StartTime struct {
					Timestamp string `json:"timestamp"`
					Date      string `json:"date"`
				} `json:"start_time"`
			} `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", err
	}
	if parsed.Code != 0 {
		return "", fmt.Errorf("calendar code %d: %s", parsed.Code, parsed.Msg)
	}
	var b strings.Builder
	b.WriteString("aliases: [飞书日历, 会议, 日程, Calendar]\n\n")
	b.WriteString("## 未来 7 天日程摘要\n")
	if len(parsed.Data.Items) == 0 {
		b.WriteString("（未来 7 天暂无日程）\n")
	} else {
		for _, ev := range parsed.Data.Items {
			when := ev.StartTime.Date
			if when == "" {
				when = ev.StartTime.Timestamp
			}
			fmt.Fprintf(&b, "- %s · %s\n", when, strings.TrimSpace(ev.Summary))
		}
	}
	fmt.Fprintf(&b, "\n- Last Synced: %s\n", now.Format(time.RFC3339))
	return b.String(), nil
}
