package hub

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// ParseCronNext parses a minimal 5-field cron expression ("min hour dom month dow")
// or "@hourly" / "@daily" / "@every <duration>" and returns the next firing time strictly after `after`.
func ParseCronNext(expr string, after time.Time) (time.Time, error) {
	s := strings.TrimSpace(expr)
	base := after.UTC()
	switch {
	case s == "@hourly":
		return base.Truncate(time.Hour).Add(time.Hour), nil
	case s == "@daily":
		y, m, d := base.Date()
		return time.Date(y, m, d+1, 0, 0, 0, 0, time.UTC), nil
	case strings.HasPrefix(s, "@every "):
		dur, err := time.ParseDuration(strings.TrimSpace(strings.TrimPrefix(s, "@every ")))
		if err != nil || dur <= 0 {
			return time.Time{}, fmt.Errorf("invalid @every duration %q", s)
		}
		return base.Add(dur), nil
	}

	fields := strings.Fields(s)
	if len(fields) != 5 {
		return time.Time{}, fmt.Errorf("cron expression must have 5 fields, got %d (%q)", len(fields), expr)
	}
	mins, err := parseCronField(fields[0], 0, 59)
	if err != nil {
		return time.Time{}, fmt.Errorf("cron minute: %w", err)
	}
	hrs, err := parseCronField(fields[1], 0, 23)
	if err != nil {
		return time.Time{}, fmt.Errorf("cron hour: %w", err)
	}
	doms, err := parseCronField(fields[2], 1, 31)
	if err != nil {
		return time.Time{}, fmt.Errorf("cron dom: %w", err)
	}
	mons, err := parseCronField(fields[3], 1, 12)
	if err != nil {
		return time.Time{}, fmt.Errorf("cron month: %w", err)
	}
	dows, err := parseCronField(fields[4], 0, 6)
	if err != nil {
		return time.Time{}, fmt.Errorf("cron dow: %w", err)
	}

	t := base.Truncate(time.Minute).Add(time.Minute)
	limit := base.Add(366 * 24 * time.Hour)
	for !t.After(limit) {
		if !mons[int(t.Month())] {
			t = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, time.UTC)
			continue
		}
		if !doms[t.Day()] || !dows[int(t.Weekday())] {
			t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, time.UTC)
			continue
		}
		if !hrs[t.Hour()] {
			t = t.Truncate(time.Hour).Add(time.Hour)
			continue
		}
		if !mins[t.Minute()] {
			t = t.Add(time.Minute)
			continue
		}
		return t, nil
	}
	return time.Time{}, fmt.Errorf("no matching time within 1 year for cron %q", expr)
}

func parseCronField(field string, minVal, maxVal int) (map[int]bool, error) {
	out := make(map[int]bool)
	for _, part := range strings.Split(field, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return nil, fmt.Errorf("empty cron field part")
		}
		step := 1
		if rng, stepStr, hasStep := strings.Cut(part, "/"); hasStep {
			n, err := strconv.Atoi(stepStr)
			if err != nil || n <= 0 {
				return nil, fmt.Errorf("invalid step %q", stepStr)
			}
			step = n
			part = rng
		}
		var lo, hi int
		switch {
		case part == "*":
			lo, hi = minVal, maxVal
		case strings.Contains(part, "-"):
			a, b, _ := strings.Cut(part, "-")
			var err error
			lo, err = strconv.Atoi(a)
			if err != nil {
				return nil, fmt.Errorf("invalid range start %q", a)
			}
			hi, err = strconv.Atoi(b)
			if err != nil {
				return nil, fmt.Errorf("invalid range end %q", b)
			}
		default:
			v, err := strconv.Atoi(part)
			if err != nil {
				return nil, fmt.Errorf("invalid value %q", part)
			}
			lo, hi = v, v
		}
		if lo < minVal || hi > maxVal || lo > hi {
			return nil, fmt.Errorf("value out of range [%d..%d]: %s", minVal, maxVal, part)
		}
		for v := lo; v <= hi; v += step {
			out[v] = true
		}
	}
	return out, nil
}

