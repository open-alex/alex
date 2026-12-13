package engine

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
)

// OutboxProfileRefresh rebuilds deterministic facts only, never an agent run.
const OutboxProfileRefresh = "repository.profile.rebuild"

type profileRefresh struct {
	Tenant, Owner, Repo, Matter string
}

// ProfileRepair counts legacy workflows eligible for a zero-model rebuild.
type ProfileRepair struct {
	Jobs, Gates, Applied int
}

type interruptedProfile struct {
	repo    domain.Repository
	matter  domain.Matter
	pending domain.Step
	gates   []domain.Gate
}

func oldProfile(ctx context.Context, tx domain.Repos, scope domain.AuthScope, repo domain.Repository, before time.Time) (*interruptedProfile, error) {
	if repo.OwnerUserID != scope.UserID || repo.DeepProfileStatus != "running" || repo.DeepProfileMatterID == "" || repo.ProfileRevision == "" || !repo.AutoFetchEnabled {
		return nil, nil
	}
	m, err := tx.Matters().GetMatter(ctx, scope, repo.DeepProfileMatterID)
	if err != nil {
		return nil, err
	}
	if m.SourceChannel != domain.RepoProfilerSourceChannel || m.SourceRef != domain.FormatRepoProfilerSourceRef(repo.ID, repo.Slug) || m.SpaceID != repo.SpaceID || m.OwnerUserID != scope.UserID || !m.ReadOnlyLocked || !m.AllowedToolsRestricted || (m.State != domain.MatterStateWaitingHuman && m.State != domain.MatterStateActive) || !m.UpdatedAt.Before(before) {
		return nil, nil
	}
	steps, err := tx.Runs().ListStepsByMatter(ctx, scope, m.ID)
	if err != nil || len(steps) != 2 {
		return nil, err
	}
	draft, verify := steps[0], steps[1]
	if draft.Name == "distill-verify" {
		draft, verify = verify, draft
	}
	if draft.Name != "explore-draft" || verify.Name != "distill-verify" || draft.State != domain.StepStateSucceeded || verify.State != domain.StepStatePending || !draft.ReadOnly || !verify.ReadOnly || draft.BaseRef != "" || verify.BaseRef != "" || len(verify.DependsOn) != 1 || verify.DependsOn[0] != draft.ID {
		return nil, nil
	}
	runs, err := tx.Runs().ListRunsByMatter(ctx, scope, m.ID)
	if err != nil || len(runs) != 1 || runs[0].StepID != draft.ID || runs[0].State != domain.RunStateSucceeded || !runs[0].ReadOnly {
		return nil, err
	}
	gates, err := tx.Gates().ListGatesByMatter(ctx, scope, m.ID)
	if err != nil {
		return nil, err
	}
	job := &interruptedProfile{repo: repo, matter: m, pending: verify}
	for _, g := range gates {
		if g.State == domain.GateStateResolving {
			return nil, nil
		}
		if g.State != domain.GateStateOpen {
			continue
		}
		if g.OwnerUserID != scope.UserID || g.SpaceID != repo.SpaceID {
			return nil, domain.ErrForbidden
		}
		budget := g.Kind == domain.GateKindBudgetCap && g.StepID == verify.ID
		watchdog := g.Kind == domain.GateKindHumanQuestion && g.RunID == runs[0].ID && strings.HasPrefix(g.IdempotencyKey, "watchdog:")
		if !budget && !watchdog {
			return nil, nil
		}
		job.gates = append(job.gates, g)
	}
	return job, nil
}

