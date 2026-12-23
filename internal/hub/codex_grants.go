package hub

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/say"
)

// codexGrants lists what Codex wants to be allowed on top of the step it asks
// for. The owner agrees to all of it, so what Alex cannot read is there as it is.
type codexGrants struct {
	write, read, deny []string
	online            string
	unread            []string
}

func codexWants(asked map[string]any) (g codexGrants) {
	if at, ok := asked["networkApprovalContext"].(map[string]any); ok {
		if g.online = feishuPickString(at, "host"); g.online == "" {
			g.leave("networkApprovalContext", at)
		}
	}
	permissions, _ := asked["permissions"].(map[string]any)
	for _, key := range slices.Sorted(maps.Keys(permissions)) {
		switch part, _ := permissions[key].(map[string]any); {
		case permissions[key] == nil:
		case key == "network" && part != nil:
			on, plain := part["enabled"].(bool)
			if on {
				g.online = say.T("任意地址")
			}
			if part["enabled"] != nil && !plain || len(part) > 1 {
				g.leave(key, part)
			}
		case key == "fileSystem" && part != nil:
			g.files(part)
		default:
			g.leave(key, permissions[key])
		}
	}
	return g
}

func (g *codexGrants) leave(key string, what any) {
	raw, _ := json.Marshal(map[string]any{key: what})
	g.unread = append(g.unread, string(raw))
}

func (g *codexGrants) files(asked map[string]any) {
	to := map[string]*[]string{"write": &g.write, "read": &g.read, "deny": &g.deny}
	add := func(access, path string) bool {
		list := to[access]
		if list == nil || path == "" {
			return false
		}
		if !slices.Contains(*list, path) { // it names them twice, for older programs
			*list = append(*list, path)
		}
		return true
	}
	for _, key := range []string{"write", "read", "entries"} {
		list, plain := asked[key].([]any)
		if asked[key] != nil && !plain {
			g.leave(key, asked[key])
		}
		for _, one := range list {
			access, path := key, ""
			if entry, ok := one.(map[string]any); ok && key == "entries" {
				access, _ = entry["access"].(string)
				path = codexPath(entry["path"])
			} else if key != "entries" {
				path, _ = one.(string)
			}
			if !add(access, path) {
				g.leave(key, one)
			}
		}
	}
	for _, key := range slices.Sorted(maps.Keys(asked)) {
		if !slices.Contains([]string{"write", "read", "entries", "globScanMaxDepth"}, key) && asked[key] != nil {
			g.leave(key, asked[key])
		}
	}
}

// codexPath is a path in words, or nothing if it is of a kind Alex does not know.
func codexPath(v any) string {
	at, _ := v.(map[string]any)
	switch at["type"] {
	case "path":
		return feishuPickString(at, "path")
	case "glob_pattern":
		return feishuPickString(at, "pattern")
	case "special":
		value, _ := at["value"].(map[string]any)
		switch value["kind"] {
		case "root":
			return say.T("整个磁盘")
		case "minimal":
			return say.T("系统自带的文件")
		case "project_roots":
			return strings.TrimSuffix(say.T("项目目录")+"/"+feishuPickString(value, "subpath"), "/")
		case "tmpdir", "slash_tmp":
			return say.T("临时目录")
		}
	}
	return ""
}

func (g codexGrants) parts(hidden int) (parts []approvalPart) {
	for _, one := range []struct{ label, text, form string }{
		{say.T("联网"), g.online, "line"},
		{say.T("写入"), strings.Join(g.write, say.T("、")), "line"},
		{say.T("读取"), strings.Join(g.read, say.T("、")), "line"},
		{say.T("不许碰"), strings.Join(g.deny, say.T("、")), "line"},
		{say.T("读不出的部分"), strings.Join(g.unread, "\n"), "code"},
	} {
		if one.text != "" {
			parts = append(parts, approvalPart{Label: one.label, Text: one.text, Form: one.form})
		}
	}
	if len(parts) > 0 {
		parts[len(parts)-1].Hidden = hidden
	}
	return parts
}

// presentGrants is a request for nothing but more room until the turn is over.
func presentGrants(asked, hidden map[string]any) presentedApproval {
	g := codexWants(asked)
	p := presentedApproval{KindLabel: say.T("工具权限"), Title: say.T("请求在这一轮里放开权限"), Parts: g.parts(cutFrom(hidden, "permissions"))}
	var brief []string
	if g.online != "" {
		brief = append(brief, say.T("联网"))
	}
	if len(g.write) > 0 {
		brief = append(brief, say.T("写入")+" "+strings.Join(g.write, say.T("、")))
	}
	if len(g.read) > 0 {
		brief = append(brief, say.T("读取")+" "+strings.Join(g.read, say.T("、")))
	}
	if len(brief) > 0 && len(g.unread) == 0 {
		p.Title = say.T("%s：%s", p.Title, feishuTruncatePlain(strings.Join(brief, say.T("；")), 96))
	}
	if len(p.Parts) == 0 {
		p.Parts = textPart(say.T("请求里没有写明要放开什么，Alex 读不出来。拿不准就拒绝。"), 0)
	}
	return p
}
