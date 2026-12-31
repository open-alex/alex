package hub

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// Each case starts at after and checks the following runs one by one.
func TestCronNextInLocalTime(t *testing.T) {
	for _, tc := range []struct {
		name, zone, expr, after string
		want                    []string
	}{
		{"daily", "UTC", "0 9 * * *", "2026-12-22T21:00:00Z",
			[]string{"2026-12-23T09:00:00Z", "2026-12-24T09:00:00Z"}},
		{"daily", "Asia/Shanghai", "0 9 * * *", "2026-12-22T21:00:00+08:00",
			[]string{"2026-12-23T09:00:00+08:00", "2026-12-24T09:00:00+08:00"}},
		{"daily", "Asia/Kolkata", "0 9 * * *", "2026-12-22T21:00:00+05:30",
			[]string{"2026-12-23T09:00:00+05:30", "2026-12-24T09:00:00+05:30"}},
		{"daily", "America/New_York", "0 9 * * *", "2026-12-22T21:00:00-05:00",
			[]string{"2026-12-23T09:00:00-05:00", "2026-12-24T09:00:00-05:00"}},

		// Monday and the 1st in local time, while UTC is still on the day before.
		{"monday night", "Asia/Shanghai", "30 1 * * 1", "2026-12-22T21:00:00+08:00",
			[]string{"2026-12-28T01:30:00+08:00", "2027-01-04T01:30:00+08:00"}},
		{"first of the month", "Asia/Shanghai", "0 1 1 * *", "2026-12-22T21:00:00+08:00",
			[]string{"2027-01-01T01:00:00+08:00", "2027-02-01T01:00:00+08:00"}},

		{"hourly", "Asia/Kolkata", "@hourly", "2026-12-22T21:10:00+05:30",
			[]string{"2026-12-22T22:00:00+05:30", "2026-12-22T23:00:00+05:30", "2026-12-23T00:00:00+05:30"}},
		{"midnight", "Asia/Shanghai", "@daily", "2026-12-22T21:00:00+08:00",
			[]string{"2026-12-23T00:00:00+08:00", "2026-12-24T00:00:00+08:00"}},
		{"every", "Asia/Shanghai", "@every 90m", "2026-12-22T21:10:00+08:00",
			[]string{"2026-12-22T22:40:00+08:00"}},

		{"daily across DST start", "America/New_York", "0 9 * * *", "2026-03-07T10:00:00-05:00",
			[]string{"2026-03-08T09:00:00-04:00", "2026-03-09T09:00:00-04:00"}},
		{"daily across DST end", "America/New_York", "0 9 * * *", "2026-10-31T10:00:00-04:00",
			[]string{"2026-11-01T09:00:00-05:00", "2026-11-02T09:00:00-05:00"}},
		{"skipped time runs one hour later", "America/New_York", "30 2 * * *", "2026-03-07T10:00:00-05:00",
			[]string{"2026-03-08T03:30:00-04:00", "2026-03-09T02:30:00-04:00"}},
		{"skipped time runs one hour later", "Europe/Berlin", "30 2 * * *", "2026-03-28T10:00:00+01:00",
			[]string{"2026-03-29T03:30:00+02:00", "2026-03-30T02:30:00+02:00"}},
		{"repeated time runs once", "America/New_York", "30 1 * * *", "2026-10-31T10:00:00-04:00",
			[]string{"2026-11-01T01:30:00-04:00", "2026-11-02T01:30:00-05:00"}},
		{"hourly keeps running in the repeated hour", "America/New_York", "0 * * * *", "2026-11-01T00:30:00-04:00",
			[]string{"2026-11-01T01:00:00-04:00", "2026-11-01T01:00:00-05:00", "2026-11-01T02:00:00-05:00"}},
		{"day without midnight", "America/Santiago", "0 0 6 9 *", "2026-09-01T10:00:00-04:00",
			[]string{"2026-09-06T01:00:00-03:00"}},
	} {
		t.Run(tc.zone+"/"+tc.name, func(t *testing.T) {
			loc, err := time.LoadLocation(tc.zone)
			if err != nil {
				t.Fatal(err)
			}
			at, err := time.Parse(time.RFC3339, tc.after)
			if err != nil {
				t.Fatal(err)
			}
			at = at.In(loc)
			for _, want := range tc.want {
				if at, err = ParseCronNext(tc.expr, at); err != nil {
					t.Fatal(err)
				}
				if got := at.Format(time.RFC3339); got != want {
					t.Fatalf("%s: got %s, want %s", tc.expr, got, want)
				}
			}
		})
	}
}

