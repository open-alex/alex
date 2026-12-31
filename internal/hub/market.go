package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/open-alex/alex/internal/connector"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/market"
	"github.com/open-alex/alex/internal/plugin"
	"github.com/open-alex/alex/internal/say"
)

const marketKey = "owner-market-v1"

type marketSite struct {
	URL      string
	Disabled bool
	Access   map[domain.NodeID]string
}
type installation struct {
	URL, Entry  string
	Node        domain.NodeID
	Package     market.Package
	Skills      []string
	LocalSkills []string
	SkillIssues map[string]string
}
type retiredPlugin struct {
	Node domain.NodeID
	Name string
}
type marketState struct {
	Retired   map[string]retiredPlugin `json:",omitempty"`
	Revision  int
	Sites     []marketSite
	Installed map[string]installation
}
type marketAction struct {
	Revision                                            int
	Node                                                domain.NodeID
	Action, URL, Entry, MarketSHA, SHA, Review, Service string
	Values                                              map[string]string
}
type marketView struct {
	marketState
	Entries   []market.Entry
	MarketSHA string
	Preview   *installation
	Connected map[string]string
}
type pluginBinding struct {
	Key, Digest, Scope string
	Endpoint           connector.Endpoint
	Values             map[string]string `json:",omitempty"`
}

func (p *pluginBinding) run(ctx context.Context, h *Hub, node domain.NodeID, q connector.Request) connector.Result {
	l := market.Launch{Key: p.Key, Digest: p.Digest, Endpoint: p.Endpoint, Request: q, Values: p.Values}
	if p.Scope != "" {
		missing := connector.Result{Error: say.T("缺少凭据引用")}
		if h.vault == nil {
			return missing
		}
		raw, scope, err := h.vault.GetSecret(ctx, "plugin:"+p.Scope)
		if err != nil || scope != "plugin:"+p.Scope || json.Unmarshal([]byte(raw), &l.Environment) != nil {
			return missing
		}
	}
	b, e := h.nodes.callRPC(ctx, node, market.RunMethod, l, connector.RPCTimeout)
	var out connector.Result
	if e != nil || json.Unmarshal(b, &out) != nil {
		return connector.Result{Error: say.T("设备离线、版本不兼容或连接超时")}
	}
	return out
}

func marketHandler(h *Hub) http.HandlerFunc {
	// Serialize Git operations without blocking unrelated settings changes.
	var mu sync.Mutex
	return func(w http.ResponseWriter, r *http.Request) {
		if !opensSettings(h, w, r) {
			return
		}
		var a marketAction
		switch r.Method {
		case http.MethodGet:
		case http.MethodPost:
			d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10))
			d.DisallowUnknownFields()
			if d.Decode(&a) != nil || a.Action == "" {
				http.Error(w, say.T("配置错误"), 400)
				return
			}
			mu.Lock()
			defer mu.Unlock()
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		ctx := r.Context()
		v := marketView{marketState: marketState{Sites: []marketSite{{URL: market.Official, Access: map[domain.NodeID]string{}}}, Installed: map[string]installation{}}, Connected: map[string]string{}}
		raw, e := h.store.GetSystemState(ctx, marketKey)
		if e == nil {
			e = json.Unmarshal([]byte(raw), &v.marketState)
		}
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			http.Error(w, say.T("配置错误"), 500)
			return
		}
		if a.Action != "" {
			if e = v.change(ctx, h, a); e != nil {
				if !say.Ours(e) {
					e = say.Errorf("容量超限或保存失败")
				}
				http.Error(w, e.Error(), http.StatusConflict)
				return
			}
		}
		conns, e := h.connections(ctx)
		if e != nil {
			http.Error(w, say.T("配置错误"), 500)
			return
		}
		for name, c := range conns.Items {
			if c.Plugin != nil {
				v.Connected[name] = c.Plugin.Key
			}
		}
		writeJSON(w, 200, v)
	}
}

