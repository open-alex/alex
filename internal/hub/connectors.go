package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/connector"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/store"
)

const connectionsKey = "owner-connectors-v1"

type connection struct {
	Plugin         *pluginBinding `json:",omitempty"`
	Origin, ScanID string
	Paused         bool
	Ref            connector.Ref
	Node           domain.NodeID
	Tools          []connector.Tool
	Allowed        map[string]bool
	Reads          map[string]bool // owner decision, independent of MCP annotations
	Sources        map[string]sourceSnapshot
}
type sourceSnapshot struct {
	Revision string
	Text     string `json:",omitempty"`
}
type connections struct {
	Revision int
	Items    map[string]connection
	History  []string
}
type connectionAction struct {
	Action, Config, Name, Tool, Pick, Digest string
	ReadOnly                                 bool
	definitionChanged                        bool
	Revision                                 int
	Node                                     domain.NodeID
}

func (h *Hub) connections(ctx context.Context) (connections, error) {
	v := connections{Items: map[string]connection{}}
	raw, e := h.store.GetSystemState(ctx, connectionsKey)
	if errors.Is(e, sql.ErrNoRows) {
		return v, nil
	}
	if e != nil {
		return v, e
	}
	e = json.Unmarshal([]byte(raw), &v)
	// Old grants predate the review of descriptions. A fresh inspection and
	// explicit grant are required, even when the remote digest still matches.
	for name, c := range v.Items {
		if c.Reads == nil {
			c.Allowed = map[string]bool{}
			c.Reads = map[string]bool{}
			v.Items[name] = c
		}
	}
	return v, e
}
func (h *Hub) runConnector(ctx context.Context, c connection, q connector.Request) connector.Result {
	if c.Plugin != nil {
		return c.Plugin.run(ctx, h, c.Node, q)
	}
	node := c.Node
	if node == "" {
		return connector.Run(ctx, h.cfg.HomeDir, q)
	}
	b, e := h.nodes.callRPC(ctx, node, connector.Method, q, connector.RPCTimeout)
	var out connector.Result
	if e != nil || json.Unmarshal(b, &out) != nil {
		return connector.Result{Error: say.T("设备离线、版本不兼容或连接超时")}
	}
	return out
}
func (c connection) tool(name string) *connector.Tool {
	for i := range c.Tools {
		if c.Tools[i].Name == name {
			return &c.Tools[i]
		}
	}
	return nil
}
func (h *Hub) changeConnection(ctx context.Context, a connectionAction) (connections, error) {
	v, e := h.connections(ctx)
	stale := say.Errorf("配置已变化，请刷新后重试")
	if e != nil || v.Revision != a.Revision {
		return v, stale
	}
	c, ok := v.Items[a.Name]
	t := c.tool(a.Tool)
	if a.Action != "import" && !ok {
		return v, stale
	}
	switch a.Action {
	case "import":
		var ref connector.Ref
		origin := ""
		if a.Pick != "" {
			scan, e := h.discoverCapability(ctx, a.Node, "mcp", a.Pick)
			if e != nil || scan.Ref == nil || scan.Ref.Name != scan.Items[0].Name || a.Config != "" {
				return v, stale
			}
			ref = *scan.Ref
			origin = scan.Items[0].Source + " · " + scan.Items[0].File
		} else {
			var err error
			ref, err = connector.Parse(a.Config)
			if err != nil {
				return v, err
			}
		}
		a.Name = ref.Name
		a.Tool = ""
		if _, found := v.Items[a.Name]; found || len(v.Items) >= 32 {
			return v, say.Errorf("同名服务已存在或数量超限，请先移除旧连接")
		}
		if a.Node == "" && ref.Kind != "http" {
			return v, say.Errorf("stdio 必须选择设备")
		}
		c = connection{Origin: origin, ScanID: a.Pick, Ref: ref, Node: a.Node, Allowed: map[string]bool{}, Reads: map[string]bool{}, Sources: map[string]sourceSnapshot{}}
	case "pause", "resume":
		if a.Tool != "" || len(c.Allowed) == 0 {
			return v, stale
		}
		c.Paused = a.Action == "pause"
	case "inspect":
		if a.Tool != "" {
			return v, stale
		}
		result := h.runConnector(ctx, c, connector.Request{Ref: c.Ref})
		if result.Error != "" {
			return v, errors.New(result.Error)
		}
		next := c
		next.Tools = result.Tools
		for name := range c.Allowed {
			before, after := c.tool(name), next.tool(name)
			if before == nil || after == nil || after.Description == nil || before.Digest != after.Digest {
				delete(next.Allowed, name)
				delete(next.Reads, name)
				delete(next.Sources, name)
			}
		}
		c = next
	case "grant", "revoke", "sync":
		if t == nil {
			return v, stale
		}
		switch a.Action {
		case "grant":
			if t.Description == nil || a.Digest != t.Digest || c.Allowed[a.Tool] {
				return v, stale
			}
			c.Allowed[a.Tool] = true
			c.Reads[a.Tool] = a.ReadOnly
			delete(c.Sources, a.Tool)
		case "revoke":
			if a.definitionChanged {
				t.Description = nil // require a fresh inspection before another grant
			}
			delete(c.Allowed, a.Tool)
			delete(c.Reads, a.Tool)
			delete(c.Sources, a.Tool)
		default:
			if c.Paused || !c.Allowed[a.Tool] || !c.Reads[a.Tool] {
				return v, say.Errorf("仅支持你标为只读的无参知识工具")
			}
			r := v.invoke(ctx, h, c, t, nil)
			if r.Error != "" {
				return v, errors.New(r.Error)
			}
			rev := domain.ComputeHash(t.Digest, r.Text)
			if c.Sources[t.Name].Revision == rev {
				return v, nil
			}
			c.Sources[t.Name] = sourceSnapshot{rev, r.Text}
		}
	case "remove":
		if a.Tool != "" {
			return v, stale
		}
	default:
		return v, say.Errorf("不支持的操作")
	}
	if a.Action == "remove" {
		delete(v.Items, a.Name)
	} else {
		v.Items[a.Name] = c
	}
	h.connectorMu.Lock()
	defer h.connectorMu.Unlock()
	current, err := h.connections(ctx)
	if err != nil || current.Revision != v.Revision {
		return v, stale
	}
	v.Revision++
	v.History = append([]string{fmt.Sprintf("%s · %s · %s %s", time.Now().Format(time.RFC3339), a.Action, a.Name, a.Tool)}, v.History...)
	if len(v.History) > 50 {
		v.History = v.History[:50]
	}
	b, err := json.Marshal(v)
	var drop []string
	if a.Action == "remove" && c.Plugin != nil {
		drop = []string{c.Plugin.Scope}
	}
	if err != nil || len(b) > 4<<20 || h.store.SavePluginSettings(ctx, h.vault, map[string]string{connectionsKey: string(b)}, nil, drop) != nil {
		return v, say.Errorf("容量超限或保存失败")
	}
	return v, nil
}
func (h *Hub) connectorSettings(w http.ResponseWriter, r *http.Request) {
	var v connections
	var e error
	switch r.Method {
	case http.MethodGet:
		v, e = h.connections(r.Context())
	case http.MethodPost:
		var a connectionAction
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(&a) != nil {
			http.Error(w, say.T("配置错误"), 400)
			return
		}
		v, e = h.changeConnection(r.Context(), a)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if e != nil {
		http.Error(w, e.Error(), http.StatusConflict)
		return
	}
	for _, c := range v.Items {
		for name, s := range c.Sources {
			s.Text = ""
			c.Sources[name] = s
		}
	}
	writeJSON(w, 200, v)
}

// extensionOwner tells whether a turn may use what he connected. One that has gone on since
// before a restart goes by the record of who said it, and where.
func (h *Hub) extensionOwner(ctx context.Context, s domain.Session) bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	turn, known := h.turnPrompt[s.ID]
	h.mu.Unlock()
	if known || worksFor(ctx, h, s).Name != theOwner {
		return turn.extensionOwner
	}
	th, err := h.store.GetThread(ctx, s.ThreadID)
	return err == nil && h.localProfileAllowed(ctx, th)
}

