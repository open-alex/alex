package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/vault"
)

const (
	feishuSSOStateTTL     = 5 * time.Minute
	feishuSSOMaxStates    = 256
	feishuSSOHTTPTimeout  = 15 * time.Second
	feishuSSOMaxRespBytes = 1 * 1024 * 1024
	feishuSSOStateCookie  = "alex_feishu_sso_state"
)

type feishuSSOPending struct {
	InstanceID  string
	InstanceKey string
	Brand       string
	AppID       string
	OwnerOpenID string
	Scope       domain.AuthScope
	Next        string
	ExpiresAt   time.Time
}

type feishuSSOProvider struct {
	InstanceID  string
	InstanceKey string
	Brand       string
	AppID       string
	AppSecret   string
	OwnerOpenID string
	Scope       domain.AuthScope
}

func (s *Server) feishuSSOCallbackURL(r *http.Request) string {
	s.settingsMu.RLock()
	pub := strings.TrimRight(strings.TrimSpace(s.publicWebURL), "/")
	s.settingsMu.RUnlock()
	if pub != "" {
		return pub + "/api/v1/auth/feishu/callback"
	}
	scheme := "http"
	if s.shouldUseSecureCookie(r) {
		scheme = "https"
	}
	host := r.Host
	if host == "" {
		host = "127.0.0.1:9740"
	}
	return fmt.Sprintf("%s://%s/api/v1/auth/feishu/callback", scheme, host)
}

func (s *Server) resolveFeishuSSOProvider(ctx context.Context) (*feishuSSOProvider, error) {
	if s.store == nil || s.secrets == nil {
		return nil, domain.ErrNotFound
	}
	resolver, ok := s.secrets.(interface {
		ResolveSecret(ctx context.Context, scope domain.AuthScope, spaceID, name string) ([]byte, error)
	})
	if !ok {
		return nil, domain.ErrNotFound
	}
	scope := domain.DefaultAuthScope()
	items, err := s.store.Channels().ListChannelInstances(ctx, scope)
	if err != nil {
		return nil, err
	}
	for _, inst := range items {
		if !inst.Enabled || !strings.EqualFold(inst.PluginID, "feishu") {
			continue
		}
		var cfg map[string]any
		if len(inst.ConfigJSON) > 0 {
			if err := json.Unmarshal(inst.ConfigJSON, &cfg); err != nil {
				continue
			}
		}
		appID := stringMapField(cfg, "app_id")
		ownerOpenID := stringMapField(cfg, "owner_open_id")
		brand := stringMapField(cfg, "brand")
		if appID == "" || ownerOpenID == "" {
			continue
		}
		secName := domain.ChannelSecretName(inst.PluginID, inst.InstanceKey, "app_secret")
		instScope := domain.AuthScope{TenantID: inst.TenantID, UserID: inst.OwnerUserID}
		secretBytes, sErr := resolver.ResolveSecret(ctx, instScope, domain.ReservedChannelSecretSpace, secName)
		if sErr != nil || len(bytes.TrimSpace(secretBytes)) == 0 {
			continue
		}
		return &feishuSSOProvider{
			InstanceID:  inst.ID,
			InstanceKey: inst.InstanceKey,
			Brand:       strings.TrimSpace(brand),
			AppID:       appID,
			AppSecret:   strings.TrimSpace(string(secretBytes)),
			OwnerOpenID: ownerOpenID,
			Scope:       instScope,
		}, nil
	}
	return nil, domain.ErrNotFound
}

func (s *Server) handleFeishuSSOStatus(w http.ResponseWriter, r *http.Request) {
	prov, err := s.resolveFeishuSSOProvider(r.Context())
	enabled := err == nil && prov != nil
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":      enabled,
		"callback_url": s.feishuSSOCallbackURL(r),
	})
}

