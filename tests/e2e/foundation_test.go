package e2e

import (
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/hub"
	"testing"
	"time"
)

func TestApprovalWaitsForFreeSlot(t *testing.T) {
	sb := NewSandbox(t, 1, false)
	send := func(prompt string) hub.SendResult {
		r, err := sb.Hub.Send(sb.Ctx, hub.SendRequest{NodeName: "host-a", Harness: domain.HarnessFake, Prompt: prompt})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	a := send("[FAKE:APPROVAL] resume this once")
	sb.WaitThreadStatus(a.ThreadID, "waiting_approval")
	b := send("[FAKE:SLOW] owns slot")
	sb.WaitThreadStatus(b.ThreadID, "running")
	pending, err := sb.Store.ListApprovals(sb.Ctx, "pending")
	if err != nil || len(pending) != 1 {
		t.Fatal("missing approval")
	}
	if err := sb.Hub.ResolveApproval(sb.Ctx, pending[0].ID, true, "one", ""); err != nil {
		t.Fatal(err)
	}
	if err := sb.Hub.ResolveApproval(sb.Ctx, pending[0].ID, false, "two", ""); err == nil {
		t.Error("duplicate approval succeeded")
	}
	time.Sleep(100 * time.Millisecond)
	th, err := sb.Store.GetThread(sb.Ctx, a.ThreadID)
	if err != nil || th.Status != "queued" {
		t.Fatalf("must wait for slot: %s %v", th.Status, err)
	}
	if err := sb.Hub.InterruptThread(sb.Ctx, b.ThreadID, b.SessionID, "test"); err != nil {
		t.Fatal(err)
	}
	sb.WaitThreadStatus(b.ThreadID, "completed")
	sb.WaitThreadStatus(a.ThreadID, "completed")
	msgs, err := sb.Store.ListMessages(sb.Ctx, a.ThreadID, 10)
	if err != nil || len(msgs) != 2 {
		t.Fatalf("expected one reply: %d %v", len(msgs), err)
	}
}
