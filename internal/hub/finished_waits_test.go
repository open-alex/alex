package hub

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// What waited for a condition stays on record for good. The page with the scheduled
// tasks does not show it and is not sent it, and nobody looks after it again.
func TestFinishedWaitsAreLeftAlone(t *testing.T) {
	h, _ := ownerDesk(t)
	ag, _, err := h.EnsureDefaults(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	now := h.now()
	for _, kind := range []string{"condition", "cron"} {
		if _, err = h.store.CreateTrigger(t.Context(), domain.Trigger{AgentID: ag.ID, Name: kind, Kind: kind, ScheduleExpr: "0 9 * * *", Prompt: "核对线上版本", NextRunAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	names := func(path string) (out []string) {
		var v struct{ Triggers []domain.Trigger }
		if err := json.Unmarshal(webCall(t, h, "GET", path, nil, nil).Body.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		for _, tr := range v.Triggers {
			out = append(out, tr.Name)
		}
		slices.Sort(out)
		return out
	}
	if got := names("/api/v1/triggers"); !slices.Equal(got, []string{"cron"}) {
		t.Fatalf("scheduled tasks: %v", got)
	}
	if got := names("/api/v1/triggers?all=1"); !slices.Equal(got, []string{"condition", "cron"}) {
		t.Fatalf("all of them: %v", got)
	}
	ran := now.Add(-time.Minute)
	if ranLately(domain.Trigger{Kind: "condition", LastRunAt: &ran}, now) || !ranLately(domain.Trigger{Kind: "cron", LastRunAt: &ran}, now) {
		t.Fatal("only a scheduled task may have a run that still waits to begin")
	}
}