func deviceMarket(ctx context.Context, h *Hub, n domain.NodeID, q market.Query) market.Result {
	limit := 115 * time.Second
	if q.Action == "remove" {
		limit = 10 * time.Second
	}
	b, err := h.nodes.callRPC(ctx, n, market.Method, q, limit)
	var out market.Result
	if err != nil || json.Unmarshal(b, &out) != nil {
		return market.Result{Error: "offline"}
	}
	return out
}
func (v *marketView) change(ctx context.Context, h *Hub, a marketAction) error {
	stale := say.Errorf("配置已变化，请刷新后重试")
	if a.Revision != v.Revision {
		return stale
	}
	if a.Action == "dismiss" {
		p, ok := v.Retired[a.Entry]
		if !ok {
			return stale
		}
		if _, err := h.store.GetNode(ctx, p.Node); !errors.Is(err, sql.ErrNoRows) {
			return stale
		}
		delete(v.Retired, a.Entry)
		return v.save(ctx, h, nil, nil, nil, nil)
	}
	if a.Action == "cleanup" {
		return v.cleanup(ctx, h, a.Entry)
	}
	i := slices.IndexFunc(v.Sites, func(s marketSite) bool { return s.URL == a.URL })
	if a.Action == "add" {
		if i >= 0 || len(v.Sites) >= 32 || len(a.URL) > 2048 || !plugin.ValidURL(a.URL) {
			return say.Errorf("请输入不含凭据的有效 Git 地址，市场不能重复且最多 32 个")
		}
		v.Sites = append(v.Sites, marketSite{URL: a.URL, Access: map[domain.NodeID]string{}})
		return v.save(ctx, h, nil, nil, nil, nil)
	}
	if i < 0 {
		return stale
	}
	s := &v.Sites[i]
	switch a.Action {
	case "delete":
		if s.URL == market.Official {
			return stale
		}
		for _, p := range v.Installed {
			if p.URL == a.URL {
				return say.Errorf("请先卸载此市场的插件")
			}
		}
		v.Sites = slices.Delete(v.Sites, i, i+1)
	case "toggle":
		s.Disabled = !s.Disabled
	default:
		if a.Node == "" || s.Disabled && a.Action != "uninstall" {
			return stale
		}
		if a.Action != "browse" {
			return v.manage(ctx, h, a)
		}
		out := deviceMarket(ctx, h, a.Node, market.Query{URL: s.URL, Action: "browse"})
		s.Access[a.Node] = out.Error
		v.Entries = out.Entries
		v.MarketSHA = out.MarketSHA
	}
	return v.save(ctx, h, nil, nil, nil, nil)
}