func parseOnceTime(expr string, now time.Time) (time.Time, error) {
	s := strings.TrimSpace(expr)
	if strings.HasPrefix(s, "+") {
		d, err := time.ParseDuration(strings.TrimPrefix(s, "+"))
		if err != nil || d < 0 {
			return time.Time{}, fmt.Errorf("invalid relative once time %q", expr)
		}
		return now.Add(d), nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("once schedule must be RFC3339 or +duration: %w", err)
	}
	return t.UTC(), nil
}

func computeInitialNextRun(kind, expr string, now time.Time) (time.Time, error) {
	switch kind {
	case "cron", "interval":
		if kind == "interval" && !strings.HasPrefix(expr, "@") {
			expr = "@every " + strings.TrimSpace(expr)
		}
		return ParseCronNext(expr, now)
	case "once":
		return parseOnceTime(expr, now)
	case "event", "webhook":
		return now, nil
	default:
		return time.Time{}, fmt.Errorf("unsupported trigger kind %q (cron|once|event|interval)", kind)
	}
}

// TickTriggers checks due enabled triggers (never running PausedByRestore triggers) and fires them.
func (h *Hub) TickTriggers(ctx context.Context) int {
	now := h.now()
	list, err := h.store.ListTriggers(ctx)
	if err != nil {
		return 0
	}
	fired := 0
	for _, tr := range list {
		if !tr.Enabled || tr.PausedByRestore {
			continue
		}
		if tr.Kind == "condition" || tr.Kind == "event" || tr.Kind == "webhook" {
			continue
		}
		if !tr.NextRunAt.IsZero() && !tr.NextRunAt.After(now) {
			if _, err := h.fireTrigger(ctx, tr, "schedule"); err == nil {
				fired++
			}
		}
	}
	return fired
}

// FireTriggerByID triggers a single Trigger manually or programmatically.
func (h *Hub) FireTriggerByID(ctx context.Context, id domain.TriggerID) (domain.Trigger, bool, error) {
	tr, err := h.store.GetTrigger(ctx, id)
	if err != nil {
		return domain.Trigger{}, false, err
	}
	if tr.Kind == "condition" {
		return tr, false, fmt.Errorf("条件等待不能手动触发")
	}
	if tr.PausedByRestore {
		return tr, false, fmt.Errorf("trigger %q is paused_by_restore; resume it explicitly first", id)
	}
	coalesced, err := h.fireTrigger(ctx, tr, "manual")
	updated, _ := h.store.GetTrigger(ctx, id)
	return updated, coalesced, err
}

// EmitTriggerEvent dispatches any enabled event trigger matching topic.
func (h *Hub) EmitTriggerEvent(ctx context.Context, topic, payload string) int {
	list, err := h.store.ListTriggers(ctx)
	if err != nil {
		return 0
	}
	count := 0
	for _, tr := range list {
		if !tr.Enabled || tr.PausedByRestore || tr.Kind != "event" {
			continue
		}
		if tr.EventTopic != topic && tr.EventTopic != "*" {
			continue
		}
		trCopy := tr
		if payload != "" {
			trCopy.Prompt = tr.Prompt + "\n\nEvent payload (" + topic + "):\n" + payload
		}
		if _, err := h.fireTrigger(ctx, trCopy, "event:"+topic); err == nil {
			count++
		}
	}
	return count
}

