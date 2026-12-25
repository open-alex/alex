package hub

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

func TestPublicProgressBoundaries(t *testing.T) {
	ctx := t.Context()
	h := newTestHub(t)
	ag, per, err := h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	chat, err := h.store.UpsertChat(ctx, domain.Chat{Channel: "web", ExternalChatID: "live", AgentID: ag.ID, PersonaID: per.ID})
	if err != nil {
		t.Fatal(err)
	}
	th, err := h.store.CreateThread(ctx, domain.Thread{ChatID: chat.ID, AgentID: ag.ID, PersonaID: per.ID}, store.ByOwner)
	if err != nil {
		t.Fatal(err)
	}
	sess, err := h.store.CreateSession(ctx, domain.Session{ID: "ses_live", ThreadID: th.ID, NodeID: "nod_live", Harness: domain.HarnessCodex, Status: domain.SessionRunning})
	if err != nil {
		t.Fatal(err)
	}
	sub, closeSub := h.Bus().Subscribe()
	defer closeSub()
	var seq int64
	event := func(kind, body string) map[string]any {
		t.Helper()
		seq++
		if e := h.processNodeEvent(ctx, protocol.NodeEventParams{NodeID: sess.NodeID, SessionID: sess.ID, Seq: seq, EventType: kind, Payload: json.RawMessage(body)}); e != nil {
			t.Fatal(e)
		}
		select {
		case got := <-sub:
			if got.Type != kind {
				t.Fatalf("expected %s, got %s", kind, got.Type)
			}
			return got.Payload.(map[string]any)
		default:
			t.Fatalf("missing %s", kind)
		}
		return nil
	}
	a := event(protocol.EventAssistantDelta, `{"text":"处理中"}`)
	b := event(protocol.EventAssistantDelta, `{"text":" 🧪"}`)
	if a["draft_id"] != b["draft_id"] || b["revision"] != 2 {
		t.Fatal("unstable incremental revision")
	}
	event(protocol.EventToolStarted, `{"kind":"thinking","id":"t","tool":"reasoning"}`)
	event(protocol.EventActivityNote, `{"kind":"thinking","text":"private"}`)
	event(protocol.EventToolStarted, `{"kind":"command","id":"first","tool":"shell"}`)
	event(protocol.EventToolStarted, `{"kind":"command","id":"first","tool":"shell","target":"ls"}`)
	event(protocol.EventToolStarted, `{"kind":"command","id":"second","tool":"shell"}`)
	c := event(protocol.EventAssistantDelta, `{"text":"第二段 Bearer abcdefghijklmnop"}`)
	if a["draft_id"] == c["draft_id"] || c["revision"] != 1 {
		t.Fatal("new paragraph must reset revision")
	}
	event(protocol.EventToolCompleted, `{"kind":"command","id":"second","tool":"shell","status":"ok"}`)
	event(protocol.EventToolStarted, `{"kind":"file","id":"third","tool":"read"}`)
	event(protocol.EventToolCompleted, `{"kind":"command","id":"first","tool":"shell","status":"ok"}`)
	event(protocol.EventAssistantDelta, `{"text":"完成"}`)
	event(protocol.EventAssistantMessage, `{"text":"完成"}`)
	runs := h.BuildThreadExtras(ctx, sess).ToolRuns
	if len(runs) != 4 || runs[1].ProgressBefore != "处理中 🧪" || runs[2].ProgressBefore != "" || runs[3].ProgressBefore != "第二段 [REDACTED]" {
		t.Fatalf("grouping: %+v", runs)
	}
	msgs, err := h.store.ListMessages(ctx, th.ID, 10)
	if err != nil || len(msgs) != 1 || msgs[0].Content != "完成" {
		t.Fatalf("progress leaked into messages: %+v %v", msgs, err)
	}
	for _, r := range runs {
		if r.MessageID != string(msgs[0].ID) || strings.Contains(r.ProgressBefore, "private") {
			t.Fatalf("wrong association: %+v", r)
		}
	}
	if d, err := h.store.OpenDraft(ctx, th.ID, ""); err != nil || d.Text != "" {
		t.Fatal("visible tail duplicated final message")
	}
}