func (v *marketView) manage(ctx context.Context, h *Hub, a marketAction) error {
	id := domain.ComputeHash(string(a.Node), a.URL, a.Entry)
	old, exists := v.Installed[id]
	stale := say.Errorf("配置已变化，请刷新后重试")
	if a.Entry == "" || (!exists && (a.Action == "uninstall" || a.Action == "consent")) {
		return stale
	}
	if a.Action == "consent" {
		return v.consent(ctx, h, old, a)
	}
	remove := func(key string) {
		deviceMarket(ctx, h, a.Node, market.Query{Action: "remove", Key: key})
	}
	next := installation{Node: a.Node, URL: a.URL, Entry: a.Entry}
	var skills []skillItem
	if a.Action != "uninstall" {
		if a.Action != "preview" && a.Action != "install" || a.Action == "install" && (a.MarketSHA == "" || a.SHA == "" || a.Review == "") {
			return stale
		}
		// Finish the pinned installation even if the browser goes away.
		if a.Action == "install" {
			ctx = context.WithoutCancel(ctx)
		}
		out := deviceMarket(ctx, h, a.Node, market.Query{Action: a.Action, Key: id, URL: a.URL, Entry: a.Entry, MarketSHA: a.MarketSHA, SHA: a.SHA, Review: a.Review})
		if out.Error != "" || out.Package.Key == "" {
			switch out.Error {
			case "storage":
				return say.Errorf("设备无法保存插件文件")
			case "invalid", "skills", "source":
				return say.Errorf("插件清单、来源或技能文件无效")
			case "changed":
				return stale
			case "offline":
				return say.Errorf("设备离线、版本不兼容或连接超时")
			default:
				return say.Errorf("设备拉取失败，请检查仓库地址、提交和设备上的 Git 凭据")
			}
		}
		next.Package = out.Package
		if exists && old.Package.Key == next.Package.Key {
			// No retirement, library rewrite or connector revision bump. Only
			// advance a checked HEAD, never roll back on browsing an old catalog.
			if a.Action == "install" {
				return stale
			}
			v.Preview = &old
			if a.MarketSHA == "" && (old.Package.MarketSHA != next.Package.MarketSHA || old.Package.SHA != next.Package.SHA) {
				old.Package.MarketSHA, old.Package.SHA = next.Package.MarketSHA, next.Package.SHA
				v.Installed[id] = old
				return v.save(ctx, h, nil, nil, nil, nil)
			}
			return nil
		}
		skills = next.collectSkills(out)
		if a.Action == "preview" {
			v.Preview = &next
			return nil
		}
	}
	// No Git work under the shared locks. Re-read both lists after fetching,
	// keeping any intervening edits to unrelated skills and services.
	ctx = context.WithoutCancel(ctx)
	if err := v.replace(ctx, h, id, old, next, skills); err != nil {
		if next.Package.Key != "" {
			remove(next.Package.Key)
		}
		return err
	}
	// Only retire an old tree after the replacement and revocations have
	// committed. A disconnected device can finish the deletion on retry.
	if old.Package.Key != "" {
		return v.cleanup(ctx, h, old.Package.Key)
	}
	return nil
}

func (v *marketView) cleanup(ctx context.Context, h *Hub, key string) error {
	p, ok := v.Retired[key]
	if !ok {
		return say.Errorf("配置已变化，请刷新后重试")
	}
	if deviceMarket(ctx, h, p.Node, market.Query{Action: "remove", Key: key}).Error != "" {
		// The saved state still describes the outstanding work. Return it to
		// the page instead of suggesting that the whole operation failed.
		return nil
	}
	delete(v.Retired, key)
	return v.save(ctx, h, nil, nil, nil, nil)
}

func (v *marketView) replace(ctx context.Context, h *Hub, id string, old, next installation, skills []skillItem) error {
	h.settingsMu.Lock()
	defer h.settingsMu.Unlock()
	h.connectorMu.Lock()
	defer h.connectorMu.Unlock()
	lib, err := h.skillLibrary(ctx)
	if err != nil {
		return err
	}
	conns, err := h.connections(ctx)
	if err != nil {
		return err
	}
	var drop []string
	if old.Package.Key != "" {
		lib.Items = slices.DeleteFunc(lib.Items, func(s skillItem) bool { return s.Plugin == old.Package.Key })
		for name, c := range conns.Items {
			if c.Plugin != nil && c.Plugin.Key == old.Package.Key {
				delete(conns.Items, name)
				drop = append(drop, c.Plugin.Scope)
			}
		}
		delete(v.Installed, id)
	}
	next.Skills = nil
	next.LocalSkills = nil
	for _, item := range skills {
		if len(lib.Items) >= 100 || slices.ContainsFunc(lib.Items, func(s skillItem) bool { return s.Name == item.Name }) {
			next.SkillIssues[item.Name] = "conflict"
			continue
		}
		next.recordSkill(item)
		lib.Items = append(lib.Items, item)
	}
	if next.Package.Key != "" {
		delete(v.Retired, next.Package.Key)
		v.Installed[id] = next
	}
	if len(lib.Items) > 100 || len(v.Installed) > 100 {
		return say.Errorf("容量超限或保存失败")
	}
	if old.Package.Key != "" {
		if v.Retired == nil {
			v.Retired = map[string]retiredPlugin{}
		}
		v.Retired[old.Package.Key] = retiredPlugin{Node: old.Node, Name: old.Package.Name}
	}
	return v.save(ctx, h, &lib, &conns, nil, drop)
}

