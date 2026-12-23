package protocol

import "strings"

// ToolLabel describes the human-friendly Chinese label and category for any tool name.
type ToolLabel struct {
	DisplayName string `json:"display_name"`
	Category    string `json:"category"` // "file" | "command" | "knowledge" | "history" | "comms" | "security" | "search" | "thinking" | "mission" | "tool"
	IsInternal  bool   `json:"is_internal"`
}

var internalToolLabels = map[string]ToolLabel{
	"alex_scan_repositories":            {DisplayName: "扫描已授权仓库", Category: "file", IsInternal: true},
	"alex_list_projects":                {DisplayName: "列出项目", Category: "file", IsInternal: true},
	"alex_list_repositories":            {DisplayName: "查看仓库清单", Category: "file", IsInternal: true},
	"alex_get_project_meta":             {DisplayName: "查看项目仓库关系", Category: "file", IsInternal: true},
	"alex_suggest_project_repositories": {DisplayName: "识别相关仓库", Category: "file", IsInternal: true},
	"alex_prepare_project":              {DisplayName: "准备项目关联建议", Category: "file", IsInternal: true},

	"alex_read_file_scoped":  {DisplayName: "读取文件", Category: "file", IsInternal: true},
	"alex_write_file_scoped": {DisplayName: "写入文件", Category: "file", IsInternal: true},
	"alex_worktree_info":     {DisplayName: "查看工作区", Category: "file", IsInternal: true},
	"alex_history_recent":    {DisplayName: "查看近期对话", Category: "history", IsInternal: true},
	"alex_history_search":    {DisplayName: "检索对话历史", Category: "history", IsInternal: true},
	"alex_thread_list":       {DisplayName: "查看对话列表", Category: "history", IsInternal: true},
	"alex_thread_search":     {DisplayName: "检索历史消息", Category: "history", IsInternal: true},
	"alex_extension_list":    {DisplayName: "查看授权工具", Category: "tool", IsInternal: true},
	"alex_extension_call":    {DisplayName: "调用授权工具", Category: "tool", IsInternal: true},
	"alex_kb_search":         {DisplayName: "检索知识库", Category: "knowledge", IsInternal: true},
	"alex_kb_read":           {DisplayName: "读取知识文档", Category: "knowledge", IsInternal: true},
	"alex_kb_write":          {DisplayName: "写入知识库", Category: "knowledge", IsInternal: true},
	"alex_kb_links":          {DisplayName: "查看知识关联", Category: "knowledge", IsInternal: true},
	"alex_kb_forget":         {DisplayName: "遗忘知识文档", Category: "knowledge", IsInternal: true},
	"alex_session_send":      {DisplayName: "跨会话发送", Category: "comms", IsInternal: true},
	"alex_im_history":        {DisplayName: "读取飞书历史", Category: "comms", IsInternal: true},
	"alex_im_search":         {DisplayName: "搜索飞书消息", Category: "comms", IsInternal: true},
	"alex_secret_list":       {DisplayName: "查看凭据清单", Category: "security", IsInternal: true},
	"alex_secret_use":        {DisplayName: "调用受控凭据", Category: "security", IsInternal: true},
	"alex_approval_request":  {DisplayName: "发起审批请求", Category: "security", IsInternal: true},
	"alex_mission_status":    {DisplayName: "查看事项状态", Category: "mission", IsInternal: true},
	"alex_owner_request":     {DisplayName: "按你的要求登记", Category: "mission", IsInternal: true},
	"alex_mission_revise":    {DisplayName: "修订事项记录", Category: "mission", IsInternal: true},
	"alex_mission_instruct":  {DisplayName: "下发事项指令", Category: "mission", IsInternal: true},
	"alex_task_update":       {DisplayName: "更新任务进展", Category: "mission", IsInternal: true},
	"alex_ping":              {DisplayName: "连通性探测", Category: "tool", IsInternal: true},
}

var nativeToolLabels = map[string]ToolLabel{
	"commandexecution": {DisplayName: "运行命令", Category: "command"},
	"shell":            {DisplayName: "运行命令", Category: "command"},
	"bash":             {DisplayName: "运行命令", Category: "command"},
	"filechange":       {DisplayName: "编辑文件", Category: "file"},
	"file_change":      {DisplayName: "编辑文件", Category: "file"},
	"edit":             {DisplayName: "编辑文件", Category: "file"},
	"notebookedit":     {DisplayName: "编辑 Notebook", Category: "file"},
	"write":            {DisplayName: "写入文件", Category: "file"},
	"read":             {DisplayName: "读取文件", Category: "file"},
	"read_file":        {DisplayName: "读取文件", Category: "file"},
	"glob":             {DisplayName: "查找文件", Category: "file"},
	"grep":             {DisplayName: "搜索代码", Category: "search"},
	"websearch":        {DisplayName: "网络检索", Category: "search"},
	"web_search":       {DisplayName: "网络检索", Category: "search"},
	"webfetch":         {DisplayName: "打开网页", Category: "search"},
	"reasoning":        {DisplayName: "思考过程", Category: "thinking"},
}

// HumanizeTool returns a clean Chinese display label and internal flag without exposing
// raw "MCP" or "alex_" prefixes to end users.
func HumanizeTool(rawTool string) ToolLabel {
	t := strings.TrimSpace(rawTool)
	low := strings.ToLower(t)
	// Strip mcp__alex__ or alex/ prefixes emitted by native CLIs.
	for _, prefix := range []string{"mcp__alex__", "alex/", "alex:"} {
		if strings.HasPrefix(low, prefix) {
			low = strings.TrimPrefix(low, prefix)
			t = t[len(prefix):]
			break
		}
	}
	if lbl, ok := internalToolLabels[low]; ok {
		return lbl
	}
	if lbl, ok := nativeToolLabels[low]; ok {
		return lbl
	}
	if strings.HasPrefix(low, "alex_") {
		return ToolLabel{DisplayName: "内部操作", Category: "tool", IsInternal: true}
	}
	if t == "" {
		return ToolLabel{DisplayName: "执行工具", Category: "tool"}
	}
	return ToolLabel{DisplayName: t, Category: "tool"}
}

// AllInternalToolLabels exposes the canonical map for tests & capability docs.
func AllInternalToolLabels() map[string]ToolLabel {
	out := make(map[string]ToolLabel, len(internalToolLabels))
	for k, v := range internalToolLabels {
		out[k] = v
	}
	return out
}
