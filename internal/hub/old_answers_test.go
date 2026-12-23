package hub

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/protocol"
)

// Before, a long answer lost its middle. What this machine's own device still
// has of it goes back in.
func TestOldAnswersGetTheirMiddleBack(t *testing.T) {
	h := newTestHub(t)
	h.cfg.HomeDir = t.TempDir()
	mac := newStopDevice(t, h, "local")
	res := chat(t, h, "写长一点", nil)
	cmd := mac.dispatched(1)
	j, err := node.OpenJournal(t.Context(), filepath.Join(h.cfg.HomeDir, "nodes", "local", "journal.db"))
	if err != nil {
		t.Fatal(err)
	}
	long := "先说结论。\n\n"
	for i := range 1500 {
		long += fmt.Sprintf("第%d条：秦淮河穿城而过。\n\n", i)
	}
	cut, _, _ := domain.BoundTaskReport(long+"完", "/gone/transcripts/ses.log")
	for _, ev := range []struct{ kind, text string }{
		{protocol.EventAssistantDelta, "我先看看。"}, {protocol.EventAssistantDelta, long}, {protocol.EventAssistantDelta, "完"}, {protocol.EventAssistantMessage, cut},
	} {
		raw, _ := json.Marshal(map[string]string{"text": ev.text})
		if _, err := j.AppendOutboundEvent(t.Context(), string(cmd.SessionID), ev.kind, string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	_ = j.Close()
	if _, err := h.store.AppendMessage(t.Context(), domain.Message{ThreadID: res.ThreadID, SessionID: cmd.SessionID, SenderType: "assistant", SenderID: "cc", Content: cut, Truncated: true, TranscriptRef: "/gone/transcripts/ses.log"}); err != nil {
		t.Fatal(err)
	}
	wantWords(t, h, res.ThreadID, "我：写长一点", "答："+long+"完")
	if hits, err := h.store.SearchMessages(t.Context(), "第777条", 5, ""); err != nil || len(hits) != 1 {
		t.Fatalf("not found by its middle: %+v %v", hits, err)
	}
}
