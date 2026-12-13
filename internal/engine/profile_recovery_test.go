package engine_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
)

func TestProfileRepairBoundaries(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, svc := openThreadTestEngine(t)
	defer svc.Close()
	scope := domain.DefaultAuthScope()
	now := time.Now().UTC()
	past := now.Add(-12 * time.Hour)
	svc.SetClock(func() time.Time { return past })
	repo := domain.Repository{ID: domain.NewID(), Slug: "demo", Name: "demo", VCSType: "git", NormalizedRemote: "example.test/owner/demo", RemoteURL: "https://example.test/owner/demo", OwnerUserID: scope.UserID, SpaceID: domain.SeedDefaultSpaceID, DefaultBranch: "main", AutoFetchEnabled: true}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(st.Repositories().CreateRepository(ctx, scope, repo))
	m, err := svc.CreateMatter(ctx, scope, engine.CreateMatterInput{SpaceID: repo.SpaceID, Title: "test", Mode: domain.MatterModeAuto, Kind: domain.MatterKindGeneral, ReadOnly: true, SourceChannel: domain.RepoProfilerSourceChannel, SourceRef: domain.FormatRepoProfilerSourceRef(repo.ID, repo.Slug), CallerToolsRestricted: true, CallerAllowedTools: []string{"alex_brain_read"}})
	must(err)
	if m.State != domain.MatterStateActive {
		must(st.Matters().TransitionMatterState(ctx, scope, m.ID, m.State, domain.MatterStateActive, past))
	}
	must(st.Matters().TransitionMatterState(ctx, scope, m.ID, domain.MatterStateActive, domain.MatterStateWaitingHuman, past))
	draft := domain.Step{ID: domain.NewID(), Name: "explore-draft", MatterID: m.ID, State: domain.StepStateSucceeded, ReadOnly: true, CreatedAt: past, UpdatedAt: past}
	verify := domain.Step{ID: domain.NewID(), Name: "distill-verify", MatterID: m.ID, State: domain.StepStatePending, ReadOnly: true, DependsOn: []string{draft.ID}, CreatedAt: past, UpdatedAt: past}
	must(st.Runs().CreateStep(ctx, scope, draft))
	must(st.Runs().CreateStep(ctx, scope, verify))
	run := domain.Run{ID: domain.NewID(), MatterID: m.ID, StepID: draft.ID, State: domain.RunStateSucceeded, ReadOnly: true, CreatedAt: past, UpdatedAt: past}
	must(st.Runs().CreateRun(ctx, scope, run))
	gate := domain.Gate{ID: domain.NewID(), OwnerUserID: scope.UserID, SpaceID: m.SpaceID, MatterID: m.ID, StepID: verify.ID, Kind: domain.GateKindBudgetCap, State: domain.GateStateOpen, IdempotencyKey: "budget:" + m.ID, CreatedAt: past, UpdatedAt: past}
	must(st.Gates().CreateGate(ctx, scope, gate))
	status, revision, auto := "running", strings.Repeat("b", 40), true
	must(st.Repositories().UpdateRepositoryProfile(ctx, scope, repo.ID, domain.RepoProfileUpdate{DeepProfileStatus: &status, DeepProfileMatterID: &m.ID, ProfileRevision: &revision, AutoFetchEnabled: &auto, UpdatedAt: past}))
	svc.SetClock(func() time.Time { return now })
	plan, err := svc.RepairInterruptedProfiles(ctx, scope, false, 0)
	must(err)
	if plan.Jobs != 1 || plan.Gates != 1 || plan.Applied != 0 {
		t.Fatal(plan)
	}
	if _, err = svc.RepairInterruptedProfiles(ctx, scope, true, 2); !errors.Is(err, domain.ErrConflict) {
		t.Fatal(err)
	}
	plan, err = svc.RepairInterruptedProfiles(ctx, scope, true, 1)
	must(err)
	if plan.Applied != 1 {
		t.Fatal(plan)
	}
	repeat, err := svc.RepairInterruptedProfiles(ctx, scope, true, 1)
	must(err)
	if repeat.Jobs != 0 {
		t.Fatal("repeat", repeat)
	}
	g, err := st.Gates().GetGate(ctx, scope, gate.ID)
	must(err)
	r, err := st.Repositories().GetRepository(ctx, scope, repo.ID)
	must(err)
	a, err := st.Matters().GetMatter(ctx, scope, m.ID)
	must(err)
	if g.State != domain.GateStateCanceled || g.ChosenOption != "" || a.State != domain.MatterStateCanceled || r.DeepProfileStatus != "rebuilding" || r.DeepProfileRevision != "" {
		t.Fatal("invalid cleanup")
	}
	tasks, err := st.Outbox().LeaseDueOutbox(ctx, now.Add(time.Minute), time.Minute, 100)
	must(err)
	count := 0
	for _, o := range tasks {
		if o.Topic == engine.OutboxProfileRefresh {
			count++
		}
		if o.Topic == engine.OutboxTopicNodeStartRun {
			t.Fatal("dispatched an agent")
		}
	}
	if count != 1 {
		t.Fatal(count)
	}
}

func TestCatalogSeparatesBackgroundBeforePaging(t *testing.T) {
	t.Parallel()
	st, svc := openThreadTestEngine(t)
	defer svc.Close()
	ctx, scope := t.Context(), domain.DefaultAuthScope()
	sp := domain.SeedDefaultSpaceID
	user, err := svc.CreateThread(ctx, scope, engine.CreateThreadInput{SpaceID: sp, Title: "shared search"})
	if err != nil {
		t.Fatal(err)
	}
	for range 4 {
		_, err := svc.CreateThread(ctx, scope, engine.CreateThreadInput{SpaceID: sp, Title: "shared search", SourceChannel: domain.RepoProfilerSourceChannel})
		if err != nil {
			t.Fatal(err)
		}
	}
	f := domain.ThreadFilter{Catalog: true, SpaceID: sp, Limit: 2, Search: "shared search"}
	visible, err := st.Threads().ListThreads(ctx, scope, f)
	if err != nil || len(visible) != 1 || visible[0].ID != user.ID {
		t.Fatalf("unexpected personal results %d %v", len(visible), err)
	}
	f.IncludeSystem = true
	visible, err = st.Threads().ListThreads(ctx, scope, f)
	if err != nil || len(visible) != 2 {
		t.Fatalf("missing system records %d %v", len(visible), err)
	}
}
