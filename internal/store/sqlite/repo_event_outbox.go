package sqlite

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/open-alex/alex/internal/domain"
)

func (b *repoBundle) AppendEvent(ctx context.Context, scope domain.AuthScope, ev domain.Event) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	if ev.ID == "" {
		ev.ID = domain.NewID()
	}
	if ev.SpaceID == "" {
		ev.SpaceID = domain.DefaultSpaceID
	}
	if ev.Visibility == "" {
		ev.Visibility = domain.VisibilityPrivate
	}
	if ev.Admission == "" {
		ev.Admission = domain.EventAdmissionAmbient
	}
	if ev.Identity == "" {
		ev.Identity = domain.IdentitySystem
	}
	payload := "{}"
	if len(ev.PayloadJSON) > 0 {
		payload = string(ev.PayloadJSON)
	}
	occ := ev.OccurredAt
	if occ.IsZero() {
		occ = time.Now().UTC()
	}
	actor := ev.ActorUserID
	if actor == "" {
		actor = scope.UserID
	}
	return b.store.classifyErr(b.w.WithContext(ctx).Create(&eventRow{
		ID:          ev.ID,
		TenantID:    scope.TenantID,
		SpaceID:     ev.SpaceID,
		Visibility:  string(ev.Visibility),
		Admission:   string(ev.Admission),
		Source:      ev.Source,
		Identity:    string(ev.Identity),
		Kind:        ev.Kind,
		ActorUserID: actor,
		ThreadID:    ev.ThreadID,
		MatterID:    ev.MatterID,
		StepID:      ev.StepID,
		RunID:       ev.RunID,
		NodeID:      ev.NodeID,
		GateID:      ev.GateID,
		TraceID:     ev.TraceID,
		DedupKey:    ev.DedupKey,
		Summary:     ev.Summary,
		PayloadJSON: payload,
		OccurredAt:  occ.UTC().UnixNano(),
	}).Error)
}

// sanitizeFTSQuery quotes each whitespace-separated term so punctuation, hyphens, colons,
// and FTS5 boolean operators (OR/NOT/NEAR) in user search queries never raise syntax errors.
func sanitizeFTSQuery(raw string) string {
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return ""
	}
	quoted := make([]string, 0, len(fields))
	for _, f := range fields {
		escaped := strings.ReplaceAll(f, `"`, `""`)
		if escaped != "" {
			quoted = append(quoted, `"`+escaped+`"`)
		}
	}
	return strings.Join(quoted, " ")
}

func (b *repoBundle) QueryEvents(ctx context.Context, scope domain.AuthScope, q domain.EventQuery) ([]domain.Event, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	db := b.r.WithContext(ctx).Table("events e").Select("e.*").Where("e.tenant_id = ?", scope.TenantID)
	if ftsQ := sanitizeFTSQuery(q.SearchText); ftsQ != "" {
		db = db.Joins("JOIN events_fts ON events_fts.event_id = e.id").Where("events_fts.body MATCH ?", ftsQ)
	}
	if q.SpaceID != "" {
		db = db.Where("e.space_id = ?", q.SpaceID)
	}
	if q.ThreadID != "" {
		db = db.Where("e.thread_id = ?", q.ThreadID)
	}
	if q.MatterID != "" {
		db = db.Where("e.matter_id = ?", q.MatterID)
	}
	if q.RunID != "" {
		db = db.Where("e.run_id = ?", q.RunID)
	}
	if q.Visibility != "" {
		db = db.Where("e.visibility = ?", string(q.Visibility))
	}
	if q.MaxVisibility != "" {
		allowed := domain.AllowedVisibilities(q.MaxVisibility)
		if len(allowed) == 0 {
			return make([]domain.Event, 0), nil
		}
		vals := make([]string, len(allowed))
		for i, v := range allowed {
			vals[i] = string(v)
		}
		db = db.Where("e.visibility IN ?", vals)
	}
	var rows []eventRow
	orderClause := "e.occurred_at ASC, e.id ASC"
	if q.LatestFirst {
		orderClause = "e.occurred_at DESC, e.id DESC"
	}
	if err := db.Order(orderClause).Limit(normalizeLimit(q.Limit)).Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	if q.LatestFirst {
		slices.Reverse(rows)
	}
	out := make([]domain.Event, 0, len(rows))
	for _, row := range rows {
		out = append(out, domain.Event{
			ID:          row.ID,
			TenantID:    row.TenantID,
			SpaceID:     row.SpaceID,
			Visibility:  domain.Visibility(row.Visibility),
			Admission:   domain.EventAdmission(row.Admission),
			Source:      row.Source,
			Identity:    domain.IdentityMode(row.Identity),
			Kind:        row.Kind,
			ActorUserID: row.ActorUserID,
			ThreadID:    row.ThreadID,
			MatterID:    row.MatterID,
			StepID:      row.StepID,
			RunID:       row.RunID,
			NodeID:      row.NodeID,
			GateID:      row.GateID,
			TraceID:     row.TraceID,
			DedupKey:    row.DedupKey,
			Summary:     row.Summary,
			PayloadJSON: []byte(row.PayloadJSON),
			OccurredAt:  time.Unix(0, row.OccurredAt).UTC(),
		})
	}
	return out, nil
}

