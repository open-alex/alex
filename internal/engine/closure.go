package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
)

// MoveMatter records a manual move. A closed matter can be reopened only after
// outstanding execution is accounted for. Moving a card never starts a run.
func (s *Service) MoveMatter(ctx context.Context, scope domain.AuthScope, id string, to domain.MatterState, reason string) (domain.Matter, error) {
	return s.changeMatterState(ctx, scope, id, to, reason, true)
}

// CompleteMatter also records the user-supplied completion summary.
func (s *Service) CompleteMatter(ctx context.Context, scope domain.AuthScope, id, summary string) (domain.Matter, error) {
	return s.changeMatterState(ctx, scope, id, domain.MatterStateDone, summary, false)
}

// CancelMatter cancels through the automatic state matrix, sharing the same
// transaction for outstanding work as an explicit board closure.
func (s *Service) CancelMatter(ctx context.Context, scope domain.AuthScope, id, reason string) (domain.Matter, error) {
	return s.changeMatterState(ctx, scope, id, domain.MatterStateCanceled, reason, false)
}

func (s *Service) changeMatterState(ctx context.Context, scope domain.AuthScope, id string, to domain.MatterState, reason string, manual bool) (domain.Matter, error) {
	if !domain.IsValidMatterState(to) {
		return domain.Matter{}, domain.ErrInvalidTransition
	}
	closing := to == domain.MatterStateDone || to == domain.MatterStateCanceled
	changed := false
	var promoted *domain.MergeQueueEntry
	now := s.now()
	err := s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		m, err := tx.Matters().GetMatter(ctx, scope, id)
		if err != nil {
			return err
		}
		if m.OwnerUserID != scope.UserID {
			return domain.ErrNotFound
		}
		if m.State == to {
			return nil
		}
		reopening := m.State == domain.MatterStateDone || m.State == domain.MatterStateCanceled
		if reopening && closing {
			return domain.ErrInvalidTransition
		}
		runs, err := tx.Runs().ListRunsByMatter(ctx, scope, id)
		if err != nil {
			return err
		}
		for _, r := range runs {
			if r.State == domain.RunStateOutcomeUnknown || (reopening && domain.IsActiveRunState(r.State)) {
				return fmt.Errorf("matter awaiting execution reconciliation: %w", domain.ErrConflict)
			}
		}
		move := tx.Matters().TransitionMatterState
		if manual {
			move = tx.Matters().MoveMatterState
		}
		if err := move(ctx, scope, id, m.State, to, now); err != nil {
			return err
		}
		note := strings.TrimSpace(reason)
		if note == "" {
			note = fmt.Sprintf("Moved matter from %s to %s", m.State, to)
		}
		if closing {
			promoted, err = closeMatterTx(ctx, tx, scope, m, runs, to, now)
			if err != nil {
				return err
			}
		} else if reopening {
			if err := setMatterThreadClosed(ctx, tx, scope, m, false, now); err != nil {
				return err
			}
		}
		if !manual && to == domain.MatterStateDone {
			if strings.TrimSpace(reason) == "" {
				note = "Matter marked done"
			} else if !slices.Contains(m.ContextPack.Progress.Completed, note) {
				pack := m.ContextPack
				pack.Version++
				pack.Progress.Completed = append(pack.Progress.Completed, note)
				if err := tx.Matters().UpdateContextPack(ctx, scope, id, pack, now); err != nil {
					return err
				}
			}
		}
		// Suppress external echo ONLY when owner accepts an already-delivered verifying matter
		// (prevents redundant empty "已完成" ping after the verifying notification). Manual cancel
		// or direct active→done closure still updates the Feishu handoff card.
		suppressExternalEcho := manual && m.State == domain.MatterStateVerifying && to == domain.MatterStateDone
		if err := enqueueMatterMilestoneTxWithOpts(ctx, tx, scope, m, m.State, to, note, false, suppressExternalEcho, now); err != nil {
			return err
		}
		kind, visibility := "matter.moved", domain.VisibilitySpace
		if !manual && to == domain.MatterStateDone {
			kind = "matter.completed"
		} else if !manual {
			kind, visibility = "matter.canceled", domain.VisibilityPrivate
		}
		changed = true
		return tx.Events().AppendEvent(ctx, scope, domain.Event{SpaceID: m.SpaceID, Visibility: visibility, Source: "matter", Identity: domain.IdentityOwner, Kind: kind, ThreadID: m.ThreadID, MatterID: m.ID, TraceID: obs.GetCorrelation(ctx).TraceID, Summary: note, OccurredAt: now})
	})
	if err != nil {
		return domain.Matter{}, fmt.Errorf("engine.change_matter(%s): %w", id, err)
	}
	if promoted != nil {
		s.advancePromotedEntry(ctx, scope, promoted)
	}
	m, err := s.store.Matters().GetMatter(ctx, scope, id)
	if err == nil && changed && to == domain.MatterStateDone && m.ThreadID != "" {
		s.scheduleAutoSediment(scope, m.ThreadID, true)
	}
	return m, err
}

