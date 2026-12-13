package engine_test

import (
	"errors"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
)

func TestPermissionFollowsThreadAndOwnerSpace(t *testing.T) {
	t.Parallel()
	ctx, scope := t.Context(), domain.DefaultAuthScope()
	store, eng := openThreadTestEngine(t)
	thread, err := eng.CreateThread(ctx, scope, engine.CreateThreadInput{SpaceID: domain.SeedDefaultSpaceID, Title: "工作台"})
	if err != nil {
		t.Fatal(err)
	}
	turn, err := store.Threads().CreateTurn(ctx, scope, domain.Turn{ThreadID: thread.ID, Status: domain.TurnStatusRunning})
	if err != nil {
		t.Fatal(err)
	}
	run := domain.Run{ID: domain.NewID(), ThreadID: thread.ID, TurnID: turn.ID, NodeID: "node-1", State: domain.RunStateRunning}
	if err := store.Runs().CreateRun(ctx, scope, run); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.OpenPermissionRequestGate(ctx, scope, "other", run.ID, "", "", "req", "tool", "", nil); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("unexpected cross-node result: %v", err)
	}
	g, err := eng.OpenPermissionRequestGate(ctx, scope, "node-1", run.ID, "", "", "req", "tool", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if g.SpaceID != thread.SpaceID || g.ThreadID != thread.ID {
		t.Fatal("tool approval lost its conversation")
	}
	items, err := store.Gates().ListGatesByThread(ctx, scope, thread.ID)
	if err != nil || len(items) != 1 || items[0].ID != g.ID {
		t.Fatalf("thread gates: %v", err)
	}
	if _, err := eng.ResolveGate(ctx, scope, g.ID, "raise_budget", ""); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatal("accepted unoffered option")
	}
}

func TestExpiredDecisionCannotBeSubmitted(t *testing.T) {
	t.Parallel()
	ctx, scope := t.Context(), domain.DefaultAuthScope()
	store, eng := openThreadTestEngine(t)
	expired := time.Now().UTC().Add(-time.Minute)
	g := domain.Gate{ID: domain.NewID(), SpaceID: domain.SeedDefaultSpaceID, OwnerUserID: scope.UserID, Kind: domain.GateKindHumanQuestion, ExpiresAt: &expired, Options: []domain.GateOption{{ID: "continue", Label: "Keep Waiting"}}}
	if err := store.Gates().CreateGate(ctx, scope, g); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.ResolveGate(ctx, scope, g.ID, "continue", ""); !errors.Is(err, domain.ErrAlreadyResolved) {
		t.Fatalf("expired approval: %v", err)
	}
	saved, err := store.Gates().GetGate(ctx, scope, g.ID)
	if err != nil || saved.ChosenOption != "" {
		t.Fatal("choice was recorded after expiry")
	}
}
