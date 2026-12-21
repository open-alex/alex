package hub

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image/gif"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

func TestFeishuSpinnerGIF(t *testing.T) {
	data, err := generateFeishuSpinnerGIF()
	if err != nil {
		t.Fatalf("generateFeishuSpinnerGIF: %v", err)
	}
	decoded, err := gif.DecodeAll(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("gif.DecodeAll: %v", err)
	}
	if len(decoded.Image) != 12 {
		t.Fatalf("expected 12 frames, got %d", len(decoded.Image))
	}
	if decoded.Config.Width != 40 || decoded.Config.Height != 40 {
		t.Fatalf("expected 40x40, got %dx%d", decoded.Config.Width, decoded.Config.Height)
	}
	if decoded.LoopCount != 0 {
		t.Fatalf("expected LoopCount=0 (infinite), got %d", decoded.LoopCount)
	}
	for i, d := range decoded.Delay {
		if d != 6 {
			t.Fatalf("frame %d delay=%d, want 6 (60ms)", i, d)
		}
	}
}

func TestFeishuCardMarkdownBudgetCheckboxImagesAndFences(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 6; i++ {
		fmt.Fprintf(&b, "### Table %d\n\n| ColA | ColB |\n| --- | --- |\n| R%d | V%d |\n\n", i, i, i)
	}
	b.WriteString("- [x] 已完成任务\n")
	b.WriteString("- [ ] 待办任务\n")
	b.WriteString("![架构图](https://example.com/arch.png)\n")
	b.WriteString("![原生图](img_v3_native_key)\n")
	b.WriteString("```markdown\n- [ ] code checkbox stays untouched\n| A | B |\n| - | - |\n| 1 | 2 |\n")

	res := adaptFeishuMarkdown(b.String(), feishuCardMDOptions{
		RemainingTables: feishuMaxNativeTables,
	})
	if res.NativeTables != 4 {
		t.Fatalf("NativeTables=%d, want 4", res.NativeTables)
	}
	if res.DegradedTables != 2 {
		t.Fatalf("DegradedTables=%d, want 2", res.DegradedTables)
	}
	if !strings.Contains(res.Content, "- ☑ 已完成任务") || !strings.Contains(res.Content, "- ☐ 待办任务") {
		t.Fatalf("expected checkbox degradation, got:\n%s", res.Content)
	}
	if !strings.Contains(res.Content, "[查看图片：架构图](https://example.com/arch.png)") {
		t.Fatalf("expected external image link conversion, got:\n%s", res.Content)
	}
	if !strings.Contains(res.Content, "![原生图](img_v3_native_key)") {
		t.Fatalf("expected native img_key preservation, got:\n%s", res.Content)
	}
	if !strings.Contains(res.Content, "- [ ] code checkbox stays untouched") {
		t.Fatalf("expected checkbox inside code fence to stay intact, got:\n%s", res.Content)
	}
	if !strings.HasSuffix(res.Content, "\n```") {
		t.Fatalf("expected unclosed fence to auto-close, got:\n%s", res.Content)
	}

	// Verify table truncation with fence balance.
	trunc, didTrunc := truncateFeishuMarkdown("```go\nfunc main() {\n\tprintln(1)\n}", 15, "")
	if !didTrunc || !strings.Contains(trunc, "\n```") {
		t.Fatalf("expected truncation with closed fence, didTrunc=%v out:\n%s", didTrunc, trunc)
	}
}

