package sqlite

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/open-alex/alex/internal/domain"
)

func (b *repoBundle) CreateThread(ctx context.Context, scope domain.AuthScope, t domain.Thread) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	if t.ID == "" {
		t.ID = domain.NewID()
	}
	if t.SpaceID == "" {
		t.SpaceID = domain.DefaultSpaceID
	}
	if t.Kind == "" {
		t.Kind = domain.ThreadKindTopic
	}
	if t.State == "" {
		t.State = domain.ThreadStateOpen
	}
	if t.SourceChannel == "" {
		t.SourceChannel = "web"
	}
	owner := t.OwnerUserID
	if owner == "" {
		owner = scope.UserID
	}
	now := time.Now().UTC().UnixNano()
	created, updated := now, now
	if !t.CreatedAt.IsZero() {
		created = t.CreatedAt.UTC().UnixNano()
	}
	if !t.UpdatedAt.IsZero() {
		updated = t.UpdatedAt.UTC().UnixNano()
	}
	repoIDs := t.RepoIDs
	if repoIDs == nil {
		repoIDs = []string{}
	}
	repoIDsJSON, err := marshalJSONString(repoIDs)
	if err != nil {
		return err
	}
	return b.store.classifyErr(b.w.WithContext(ctx).Create(&threadRow{
		Topic:         t.Topic,
		ID:            t.ID,
		TenantID:      scope.TenantID,
		SpaceID:       t.SpaceID,
		ProjectID:     t.ProjectID,
		RepoIDsJSON:   repoIDsJSON,
		OwnerUserID:   owner,
		Kind:          string(t.Kind),
		State:         string(t.State),
		Title:         t.Title,
		TitleLocked:   boolToInt(t.TitleLocked),
		StatusLine:    t.StatusLine,
		OriginMaskID:  t.OriginMaskID,
		SourceChannel: t.SourceChannel,
		SourceActor:   t.SourceActor,
		WorktreeScope: t.WorktreeScope,
		LastTurnAt:    int64PtrFromTime(t.LastTurnAt),
		CreatedAt:     created,
		UpdatedAt:     updated,
	}).Error)
}

func (b *repoBundle) GetThread(ctx context.Context, scope domain.AuthScope, id string) (domain.Thread, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return domain.Thread{}, err
	}
	var row threadRow
	if err := b.r.WithContext(ctx).Where("tenant_id = ? AND id = ?", scope.TenantID, id).First(&row).Error; err != nil {
		return domain.Thread{}, b.store.classifyErr(err)
	}
	if row.OwnerUserID != scope.UserID {
		return domain.Thread{}, domain.ErrForbidden
	}
	return mapThread(row), nil
}

func (b *repoBundle) GetMainThread(ctx context.Context, scope domain.AuthScope, spaceID string) (domain.Thread, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return domain.Thread{}, err
	}
	if spaceID == "" {
		spaceID = domain.DefaultSpaceID
	}
	var row threadRow
	if err := b.r.WithContext(ctx).
		Where("tenant_id = ? AND space_id = ? AND kind = ?", scope.TenantID, spaceID, string(domain.ThreadKindMain)).
		First(&row).Error; err != nil {
		return domain.Thread{}, b.store.classifyErr(err)
	}
	return mapThread(row), nil
}

func (b *repoBundle) ListThreads(ctx context.Context, scope domain.AuthScope, filter domain.ThreadFilter) ([]domain.Thread, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	q := b.r.WithContext(ctx).Model(&threadRow{}).Where("tenant_id = ? AND owner_user_id = ?", scope.TenantID, scope.UserID)
	if len(filter.IDs) > 0 {
		q = q.Where("id IN ?", filter.IDs)
	}
	if filter.Catalog {
		if !filter.IncludeSystem {
			q = q.Where("source_channel NOT LIKE ?", "system:%")
		}
		if filter.ExcludeArchived && filter.IncludeSystem {
			q = q.Where("(state <> ? OR source_channel LIKE ?)", domain.ThreadStateArchived, "system:%")
		} else if filter.ExcludeArchived {
			q = q.Where("state <> ?", domain.ThreadStateArchived)
		}
	}
	if filter.Cursor != "" || filter.Search != "" || filter.Topic != "" || filter.Catalog {
		if filter.Cursor != "" {
			var mark threadRow
			if err := b.r.WithContext(ctx).Select("id", "created_at", "last_turn_at").Where("tenant_id = ? AND owner_user_id = ? AND space_id = ? AND id = ?", scope.TenantID, scope.UserID, filter.SpaceID, filter.Cursor).First(&mark).Error; err != nil {
				return nil, b.store.classifyErr(err)
			}
			at := mark.CreatedAt
			if mark.LastTurnAt != nil {
				at = *mark.LastTurnAt
			}
			q = q.Where("(COALESCE(last_turn_at, created_at), id) < (?, ?)", at, mark.ID)
		}
		if filter.Topic != "" {
			q = q.Where("topic = ?", filter.Topic)
		}
		if filter.Search != "" {
			const match = `instr(lower(title),lower(?))>0 OR instr(lower(topic),lower(?))>0 OR EXISTS (
 SELECT 1 FROM turns WHERE turns.thread_id=threads.id AND turns.tenant_id=threads.tenant_id
 AND (instr(lower(user_text),lower(?))>0 OR instr(lower(assistant_text),lower(?))>0))
 OR EXISTS (SELECT 1 FROM topic_entries e WHERE e.tenant_id=threads.tenant_id AND e.owner_user_id=threads.owner_user_id
 AND e.space_id=threads.space_id AND e.topic=threads.topic AND e.thread_id=threads.id AND instr(lower(e.body),lower(?))>0)`
			q = q.Where("("+match+")", filter.Search, filter.Search, filter.Search, filter.Search, filter.Search)
		}
	}
	if filter.SpaceID != "" {
		q = q.Where("space_id = ?", filter.SpaceID)
	}
	if filter.Kind != "" {
		q = q.Where("kind = ?", string(filter.Kind))
	}
	if filter.State != "" {
		q = q.Where("state = ?", string(filter.State))
	}
	var rows []threadRow
	limit := normalizeLimit(filter.Limit)
	if filter.FrontDesk {
		// Keep the recent window bounded without losing older pending decisions or parallel work.
		q = q.Where(`(id IN (SELECT id FROM threads WHERE tenant_id=? AND owner_user_id=? AND space_id=?
 ORDER BY COALESCE(last_turn_at,created_at) DESC,id DESC LIMIT ?)
 OR id IN (SELECT thread_id FROM gates WHERE tenant_id=? AND owner_user_id=? AND space_id=? AND state='open')
 OR id IN (SELECT thread_id FROM runs WHERE tenant_id=? AND state IN ?)
 OR id IN (SELECT thread_id FROM matters WHERE tenant_id=? AND owner_user_id=? AND space_id=?
 AND (state NOT IN ('done','canceled') OR id IN (SELECT matter_id FROM runs WHERE tenant_id=? AND state IN ?)
 OR id IN (SELECT matter_id FROM gates WHERE tenant_id=? AND owner_user_id=? AND state='open'))))`,
			scope.TenantID, scope.UserID, filter.SpaceID, limit, scope.TenantID, scope.UserID, filter.SpaceID, scope.TenantID, liveRunStates,
			scope.TenantID, scope.UserID, filter.SpaceID, scope.TenantID, liveRunStates, scope.TenantID, scope.UserID).
			Limit(max(limit*4, 500))
	} else {
		q = q.Limit(limit)
	}
	if err := q.Order("COALESCE(last_turn_at, created_at) DESC, id DESC").
		Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.Thread, 0, len(rows))
	for _, row := range rows {
		out = append(out, mapThread(row))
	}
	return out, nil
}

func (b *repoBundle) UpdateThread(ctx context.Context, scope domain.AuthScope, t domain.Thread) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	updatedAt := t.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	res := b.w.WithContext(ctx).Model(&threadRow{}).
		Where("tenant_id = ? AND id = ?", scope.TenantID, t.ID).
		Updates(map[string]any{
			"kind":           string(t.Kind),
			"state":          string(t.State),
			"title":          t.Title,
			"topic":          t.Topic,
			"title_locked":   boolToInt(t.TitleLocked),
			"status_line":    t.StatusLine,
			"origin_mask_id": t.OriginMaskID,
			"last_turn_at":   int64PtrFromTime(t.LastTurnAt),
			"updated_at":     updatedAt.UTC().UnixNano(),
		})
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (b *repoBundle) SetThreadWorktreeScopeIfEmpty(ctx context.Context, scope domain.AuthScope, threadID, worktreeScope string) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	cleanScope := strings.TrimSpace(worktreeScope)
	if cleanScope == "" {
		return nil
	}
	return b.store.classifyErr(b.w.WithContext(ctx).Model(&threadRow{}).
		Where("tenant_id = ? AND id = ? AND worktree_scope = ''", scope.TenantID, threadID).
		Update("worktree_scope", cleanScope).Error)
}

