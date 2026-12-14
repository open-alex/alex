package feishu

import (
	"encoding/json/v2"
	"strings"
	"testing"
	"time"

	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"

	"github.com/open-alex/alex/pkg/plugin"
)

func TestBuildTurnCardBorderlessTraceStructure(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name              string
		snap              plugin.TurnCardSnapshot
		wantStreamingMode bool
		wantContains      []string
		wantAbsent        []string
	}{
		{
			name: "running with trace overview expanded and top-right interrupt",
			snap: plugin.TurnCardSnapshot{
				State:    plugin.TurnStateRunning,
				RunID:    "run-12345678",
				MatterID: "m-1",
				Title:    "排查告警",
				Harness:  "agy",
				Model:    "gemini-4-carbon-medium",
				Tools: []plugin.ToolActivity{
					{Name: "read_file", Status: "done", Summary: "internal/server/node_hub.go", Elapsed: 1 * time.Second},
					{Name: "run_command", Status: "running", Summary: "go test ./...", Input: "go test -race ./..."},
				},
				Markdown: "```go\nfunc main() {",
				Elapsed:  5 * time.Second,
			},
			wantStreamingMode: true,
			wantContains: []string{
				`"element_id":"trace_overview"`,
				`"expanded":true`,
				`"element_id":"trace_tool_0"`,
				`"token":"file-link-text_outlined"`,
				`"token":"command_outlined"`,
				`"element_id":"task_action_row"`,
				`"action":"interrupt"`,
				`"trace_running"`,
				`\n` + "```",
			},
		},
		{
			name: "completed card has no header banner, auto-collapses trace, and drops action button",
			snap: plugin.TurnCardSnapshot{
				State:    plugin.TurnStateCompleted,
				RunID:    "run-22223333",
				MatterID: "m-1",
				Title:    "分析完成",
				Harness:  "agy",
				Model:    "gemini-4-carbon-medium",
				NodeID:   "local-workstation",
				Tools: []plugin.ToolActivity{
					{Name: "read_file", Status: "done", Summary: "config.toml"},
				},
				Markdown:  "全部检查通过。",
				TokensIn:  1500,
				TokensOut: 250,
				CostUSD:   0.0123,
				Elapsed:   65 * time.Second,
				WebURL:    "http://127.0.0.1:9740/?m=m-1",
			},
			wantStreamingMode: false,
			wantContains: []string{
				`"element_id":"trace_overview"`,
				`"expanded":false`,
				`"text_size":"x-small"`,
				"1.5k/250 tok",
				"查看详情",
			},
			wantAbsent: []string{
				`"action":"interrupt"`,
				`"action":"retry"`,
				`"tag":"hr"`,
			},
		},
		{
			name: "failed card shows top-right retry and error tag",
			snap: plugin.TurnCardSnapshot{
				State:        plugin.TurnStateFailed,
				RunID:        "run-33334444",
				MatterID:     "m-1",
				Title:        "执行失败",
				ErrorMessage: "upstream 503",
			},
			wantStreamingMode: false,
			wantContains: []string{
				`"action":"retry"`,
				"upstream 503",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			card := BuildTurnCard(tc.snap)
			if card["schema"] != "2.0" {
				t.Fatalf("expected schema 2.0, got %v", card["schema"])
			}
			// Main trace turn cards intentionally omit the loud colored header banner.
			if _, hasHeader := card["header"]; hasHeader {
				t.Fatalf("expected no colored header block on trace turn card")
			}
			cfg := card["config"].(map[string]any)
			if cfg["streaming_mode"] != tc.wantStreamingMode {
				t.Fatalf("expected streaming_mode=%v, got %v", tc.wantStreamingMode, cfg["streaming_mode"])
			}
			if cfg["width_mode"] != "default" {
				t.Fatalf("expected width_mode=default, got %v", cfg["width_mode"])
			}
			raw, err := json.Marshal(card)
			if err != nil {
				t.Fatalf("marshal card failed: %v", err)
			}
			s := string(raw)
			for _, sub := range tc.wantContains {
				if !strings.Contains(s, sub) {
					t.Fatalf("expected card JSON to contain %q, got %s", sub, s)
				}
			}
			for _, sub := range tc.wantAbsent {
				if strings.Contains(s, sub) {
					t.Fatalf("expected card JSON NOT to contain %q, got %s", sub, s)
				}
			}
		})
	}
}

