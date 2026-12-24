package hub

import (
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// An interval counts from the last run, but not from one the owner only tried out: what is
// due while that goes on is made up for as soon as it is over.
func TestIntervalMakesUpForATrial(t *testing.T) {
	week := evening(0).AddDate(0, 0, 7)
	for name, end := range map[string]func(*testing.T, *Hub, *stopDevice, protocol.DispatchCommandParams){
		"done": func(_ *testing.T, _ *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams) { mac.done(cmd) },
		"failed": func(_ *testing.T, _ *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams) {
			mac.failed(cmd, domain.ErrAPI5xx)
		},
		"stopped": func(t *testing.T, h *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams) {
			mustStop(t, h, cmd.ThreadID, "停止")
			mac.killed(cmd)
		},
	} {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			setTestNow(h, evening(0))
			id := newTask(t, h, map[string]any{"name": "周报", "kind": "interval", "schedule_expr": "168h", "prompt": "写周报"})
			setTestNow(h, week.Add(-2*time.Minute))
			pressed(t, h, id)
			trial := mac.dispatched(1)
			for _, d := range []time.Duration{0, time.Minute} {
				if n := clocked(t, h, week.Add(d)); n != 0 {
					t.Fatalf("%d runs beside the trial", n)
				}
			}
			if got := listed(t, h, id); !got.NextRunAt.Equal(week) || got.CoalescedCount != 0 || got.Waiting == "" {
				t.Errorf("next at %s, %d left out, waiting %q", got.NextRunAt, got.CoalescedCount, got.Waiting)
			}
			if w := webCall(t, h, "POST", "/api/v1/triggers/"+string(id)+"/fire", nil, nil); !strings.Contains(w.Body.String(), `"again":true`) {
				t.Errorf("pressed meanwhile, it says %s", w.Body)
			}
			end(t, h, mac, trial)
			settled(t, h, trial.ThreadID)
			at := week.Add(2 * time.Minute)
			if n := clocked(t, h, at); n != 1 {
				t.Fatalf("%d runs once the trial is over", n)
			}
			mac.done(mac.dispatched(2))
			if got := listed(t, h, id); !got.NextRunAt.Equal(at.AddDate(0, 0, 7)) {
				t.Errorf("then at %s", got.NextRunAt)
			}
		})
	}
}