func (b *repoBundle) CreateTurn(ctx context.Context, scope domain.AuthScope, turn domain.Turn) (domain.Turn, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return domain.Turn{}, err
	}
	var threadCount int64
	if err := b.w.WithContext(ctx).Model(&threadRow{}).
		Where("tenant_id = ? AND id = ?", scope.TenantID, turn.ThreadID).
		Count(&threadCount).Error; err != nil {
		return domain.Turn{}, b.store.classifyErr(err)
	}
	if threadCount == 0 {
		return domain.Turn{}, fmt.Errorf("thread(%s) not found in tenant: %w", turn.ThreadID, domain.ErrNotFound)
	}
	if turn.ID == "" {
		turn.ID = domain.NewID()
	}
	if turn.Seq <= 0 {
		var maxSeq int64
		if err := b.w.WithContext(ctx).Model(&turnRow{}).
			Select("COALESCE(MAX(seq), 0)").
			Where("tenant_id = ? AND thread_id = ?", scope.TenantID, turn.ThreadID).
			Scan(&maxSeq).Error; err != nil {
			return domain.Turn{}, b.store.classifyErr(err)
		}
		turn.Seq = maxSeq + 1
	}
	if turn.Status == "" {
		turn.Status = domain.TurnStatusRunning
	}
	if turn.SourceChannel == "" {
		turn.SourceChannel = "web"
	}
	if turn.Origin == "" {
		turn.Origin = "web"
	}
	now := time.Now().UTC()
	if turn.CreatedAt.IsZero() {
		turn.CreatedAt = now
	}
	turn.UpdatedAt = now
	row := turnRow{
		ID:              turn.ID,
		TenantID:        scope.TenantID,
		ThreadID:        turn.ThreadID,
		Seq:             turn.Seq,
		SourceChannel:   turn.SourceChannel,
		SourceActor:     turn.SourceActor,
		SourceActorID:   turn.SourceActorID,
		SourceMessageID: turn.SourceMessageID,
		Origin:          turn.Origin,
		SenderTrust:     string(turn.SenderTrust),
		Audience:        string(turn.Audience),
		UserText:        turn.UserText,
		QuotedJSON:      domain.MarshalQuotedJSON(turn.Quoted),
		AttachmentsJSON: domain.MarshalAttachmentsJSON(turn.Attachments),
		AssistantText:   turn.AssistantText,
		ActiveRunID:     turn.ActiveRunID,
		Status:          string(turn.Status),
		ShowProcess:     intPtrFromBoolPtr(turn.ShowProcess),
		TriageMetaJSON:  turn.TriageMetaJSON,
		CreatedAt:       turn.CreatedAt.UTC().UnixNano(),
		CompletedAt:     int64PtrFromTime(turn.CompletedAt),
		UpdatedAt:       turn.UpdatedAt.UTC().UnixNano(),
	}
	if err := b.w.WithContext(ctx).Create(&row).Error; err != nil {
		return domain.Turn{}, b.store.classifyErr(err)
	}
	ts := turn.CreatedAt.UTC().UnixNano()
	if err := b.w.WithContext(ctx).Model(&threadRow{}).
		Where("tenant_id = ? AND id = ?", scope.TenantID, turn.ThreadID).
		Updates(map[string]any{
			"last_turn_at": ts,
			"updated_at":   ts,
		}).Error; err != nil {
		return domain.Turn{}, b.store.classifyErr(err)
	}
	return mapTurn(row), nil
}

func (b *repoBundle) GetTurn(ctx context.Context, scope domain.AuthScope, id string) (domain.Turn, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return domain.Turn{}, err
	}
	var row turnRow
	if err := b.r.WithContext(ctx).Where("tenant_id = ? AND id = ?", scope.TenantID, id).First(&row).Error; err != nil {
		return domain.Turn{}, b.store.classifyErr(err)
	}
	return mapTurn(row), nil
}

func (b *repoBundle) ListTurnsByIDs(ctx context.Context, scope domain.AuthScope, ids []string) (map[string]domain.Turn, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	out := make(map[string]domain.Turn, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	var rows []turnRow
	if err := b.r.WithContext(ctx).
		Model(&turnRow{}).
		Select("turns.*").
		Joins("JOIN threads ON threads.id = turns.thread_id AND threads.tenant_id = turns.tenant_id").
		Where("turns.tenant_id = ? AND threads.owner_user_id = ? AND turns.id IN ?", scope.TenantID, scope.UserID, ids).
		Limit(maxSafeListRows).
		Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	for _, row := range rows {
		out[row.ID] = mapTurn(row)
	}
	return out, nil
}

func (b *repoBundle) ListTurnsByThread(ctx context.Context, scope domain.AuthScope, threadID string, limit int) ([]domain.Turn, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	var rows []turnRow
	if err := b.r.WithContext(ctx).
		Where("tenant_id = ? AND thread_id = ?", scope.TenantID, threadID).
		Order("seq DESC").
		Limit(normalizeLimit(limit)).
		Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	slices.Reverse(rows)
	out := make([]domain.Turn, 0, len(rows))
	for _, row := range rows {
		out = append(out, mapTurn(row))
	}
	return out, nil
}

func (b *repoBundle) ListLatestTurnsByThreads(ctx context.Context, scope domain.AuthScope, threadIDs []string) (map[string]domain.Turn, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	out := make(map[string]domain.Turn)
	if len(threadIDs) == 0 {
		return out, nil
	}
	var rows []turnRow
	if err := b.r.WithContext(ctx).Raw(`
		SELECT t.*
		FROM turns t
		JOIN (
			SELECT thread_id, MAX(seq) AS max_seq
			FROM turns
			WHERE tenant_id = ? AND thread_id IN ?
			GROUP BY thread_id
		) latest ON latest.thread_id = t.thread_id AND latest.max_seq = t.seq
		WHERE t.tenant_id = ?
	`, scope.TenantID, threadIDs, scope.TenantID).Scan(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	for _, row := range rows {
		out[row.ThreadID] = mapTurn(row)
	}
	return out, nil
}

func (b *repoBundle) LastDialogueTurn(ctx context.Context, scope domain.AuthScope, threadID string) (domain.Turn, bool, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return domain.Turn{}, false, err
	}
	var row turnRow
	// Filter before LIMIT so a burst of async notifications cannot push a
	// human exchange out of the lookup. Never search assistant text for goals.
	err = b.r.WithContext(ctx).Model(&turnRow{}).
		Where("tenant_id = ? AND thread_id = ?", scope.TenantID, threadID).
		Where("EXISTS (SELECT 1 FROM threads t WHERE t.tenant_id = turns.tenant_id AND t.id = turns.thread_id AND t.owner_user_id = ?)", scope.UserID).
		Where("NOT (origin = 'system' AND source_channel = 'engine' AND source_actor = 'matter' AND source_message_id GLOB 'milestone:*' AND user_text = '' AND status = ?)", domain.TurnStatusSucceeded).
		Order("seq DESC").Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return domain.Turn{}, false, nil
	}
	if err != nil {
		return domain.Turn{}, false, b.store.classifyErr(err)
	}
	return mapTurn(row), true, nil
}

func (b *repoBundle) ListRecentCompletedTurns(ctx context.Context, scope domain.AuthScope, threadID string, limit int) ([]domain.Turn, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	var rows []turnRow
	if err := b.r.WithContext(ctx).
		Where("tenant_id = ? AND thread_id = ? AND status = ?", scope.TenantID, threadID, string(domain.TurnStatusSucceeded)).
		Order("seq DESC").
		Limit(normalizeLimit(limit)).
		Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	slices.Reverse(rows)
	out := make([]domain.Turn, 0, len(rows))
	for _, row := range rows {
		out = append(out, mapTurn(row))
	}
	return out, nil
}