func TestFeishuCardScrubVsAppLink(t *testing.T) {
	baseURL := "https://alex.example.com"
	raw := "查看 [会话](https://alex.example.com/c/thr_123) 或 [外链](https://github.com/org/repo) 也可打开 /missions/m1 /telemetry /knowledge/doc /automations/a1 /nodes /models /channels /settings https://applink.feishu.cn/client/web_url/open?mode=sidebar-semi&url=foo"

	scrubbed := scrubFeishuInternalLinks(raw, baseURL)
	for _, forbidden := range []string{
		"alex.example.com/c/thr_123",
		"/missions/m1",
		"/telemetry",
		"/knowledge/doc",
		"/automations/a1",
		"/nodes",
		"/models",
		"/channels",
		"/settings",
		"applink.feishu.cn/client/web_url/open",
	} {
		if strings.Contains(scrubbed, forbidden) {
			t.Fatalf("restricted scrub leaked %q in:\n%s", forbidden, scrubbed)
		}
	}
	if !strings.Contains(scrubbed, "https://github.com/org/repo") {
		t.Fatalf("scrub must keep external github link, got:\n%s", scrubbed)
	}

	wrapped := rewriteFeishuMarkdownAppLinks(raw, baseURL, "feishu", feishuLinkOpenSidebarSemi)
	if !strings.Contains(wrapped, "https://applink.feishu.cn/client/web_url/open?mode=sidebar-semi&url=https%3A%2F%2Falex.example.com%2Fc%2Fthr_123") {
		t.Fatalf("expected feishu sidebar-semi AppLink, got:\n%s", wrapped)
	}
	if !strings.Contains(wrapped, "[外链](https://github.com/org/repo)") {
		t.Fatalf("expected third-party link untouched, got:\n%s", wrapped)
	}

	larkWin := wrapFeishuAppLink("https://alex.example.com/c/thr_1", baseURL, "lark", feishuLinkOpenWindow)
	if !strings.HasPrefix(larkWin, "https://applink.larksuite.com/client/web_url/open?mode=window&width=1180&height=800&url=") {
		t.Fatalf("unexpected lark window AppLink: %s", larkWin)
	}
	ext := wrapFeishuAppLink("https://alex.example.com/c/thr_1", baseURL, "feishu", feishuLinkOpenExternal)
	if ext != "https://alex.example.com/c/thr_1" {
		t.Fatalf("expected external mode to stay unwrapped, got %s", ext)
	}
}

