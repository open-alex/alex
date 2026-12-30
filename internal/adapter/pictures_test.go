package adapter

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestPicturesOfAStepAreKeptApartFromItsWords(t *testing.T) {
	t.Parallel()
	coded := base64.StdEncoding.EncodeToString([]byte("picture"))
	for name, content := range map[string][]any{
		"MCP":     {map[string]any{"type": "text", "text": "done"}, map[string]any{"type": "image", "data": coded, "mimeType": "image/png"}},
		"Claude":  {map[string]any{"type": "text", "text": "done"}, map[string]any{"type": "image", "source": map[string]any{"type": "base64", "data": coded}}},
		"dynamic": {map[string]any{"type": "text", "text": "done"}, map[string]any{"type": "inputImage", "imageUrl": "data:image/png;base64," + coded}},
	} {
		if rest, pictures := apartPictures(content); len(rest) != 1 || len(pictures) != 1 || string(pictures[0].Data) != "picture" {
			t.Errorf("%s: %v %v", name, rest, pictures)
		}
	}
	ev := codexItemEvent("ses_1", map[string]any{"type": "mcpToolCall", "id": "i", "server": "browser", "tool": "browser_take_screenshot",
		"result": map[string]any{"content": []any{map[string]any{"type": "text", "text": "done"}, map[string]any{"type": "image", "data": coded}}}}, false)
	if len(ev.Pictures) != 1 || strings.Contains(ev.ToolOutput, coded) || !strings.Contains(ev.ToolOutput, "done") {
		t.Errorf("a screenshot shows as %q with %d pictures", ev.ToolOutput, len(ev.Pictures))
	}
	look := map[string]any{"type": "imageView", "id": "i", "path": "/tmp/a.png"}
	if ev := codexItemEvent("ses_1", look, true); ev == nil || len(ev.Pictures) != 0 || ev.ToolStatus != "running" {
		t.Errorf("a look begins as %+v", ev)
	}
	if ev := codexItemEvent("ses_1", look, false); ev == nil || ev.ToolName != "view_image" || ev.ToolTarget != "/tmp/a.png" || len(ev.Pictures) != 1 || ev.Pictures[0].Path != "/tmp/a.png" {
		t.Errorf("a look ends as %+v", ev)
	}
}
