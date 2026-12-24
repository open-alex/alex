package hub

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/store"
)

// What a run is told beside its words stays with it when it moves or says something new.
func TestRunThatMovesStillKnowsThatNobodyIsThere(t *testing.T) {
	for _, how := range []string{"kept", "in line"} {
		for more, words := range map[string]string{"moved": "", "with new words": "提醒我交月报"} {
			t.Run(how+", "+more, func(t *testing.T) {
				h, mac := ownerDesk(t)
				setTestNow(h, evening(-30))
				speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": "每天晚上8点提醒我交周报"}, viaLocal)
				asked := mac.dispatched(1)
				asks(t, h, asked, map[string]any{"action": "schedule", "what": "do", "then": "提醒我交周报", "cron": "0 20 * * *"})
				mac.done(asked)
				settled(t, h, asked.ThreadID)
				id := only(t, h).ID
				changeTask(t, h, "PATCH", id, map[string]any{"target_node": "mac"})
				if how == "in line" {
					oneAtATime(t, h)
					chat(t, h, "先跑这个", nil)
					mac.dispatched(2)
				}
				clocked(t, h, evening(0))
				if how == "kept" {
					busy(t, h, mac.dispatched(2))
				}
				mac.away()
				nas := newStopDevice(t, h, "nas")
				fields := map[string]any{"target_node": ""}
				if words != "" {
					fields["prompt"] = words
				}
				changeTask(t, h, "PATCH", id, fields)
				if cmd := nas.dispatched(1); !strings.Contains(cmd.UserPrompt, "他不在场") {
					t.Errorf("the model gets %q", cmd.UserPrompt)
				}
			})
		}
	}
}

// A device drops off with a run, and when the task is due again another one does it.
// The first run is no news then: it was not done, and did not have to be.
func TestARunThatIsDoneAgainElsewhereIsNoNews(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(-30))
	speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": "每小时看看有没有新提交"}, viaLocal)
	asked := mac.dispatched(1)
	asks(t, h, asked, map[string]any{"action": "schedule", "what": "do", "then": "看看有没有新提交", "cron": "0 * * * *"})
	mac.done(asked)
	settled(t, h, asked.ThreadID)
	var hub awake
	minutes(t, h, &hub, 0, 0)
	mac.works(mac.dispatched(2), "cli-1")
	mac.away()
	lastSeen(t, h, mac.id, evening(5))
	nas := newStopDevice(t, h, "nas")
	minutes(t, h, &hub, 45, 61)
	again := nas.dispatched(1)
	nas.works(again, "cli-2")
	if _, err := h.store.Writer().Exec(`UPDATE instructions SET item=json_set(item,'$.processed_at',?) WHERE delivery='left'`, evening(61).UTC().Format(time.RFC3339Nano)); err != nil { // by the clock of this test
		t.Fatal(err)
	}
	minutes(t, h, &hub, 62, 66)
	nas.answers(again, "有两个新提交。")
	settled(t, h, again.ThreadID)
	minutes(t, h, &hub, 67, 72)
	runs, err := h.store.TriggerRuns(t.Context(), only(t, h).ID)
	if err != nil || !slices.ContainsFunc(runs, func(r store.TriggerRun) bool { return r.Status == "left" }) {
		t.Fatalf("no run was left behind: %+v %v", runs, err)
	}
	if said := newsIn(t, h, asked.ThreadID); len(said) != 1 || !strings.Contains(said[0], "有两个新提交。") {
		t.Errorf("he is told %q", said)
	}
}