func closeMatterTx(ctx context.Context, tx domain.Repos, scope domain.AuthScope, m domain.Matter, runs []domain.Run, to domain.MatterState, now time.Time) (*domain.MergeQueueEntry, error) {
	if err := closeWork(ctx, tx, scope, m, runs, now); err != nil {
		return nil, err
	}
	if err := setMatterThreadClosed(ctx, tx, scope, m, true, now); err != nil {
		return nil, err
	}
	entry, found, err := tx.MergeQueue().GetActiveByMatter(ctx, scope, m.ID)
	if err != nil || !found {
		return nil, err
	}
	final := domain.MergeQueueStateCanceled
	if to == domain.MatterStateDone && entry.State == domain.MergeQueueStateActive {
		final = domain.MergeQueueStateDone
	}
	return tx.MergeQueue().ReleaseAndPromote(ctx, scope, entry.RepoDir, entry.TargetBranch, m.ID, final, now)
}

func closeWork(ctx context.Context, tx domain.Repos, scope domain.AuthScope, m domain.Matter, runs []domain.Run, now time.Time) error {
	gates, err := tx.Gates().ListGatesByMatter(ctx, scope, m.ID)
	if err != nil {
		return err
	}
	if err = cancelOpenGates(ctx, tx, scope, gates, "", now); err != nil {
		return err
	}
	steps, err := tx.Runs().ListStepsByMatter(ctx, scope, m.ID)
	if err != nil {
		return err
	}
	for _, step := range steps {
		if step.State == domain.StepStateSucceeded || step.State == domain.StepStateSkipped || step.State == domain.StepStateCanceled || step.State == domain.StepStateFailed {
			continue
		}
		if err := tx.Runs().TransitionStepState(ctx, scope, step.ID, step.State, domain.StepStateCanceled, now); err != nil {
			return err
		}
	}
	if _, err := tx.Outbox().CancelMatterTimers(ctx, scope, TimerKindThreadWakeup, m.ID, now); err != nil {
		return err
	}
	for _, r := range runs {
		if !domain.IsActiveRunState(r.State) {
			continue
		}
		if err := stopRunTx(ctx, tx, scope, r, m.SpaceID, now); err != nil {
			return err
		}
	}
	return nil
}

func setMatterThreadClosed(ctx context.Context, tx domain.Repos, scope domain.AuthScope, m domain.Matter, closed bool, now time.Time) error {
	if m.ThreadID == "" {
		return nil
	}
	thread, err := tx.Threads().GetThread(ctx, scope, m.ThreadID)
	if err != nil {
		return err
	}
	if thread.OwnerUserID != scope.UserID || thread.SpaceID != m.SpaceID {
		return domain.ErrNotFound
	}
	// Shared conversations retain independent queued messages.
	if thread.Kind != domain.ThreadKindMatter {
		return nil
	}
	to := domain.ThreadStateOpen
	if closed {
		if _, err := tx.Threads().CancelThreadInboxItems(ctx, scope, thread.ID, nil, now); err != nil {
			return err
		}
		to = domain.ThreadStateArchived
	}
	if thread.State == to {
		return nil
	}
	thread.State, thread.UpdatedAt = to, now
	return tx.Threads().UpdateThread(ctx, scope, thread)
}

func cancelOpenGates(ctx context.Context, tx domain.Repos, scope domain.AuthScope, gates []domain.Gate, runID string, now time.Time) error {
	for _, g := range gates {
		if runID != "" && g.RunID != runID {
			continue
		}
		if g.State == domain.GateStateResolving {
			return domain.ErrConflict
		}
		if g.State != domain.GateStateOpen {
			continue
		}
		if g.OwnerUserID != scope.UserID {
			return domain.ErrNotFound
		}
		if err := tx.Gates().TransitionGateState(ctx, scope, g.ID, g.State, domain.GateStateCanceled, "", "Execution stopped", &now, now); err != nil {
			return err
		}
	}
	return nil
}

