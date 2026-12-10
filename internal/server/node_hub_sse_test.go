package server

import "testing"

func TestExtractRunEventText(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		kind    string
		payload string
		summary string
		want    string
	}{
		{
			name:    "agy result response",
			kind:    "terminal",
			payload: `{"type":"result","result":{"response":"## 结论\n一切正常"}}`,
			summary: "truncated",
			want:    "## 结论\n一切正常",
		},
		{
			name:    "claude assistant message blocks",
			kind:    "message",
			payload: `{"type":"assistant","message":{"content":[{"type":"text","text":"第一段"},{"type":"tool_use","name":"read"},{"type":"text","text":"第二段"}]}}`,
			summary: "short",
			want:    "第一段\n第二段",
		},
		{
			name:    "codex agent_message item",
			kind:    "message",
			payload: `{"type":"item.completed","item":{"type":"agent_message","text":"Codex reply"}}`,
			summary: "short",
			want:    "Codex reply",
		},
		{
			name:    "tool_call returns empty text",
			kind:    "tool_call",
			payload: `{"text":"ignored"}`,
			summary: "read_file [done]",
			want:    "",
		},
		{
			name:    "fallback to summary when payload empty",
			kind:    "terminal",
			payload: "",
			summary: "Fallback summary",
			want:    "Fallback summary",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := extractRunEventText(tc.kind, []byte(tc.payload), tc.summary)
			if got != tc.want {
				t.Fatalf("extractRunEventText(%q) = %q, want %q", tc.kind, got, tc.want)
			}
		})
	}
}
