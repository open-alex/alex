package sqlite

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/open-alex/alex/internal/domain"
)

func (b *repoBundle) EnqueueOrAcquire(ctx context.Context, scope domain.AuthScope, entry domain.MergeQueueEntry) (bool, int, domain.MergeQueueEntry, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return false, 0, domain.MergeQueueEntry{}, err
	}
	now := time.Now().UTC()
	if !entry.CreatedAt.IsZero() {
		now = entry.CreatedAt.UTC()
	}
	nowNS := now.UnixNano()

	var (
		acquired bool
		pos      int
		result   domain.MergeQueueEntry
	)
	err = b.w.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 1. Check if this matter already holds an active or queued entry for (repo, branch).
		var existing mergeQueueRow
		findErr := tx.Where(
			"tenant_id = ? AND repo_dir = ? AND target_branch = ? AND matter_id = ? AND state IN ?",
			scope.TenantID, entry.RepoDir, entry.TargetBranch, entry.MatterID,
			[]string{string(domain.MergeQueueStateActive), string(domain.MergeQueueStateQueued)},
		).First(&existing).Error
		if findErr == nil {
			result = mapMergeQueueRow(existing)
			if result.State == domain.MergeQueueStateActive {
				acquired = true
				pos = 0
				return nil
			}
			var ahead int64
			if err := tx.Model(&mergeQueueRow{}).
				Where("tenant_id = ? AND repo_dir = ? AND target_branch = ? AND state = ? AND (created_at < ? OR (created_at = ? AND id <= ?))",
					scope.TenantID, entry.RepoDir, entry.TargetBranch, string(domain.MergeQueueStateQueued),
					existing.CreatedAt, existing.CreatedAt, existing.ID).
				Count(&ahead).Error; err != nil {
				return err
			}
			acquired = false
			pos = max(int(ahead), 1)
			return nil
		}
		if !errors.Is(findErr, gorm.ErrRecordNotFound) {
			return findErr
		}

		// 2. Check if another matter currently holds the active lease for (repo, branch).
		var activeCount int64
		if err := tx.Model(&mergeQueueRow{}).
			Where("tenant_id = ? AND repo_dir = ? AND target_branch = ? AND state = ?",
				scope.TenantID, entry.RepoDir, entry.TargetBranch, string(domain.MergeQueueStateActive)).
			Count(&activeCount).Error; err != nil {
			return err
		}

		id := entry.ID
		if id == "" {
			id = domain.NewID()
		}
		state := domain.MergeQueueStateActive
		if activeCount > 0 {
			state = domain.MergeQueueStateQueued
		}
		row := mergeQueueRow{
			ID:             id,
			TenantID:       scope.TenantID,
			RepoDir:        entry.RepoDir,
			TargetBranch:   entry.TargetBranch,
			MatterID:       entry.MatterID,
			NodeID:         entry.NodeID,
			WorktreePath:   entry.WorktreePath,
			UpstreamIntent: entry.UpstreamIntent,
			State:          string(state),
			HeadSHA:        entry.HeadSHA,
			CreatedAt:      nowNS,
			UpdatedAt:      nowNS,
		}
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
		result = mapMergeQueueRow(row)
		if state == domain.MergeQueueStateActive {
			acquired = true
			pos = 0
			return nil
		}
		var queuedCount int64
		if err := tx.Model(&mergeQueueRow{}).
			Where("tenant_id = ? AND repo_dir = ? AND target_branch = ? AND state = ?",
				scope.TenantID, entry.RepoDir, entry.TargetBranch, string(domain.MergeQueueStateQueued)).
			Count(&queuedCount).Error; err != nil {
			return err
		}
		acquired = false
		pos = max(int(queuedCount), 1)
		return nil
	})
	if err != nil {
		return false, 0, domain.MergeQueueEntry{}, b.store.classifyErr(err)
	}
	return acquired, pos, result, nil
}

