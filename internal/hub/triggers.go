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
)

// ParseCronNext parses a minimal 5-field cron expression ("min hour dom month dow")
// or "@hourly" / "@daily" / "@every <duration>" and returns the next firing time strictly after `after`.
// Hours and days are read in the time zone carried by `after`, or in the one the
// expression names, see zonePrefix.
func ParseCronNext(expr string, after time.Time) (time.Time, error) {
	zone, expr := inZone(expr)
	s := strings.TrimSpace(expr)
	if zone != "" {
		loc, err := time.LoadLocation(zone)
		if err != nil {
			return time.Time{}, say.Errorf("不认得时区「%s」", zone)
		}
		after = after.In(loc)
	}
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

// StartBackground runs the Trigger ticker loop until ctx is canceled.
func (h *Hub) StartBackground(ctx context.Context) {
	noteOwnBuild(ctx, h)
	go watchPersonal(ctx, h)
	go namePersonal(ctx, h)
	go reconcileWraps(ctx, h, "")
	go watchHealth(ctx, h)
	if err := rescheduleCron(ctx, h); err != nil {
		fmt.Fprintf(os.Stderr, "alex triggers: could not move saved schedules to local time: %v\n", err)
	}
	go h.watchRepositories(ctx)
	if err := splitSpares(ctx, h); err != nil {
		fmt.Fprintf(os.Stderr, "alex: could not move which devices may have a repository: %v\n", err)
	}
	go watchSpares(ctx, h)
	go watchUpkeep(ctx, h)
	go (&ownerNotices{hub: h}).run(ctx)
	go settleAway(ctx, h)
	go watchHandover(ctx, h)
	maintenance := make(chan struct{}, 1)
	go watchPublishing(ctx, h, maintenance)
	goOnFiling(ctx, h)
	go watchUnfiled(ctx, h)
	go func() { // a device that does not answer holds this up, so it runs apart
		for tick := time.NewTicker(10 * time.Second); ; {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				leaveUnanswered(ctx, h)
				sendPicked(ctx, h)
				sendWaiting(ctx, h)
				putBackWaiting(ctx, h)
				watchMeeting(ctx, h)
				advanceParallel(ctx, h)
				tendDesk(ctx, h)
			}
		}
	}()
	// Slow consistency checks must not delay trigger or approval processing.
	if h.cfg.HomeDir != "" {
		go watchLearning(ctx, h)
		go func() {
			tick := time.NewTicker(time.Hour)
			defer tick.Stop()
			for {
				sweepForgotten(ctx, h)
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
	// A device can take seconds to report a checkout. Keep those RPCs
	// off the clock that expires approvals and fires scheduled work.
	go h.runProjectControls(ctx, maintenance)
	go func() {
		failuresSince(ctx, h)
		tick := time.NewTicker(10 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				select {
				case maintenance <- struct{}{}:
				default: // one complete scan is already pending
				}
				h.TickTriggers(ctx)
				h.drainReadyTriggers(ctx)
				h.drainPendingMissions(ctx)
				h.expireApprovals(ctx)
			}
		}
	}()
}

// Both passes use the same worker. Never race two deliveries for a checkout.
func (h *Hub) runProjectControls(ctx context.Context, maintenance <-chan struct{}) {
	recent := make(map[domain.MissionID]int)
	var check <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case mid := <-h.projectChecks:
			if recent[mid] == 0 {
				recent[mid] = quickProjectReads
			}
			if check == nil {
				check = time.After(250 * time.Millisecond)
			}
		case <-check:
			check = nil
			h.pollRecentChecks(ctx, recent)
			if len(recent) > 0 {
				check = time.After(time.Second)
			}
		case <-maintenance:
			h.tickControls(ctx)
		}
	}
}
