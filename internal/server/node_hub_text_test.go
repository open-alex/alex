package server

import (
	"strings"
	"testing"
)

func TestChooseTerminalTurnReplyPreservesFullMessage(t *testing.T) {
	t.Parallel()

	fullMarkdown := "## Report\n\n| A | B |\n|---|---|\n| 1 | 2 |\n\n" + "Detailed explanation exceeding the 240-rune preview threshold."

	long := strings.Repeat("证", maxSSEEventTextRunes+1)
	tests := []struct {
		name         string
		payloadText  string
		existingText string
		want         string
	}{
		{name: "short final after lengthy progress", existingText: long, payloadText: "结论", want: "结论"},
		{name: "unclamped", existingText: long, want: long},
		{
			name:         "codex turn.completed without payload keeps full message",
			payloadText:  "",
			existingText: fullMarkdown,
			want:         fullMarkdown,
		},
		{
			name:         "claude terminal result longer than partial replaces it",
			payloadText:  fullMarkdown,
			existingText: "partial",
			want:         fullMarkdown,
		},
		{
			name:         "summary alone is not a reply",
			payloadText:  "",
			existingText: "",
			want:         "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := chooseTerminalTurnReply(tc.payloadText, tc.existingText)
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}