func schedule(t *testing.T, h *Hub, method, path string, body any) (domain.Trigger, int, string) {
	t.Helper()
	var tr domain.Trigger
	w := webCall(t, h, method, "/api/v1/triggers"+path, body, nil)
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &tr); err != nil {
			t.Fatal(err)
		}
	}
	return tr, w.Code, strings.TrimSpace(w.Body.String())
}

func scheduled(t *testing.T, h *Hub, kind, expr string) domain.Trigger {
	t.Helper()
	tr, code, said := schedule(t, h, "POST", "", domain.Trigger{Name: "巡检", Kind: kind, ScheduleExpr: expr, Prompt: "巡检服务", Tier: "workhorse", Enabled: true})
	if code != http.StatusOK {
		t.Fatalf("%s %q: %d %s", kind, expr, code, said)
	}
	return tr
}

// Turning a schedule back on, or changing it, counts from now. What it missed
// while it was off is not made up for.
func TestScheduleCountsFromWhenItIsTurnedOn(t *testing.T) {
	h, mac := ownerDesk(t)
	monday := time.Date(2026, 12, 21, 21, 0, 0, 0, time.Local)
	thursday := monday.Add(72 * time.Hour)
	nine := time.Date(2026, 12, 25, 9, 0, 0, 0, time.Local)
	restored := func(tr domain.Trigger) {
		tr.Enabled, tr.PausedByRestore = false, true
		if err := h.store.UpdateTrigger(t.Context(), tr); err != nil {
			t.Fatal(err)
		}
	}
	for name, back := range map[string]func(domain.Trigger) (domain.Trigger, int, string){
		"turned on": func(tr domain.Trigger) (domain.Trigger, int, string) {
			schedule(t, h, "PATCH", "/"+string(tr.ID), map[string]any{"enabled": false})
			setTestNow(h, thursday)
			return schedule(t, h, "PATCH", "/"+string(tr.ID), map[string]any{"enabled": true})
		},
		"resumed after a restore": func(tr domain.Trigger) (domain.Trigger, int, string) {
			restored(tr)
			setTestNow(h, thursday)
			return schedule(t, h, "POST", "/"+string(tr.ID)+"/resume", nil)
		},
		"another kind": func(tr domain.Trigger) (domain.Trigger, int, string) {
			setTestNow(h, thursday)
			return schedule(t, h, "PATCH", "/"+string(tr.ID), map[string]any{"kind": "once", "schedule_expr": "2026-12-25 09:00"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			setTestNow(h, monday)
			got, code, said := back(scheduled(t, h, "cron", "0 9 * * *"))
			if code != http.StatusOK || !got.Enabled || got.PausedByRestore || !got.NextRunAt.Equal(nine) {
				t.Fatalf("%d %s %+v", code, said, got)
			}
			if n := h.TickTriggers(t.Context()); n != 0 {
				t.Fatalf("made up for %d runs", n)
			}
		})
	}

	// Changing only the words does not put an interval off.
	setTestNow(h, monday)
	tr := scheduled(t, h, "interval", "2h")
	setTestNow(h, monday.Add(time.Hour))
	if got, code, said := schedule(t, h, "PATCH", "/"+string(tr.ID), map[string]any{"prompt": "再查一遍", "kind": "interval", "schedule_expr": "2h", "enabled": true}); code != http.StatusOK || !got.NextRunAt.Equal(monday.Add(2*time.Hour)) {
		t.Fatalf("%d %s %+v", code, said, got)
	}

	// A one-off whose time has passed needs a new time first.
	setTestNow(h, monday)
	once := scheduled(t, h, "once", "2026-12-22 20:00")
	schedule(t, h, "PATCH", "/"+string(once.ID), map[string]any{"enabled": false})
	setTestNow(h, thursday)
	if _, code, said := schedule(t, h, "PATCH", "/"+string(once.ID), map[string]any{"enabled": true}); code != http.StatusBadRequest || !strings.Contains(said, "已经过了") {
		t.Fatalf("%d %s", code, said)
	}
	restored(once)
	if _, code, said := schedule(t, h, "POST", "/"+string(once.ID)+"/resume", nil); code != http.StatusBadRequest || !strings.Contains(said, "已经过了") {
		t.Fatalf("%d %s", code, said)
	}
	if got, _ := h.store.GetTrigger(t.Context(), once.ID); got.Enabled || !got.PausedByRestore {
		t.Fatalf("refused and yet changed: %+v", got)
	}
	if n := mac.count(protocol.MethodDispatchCommand); n != 0 {
		t.Fatalf("%d runs", n)
	}
}

// A time nobody can read is refused, and what was saved before stays.
func TestUnreadableTimeIsRefused(t *testing.T) {
	h := newTestHub(t)
	setTestNow(h, time.Date(2026, 12, 21, 21, 0, 0, 0, time.Local))
	t.Cleanup(func() { say.Use("") })
	for _, bad := range []struct{ kind, expr, zh, en string }{
		{"cron", "每天九点", "看不懂", "can’t read"},
		{"cron", "0 25 * * *", "看不懂", "can’t read"},
		{"cron", "0 9 30 2 *", "一年内", "within a year"},
		{"interval", "一会儿", "看不懂", "can’t read"},
		{"once", "明天", "单次时间要写成", "Write a single time as"},
		{"once", "2026-12-20 20:00", "已经过了", "has passed"},
		{"event", "", "只能按时间", "only by time"},
		{"webhook", "", "只能按时间", "only by time"},
	} {
		tr := scheduled(t, h, "cron", "0 9 * * *")
		for lang, want := range map[string]string{"": bad.zh, "en": bad.en} {
			say.Use(lang)
			if _, code, said := schedule(t, h, "PATCH", "/"+string(tr.ID), map[string]any{"name": "改过", "kind": bad.kind, "schedule_expr": bad.expr}); code != http.StatusBadRequest || !strings.Contains(said, want) {
				t.Errorf("edit %s %q: %d %s", bad.kind, bad.expr, code, said)
			}
			if _, code, said := schedule(t, h, "POST", "", domain.Trigger{Kind: bad.kind, ScheduleExpr: bad.expr, Prompt: "x", Enabled: true}); code != http.StatusBadRequest || !strings.Contains(said, want) {
				t.Errorf("create %s %q: %d %s", bad.kind, bad.expr, code, said)
			}
		}
		say.Use("")
		if got, _ := h.store.GetTrigger(t.Context(), tr.ID); got.Name != tr.Name || got.Kind != tr.Kind || got.ScheduleExpr != tr.ScheduleExpr || !got.NextRunAt.Equal(tr.NextRunAt) {
			t.Errorf("%s %q changed %+v", bad.kind, bad.expr, got)
		}
	}
}

// Earlier versions kept such a time and then ran the task every hour.
func TestSavedUnreadableTimeStopsTheTask(t *testing.T) {
	h, mac := ownerDesk(t)
	now := time.Date(2026, 12, 21, 21, 0, 0, 0, time.Local)
	setTestNow(h, now)
	ag, _, err := h.EnsureDefaults(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	tr, err := h.store.CreateTrigger(t.Context(), domain.Trigger{AgentID: ag.ID, Name: "巡检", Kind: "cron", ScheduleExpr: "每天九点", Prompt: "巡检服务", Tier: "workhorse", Enabled: true, NextRunAt: now})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		h.TickTriggers(t.Context())
	}
	got, _ := h.store.GetTrigger(t.Context(), tr.ID)
	if got.Enabled || !strings.Contains(got.LastError, "看不懂") || mac.count(protocol.MethodDispatchCommand) != 0 {
		t.Fatalf("%+v", got)
	}
}

// Nothing ever set off an "event". Those an earlier version let the owner make
// stay, say that they never run by themselves, and can be run by hand.
func TestEventTaskRunsOnlyByHand(t *testing.T) {
	h, mac := ownerDesk(t)
	ag, _, err := h.EnsureDefaults(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	tr, err := h.store.CreateTrigger(t.Context(), domain.Trigger{AgentID: ag.ID, Name: "构建失败", Kind: "event", EventTopic: "ci.failed", Prompt: "查构建", Tier: "workhorse", Enabled: true, PausedByRestore: true})
	if err != nil {
		t.Fatal(err)
	}
	var listed struct {
		Triggers []domain.Trigger `json:"triggers"`
	}
	if err := json.Unmarshal(webCall(t, h, "GET", "/api/v1/triggers", nil, nil).Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Triggers) != 1 || listed.Triggers[0].Enabled {
		t.Fatalf("counts as running by itself: %+v", listed.Triggers)
	}
	if n := h.TickTriggers(t.Context()); n != 0 {
		t.Fatalf("%d runs", n)
	}
	if w := webCall(t, h, "POST", "/api/v1/triggers/"+string(tr.ID)+"/fire", nil, nil); w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	mac.dispatched(1)
	if w := webCall(t, h, "DELETE", "/api/v1/triggers/"+string(tr.ID), nil, nil); w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// A task set to go on in its last conversation finds it again however much was
// said elsewhere since, and nobody sorts its words like a sentence of the owner's.
func TestScheduledTaskGoesOnInItsOwnConversation(t *testing.T) {
	h, mac := ownerDesk(t)
	runs := 0
	fire := func(name string, id domain.TriggerID) domain.ThreadID {
		t.Helper()
		if _, _, err := h.FireTriggerByID(t.Context(), id); err != nil {
			t.Fatal(err)
		}
		runs++
		mac.rest(runs)
		list, err := h.store.ListThreads(t.Context(), 1)
		if err != nil || len(list) != 1 {
			t.Fatal(name, err)
		}
		return list[0].ID
	}
	own := func(name, mode string) domain.TriggerID {
		tr, code, said := schedule(t, h, "POST", "", domain.Trigger{Name: name, Kind: "cron", ScheduleExpr: "0 9 * * *", Prompt: "巡检服务", Tier: "workhorse", Mode: mode, Enabled: true})
		if code != http.StatusOK {
			t.Fatal(code, said)
		}
		return tr.ID
	}
	goesOn, other, anew := own("接着", "enqueue"), own("另一个", "enqueue"), own("新开", "new_session")
	a, b, c := fire("接着", goesOn), fire("另一个", other), fire("新开", anew)
	for range 25 {
		chat(t, h, "巡检服务", map[string]string{"harness": "cc"})
		runs++
		mac.rest(runs)
	}
	if again := fire("接着", goesOn); again != a || a == b {
		t.Errorf("went to %s, last time it was %s", again, a)
	}
	if again := fire("新开", anew); again == c {
		t.Error("did not open a new conversation")
	}
	taken, err := h.store.GetLatestSessionByThread(t.Context(), a)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.store.UpdateSessionStatusOnly(t.Context(), taken.ID, domain.SessionDetachedExternal); err != nil {
		t.Fatal(err)
	}
	if again := fire("接着", goesOn); again == a {
		t.Error("spoke into a conversation the owner took over in a terminal")
	}
	if routes, err := h.store.RecentRoutes(t.Context(), 100); err != nil || len(routes) != 0 {
		t.Errorf("sorted like the owner's own words: %+v %v", routes, err)
	}
}

// Trying a one-off out early does not use up the time it was set for.
func TestOneOffStillRunsAtItsTimeAfterATrial(t *testing.T) {
	due := time.Date(2026, 12, 22, 20, 0, 0, 0, time.Local)
	for name, tc := range map[string]struct {
		early time.Duration // how long before its time it is run by hand
		going bool          // and it has not ended when the time comes
		runs  int
	}{
		"tried and done":             {early: time.Hour, runs: 2},
		"tried, still going":         {early: time.Minute, going: true, runs: 2},
		"run by hand after its time": {early: -time.Minute, runs: 1},
	} {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			setTestNow(h, due.Add(-24*time.Hour))
			tr := scheduled(t, h, "once", "2026-12-22 20:00")
			schedule(t, h, "PATCH", "/"+string(tr.ID), map[string]any{"coalesce_key": "nightly"})
			setTestNow(h, due.Add(-tc.early))
			tried, _, err := h.FireTriggerByID(t.Context(), tr.ID)
			if err != nil || tried.Enabled != (tc.early > 0) || !tried.NextRunAt.Equal(due) {
				t.Fatalf("after the trial: %+v %v", tried, err)
			}
			tick := func() {
				h.TickTriggers(t.Context())
				h.drainReadyTriggers(t.Context())
			}
			if tc.going {
				setTestNow(h, due)
				tick()
			}
			mac.rest(1)
			setTestNow(h, due.Add(time.Second))
			waitForCondition(t, 5*time.Second, func() bool {
				tick()
				return mac.count(protocol.MethodDispatchCommand) >= tc.runs
			}, "it did not run at its time")
			mac.rest(tc.runs)
			setTestNow(h, due.Add(time.Hour))
			for range 10 {
				tick()
				time.Sleep(10 * time.Millisecond)
			}
			if got, _ := h.store.GetTrigger(t.Context(), tr.ID); got.Enabled || mac.count(protocol.MethodDispatchCommand) != tc.runs {
				t.Fatalf("ran %d times, want %d: %+v", mac.count(protocol.MethodDispatchCommand), tc.runs, got)
			}
		})
	}
}

// One switch holds all schedules and leaves the switch of each alone, also when Alex is
// started anew. What came due meanwhile is not made up for.
func TestAllSchedulesArePausedAtOnce(t *testing.T) {
	h, mac := ownerDesk(t)
	monday := time.Date(2026, 12, 21, 21, 0, 0, 0, time.Local)
	setTestNow(h, monday)
	pause := func(on bool) {
		t.Helper()
		if w := webCall(t, h, "PUT", "/api/v1/triggers/paused", map[string]any{"paused": on}, nil); w.Code != http.StatusOK {
			t.Fatal(w.Code, w.Body)
		}
	}
	get := func(tr domain.Trigger) domain.Trigger {
		t.Helper()
		got, err := h.store.GetTrigger(t.Context(), tr.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	daily, often := scheduled(t, h, "cron", "0 9 * * *"), scheduled(t, h, "interval", "10m")
	soon, later := scheduled(t, h, "once", "2026-12-22 09:00"), scheduled(t, h, "once", "2026-12-25 09:00")
	off := scheduled(t, h, "cron", "0 9 * * *")
	schedule(t, h, "PATCH", "/"+string(off.ID), map[string]any{"enabled": false})

	pause(true)
	h = rebootHub(t, h, mac)
	setTestNow(h, monday)
	if w := webCall(t, h, "PUT", "/api/v1/triggers/paused", map[string]any{}, nil); w.Code != http.StatusBadRequest {
		t.Fatalf("a request that says nothing: %d", w.Code)
	}
	thursday := monday.Add(72 * time.Hour)
	setTestNow(h, thursday)
	if err := rescheduleCron(t.Context(), h); err != nil { // as when the Hub starts
		t.Fatal(err)
	}
	h.TickTriggers(t.Context())
	h.drainReadyTriggers(t.Context())
	if _, code, said := schedule(t, h, "POST", "/"+string(daily.ID)+"/fire", nil); code != http.StatusBadRequest || !strings.Contains(said, "全部暂停着") {
		t.Fatalf("%d %s", code, said)
	}
	for _, tr := range []domain.Trigger{daily, often, soon, later, off} {
		if got := get(tr); got.RunCount != 0 || got.Enabled != (tr.ID != off.ID) || got.State.Fault != nil {
			t.Fatalf("it did something while all were paused: %+v", got)
		}
	}

	pause(false)
	if n := h.TickTriggers(t.Context()); n != 0 {
		t.Fatalf("made up for %d runs", n)
	}
	nine := time.Date(2026, 12, 25, 9, 0, 0, 0, time.Local)
	for tr, want := range map[domain.TriggerID]time.Time{daily.ID: nine, often.ID: thursday.Add(10 * time.Minute), later.ID: nine} {
		if got := get(domain.Trigger{ID: tr}); !got.Enabled || !got.NextRunAt.Equal(want) || got.LastError != "" {
			t.Fatalf("%+v, want it at %s", got, want)
		}
	}
	if got := get(soon); got.Enabled || !strings.Contains(got.LastError, "全部暂停着") {
		t.Fatalf("a time that is over: %+v", got)
	}
	if get(off).Enabled {
		t.Fatal("one that was off is on")
	}
	setTestNow(h, thursday.Add(10*time.Minute))
	if n := h.TickTriggers(t.Context()); n != 1 {
		t.Fatalf("%d began after that", n)
	}
	mac.dispatched(1)
}
