package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/hub"
)

// The local time zone is read once at process start, so every zone runs these cases in its own process.
func TestTriggersFollowHostClock(t *testing.T) {
	const key = "ALEX_TEST_HOST_ZONE"
	zone := os.Getenv(key)
	if zone == "" {
		for _, zone := range []string{"UTC", "Asia/Shanghai", "Asia/Kolkata", "America/New_York"} {
			t.Run(zone, func(t *testing.T) {
				cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestTriggersFollowHostClock$")
				cmd.Env = append(os.Environ(), "TZ="+zone, key+"="+zone)
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%v\n%s", err, out)
				}
			})
		}
		return
	}

	loc, err := time.LoadLocation(zone)
	if err != nil {
		t.Fatal(err)
	}
	at := func(s string) time.Time {
		t.Helper()
		v, err := time.ParseInLocation("2006-01-02 15:04", s, loc)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	setup := func(t *testing.T, now string) *Sandbox {
		sb := NewSandbox(t, 2, false)
		setHostClock(sb, at(now))
		if _, err := sb.Hub.UpdateModelTier(sb.Ctx, "fast", domain.ModelTier{
			ID: "fast", Name: "fast", Candidates: []domain.ModelCandidate{{Harness: domain.HarnessFake}},
		}); err != nil {
			t.Fatal(err)
		}
		return sb
	}

	t.Run("daily brief runs once at nine local time", func(t *testing.T) {
		sb := setup(t, "2026-12-22 21:00")
		createTrigger(sb, "晨报", "cron", "0 9 * * *")
		if got, want := listedNextRun(sb, "晨报"), at("2026-12-23 09:00").Format(time.RFC3339); got != want {
			t.Fatalf("listed next run = %s, want %s", got, want)
		}
		setHostClock(sb, at("2026-12-23 08:59"))
		if n := sb.Hub.TickTriggers(sb.Ctx); n != 0 {
			t.Fatalf("fired %d before nine", n)
		}
		setHostClock(sb, at("2026-12-23 09:00"))
		if n := sb.Hub.TickTriggers(sb.Ctx); n != 1 {
			t.Fatalf("fired %d at nine, want 1", n)
		}
		if n := sb.Hub.TickTriggers(sb.Ctx); n != 0 {
			t.Fatalf("fired %d more for the same nine o'clock", n)
		}
		if got, want := listedNextRun(sb, "晨报"), at("2026-12-24 09:00").Format(time.RFC3339); got != want {
			t.Fatalf("next run after firing = %s, want %s", got, want)
		}
	})

	t.Run("one-off reminder takes a local date and time", func(t *testing.T) {
		sb := setup(t, "2026-12-22 21:00")
		createTrigger(sb, "交周报", "once", "2026-12-23 20:00")
		if got, want := listedNextRun(sb, "交周报"), at("2026-12-23 20:00").Format(time.RFC3339); got != want {
			t.Fatalf("listed next run = %s, want %s", got, want)
		}
	})

	t.Run("restart moves upcoming runs to local time and keeps overdue ones", func(t *testing.T) {
		sb := setup(t, "2026-12-22 21:00")
		ag, _, err := sb.Hub.EnsureDefaults(sb.Ctx)
		if err != nil {
			t.Fatal(err)
		}
		// Nine o'clock as older versions saved it, in UTC. The clock sits between the two in every zone.
		missed := time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)
		ahead := time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)
		saved := []struct {
			name, kind, expr string
			next, want       time.Time
			id               domain.TriggerID
		}{
			{name: "upcoming", kind: "cron", expr: "0 9 * * *", next: ahead, want: at("2026-12-23 09:00")},
			{name: "overdue", kind: "cron", expr: "0 9 * * *", next: missed, want: missed},
			{name: "every", kind: "cron", expr: "@every 24h", next: ahead, want: ahead},
			{name: "interval", kind: "interval", expr: "24h", next: ahead, want: ahead},
			{name: "interval every", kind: "interval", expr: "@every 24h", next: ahead, want: ahead},
			{name: "interval midnight", kind: "interval", expr: "@daily", next: ahead, want: at("2026-12-23 00:00")},
			{name: "once", kind: "once", expr: ahead.Format(time.RFC3339), next: ahead, want: ahead},
		}
		for i, tc := range saved {
			tr, err := sb.Store.CreateTrigger(sb.Ctx, domain.Trigger{
				AgentID: ag.ID, Name: tc.name, Kind: tc.kind, ScheduleExpr: tc.expr, Prompt: tc.name, Tier: "fast", Enabled: true, NextRunAt: tc.next,
			})
			if err != nil {
				t.Fatal(err)
			}
			saved[i].id = tr.ID
		}
		ctx, stop := context.WithCancel(sb.Ctx)
		sb.Hub.StartBackground(ctx)
		stop()
		for _, tc := range saved {
			if got, err := sb.Store.GetTrigger(sb.Ctx, tc.id); err != nil || !got.NextRunAt.Equal(tc.want) {
				t.Errorf("%s: next run after restart = %s, want %s (%v)", tc.name, got.NextRunAt.In(loc), tc.want.In(loc), err)
			}
		}
		if n := sb.Hub.TickTriggers(sb.Ctx); n != 1 {
			t.Errorf("caught up %d runs after restart, want only the overdue one", n)
		}
	})

	t.Run("daily cost resets at local midnight", func(t *testing.T) {
		sb := setup(t, "2026-12-22 00:10")
		if _, err := sb.Hub.UpdateBudgetConfig(sb.Ctx, hub.BudgetConfig{DailyCostLimitUSD: 1}); err != nil {
			t.Fatal(err)
		}
		if st, _ := sb.Hub.RecordTurnUsageAccounting(sb.Ctx, true, 2); !st.Paused {
			t.Fatalf("over the limit but not paused: %+v", st)
		}
		setHostClock(sb, at("2026-12-22 23:50"))
		if st := sb.Hub.GetBudgetStatus(sb.Ctx); !st.Paused || st.DailySpendUSD != 2 {
			t.Fatalf("daily cost reset before the local day ended: %+v", st)
		}
		setHostClock(sb, at("2026-12-23 00:10"))
		if st := sb.Hub.GetBudgetStatus(sb.Ctx); st.Paused || st.DailySpendUSD != 0 {
			t.Fatalf("daily cost kept after local midnight: %+v", st)
		}
	})
}