func TestFeishuTurnCardRunningVsCompletedAndBudget(t *testing.T) {
	runningSnap := FeishuTurnCardSnapshot{
		ThreadID:  "thr_abc",
		SessionID: "ses_xyz",
		Title:     "修复飞书卡片",
		NodeName:  "mbp",
		Harness:   "claude",
		Model:     "sonnet-4",
		State:     FeishuTurnStateRunning,
		Phase:     "正在检索代码…",
		Elapsed:   12 * time.Second,
		Thinking:  []string{"先检查 card schema 与限制"},
		Tools: []FeishuToolStep{
			{
				ID:      "t1",
				RawTool: "mcp__alex__alex_kb_search",
				Summary: "搜索飞书规范",
				Input:   `{"query":"cardkit"}`,
				Output:  "命中 3 条记录",
				Status:  "running",
				Elapsed: 2 * time.Second,
			},
		},
		WebURL: "https://alex.example.com/c/thr_abc",
	}

	opts := FeishuTurnCardOptions{
		LoadingImageKey: "img_v3_spinner",
		WebBaseURL:      "https://alex.example.com",
		Brand:           "feishu",
		LinkOpenMode:    feishuLinkOpenSidebarSemi,
	}

	runningCard := BuildFeishuTurnCard(runningSnap, opts)
	if runningCard["schema"] != "2.0" {
		t.Fatalf("expected schema 2.0, got %v", runningCard["schema"])
	}
	cfg := runningCard["config"].(map[string]any)
	if cfg["streaming_mode"] != true {
		t.Fatalf("expected streaming_mode=true while running")
	}
	if _, ok := cfg["streaming_config"]; !ok {
		t.Fatalf("expected streaming_config while running")
	}
	rawRun, err := FeishuCardJSON(runningCard)
	if err != nil {
		t.Fatalf("FeishuCardJSON: %v", err)
	}
	if strings.Contains(strings.ToLower(rawRun), "mcp__alex__") || strings.Contains(strings.ToLower(rawRun), "alex_") {
		t.Fatalf("TurnCard leaked raw internal tool prefix:\n%s", rawRun)
	}
	if !strings.Contains(rawRun, "Claude Code · sonnet-4") {
		t.Fatalf("expected friendly Harness · Model badge, got:\n%s", rawRun)
	}
	if !strings.Contains(rawRun, "img_v3_spinner") {
		t.Fatalf("expected custom spinner img_key in running card")
	}
	if !strings.Contains(rawRun, `"action":"interrupt"`) {
		t.Fatalf("expected interrupt callback button in running card")
	}
	if !strings.Contains(rawRun, `"expanded":true`) {
		t.Fatalf("expected trace_overview expanded=true while running")
	}
	if strings.Contains(rawRun, "$0.00") {
		t.Fatalf("expected zero cost to be omitted in footer")
	}

	// Fallback to standard loading_outlined when LoadingImageKey is empty.
	noImgRaw, _ := FeishuCardJSON(BuildFeishuTurnCard(runningSnap, FeishuTurnCardOptions{}))
	if !strings.Contains(noImgRaw, "loading_outlined") {
		t.Fatalf("expected fallback loading_outlined icon when LoadingImageKey is empty")
	}

	// Completed state auto-collapses trace_overview and removes interrupt/retry buttons.
	doneSnap := runningSnap
	doneSnap.State = FeishuTurnStateCompleted
	doneSnap.Markdown = "已经完成修复。"
	doneSnap.TokensIn = 1500
	doneSnap.TokensOut = 420
	doneSnap.CostUSD = 0.0125
	doneSnap.Tools[0].Status = "done"

	doneCard := BuildFeishuTurnCard(doneSnap, opts)
	doneCfg := doneCard["config"].(map[string]any)
	if doneCfg["streaming_mode"] != false {
		t.Fatalf("expected streaming_mode=false when completed")
	}
	rawDone, _ := FeishuCardJSON(doneCard)
	tracePanel := findFeishuElementByID(doneCard, "trace_overview")
	if tracePanel == nil {
		t.Fatalf("missing trace_overview panel in completed card")
	}
	if tracePanel["expanded"] != false {
		t.Fatalf("expected trace_overview expanded=false when completed")
	}
	if strings.Contains(rawDone, `"action":"interrupt"`) || strings.Contains(rawDone, `"action":"retry"`) {
		t.Fatalf("expected no action buttons when completed:\n%s", rawDone)
	}
	if !strings.Contains(rawDone, "$0.0125") {
		t.Fatalf("expected positive cost in footer:\n%s", rawDone)
	}

	// Struct signature ignores pure markdown streaming text changes.
	deltaSnap := runningSnap
	deltaSnap.Markdown = "部分流式文本……"
	if FeishuTurnSnapshotStructSig(runningSnap) != FeishuTurnSnapshotStructSig(deltaSnap) {
		t.Fatalf("expected struct signature to remain stable on text-only streaming deltas")
	}
	statusChanged := runningSnap
	statusChanged.Tools = []FeishuToolStep{{ID: "t1", RawTool: "mcp__alex__alex_kb_search", Status: "done"}}
	if FeishuTurnSnapshotStructSig(runningSnap) == FeishuTurnSnapshotStructSig(statusChanged) {
		t.Fatalf("expected struct signature to change when tool status changes")
	}

	// Stress test: 25 heavy tools must degrade cleanly within 24 KiB / 180 components without leaking internal tool names.
	heavyTools := make([]FeishuToolStep, 25)
	for i := range heavyTools {
		heavyTools[i] = FeishuToolStep{
			ID:      fmt.Sprintf("step_%d", i),
			RawTool: "mcp__alex__alex_read_file_scoped",
			Summary: fmt.Sprintf("读取第 %d 个核心模块文件并检查结构", i),
			Input:   strings.Repeat(`{"path":"/internal/hub/feishu.go"}`, 15),
			Output:  strings.Repeat("output line content with details\n", 40),
			Status:  "done",
			Elapsed: time.Second,
		}
	}
	heavySnap := FeishuTurnCardSnapshot{
		ThreadID:   "thr_heavy",
		SessionID:  "ses_heavy",
		Harness:    "codex",
		Model:      "gpt-5",
		State:      FeishuTurnStateCompleted,
		Markdown:   strings.Repeat("这是一个包含较多步骤的执行摘要。\n", 40),
		Tools:      heavyTools,
		WebURL:     "https://alex.example.com/c/thr_heavy",
		Restricted: false,
	}
	heavyCard := BuildFeishuTurnCard(heavySnap, opts)
	bytesLen, comps := FeishuCardMetrics(heavyCard)
	if bytesLen > feishuSafeCardMaxBytes {
		t.Fatalf("heavy TurnCard exceeded byte budget: %d > %d", bytesLen, feishuSafeCardMaxBytes)
	}
	if comps > feishuSafeCardMaxComps {
		t.Fatalf("heavy TurnCard exceeded component budget: %d > %d", comps, feishuSafeCardMaxComps)
	}
	rawHeavy, _ := FeishuCardJSON(heavyCard)
	if strings.Contains(strings.ToLower(rawHeavy), "mcp__alex__") || strings.Contains(strings.ToLower(rawHeavy), "alex_") {
		t.Fatalf("heavy TurnCard leaked internal tool prefix")
	}
}