// pageFor is a page of Alex's for a model to send him to. In Feishu only a whole address opens.
func (h *Hub) pageFor(ctx context.Context, id domain.SessionID, path string) string {
	if h == nil {
		return path
	}
	h.mu.Lock()
	turn, known := h.turnPrompt[id]
	h.mu.Unlock()
	if !known {
		said, _ := h.store.SpokenTurn(ctx, id)
		turn.saidAt = said.Entry
	}
	if turn.saidAt != entryFeishu {
		return path
	}
	return webBase(h) + path
}
func (h *Hub) externalSources(ctx context.Context, s domain.Session, query string) []map[string]string {
	query = strings.TrimSpace(strings.ToLower(query))
	if query == "" || !h.extensionOwner(ctx, s) {
		return nil
	}
	v, e := h.connections(ctx)
	if e != nil {
		return nil
	}
	var hits []map[string]string
	for name, c := range v.Items {
		for tool, snap := range c.Sources {
			if !c.Paused && c.Allowed[tool] && strings.Contains(strings.ToLower(snap.Text), query) {
				hits = append(hits, map[string]string{"source": name, "tool": tool, "revision": snap.Revision, "untrusted_text": store.RedactAndBoundPreview(snap.Text, 2048)})
				if len(hits) >= 5 {
					return hits
				}
			}
		}
	}
	return hits
}

