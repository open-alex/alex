package hub

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// ParseCronNext parses a minimal 5-field cron expression ("min hour dom month dow")
// or "@hourly" / "@daily" / "@every <duration>" and returns the next firing time strictly after `after`.
// Hours and days are read in the time zone carried by `after`.
func ParseCronNext(expr string, after time.Time) (time.Time, error) {
	s := strings.TrimSpace(expr)
	switch {
	case s == "@hourly":
		s = "0 * * * *"
	case s == "@daily":
		s = "0 0 * * *"
	case strings.HasPrefix(s, "@every "):
		dur, err := time.ParseDuration(strings.TrimSpace(strings.TrimPrefix(s, "@every ")))
		if err != nil || dur <= 0 {
			return time.Time{}, fmt.Errorf("invalid @every duration %q", s)
		}
		return after.Add(dur), nil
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

	dayMatches := func(t time.Time) bool {
		return mons[int(t.Month())] && doms[t.Day()] && dows[int(t.Weekday())]
	}
	// Hourly schedules follow elapsed time, so the hour repeated when DST ends still runs.
	if len(hrs) == 24 {
		t := after.Truncate(time.Minute)
		for range 60 {
			t = t.Add(time.Minute)
			if mins[t.Minute()] && dayMatches(t) {
				return t, nil
			}
		}
	}
	// Others go by the calendar, once per listed clock time: a time skipped by DST
	// moves one hour later, and a repeated one runs only once.
	y, m, d := after.Date()
	local := func(day, minute int) time.Time {
		return time.Date(y, m, d+day, 0, minute, 0, 0, after.Location())
	}
	for day := range 367 {
		if !dayMatches(local(day, 12*60)) {
			continue
		}
		for minute := range 24 * 60 {
			if !hrs[minute/60] || !mins[minute%60] {
				continue
			}
			t := local(day, minute)
			if t.Hour() != minute/60 {
				t = local(day, minute+60)
			}
			if t.After(after) {
				return t, nil
			}
		}
	}
	return time.Time{}, say.Errorf("%q 一年内都不会到点", expr)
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
	for _, layout := range []string{"2006-01-02 15:04", time.RFC3339} {
		if t, err := time.ParseInLocation(layout, s, now.Location()); err == nil {
			return t, nil
		}
	}
	return time.Time{}, say.Errorf("单次时间要写成 2026-12-23 20:00，或 +10m（10 分钟后），现在是 %q", expr)
}

// byClock tells whether Alex runs this kind by itself. Earlier versions also took
// "event" and "webhook", which nothing ever set off.
func byClock(kind string) bool {
	return kind == "cron" || kind == "interval" || kind == "once"
}

// computeInitialNextRun reads clock times in the Hub's own time zone. h.now() is UTC, so convert here.
func computeInitialNextRun(kind, expr string, now time.Time) (time.Time, error) {
	now = now.Local()
	spec := strings.TrimSpace(expr)
	switch kind {
	case "cron", "interval":
		if kind == "interval" && !strings.HasPrefix(spec, "@") {
			spec = "@every " + spec
		}
		next, err := ParseCronNext(spec, now)
		if err != nil && !say.Ours(err) {
			err = say.Errorf("看不懂时间 %q。定时依次写分（0–59）时（0–23）日 月 周（0–6，0 是周日），每天 9 点是 0 9 * * *；间隔写 15m 或 2h", expr)
		}
		return next, err
	case "once":
		next, err := parseOnceTime(spec, now)
		if err == nil && next.Before(now) {
			err = say.Errorf("%s 已经过了，换一个以后的时间", spec)
		}
		return next, err
	default:
		return time.Time{}, say.Errorf("只能按时间运行：cron（定时）、interval（间隔）或 once（单次），没有 %q", kind)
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
		if !byClock(tr.Kind) {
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
		return tr, false, say.Errorf("条件等待不能手动触发")
	}
	if tr.PausedByRestore && byClock(tr.Kind) {
		return tr, false, say.Errorf("「%s」是从备份恢复的，还停着。先点「恢复」", tr.Name)
	}
	coalesced, err := h.fireTrigger(ctx, tr, "manual")
	updated, _ := h.store.GetTrigger(ctx, id)
	return updated, coalesced, err
}

// oneOffDue tells whether the time a one-off was set for has come. It is switched
// off by then, even if it still waits for an earlier run to end.
func oneOffDue(tr domain.Trigger, now time.Time) bool {
	return tr.Kind == "once" && !tr.NextRunAt.After(now)
}

func (h *Hub) fireTrigger(ctx context.Context, tr domain.Trigger, reason string) (coalesced bool, err error) {
	if paused, pReason := h.IsBudgetPaused(ctx); paused {
		return false, errBudgetPaused(pReason)
	}
	now := h.now()
	nextRun := tr.NextRunAt
	switch tr.Kind {
	case "cron", "interval":
		if next, err := computeInitialNextRun(tr.Kind, tr.ScheduleExpr, now); err == nil {
			nextRun = next
		} else if reason != "manual" {
			// Earlier versions saved times nobody can read. There is no next one to wait for.
			tr.Enabled = false
			_ = h.store.UpdateTrigger(ctx, tr)
			_ = h.store.RecordTriggerExecution(ctx, tr.ID, nextRun, err.Error(), 0, 0)
			h.bus.Publish("trigger.updated", map[string]any{"trigger_id": tr.ID})
			return false, err
		}
	case "once":
		if !oneOffDue(tr, now) {
			break // a trial before its time does not use it up
		}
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
		by:             speaker{Name: itself},
		coalesceKey:    key,
		Channel:        "trigger",
		ExternalChatID: "trigger:" + string(tr.ID),
		MissionID:      tr.MissionID,
		NodeName:       tr.TargetNode,
		Tier:           tier,
		Prompt:         prompt,
	}
	if tr.Mode == "enqueue" {
		req.ThreadID, err = h.store.TriggerThread(ctx, tr.ID)
	}
	var res SendResult
	if err == nil {
		// A program can write a schedule and set it off, whatever its conversation has.
		req.PermissionMode = stepTier(ctx, h, store.MissionMailboxItem{ThreadID: req.ThreadID})
		res, err = h.Send(ctx, req)
	}
	errStr, ran := "", 1
	if err != nil {
		errStr, ran = inWords(err), 0
	}
	if key != "" && (err != nil || res.Steered || res.SessionID == "") {
		_ = h.store.ReleaseUnsentTrigger(ctx, key)
	}
	_ = h.store.RecordTriggerExecution(ctx, tr.ID, nextRun, errStr, ran, 0)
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
	if err != nil || !tr.Enabled && !oneOffDue(tr, h.now()) || tr.PausedByRestore || strings.TrimSpace(tr.CoalesceKey) != key {
		_ = h.store.ReleaseUnsentTrigger(ctx, key)
		return
	}
	_, _ = h.fireTrigger(ctx, tr, "coalesced_trailing")
}

// rescheduleCron moves saved runs that are not due yet to local clock time. Older
// versions computed them in UTC, and the machine may have changed time zone since.
// Overdue runs stay put so the next tick catches up. @every counts from now, so
// recomputing it on each restart could postpone it forever.
func rescheduleCron(ctx context.Context, h *Hub) error {
	list, err := h.store.ListTriggers(ctx)
	if err != nil {
		return err
	}
	now := h.now()
	for _, tr := range list {
		expr := strings.TrimSpace(tr.ScheduleExpr)
		// An interval may be written "@daily". Without the "@" it is a bare duration, short for @every.
		byClock := tr.Kind == "cron" || tr.Kind == "interval" && strings.HasPrefix(expr, "@")
		if !byClock || strings.HasPrefix(expr, "@every ") || !tr.NextRunAt.After(now) {
			continue
		}
		next, err := computeInitialNextRun(tr.Kind, tr.ScheduleExpr, now)
		if err != nil || next.Equal(tr.NextRunAt) {
			continue
		}
		tr.NextRunAt = next
		if err := h.store.UpdateTrigger(ctx, tr); err != nil {
			return err
		}
	}
	return nil
}

// StartBackground runs the Trigger ticker loop until ctx is canceled.
func (h *Hub) StartBackground(ctx context.Context) {
	if err := rescheduleCron(ctx, h); err != nil {
		fmt.Fprintf(os.Stderr, "alex triggers: could not move saved schedules to local time: %v\n", err)
	}
	go h.watchRepositories(ctx)
	go (&ownerNotices{hub: h}).run(ctx)
	go settleAway(ctx, h)
	go func() { // a device that does not answer holds this up, so it runs apart
		for tick := time.NewTicker(10 * time.Second); ; {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				sendWaiting(ctx, h)
			}
		}
	}()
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
		failuresSince(ctx, h) // counts from the first start, not from the first look at the page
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
			}
		}
	}()
}
