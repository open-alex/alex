package adapter

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// What each of them printed when it had to compact in the middle of a turn, recorded
// on 2026-12-25 from Claude 2.1.354 and Codex 0.179.0. Claude announces it, says that
// it went well and only then draws the line. Codex begins a step and ends it, and an
// older one sends a notice of its own instead, or as well.
func TestCompactingIsToldOnce(t *testing.T) {
	const (
		older  = `{"method":"thread/compacted","params":{"threadId":"thr-replay-compacted","turnId":"turn-replay-1"}}`
		helper = `{"method":"item/completed","params":{"item":{"type":"contextCompaction","id":"item-of-a-helper"},"threadId":"thr-of-a-helper","turnId":"turn-of-a-helper"}}`
		failed = `{"type":"system","subtype":"status","status":null,"compact_result":"failed","compact_error":"out of reach","session_id":"ses-replay-compacted"}`
	)
	for _, tc := range []struct {
		name, fixture, after, more string
	}{
		{"claude", "claude/compacted.ndjson", "", ""},
		{"claude, once it did not work", "claude/compacted.ndjson", `"subtype":"init"`, failed},
		{"claude, no summary", "claude/compacted.ndjson", `"subtype":"compact_boundary"`, `{"type":"user","session_id":"ses-replay-compacted","message":{"content":[{"type":"text","text":"not a summary"}]}}`},
		{"codex", "codex/compacted.ndjson", "", ""},
		{"codex, both notices", "codex/compacted.ndjson", `"contentTokenCount"`, older},
		{"codex, a helper as well", "codex/compacted.ndjson", `"method":"turn/started"`, helper},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			data, err := os.ReadFile(replayFixturePath(t, tc.fixture))
			if err != nil {
				t.Fatal(err)
			}
			var lines []string
			for line := range strings.Lines(string(data)) {
				if lines = append(lines, line); tc.after != "" && strings.Contains(line, tc.after) {
					lines = append(lines, tc.more+"\n")
				}
			}
			file := filepath.Join(t.TempDir(), "turn")
			if err := os.WriteFile(file, []byte(strings.Join(lines, "")), 0o600); err != nil {
				t.Fatal(err)
			}
			var a protocol.HarnessAdapter = NewClaudeAdapter(writeReplayScript(t, file), "")
			if strings.HasPrefix(tc.fixture, "codex") {
				a = NewCodexAdapter(writeCodexReplay(t, file), "")
			}
			closeAfter(t, a)
			if err := a.StartOrResume(t.Context(), protocol.AdapterStartRequest{SessionID: domain.SessionID("ses_" + t.Name()), Harness: a.Kind(), CWD: t.TempDir(), UserPrompt: "通读"}); err != nil {
				t.Fatal(err)
			}
			var got []string
			var detail *domain.Compaction
			for limit := time.After(stopLimit); !slices.Contains(got, "completed"); {
				select {
				case ev := <-a.Events():
					if ev.Kind == "compacted" {
						detail = ev.Compaction
					}
					if slices.Contains([]string{"tool_completed", "compacted", "message", "completed", "error"}, ev.Kind) {
						got = append(got, ev.Kind)
					}
				case <-limit:
					t.Fatalf("the turn never ended: %v", got)
				}
			}
			if want := []string{"tool_completed", "compacted", "message", "completed"}; !slices.Equal(got, want) {
				t.Errorf("heard %v, want %v", got, want)
			}
			if a.Kind() == domain.HarnessCodex {
				if detail != nil {
					t.Fatalf("ordinary usage reports are not compaction counts: %+v", detail)
				}
				return
			}
			if detail == nil || detail.PreTokens == nil || *detail.PreTokens != 124423 || detail.PostTokens == nil || *detail.PostTokens != 1916 {
				t.Fatalf("missing boundary counts: %+v", detail)
			}
			if tc.after == `"subtype":"compact_boundary"` {
				if detail.Summary != "" {
					t.Fatalf("accepted ordinary user text: %q", detail.Summary)
				}
			} else if !strings.Contains(detail.Summary, "read notes.md") {
				t.Fatalf("missing continuation: %q", detail.Summary)
			}
		})
	}
}
