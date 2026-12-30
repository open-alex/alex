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

var internalToolLabels = map[string]ToolLabel{
	"alex_scan_repositories":            {DisplayName: say.Later("扫描已授权仓库"), Category: "file", IsInternal: true},
	"alex_list_projects":                {DisplayName: say.Later("列出项目"), Category: "file", IsInternal: true},
	"alex_list_repositories":            {DisplayName: say.Later("查看仓库清单"), Category: "file", IsInternal: true},
	"alex_go_to_repository":             {DisplayName: say.Later("换到有这个仓库的设备"), Category: "file", IsInternal: true},
	"alex_get_project_meta":             {DisplayName: say.Later("查看项目仓库关系"), Category: "file", IsInternal: true},
	"alex_suggest_project_repositories": {DisplayName: say.Later("识别相关仓库"), Category: "file", IsInternal: true},
	"alex_prepare_project":              {DisplayName: say.Later("准备项目关联建议"), Category: "file", IsInternal: true},

	"alex_read_file_scoped":  {DisplayName: say.Later("读取文件"), Category: "file", IsInternal: true},
	"alex_write_file_scoped": {DisplayName: say.Later("写入文件"), Category: "file", IsInternal: true},
	"alex_worktree_info":     {DisplayName: say.Later("查看工作区"), Category: "file", IsInternal: true},
	"alex_history_recent":    {DisplayName: say.Later("查看近期对话"), Category: "history", IsInternal: true},
	"alex_history_search":    {DisplayName: say.Later("检索对话历史"), Category: "history", IsInternal: true},
	"alex_device_list":       {DisplayName: say.Later("查看设备"), Category: "history", IsInternal: true},
	"alex_device_sessions":   {DisplayName: say.Later("登记设备上的会话"), Category: "history", IsInternal: true},
	"alex_thread_list":       {DisplayName: say.Later("查看对话列表"), Category: "history", IsInternal: true},
	"alex_thread_search":     {DisplayName: say.Later("检索历史消息"), Category: "history", IsInternal: true},
	"alex_extension_list":    {DisplayName: say.Later("查看授权工具"), Category: "tool", IsInternal: true},
	"alex_extension_call":    {DisplayName: say.Later("调用授权工具"), Category: "tool", IsInternal: true},
	"alex_kb_search":         {DisplayName: say.Later("检索知识库"), Category: "knowledge", IsInternal: true},
	"alex_kb_read":           {DisplayName: say.Later("读取知识文档"), Category: "knowledge", IsInternal: true},
	"alex_kb_write":          {DisplayName: say.Later("写入知识库"), Category: "knowledge", IsInternal: true},
	"alex_kb_links":          {DisplayName: say.Later("查看知识关联"), Category: "knowledge", IsInternal: true},
	"alex_kb_forget":         {DisplayName: say.Later("遗忘知识文档"), Category: "knowledge", IsInternal: true},
	"alex_session_send":      {DisplayName: say.Later("跨会话发送"), Category: "comms", IsInternal: true},
	"alex_im_history":        {DisplayName: say.Later("读取飞书历史"), Category: "comms", IsInternal: true},
	"alex_im_search":         {DisplayName: say.Later("搜索飞书消息"), Category: "comms", IsInternal: true},
	"alex_secret_list":       {DisplayName: say.Later("查看凭据清单"), Category: "security", IsInternal: true},
	"alex_secret_use":        {DisplayName: say.Later("调用受控凭据"), Category: "security", IsInternal: true},
	FormerAskTool:            {DisplayName: say.Later("发起审批请求"), Category: "security", IsInternal: true},
	ChoiceTool:               {DisplayName: say.Later("请你选一个做法"), Category: "mission", IsInternal: true},
	ProductTool:              {DisplayName: say.Later("记下做出了什么"), Category: "mission", IsInternal: true},
	"alex_mission_status":    {DisplayName: say.Later("查看事项状态"), Category: "mission", IsInternal: true},
	"alex_owner_request":     {DisplayName: say.Later("按你的要求登记"), Category: "mission", IsInternal: true},
	"alex_mission_revise":    {DisplayName: say.Later("修订事项记录"), Category: "mission", IsInternal: true},
	"alex_mission_instruct":  {DisplayName: say.Later("下发事项指令"), Category: "mission", IsInternal: true},
	"alex_task_update":       {DisplayName: say.Later("更新任务进展"), Category: "mission", IsInternal: true},
	HistoryTool:              {DisplayName: say.Later("翻看你说过的话"), Category: "history", IsInternal: true},
	MeetTool:                 {DisplayName: say.Later("准备卡片"), Category: "history", IsInternal: true},
	DeskStartTool:            {DisplayName: say.Later("派出任务"), Category: "mission", IsInternal: true},
	DeskStopTool:             {DisplayName: say.Later("请你确认停哪件"), Category: "mission", IsInternal: true},
	DeskPassTool:             {DisplayName: say.Later("原话转交"), Category: "mission", IsInternal: true},
	DeskTaskTool:             {DisplayName: say.Later("查看派出的任务"), Category: "mission", IsInternal: true},
	DeskInboxTool:            {DisplayName: say.Later("查看收件箱"), Category: "mission", IsInternal: true},
	DeskSettleTool:           {DisplayName: say.Later("登记处置"), Category: "mission", IsInternal: true},
	DeskNoteTool:             {DisplayName: say.Later("记下进行到哪"), Category: "mission", IsInternal: true},
	"alex_ping":              {DisplayName: say.Later("连通性探测"), Category: "tool", IsInternal: true},
}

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

// HumanizeTool returns a clean display label and internal flag without exposing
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
