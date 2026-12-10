package server

import "testing"

func TestChooseTerminalTurnReplyPreservesFullMessage(t *testing.T) {
	t.Parallel()

	fullMarkdown := "## Report\n\n| A | B |\n|---|---|\n| 1 | 2 |\n\n" + "Detailed explanation exceeding the 240-rune preview threshold."
	truncated := "## Report..."

	tests := []struct {
		name              string
		payloadText       string
		existingText      string
		fallbackExtracted string
		runSummary        string
		want              string
	}{
		{
			name:              "codex turn.completed without payload keeps full message",
			payloadText:       "",
			existingText:      fullMarkdown,
			fallbackExtracted: truncated,
			runSummary:        truncated,
			want:              fullMarkdown,
		},
		{
			name:              "claude terminal result longer than partial replaces it",
			payloadText:       fullMarkdown,
			existingText:      "partial",
			fallbackExtracted: fullMarkdown,
			runSummary:        truncated,
			want:              fullMarkdown,
		},
		{
			name:              "driver emitting only summary uses fallback when no prior message",
			payloadText:       "",
			existingText:      "",
			fallbackExtracted: "done ok",
			runSummary:        "done ok",
			want:              "done ok",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := chooseTerminalTurnReply(tc.payloadText, tc.existingText, tc.fallbackExtracted, tc.runSummary)
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}
