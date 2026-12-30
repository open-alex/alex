package mcpshim

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/protocol"
)

// In its read-only mode Claude Code 2.1.354 refuses every tool that does not say
// that it changes nothing.
func TestToolsSayWhetherTheyChangeAnything(t *testing.T) {
	desk := false
	list := func(only ...string) map[string]bool {
		t.Helper()
		var out bytes.Buffer
		if err := ServeStdio(t.Context(), strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`+"\n"), &out, "", "ses", false, desk, only...); err != nil {
			t.Fatal(err)
		}
		var reply struct {
			Result struct {
				Tools []struct {
					Name        string `json:"name"`
					Annotations struct {
						ReadOnly bool `json:"readOnlyHint"`
					} `json:"annotations"`
				} `json:"tools"`
			} `json:"result"`
		}
		if err := json.Unmarshal(out.Bytes(), &reply); err != nil {
			t.Fatalf("%v: %s", err, out.String())
		}
		got := map[string]bool{}
		for _, tool := range reply.Result.Tools {
			got[tool.Name] = tool.Annotations.ReadOnly
		}
		return got
	}
	all := list()
	if !all["alex_kb_search"] || all["alex_kb_write"] {
		t.Fatalf("tools say %v", all)
	}
	if _, offered := all[protocol.HistoryTool]; offered {
		t.Fatal("the history is offered to every conversation")
	}
	if only := list(protocol.HistoryTool); len(only) != 1 || !only[protocol.HistoryTool] {
		t.Fatalf("a turn with one tool is offered %v", only)
	}
	if _, offered := all[protocol.DeskStartTool]; offered {
		t.Fatal("every conversation can hand out work")
	}
	desk = true
	if at := list(); len(at) != len(all)+len(protocol.DeskTools()) || !at[protocol.DeskSettleTool] || at[protocol.DeskStartTool] {
		t.Fatalf("the desk is offered %v", at)
	}
}
