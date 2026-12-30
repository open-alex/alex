package hub

import (
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

func TestAnAnswerKeepsWhereItsSessionCanBeCutOff(t *testing.T) {
	h, mac := ownerDesk(t)
	inSettings(t, h, "auto")
	var tid domain.ThreadID
	answer := func(n int, turn string) (domain.SessionID, domain.MessageID) {
		t.Helper()
		res := sayOnWeb(viaLocal)(t, h, tid, "记住暗号")
		tid = res.ThreadID
		cmd := mac.dispatched(n)
		mac.works(cmd, "native")
		mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": "好", "turn": turn}))
		mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
		list, err := h.store.ListMessages(t.Context(), tid, 100)
		if err != nil || list[len(list)-1].SenderType != "assistant" {
			t.Fatalf("%+v %v", list, err)
		}
		return cmd.SessionID, list[len(list)-1].ID
	}
	sid, first := answer(1, "turn-1")
	_, second := answer(2, "")

	at := func(id domain.MessageID) *protocol.Fork {
		t.Helper()
		fork, _, err := forkAfter(t.Context(), h, id)
		if err != nil {
			t.Fatal(err)
		}
		return fork
	}
	if got := at(first); got != nil {
		t.Fatalf("a device that does not know how is asked to fork: %+v", got)
	}
	h.nodes.mu.Lock()
	h.nodes.conns[mac.id].forks = true
	h.nodes.mu.Unlock()
	if got := at(first); got == nil || *got != (protocol.Fork{Session: sid, Ref: "native", At: "turn-1"}) {
		t.Fatalf("%+v", got)
	}
	if got := at(second); got != nil {
		t.Fatalf("nothing is known of that turn: %+v", got)
	}
	if got := at("msg_none"); got != nil {
		t.Fatalf("%+v", got)
	}
}
