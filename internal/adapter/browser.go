package adapter

import (
	"github.com/open-alex/alex/internal/browser"
	"github.com/open-alex/alex/internal/protocol"
)

// browserServer is not simply "browser": the owner may have set up one of that name.
const browserServer = "alexbrowser"

// browserCommand starts the browser of a turn, or is nil where it gets none.
func browserCommand(alex string, req protocol.AdapterStartRequest) []string {
	if req.BrowserDir == "" || req.Grant != nil || req.Outsider != nil || req.OneShot || req.OnlyTool != "" {
		return nil
	}
	return browser.Command(alex, req.BrowserDir, string(req.SessionID))
}

// browserStep shows a step in the browser by what it does and where, not by who does it.
func browserStep(ev *protocol.AdapterEvent, tool string, input any) {
	ev.ToolName, ev.ToolTarget = tool, ""
	args, _ := input.(map[string]any)
	for _, key := range []string{"url", "element", "text", "key"} {
		if said, _ := args[key].(string); said != "" {
			ev.ToolTarget = said
			return
		}
	}
}