func (b *repoBundle) EnqueueOutbox(ctx context.Context, scope domain.AuthScope, task domain.OutboxTask) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	if task.ID == "" {
		task.ID = domain.NewID()
	}
	if task.IdempotencyKey == "" {
		task.IdempotencyKey = task.ID
	}
	if task.MaxAttempts <= 0 {
		task.MaxAttempts = 5
	}
	now := time.Now().UTC()
	runAt := task.RunAt
	if runAt.IsZero() {
		runAt = now
	}
	payload := "{}"
	if len(task.PayloadJSON) > 0 {
		payload = string(task.PayloadJSON)
	}
	return b.store.classifyErr(b.w.WithContext(ctx).Create(&outboxRow{
		ID:             task.ID,
		TenantID:       scope.TenantID,
		Topic:          task.Topic,
		State:          string(domain.OutboxStateScheduled),
		PayloadJSON:    payload,
		IdempotencyKey: task.IdempotencyKey,
		TraceID:        task.TraceID,
		RunAt:          runAt.UTC().UnixNano(),
		Attempts:       0,
		MaxAttempts:    task.MaxAttempts,
		CreatedAt:      now.UnixNano(),
		UpdatedAt:      now.UnixNano(),
	}).Error)
}

func (b *repoBundle) LeaseDueOutbox(ctx context.Context, now time.Time, leaseTTL time.Duration, limit int) ([]domain.OutboxTask, error) {
	nowNS := now.UTC().UnixNano()
	leasedUntilNS := now.UTC().Add(leaseTTL).UnixNano()

	// Step 0: Dead-letter expired leases that already exhausted max_attempts so unfinalized
	// or repeatedly crashing tasks cannot loop indefinitely.
	if err := domain.TransitionOutbox(domain.OutboxStateLeased, domain.OutboxStateDeadLetter); err != nil {
		return nil, err
	}
	deadLettered := b.w.WithContext(ctx).Model(&outboxRow{}).
		Where("state = ? AND leased_until IS NOT NULL AND leased_until <= ? AND max_attempts > 0 AND attempts >= max_attempts", string(domain.OutboxStateLeased), nowNS).
		Updates(map[string]any{
			"state":        string(domain.OutboxStateDeadLetter),
			"leased_until": nil,
			"last_error":   gorm.Expr("CASE WHEN last_error = '' THEN 'lease expired after exhausting max_attempts' ELSE last_error END"),
			"updated_at":   nowNS,
		})
	if deadLettered.Error != nil {
		return nil, b.store.classifyErr(deadLettered.Error)
	}
	if deadLettered.RowsAffected > 0 {
		b.metrics.FSMTransitions.WithLabelValues("outbox", string(domain.OutboxStateLeased), string(domain.OutboxStateDeadLetter), "ok").Add(float64(deadLettered.RowsAffected))
	}

	// Step 1: Reclaim remaining expired leases via explicit FSM transition leased -> scheduled.
	if err := domain.TransitionOutbox(domain.OutboxStateLeased, domain.OutboxStateScheduled); err != nil {
		return nil, err
	}
	reclaimed := b.w.WithContext(ctx).Model(&outboxRow{}).
		Where("state = ? AND leased_until IS NOT NULL AND leased_until <= ?", string(domain.OutboxStateLeased), nowNS).
		Updates(map[string]any{
			"state":        string(domain.OutboxStateScheduled),
			"leased_until": nil,
			"updated_at":   nowNS,
		})
	if reclaimed.Error != nil {
		return nil, b.store.classifyErr(reclaimed.Error)
	}
	if reclaimed.RowsAffected > 0 {
		b.metrics.FSMTransitions.WithLabelValues("outbox", string(domain.OutboxStateLeased), string(domain.OutboxStateScheduled), "ok").Add(float64(reclaimed.RowsAffected))
	}

	// Step 2: Lease due scheduled tasks via explicit FSM transition scheduled -> leased.
	if err := domain.TransitionOutbox(domain.OutboxStateScheduled, domain.OutboxStateLeased); err != nil {
		return nil, err
	}
	var rows []outboxRow
	if err := b.w.WithContext(ctx).
		Where("state = ? AND run_at <= ?", string(domain.OutboxStateScheduled), nowNS).
		Order("run_at ASC, id ASC").
		Limit(normalizeLimit(limit)).
		Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	leased := make([]domain.OutboxTask, 0, len(rows))
	for _, row := range rows {
		res := b.w.WithContext(ctx).Model(&outboxRow{}).
			Where("id = ? AND state = ? AND run_at <= ?", row.ID, string(domain.OutboxStateScheduled), nowNS).
			Updates(map[string]any{
				"state":        string(domain.OutboxStateLeased),
				"leased_until": leasedUntilNS,
				"attempts":     gorm.Expr("attempts + 1"),
				"updated_at":   nowNS,
			})
		if res.Error != nil {
			return nil, b.store.classifyErr(res.Error)
		}
		if res.RowsAffected == 0 {
			continue
		}
		b.metrics.FSMTransitions.WithLabelValues("outbox", string(domain.OutboxStateScheduled), string(domain.OutboxStateLeased), "ok").Inc()
		until := time.Unix(0, leasedUntilNS).UTC()
		leased = append(leased, domain.OutboxTask{
			ID:             row.ID,
			TenantID:       row.TenantID,
			Topic:          row.Topic,
			State:          domain.OutboxStateLeased,
			PayloadJSON:    []byte(row.PayloadJSON),
			IdempotencyKey: row.IdempotencyKey,
			TraceID:        row.TraceID,
			RunAt:          time.Unix(0, row.RunAt).UTC(),
			LeasedUntil:    &until,
			Attempts:       row.Attempts + 1,
			MaxAttempts:    row.MaxAttempts,
			LastError:      row.LastError,
			CreatedAt:      time.Unix(0, row.CreatedAt).UTC(),
			UpdatedAt:      now.UTC(),
		})
	}
	return leased, nil
}

