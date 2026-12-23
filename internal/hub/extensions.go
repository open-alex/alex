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

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/extension"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/store"
)

const extensionsKey = "owner-extensions-v1"

type expressionSource struct {
	Origin, ScanID string
	Node           domain.NodeID
}
type installedExpression struct {
	HistorySources    []expressionSource `json:",omitempty"`
	Origin, ScanID    string
	Spec              extension.Spec
	Node              domain.NodeID
	Verified, Enabled bool
	History           []extension.Spec
}

func (item *installedExpression) archiveCurrent() {
	for len(item.HistorySources) < len(item.History) {
		item.HistorySources = append(item.HistorySources, expressionSource{Node: item.Node})
	}
	item.HistorySources = append(item.HistorySources, expressionSource{Origin: item.Origin, ScanID: item.ScanID, Node: item.Node})
	item.History = append(item.History, item.Spec)
}

func pluginPin(item installedExpression, rev int) string {
	return domain.ComputeHash(item.Spec.Digest(), string(item.Node), fmt.Sprint(rev))
}

type expressions struct {
	Revision int
	Items    map[string]installedExpression
}
type expressionChange struct {
	Action, Name, Input, Config, Pick string
	Node                              domain.NodeID
	Spec                              extension.Spec
	Revision, Version                 int
	Zip                               []byte
}