func setHostClock(sb *Sandbox, now time.Time) {
	sb.Hub.SetClock(func() time.Time { return now })
}

func createTrigger(sb *Sandbox, name, kind, expr string) {
	sb.T.Helper()
	body, _ := json.Marshal(map[string]any{"name": name, "kind": kind, "schedule_expr": expr, "prompt": name, "tier": "fast", "enabled": true})
	req, err := http.NewRequest(http.MethodPost, sb.HTTP.URL+"/api/v1/triggers", bytes.NewReader(body))
	if err != nil {
		sb.T.Fatal(err)
	}
	req.Header.Set("Origin", sb.HTTP.URL)
	req.Header.Set("X-Alex-Web", "1") // the owner's page on this machine
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		sb.T.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		sb.T.Fatalf("create %s (%s) returned %d", name, expr, res.StatusCode)
	}
}

// listedNextRun returns the raw text the page receives, UTC offset included.
func listedNextRun(sb *Sandbox, name string) string {
	sb.T.Helper()
	res, err := http.Get(sb.HTTP.URL + "/api/v1/triggers")
	if err != nil {
		sb.T.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	var out struct {
		Triggers []struct {
			Name string `json:"name"`
			Next string `json:"next_run_at"`
		} `json:"triggers"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		sb.T.Fatal(err)
	}
	for _, tr := range out.Triggers {
		if tr.Name == name {
			return tr.Next
		}
	}
	sb.T.Fatalf("%s is not listed", name)
	return ""
}