func (b *repoBundle) MarkOutboxFired(ctx context.Context, id string, updatedAt time.Time) error {
	if err := domain.TransitionOutbox(domain.OutboxStateLeased, domain.OutboxStateFired); err != nil {
		b.metrics.FSMConflicts.WithLabelValues("outbox").Inc()
		return err
	}
	res := b.w.WithContext(ctx).Model(&outboxRow{}).
		Where("id = ? AND state = ?", id, string(domain.OutboxStateLeased)).
		Updates(map[string]any{
			"state":        string(domain.OutboxStateFired),
			"leased_until": nil,
			"updated_at":   updatedAt.UTC().UnixNano(),
		})
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		b.metrics.FSMConflicts.WithLabelValues("outbox").Inc()
		return domain.ErrConflict
	}
	b.metrics.FSMTransitions.WithLabelValues("outbox", string(domain.OutboxStateLeased), string(domain.OutboxStateFired), "ok").Inc()
	return nil
}

func (b *repoBundle) RetryOrDeadLetterOutbox(ctx context.Context, id string, nextRunAt time.Time, errMsg string, updatedAt time.Time) (domain.OutboxState, error) {
	var row outboxRow
	if err := b.w.WithContext(ctx).Where("id = ?", id).First(&row).Error; err != nil {
		return "", b.store.classifyErr(err)
	}
	from := domain.OutboxState(row.State)
	target := domain.OutboxStateScheduled
	if row.Attempts >= row.MaxAttempts {
		target = domain.OutboxStateDeadLetter
	}
	if err := domain.TransitionOutbox(from, target); err != nil {
		b.metrics.FSMConflicts.WithLabelValues("outbox").Inc()
		b.metrics.FSMTransitions.WithLabelValues("outbox", string(from), string(target), "invalid").Inc()
		return "", err
	}
	updates := map[string]any{
		"state":        string(target),
		"leased_until": nil,
		"last_error":   errMsg,
		"updated_at":   updatedAt.UTC().UnixNano(),
	}
	if target == domain.OutboxStateScheduled {
		updates["run_at"] = nextRunAt.UTC().UnixNano()
	}
	res := b.w.WithContext(ctx).Model(&outboxRow{}).
		Where("id = ? AND state = ?", id, string(from)).
		Updates(updates)
	if res.Error != nil {
		return "", b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		b.metrics.FSMConflicts.WithLabelValues("outbox").Inc()
		return "", domain.ErrConflict
	}
	if target == domain.OutboxStateDeadLetter {
		b.metrics.OutboxDeadLetters.Inc()
	}
	b.metrics.FSMTransitions.WithLabelValues("outbox", string(from), string(target), "ok").Inc()
	return target, nil
}

func (b *repoBundle) CountDeadLetters(ctx context.Context, scope domain.AuthScope) (int64, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return 0, err
	}
	var count int64
	if err := b.r.WithContext(ctx).Model(&outboxRow{}).
		Where("tenant_id = ? AND state = ?", scope.TenantID, string(domain.OutboxStateDeadLetter)).
		Count(&count).Error; err != nil {
		return 0, b.store.classifyErr(err)
	}
	return count, nil
}

