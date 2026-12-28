package hub

import (
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

func TestPatrolFailureJournalIdentity(t *testing.T) {
	ctx := t.Context()
	h := newTestHub(t)
	th, err := openConversation(ctx, h, "web", "检验错误回执", store.ByOwner)
	if err != nil {
		t.Fatal(err)
	}
	session := func(node domain.NodeID) domain.Session {
		t.Helper()
		s, err := h.store.CreateSession(ctx, domain.Session{ThreadID: th.ID, NodeID: node, Harness: domain.HarnessCC, Status: domain.SessionRunning})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	original, next, other := session("first"), session("first"), session("other")
	logical := turnMeta{ID: "mbx_origin", Command: "mbx_origin"}
	wire := turnMeta{ID: "mbx_attempt", Command: "mbx_attempt"}
	event := func(s domain.Session) protocol.NodeEventParams {
		return protocol.NodeEventParams{EventType: protocol.EventSessionError, SessionID: s.ID, NodeID: s.NodeID, Seq: 42}
	}
	receipt := func(s domain.Session) (domain.MessageID, store.FailureCommand) {
		return failureReceipt(event(s), s, logical, wire)
	}
	id, ref := receipt(original)
	sameNode, _ := receipt(next)
	otherNode, _ := receipt(other)
	if id == "" || id == sameNode || id == otherNode || sameNode == otherNode ||
		ref.Instruction != logical.ID || ref.Wire != wire.Command ||
		ref.PreviousID != domain.MessageID(recordID("msg_", logical.ID, event(original))) {
		t.Fatalf("mixed identities: %+v", ref)
	}
	const body = "[error: api_5xx] service failed"
	if _, err := h.store.Writer().ExecContext(ctx, `INSERT INTO messages(id,chat_id,thread_id,session_id,sender_type,sender_id,direction,content,created_at)
 VALUES(?,?,?,?,'system','cc','outbound',?,'2026-12-28T15:00:00Z')`, ref.PreviousID, th.ChatID, th.ID, original.ID, body); err != nil {
		t.Fatal(err)
	}
	put := func(s domain.Session, id domain.MessageID, command store.FailureCommand) domain.MessageID {
		t.Helper()
		got, err := h.store.AppendCommandFailure(ctx, domain.Message{
			ID: id, SessionID: s.ID, ThreadID: th.ID, ChatID: th.ChatID,
			SenderType: "system", SenderID: "cc", Direction: "outbound", Content: body,
		}, domain.ErrAPI5xx, command)
		if err != nil {
			t.Fatal(err)
		}
		return got.ID
	}
	for range 2 {
		if put(original, id, ref) != ref.PreviousID || put(next, sameNode, ref) != sameNode || put(other, otherNode, ref) != otherNode {
			t.Fatal("a different session claimed an old receipt")
		}
	}
	// A node with no command ID can still replay exactly one journal event.
	ev := event(original)
	ev.Seq++
	for range 2 {
		got, link := failureReceipt(ev, original, turnMeta{}, turnMeta{})
		if got == "" || link != (store.FailureCommand{}) || put(original, got, link) != got {
			t.Fatal("missing identity for an older device")
		}
	}
	if msgs, err := h.store.ListMessages(ctx, th.ID, 20); err != nil || len(msgs) != 4 {
		t.Fatalf("expected exactly four receipts, got %d: %v", len(msgs), err)
	}
}
