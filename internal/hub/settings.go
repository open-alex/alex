package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/sag2"
	"github.com/open-alex/alex/internal/say"

	"gopkg.in/yaml.v3"
)

// Direct loopback is a machine boundary, not a remote authentication mechanism.
// Require an explicit browser client, exact origin on writes, and no proxy hop.
func localWeb(r *http.Request) bool {
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil || !peer.Addr().Unmap().IsLoopback() || r.Header.Get("X-Alex-Web") != "1" {
		return false
	}
	host := r.Host
	if h, _, e := net.SplitHostPort(host); e == nil {
		host = h
	}
	if host != "localhost" && host != "127.0.0.1" && host != "::1" {
		return false
	}
	for _, k := range []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Real-IP", "X-Forwarded-Proto"} {
		if r.Header.Get(k) != "" {
			return false
		}
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
		return false
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	origin := r.Header.Get("Origin")
	return (origin == "" && r.Method == "GET") || origin == scheme+"://"+r.Host
}

// webOwner marks a request that ownerBrowserRequest accepted, either on this
// machine or after signing in to the private site.
const webOwner = "web-owner"

// verifiedOwner is the only test for "is this the owner". Reject an empty
// binding first. Without a bound Feishu account feishuOwnerBinding is empty
// too, so the CLI, triggers and strangers would otherwise match it.
func (h *Hub) verifiedOwner(ctx context.Context, binding string) bool {
	return binding != "" && (binding == webOwner || binding == feishuOwnerBinding(h.GetFeishuConfig(ctx)))
}

// The private site signs in the same owner through the HTTPS gate. Neither
// proxy headers nor a staging operator token can confer this authority.
func (h *Hub) ownerBrowserRequest(r *http.Request) bool {
	if localWeb(r) {
		return h.ownerWorkspace(r)
	}
	if !isWebOwner(r) || h.cfg.PrivateWeb == nil || r.Header.Get("X-Alex-Web") != "1" {
		return false
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
		return false
	}
	origin := r.Header.Get("Origin")
	return (r.Method == http.MethodGet && origin == "") || origin == h.cfg.PrivateWeb.origin
}

const maxProfileBytes = 32768

type personalSettings struct {
	Who         string `json:"who" yaml:"who,omitempty"` // from here to Craft: what he is like, see protocol.Facets
	Nature      string `json:"nature" yaml:"nature,omitempty"`
	Deciding    string `json:"deciding" yaml:"deciding,omitempty"`
	Taste       string `json:"taste" yaml:"taste,omitempty"`
	Craft       string `json:"craft" yaml:"craft,omitempty"`
	Focus       string `json:"focus" yaml:"focus,omitempty"`       // what he is busy with, which says nothing about what he is like
	FocusAt     string `json:"focus_at" yaml:"focus_at,omitempty"` // the day that was written
	Tools       string `json:"tools" yaml:"tools,omitempty"`
	Name        string `json:"name" yaml:"name"`
	Preferences string `json:"preferences" yaml:"-"`
	Style       string `json:"style" yaml:"style"`
	Assistant   string `json:"assistant" yaml:"assistant,omitempty"` // what the owner calls Alex
	Projects    string `json:"projects" yaml:"projects,omitempty"`   // what holds in one project only
	On          bool   `json:"on" yaml:"web_enabled"`                // Alex uses it wherever it is sure to talk to him
	Revision    string `json:"revision" yaml:"-"`
}

func (h *Hub) profilePath() string {
	return filepath.Join(h.cfg.HomeDir, "hub", "identity", "owner.md")
}

var errProfile = say.Errorf("个人档案不可用，请检查 owner.md 的格式和访问权限")

func (h *Hub) readSettings() (personalSettings, error) {
	if h.cfg.HomeDir == "" {
		return personalSettings{}, errProfile
	}
	return readProfile(h.profilePath())
}