func (s *Server) handleFeishuSSOStart(w http.ResponseWriter, r *http.Request) {
	ip := s.resolveClientIP(r)
	if !s.allowLogin(ip) {
		s.metrics.SecurityDenials.WithLabelValues("login_rate_limit").Inc()
		writeJSONError(w, http.StatusTooManyRequests, "too many login attempts")
		return
	}
	prov, err := s.resolveFeishuSSOProvider(r.Context())
	if err != nil || prov == nil {
		writeJSONError(w, http.StatusNotFound, "feishu sso is not configured")
		return
	}
	state, err := randomHexState(24)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "generate oauth state failed")
		return
	}
	nextPath := sanitizeRelativeNext(r.URL.Query().Get("next"))
	now := time.Now().UTC()

	s.feishuSSOMu.Lock()
	if s.feishuSSOStates == nil {
		s.feishuSSOStates = make(map[string]feishuSSOPending)
	}
	for k, v := range s.feishuSSOStates {
		if now.After(v.ExpiresAt) {
			delete(s.feishuSSOStates, k)
		}
	}
	if len(s.feishuSSOStates) >= feishuSSOMaxStates {
		s.feishuSSOMu.Unlock()
		writeJSONError(w, http.StatusTooManyRequests, "too many pending sso logins")
		return
	}
	s.feishuSSOStates[state] = feishuSSOPending{
		InstanceID:  prov.InstanceID,
		InstanceKey: prov.InstanceKey,
		Brand:       prov.Brand,
		AppID:       prov.AppID,
		OwnerOpenID: prov.OwnerOpenID,
		Scope:       prov.Scope,
		Next:        nextPath,
		ExpiresAt:   now.Add(feishuSSOStateTTL),
	}
	s.feishuSSOMu.Unlock()

	base := feishuOpenAPIBase(prov.Brand)
	callbackURL := s.feishuSSOCallbackURL(r)
	authURL := fmt.Sprintf(
		"%s/open-apis/authen/v1/authorize?app_id=%s&redirect_uri=%s&state=%s",
		base,
		url.QueryEscape(prov.AppID),
		url.QueryEscape(callbackURL),
		url.QueryEscape(state),
	)
	http.SetCookie(w, &http.Cookie{
		Name:     feishuSSOStateCookie,
		Value:    state,
		Path:     "/api/v1/auth/feishu/callback",
		HttpOnly: true,
		Secure:   s.shouldUseSecureCookie(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(feishuSSOStateTTL.Seconds()),
	})
	http.Redirect(w, r, authURL, http.StatusFound)
}