func (h *Hub) fireTrigger(ctx context.Context, tr domain.Trigger, reason string) (coalesced bool, err error) {
	if paused, pReason := h.IsBudgetPaused(ctx); paused {
		return false, fmt.Errorf("%w: %s", ErrBudgetPaused, pReason)
	}
	now := h.now()
	nextRun := tr.NextRunAt
	switch tr.Kind {
	case "cron", "interval":
		expr := tr.ScheduleExpr
		if tr.Kind == "interval" && !strings.HasPrefix(expr, "@") {
			expr = "@every " + strings.TrimSpace(expr)
		}
		if nr, pErr := ParseCronNext(expr, now); pErr == nil {
			nextRun = nr
		} else {
			nextRun = now.Add(time.Hour)
		}
	case "once":
		tr.Enabled = false
		_ = h.store.UpdateTrigger(ctx, tr)
	}

	// Coalesce storm protection: if a run for the same coalesce_key is already active, collapse into 1 trailing mark.
	key := strings.TrimSpace(tr.CoalesceKey)
	if key != "" && reason != "coalesced_trailing" {
		first, err := h.store.ReserveTrigger(ctx, key, tr.ID)
		if err != nil {
			return false, err
		}
		if !first {
			_ = h.store.RecordTriggerExecution(ctx, tr.ID, nextRun, "", 0, 1)
			h.bus.Publish("trigger.coalesced", map[string]any{"trigger_id": tr.ID, "coalesce_key": key})
			return true, nil
		}
	}

	prompt := strings.TrimSpace(tr.Prompt)
	if prompt == "" {
		prompt = fmt.Sprintf("[trigger:%s] Run scheduled task (%s)", tr.Name, reason)
	}
	tier := tr.Tier
	if tier == "" {
		tier = "fast"
	}
	req := SendRequest{
		coalesceKey:    key,
		Channel:        "trigger",
		ExternalChatID: "trigger:" + string(tr.ID),
		MissionID:      tr.MissionID,
		NodeName:       tr.TargetNode,
		Tier:           tier,
		Prompt:         prompt,
	}
	var res SendResult
	if tr.Mode == "enqueue" {
		res, err = h.IntakeSend(ctx, req)
	} else {
		res, err = h.Send(ctx, req)
	}
	errStr := ""
	if err != nil {
		errStr = err.Error()
	}
	if key != "" && (err != nil || res.Steered || res.SessionID == "") {
		_ = h.store.ReleaseUnsentTrigger(ctx, key)
	}
	_ = h.store.RecordTriggerExecution(ctx, tr.ID, nextRun, errStr, 1, 0)
	h.bus.Publish("trigger.fired", map[string]any{
		"trigger_id": tr.ID,
		"reason":     reason,
		"thread_id":  res.ThreadID,
		"error":      errStr,
	})
	return false, err
}

func (h *Hub) drainReadyTriggers(ctx context.Context) {
	if paused, _ := h.IsBudgetPaused(ctx); paused {
		return
	}
	key, id, err := h.store.TakeReadyTrigger(ctx)
	if err != nil || key == "" {
		return
	}
	tr, err := h.store.GetTrigger(ctx, id)
	if err != nil || !tr.Enabled || tr.PausedByRestore || strings.TrimSpace(tr.CoalesceKey) != key {
		_ = h.store.ReleaseUnsentTrigger(ctx, key)
		return
	}
	_, _ = h.fireTrigger(ctx, tr, "coalesced_trailing")
}

// StartBackground runs the Trigger ticker loop until ctx is canceled.
func (h *Hub) StartBackground(ctx context.Context) {
	go h.watchRepositories(ctx)
	// Slow consistency checks must not delay trigger or approval processing.
	if h.cfg.HomeDir != "" {
		go func() {
			tick := time.NewTicker(time.Hour)
			defer tick.Stop()
			for {
				if e := h.syncProfile(ctx); e != nil {
					h.bus.Publish("profile.update.failed", map[string]string{"status": "needs_review"})
				}
				h.refreshNative(ctx)
				if _, err := h.patrolKnowledge(ctx, false); err != nil && ctx.Err() == nil {
					h.bus.Publish("knowledge.patrol.failed", map[string]any{"status": "needs_review"})
				}
				select {
				case <-ctx.Done():
					return
				case <-tick.C:
				}
			}
		}()
	}
	go func() {
		tick := time.NewTicker(10 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				h.tickControls(ctx)
				h.TickTriggers(ctx)
				h.drainReadyTriggers(ctx)
				h.drainPendingMissions(ctx)
				h.expireApprovals(ctx)
				if err := h.tickRSI(ctx); err != nil && ctx.Err() == nil {
					h.bus.Publish("rsi.patrol.failed", map[string]any{"error": err.Error()})
				}
			}
		}
	}()
}

// Expiry also releases adapters waiting for a decision when no UI is open.
func (h *Hub) expireApprovals(ctx context.Context) {
	pending, err := h.store.ListApprovals(ctx, string(domain.ApprovalPending))
	if err != nil {
		return
	}
	now := h.now()
	for _, a := range pending {
		if !now.Before(a.ExpiresAt) {
			_ = h.resolveApprovalWithSource(ctx, a.ID, false, "timeout", "timeout", "审批已过期", false)
		}
	}
}