func (b *repoBundle) UpdateTurnRun(ctx context.Context, scope domain.AuthScope, turnID, runID string, status domain.TurnStatus, updatedAt time.Time) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	updates := map[string]any{
		"active_run_id": runID,
		"status":        string(status),
		"updated_at":    updatedAt.UTC().UnixNano(),
	}
	if status == domain.TurnStatusRunning {
		updates["completed_at"] = nil
	}
	res := b.w.WithContext(ctx).Model(&turnRow{}).
		Where("tenant_id = ? AND id = ?", scope.TenantID, turnID).
		Updates(updates)
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (b *repoBundle) CompleteTurn(ctx context.Context, scope domain.AuthScope, turnID string, status domain.TurnStatus, assistantText string, completedAt time.Time) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	if completedAt.IsZero() {
		completedAt = time.Now().UTC()
	}
	ts := completedAt.UTC().UnixNano()
	updates := map[string]any{
		"status":       string(status),
		"completed_at": ts,
		"updated_at":   ts,
	}
	if assistantText != "" || status == domain.TurnStatusRunning {
		updates["assistant_text"] = assistantText
	}
	res := b.w.WithContext(ctx).Model(&turnRow{}).
		Where("tenant_id = ? AND id = ?", scope.TenantID, turnID).
		Updates(updates)
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (b *repoBundle) UpsertThreadSession(ctx context.Context, scope domain.AuthScope, sess domain.ThreadSession) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	if sess.ThreadID == "" || sess.NodeID == "" || sess.HarnessInstanceID == "" || sess.NativeSessionID == "" {
		return fmt.Errorf("thread_session requires thread_id, node_id, harness_instance_id, and native_session_id: %w", domain.ErrInvalidInput)
	}
	updatedAt := sess.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	row := threadSessionRow{
		TenantID:          scope.TenantID,
		ThreadID:          sess.ThreadID,
		MaskID:            sess.MaskID,
		NodeID:            sess.NodeID,
		HarnessInstanceID: sess.HarnessInstanceID,
		WorkdirKey:        sess.WorkdirKey,
		NativeSessionID:   sess.NativeSessionID,
		MaskFingerprint:   sess.MaskFingerprint,
		ToolProfile:       sess.ToolProfile,
		UpdatedAt:         updatedAt.UTC().UnixNano(),
	}
	return b.store.classifyErr(b.w.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{
			{Name: "tenant_id"},
			{Name: "thread_id"},
			{Name: "mask_id"},
			{Name: "node_id"},
			{Name: "harness_instance_id"},
			{Name: "workdir_key"},
		},
		DoUpdates: clause.AssignmentColumns([]string{"native_session_id", "mask_fingerprint", "tool_profile", "updated_at"}),
	}).Create(&row).Error)
}

func (b *repoBundle) GetThreadSession(ctx context.Context, scope domain.AuthScope, threadID, maskID, nodeID, harnessID, workdirKey string) (domain.ThreadSession, bool, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return domain.ThreadSession{}, false, err
	}
	var row threadSessionRow
	err = b.r.WithContext(ctx).Where(
		"tenant_id = ? AND thread_id = ? AND mask_id = ? AND node_id = ? AND harness_instance_id = ? AND workdir_key = ?",
		scope.TenantID, threadID, maskID, nodeID, harnessID, workdirKey,
	).First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return domain.ThreadSession{}, false, nil
		}
		return domain.ThreadSession{}, false, b.store.classifyErr(err)
	}
	return domain.ThreadSession{
		TenantID:          row.TenantID,
		ThreadID:          row.ThreadID,
		MaskID:            row.MaskID,
		NodeID:            row.NodeID,
		HarnessInstanceID: row.HarnessInstanceID,
		WorkdirKey:        row.WorkdirKey,
		NativeSessionID:   row.NativeSessionID,
		MaskFingerprint:   row.MaskFingerprint,
		ToolProfile:       row.ToolProfile,
		UpdatedAt:         time.Unix(0, row.UpdatedAt).UTC(),
	}, true, nil
}

func (b *repoBundle) ListThreadSessions(ctx context.Context, scope domain.AuthScope, threadID string) ([]domain.ThreadSession, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	var rows []threadSessionRow
	if err := b.r.WithContext(ctx).Where(
		"tenant_id = ? AND thread_id = ?",
		scope.TenantID, threadID,
	).Order("updated_at DESC").Limit(500).Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.ThreadSession, 0, len(rows))
	for _, row := range rows {
		out = append(out, domain.ThreadSession{
			TenantID:          row.TenantID,
			ThreadID:          row.ThreadID,
			MaskID:            row.MaskID,
			NodeID:            row.NodeID,
			HarnessInstanceID: row.HarnessInstanceID,
			WorkdirKey:        row.WorkdirKey,
			NativeSessionID:   row.NativeSessionID,
			MaskFingerprint:   row.MaskFingerprint,
			ToolProfile:       row.ToolProfile,
			UpdatedAt:         time.Unix(0, row.UpdatedAt).UTC(),
		})
	}
	return out, nil
}

func (b *repoBundle) DeleteThreadSession(ctx context.Context, scope domain.AuthScope, threadID, maskID, nodeID, harnessID, workdirKey string) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	return b.store.classifyErr(b.w.WithContext(ctx).Where(
		"tenant_id = ? AND thread_id = ? AND mask_id = ? AND node_id = ? AND harness_instance_id = ? AND workdir_key = ?",
		scope.TenantID, threadID, maskID, nodeID, harnessID, workdirKey,
	).Delete(&threadSessionRow{}).Error)
}

func (b *repoBundle) EnqueueThreadInbox(ctx context.Context, scope domain.AuthScope, item domain.ThreadInboxItem) (domain.ThreadInboxItem, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return domain.ThreadInboxItem{}, err
	}
	if item.ThreadID == "" || item.Prompt == "" {
		return domain.ThreadInboxItem{}, fmt.Errorf("thread_inbox requires thread_id and prompt: %w", domain.ErrInvalidInput)
	}
	var threadCount int64
	if err := b.w.WithContext(ctx).Model(&threadRow{}).
		Where("tenant_id = ? AND id = ?", scope.TenantID, item.ThreadID).
		Count(&threadCount).Error; err != nil {
		return domain.ThreadInboxItem{}, b.store.classifyErr(err)
	}
	if threadCount == 0 {
		return domain.ThreadInboxItem{}, fmt.Errorf("thread(%s) not found in tenant: %w", item.ThreadID, domain.ErrNotFound)
	}
	if item.ID == "" {
		item.ID = domain.NewID()
	}
	if item.SourceChannel == "" {
		item.SourceChannel = "web"
	}
	if item.Origin == "" {
		item.Origin = "web"
	}
	if item.Status == "" {
		item.Status = domain.ThreadInboxStatusQueued
	}
	now := time.Now().UTC()
	if item.CreatedAt.IsZero() {
		item.CreatedAt = now
	}
	if item.UpdatedAt.IsZero() {
		item.UpdatedAt = item.CreatedAt
	}
	selectorJSON, err := marshalJSONString(item.Selector)
	if err != nil {
		return domain.ThreadInboxItem{}, fmt.Errorf("sqlite.enqueue_thread_inbox.selector: %w", err)
	}
	fallbacks := item.FallbackHarnesses
	if fallbacks == nil {
		fallbacks = []string{}
	}
	fallbacksJSON, err := marshalJSONString(fallbacks)
	if err != nil {
		return domain.ThreadInboxItem{}, fmt.Errorf("sqlite.enqueue_thread_inbox.fallbacks: %w", err)
	}
	row := threadInboxRow{
		ID:                    item.ID,
		TenantID:              scope.TenantID,
		ThreadID:              item.ThreadID,
		SourceChannel:         item.SourceChannel,
		SourceActor:           item.SourceActor,
		SourceActorID:         item.SourceActorID,
		SourceMessageID:       item.SourceMessageID,
		Origin:                item.Origin,
		SenderTrust:           string(item.SenderTrust),
		Audience:              string(item.Audience),
		Prompt:                item.Prompt,
		QuotedJSON:            domain.MarshalQuotedJSON(item.Quoted),
		AttachmentsJSON:       domain.MarshalAttachmentsJSON(item.Attachments),
		HarnessInstanceID:     item.HarnessInstanceID,
		Model:                 item.Model,
		ReasoningEffort:       item.ReasoningEffort,
		Workdir:               item.Workdir,
		RepoDir:               item.RepoDir,
		BaseRef:               item.BaseRef,
		ReadOnly:              boolToInt(item.ReadOnly),
		ShowProcess:           intPtrFromBoolPtr(item.ShowProcess),
		PreferredNodeID:       item.PreferredNodeID,
		SelectorJSON:          selectorJSON,
		FallbackHarnessesJSON: fallbacksJSON,
		Status:                string(item.Status),
		ConsumedTurnID:        item.ConsumedTurnID,
		CreatedAt:             item.CreatedAt.UTC().UnixNano(),
		UpdatedAt:             item.UpdatedAt.UTC().UnixNano(),
	}
	if err := b.w.WithContext(ctx).Create(&row).Error; err != nil {
		return domain.ThreadInboxItem{}, b.store.classifyErr(err)
	}
	return mapThreadInbox(row)
}

func (b *repoBundle) ListQueuedThreadInbox(ctx context.Context, scope domain.AuthScope, threadID string, limit int) ([]domain.ThreadInboxItem, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	var rows []threadInboxRow
	if err := b.r.WithContext(ctx).
		Where("tenant_id = ? AND thread_id = ? AND status = ?", scope.TenantID, threadID, string(domain.ThreadInboxStatusQueued)).
		Order("created_at ASC, id ASC").
		Limit(normalizeLimit(limit)).
		Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.ThreadInboxItem, 0, len(rows))
	for _, row := range rows {
		item, mapErr := mapThreadInbox(row)
		if mapErr != nil {
			return nil, mapErr
		}
		out = append(out, item)
	}
	return out, nil
}