// CountScheduledTimers returns the total and strictly overdue scheduled timer counts in one snapshot.
func (s *Store) CountScheduledTimers(ctx context.Context, scope domain.AuthScope, now time.Time) (int64, int64, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return 0, 0, err
	}
	row := s.readerDB.WithContext(ctx).Model(&timerRow{}).
		Select("COUNT(*), COUNT(CASE WHEN fire_at < ? THEN 1 END)", now.UnixNano()).
		Where("tenant_id = ? AND state = ?", scope.TenantID, string(domain.TimerStateScheduled)).
		Row()
	var scheduled, overdue int64
	if err := row.Scan(&scheduled, &overdue); err != nil {
		return 0, 0, s.classifyErr(err)
	}
	return scheduled, overdue, nil
}

func (b *repoBundle) ScheduleTimer(ctx context.Context, scope domain.AuthScope, timer domain.Timer) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	if timer.ID == "" {
		timer.ID = domain.NewID()
	}
	if timer.MaxAttempts <= 0 {
		timer.MaxAttempts = 5
	}
	payload := "{}"
	if len(timer.PayloadJSON) > 0 {
		payload = string(timer.PayloadJSON)
	}
	now := time.Now().UTC().UnixNano()
	if !timer.UpdatedAt.IsZero() {
		now = timer.UpdatedAt.UTC().UnixNano()
	}
	return b.store.classifyErr(b.w.WithContext(ctx).Create(&timerRow{
		OwnerUserID: scope.UserID,
		ID:          timer.ID,
		TenantID:    scope.TenantID,
		Kind:        timer.Kind,
		State:       string(domain.TimerStateScheduled),
		Key:         timer.Key,
		CancelOnKey: timer.CancelOnKey,
		PayloadJSON: payload,
		TraceID:     timer.TraceID,
		FireAt:      timer.FireAt.UTC().UnixNano(),
		Attempts:    0,
		MaxAttempts: timer.MaxAttempts,
		LastError:   "",
		CreatedAt:   now,
		UpdatedAt:   now,
	}).Error)
}

// TimerPending rechecks cancellation inside the same transaction that consumes the trigger.
func (b *repoBundle) TimerPending(ctx context.Context, scope domain.AuthScope, id string) (bool, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return false, err
	}
	var count int64
	err = b.r.WithContext(ctx).Model(&timerRow{}).
		Where("tenant_id = ? AND owner_user_id=? AND id = ? AND state IN ?", scope.TenantID, scope.UserID, id, []string{string(domain.TimerStateScheduled), string(domain.TimerStateLeased)}).
		Count(&count).Error
	return count > 0, b.store.classifyErr(err)
}

func (b *repoBundle) ListScheduledTimers(ctx context.Context, scope domain.AuthScope, kind string, limit int) ([]domain.Timer, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	q := b.r.WithContext(ctx).Model(&timerRow{}).
		Where("tenant_id = ? AND state IN ?", scope.TenantID, []string{string(domain.TimerStateScheduled), string(domain.TimerStateLeased), string(domain.TimerStatePaused)})
	if kind != "" {
		q = q.Where("kind = ?", kind)
	}
	q = q.Where("owner_user_id = ?", scope.UserID)
	if limit >= 0 {
		q = q.Limit(normalizeLimit(limit))
	}
	var rows []timerRow
	if err := q.Order("fire_at ASC, id ASC").Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.Timer, 0, len(rows))
	for _, row := range rows {
		out = append(out, storedTimer(row))
	}
	return out, nil
}

func storedTimer(row timerRow) domain.Timer {
	return domain.Timer{
		ID:          row.ID,
		TenantID:    row.TenantID,
		Kind:        row.Kind,
		State:       domain.TimerState(row.State),
		Key:         row.Key,
		CancelOnKey: row.CancelOnKey,
		PayloadJSON: []byte(row.PayloadJSON),
		TraceID:     row.TraceID,
		FireAt:      time.Unix(0, row.FireAt).UTC(),
		LeasedUntil: timePtrFromInt64Ptr(row.LeasedUntil),
		Attempts:    row.Attempts,
		MaxAttempts: row.MaxAttempts,
		LastError:   row.LastError,
		CreatedAt:   time.Unix(0, row.CreatedAt).UTC(),
		UpdatedAt:   time.Unix(0, row.UpdatedAt).UTC(),
	}
}

