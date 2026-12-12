package server

import (
	"fmt"
	"html"
	"net/http"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
)

type feishuSelfAuthURLRequest struct {
	SpaceID     string `json:"space_id"`
	Domain      string `json:"domain"`
	AppID       string `json:"app_id"`
	AppSecret   string `json:"app_secret"`
	RedirectURI string `json:"redirect_uri"`
}

type feishuSelfSyncRequest struct {
	SpaceID string `json:"space_id"`
}

type sedimentThreadRequest struct {
	Archive         bool `json:"archive"`
	CascadeChildren bool `json:"cascade_children"`
}

func (s *Server) feishuSelfCallbackURL(r *http.Request) string {
	s.settingsMu.RLock()
	pub := strings.TrimRight(strings.TrimSpace(s.publicWebURL), "/")
	s.settingsMu.RUnlock()
	if pub != "" {
		return pub + "/api/v1/integrations/feishu-self/callback"
	}
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	host := r.Host
	if host == "" {
		host = "127.0.0.1:9740"
	}
	return fmt.Sprintf("%s://%s/api/v1/integrations/feishu-self/callback", scheme, host)
}

func (s *Server) handleFeishuSelfStatus(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	spaceID := strings.TrimSpace(r.URL.Query().Get("space_id"))
	if spaceID == "" {
		spaceID = s.engine.ResolveDefaultSpaceID(r.Context(), scope)
	}
	st, err := s.feishuSelf.Status(r.Context(), s.secrets, scope, spaceID, s.feishuSelfCallbackURL(r))
	if err != nil {
		writeFrontDeskErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleFeishuSelfAuthURL(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req feishuSelfAuthURLRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	redirectURI := strings.TrimSpace(req.RedirectURI)
	if redirectURI == "" {
		redirectURI = s.feishuSelfCallbackURL(r)
	}
	authURL, state, err := s.feishuSelf.CreateAuthorizeURL(r.Context(), s.secrets, scope, engine.FeishuSelfAuthURLInput{
		SpaceID:     req.SpaceID,
		Domain:      req.Domain,
		AppID:       req.AppID,
		AppSecret:   req.AppSecret,
		RedirectURI: redirectURI,
	})
	if err != nil {
		writeFrontDeskErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"authorize_url": authURL,
		"callback_url":  redirectURI,
		"state":         state,
	})
}

func (s *Server) handleFeishuSelfCallback(w http.ResponseWriter, r *http.Request) {
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	state := strings.TrimSpace(r.URL.Query().Get("state"))
	res, err := s.feishuSelf.CompleteOAuthCallback(r.Context(), s.engine, s.secrets, code, state)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = fmt.Fprintf(w, `<!doctype html><html><body style="font-family:system-ui;background:#0e0f12;color:#f3f4f6;padding:40px"><h2>飞书个人身份授权失败</h2><p>%s</p><p><a href="/" style="color:#60a5fa">返回 Alex</a></p></body></html>`, html.EscapeString(err.Error())) //nolint:errcheck // best-effort HTML callback response
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprintf(w, `<!doctype html><html><body style="font-family:system-ui;background:#0e0f12;color:#f3f4f6;padding:40px"><h2>飞书个人身份已连接并完成首次只读同步</h2><p>用户：%s · 空间：%s · 已同步 %d 份上下文文件</p><p><a href="/" style="color:#60a5fa">返回 Alex 工作台</a></p><script>setTimeout(function(){window.location.href="/";},1800);</script></body></html>`, html.EscapeString(res.UserName), html.EscapeString(res.SpaceID), len(res.SyncedFiles)) //nolint:errcheck // best-effort HTML callback response
}

func (s *Server) handleFeishuSelfSync(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req feishuSelfSyncRequest
	if err := readJSON(w, r, &req); err != nil && !strings.Contains(err.Error(), "EOF") {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	res, err := s.feishuSelf.SyncNow(r.Context(), s.engine, s.secrets, scope, req.SpaceID)
	if err != nil {
		writeFrontDeskErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleFeishuSelfDisconnect(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	spaceID := strings.TrimSpace(r.URL.Query().Get("space_id"))
	if spaceID == "" {
		spaceID = s.engine.ResolveDefaultSpaceID(r.Context(), scope)
	}
	if err := s.feishuSelf.Disconnect(r.Context(), s.secrets, scope, spaceID); err != nil {
		writeFrontDeskErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"disconnected": true, "space_id": spaceID})
}

func (s *Server) handleSedimentThread(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	threadID := strings.TrimSpace(r.PathValue("id"))
	if threadID == "" {
		writeJSONError(w, http.StatusBadRequest, "thread id required")
		return
	}
	var req sedimentThreadRequest
	if err := readJSON(w, r, &req); err != nil && !strings.Contains(err.Error(), "EOF") {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	res, err := s.engine.SedimentThreadWithOptions(r.Context(), scope, threadID, req.Archive, req.CascadeChildren)
	if err != nil {
		writeFrontDeskErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