func (b *repoBundle) ConsumeThreadInboxItems(ctx context.Context, scope domain.AuthScope, ids []string, consumedTurnID string, updatedAt time.Time) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	return b.store.classifyErr(b.w.WithContext(ctx).Model(&threadInboxRow{}).
		Where("tenant_id = ? AND id IN ? AND status = ?", scope.TenantID, ids, string(domain.ThreadInboxStatusQueued)).
		Updates(map[string]any{
			"status":           string(domain.ThreadInboxStatusConsumed),
			"consumed_turn_id": consumedTurnID,
			"updated_at":       updatedAt.UTC().UnixNano(),
		}).Error)
}

func (b *repoBundle) CancelThreadInboxItems(ctx context.Context, scope domain.AuthScope, threadID string, ids []string, updatedAt time.Time) (int64, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return 0, err
	}
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	q := b.w.WithContext(ctx).Model(&threadInboxRow{}).
		Where("tenant_id = ? AND thread_id = ? AND status = ?", scope.TenantID, threadID, string(domain.ThreadInboxStatusQueued))
	if len(ids) > 0 {
		q = q.Where("id IN ?", ids)
	}
	res := q.Updates(map[string]any{
		"status":     string(domain.ThreadInboxStatusCanceled),
		"updated_at": updatedAt.UTC().UnixNano(),
	})
	if res.Error != nil {
		return 0, b.store.classifyErr(res.Error)
	}
	return res.RowsAffected, nil
}

func (b *repoBundle) UpdateThreadStatusLine(ctx context.Context, scope domain.AuthScope, threadID, statusLine string, updatedAt time.Time) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	res := b.w.WithContext(ctx).Model(&threadRow{}).
		Where("tenant_id = ? AND id = ?", scope.TenantID, threadID).
		Updates(map[string]any{
			"status_line": statusLine,
			"updated_at":  updatedAt.UTC().UnixNano(),
		})
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (b *repoBundle) UpdateTurnTriageMeta(ctx context.Context, scope domain.AuthScope, turnID, triageMetaJSON string, updatedAt time.Time) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	res := b.w.WithContext(ctx).Model(&turnRow{}).
		Where("tenant_id = ? AND id = ?", scope.TenantID, turnID).
		Updates(map[string]any{
			"triage_meta_json": triageMetaJSON,
			"updated_at":       updatedAt.UTC().UnixNano(),
		})
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (b *repoBundle) UpdateTurnAttachments(ctx context.Context, scope domain.AuthScope, turnID string, attachments []domain.InputAttachment, updatedAt time.Time) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	res := b.w.WithContext(ctx).Model(&turnRow{}).
		Where("tenant_id = ? AND id = ?", scope.TenantID, turnID).
		Updates(map[string]any{
			"attachments_json": domain.MarshalAttachmentsJSON(attachments),
			"updated_at":       updatedAt.UTC().UnixNano(),
		})
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (b *repoBundle) CreateDisambiguation(ctx context.Context, scope domain.AuthScope, d domain.FrontDeskDisambiguation) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	if d.ID == "" {
		d.ID = domain.NewID()
	}
	if d.MainThreadID == "" || d.OriginalPrompt == "" {
		return fmt.Errorf("disambiguation requires main_thread_id and original_prompt: %w", domain.ErrInvalidInput)
	}
	if d.Status == "" {
		d.Status = domain.DisambiguationStatusOpen
	}
	now := time.Now().UTC()
	if d.CreatedAt.IsZero() {
		d.CreatedAt = now
	}
	if d.UpdatedAt.IsZero() {
		d.UpdatedAt = d.CreatedAt
	}
	opts := d.Options
	if opts == nil {
		opts = []domain.TriageDisambiguationOption{}
	}
	optsJSON, err := marshalJSONString(opts)
	if err != nil {
		return fmt.Errorf("sqlite.create_disambiguation.options: %w", err)
	}
	traceJSON := ""
	if d.Trace != nil {
		traceJSON, err = marshalJSONString(d.Trace)
		if err != nil {
			return fmt.Errorf("sqlite.create_disambiguation.trace: %w", err)
		}
	}
	row := frontDeskDisambiguationRow{
		ID:               d.ID,
		TenantID:         scope.TenantID,
		MainThreadID:     d.MainThreadID,
		TurnID:           d.TurnID,
		OriginalPrompt:   d.OriginalPrompt,
		AttachmentsJSON:  domain.MarshalAttachmentsJSON(d.Attachments),
		OptionsJSON:      optsJSON,
		TraceJSON:        traceJSON,
		Status:           string(d.Status),
		ResolvedThreadID: d.ResolvedThreadID,
		CreatedAt:        d.CreatedAt.UTC().UnixNano(),
		UpdatedAt:        d.UpdatedAt.UTC().UnixNano(),
	}
	return b.store.classifyErr(b.w.WithContext(ctx).Create(&row).Error)
}

func (b *repoBundle) GetDisambiguation(ctx context.Context, scope domain.AuthScope, id string) (domain.FrontDeskDisambiguation, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return domain.FrontDeskDisambiguation{}, err
	}
	var row frontDeskDisambiguationRow
	if err := b.r.WithContext(ctx).Where("tenant_id = ? AND id = ?", scope.TenantID, id).First(&row).Error; err != nil {
		return domain.FrontDeskDisambiguation{}, b.store.classifyErr(err)
	}
	return mapDisambiguation(row)
}

func (b *repoBundle) ListOpenDisambiguations(ctx context.Context, scope domain.AuthScope, mainThreadID string) ([]domain.FrontDeskDisambiguation, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	var rows []frontDeskDisambiguationRow
	if err := b.r.WithContext(ctx).
		Where("tenant_id = ? AND main_thread_id = ? AND status = ?", scope.TenantID, mainThreadID, string(domain.DisambiguationStatusOpen)).
		Order("created_at DESC").
		Limit(20).
		Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.FrontDeskDisambiguation, 0, len(rows))
	for _, r := range rows {
		item, mapErr := mapDisambiguation(r)
		if mapErr != nil {
			return nil, mapErr
		}
		out = append(out, item)
	}
	return out, nil
}

func (b *repoBundle) ResolveDisambiguation(ctx context.Context, scope domain.AuthScope, id string, status domain.DisambiguationStatus, resolvedThreadID string, updatedAt time.Time) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	res := b.w.WithContext(ctx).Model(&frontDeskDisambiguationRow{}).
		Where("tenant_id = ? AND id = ? AND status = ?", scope.TenantID, id, string(domain.DisambiguationStatusOpen)).
		Updates(map[string]any{
			"status":             string(status),
			"resolved_thread_id": resolvedThreadID,
			"updated_at":         updatedAt.UTC().UnixNano(),
		})
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return domain.ErrConflict
	}
	return nil
}

func (b *repoBundle) UpsertChannelBinding(ctx context.Context, scope domain.AuthScope, binding domain.ChannelBinding) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	prefsJSON, err := marshalJSONString(binding.Prefs)
	if err != nil {
		return fmt.Errorf("sqlite.upsert_channel_binding.marshal: %w", err)
	}
	updatedAt := binding.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	row := channelBindingRow{
		TenantID:       scope.TenantID,
		Channel:        binding.Channel,
		SessionKey:     binding.SessionKey,
		ChatID:         binding.ChatID,
		ThreadKey:      binding.ThreadKey,
		ChatType:       binding.ChatType,
		ActiveThreadID: binding.ActiveThreadID,
		MaskIDOverride: strings.TrimSpace(binding.MaskIDOverride),
		PrefsJSON:      prefsJSON,
		UpdatedAt:      updatedAt.UTC().UnixNano(),
	}
	return b.store.classifyErr(b.w.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "tenant_id"}, {Name: "channel"}, {Name: "session_key"}},
		DoUpdates: clause.AssignmentColumns([]string{"chat_id", "thread_key", "chat_type", "active_thread_id", "mask_id_override", "prefs_json", "updated_at"}),
	}).Create(&row).Error)
}

func (b *repoBundle) GetChannelBinding(ctx context.Context, scope domain.AuthScope, channel, sessionKey string) (domain.ChannelBinding, bool, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return domain.ChannelBinding{}, false, err
	}
	var row channelBindingRow
	err = b.r.WithContext(ctx).
		Where("tenant_id = ? AND channel = ? AND session_key = ?", scope.TenantID, channel, sessionKey).
		First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return domain.ChannelBinding{}, false, nil
		}
		return domain.ChannelBinding{}, false, b.store.classifyErr(err)
	}
	out, mapErr := mapChannelBinding(row)
	return out, mapErr == nil, mapErr
}

func (b *repoBundle) ListChannelBindingsByThread(ctx context.Context, scope domain.AuthScope, threadID string) ([]domain.ChannelBinding, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	var rows []channelBindingRow
	if err := b.r.WithContext(ctx).
		Where("tenant_id = ? AND active_thread_id = ?", scope.TenantID, threadID).
		Order("updated_at DESC").
		Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.ChannelBinding, 0, len(rows))
	for _, row := range rows {
		item, err := mapChannelBinding(row)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, nil
}