func readProfile(path string) (personalSettings, error) {
	var p personalSettings
	if dir, err := os.Lstat(filepath.Dir(path)); err == nil && !dir.IsDir() {
		return p, errProfile
	}
	stat, err := os.Lstat(path)
	if os.IsNotExist(err) {
		p.Revision = "new"
		return p, nil
	}
	if err != nil || !stat.Mode().IsRegular() || stat.Mode().Perm()&0077 != 0 {
		return p, errProfile
	}
	f, err := os.Open(path)
	if err != nil {
		return p, errProfile
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, maxProfileBytes+1))
	if err != nil || len(raw) > maxProfileBytes || !utf8.Valid(raw) {
		return p, errProfile
	}
	p.Revision = domain.ComputeHash(string(raw))
	header, body, ok := strings.Cut(string(raw), "\n")
	if !ok || !strings.HasPrefix(header, "<!-- feishu-owner: ") || !strings.HasSuffix(header, " -->") {
		return p, errProfile
	}
	if meta, ok := strings.CutPrefix(body, "---\n"); ok {
		fields, text, ok := strings.Cut(meta, "\n---\n")
		if !ok || yaml.Unmarshal([]byte(fields), &p) != nil {
			return p, errProfile
		}
		p.Preferences = strings.TrimSpace(text)
	} else {
		// Import the original human-readable profile without overwriting it on read.
		text := strings.TrimSpace(strings.TrimPrefix(body, "# 本人确认的称呼与沟通偏好"))
		if rest, ok := strings.CutPrefix(text, "- 我的称呼是"); ok {
			if name, other, found := strings.Cut(rest, "。"); found {
				p.Name = strings.TrimSpace(name)
				text = strings.TrimSpace(other)
			}
		}
		p.Preferences = text
	}
	// Feishu had a switch of its own once, which was the account it was on for.
	p.On = p.On || strings.TrimSuffix(strings.TrimPrefix(header, "<!-- feishu-owner: "), " -->") != ""
	return p, nil
}

func (h *Hub) writeSettings(ctx context.Context, p personalSettings) error {
	meta, err := yaml.Marshal(p)
	if err != nil {
		return err
	}
	account := ""
	if p.On {
		account = feishuOwnerBinding(h.GetFeishuConfig(ctx))
	}
	body := fmt.Sprintf("<!-- feishu-owner: %s -->\n---\n%s---\n\n%s\n", account, meta, p.Preferences)
	if len(body) > maxProfileBytes {
		return errProfile
	}
	path := h.profilePath()
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".owner-*.tmp")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	_, err = f.WriteString(body)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err := keepProfile(h); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func opensSettings(h *Hub, w http.ResponseWriter, r *http.Request) bool {
	w.Header().Set("Cache-Control", "no-store")
	if !h.ownerBrowserRequest(r) {
		http.Error(w, say.T("请使用本人账号登录 Alex 正式站后访问设置和知识库"), http.StatusForbidden)
		return false
	}
	return true
}

func (h *Hub) settingsHandler(w http.ResponseWriter, r *http.Request) {
	if !opensSettings(h, w, r) {
		return
	}
	if r.URL.Path == "/api/v1/settings/look" {
		h.lookHandler(w, r)
		return
	}
	if r.URL.Path == "/api/v1/settings/extensions" {
		h.expressionSettings(w, r)
		return
	}
	if r.URL.Path == "/api/v1/settings/discovery" {
		h.discoverySettings(w, r)
		return
	}
	if r.URL.Path == "/api/v1/settings/connectors" {
		h.connectorSettings(w, r)
		return
	}
	if r.URL.Path == "/api/v1/settings/skills/preview" {
		h.skillPreview(w, r)
		return
	}
	if r.URL.Path == "/api/v1/settings/knowledge/patrol" {
		h.knowledgePatrolHandler(w, r)
		return
	}
	h.settingsMu.Lock()
	defer h.settingsMu.Unlock()
	ctx := r.Context()
	if r.URL.Path == "/api/v1/settings/layout" {
		h.layoutHandler(w, r)
		return
	}
	if r.URL.Path == "/api/v1/settings/versions" {
		h.profileVersionsHandler(w, r)
		return
	}
	if r.URL.Path == "/api/v1/settings/skills" {
		h.skillSettings(w, r)
		return
	}
	if r.URL.Path == "/api/v1/settings/knowledge" {
		h.knowledgeHandler(w, r)
		return
	}
	if r.URL.Path == "/api/v1/settings/instructions" {
		h.instructionSettings(w, r)
		return
	}
	if r.URL.Path == "/api/v1/settings/memories" {
		h.memoryHandler(ctx, w, r)
		return
	}
	current, err := h.readSettings()
	if err != nil {
		http.Error(w, errProfile.Error(), http.StatusInternalServerError)
		return
	}
	switch r.Method {
	case http.MethodGet:
	case http.MethodPut:
		p := personalSettings{On: current.On}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&p); err != nil {
			http.Error(w, say.T("设置格式无效"), http.StatusBadRequest)
			return
		}
		if p.Revision != current.Revision {
			http.Error(w, say.T("设置已在其他位置更新，请刷新后再保存"), http.StatusConflict)
			return
		}
		if !p.fits() {
			http.Error(w, say.T("称呼、偏好或助理风格超出长度限制"), http.StatusBadRequest)
			return
		}
		p.dates(current, h.now())
		if profileLoses(current, p) {
			err = noteForgotten(ctx, h)
		}
		if err = errors.Join(err, h.writeSettings(ctx, p)); err != nil {
			http.Error(w, say.T("保存失败，请检查档案目录"), http.StatusInternalServerError)
			return
		}
		current, err = h.readSettings()
		if err != nil {
			http.Error(w, errProfile.Error(), http.StatusInternalServerError)
			return
		}
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, http.StatusOK, current)
}