func (b *repoBundle) GetTimer(ctx context.Context, scope domain.AuthScope, id string) (domain.Timer, error) {
	if _, err := requireScope(scope); err != nil {
		return domain.Timer{}, err
	}
	var row timerRow
	res := b.r.WithContext(ctx).Where("tenant_id=? AND owner_user_id=? AND id=?", scope.TenantID, scope.UserID, id).Limit(1).Find(&row)
	if res.Error != nil {
		return domain.Timer{}, b.store.classifyErr(res.Error)
	}
	if res.RowsAffected != 1 {
		return domain.Timer{}, domain.ErrNotFound
	}
	return storedTimer(row), nil
}

// SetTimerPaused competes with leasing and cancellation in one conditional write.
func (b *repoBundle) SetTimerPaused(ctx context.Context, scope domain.AuthScope, prior domain.Timer, next domain.TimerState, fireAt, updatedAt time.Time) error {
	if _, err := requireScope(scope); err != nil {
		return err
	}
	pausing := prior.State == domain.TimerStateScheduled && next == domain.TimerStatePaused
	resuming := prior.State == domain.TimerStatePaused && next == domain.TimerStateScheduled
	if !pausing && !resuming {
		return domain.ErrInvalidTransition
	}
	if err := domain.TransitionTimer(prior.State, next); err != nil {
		return err
	}
	res := b.w.WithContext(ctx).Model(&timerRow{}).
		Where("tenant_id=? AND owner_user_id=? AND id=? AND state=? AND updated_at=?", scope.TenantID, scope.UserID, prior.ID, string(prior.State), prior.UpdatedAt.UnixNano()).
		Updates(map[string]any{"state": string(next), "fire_at": fireAt.UnixNano(), "updated_at": updatedAt.UnixNano()})
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected != 1 {
		return domain.ErrConflict
	}
	b.metrics.FSMTransitions.WithLabelValues("timer", string(prior.State), string(next), "ok").Inc()
	return nil
}

func (b *repoBundle) CancelTimerByID(ctx context.Context, scope domain.AuthScope, id string, updatedAt time.Time) (bool, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return false, err
	}
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	for _, from := range []domain.TimerState{domain.TimerStateScheduled, domain.TimerStateLeased, domain.TimerStatePaused} {
		if err := domain.TransitionTimer(from, domain.TimerStateCanceled); err != nil {
			return false, err
		}
		res := b.w.WithContext(ctx).Model(&timerRow{}).
			Where("tenant_id = ? AND id = ? AND state = ?", scope.TenantID, id, string(from)).
			Where("owner_user_id = ?", scope.UserID).
			Updates(map[string]any{
				"state":        string(domain.TimerStateCanceled),
				"leased_until": nil,
				"updated_at":   updatedAt.UTC().UnixNano(),
			})
		if res.Error != nil {
			return false, b.store.classifyErr(res.Error)
		}
		if res.RowsAffected > 0 {
			b.metrics.FSMTransitions.WithLabelValues("timer", string(from), string(domain.TimerStateCanceled), "ok").Inc()
			return true, nil
		}
	}
	return false, nil
}

func (b *repoBundle) CancelTimersByKey(ctx context.Context, scope domain.AuthScope, cancelOnKey string, updatedAt time.Time) (int64, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return 0, err
	}
	return b.cancelMatchingTimers(ctx, scope, updatedAt, "cancel_on_key = ? AND owner_user_id = ?", cancelOnKey, scope.UserID)
}

// CancelMatterTimers includes leased occurrences and uses the immutable owner
// and matter in the payload. Cron series and custom cancellation keys can overlap.
func (b *repoBundle) CancelMatterTimers(ctx context.Context, scope domain.AuthScope, kind, matterID string, updatedAt time.Time) (int64, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return 0, err
	}
	if kind == "" || matterID == "" {
		return 0, domain.ErrInvalidInput
	}
	return b.cancelMatchingTimers(ctx, scope, updatedAt,
		"kind = ? AND owner_user_id = ? AND json_extract(payload_json,'$.matter_id') = ?", kind, scope.UserID, matterID)
}

func (b *repoBundle) cancelMatchingTimers(ctx context.Context, scope domain.AuthScope, updatedAt time.Time, filter string, args ...any) (int64, error) {
	var total int64
	for _, from := range []domain.TimerState{domain.TimerStateScheduled, domain.TimerStateLeased, domain.TimerStatePaused} {
		if err := domain.TransitionTimer(from, domain.TimerStateCanceled); err != nil {
			return total, err
		}
		res := b.w.WithContext(ctx).Model(&timerRow{}).
			Where("tenant_id = ? AND state = ?", scope.TenantID, string(from)).Where(filter, args...).
			Updates(map[string]any{
				"state":        string(domain.TimerStateCanceled),
				"leased_until": nil,
				"updated_at":   updatedAt.UTC().UnixNano(),
			})
		if res.Error != nil {
			return total, b.store.classifyErr(res.Error)
		}
		if res.RowsAffected > 0 {
			total += res.RowsAffected
			b.metrics.FSMTransitions.WithLabelValues("timer", string(from), string(domain.TimerStateCanceled), "ok").Add(float64(res.RowsAffected))
		}
	}
	return total, nil
}