func (b *repoBundle) ListChannelBindingsByChannel(ctx context.Context, scope domain.AuthScope, channel string) ([]domain.ChannelBinding, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	var rows []channelBindingRow
	if err := b.r.WithContext(ctx).
		Where("tenant_id = ? AND channel = ?", scope.TenantID, channel).
		Order("updated_at DESC").
		Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.ChannelBinding, 0, len(rows))
	for _, row := range rows {
		item, err := mapChannelBinding(row)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, nil
}

func (b *repoBundle) DeleteChannelBinding(ctx context.Context, scope domain.AuthScope, channel, sessionKey string) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	return b.store.classifyErr(b.w.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("tenant_id = ? AND channel = ? AND session_key = ?", scope.TenantID, channel, sessionKey).
			Delete(&channelBindingThreadRow{}).Error; err != nil {
			return err
		}
		return tx.Where("tenant_id = ? AND channel = ? AND session_key = ?", scope.TenantID, channel, sessionKey).
			Delete(&channelBindingRow{}).Error
	}))
}

func (b *repoBundle) UpsertChannelBindingThread(ctx context.Context, scope domain.AuthScope, member domain.ChannelBindingThread) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	channel := strings.TrimSpace(member.Channel)
	sessionKey := strings.TrimSpace(member.SessionKey)
	threadID := strings.TrimSpace(member.ThreadID)
	if channel == "" || sessionKey == "" || threadID == "" {
		return fmt.Errorf("channel_binding_thread requires channel, session_key, and thread_id: %w", domain.ErrInvalidInput)
	}
	role := member.Role
	if role != domain.ChannelBindingThreadDefault && role != domain.ChannelBindingThreadCandidate {
		role = domain.ChannelBindingThreadCandidate
	}
	now := time.Now().UTC()
	lastRouted := member.LastRoutedAt
	if lastRouted.IsZero() {
		lastRouted = now
	}
	createdAt := member.CreatedAt
	if createdAt.IsZero() {
		createdAt = lastRouted
	}
	ownerUserID := strings.TrimSpace(member.OwnerUserID)
	if ownerUserID == "" {
		ownerUserID = scope.UserID
	}
	autoCreated := 0
	if member.AutoCreated {
		autoCreated = 1
	}
	return b.store.classifyErr(b.w.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if role == domain.ChannelBindingThreadDefault {
			if err := tx.Model(&channelBindingThreadRow{}).
				Where("tenant_id = ? AND channel = ? AND session_key = ? AND thread_id <> ? AND role = ?",
					scope.TenantID, channel, sessionKey, threadID, string(domain.ChannelBindingThreadDefault)).
				Updates(map[string]any{"role": string(domain.ChannelBindingThreadCandidate)}).Error; err != nil {
				return err
			}
		}
		return tx.Exec(
			`INSERT INTO channel_binding_threads(tenant_id, owner_user_id, channel, session_key, thread_id, role, auto_created, last_routed_at, created_at)
			 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)
			 ON CONFLICT(tenant_id, channel, session_key, thread_id) DO UPDATE SET
			   owner_user_id = CASE WHEN channel_binding_threads.owner_user_id = '' THEN excluded.owner_user_id ELSE channel_binding_threads.owner_user_id END,
			   role = CASE WHEN channel_binding_threads.role = 'default' OR excluded.role = 'default' THEN 'default' ELSE excluded.role END,
			   auto_created = CASE WHEN channel_binding_threads.auto_created = 1 OR excluded.auto_created = 1 THEN 1 ELSE 0 END,
			   last_routed_at = CASE WHEN excluded.last_routed_at > channel_binding_threads.last_routed_at THEN excluded.last_routed_at ELSE channel_binding_threads.last_routed_at END`,
			scope.TenantID, ownerUserID, channel, sessionKey, threadID, string(role), autoCreated, lastRouted.UTC().UnixNano(), createdAt.UTC().UnixNano(),
		).Error
	}))
}

func (b *repoBundle) ListChannelBindingThreads(ctx context.Context, scope domain.AuthScope, channel, sessionKey string, limit int) ([]domain.ChannelBindingThread, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 64 {
		limit = 32
	}
	var rows []channelBindingThreadRow
	if err := b.r.WithContext(ctx).Raw(`
		SELECT cbt.tenant_id, cbt.owner_user_id, cbt.channel, cbt.session_key, cbt.thread_id, cbt.role, cbt.auto_created, cbt.last_routed_at, cbt.created_at
		FROM channel_binding_threads cbt
		JOIN threads t ON t.tenant_id = cbt.tenant_id AND t.id = cbt.thread_id
		WHERE cbt.tenant_id = ? AND t.owner_user_id = ? AND cbt.channel = ? AND cbt.session_key = ?
		ORDER BY CASE WHEN cbt.role = 'default' THEN 0 ELSE 1 END ASC,
		         CASE WHEN t.state = 'open' THEN 0 ELSE 1 END ASC,
		         cbt.last_routed_at DESC
		LIMIT ?`,
		scope.TenantID, scope.UserID, strings.TrimSpace(channel), strings.TrimSpace(sessionKey), limit,
	).Scan(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.ChannelBindingThread, 0, len(rows))
	for _, r := range rows {
		out = append(out, domain.ChannelBindingThread{
			TenantID:     r.TenantID,
			OwnerUserID:  r.OwnerUserID,
			Channel:      r.Channel,
			SessionKey:   r.SessionKey,
			ThreadID:     r.ThreadID,
			Role:         domain.ChannelBindingThreadRole(r.Role),
			AutoCreated:  r.AutoCreated != 0,
			LastRoutedAt: time.Unix(0, r.LastRoutedAt).UTC(),
			CreatedAt:    time.Unix(0, r.CreatedAt).UTC(),
		})
	}
	return out, nil
}

func (b *repoBundle) ListSingleTurnIdleChannelCandidates(ctx context.Context, scope domain.AuthScope, cutoff time.Time, limit int) ([]string, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	cutNS := cutoff.UTC().UnixNano()
	var ids []string
	err = b.r.WithContext(ctx).Raw(`
		SELECT DISTINCT cbt.thread_id
		FROM channel_binding_threads cbt
		JOIN threads t ON t.id = cbt.thread_id AND t.tenant_id = cbt.tenant_id
		WHERE cbt.tenant_id = ?
		  AND t.owner_user_id = ?
		  AND cbt.role = 'candidate'
		  AND cbt.auto_created = 1
		  AND t.state = 'open'
		  AND t.kind = 'topic'
		  AND cbt.last_routed_at < ?
		  AND t.updated_at < ?
		  AND NOT EXISTS (SELECT 1 FROM matters m WHERE m.tenant_id = t.tenant_id AND m.thread_id = t.id)
		  AND NOT EXISTS (SELECT 1 FROM matters cm WHERE cm.tenant_id = t.tenant_id AND cm.origin_thread_id = t.id AND cm.state NOT IN ('done','canceled'))
		  AND NOT EXISTS (SELECT 1 FROM runs r WHERE r.tenant_id = t.tenant_id AND r.thread_id = t.id AND r.state IN ('queued','dispatching','running','awaiting_approval','cancelling'))
		  AND NOT EXISTS (SELECT 1 FROM thread_inbox ti WHERE ti.tenant_id = t.tenant_id AND ti.thread_id = t.id AND ti.status = 'queued')
		  AND NOT EXISTS (SELECT 1 FROM gates g WHERE g.tenant_id = t.tenant_id AND g.thread_id = t.id AND g.state IN ('open','resolving'))
		  AND NOT EXISTS (SELECT 1 FROM timers tm WHERE tm.tenant_id = t.tenant_id AND tm.kind = 'thread.wakeup' AND tm.state IN ('scheduled','leased','paused') AND json_valid(tm.payload_json) AND json_extract(tm.payload_json, '$.thread_id') = t.id)
		  AND (SELECT COUNT(*) FROM turns tu WHERE tu.tenant_id = t.tenant_id AND tu.thread_id = t.id AND tu.origin <> 'system') <= 1
		ORDER BY t.updated_at ASC
		LIMIT ?`,
		scope.TenantID, scope.UserID, cutNS, cutNS, limit,
	).Scan(&ids).Error
	if err != nil {
		return nil, b.store.classifyErr(err)
	}
	return ids, nil
}

