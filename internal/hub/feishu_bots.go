package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

// Additional applications are opt-in at the operator's home. A persona name
// or app ID in an incoming message never selects a connection.
type botSpec struct {
	Name    string   `json:"name"`
	AppID   string   `json:"app_id"`
	Owner   string   `json:"owner_open_id"`
	Persona string   `json:"persona"`
	Chats   []string `json:"allowed_chat_ids"`
}
type botConnection struct {
	spec   botSpec
	cfg    domain.FeishuConfig
	client FeishuClient
	scope  string
}

func (b *botConnection) key(id string) string {
	if b == nil {
		return id
	}
	return "bot:" + b.scope + ":" + id
}
func (b *botConnection) scopeID() string {
	if b == nil {
		return ""
	}
	return b.scope
}
func (h *Hub) botClient(ctx context.Context, key string) FeishuClient {
	if key == "" {
		return h.getFeishuClient(ctx)
	}
	h.feishuMgr.mu.Lock()
	defer h.feishuMgr.mu.Unlock()
	if b := h.feishuMgr.bots[key]; b != nil {
		return b.client
	}
	return nil
}
func (h *Hub) botStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	h.feishuMgr.mu.Lock()
	defer h.feishuMgr.mu.Unlock()
	rows := []map[string]string{}
	for _, b := range h.feishuMgr.bots {
		rows = append(rows, map[string]string{"name": b.spec.Name, "persona": b.spec.Persona})
	}
	writeJSON(w, 200, map[string]any{"bots": rows, "problem": h.feishuMgr.botProblem})
}
func (h *Hub) startExtraBots(ctx context.Context, primary domain.FeishuConfig) {
	if !filepath.IsAbs(h.cfg.HomeDir) {
		return
	}
	data, e := os.ReadFile(filepath.Join(h.cfg.HomeDir, "feishu-bots.json"))
	if os.IsNotExist(e) {
		return
	}
	var defs []botSpec
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	problem := func() {
		h.feishuMgr.mu.Lock()
		defer h.feishuMgr.mu.Unlock()
		if ctx.Err() == nil {
			h.feishuMgr.botProblem = say.T("部分机器人未启动，请核对本机应用、角色和保险库引用")
		}
	}
	if e != nil || len(data) > 65536 || !json.Valid(data) || dec.Decode(&defs) != nil || len(defs) > 8 {
		problem()
		return
	}
	seen := map[string]bool{primary.AppID: true}
	for _, s := range defs {
		if s.Name == "" || s.AppID == "" || s.Owner == "" || s.Persona == "" || seen[s.AppID] || h.vault == nil {
			problem()
			continue
		}
		seen[s.AppID] = true
		_, per, e := h.resolveAgentAndPersona(ctx, "", s.Persona)
		if e != nil || per.Name != s.Persona {
			problem()
			continue
		}
		secret, _, e := h.vault.GetSecret(ctx, "feishu_app_secret:"+s.AppID)
		if e != nil || strings.TrimSpace(secret) == "" {
			problem()
			continue
		}
		cfg := domain.FeishuConfig{Enabled: true, Mode: "ws", Brand: primary.Brand, DisplayName: s.Name, AppID: s.AppID, OwnerOpenID: s.Owner, DefaultTier: primary.DefaultTier, AllowedChatIDs: s.Chats}
		client := NewOpenLarkFeishuClientWithBaseURL(cfg.Brand, cfg.AppID, secret, "")
		b := &botConnection{spec: s, cfg: cfg, client: client, scope: domain.ComputeHash(feishuOwnerBinding(cfg), string(per.ID))}
		h.feishuMgr.mu.Lock()
		if ctx.Err() != nil {
			h.feishuMgr.mu.Unlock()
			return
		}
		if h.feishuMgr.bots == nil {
			h.feishuMgr.bots = map[string]*botConnection{}
		}
		h.feishuMgr.bots[b.scope] = b
		h.feishuMgr.mu.Unlock()
		go h.runBotWS(ctx, cfg, secret, client, b)
	}
	takeUpReplies(ctx, h) // theirs could not be answered before
}
func (h *Hub) checkBot(scope string, b *botConnection) bool {
	h.feishuMgr.mu.Lock()
	defer h.feishuMgr.mu.Unlock()
	return b != nil && scope != "" && h.feishuMgr.bots[scope] == b
}
func (h *Hub) botOwnsThread(ctx context.Context, b *botConnection, tid domain.ThreadID) bool {
	var total, matched int
	e := h.store.Reader().QueryRowContext(ctx, `SELECT count(*),coalesce(sum(CASE WHEN coalesce(json_extract(payload_json,'$.bot_scope'),'')=? THEN 1 ELSE 0 END),0)
 FROM outbox WHERE thread_id=? AND channel='feishu'`, b.scopeID(), tid).Scan(&total, &matched)
	return e == nil && total == matched && (total > 0 || b == nil)
}