func (h *Hub) expressions(ctx context.Context) (expressions, error) {
	v := expressions{Items: map[string]installedExpression{}}
	raw, e := h.store.GetSystemState(ctx, extensionsKey)
	if errors.Is(e, sql.ErrNoRows) {
		return v, nil
	}
	if e != nil {
		return v, e
	}
	e = json.Unmarshal([]byte(raw), &v)
	return v, e
}
func (h *Hub) recordExpression(ctx context.Context, item installedExpression, result string) {
	line := fmt.Sprintf("%s · %s · %s · %s · %s", time.Now().Format(time.RFC3339), item.Spec.Name, item.Spec.Event, item.Spec.Digest()[:12], result)
	_ = h.store.SetSystemState(ctx, "expression-log:"+domain.NewID("run"), line)
}
func (h *Hub) runExpression(ctx context.Context, item installedExpression, input string) (out string, err error) {
	status := say.T("运行失败")
	defer func() { h.recordExpression(context.WithoutCancel(ctx), item, status) }()
	job := extension.Job{Spec: item.Spec, Input: input}
	var reply extension.Reply
	if item.Spec.Event == "Plugin" {
		b, e := h.nodes.callRPC(ctx, item.Node, extension.Method, job, 5*time.Second)
		if e != nil || json.Unmarshal(b, &reply) != nil || reply.Digest != item.Spec.Digest() {
			return "", say.Errorf("设备离线、版本不兼容或未收到有效的执行回执")
		}
	} else {
		reply, err = extension.Run(ctx, job)
		if err != nil {
			return "", err
		}
	}
	if store.RedactAndBoundPreview(reply.Output, 8192) != reply.Output {
		return "", say.Errorf("扩展输出被拦截")
	}
	status = say.T("已执行")
	if item.Spec.Event != "Plugin" {
		status = reply.Output
	}
	return reply.Output, nil
}
func (h *Hub) hooks(ctx context.Context, event, input string) error {
	v, e := h.expressions(ctx)
	if e != nil {
		return say.Errorf("无法核对 Hook")
	}
	for _, item := range v.Items {
		if !item.Enabled || item.Spec.Event != event {
			continue
		}
		out, e := h.runExpression(ctx, item, input)
		if (event == "PreToolUse" || event == "SessionStart") && (e != nil || out != "pass") {
			return say.Errorf("受管 Hook %s 拒绝或未能完成检查", item.Spec.Name)
		}
	}
	return nil
}
func manifest(a expressionChange) (extension.Spec, error) {
	invalid := say.Errorf("仅接受单一 Alex 插件清单，或含一个 starlark 类型检查的 Claude Hook。禁止自动导入命令")
	if len(a.Zip) > 0 {
		files, e := textArchive(a.Zip, "alex-extension.json")
		if e != nil || len(files) != 1 {
			return a.Spec, invalid
		}
		a.Config = files["alex-extension.json"]
	}
	if a.Config == "" {
		return a.Spec, nil
	}
	var cfg struct {
		Name, Script, Event string
		Hooks               map[string][]struct {
			Matcher string
			Hooks   []struct{ Type, Script string }
		}
	}
	dec := json.NewDecoder(strings.NewReader(a.Config))
	dec.DisallowUnknownFields()
	if !json.Valid([]byte(a.Config)) || dec.Decode(&cfg) != nil {
		return a.Spec, invalid
	}
	if cfg.Hooks == nil {
		return extension.Spec{Name: cfg.Name, Event: cfg.Event, Script: cfg.Script}, nil
	}
	if len(cfg.Hooks) != 1 || cfg.Script != "" || cfg.Event != "" {
		return a.Spec, invalid
	}
	for event, groups := range cfg.Hooks {
		if event == "Plugin" || len(groups) != 1 || groups[0].Matcher != "" && groups[0].Matcher != "*" || len(groups[0].Hooks) != 1 || groups[0].Hooks[0].Type != "starlark" {
			return a.Spec, invalid
		}
		return extension.Spec{Name: a.Spec.Name, Event: event, Script: groups[0].Hooks[0].Script}, nil
	}
	return a.Spec, invalid
}
func (h *Hub) editExpression(ctx context.Context, a expressionChange) (expressions, string, error) {
	h.expressionMu.Lock()
	defer h.expressionMu.Unlock()
	v, e := h.expressions(ctx)
	invalid := say.Errorf("扩展版本或状态已改变，请刷新后重试")
	if e != nil || a.Revision != v.Revision {
		return v, "", invalid
	}
	origin := ""
	if a.Action == "import" && a.Pick != "" {
		scan, err := h.discoverCapability(ctx, a.Node, "hooks", a.Pick)
		if err != nil || scan.Spec == nil || scan.Spec.Event == "Plugin" || scan.Spec.Name != scan.Items[0].Name {
			return v, "", invalid
		}
		origin = scan.Items[0].Source + " · " + scan.Items[0].File
		a.Spec = *scan.Spec
		a.Name = a.Spec.Name
		if _, exists := v.Items[a.Name]; exists {
			return v, "", invalid
		}
	} else if a.Action == "import" {
		a.Spec, e = manifest(a)
		if e != nil {
			return v, "", e
		}
		a.Name = a.Spec.Name
	}
	item, ok := v.Items[a.Name]
	if !ok && a.Action != "import" {
		return v, "", invalid
	}
	result := ""
	switch a.Action {
	case "import":
		if !a.Spec.Valid() || store.RedactAndBoundPreview(a.Spec.Script, 4096) != a.Spec.Script {
			return v, "", say.Errorf("请检查名称、事件和受限表达式，移除凭据")
		}
		if a.Spec.Event == "Plugin" && a.Node == "" {
			return v, "", say.Errorf("请选择安装设备")
		}
		if item.Enabled || ok && item.Spec.Event != a.Spec.Event {
			return v, "", say.Errorf("请先停用旧版本，且不能修改事件类型")
		}
		if ok && item.Spec == a.Spec && item.Node == a.Node {
			return v, "", nil
		}
		if ok {
			item.archiveCurrent()
		}
		if len(item.History) > 30 || !ok && len(v.Items) >= 32 {
			return v, "", say.Errorf("扩展或修订数超限")
		}
		item.Origin = origin
		item.ScanID = a.Pick
		item.Spec = a.Spec
		item.Node = a.Node
		item.Verified = false
	case "verify":
		if len(a.Input) > 8192 || store.RedactAndBoundPreview(a.Input, 8192) != a.Input {
			return v, "", say.Errorf("请使用简短、无凭据的测试文本")
		}
		result, e = h.runExpression(ctx, item, a.Input)
		if e != nil {
			return v, "", e
		}
		item.Verified = true
	case "enable":
		if !item.Verified {
			return v, "", say.Errorf("需先取得当前版本的执行回执")
		}
		item.Enabled = true
	case "disable":
		item.Enabled = false
	case "rollback":
		if a.Version < 1 || a.Version > len(item.History) {
			return v, "", invalid
		}
		item.archiveCurrent()
		prior := item.HistorySources[a.Version-1]
		item.Origin = prior.Origin
		item.ScanID = prior.ScanID
		item.Node = prior.Node
		item.Spec = item.History[a.Version-1]
		item.Enabled = false
		item.Verified = false
	default:
		return v, "", invalid
	}
	v.Items[a.Name] = item
	v.Revision++
	b, e := json.Marshal(v)
	if e != nil || len(b) > 2<<20 || h.store.SetSystemState(ctx, extensionsKey, string(b)) != nil {
		return v, "", say.Errorf("扩展库保存失败")
	}
	h.recordExpression(ctx, item, a.Action)
	return v, result, nil
}
func (h *Hub) expressionSettings(w http.ResponseWriter, r *http.Request) {
	var v expressions
	var e error
	result := ""
	switch r.Method {
	case http.MethodGet:
		v, e = h.expressions(r.Context())
	case http.MethodPost:
		var a expressionChange
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
		dec.DisallowUnknownFields()
		if dec.Decode(&a) != nil {
			http.Error(w, say.T("参数错误"), 400)
			return
		}
		v, result, e = h.editExpression(r.Context(), a)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if e != nil {
		http.Error(w, e.Error(), http.StatusConflict)
		return
	}
	var log []string
	rows, e := h.store.Reader().QueryContext(r.Context(), "SELECT value FROM system_state WHERE key GLOB 'expression-log:*' ORDER BY rowid DESC LIMIT 30")
	if e == nil {
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var s string
			if rows.Scan(&s) == nil {
				log = append(log, s)
			}
		}
	}
	writeJSON(w, 200, map[string]any{"Library": v, "Result": result, "Log": log})
}