func (b *repoBundle) ClaimChannelMessageRef(ctx context.Context, scope domain.AuthScope, ref domain.ChannelMessageRef) (domain.ChannelMessageRef, bool, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return domain.ChannelMessageRef{}, false, err
	}
	if ref.Channel == "" || ref.ExternalMessageID == "" || ref.ThreadID == "" {
		return domain.ChannelMessageRef{}, false, fmt.Errorf("channel_message_ref requires channel, external_message_id, and thread_id: %w", domain.ErrInvalidInput)
	}
	createdAt := ref.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	row := channelMessageRefRow{
		TenantID:          scope.TenantID,
		Channel:           ref.Channel,
		ExternalMessageID: ref.ExternalMessageID,
		ThreadID:          ref.ThreadID,
		TurnID:            ref.TurnID,
		CreatedAt:         createdAt.UTC().UnixNano(),
	}
	res := b.w.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "tenant_id"}, {Name: "channel"}, {Name: "external_message_id"}},
		DoNothing: true,
	}).Create(&row)
	if res.Error != nil {
		return domain.ChannelMessageRef{}, false, b.store.classifyErr(res.Error)
	}
	if res.RowsAffected > 0 {
		ref.TenantID = scope.TenantID
		ref.CreatedAt = createdAt.UTC()
		return ref, true, nil
	}
	var existing channelMessageRefRow
	if err := b.w.WithContext(ctx).
		Where("tenant_id = ? AND channel = ? AND external_message_id = ?", scope.TenantID, ref.Channel, ref.ExternalMessageID).
		First(&existing).Error; err != nil {
		return domain.ChannelMessageRef{}, false, b.store.classifyErr(err)
	}
	return domain.ChannelMessageRef{
		TenantID:          existing.TenantID,
		Channel:           existing.Channel,
		ExternalMessageID: existing.ExternalMessageID,
		ThreadID:          existing.ThreadID,
		TurnID:            existing.TurnID,
		CreatedAt:         time.Unix(0, existing.CreatedAt).UTC(),
	}, false, nil
}

func (b *repoBundle) RecordChannelMessageRef(ctx context.Context, scope domain.AuthScope, ref domain.ChannelMessageRef) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	if ref.Channel == "" || ref.ExternalMessageID == "" || ref.ThreadID == "" {
		return fmt.Errorf("channel_message_ref requires channel, external_message_id, and thread_id: %w", domain.ErrInvalidInput)
	}
	createdAt := ref.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	// First writer owns the canonical ref; a subsequent write only backfills an empty turn_id (e.g. inbox drain).
	return b.store.classifyErr(b.w.WithContext(ctx).Exec(
		`INSERT INTO channel_message_refs(tenant_id, channel, external_message_id, thread_id, turn_id, created_at)
		 VALUES(?, ?, ?, ?, ?, ?)
		 ON CONFLICT(tenant_id, channel, external_message_id) DO UPDATE SET
		   turn_id = CASE WHEN channel_message_refs.turn_id = '' AND excluded.turn_id <> '' THEN excluded.turn_id ELSE channel_message_refs.turn_id END`,
		scope.TenantID, ref.Channel, ref.ExternalMessageID, ref.ThreadID, ref.TurnID, createdAt.UTC().UnixNano(),
	).Error)
}

func (b *repoBundle) LookupChannelMessageRef(ctx context.Context, scope domain.AuthScope, channel, externalMessageID string) (domain.ChannelMessageRef, bool, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return domain.ChannelMessageRef{}, false, err
	}
	if channel == "" || externalMessageID == "" {
		return domain.ChannelMessageRef{}, false, nil
	}
	var row channelMessageRefRow
	err = b.r.WithContext(ctx).
		Where("tenant_id = ? AND channel = ? AND external_message_id = ?", scope.TenantID, channel, externalMessageID).
		First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return domain.ChannelMessageRef{}, false, nil
		}
		return domain.ChannelMessageRef{}, false, b.store.classifyErr(err)
	}
	return domain.ChannelMessageRef{
		TenantID:          row.TenantID,
		Channel:           row.Channel,
		ExternalMessageID: row.ExternalMessageID,
		ThreadID:          row.ThreadID,
		TurnID:            row.TurnID,
		CreatedAt:         time.Unix(0, row.CreatedAt).UTC(),
	}, true, nil
}

func (b *repoBundle) PruneChannelMessageRefs(ctx context.Context, olderThan time.Time) (int64, error) {
	res := b.w.WithContext(ctx).
		Where("created_at < ?", olderThan.UTC().UnixNano()).
		Delete(&channelMessageRefRow{})
	if res.Error != nil {
		return 0, b.store.classifyErr(res.Error)
	}
	return res.RowsAffected, nil
}

func (b *repoBundle) UpsertChannelLiveCard(ctx context.Context, scope domain.AuthScope, card domain.ChannelLiveCard) (domain.ChannelLiveCard, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return domain.ChannelLiveCard{}, err
	}
	card.Channel = strings.TrimSpace(card.Channel)
	card.SessionKey = strings.TrimSpace(card.SessionKey)
	if card.Channel == "" || card.SessionKey == "" {
		return domain.ChannelLiveCard{}, fmt.Errorf("channel_live_card requires channel and session_key: %w", domain.ErrInvalidInput)
	}
	switch card.SubjectKind {
	case domain.LiveCardSubjectTurn:
		if strings.TrimSpace(card.TurnID) == "" {
			return domain.ChannelLiveCard{}, fmt.Errorf("turn live card requires turn_id: %w", domain.ErrInvalidInput)
		}
	case domain.LiveCardSubjectMatter:
		if strings.TrimSpace(card.MatterID) == "" {
			return domain.ChannelLiveCard{}, fmt.Errorf("matter live card requires matter_id: %w", domain.ErrInvalidInput)
		}
	default:
		return domain.ChannelLiveCard{}, fmt.Errorf("invalid live card subject_kind %q: %w", card.SubjectKind, domain.ErrInvalidInput)
	}
	if card.ID == "" {
		card.ID = domain.NewID()
	}
	owner := card.OwnerUserID
	if owner == "" {
		owner = scope.UserID
	}
	now := time.Now().UTC()
	if card.StartedAt.IsZero() {
		card.StartedAt = now
	}
	if card.UpdatedAt.IsZero() {
		card.UpdatedAt = now
	}
	renderJSON := strings.TrimSpace(card.RenderStateJSON)
	if renderJSON == "" {
		renderJSON = "{}"
	}

	var saved domain.ChannelLiveCard
	runUpsertTx := func() error {
		return b.w.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			// Verify referenced entities belong to scope.UserID when present (prevents cross-user access).
			if card.MatterID != "" {
				var mOwner string
				mErr := tx.Model(&matterRow{}).Select("owner_user_id").
					Where("tenant_id = ? AND id = ?", scope.TenantID, card.MatterID).
					Take(&mOwner).Error
				if mErr == nil && mOwner != scope.UserID {
					return domain.ErrForbidden
				}
				if mErr != nil && !errors.Is(mErr, gorm.ErrRecordNotFound) {
					return b.store.classifyErr(mErr)
				}
			}
			if card.ThreadID != "" {
				var thOwner string
				thErr := tx.Model(&threadRow{}).Select("owner_user_id").
					Where("tenant_id = ? AND id = ?", scope.TenantID, card.ThreadID).
					Take(&thOwner).Error
				if thErr == nil && thOwner != scope.UserID {
					return domain.ErrForbidden
				}
				if thErr != nil && !errors.Is(thErr, gorm.ErrRecordNotFound) {
					return b.store.classifyErr(thErr)
				}
			}
			if card.TurnID != "" {
				var turnOwner string
				tErr := tx.Model(&turnRow{}).Select("threads.owner_user_id").
					Joins("JOIN threads ON threads.id = turns.thread_id AND threads.tenant_id = turns.tenant_id").
					Where("turns.tenant_id = ? AND turns.id = ?", scope.TenantID, card.TurnID).
					Take(&turnOwner).Error
				if tErr == nil && turnOwner != scope.UserID {
					return domain.ErrForbidden
				}
				if tErr != nil && !errors.Is(tErr, gorm.ErrRecordNotFound) {
					return b.store.classifyErr(tErr)
				}
			}

			var existing channelLiveCardRow
			findErr := tx.
				Where("tenant_id = ? AND channel = ? AND subject_kind = ? AND turn_id = ? AND matter_id = ? AND settled_at IS NULL",
					scope.TenantID, card.Channel, string(card.SubjectKind), card.TurnID, card.MatterID).
				First(&existing).Error
			if findErr == nil {
				if existing.OwnerUserID != scope.UserID {
					return domain.ErrForbidden
				}
				nextRender := existing.RenderStateJSON
				if renderJSON != "{}" || strings.TrimSpace(nextRender) == "" {
					nextRender = renderJSON
				}
				nextVer := max(existing.LastRenderedVersion, card.LastRenderedVersion)
				updates := map[string]any{
					"session_key":           card.SessionKey,
					"chat_id":               card.ChatID,
					"thread_key":            card.ThreadKey,
					"chat_type":             card.ChatType,
					"thread_id":             card.ThreadID,
					"origin_message_id":     card.OriginMessageID,
					"current_run_id":        card.CurrentRunID,
					"show_process":          boolToInt(card.ShowProcess),
					"title":                 card.Title,
					"node_id":               card.NodeID,
					"harness":               card.Harness,
					"model":                 card.Model,
					"web_url":               card.WebURL,
					"render_state_json":     nextRender,
					"last_rendered_version": nextVer,
					"updated_at":            card.UpdatedAt.UTC().UnixNano(),
				}
				if err := tx.Model(&channelLiveCardRow{}).
					Where("tenant_id = ? AND id = ?", scope.TenantID, existing.ID).
					Updates(updates).Error; err != nil {
					return b.store.classifyErr(err)
				}
				var refreshed channelLiveCardRow
				if err := tx.Where("tenant_id = ? AND id = ?", scope.TenantID, existing.ID).First(&refreshed).Error; err != nil {
					return b.store.classifyErr(err)
				}
				saved = mapChannelLiveCard(refreshed)
				return nil
			}
			if !errors.Is(findErr, gorm.ErrRecordNotFound) {
				return b.store.classifyErr(findErr)
			}
			row := channelLiveCardRow{
				ID:                  card.ID,
				TenantID:            scope.TenantID,
				OwnerUserID:         owner,
				Channel:             card.Channel,
				SessionKey:          card.SessionKey,
				ChatID:              card.ChatID,
				ThreadKey:           card.ThreadKey,
				ChatType:            card.ChatType,
				SubjectKind:         string(card.SubjectKind),
				ThreadID:            card.ThreadID,
				TurnID:              card.TurnID,
				MatterID:            card.MatterID,
				OriginMessageID:     card.OriginMessageID,
				CurrentRunID:        card.CurrentRunID,
				ShowProcess:         boolToInt(card.ShowProcess),
				Title:               card.Title,
				NodeID:              card.NodeID,
				Harness:             card.Harness,
				Model:               card.Model,
				WebURL:              card.WebURL,
				RenderStateJSON:     renderJSON,
				LastRenderedVersion: card.LastRenderedVersion,
				StartedAt:           card.StartedAt.UTC().UnixNano(),
				SettledAt:           int64PtrFromTime(card.SettledAt),
				UpdatedAt:           card.UpdatedAt.UTC().UnixNano(),
			}
			if err := tx.Create(&row).Error; err != nil {
				return b.store.classifyErr(err)
			}
			saved = mapChannelLiveCard(row)
			return nil
		})
	}
	// Retry once in a fresh transaction on unique-index conflict (works identically on SQLite and PostgreSQL, Opus P2-E).
	txErr := runUpsertTx()
	if errors.Is(txErr, domain.ErrConflict) {
		txErr = runUpsertTx()
	}
	if txErr != nil {
		return domain.ChannelLiveCard{}, txErr
	}
	return saved, nil
}