func TestBuildGateCardAndResolution(t *testing.T) {
	t.Parallel()
	gateCard := BuildGateCard(plugin.GateCardRequest{
		GateID:   "gate-12345678",
		MatterID: "m-1",
		Kind:     "code_merge",
		Priority: "urgent",
		Title:    "合并 PR #42",
		Summary:  "确认合并到 main 分支",
		Options: []plugin.GateOption{
			{ID: "approve", Label: "确认合并", Style: "primary"},
			{ID: "reject", Label: "拒绝", Style: "danger"},
		},
		WebURL: "http://127.0.0.1:9740/?m=m-1",
	})
	raw, err := json.Marshal(gateCard)
	if err != nil {
		t.Fatalf("marshal gate card: %v", err)
	}
	if !strings.Contains(string(raw), `"action":"gate_resolve"`) {
		t.Fatalf("expected gate_resolve callback in card JSON: %s", string(raw))
	}

	resolved := BuildResolvedGateCardWithOptions(plugin.GateCardResolution{
		GateID:     "gate-12345678",
		Title:      "合并 PR #42",
		Summary:    "确认合并到 main 分支",
		Option:     "approve",
		Note:       "LGTM",
		WebURL:     "https://alex.example.com/?m=m-1",
		ResolvedAt: time.Now().UTC(),
	}, CardLinkOptions{
		WebBaseURL:   "https://alex.example.com",
		Brand:        "feishu",
		LinkOpenMode: LinkOpenSidebarSemi,
	})
	resolvedRaw, err := json.Marshal(resolved)
	if err != nil {
		t.Fatalf("marshal resolved gate card: %v", err)
	}
	if !strings.Contains(string(resolvedRaw), "已确认") || !strings.Contains(string(resolvedRaw), `"background_style":"grey"`) {
		t.Fatalf("expected quiet resolved gate card with inset grey preview box, got: %s", string(resolvedRaw))
	}
	if !strings.Contains(string(resolvedRaw), "applink.feishu.cn/client/web_url/open?mode=sidebar-semi") {
		t.Fatalf("expected resolved gate card detail link wrapped in AppLink, got: %s", string(resolvedRaw))
	}
}

func TestExtractFeishuMessageText(t *testing.T) {
	t.Parallel()
	mentionKey := "@_user_1"
	got := extractFeishuMessageText("text", `{"text":"@_user_1 帮我看看服务状态"}`, []*larkim.MentionEvent{{Key: &mentionKey}})
	if got != "帮我看看服务状态" {
		t.Fatalf("unexpected text extraction: %q", got)
	}

	postRaw := `{"zh_cn":{"title":"巡检请求","content":[[{"tag":"text","text":"请检查 nginx 日志"}]]}}`
	gotPost := extractFeishuMessageText("post", postRaw, nil)
	if gotPost != "巡检请求\n请检查 nginx 日志" {
		t.Fatalf("unexpected post extraction: %q", gotPost)
	}
}

