package store

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

func TestApprovalSingleWinnerAndExpiry(t *testing.T) {
	s, _ := openTestStore(t)
	ctx := t.Context()
	a, err := s.CreateApproval(ctx, domain.Approval{Kind: domain.ApprovalToolPerm})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var wins atomic.Int32
	for i := range 16 {
		wg.Go(func() {
			state := domain.ApprovalApproved
			if i%2 == 0 {
				state = domain.ApprovalDenied
			}
			if s.ResolveApproval(ctx, a.ID, state, "one") == nil {
				wins.Add(1)
			}
		})
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Errorf("%d winners, want 1", wins.Load())
	}
	late, err := s.CreateApproval(ctx, domain.Approval{Kind: domain.ApprovalToolPerm, ExpiresAt: time.Now().Add(-time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	if s.ResolveApproval(ctx, late.ID, domain.ApprovalApproved, "late") == nil {
		t.Error("late approval accepted")
	}
	expired, err := s.ListApprovals(ctx, "expired")
	if err != nil || len(expired) != 1 || expired[0].ID != late.ID {
		t.Errorf("missing expired decision: %+v %v", expired, err)
	}
}

func TestApprovalDefaultLifetime(t *testing.T) {
	s, _ := openTestStore(t)
	asked := time.Date(2026, 12, 22, 21, 0, 0, 0, time.UTC)
	a, err := s.CreateApproval(t.Context(), domain.Approval{Kind: domain.ApprovalToolPerm, CreatedAt: asked})
	if err != nil {
		t.Fatal(err)
	}
	if want := asked.Add(12 * time.Hour); !a.ExpiresAt.Equal(want) {
		t.Errorf("a request made at 21:00 expires at %s, want %s", a.ExpiresAt, want)
	}
}