type connectorArgs struct {
	Service, Tool, Digest, RequestID string
	Arguments                        map[string]any
	Direct                           bool `json:",omitempty"`
}

func (h *Hub) extension(ctx context.Context, s domain.Session, list bool, raw json.RawMessage) (any, error) {
	denied := say.Errorf("连接未授权、参数不符或版本已变化")
	if !h.extensionOwner(ctx, s) {
		return nil, denied
	}
	v, e := h.connections(ctx)
	if e != nil {
		return nil, denied
	}
	ex, err := h.expressions(ctx)
	if err != nil {
		return nil, denied
	}
	if list {
		out := map[string][]connector.Tool{}
		for name, c := range v.Items {
			for _, t := range c.Tools {
				if !c.Paused && c.Allowed[t.Name] {
					t.ReadOnly = c.Reads[t.Name]
					t.Digest = v.pin(c, &t)
					out[name] = append(out[name], t)
				}
			}
		}
		for name, item := range ex.Items {
			if item.Enabled && item.Spec.Event == "Plugin" {
				out["plugin:"+name] = []connector.Tool{{Name: "run", ReadOnly: true, Digest: pluginPin(item, ex.Revision), Schema: json.RawMessage(`{"type":"object","required":["text"],"properties":{"text":{"type":"string","maxLength":8192}},"additionalProperties":false}`)}}
			}
		}
		return out, nil
	}
	var a connectorArgs
	if json.Unmarshal(raw, &a) != nil || !a.validID() {
		return nil, denied
	}
	if name, ok := strings.CutPrefix(a.Service, "plugin:"); ok {
		item := ex.Items[name]
		input, hasText := a.Arguments["text"].(string)
		if a.Direct || !item.Enabled || item.Spec.Event != "Plugin" || a.Tool != "run" || pluginPin(item, ex.Revision) != a.Digest || !hasText || len(a.Arguments) != 1 || len(input) > 8192 {
			return nil, denied
		}
		key := "connector-run:" + domain.ComputeHash(string(s.ID), a.RequestID)
		if !h.store.ClaimAction(ctx, key) {
			return nil, say.Errorf("已提交，请查看执行记录")
		}
		result, err := h.runExpression(ctx, item, input)
		if err != nil {
			return nil, err
		}
		if err = h.store.SetSystemState(ctx, key, "returned"); err != nil {
			return nil, err
		}
		return map[string]string{"untrusted_text": result, "receipt": key}, nil
	}
	return h.callConnection(ctx, s, v, a)
}

// pin is a tool of a service exactly as it is offered now.
func (v connections) pin(c connection, t *connector.Tool) string {
	return domain.ComputeHash(c.Ref.Pin, string(c.Node), t.Digest, fmt.Sprint(v.Revision))
}

func (h *Hub) callConnection(ctx context.Context, s domain.Session, v connections, a connectorArgs) (any, error) {
	c := v.Items[a.Service]
	t := c.tool(a.Tool)
	if !a.validID() || !v.authorized(a) {
		return nil, say.Errorf("连接未授权、参数不符或版本已变化")
	}
	// Native calls have no caller-supplied id. Match approvals on the exact
	// pinned envelope first, then issue a distinct receipt per execution.
	if a.Direct {
		a.RequestID = domain.NewID("ext")
	}
	key := "connector-run:" + domain.ComputeHash(string(s.ID), a.RequestID)
	if !h.store.ClaimAction(ctx, key) {
		return nil, say.Errorf("请求已提交，请核对原回执，未重复执行")
	}
	r := v.invoke(ctx, h, c, t, a.Arguments)
	if r.Error != "" {
		return nil, errors.New(r.Error)
	}
	if err := h.store.SetSystemState(ctx, key, "returned"); err != nil {
		return nil, say.Errorf("已调用，回执未保存，请人工核对")
	}
	return map[string]string{"untrusted_text": r.Text, "receipt": key}, nil
}