func (b *repoBundle) GetActiveByMatter(ctx context.Context, scope domain.AuthScope, matterID string) (domain.MergeQueueEntry, bool, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return domain.MergeQueueEntry{}, false, err
	}
	var row mergeQueueRow
	err = b.r.WithContext(ctx).
		Where("tenant_id = ? AND matter_id = ? AND state IN ?", scope.TenantID, matterID,
			[]string{string(domain.MergeQueueStateActive), string(domain.MergeQueueStateQueued)}).
		Order("CASE state WHEN 'active' THEN 0 ELSE 1 END, created_at ASC").
		First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return domain.MergeQueueEntry{}, false, nil
		}
		return domain.MergeQueueEntry{}, false, b.store.classifyErr(err)
	}
	return mapMergeQueueRow(row), true, nil
}

func (b *repoBundle) UpdateHeadSHA(ctx context.Context, scope domain.AuthScope, id, headSHA string, updatedAt time.Time) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	res := b.w.WithContext(ctx).Model(&mergeQueueRow{}).
		Where("tenant_id = ? AND id = ?", scope.TenantID, id).
		Updates(map[string]any{
			"head_sha":   headSHA,
			"updated_at": updatedAt.UTC().UnixNano(),
		})
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (b *repoBundle) ReleaseAndPromote(
	ctx context.Context,
	scope domain.AuthScope,
	repoDir, targetBranch, matterID string,
	finalState domain.MergeQueueState,
	updatedAt time.Time,
) (*domain.MergeQueueEntry, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	if finalState != domain.MergeQueueStateDone && finalState != domain.MergeQueueStateCanceled {
		return nil, fmt.Errorf("invalid terminal merge queue state %q: %w", finalState, domain.ErrInvalidInput)
	}
	nowNS := updatedAt.UTC().UnixNano()
	var promoted *domain.MergeQueueEntry

	err = b.w.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&mergeQueueRow{}).
			Where("tenant_id = ? AND repo_dir = ? AND target_branch = ? AND matter_id = ? AND state = ?",
				scope.TenantID, repoDir, targetBranch, matterID, string(domain.MergeQueueStateActive)).
			Updates(map[string]any{
				"state":      string(finalState),
				"updated_at": nowNS,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			// Removing a queued waiter must not release or promote the current lease.
			return tx.Model(&mergeQueueRow{}).Where("tenant_id = ? AND repo_dir = ? AND target_branch = ? AND matter_id = ? AND state = ?", scope.TenantID, repoDir, targetBranch, matterID, string(domain.MergeQueueStateQueued)).Updates(map[string]any{"state": string(domain.MergeQueueStateCanceled), "updated_at": nowNS}).Error
		}
		var nextRow mergeQueueRow
		findErr := tx.Where("tenant_id = ? AND repo_dir = ? AND target_branch = ? AND state = ?",
			scope.TenantID, repoDir, targetBranch, string(domain.MergeQueueStateQueued)).
			Order("created_at ASC, id ASC").
			First(&nextRow).Error
		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			return nil
		}
		if findErr != nil {
			return findErr
		}
		if err := tx.Model(&mergeQueueRow{}).
			Where("tenant_id = ? AND id = ? AND state = ?", scope.TenantID, nextRow.ID, string(domain.MergeQueueStateQueued)).
			Updates(map[string]any{
				"state":      string(domain.MergeQueueStateActive),
				"updated_at": nowNS,
			}).Error; err != nil {
			return err
		}
		nextRow.State = string(domain.MergeQueueStateActive)
		nextRow.UpdatedAt = nowNS
		entry := mapMergeQueueRow(nextRow)
		promoted = &entry
		return nil
	})
	if err != nil {
		return nil, b.store.classifyErr(err)
	}
	return promoted, nil
}

func mapMergeQueueRow(row mergeQueueRow) domain.MergeQueueEntry {
	return domain.MergeQueueEntry{
		ID:             row.ID,
		TenantID:       row.TenantID,
		RepoDir:        row.RepoDir,
		TargetBranch:   row.TargetBranch,
		MatterID:       row.MatterID,
		NodeID:         row.NodeID,
		WorktreePath:   row.WorktreePath,
		UpstreamIntent: row.UpstreamIntent,
		State:          domain.MergeQueueState(row.State),
		HeadSHA:        row.HeadSHA,
		CreatedAt:      time.Unix(0, row.CreatedAt).UTC(),
		UpdatedAt:      time.Unix(0, row.UpdatedAt).UTC(),
	}
}
