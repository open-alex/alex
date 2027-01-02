package adapter

import (
	"testing"

	"github.com/open-alex/alex/internal/protocol"
)

func TestWhoGetsABrowser(t *testing.T) {
	t.Parallel()
	req := protocol.AdapterStartRequest{BrowserDir: "/n", BrowserOf: "thr_a", SessionID: "ses_a"}
	if got := browserCommand("/alex", req); len(got) == 0 {
		t.Error("the owner's turn got none")
	}
	for name, change := range map[string]func(*protocol.AdapterStartRequest){
		"somebody else":       func(r *protocol.AdapterStartRequest) { r.Outsider = &protocol.Boundary{} },
		"certain directories": func(r *protocol.AdapterStartRequest) { r.Grant = &protocol.WorkspaceGrant{} },
		"one tool":            func(r *protocol.AdapterStartRequest) { r.OnlyTool = "x" },
		"no browser here":     func(r *protocol.AdapterStartRequest) { r.BrowserDir = "" },
	} {
		not := req
		change(&not)
		if got := browserCommand("/alex", not); got != nil {
			t.Errorf("%s: %v", name, got)
		}
	}
	ev := codexItemEvent("ses_a", map[string]any{"type": "mcpToolCall", "id": "i", "server": browserServer, "tool": "browser_navigate", "arguments": map[string]any{"url": "https://example.com"}}, true)
	if ev.ToolName != "browser_navigate" || ev.ToolTarget != "https://example.com" {
		t.Errorf("shows as %q %q", ev.ToolName, ev.ToolTarget)
	}
}