// RepairInterruptedProfiles atomically retires only stale, unversioned, partially
// completed profiler jobs. A changed count invalidates the operator's preview.
// Existing documents and all approval and run history remain auditable.
func (s *Service) RepairInterruptedProfiles(ctx context.Context, scope domain.AuthScope, apply bool, expected int) (ProfileRepair, error) {
	now := s.now()
	var result ProfileRepair
	err := s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		repos, err := tx.Repositories().ListAllRepositories(ctx, scope)
		if err != nil {
			return err
		}
		var jobs []*interruptedProfile
		for _, repo := range repos {
			job, err := oldProfile(ctx, tx, scope, repo, now.Add(-DefaultRepoProfileInterval))
			if err != nil {
				return err
			}
			if job != nil {
				jobs = append(jobs, job)
				result.Gates += len(job.gates)
			}
		}
		result.Jobs = len(jobs)
		if !apply || result.Jobs == 0 {
			return nil
		}
		if expected < 1 || result.Jobs != expected {
			return fmt.Errorf("profile repair preview changed: %w", domain.ErrConflict)
		}
		for i, j := range jobs {
			if err := j.retire(ctx, tx, scope, now, now.Add(time.Duration(i)*2*time.Second)); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil && apply {
		result.Applied = result.Jobs
	}
	return result, err
}

func (j *interruptedProfile) retire(ctx context.Context, tx domain.Repos, scope domain.AuthScope, now, due time.Time) error {
	const note = "旧画像任务没有固定版本，已停止并保留草稿。仅重建基础索引，不视为深度核验通过。"
	m := j.matter
	for _, g := range j.gates {
		if err := tx.Gates().TransitionGateState(ctx, scope, g.ID, g.State, domain.GateStateCanceled, "", note, &now, now); err != nil {
			return err
		}
	}
	if err := tx.Runs().TransitionStepState(ctx, scope, j.pending.ID, j.pending.State, domain.StepStateCanceled, now); err != nil {
		return err
	}
	if err := tx.Matters().TransitionMatterState(ctx, scope, m.ID, m.State, domain.MatterStateCanceled, now); err != nil {
		return err
	}
	status := "rebuilding"
	if err := tx.Repositories().UpdateRepositoryProfile(ctx, scope, j.repo.ID, domain.RepoProfileUpdate{DeepProfileStatus: &status, UpdatedAt: now}); err != nil {
		return err
	}
	trace := obs.GetCorrelation(ctx).TraceID
	if err := tx.Events().AppendEvent(ctx, scope, domain.Event{SpaceID: m.SpaceID, Visibility: domain.VisibilityPrivate, Source: "repo_profiler", Identity: domain.IdentitySystem, Kind: "repo.profile.retired", MatterID: m.ID, ThreadID: m.ThreadID, TraceID: trace, Summary: note, OccurredAt: now}); err != nil {
		return err
	}
	payload, err := json.Marshal(profileRefresh{scope.TenantID, scope.UserID, j.repo.ID, m.ID})
	if err != nil {
		return err
	}
	return tx.Outbox().EnqueueOutbox(ctx, scope, domain.OutboxTask{ID: domain.NewID(), Topic: OutboxProfileRefresh, PayloadJSON: payload, IdempotencyKey: OutboxProfileRefresh + ":" + m.ID, TraceID: trace, RunAt: due, MaxAttempts: 5})
}

// HandleProfileRefresh uses the normal node sampler. It never dispatches an
// agent or resets the previous deep profile revision.
func (s *Service) HandleProfileRefresh(ctx context.Context, task domain.OutboxTask) error {
	var p profileRefresh
	if err := json.Unmarshal(task.PayloadJSON, &p); err != nil {
		return err
	}
	if p.Tenant != task.TenantID || p.Owner == "" || p.Matter == "" {
		return domain.ErrForbidden
	}
	scope := domain.AuthScope{TenantID: p.Tenant, UserID: p.Owner}
	if !s.tryAcquireProfileInFlight(p.Repo) {
		return domain.ErrConflict
	}
	defer s.releaseProfileInFlight(p.Repo)
	repo, err := s.store.Repositories().GetRepository(ctx, scope, p.Repo)
	if errors.Is(err, domain.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if repo.OwnerUserID != p.Owner {
		return domain.ErrForbidden
	}
	if repo.DeepProfileStatus != "rebuilding" || repo.DeepProfileMatterID != p.Matter {
		return nil
	}
	status := profilePartial
	if repo.AutoFetchEnabled {
		result, err := s.refreshRepositoryProfileUnlocked(ctx, scope, p.Repo, RefreshRepositoryProfileOptions{Mode: RepoProfileModeSync, Force: true, FetchRemote: true})
		if err != nil || result.Skipped || result.Error != "" {
			if task.Attempts < task.MaxAttempts {
				return errors.Join(err, domain.ErrConflict)
			}
			status = "refresh_failed"
		} else if result.DeepProfileStatus == profilePartial {
			return nil
		}
	}
	return s.store.Repositories().UpdateRepositoryProfile(ctx, scope, p.Repo, domain.RepoProfileUpdate{DeepProfileStatus: &status, UpdatedAt: s.now()})
}

// A rejected dispatch is not a running analysis. Preserve any real approval;
// stop an unschedulable plan with no active run instead of retrying it on a timer.
func (s *Service) holdUndispatchedProfile(ctx context.Context, scope domain.AuthScope, id string) error {
	now := s.now()
	return s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		m, err := tx.Matters().GetMatter(ctx, scope, id)
		if err != nil {
			return err
		}
		rid, slug, ok := domain.ParseRepoProfilerSourceRef(m.SourceRef)
		if !ok || m.SourceChannel != domain.RepoProfilerSourceChannel || m.OwnerUserID != scope.UserID {
			return domain.ErrForbidden
		}
		repo, err := tx.Repositories().GetRepository(ctx, scope, rid)
		if err != nil {
			return err
		}
		if repo.DeepProfileMatterID != id || repo.Slug != slug || repo.SpaceID != m.SpaceID || repo.OwnerUserID != scope.UserID {
			return nil
		}
		if m.State != domain.MatterStateActive && m.State != domain.MatterStateWaitingHuman {
			return nil
		}
		runs, err := tx.Runs().ListRunsByMatter(ctx, scope, id)
		if err != nil {
			return err
		}
		for _, r := range runs {
			if domain.IsActiveRunState(r.State) {
				return nil
			}
		}
		gates, err := tx.Gates().ListGatesByMatter(ctx, scope, id)
		if err != nil {
			return err
		}
		status := "awaiting_approval"
		if !hasProfileGate(gates) && m.State == domain.MatterStateActive {
			status = "deferred"
			steps, err := tx.Runs().ListStepsByMatter(ctx, scope, id)
			if err != nil {
				return err
			}
			for _, step := range steps {
				if step.State == domain.StepStatePending || step.State == domain.StepStateReady {
					if err := tx.Runs().TransitionStepState(ctx, scope, step.ID, step.State, domain.StepStateCanceled, now); err != nil {
						return err
					}
				}
			}
			if err := tx.Matters().TransitionMatterState(ctx, scope, m.ID, m.State, domain.MatterStateCanceled, now); err != nil {
				return err
			}
		}
		if err := tx.Repositories().UpdateRepositoryProfile(ctx, scope, rid, domain.RepoProfileUpdate{DeepProfileStatus: &status, UpdatedAt: now}); err != nil {
			return err
		}
		return tx.Events().AppendEvent(ctx, scope, domain.Event{SpaceID: m.SpaceID, Visibility: domain.VisibilityPrivate, Source: "repo_profiler", Identity: domain.IdentitySystem, Kind: "repo.profile." + status, MatterID: id, ThreadID: m.ThreadID, TraceID: obs.GetCorrelation(ctx).TraceID, Summary: "深度画像未派发，已保留基础索引", OccurredAt: now})
	})
}

func hasProfileGate(gates []domain.Gate) bool {
	for _, g := range gates {
		if g.State == domain.GateStateOpen || g.State == domain.GateStateResolving {
			return true
		}
	}
	return false
}