func (v *marketView) consent(ctx context.Context, h *Hub, p installation, a marketAction) error {
	h.connectorMu.Lock()
	defer h.connectorMu.Unlock()
	c, err := h.connections(ctx)
	if err != nil {
		return err
	}
	for _, s := range p.Package.Services {
		if s.Name != a.Service || s.Unsupported || a.Review != p.Package.Review {
			continue
		}
		if _, ok := c.Items[s.Name]; ok || len(c.Items) >= 32 {
			return say.Errorf("同名服务已存在或数量超限，请先移除旧连接")
		}
		binding := &pluginBinding{Key: p.Package.Key, Digest: p.Package.Digest, Endpoint: s.Endpoint}
		secrets := map[string]string{}
		binding.Values = map[string]string{}
		for name, dir := range s.RootEnv {
			binding.Values[name] = dir
		}
		env := map[string]string{}

		for name, key := range s.Variables {
			val := a.Values[key]
			if val == "" || strings.ContainsRune(val, 0) {
				return say.Errorf("缺少凭据引用")
			}
			if s.Sensitive == nil || s.Sensitive[name] {
				env[name] = val
			} else {
				binding.Values[name] = val
			}
		}
		if len(env) > 0 {
			b, _ := json.Marshal(env)
			binding.Scope = domain.ComputeHash(p.Package.Key, s.Name)
			secrets[binding.Scope] = string(b)
		}
		c.Items[s.Name] = connection{Plugin: binding, Origin: p.Package.Name, Node: p.Node, Ref: s.Ref, Allowed: map[string]bool{}, Reads: map[string]bool{}, Sources: map[string]sourceSnapshot{}}
		return v.save(ctx, h, nil, &c, secrets, nil)
	}
	return say.Errorf("配置已变化，请刷新后重试")
}

func (v *marketView) save(ctx context.Context, h *Hub, lib *skillLibrary, c *connections, values map[string]string, drop []string) error {
	states := map[string]string{}
	encode := func(key string, data any, limit int) bool {
		b, e := json.Marshal(data)
		if e != nil || len(b) > limit {
			return false
		}
		states[key] = string(b)
		return true
	}
	v.Revision++
	if lib != nil {
		lib.Revision++
	}
	if c != nil {
		c.Revision++
	}
	if !encode(marketKey, v.marketState, 16<<20) || lib != nil && !encode(libraryKey, lib, 16<<20) || c != nil && !encode(connectionsKey, c, 4<<20) {
		return say.Errorf("容量超限或保存失败")
	}
	return h.store.SavePluginSettings(ctx, h.vault, states, values, drop)
}

func (p *installation) recordSkill(item skillItem) {
	p.Skills = append(p.Skills, item.Name)
	if item.LocalNode != "" {
		p.LocalSkills = append(p.LocalSkills, item.Name)
	}
}

func (p *installation) collectSkills(out market.Result) []skillItem {
	p.SkillIssues = map[string]string{}
	for _, name := range out.InvalidSkills {
		p.SkillIssues[name] = "files"
	}
	var skills []skillItem
	for i, files := range out.Skills {
		path := "SKILL.md"
		if i < len(out.SkillPaths) {
			path = out.SkillPaths[i]
		}
		sk, err := inspectSkill(files)
		if err != nil {
			p.SkillIssues[path] = "invalid"
			continue
		}
		item := skillItem{Skill: sk, Plugin: p.Package.Key, Revision: 1}
		if item.referencesRoot() {
			item.LocalNode = p.Node
		}
		p.recordSkill(item)
		skills = append(skills, item)
	}
	return skills
}