func (b *repoBundle) GetChannelLiveCard(ctx context.Context, scope domain.AuthScope, id string) (domain.ChannelLiveCard, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return domain.ChannelLiveCard{}, err
	}
	var row channelLiveCardRow
	if err := b.r.WithContext(ctx).Where("tenant_id = ? AND id = ?", scope.TenantID, id).First(&row).Error; err != nil {
		return domain.ChannelLiveCard{}, b.store.classifyErr(err)
	}
	if row.OwnerUserID != scope.UserID {
		return domain.ChannelLiveCard{}, domain.ErrForbidden
	}
	return mapChannelLiveCard(row), nil
}

func (b *repoBundle) UpdateChannelLiveCard(ctx context.Context, scope domain.AuthScope, id string, patch domain.ChannelLiveCardPatch, now time.Time) (domain.ChannelLiveCard, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return domain.ChannelLiveCard{}, err
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	var existing channelLiveCardRow
	if err := b.w.WithContext(ctx).Where("tenant_id = ? AND id = ?", scope.TenantID, id).First(&existing).Error; err != nil {
		return domain.ChannelLiveCard{}, b.store.classifyErr(err)
	}
	if existing.OwnerUserID != scope.UserID {
		return domain.ChannelLiveCard{}, domain.ErrForbidden
	}
	updates := map[string]any{
		"updated_at": now.UTC().UnixNano(),
	}
	if patch.CurrentRunID != nil {
		updates["current_run_id"] = *patch.CurrentRunID
	}
	if patch.NodeID != nil {
		updates["node_id"] = *patch.NodeID
	}
	if patch.Harness != nil {
		updates["harness"] = *patch.Harness
	}
	if patch.Model != nil {
		updates["model"] = *patch.Model
	}
	if patch.RenderStateJSON != nil {
		updates["render_state_json"] = *patch.RenderStateJSON
	}
	if patch.LastRenderedVersion != nil {
		updates["last_rendered_version"] = *patch.LastRenderedVersion
	}
	if patch.SettledAt != nil {
		ts := patch.SettledAt.UTC().UnixNano()
		updates["settled_at"] = ts
	}
	if err := b.w.WithContext(ctx).Model(&channelLiveCardRow{}).
		Where("tenant_id = ? AND id = ?", scope.TenantID, id).
		Updates(updates).Error; err != nil {
		return domain.ChannelLiveCard{}, b.store.classifyErr(err)
	}
	return b.GetChannelLiveCard(ctx, scope, id)
}

func (b *repoBundle) ListActiveChannelLiveCards(ctx context.Context, scope domain.AuthScope, channel string) ([]domain.ChannelLiveCard, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	q := b.r.WithContext(ctx).Model(&channelLiveCardRow{}).
		Where("tenant_id = ? AND owner_user_id = ? AND settled_at IS NULL", scope.TenantID, scope.UserID)
	if clean := strings.TrimSpace(channel); clean != "" {
		q = q.Where("channel = ?", clean)
	}
	var rows []channelLiveCardRow
	if err := q.Order("started_at ASC").Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.ChannelLiveCard, 0, len(rows))
	for _, r := range rows {
		out = append(out, mapChannelLiveCard(r))
	}
	return out, nil
}

func (b *repoBundle) PruneSettledChannelLiveCards(ctx context.Context, olderThan time.Time) (int64, error) {
	res := b.w.WithContext(ctx).
		Where("settled_at IS NOT NULL AND settled_at < ?", olderThan.UTC().UnixNano()).
		Delete(&channelLiveCardRow{})
	if res.Error != nil {
		return 0, b.store.classifyErr(res.Error)
	}
	return res.RowsAffected, nil
}

func mapChannelLiveCard(row channelLiveCardRow) domain.ChannelLiveCard {
	return domain.ChannelLiveCard{
		ID:                  row.ID,
		TenantID:            row.TenantID,
		OwnerUserID:         row.OwnerUserID,
		Channel:             row.Channel,
		SessionKey:          row.SessionKey,
		ChatID:              row.ChatID,
		ThreadKey:           row.ThreadKey,
		ChatType:            row.ChatType,
		SubjectKind:         domain.LiveCardSubjectKind(row.SubjectKind),
		ThreadID:            row.ThreadID,
		TurnID:              row.TurnID,
		MatterID:            row.MatterID,
		OriginMessageID:     row.OriginMessageID,
		CurrentRunID:        row.CurrentRunID,
		ShowProcess:         row.ShowProcess != 0,
		Title:               row.Title,
		NodeID:              row.NodeID,
		Harness:             row.Harness,
		Model:               row.Model,
		WebURL:              row.WebURL,
		RenderStateJSON:     row.RenderStateJSON,
		LastRenderedVersion: row.LastRenderedVersion,
		StartedAt:           time.Unix(0, row.StartedAt).UTC(),
		SettledAt:           timePtrFromInt64Ptr(row.SettledAt),
		UpdatedAt:           time.Unix(0, row.UpdatedAt).UTC(),
	}
}

func mapThread(row threadRow) domain.Thread {
	var repoIDs []string
	if err := unmarshalJSONString(row.RepoIDsJSON, &repoIDs); err != nil {
		repoIDs = nil
	}
	return domain.Thread{
		Topic:         row.Topic,
		ID:            row.ID,
		TenantID:      row.TenantID,
		SpaceID:       row.SpaceID,
		ProjectID:     row.ProjectID,
		RepoIDs:       repoIDs,
		OwnerUserID:   row.OwnerUserID,
		Kind:          domain.ThreadKind(row.Kind),
		State:         domain.ThreadState(row.State),
		Title:         row.Title,
		TitleLocked:   row.TitleLocked != 0,
		StatusLine:    row.StatusLine,
		OriginMaskID:  row.OriginMaskID,
		SourceChannel: row.SourceChannel,
		SourceActor:   row.SourceActor,
		WorktreeScope: row.WorktreeScope,
		LastTurnAt:    timePtrFromInt64Ptr(row.LastTurnAt),
		CreatedAt:     time.Unix(0, row.CreatedAt).UTC(),
		UpdatedAt:     time.Unix(0, row.UpdatedAt).UTC(),
	}
}