func TestFeishuReplyCardMultiSplitAndIsolation(t *testing.T) {
	var b strings.Builder
	b.WriteString("# 超长架构分析报告\n\n")
	for sec := 1; sec <= 6; sec++ {
		fmt.Fprintf(&b, "## 第 %d 章节：详细设计\n\n", sec)
		b.WriteString("```go\n")
		for line := 1; line <= 90; line++ {
			fmt.Fprintf(&b, "func step%d_%d() { /* payload line padding for AST split %s */ }\n", sec, line, strings.Repeat("abcdefghij", 4))
		}
		b.WriteString("```\n\n")
		b.WriteString("补充说明段落，包含内部链接 [详情](https://alex.example.com/c/thr_secret) 和外链 [仓库](https://github.com/org/repo)。\n\n")
	}
	if b.Len() < 45*1024 {
		t.Fatalf("expected test markdown >= 45 KiB, got %d bytes", b.Len())
	}

	linkOpts := FeishuCardLinkOptions{
		WebBaseURL:   "https://alex.example.com",
		Brand:        "feishu",
		LinkOpenMode: feishuLinkOpenSidebarSemi,
	}

	cards := BuildFeishuReplyCards(FeishuReplyCardInput{
		Markdown:   b.String(),
		State:      FeishuTurnStateCompleted,
		ThreadID:   "thr_secret",
		WebURL:     "https://alex.example.com/c/thr_secret",
		ChatType:   "p2p",
		Visibility: "owner_dm",
	}, linkOpts)
	if len(cards) < 2 || len(cards) > feishuReplyCardMaxSplits {
		t.Fatalf("expected 2..%d split cards, got %d", feishuReplyCardMaxSplits, len(cards))
	}
	for idx, card := range cards {
		if !withinFeishuReplyCardLimits(card) {
			bl, c := FeishuCardMetrics(card)
			t.Fatalf("split card %d exceeded safe limits: bytes=%d comps=%d", idx+1, bl, c)
		}
		raw, _ := FeishuCardJSON(card)
		wantPage := fmt.Sprintf("(%d/%d)", idx+1, len(cards))
		if !strings.Contains(raw, wantPage) {
			t.Fatalf("split card %d missing pagination marker %s", idx+1, wantPage)
		}
		// Check balanced ``` fences in every markdown element.
		for _, md := range collectFeishuMarkdownContents(card) {
			if strings.Count(md, "```")%2 != 0 {
				t.Fatalf("split card %d has unbalanced code fence:\n%s", idx+1, md)
			}
		}
	}

	// Group chat must scrub internal links and omit footer.
	groupCards := BuildFeishuReplyCards(FeishuReplyCardInput{
		Title:        "执行结果",
		Markdown:     "请查看 [内链](https://alex.example.com/c/thr_secret) 和 /nodes/mbp 与 [外链](https://github.com/org/repo)。",
		State:        FeishuTurnStateFailed,
		ErrorMessage: "secret stack trace",
		ThreadID:     "thr_secret",
		AllowRetry:   true,
		WebURL:       "https://alex.example.com/c/thr_secret",
		ChatType:     "group",
	}, linkOpts)
	if len(groupCards) != 1 {
		t.Fatalf("expected 1 group card, got %d", len(groupCards))
	}
	groupRaw, _ := FeishuCardJSON(groupCards[0])
	for _, forbidden := range []string{"alex.example.com/c/thr_secret", "/nodes/mbp", "reply_footer", "reply_retry", "secret stack trace"} {
		if strings.Contains(groupRaw, forbidden) {
			t.Fatalf("group reply card leaked %q:\n%s", forbidden, groupRaw)
		}
	}
	if !strings.Contains(groupRaw, "https://github.com/org/repo") {
		t.Fatalf("group reply card should preserve external link:\n%s", groupRaw)
	}

	// Test card sanity.
	testCard := BuildFeishuTestCard("Alex 测试", "https://alex.example.com/channels", "feishu")
	testRaw, _ := FeishuCardJSON(testCard)
	if !strings.Contains(testRaw, "Alex 测试") || !strings.Contains(testRaw, "applink.feishu.cn/client/web_url/open") {
		t.Fatalf("unexpected test card:\n%s", testRaw)
	}
}