func (b *repoBundle) LeaseDueTimers(ctx context.Context, now time.Time, leaseTTL time.Duration, limit int) ([]domain.Timer, error) {
	nowNS := now.UTC().UnixNano()
	leasedUntilNS := now.UTC().Add(leaseTTL).UnixNano()

	// Step 0: Dead-letter expired timer leases that already exhausted max_attempts so
	// repeatedly failing or crashing handlers cannot loop indefinitely every 30 seconds,
	// writing a structured decision.timer.dead_letter audit event in the same transaction.
	if err := domain.TransitionTimer(domain.TimerStateLeased, domain.TimerStateDeadLetter); err != nil {
		return nil, err
	}
	var expiredDeadRows []timerRow
	if err := b.w.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("state = ? AND leased_until IS NOT NULL AND leased_until <= ? AND max_attempts > 0 AND attempts >= max_attempts", string(domain.TimerStateLeased), nowNS).
			Find(&expiredDeadRows).Error; err != nil {
			return err
		}
		if len(expiredDeadRows) == 0 {
			return nil
		}
		ids := make([]string, 0, len(expiredDeadRows))
		for _, r := range expiredDeadRows {
			ids = append(ids, r.ID)
		}
		res := tx.Model(&timerRow{}).
			Where("id IN ? AND state = ? AND leased_until IS NOT NULL AND leased_until <= ?", ids, string(domain.TimerStateLeased), nowNS).
			Updates(map[string]any{
				"state":        string(domain.TimerStateDeadLetter),
				"leased_until": nil,
				"last_error":   gorm.Expr("CASE WHEN last_error = '' THEN 'lease expired after exhausting max_attempts' ELSE last_error END"),
				"updated_at":   nowNS,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			expiredDeadRows = nil
			return nil
		}
		txBundle := &repoBundle{w: tx, r: tx, metrics: b.metrics, store: b.store}
		for _, r := range expiredDeadRows {
			lastErr := r.LastError
			if lastErr == "" {
				lastErr = "lease expired after exhausting max_attempts"
			}
			tenantID := r.TenantID
			if tenantID == "" {
				tenantID = domain.DefaultTenantID
			}
			var payloadMeta struct {
				UserID   string `json:"user_id"`
				ThreadID string `json:"thread_id"`
				MatterID string `json:"matter_id"`
			}
			if r.PayloadJSON != "" {
				_ = unmarshalJSONString(r.PayloadJSON, &payloadMeta) //nolint:errcheck // best-effort metadata extraction for audit
			}
			userID := payloadMeta.UserID
			if userID == "" {
				userID = domain.DefaultOwnerUserID
			}
			auditRaw, mErr := marshalJSONString(map[string]any{
				"timer_id":     r.ID,
				"kind":         r.Kind,
				"key":          r.Key,
				"thread_id":    payloadMeta.ThreadID,
				"matter_id":    payloadMeta.MatterID,
				"attempts":     r.Attempts,
				"max_attempts": r.MaxAttempts,
				"last_error":   lastErr,
				"source":       "lease_expiry",
			})
			if mErr != nil {
				auditRaw = "{}"
			}
			spaceID := domain.DefaultSpaceID
			if payloadMeta.ThreadID != "" {
				var thRow struct {
					SpaceID string `gorm:"column:space_id"`
				}
				if err := tx.Table("threads").Select("space_id").Where("tenant_id = ? AND id = ?", tenantID, payloadMeta.ThreadID).First(&thRow).Error; err == nil && thRow.SpaceID != "" {
					spaceID = thRow.SpaceID
				}
			}
			if err := txBundle.AppendEvent(ctx, domain.AuthScope{TenantID: tenantID, UserID: userID}, domain.Event{
				SpaceID:     spaceID,
				Visibility:  domain.VisibilityPrivate,
				Source:      "reactor",
				Identity:    domain.IdentitySystem,
				Kind:        "decision.timer.dead_letter",
				ThreadID:    payloadMeta.ThreadID,
				MatterID:    payloadMeta.MatterID,
				TraceID:     r.TraceID,
				Summary:     fmt.Sprintf("定时任务（%s）租约过期且达到最大重试次数（%d），已移入死信队列：%s", r.Kind, r.Attempts, lastErr),
				PayloadJSON: []byte(auditRaw),
				OccurredAt:  now.UTC(),
			}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return nil, b.store.classifyErr(err)
	}
	if len(expiredDeadRows) > 0 {
		b.metrics.TimerDeadLetters.Add(float64(len(expiredDeadRows)))
		b.metrics.FSMTransitions.WithLabelValues("timer", string(domain.TimerStateLeased), string(domain.TimerStateDeadLetter), "ok").Add(float64(len(expiredDeadRows)))
	}

	// Step 1: Reclaim remaining expired timer leases via explicit FSM transition leased -> scheduled.
	if err := domain.TransitionTimer(domain.TimerStateLeased, domain.TimerStateScheduled); err != nil {
		return nil, err
	}
	reclaimed := b.w.WithContext(ctx).Model(&timerRow{}).
		Where("state = ? AND leased_until IS NOT NULL AND leased_until <= ?", string(domain.TimerStateLeased), nowNS).
		Updates(map[string]any{
			"state":        string(domain.TimerStateScheduled),
			"leased_until": nil,
			"updated_at":   nowNS,
		})
	if reclaimed.Error != nil {
		return nil, b.store.classifyErr(reclaimed.Error)
	}
	if reclaimed.RowsAffected > 0 {
		b.metrics.FSMTransitions.WithLabelValues("timer", string(domain.TimerStateLeased), string(domain.TimerStateScheduled), "ok").Add(float64(reclaimed.RowsAffected))
	}

	// Step 2: Lease due scheduled timers via explicit FSM transition scheduled -> leased.
	if err := domain.TransitionTimer(domain.TimerStateScheduled, domain.TimerStateLeased); err != nil {
		return nil, err
	}
	var rows []timerRow
	if err := b.w.WithContext(ctx).
		Where("state = ? AND fire_at <= ?", string(domain.TimerStateScheduled), nowNS).
		Order("fire_at ASC, id ASC").
		Limit(normalizeLimit(limit)).
		Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.Timer, 0, len(rows))
	for _, row := range rows {
		res := b.w.WithContext(ctx).Model(&timerRow{}).
			Where("id = ? AND state = ? AND fire_at <= ?", row.ID, string(domain.TimerStateScheduled), nowNS).
			Updates(map[string]any{
				"state":        string(domain.TimerStateLeased),
				"leased_until": leasedUntilNS,
				"attempts":     gorm.Expr("attempts + 1"),
				"updated_at":   nowNS,
			})
		if res.Error != nil {
			return nil, b.store.classifyErr(res.Error)
		}
		if res.RowsAffected == 0 {
			continue
		}
		b.metrics.FSMTransitions.WithLabelValues("timer", string(domain.TimerStateScheduled), string(domain.TimerStateLeased), "ok").Inc()
		until := time.Unix(0, leasedUntilNS).UTC()
		out = append(out, domain.Timer{
			ID:          row.ID,
			TenantID:    row.TenantID,
			Kind:        row.Kind,
			State:       domain.TimerStateLeased,
			Key:         row.Key,
			CancelOnKey: row.CancelOnKey,
			PayloadJSON: []byte(row.PayloadJSON),
			TraceID:     row.TraceID,
			FireAt:      time.Unix(0, row.FireAt).UTC(),
			LeasedUntil: &until,
			Attempts:    row.Attempts + 1,
			MaxAttempts: row.MaxAttempts,
			LastError:   row.LastError,
			CreatedAt:   time.Unix(0, row.CreatedAt).UTC(),
			UpdatedAt:   now.UTC(),
		})
	}
	return out, nil
}

func (b *repoBundle) RetryOrDeadLetterTimer(ctx context.Context, id string, expectedLeasedUntil *time.Time, nextFireAt time.Time, errMsg string, updatedAt time.Time) (domain.TimerState, error) {
	var row timerRow
	if err := b.w.WithContext(ctx).Where("id = ?", id).First(&row).Error; err != nil {
		return "", b.store.classifyErr(err)
	}
	if expectedLeasedUntil != nil && (row.LeasedUntil == nil || *row.LeasedUntil != expectedLeasedUntil.UTC().UnixNano()) {
		b.metrics.FSMConflicts.WithLabelValues("timer").Inc()
		return "", domain.ErrConflict
	}
	from := domain.TimerState(row.State)
	target := domain.TimerStateScheduled
	maxAttempts := row.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = 5
	}
	if row.Attempts >= maxAttempts {
		target = domain.TimerStateDeadLetter
	}
	if err := domain.TransitionTimer(from, target); err != nil {
		b.metrics.FSMConflicts.WithLabelValues("timer").Inc()
		b.metrics.FSMTransitions.WithLabelValues("timer", string(from), string(target), "invalid").Inc()
		return "", err
	}
	updates := map[string]any{
		"state":        string(target),
		"leased_until": nil,
		"last_error":   errMsg,
		"updated_at":   updatedAt.UTC().UnixNano(),
	}
	if target == domain.TimerStateScheduled {
		updates["fire_at"] = nextFireAt.UTC().UnixNano()
	}
	q := b.w.WithContext(ctx).Model(&timerRow{}).
		Where("id = ? AND state = ?", id, string(from))
	if expectedLeasedUntil != nil {
		q = q.Where("leased_until = ?", expectedLeasedUntil.UTC().UnixNano())
	}
	res := q.Updates(updates)
	if res.Error != nil {
		return "", b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		b.metrics.FSMConflicts.WithLabelValues("timer").Inc()
		return "", domain.ErrConflict
	}
	if target == domain.TimerStateDeadLetter {
		b.metrics.TimerDeadLetters.Inc()
	}
	b.metrics.FSMTransitions.WithLabelValues("timer", string(from), string(target), "ok").Inc()
	return target, nil
}