func mapTurn(row turnRow) domain.Turn {
	return domain.Turn{
		ID:              row.ID,
		TenantID:        row.TenantID,
		ThreadID:        row.ThreadID,
		Seq:             row.Seq,
		SourceChannel:   row.SourceChannel,
		SourceActor:     row.SourceActor,
		SourceActorID:   row.SourceActorID,
		SourceMessageID: row.SourceMessageID,
		Origin:          row.Origin,
		SenderTrust:     domain.SenderTrust(row.SenderTrust),
		Audience:        domain.Audience(row.Audience),
		UserText:        row.UserText,
		Quoted:          domain.UnmarshalQuotedJSON(row.QuotedJSON),
		Attachments:     domain.UnmarshalAttachmentsJSON(row.AttachmentsJSON),
		AssistantText:   row.AssistantText,
		ActiveRunID:     row.ActiveRunID,
		Status:          domain.TurnStatus(row.Status),
		ShowProcess:     boolPtrFromIntPtr(row.ShowProcess),
		TriageMetaJSON:  row.TriageMetaJSON,
		CreatedAt:       time.Unix(0, row.CreatedAt).UTC(),
		CompletedAt:     timePtrFromInt64Ptr(row.CompletedAt),
		UpdatedAt:       time.Unix(0, row.UpdatedAt).UTC(),
	}
}

func mapChannelBinding(row channelBindingRow) (domain.ChannelBinding, error) {
	var prefs domain.ChannelBindingPrefs
	if err := unmarshalJSONString(row.PrefsJSON, &prefs); err != nil {
		return domain.ChannelBinding{}, fmt.Errorf("sqlite.map_channel_binding.prefs: %w", err)
	}
	return domain.ChannelBinding{
		TenantID:       row.TenantID,
		Channel:        row.Channel,
		SessionKey:     row.SessionKey,
		ChatID:         row.ChatID,
		ThreadKey:      row.ThreadKey,
		ChatType:       row.ChatType,
		ActiveThreadID: row.ActiveThreadID,
		MaskIDOverride: row.MaskIDOverride,
		Prefs:          prefs,
		UpdatedAt:      time.Unix(0, row.UpdatedAt).UTC(),
	}, nil
}

func mapThreadInbox(row threadInboxRow) (domain.ThreadInboxItem, error) {
	var selector domain.NodeSelector
	if err := unmarshalJSONString(row.SelectorJSON, &selector); err != nil {
		return domain.ThreadInboxItem{}, fmt.Errorf("sqlite.map_thread_inbox.selector: %w", err)
	}
	var fallbacks []string
	if err := unmarshalJSONString(row.FallbackHarnessesJSON, &fallbacks); err != nil {
		return domain.ThreadInboxItem{}, fmt.Errorf("sqlite.map_thread_inbox.fallbacks: %w", err)
	}
	return domain.ThreadInboxItem{
		ID:                row.ID,
		TenantID:          row.TenantID,
		ThreadID:          row.ThreadID,
		SourceChannel:     row.SourceChannel,
		SourceActor:       row.SourceActor,
		SourceActorID:     row.SourceActorID,
		SourceMessageID:   row.SourceMessageID,
		Origin:            row.Origin,
		SenderTrust:       domain.SenderTrust(row.SenderTrust),
		Audience:          domain.Audience(row.Audience),
		Prompt:            row.Prompt,
		Quoted:            domain.UnmarshalQuotedJSON(row.QuotedJSON),
		Attachments:       domain.UnmarshalAttachmentsJSON(row.AttachmentsJSON),
		HarnessInstanceID: row.HarnessInstanceID,
		Model:             row.Model,
		ReasoningEffort:   row.ReasoningEffort,
		Workdir:           row.Workdir,
		RepoDir:           row.RepoDir,
		BaseRef:           row.BaseRef,
		ReadOnly:          row.ReadOnly != 0,
		ShowProcess:       boolPtrFromIntPtr(row.ShowProcess),
		PreferredNodeID:   row.PreferredNodeID,
		Selector:          selector,
		FallbackHarnesses: fallbacks,
		Status:            domain.ThreadInboxStatus(row.Status),
		ConsumedTurnID:    row.ConsumedTurnID,
		CreatedAt:         time.Unix(0, row.CreatedAt).UTC(),
		UpdatedAt:         time.Unix(0, row.UpdatedAt).UTC(),
	}, nil
}

func mapDisambiguation(row frontDeskDisambiguationRow) (domain.FrontDeskDisambiguation, error) {
	var opts []domain.TriageDisambiguationOption
	if err := unmarshalJSONString(row.OptionsJSON, &opts); err != nil {
		return domain.FrontDeskDisambiguation{}, fmt.Errorf("sqlite.map_disambiguation.options: %w", err)
	}
	var trace *domain.TriageTrace
	if row.TraceJSON != "" {
		var tr domain.TriageTrace
		if err := unmarshalJSONString(row.TraceJSON, &tr); err == nil {
			trace = &tr
		}
	}
	return domain.FrontDeskDisambiguation{
		ID:               row.ID,
		TenantID:         row.TenantID,
		MainThreadID:     row.MainThreadID,
		TurnID:           row.TurnID,
		OriginalPrompt:   row.OriginalPrompt,
		Attachments:      domain.UnmarshalAttachmentsJSON(row.AttachmentsJSON),
		Options:          opts,
		Trace:            trace,
		Status:           domain.DisambiguationStatus(row.Status),
		ResolvedThreadID: row.ResolvedThreadID,
		CreatedAt:        time.Unix(0, row.CreatedAt).UTC(),
		UpdatedAt:        time.Unix(0, row.UpdatedAt).UTC(),
	}, nil
}

// RoutedReplies projects the exact target, never the latest message of a stream.
func (b *repoBundle) RoutedReplies(ctx context.Context, scope domain.AuthScope, space, main string, ids []string) (map[string]domain.RoutedReply, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	out := make(map[string]domain.RoutedReply, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	var rows []struct{ ID, Status, State, AssistantText, RunID, ThreadID string }
	err = b.r.WithContext(ctx).Raw(`SELECT src.id, dst.status, coalesce(r.state,i.status) AS state, dst.assistant_text, r.id AS run_id,t.id AS thread_id
 FROM turns src
 JOIN threads m ON m.id=src.thread_id AND m.tenant_id=src.tenant_id
 JOIN threads t ON t.id=json_extract(src.triage_meta_json,'$.routed_thread_id')
 AND t.tenant_id=m.tenant_id AND t.owner_user_id=m.owner_user_id AND t.space_id=m.space_id
 LEFT JOIN thread_inbox i ON i.id=json_extract(src.triage_meta_json,'$.routed_inbox_id') AND i.tenant_id=t.tenant_id AND i.thread_id=t.id
 LEFT JOIN turns dst ON dst.id=coalesce(json_extract(src.triage_meta_json,'$.routed_turn_id'),i.consumed_turn_id)
 AND dst.thread_id=t.id AND dst.tenant_id=t.tenant_id
 LEFT JOIN runs r ON r.id=dst.active_run_id AND r.turn_id=dst.id AND r.tenant_id=t.tenant_id
 WHERE m.id=? AND m.kind='main' AND m.tenant_id=? AND m.owner_user_id=? AND m.space_id=?
 AND src.id IN ? AND src.origin='web' AND src.source_channel='web' AND coalesce(src.source_actor,'')='' AND coalesce(m.origin_mask_id,'')='' AND json_valid(src.triage_meta_json) AND coalesce(t.origin_mask_id,'')='' AND t.source_channel IN ('web','frontdesk')
 AND ((dst.source_channel IN ('web','frontdesk') AND dst.origin='web' AND coalesce(dst.source_actor,'')='') OR (dst.id IS NULL AND i.status IN ('queued','canceled') AND i.source_channel='web' AND i.origin='web' AND coalesce(i.source_actor,'')=''))`,
		main, scope.TenantID, scope.UserID, space, ids).Scan(&rows).Error
	if err != nil {
		return nil, b.store.classifyErr(err)
	}
	for _, row := range rows {
		reply := ""
		switch {
		case row.State == "awaiting_approval":
			reply = "等待审批，请进入会话处理。"
		case row.State == "outcome_unknown":
			reply = "执行结果待对账，请勿重复派发。"
		case strings.HasPrefix(row.State, "failed_") || row.State == "canceled" || row.Status == "failed" || row.Status == "canceled":
			reply = row.AssistantText

		case row.Status == "succeeded" && (row.State == "" || row.State == "succeeded"):
			reply = row.AssistantText
			if reply == "" {
				reply = "未收到可核对的答复正文。"
			}

		}
		out[row.ID] = domain.RoutedReply{Text: reply, RunID: row.RunID, ThreadID: row.ThreadID, State: row.State}
	}
	return out, b.goalReceiptRuns(ctx, scope, space, main, ids, out)
}

// LatestCompletedRunID skips front-desk receipts without loading conversation bodies.
func (b *repoBundle) LatestCompletedRunID(ctx context.Context, scope domain.AuthScope, threadID string) (string, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return "", err
	}
	var row turnRow
	err = b.r.WithContext(ctx).Select("active_run_id").Where("tenant_id = ? AND thread_id = ? AND status = ? AND active_run_id <> ''", scope.TenantID, threadID, string(domain.TurnStatusSucceeded)).Order("seq DESC").Limit(1).Find(&row).Error
	if err != nil {
		return "", b.store.classifyErr(err)
	}
	return row.ActiveRunID, nil
}