func TestFeishuApprovalCardHumanizationAndResolution(t *testing.T) {
	now := time.Date(2026, 12, 20, 14, 35, 0, 0, time.Local)
	cmdApproval := domain.Approval{
		ID:     "apr_0123456789abcdef",
		NodeID: "mbp",
		Kind:   "tool_perm",
		Payload: `{
			"kind": "command",
			"command": "/bin/zsh -lc 'git status && go test ./internal/hub/...'",
			"cwd": "/Users/dev/alex",
			"availableDecisions": ["accept", "acceptForSession", "decline", "cancel"]
		}`,
	}
	linkOpts := FeishuCardLinkOptions{
		WebBaseURL:   "https://alex.example.com",
		Brand:        "feishu",
		LinkOpenMode: feishuLinkOpenSidebarSemi,
	}

	pending := BuildFeishuApprovalCard(FeishuApprovalCardInput{
		Approval:    cmdApproval,
		NodeName:    "MacBook Pro",
		ThreadTitle: "[[alex-delta:1]]排查飞书卡片",
		WebURL:      "https://alex.example.com/c/thr_1",
	}, linkOpts)
	pendingRaw, err := FeishuCardJSON(pending)
	if err != nil {
		t.Fatalf("FeishuCardJSON: %v", err)
	}
	if strings.Contains(pendingRaw, "availableDecisions") || strings.Contains(pendingRaw, "acceptForSession") {
		t.Fatalf("approval card leaked raw availableDecisions:\n%s", pendingRaw)
	}
	if strings.Contains(pendingRaw, "/bin/zsh -lc") {
		t.Fatalf("approval card failed to strip outer shell wrapper:\n%s", pendingRaw)
	}
	pendingMD := strings.Join(collectFeishuMarkdownContents(pending), "\n")
	if !strings.Contains(pendingMD, "git status && go test ./internal/hub/...") {
		t.Fatalf("approval card missing cleaned command in markdown:\n%s", pendingMD)
	}
	if !strings.Contains(pendingRaw, `"background_style":"grey"`) {
		t.Fatalf("approval card missing grey inset preview box")
	}
	if !strings.Contains(pendingRaw, `"decision":"approve"`) || !strings.Contains(pendingRaw, `"decision":"deny"`) {
		t.Fatalf("approval card missing approve/deny callbacks:\n%s", pendingRaw)
	}
	if !strings.Contains(pendingRaw, `"action":"approval_resolve"`) {
		t.Fatalf("approval card missing approval_resolve action")
	}

	// MCP approval uses protocol.HumanizeTool without leaking prefix.
	mcpApproval := domain.Approval{
		ID:      "apr_mcp_1",
		Kind:    "tool_perm",
		Payload: `{"tool":"mcp__alex__alex_write_file_scoped","args":{"path":"docs/note.md","content":"hello world"}}`,
	}
	mcpRaw, _ := FeishuCardJSON(BuildFeishuApprovalCard(FeishuApprovalCardInput{
		Approval:   mcpApproval,
		Restricted: true,
		WebURL:     "https://alex.example.com/c/thr_1",
	}, linkOpts))
	if strings.Contains(strings.ToLower(mcpRaw), "mcp__alex__") || strings.Contains(strings.ToLower(mcpRaw), "alex_") {
		t.Fatalf("MCP approval card leaked raw tool prefix:\n%s", mcpRaw)
	}
	if !strings.Contains(mcpRaw, "请求写入文件") {
		t.Fatalf("MCP approval card missing humanized tool name:\n%s", mcpRaw)
	}
	if strings.Contains(mcpRaw, "查看详情") {
		t.Fatalf("restricted approval card must omit detail link")
	}

	// Resolved card keeps preview box and removes all buttons.
	resolved := BuildFeishuResolvedApprovalCard(FeishuApprovalResolution{
		Approval:    cmdApproval,
		NodeName:    "MacBook Pro",
		ThreadTitle: "排查飞书卡片",
		Approved:    true,
		ResolvedVia: "feishu",
		Note:        "已确认安全",
		ResolvedAt:  now,
		WebURL:      "https://alex.example.com/c/thr_1",
	}, linkOpts)
	resolvedRaw, _ := FeishuCardJSON(resolved)
	if strings.Contains(resolvedRaw, `"tag":"button"`) {
		t.Fatalf("resolved approval card must not contain buttons:\n%s", resolvedRaw)
	}
	if !strings.Contains(resolvedRaw, "已批准") || !strings.Contains(resolvedRaw, "飞书端") || !strings.Contains(resolvedRaw, "14:35") || !strings.Contains(resolvedRaw, "已确认安全") {
		t.Fatalf("resolved approval card missing outcome metadata:\n%s", resolvedRaw)
	}
	resolvedMD := strings.Join(collectFeishuMarkdownContents(resolved), "\n")
	if !strings.Contains(resolvedMD, "git status && go test ./internal/hub/...") {
		t.Fatalf("resolved approval card must retain preview box command:\n%s", resolvedMD)
	}
}