func (b *repoBundle) DeferTimerWithoutAttempt(ctx context.Context, id string, expectedLeasedUntil *time.Time, nextFireAt time.Time, maxDeferWindow time.Duration, errMsg string, updatedAt time.Time) (domain.TimerState, error) {
	var row timerRow
	if err := b.w.WithContext(ctx).Where("id = ?", id).First(&row).Error; err != nil {
		return "", b.store.classifyErr(err)
	}
	if expectedLeasedUntil != nil && (row.LeasedUntil == nil || *row.LeasedUntil != expectedLeasedUntil.UTC().UnixNano()) {
		b.metrics.FSMConflicts.WithLabelValues("timer").Inc()
		return "", domain.ErrConflict
	}
	nowNS := updatedAt.UTC().UnixNano()
	target := domain.TimerStateScheduled
	if maxDeferWindow > 0 && row.FirstFailedAt != nil && updatedAt.UTC().Sub(time.Unix(0, *row.FirstFailedAt).UTC()) >= maxDeferWindow {
		target = domain.TimerStateDeadLetter
	}
	if err := domain.TransitionTimer(domain.TimerState(row.State), target); err != nil {
		b.metrics.FSMConflicts.WithLabelValues("timer").Inc()
		b.metrics.FSMTransitions.WithLabelValues("timer", row.State, string(target), "invalid").Inc()
		return "", err
	}
	updates := map[string]any{
		"state":           string(target),
		"leased_until":    nil,
		"last_error":      errMsg,
		"first_failed_at": gorm.Expr("COALESCE(first_failed_at, ?)", nowNS),
		"updated_at":      nowNS,
	}
	if target == domain.TimerStateScheduled {
		updates["attempts"] = gorm.Expr("CASE WHEN attempts > 0 THEN attempts - 1 ELSE 0 END")
		updates["fire_at"] = nextFireAt.UTC().UnixNano()
	}
	q := b.w.WithContext(ctx).Model(&timerRow{}).
		Where("id = ? AND state = ?", id, row.State)
	if expectedLeasedUntil != nil {
		q = q.Where("leased_until = ?", expectedLeasedUntil.UTC().UnixNano())
	}
	res := q.Updates(updates)
	if res.Error != nil {
		return "", b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		b.metrics.FSMConflicts.WithLabelValues("timer").Inc()
		return "", domain.ErrConflict
	}
	if target == domain.TimerStateDeadLetter {
		b.metrics.TimerDeadLetters.Inc()
	}
	b.metrics.FSMTransitions.WithLabelValues("timer", row.State, string(target), "ok").Inc()
	return target, nil
}