func (h *Hub) memoryHandler(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	agent, _, err := h.EnsureDefaults(ctx)
	idx := h.gateway.sag2()
	if err != nil || idx == nil {
		http.Error(w, say.T("记忆索引暂不可用"), http.StatusServiceUnavailable)
		return
	}
	switch r.Method {
	case http.MethodGet:
	case http.MethodPost:
		var m struct {
			Title   string `json:"title"`
			Content string `json:"content"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&m); err != nil {
			http.Error(w, say.T("记忆格式无效"), http.StatusBadRequest)
			return
		}
		m.Title = strings.TrimSpace(m.Title)
		m.Content = strings.TrimSpace(m.Content)
		if m.Title == "" || m.Content == "" || strings.ContainsAny(m.Title, "\n\r") || utf8.RuneCountInString(m.Title) > 100 || utf8.RuneCountInString(m.Content) > 2000 {
			http.Error(w, say.T("请填写标题与内容，并检查长度"), http.StatusBadRequest)
			return
		}
		// Explicit IDs prevent a manual addition from superseding a similar entry.
		_, _, err = idx.WriteDoc(ctx, sag2.Document{ID: domain.NewID("mem"), AgentID: string(agent.ID), Title: m.Title, Body: m.Content, Kind: "memory", TrustOrigin: domain.TrustDomainOwner, VisibilityRank: domain.VisibilityPrivate, SourceRef: "local-settings"}, 1)
	case http.MethodDelete:
		id := r.URL.Query().Get("id")
		doc, e := idx.ReadDoc(ctx, id, domain.VisibilityPrivate)
		if e != nil || doc.AgentID != string(agent.ID) || doc.Kind != "memory" || doc.TrustOrigin != domain.TrustDomainOwner || doc.Status != "active" || doc.ID != id {
			http.Error(w, say.T("找不到此记忆"), 404)
			return
		}
		_, err = idx.Forget(ctx, id)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err != nil {
		http.Error(w, say.T("记忆更新失败"), http.StatusInternalServerError)
		return
	}
	items, err := idx.ListOwnerMemories(ctx, string(agent.ID))
	if err != nil {
		http.Error(w, say.T("记忆列表加载失败"), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

// Browser identity is determined at the HTTP boundary. A caller-supplied
// channel string alone cannot grant access to the local profile. The alex command
// does not speak for the owner, because a model can run it. Nor does an executor that
// calls itself his page, where his word would lift the limits of a device. Which
// device takes the words is not known yet, and later nobody can tell who sent them.
// Where it cannot be found out either, the words are his and lift nothing.
func (h *Hub) identifyWebRequest(r *http.Request, req *SendRequest) {
	executor, known := false, true
	if req.Channel == "" && r.Header.Get("X-Alex-Web") == "1" {
		req.Channel = "web"
		if r.Header.Get(fromTheCommandLine) == "" && h.ownerBrowserRequest(r) {
			if anyUnrestricted(r.Context(), h) {
				executor, known = madeByExecutor(r)
			}
			if !executor {
				req.ownerBinding = webOwner
			}
		}
	}
	req.by = fromRequest(h, r, req.ownerBinding)
	req.by.Proved = req.by.Proved && known
	req.by.Away = req.ownerBinding == webOwner && !localWeb(r)
}

func (h *Hub) localProfileAllowed(ctx context.Context, th domain.Thread) bool {
	chat, err := h.store.GetChat(ctx, th.ChatID)
	return err == nil && ownedIn(ctx, h, th.ID, chat)
}

// ownedIn says the same for whoever has read already where the conversation takes place.
func ownedIn(ctx context.Context, h *Hub, tid domain.ThreadID, chat domain.Chat) bool {
	if chat.ID == "" || domain.IsExternalTrustDomain(chat.TrustDomain) {
		return false
	}
	if chat.Channel != "feishu" || chat.ExternalChatID == progressChat {
		return true
	}
	// Older versions stored all Lark chats under the same local chat ID.
	// Require a matching private destination and never join mixed audiences.
	binding := feishuOwnerBinding(h.GetFeishuConfig(ctx))
	if binding == "" {
		return false
	}
	var allowed int
	err := h.store.Reader().QueryRowContext(ctx, `
		SELECT CASE WHEN COUNT(DISTINCT json_extract(payload_json,'$.chat_id'))=1 THEN
			MIN(CASE WHEN json_extract(payload_json,'$.chat_type')='p2p'
				AND json_extract(payload_json,'$.chat_id') <> ''
				AND COALESCE(json_extract(payload_json,'$.owner_scope'),'') IN ('',?)
				THEN 1 ELSE 0 END)
			ELSE 0 END
		FROM outbox WHERE thread_id=? AND channel='feishu'`, binding, tid).Scan(&allowed)
	return err == nil && allowed == 1
}
