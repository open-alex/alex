package store

import (
	"errors"
	"testing"
)

// A new claim after the last Hub check must invalidate the move inside
// QueueDelivery itself. Neither side can observe half of a rejected move.
func TestFollowupScopeChangeCancelsTransfer(t *testing.T) {
	s, _ := openTestStore(t)
	ctx := t.Context()
	f := Followup{ID: "flw_original", ThreadID: "thr_a", Message: "msg_b", Status: FollowupHeld, Request: "{}"}
	if err := s.AddFollowup(ctx, f); err != nil {
		t.Fatal(err)
	}
	stamp, err := s.ScopeSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	child := Delivery{Source: "chat", Item: MissionMailboxItem{ID: "cmd_b", SessionID: "ses_b", ThreadID: "thr_b", NodeID: "nod_test", InputID: "msg_child"},
		Transfer: &FollowupTransfer{ID: f.ID, From: f.Status, ScopeSnapshot: stamp}}
	if err := s.AddFollowup(ctx, Followup{ID: "flw_competing", ThreadID: "thr_c", Status: FollowupHeld, Request: "{}"}); err != nil {
		t.Fatal(err)
	}
	if err := s.QueueDelivery(ctx, child); !errors.Is(err, ErrStaleControl) {
		t.Fatalf("stale claim: %v", err)
	}
	got, err := s.FollowupBy(ctx, f.ID, "")
	if err != nil || got.Status != FollowupHeld || got.MovedTo != "" {
		t.Fatal(got, err)
	}
	if pending, err := s.OpenDeliveries(ctx); err != nil || len(pending) != 0 {
		t.Fatal(pending, err)
	}
}