func (b *repoBundle) CountDeadLetterTimers(ctx context.Context, scope domain.AuthScope) (int64, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return 0, err
	}
	var count int64
	if err := b.r.WithContext(ctx).Model(&timerRow{}).
		Where("tenant_id = ? AND state = ?", scope.TenantID, string(domain.TimerStateDeadLetter)).
		Count(&count).Error; err != nil {
		return 0, b.store.classifyErr(err)
	}
	return count, nil
}

func (b *repoBundle) MarkTimerFired(ctx context.Context, id string, updatedAt time.Time) error {
	if err := domain.TransitionTimer(domain.TimerStateLeased, domain.TimerStateFired); err != nil {
		b.metrics.FSMConflicts.WithLabelValues("timer").Inc()
		return err
	}
	res := b.w.WithContext(ctx).Model(&timerRow{}).
		Where("id = ? AND state = ?", id, string(domain.TimerStateLeased)).
		Updates(map[string]any{
			"state":        string(domain.TimerStateFired),
			"leased_until": nil,
			"updated_at":   updatedAt.UTC().UnixNano(),
		})
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		b.metrics.FSMConflicts.WithLabelValues("timer").Inc()
		return domain.ErrConflict
	}
	b.metrics.FSMTransitions.WithLabelValues("timer", string(domain.TimerStateLeased), string(domain.TimerStateFired), "ok").Inc()
	return nil
}
