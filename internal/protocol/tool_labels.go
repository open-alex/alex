package protocol

import (
	"strings"

	"github.com/open-alex/alex/internal/say"
)

// ToolLabel describes the human-friendly label and category for any tool name.
type ToolLabel struct {
	DisplayName string `json:"display_name"`
	Category    string `json:"category"` // "file" | "command" | "knowledge" | "history" | "comms" | "security" | "search" | "thinking" | "mission" | "tool"
	IsInternal  bool   `json:"is_internal"`
}

var internalToolLabels = func() map[string]ToolLabel {
	// Old transcripts can name tools which the gateway no longer accepts.
	labels := map[string]ToolLabel{
		"alex_history_recent":   {DisplayName: say.Later("查看近期对话"), Category: "history", IsInternal: true},
		"alex_history_search":   {DisplayName: say.Later("检索对话历史"), Category: "history", IsInternal: true},
		"alex_mission_instruct": {DisplayName: say.Later("下发事项指令"), Category: "mission", IsInternal: true},
	}
	for _, tool := range Builtins() {
		labels[tool.Name] = tool.Label
	}
	return labels
}()

var nativeToolLabels = map[string]ToolLabel{
	"commandexecution": {DisplayName: say.Later("运行命令"), Category: "command"},
	"shell":            {DisplayName: say.Later("运行命令"), Category: "command"},
	"bash":             {DisplayName: say.Later("运行命令"), Category: "command"},
	"filechange":       {DisplayName: say.Later("编辑文件"), Category: "file"},
	"file_change":      {DisplayName: say.Later("编辑文件"), Category: "file"},
	"edit":             {DisplayName: say.Later("编辑文件"), Category: "file"},
	"notebookedit":     {DisplayName: say.Later("编辑 Notebook"), Category: "file"},
	"write":            {DisplayName: say.Later("写入文件"), Category: "file"},
	"read":             {DisplayName: say.Later("读取文件"), Category: "file"},
	"browser_navigate": {DisplayName: say.Later("打开网页"), Category: "tool"},
	"view_image":       {DisplayName: say.Later("查看图片"), Category: "file"},
	"read_file":        {DisplayName: say.Later("读取文件"), Category: "file"},
	"write_file":       {DisplayName: say.Later("写入文件"), Category: "file"},
	"edit_file":        {DisplayName: say.Later("编辑文件"), Category: "file"},
	"run_command":      {DisplayName: say.Later("运行命令"), Category: "command"},
	"search_web":       {DisplayName: say.Later("网络检索"), Category: "search"},
	"glob":             {DisplayName: say.Later("查找文件"), Category: "file"},
	"grep":             {DisplayName: say.Later("搜索代码"), Category: "search"},
	"websearch":        {DisplayName: say.Later("网络检索"), Category: "search"},
	"web_search":       {DisplayName: say.Later("网络检索"), Category: "search"},
	"webfetch":         {DisplayName: say.Later("打开网页"), Category: "search"},
	"reasoning":        {DisplayName: say.Later("思考过程"), Category: "thinking"},
	"helper_report":    {DisplayName: say.Later("回报"), Category: "tool"},
	"helper_input":     {DisplayName: say.Later("补话"), Category: "tool"},
	"helper_note":      {DisplayName: say.Later("进展"), Category: "tool"},
	"helper_agent":     {DisplayName: say.Later("派助手去做"), Category: "tool"},
	"agent":            {DisplayName: say.Later("派助手去做"), Category: "tool"},
	"task":             {DisplayName: say.Later("派助手去做"), Category: "tool"},
	"helper_done":      {DisplayName: say.Later("助手交回结果"), Category: "tool"},
	"helper_stopped":   {DisplayName: say.Later("助手停下了"), Category: "tool"},
}

// BareToolName removes the server prefix that native CLIs put on a tool name.
func BareToolName(rawTool string) string {
	t := strings.TrimSpace(rawTool)
	low := strings.ToLower(t)
	for _, prefix := range []string{"mcp__alex__", "alex/", "alex:"} {
		if strings.HasPrefix(low, prefix) {
			return t[len(prefix):]
		}
	}
	return t
}

// HumanizeTool returns a clean display label and internal flag without exposing
// raw "MCP" or "alex_" prefixes to end users.
func HumanizeTool(rawTool string) ToolLabel {
	t := BareToolName(rawTool)
	low := strings.ToLower(t)
	if lbl, ok := internalToolLabels[low]; ok {
		lbl.DisplayName = say.T(lbl.DisplayName)
		return lbl
	}
	if lbl, ok := nativeToolLabels[low]; ok {
		lbl.DisplayName = say.T(lbl.DisplayName)
		return lbl
	}
	if strings.HasPrefix(low, "alex_") {
		return ToolLabel{DisplayName: say.T("内部操作"), Category: "tool", IsInternal: true}
	}
	if strings.HasPrefix(low, "browser_") {
		if strings.HasSuffix(low, "screenshot") {
			return ToolLabel{DisplayName: say.T("网页截图"), Category: "tool"}
		}
		return ToolLabel{DisplayName: say.T("操作浏览器"), Category: "tool"}
	}
	if t == "" {
		return ToolLabel{DisplayName: say.T("执行工具"), Category: "tool"}
	}
	return ToolLabel{DisplayName: t, Category: "tool"}
}

// AllInternalToolLabels exposes the canonical map for tests & capability docs.
func AllInternalToolLabels() map[string]ToolLabel {
	out := make(map[string]ToolLabel, len(internalToolLabels))
	for k, v := range internalToolLabels {
		v.DisplayName = say.T(v.DisplayName)
		out[k] = v
	}
	return out
}
