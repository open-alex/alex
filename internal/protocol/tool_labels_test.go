package protocol

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestHumanizeToolRegisteredInternalTools(t *testing.T) {
	registered := RegisteredMCPTools()
	if len(registered) == 0 {
		t.Fatal("expected registered MCP tools")
	}
	allLabels := AllInternalToolLabels()
	for _, tool := range registered {
		if _, ok := allLabels[tool.Name]; !ok {
			t.Errorf("registered tool %q missing from internalToolLabels", tool.Name)
		}
		for _, variant := range []string{tool.Name, "mcp__alex__" + tool.Name, "alex/" + tool.Name, "alex:" + tool.Name} {
			lbl := HumanizeTool(variant)
			if internal := tool.Name != "alex_extension_call"; lbl.IsInternal != internal {
				t.Errorf("HumanizeTool(%q).IsInternal = %v, want %v", variant, lbl.IsInternal, internal)
			}
			if lbl.DisplayName == "" {
				t.Errorf("HumanizeTool(%q).DisplayName is empty", variant)
			}
			low := strings.ToLower(lbl.DisplayName)
			if strings.Contains(low, "mcp") || strings.Contains(low, "alex_") {
				t.Errorf("HumanizeTool(%q).DisplayName leaked raw prefix: %q", variant, lbl.DisplayName)
			}
		}
	}
}

// Claude Code hides the description of a server tool until it searches for it,
// and nothing in the name says that goals and waits are asked for here.
func TestOwnerRequestIsAlwaysShownToClaude(t *testing.T) {
	raw, err := json.Marshal(ownerRequestTool())
	if err != nil || !strings.Contains(string(raw), `"_meta":{"anthropic/alwaysLoad":true}`) {
		t.Fatal(string(raw), err)
	}
}

func TestHumanizeToolUnknownInternalAndNative(t *testing.T) {
	unk := HumanizeTool("mcp__alex__alex_future_tool")
	if !unk.IsInternal || unk.DisplayName != "内部操作" {
		t.Errorf("unexpected unknown internal tool label: %+v", unk)
	}
	nativeCases := map[string]string{
		"commandExecution": "运行命令",
		"fileChange":       "编辑文件",
		"webSearch":        "网络检索",
		"reasoning":        "思考过程",
		"":                 "执行工具",
		"custom_tool":      "custom_tool",
	}
	for raw, want := range nativeCases {
		lbl := HumanizeTool(raw)
		if lbl.IsInternal {
			t.Errorf("HumanizeTool(%q).IsInternal = true, want false", raw)
		}
		if lbl.DisplayName != want {
			t.Errorf("HumanizeTool(%q).DisplayName = %q, want %q", raw, lbl.DisplayName, want)
		}
	}
}
