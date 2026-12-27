package store

import (
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

func TestTimelineSummaryDoesNotCountMarkersAgainstTheLimit(t *testing.T) {
	s, _ := openTestStore(t)
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	in := NewStretch("answer", "here", at, at.Add(time.Second))
	add := func(id, kind, tool, output string, when time.Time, linked domain.MessageID) {
		t.Helper()
		if _, err := s.UpsertToolRun(t.Context(), domain.ToolRun{ID: id, Kind: kind, Tool: tool, Status: "ok", OutputPreview: output, ThreadID: in.Thread, SessionID: "session", MessageID: linked, StartedAt: when}); err != nil {
			t.Fatal(err)
		}
	}
	add("brief", "thinking", "reasoning", "已读取公开报道。", at, "")
	add("marker", "thinking", "reasoning", " \t\r\n\u00a0\u3000", at, "")
	add("later", "command", "shell", "ok", at.Add(2*time.Second), in.Answer)
	add("other", "command", "shell", "other", at.Add(2*time.Second), "next")
	counts, err := s.StepsIn(t.Context(), []Stretch{in})
	if err != nil || counts[in.Answer].Tools != 1 || !counts[in.Answer].HasSummary {
		t.Fatal(counts, err)
	}
	list, err := s.StepsFor(t.Context(), in, 2)
	if err != nil || len(list) != 2 || list[0].ID != "brief" || list[1].ID != "later" {
		t.Fatal("marker displaced a real row", err, list)
	}
}
