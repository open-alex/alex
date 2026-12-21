package adapter

import (
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/protocol"
)

func TestCodexTurnInputMediaAndALEXMCPDedupe(t *testing.T) {
	input := buildCodexTurnInput("Analyze these", []protocol.StagedAttachment{
		{ID: "ast_1", Name: "shot.png", ContentType: "image/png", SizeBytes: 100, LocalPath: "/tmp/shot.png"},
		{ID: "ast_2", Name: "doc.pdf", ContentType: "application/pdf", SizeBytes: 2048, LocalPath: "/tmp/doc.pdf"},
		{ID: "ast_3", Name: "icon.svg", ContentType: "image/svg+xml", SizeBytes: 50, LocalPath: "/tmp/icon.svg"},
	})
	if len(input) != 2 {
		t.Fatalf("expected text + 1 localImage (PNG only), got %d: %+v", len(input), input)
	}
	text, _ := input[0]["text"].(string)
	if !strings.Contains(text, "/tmp/doc.pdf") || !strings.Contains(text, "/tmp/icon.svg") {
		t.Fatalf("expected non-raster attachments noted in prompt text, got %q", text)
	}
	if input[1]["type"] != "localImage" || input[1]["path"] != "/tmp/shot.png" {
		t.Fatalf("expected localImage for PNG, got %+v", input[1])
	}

	// Internal `alex` MCP tool calls must be skipped to prevent duplicate tool_runs.
	if ev := codexItemEvent("ses_1", map[string]any{
		"type":   "mcpToolCall",
		"id":     "item_1",
		"server": "alex",
		"tool":   "alex_read_file_scoped",
	}, false); ev != nil {
		t.Fatalf("expected nil event for server=alex dedupe, got %+v", ev)
	}

	// Non-alex MCP tools must still emit normally.
	if ev := codexItemEvent("ses_1", map[string]any{
		"type":   "mcpToolCall",
		"id":     "item_2",
		"server": "github",
		"tool":   "list_issues",
	}, false); ev == nil || ev.ToolTarget != "github/list_issues" {
		t.Fatalf("expected non-alex MCP event emitted, got %+v", ev)
	}
}
