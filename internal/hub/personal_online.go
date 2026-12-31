package hub

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/larkarchive"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

func onlineSource(s store.PersonalSource) bool {
	return s.Binding.Provider == "openlark" && s.Binding.HistoryDays > 0 && s.Enabled && !s.Resuming
}

func onlineMessages(ctx context.Context, h *Hub, s store.PersonalSource, query, chat string, limit int, agent bool) (larkarchive.LookupResult, error) {
	var none larkarchive.LookupResult
	chat, query = strings.TrimSpace(chat), strings.TrimSpace(query)
	if !onlineSource(s) || agent && (!s.Online || !s.Agent) || query == "" || len(query) > 512 || !s.Permits(larkarchive.Record{Kind: "message", Chat: chat}) {
		return none, say.Errorf("请核对来源、授权的会话编号和搜索内容")
	}
	if limit <= 0 {
		limit = 5
	}
	now := h.now()
	q := larkarchive.Lookup{Name: s.Binding.Name, Pin: s.Binding.Pin, Chat: chat, Query: query, Limit: min(10, limit), Since: now.AddDate(0, 0, -min(s.Binding.HistoryDays, s.Days)).UnixMilli(), Until: now.UnixMilli()}
	raw, e := h.nodes.callRPC(ctx, s.Node, larkarchive.LookupMethod, q, 18*time.Second)
	var r larkarchive.LookupResult
	if e != nil || json.Unmarshal(raw, &r) != nil || !reflect.DeepEqual(r.Binding, s.Binding) || r.Records == nil || len(r.Records) > q.Limit {
		return none, say.Errorf("未能在线搜索。请检查采集设备、OpenLark MCP 和只读搜索权限")
	}
	// Revoke, pause, account change, or forgetting the source while waiting
	// for MCP must also apply to this outstanding response.
	current, e := h.vault.PersonalSources(ctx)
	if e != nil {
		return none, e
	}
	for _, v := range current {
		if v.ID != s.ID || v.Epoch != s.Epoch || v.Node != s.Node || !reflect.DeepEqual(v.Binding, s.Binding) || !onlineSource(v) || agent && (!v.Online || !v.Agent) {
			continue
		}
		for _, item := range r.Records {
			if item.Kind != "message" || item.ID == "" || item.Chat != chat || item.Deleted || item.Metadata || item.At < q.Since || item.At > q.Until || !v.Permits(item) {
				return none, store.ErrPersonalChanged
			}
		}
		return r, nil
	}
	return none, store.ErrPersonalChanged
}

func (c *builtinCall) onlineSearch(ctx context.Context, name, chat, query string, limit int) (any, error) {
	if !c.privateFeishuAllowed(ctx) {
		return nil, say.Errorf("仅本人网页对话能查个人资料")
	}
	h := c.g.hub
	list, e := h.vault.PersonalSources(ctx)
	if e != nil {
		return nil, e
	}
	var source *store.PersonalSource
	for _, s := range list {
		if s.Binding.Name != name || !s.Agent || !s.Online {
			continue
		}
		if source != nil {
			return nil, store.ErrPersonalChanged
		}
		source = &s
	}
	if source == nil {
		return nil, say.Errorf("没有为此来源授权 Agent 在线搜索")
	}
	result, e := onlineMessages(ctx, h, *source, query, chat, limit, true)
	if e != nil {
		return nil, e
	}
	return map[string]any{"trust_origin": "external", "source": name, "mode": "openlark_mcp", "searched": true, "incomplete": result.Incomplete, "records": result.Records}, nil
}