// CancelRun does not close the parent matter or disarm unrelated approvals.
func (s *Service) CancelRun(ctx context.Context, scope domain.AuthScope, id string) (domain.Run, error) {
	now := s.now()
	err := s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		r, err := tx.Runs().GetRun(ctx, scope, id)
		if err != nil {
			return err
		}
		var space string
		var gates []domain.Gate
		switch {
		case r.MatterID != "":
			m, err := tx.Matters().GetMatter(ctx, scope, r.MatterID)
			if err != nil {
				return err
			}
			if m.OwnerUserID != scope.UserID {
				return domain.ErrNotFound
			}
			space = m.SpaceID
			gates, err = tx.Gates().ListGatesByMatter(ctx, scope, m.ID)
			if err != nil {
				return err
			}
		case r.ThreadID != "":
			thread, err := tx.Threads().GetThread(ctx, scope, r.ThreadID)
			if err != nil {
				return err
			}
			if thread.OwnerUserID != scope.UserID {
				return domain.ErrNotFound
			}
			space = thread.SpaceID
			gates, err = tx.Gates().ListGatesByThread(ctx, scope, r.ThreadID)
			if err != nil {
				return err
			}
		default:
			return domain.ErrNotFound
		}
		if r.State == domain.RunStateCanceled {
			return nil
		}
		if !domain.IsActiveRunState(r.State) {
			return domain.ErrConflict
		}
		if err := cancelOpenGates(ctx, tx, scope, gates, id, now); err != nil {
			return err
		}
		if r.State == domain.RunStateQueued && r.StepID != "" {
			step, err := tx.Runs().GetStep(ctx, scope, r.StepID)
			if err != nil {
				return err
			}
			if step.State == domain.StepStatePending || step.State == domain.StepStateReady || step.State == domain.StepStateRunning || step.State == domain.StepStateBlocked {
				if err := tx.Runs().TransitionStepState(ctx, scope, step.ID, step.State, domain.StepStateCanceled, now); err != nil {
					return err
				}
			}
		}
		return stopRunTx(ctx, tx, scope, r, space, now)
	})
	if err != nil {
		return domain.Run{}, fmt.Errorf("engine.cancel_run(%s): %w", id, err)
	}
	return s.store.Runs().GetRun(ctx, scope, id)
}

func stopRunTx(ctx context.Context, tx domain.Repos, scope domain.AuthScope, r domain.Run, space string, now time.Time) error {
	if r.State == domain.RunStateOutcomeUnknown {
		return domain.ErrConflict
	}
	if _, err := tx.Auth().RevokeAccessTokenByRunID(ctx, scope, r.ID, now); err != nil {
		return err
	}
	if r.State == domain.RunStateCancelling {
		return nil
	}
	trace := obs.GetCorrelation(ctx).TraceID
	if trace == "" {
		trace = r.TraceID
	}
	to, kind := domain.RunStateCancelling, "run.cancel_requested"
	patch := domain.RunPatch{Summary: "Cancellation requested", UpdatedAt: now}
	if r.State == domain.RunStateQueued {
		to, kind = domain.RunStateCanceled, "run.canceled"
		patch.FinishedAt = &now
		patch.Summary = "Canceled before execution started"
	} else if strings.TrimSpace(r.NodeID) == "" {
		return fmt.Errorf("missing execution node for active run: %w", domain.ErrConflict)
	}
	if err := tx.Runs().TransitionRunState(ctx, scope, r.ID, r.State, to, patch); err != nil {
		return err
	}
	if to == domain.RunStateCanceled {
		if r.IsTurnRun() {
			if err := tx.Threads().CompleteTurn(ctx, scope, r.TurnID, domain.TurnStatusCanceled, "", now); err != nil && !errors.Is(err, domain.ErrNotFound) {
				return err
			}
		}
		if err := EnqueueRunTerminalTx(ctx, tx, scope, r.ID, nil, trace, now); err != nil {
			return err
		}
	} else if err := EnqueueNodeCancelRunTx(ctx, tx, scope, r.NodeID, r.ID, "", trace, now); err != nil {
		return err
	}
	return tx.Events().AppendEvent(ctx, scope, domain.Event{SpaceID: space, Visibility: domain.VisibilityPrivate, Source: "engine", Identity: domain.IdentityOwner, Kind: kind, ThreadID: r.ThreadID, MatterID: r.MatterID, StepID: r.StepID, RunID: r.ID, NodeID: r.NodeID, TraceID: trace, Summary: patch.Summary, OccurredAt: now})
}