func (s *Server) handleFeishuSSOCallback(w http.ResponseWriter, r *http.Request) {
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	state := strings.TrimSpace(r.URL.Query().Get("state"))
	http.SetCookie(w, &http.Cookie{
		Name:     feishuSSOStateCookie,
		Value:    "",
		Path:     "/api/v1/auth/feishu/callback",
		HttpOnly: true,
		Secure:   s.shouldUseSecureCookie(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
	if code == "" || state == "" {
		writeFeishuSSOErrorPage(w, http.StatusBadRequest, "缺少飞书授权参数（code / state）。")
		return
	}
	stateCookie, ckErr := r.Cookie(feishuSSOStateCookie)
	if ckErr != nil || subtle.ConstantTimeCompare([]byte(stateCookie.Value), []byte(state)) != 1 {
		s.metrics.SecurityDenials.WithLabelValues("feishu_sso_csrf").Inc()
		writeFeishuSSOErrorPage(w, http.StatusForbidden, "登录请求校验失败（CSRF 状态不匹配），请重新发起登录。")
		return
	}
	s.feishuSSOMu.Lock()
	pending, ok := s.feishuSSOStates[state]
	delete(s.feishuSSOStates, state)
	s.feishuSSOMu.Unlock()
	if !ok || time.Now().UTC().After(pending.ExpiresAt) {
		writeFeishuSSOErrorPage(w, http.StatusBadRequest, "登录状态已过期，请返回重试。")
		return
	}

	prov, err := s.resolveFeishuSSOProvider(r.Context())
	if err != nil || prov == nil || prov.InstanceID != pending.InstanceID {
		writeFeishuSSOErrorPage(w, http.StatusForbidden, "飞书登录配置已变更，请重试。")
		return
	}

	openID, err := s.exchangeFeishuSSOOpenID(r.Context(), prov, code)
	if err != nil {
		writeFeishuSSOErrorPage(w, http.StatusUnauthorized, "飞书身份校验失败："+err.Error())
		return
	}
	if subtle.ConstantTimeCompare([]byte(openID), []byte(pending.OwnerOpenID)) != 1 {
		s.metrics.SecurityDenials.WithLabelValues("feishu_sso_owner_mismatch").Inc()
		writeFeishuSSOErrorPage(w, http.StatusForbidden, "仅已绑定的 Owner 飞书账号可登录此 Alex 实例。")
		return
	}

	sess, err := s.auth.IssueSessionForScope(r.Context(), pending.Scope, "", vault.LoginOptions{
		Ephemeral: false,
		UserAgent: r.UserAgent(),
		ClientIP:  s.resolveClientIP(r),
	})
	if err != nil {
		writeFeishuSSOErrorPage(w, http.StatusInternalServerError, "签发会话失败，请改用 Access Token 登录。")
		return
	}
	cookie := &http.Cookie{
		Name:     sessionCookieName,
		Value:    sess.SessionToken,
		Path:     "/",
		HttpOnly: true,
		Secure:   s.shouldUseSecureCookie(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(time.Until(sess.ExpiresAt).Seconds()),
	}
	http.SetCookie(w, cookie)
	http.Redirect(w, r, sanitizeRelativeNext(pending.Next), http.StatusFound)
}

func (s *Server) exchangeFeishuSSOOpenID(ctx context.Context, prov *feishuSSOProvider, code string) (string, error) {
	if s.feishuSSOExchange != nil {
		return s.feishuSSOExchange(ctx, prov, code)
	}
	base := feishuOpenAPIBase(prov.Brand)
	client := &http.Client{Timeout: feishuSSOHTTPTimeout}

	appToken, err := fetchFeishuAppAccessToken(ctx, client, base, prov.AppID, prov.AppSecret)
	if err != nil {
		return "", err
	}
	userAccessToken, err := exchangeFeishuOIDCToken(ctx, client, base, appToken, code)
	if err != nil {
		return "", err
	}
	return fetchFeishuUserOpenID(ctx, client, base, userAccessToken)
}

func fetchFeishuAppAccessToken(ctx context.Context, client *http.Client, base, appID, appSecret string) (string, error) {
	body, err := json.Marshal(map[string]string{
		"app_id":     appID,
		"app_secret": appSecret,
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/open-apis/auth/v3/app_access_token/internal", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }() //nolint:errcheck // read-only HTTP response body
	raw, err := io.ReadAll(io.LimitReader(resp.Body, feishuSSOMaxRespBytes))
	if err != nil {
		return "", err
	}
	var out struct {
		Code           int    `json:"code"`
		Msg            string `json:"msg"`
		AppAccessToken string `json:"app_access_token"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", err
	}
	if out.Code != 0 || strings.TrimSpace(out.AppAccessToken) == "" {
		return "", fmt.Errorf("app_access_token error %d: %s", out.Code, out.Msg)
	}
	return out.AppAccessToken, nil
}

func exchangeFeishuOIDCToken(ctx context.Context, client *http.Client, base, appToken, code string) (string, error) {
	body, err := json.Marshal(map[string]string{
		"grant_type": "authorization_code",
		"code":       code,
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/open-apis/authen/v1/oidc/access_token", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("Authorization", "Bearer "+appToken)
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }() //nolint:errcheck // read-only HTTP response body
	raw, err := io.ReadAll(io.LimitReader(resp.Body, feishuSSOMaxRespBytes))
	if err != nil {
		return "", err
	}
	var out struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			AccessToken string `json:"access_token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", err
	}
	if out.Code != 0 || strings.TrimSpace(out.Data.AccessToken) == "" {
		return "", fmt.Errorf("oidc token error %d: %s", out.Code, out.Msg)
	}
	return out.Data.AccessToken, nil
}

func fetchFeishuUserOpenID(ctx context.Context, client *http.Client, base, userAccessToken string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/open-apis/authen/v1/user_info", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+userAccessToken)
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }() //nolint:errcheck // read-only HTTP response body
	raw, err := io.ReadAll(io.LimitReader(resp.Body, feishuSSOMaxRespBytes))
	if err != nil {
		return "", err
	}
	var out struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			OpenID string `json:"open_id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", err
	}
	if out.Code != 0 || strings.TrimSpace(out.Data.OpenID) == "" {
		return "", fmt.Errorf("user_info error %d: %s", out.Code, out.Msg)
	}
	return strings.TrimSpace(out.Data.OpenID), nil
}

func stringMapField(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	if v, ok := m[key].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

func feishuOpenAPIBase(brand string) string {
	if strings.EqualFold(strings.TrimSpace(brand), "lark") {
		return "https://open.larksuite.com"
	}
	return "https://open.feishu.cn"
}

func sanitizeRelativeNext(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || !strings.HasPrefix(s, "/") || strings.HasPrefix(s, "//") || strings.ContainsAny(s, "\r\n") {
		return "/"
	}
	return s
}

func randomHexState(nBytes int) (string, error) {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", errors.New("crypto random unavailable")
	}
	return hex.EncodeToString(buf), nil
}

func writeFeishuSSOErrorPage(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf( //nolint:errcheck // best-effort error page render
		w,
		`<!doctype html><html><body style="font-family:system-ui,-apple-system,sans-serif;background:#111215;color:#f3f4f6;padding:36px;max-width:480px;margin:0 auto"><h2 style="font-size:16px;margin:0 0 12px">飞书登录未完成</h2><p style="font-size:13.5px;color:#d1d5db;line-height:1.6">%s</p><p style="margin-top:20px"><a href="/" style="color:#60a5fa;text-decoration:none">返回 Alex 登录页 →</a></p></body></html>`,
		html.EscapeString(msg),
	)
}