func findFeishuElementByID(root any, targetID string) map[string]any {
	switch node := root.(type) {
	case map[string]any:
		if id, ok := node["element_id"].(string); ok && id == targetID {
			return node
		}
		for _, child := range node {
			if found := findFeishuElementByID(child, targetID); found != nil {
				return found
			}
		}
	case []map[string]any:
		for _, child := range node {
			if found := findFeishuElementByID(child, targetID); found != nil {
				return found
			}
		}
	case []any:
		for _, child := range node {
			if found := findFeishuElementByID(child, targetID); found != nil {
				return found
			}
		}
	}
	return nil
}

func collectFeishuMarkdownContents(root any) []string {
	var out []string
	var walk func(any)
	walk = func(v any) {
		switch node := v.(type) {
		case map[string]any:
			if tag, ok := node["tag"].(string); ok && tag == "markdown" {
				if content, ok := node["content"].(string); ok {
					out = append(out, content)
				}
			}
			for _, child := range node {
				walk(child)
			}
		case []map[string]any:
			for _, child := range node {
				walk(child)
			}
		case []any:
			for _, child := range node {
				walk(child)
			}
		}
	}
	walk(root)
	return out
}

func TestFeishuCardNoJSONV2OrInvalidEncoding(t *testing.T) {
	// Sanity-check that every builder outputs valid JSON via standard encoding/json.
	card := BuildFeishuTurnCard(FeishuTurnCardSnapshot{
		State:   FeishuTurnStateRunning,
		Harness: "agy",
		Model:   "gemini",
	}, FeishuTurnCardOptions{})
	b, err := json.Marshal(card)
	if err != nil || len(b) == 0 {
		t.Fatalf("json.Marshal failed: %v", err)
	}
}