func TestBuildTurnCardStressBudgetGuard24ToolsAndThinking(t *testing.T) {
	t.Parallel()
	groups := make([]plugin.TraceGroup, 0, 6)
	for g := range 6 {
		tools := make([]plugin.ToolActivity, 0, 4)
		for i := range 4 {
			tools = append(tools, plugin.ToolActivity{
				Name:    "run_command",
				Status:  "done",
				Summary: "inspect service metrics and logs batch",
				Input:   strings.Repeat("cmd arg ", 25),
				Output:  strings.Repeat("log output line\n", 25),
				Elapsed: time.Second,
			})
			_ = i
		}
		groups = append(groups, plugin.TraceGroup{
			Title:    "阶段排查与验证",
			Thinking: []string{strings.Repeat("分析根因链路与依赖拓扑，验证假设并排除误报。", 8)},
			Tools:    tools,
			Elapsed:  3 * time.Second,
			Status:   "done",
		})
		_ = g
	}

	card := BuildTurnCard(plugin.TurnCardSnapshot{
		State:     plugin.TurnStateCompleted,
		RunID:     "stress-24",
		MatterID:  "m-stress",
		Title:     "大型 SRE 故障根因排查（24 次工具调用 + 6 段思考）",
		Harness:   "agy",
		Model:     "gemini-4-carbon-high",
		NodeID:    "linux-devbox",
		Groups:    groups,
		Markdown:  "### 根因结论\n已完成 24 次工具调用与 6 轮推理定位，卡片体量受控在飞书安全限制内。",
		Elapsed:   22 * time.Second,
		TokensIn:  38400,
		TokensOut: 2950,
		CostUSD:   0.0412,
		WebURL:    "http://127.0.0.1:9740/?m=m-stress",
	})

	bytesLen, comps := CardMetrics(card)
	if bytesLen > safeCardMaxBytes {
		t.Fatalf("card bytes %d exceeded safe limit %d", bytesLen, safeCardMaxBytes)
	}
	if comps > safeCardMaxComps {
		t.Fatalf("card components %d exceeded safe limit %d", comps, safeCardMaxComps)
	}
	raw, err := json.Marshal(card)
	if err != nil {
		t.Fatalf("marshal stress card: %v", err)
	}
	if !strings.Contains(string(raw), "trace_overview") || !strings.Contains(string(raw), "根因结论") {
		t.Fatalf("expected trace_overview and final conclusion in stress card")
	}
}

func TestSnapshotStructSigRefreshesElapsedAndPhaseWithoutBreakingStreaming(t *testing.T) {
	t.Parallel()
	base := plugin.TurnCardSnapshot{
		State:   plugin.TurnStateRunning,
		RunID:   "run-1",
		NodeID:  "devbox",
		Harness: "codex",
		Model:   "gpt-6.2-sol",
		Phase:   "正在思考…",
		Elapsed: 0,
	}
	sig0 := snapshotStructSig(base)

	// Moving from 0s to 2s changes signature so initial running elapsed appears.
	at2s := base
	at2s.Elapsed = 2 * time.Second
	sig2 := snapshotStructSig(at2s)
	if sig2 == sig0 {
		t.Fatalf("expected elapsed 0s -> 2s to change snapshotStructSig")
	}

	// Token streaming within the same 5s window keeps the same signature (typewriter fast-path).
	at3s := base
	at3s.Elapsed = 3 * time.Second
	at3s.Markdown = "streaming token..."
	if snapshotStructSig(at3s) != sig2 {
		t.Fatalf("expected markdown streaming within same 5s bucket to preserve snapshotStructSig")
	}

	// Crossing the 5s boundary updates signature so CardKit refreshes "已运行 / 耗时".
	at6s := base
	at6s.Elapsed = 6 * time.Second
	if snapshotStructSig(at6s) == sig2 {
		t.Fatalf("expected elapsed 2s -> 6s to change snapshotStructSig")
	}

	// Phase or NodeID updates change signature so CardKit refreshes live progress header/footer.
	diffPhase := at2s
	diffPhase.Phase = "执行工具：git diff"
	if snapshotStructSig(diffPhase) == sig2 {
		t.Fatalf("expected Phase change to invalidate snapshotStructSig")
	}
	diffNode := at2s
	diffNode.NodeID = "devbox-gpu"
	if snapshotStructSig(diffNode) == sig2 {
		t.Fatalf("expected NodeID change to invalidate snapshotStructSig")
	}
}
