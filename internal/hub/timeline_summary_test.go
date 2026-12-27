package hub

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/protocol"
)

func TestTimelineCountsOnlyToolsAndOffersPublicSummaries(t *testing.T) {
	for _, tc := range []struct {
		name    string
		tools   int
		summary bool
	}{
		{"公开摘要", 0, true}, {"空标记", 0, false}, {"摘要与工具", 2, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			sayOnWeb(viaDomain)(t, h, "", "核对模板")
			cmd := mac.dispatched(1)
			mac.works(cmd, "one")
			step := func(id, kind, tool, output string) {
				p := map[string]any{"id": id, "kind": kind, "tool": tool, "status": "running"}
				if kind == "thinking" {
					p["target"] = "private-target"
					p["input_preview"] = "private-input"
				}
				mac.event(cmd.SessionID, protocol.EventToolStarted, ending(cmd, p))
				p["status"] = "ok"
				p["output_preview"] = output
				mac.event(cmd.SessionID, protocol.EventToolCompleted, ending(cmd, p))
			}
			if tc.tools > 0 {
				step("first", "command", "shell", "first result")
			}
			step("empty", "thinking", "reasoning", "")
			step("unknown", "thinking", "unsupported", "private-other")
			mac.event(cmd.SessionID, protocol.EventActivityNote, ending(cmd, map[string]any{"kind": "thinking", "text": "private-activity"}))
			if tc.summary {
				step("summary", "thinking", "reasoning", "已核对模板版本。")
			}
			step("space", "thinking", "reasoning", " \t\n　")
			if tc.tools > 0 {
				step("last", "command", "shell", "last result")
			}
			mac.answers(cmd, "版本符合要求。")
			row := timelineOf(t, h, "").Rows[1]
			raw, _ := json.Marshal(row)
			var marker struct {
				Summary bool `json:"has_summary"`
			}
			if json.Unmarshal(raw, &marker) != nil || row.Steps != tc.tools || marker.Summary != tc.summary {
				t.Errorf("steps=%d summary=%t, want %d and %t", row.Steps, marker.Summary, tc.tools, tc.summary)
			}
			if strings.Contains(string(raw), "已核对模板版本") {
				t.Fatal("list exposed the summary before expansion")
			}
			full := wholeOf(t, h, row.ID)
			var order []string
			for _, r := range full.ToolRuns {
				order = append(order, r.ID)
			}
			expect := map[string]string{"公开摘要": "summary", "空标记": "", "摘要与工具": "first summary last"}[tc.name]
			if strings.Join(order, " ") != expect {
				t.Errorf("order %v want %s", order, expect)
			}
			body, _ := json.Marshal(full)
			if strings.Contains(string(body), "private-") {
				t.Error("unexpected input, target, activity or non-summary field in trace")
			}
		})
	}
}
