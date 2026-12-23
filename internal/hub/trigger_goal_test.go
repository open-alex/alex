package hub

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

func dutyGoal(t *testing.T, h *Hub) domain.MissionID {
	t.Helper()
	ag, _, err := h.EnsureDefaults(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	m, _, err := h.store.CreateMission(t.Context(), domain.Mission{Title: "值班手册", AgentID: ag.ID}, "整理值班手册", nil, nil, "owner")
	if err != nil {
		t.Fatal(err)
	}
	return m.ID
}

func setGoal(t *testing.T, h *Hub, id domain.MissionID, status domain.MissionStatus) {
	t.Helper()
	if err := h.store.UpdateMissionStatus(t.Context(), id, status); err != nil {
		t.Fatal(err)
	}
}

// ended checks that a task is off because its goal is closed, and that the owner is told
// so once, however often anybody looks.
func ended(t *testing.T, h *Hub, id domain.TriggerID, later ...time.Time) {
	t.Helper()
	news := map[string]bool{}
	for _, at := range later {
		if n := clocked(t, h, at); n != 0 {
			t.Fatalf("%d runs at %s", n, at)
		}
		list, err := missedRuns(t.Context(), h, time.Time{})
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range list {
			news[c.id] = true
			if c.label != "已停用" || !strings.Contains(c.why, "「值班手册」已经结束") || !strings.Contains(c.next, "重新打开") {
				t.Errorf("the owner reads %s: %s. %s", c.label, c.why, c.next)
			}
		}
	}
	if len(news) != 1 {
		t.Errorf("told %d times: %v", len(news), news)
	}
	if got := listed(t, h, id); got.Enabled || got.Waiting != "" || !strings.Contains(got.LastError, "「值班手册」已经结束，这个任务已停用") {
		t.Errorf("enabled=%v waits for %q, %q", got.Enabled, got.Waiting, got.LastError)
	}
}

// A task works for a goal, itself or through the conversation it goes on in. Once that is
// closed the task is turned off when it comes due, which the owner is told once, wherever
// its device is. If he opens the goal again he turns the task on himself.
func TestTaskOfAClosedGoalIsTurnedOff(t *testing.T) {
	for _, c := range []struct {
		kind, at string
		talk     bool // only its conversation belongs to the goal
	}{{"once", "2026-12-23 20:00", false}, {"cron", "0 20 * * *", false}, {"interval", "30m", false}, {"cron", "0 20 * * *", true}} {
		for _, status := range []domain.MissionStatus{domain.MissionCompleted, domain.MissionArchived} {
			t.Run(fmt.Sprintf("%s %s, by its conversation: %v", c.kind, status, c.talk), func(t *testing.T) {
				h, mac := ownerDesk(t)
				setTestNow(h, evening(-30))
				goal, turns := dutyGoal(t, h), 0
				fields := map[string]any{"kind": c.kind, "schedule_expr": c.at, "mission_id": goal}
				if c.talk {
					delete(fields, "mission_id")
					fields["mode"] = "enqueue"
				}
				id := newTask(t, h, fields)
				if c.talk {
					if _, _, err := h.FireTriggerByID(t.Context(), id); err != nil {
						t.Fatal(err)
					}
					cmd := mac.dispatched(1)
					mac.done(cmd)
					settled(t, h, cmd.ThreadID)
					if ok, err := h.store.LinkMissionThread(t.Context(), goal, cmd.ThreadID); err != nil || !ok {
						t.Fatal(ok, err)
					}
					turns = 1
				}
				setGoal(t, h, goal, status)
				clocked(t, h, evening(-10))
				if got := listed(t, h, id); !got.Enabled {
					t.Fatal("off before its time")
				}
				mac.away()
				ended(t, h, id, evening(0), evening(2), evening(30), evening(1).Add(24*time.Hour), evening(1).Add(48*time.Hour))

				turnOn := func() (int, string) {
					at := c.at
					if c.kind == "once" {
						at = "2026-12-26 20:00"
					}
					_, code, said := schedule(t, h, "PATCH", "/"+string(id), map[string]any{"enabled": true, "schedule_expr": at})
					return code, said
				}
				if code, said := turnOn(); code != http.StatusBadRequest || !strings.Contains(said, "先重新打开这件事项") {
					t.Errorf("turned on though it is closed: %d %s", code, said)
				}
				if w := webCall(t, h, "POST", "/api/v1/triggers/"+string(id)+"/fire", nil, nil); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "「值班手册」已经结束，它的定时任务不再执行") {
					t.Errorf("begun by hand: %d %s", w.Code, w.Body)
				}
				setGoal(t, h, goal, domain.MissionActive)
				mac.connect()
				if n := clocked(t, h, evening(5).Add(48*time.Hour)); n != 0 || listed(t, h, id).Enabled {
					t.Errorf("%d runs, though the owner has not turned it on", n)
				}
				mac.noMore(turns)
				if code, said := turnOn(); code != http.StatusOK {
					t.Fatalf("%d %s", code, said)
				}
				if n := clocked(t, h, evening(1).Add(72*time.Hour)); n != 1 {
					t.Errorf("%d runs after he turned it on", n)
				}
			})
		}
	}
}

// The goal is closed while what its task has said waits for the device, or for a limit to
// be over. That is not done any more either.
func TestRunThatWaitsEndsWithItsGoal(t *testing.T) {
	for _, kind := range []string{"once", "cron"} {
		t.Run(kind+" for its device", func(t *testing.T) {
			h, mac, id, thread := keptWaiting(t, kind)
			goal := dutyGoal(t, h)
			if _, err := h.store.Writer().Exec(`UPDATE triggers SET mission_id=?`, goal); err != nil {
				t.Fatal(err)
			}
			setGoal(t, h, goal, domain.MissionCompleted)
			ended(t, h, id, evening(1), evening(3))
			sendWaiting(t.Context(), h)
			mac.noMore(1)
			if said := openThread(t, h, thread).said(); !strings.Contains(said, "没有开始：「值班手册」已经结束。") {
				t.Errorf("the conversation does not say so:\n%s", said)
			}
		})
	}
	// The device can take it again before anybody has looked at the task.
	for _, byHand := range []bool{false, true} {
		t.Run(fmt.Sprintf("for its device, which is faster, begun by hand: %v", byHand), func(t *testing.T) {
			h, mac := ownerDesk(t)
			setTestNow(h, evening(-30))
			goal := dutyGoal(t, h)
			id := newTask(t, h, map[string]any{"kind": "cron", "schedule_expr": "0 20 * * *", "mission_id": goal})
			if byHand {
				if _, _, err := h.FireTriggerByID(t.Context(), id); err != nil {
					t.Fatal(err)
				}
			} else {
				clocked(t, h, evening(0))
			}
			cmd := mac.dispatched(1)
			turnedAway(t.Context(), h, cmd.CommandID, &protocol.WireError{Code: protocol.CodeBusy, Message: "busy"})
			setGoal(t, h, goal, domain.MissionCompleted)
			sendWaiting(t.Context(), h)
			mac.noMore(1)
			if !byHand { // or the task is not due and stays on until then
				clocked(t, h, evening(1))
			}
			if said := openThread(t, h, cmd.ThreadID).said(); !strings.Contains(said, "没有开始：「值班手册」已经结束。") {
				t.Errorf("the conversation does not say so:\n%s", said)
			}
			if list := must(h.store.Followups(t.Context(), cmd.ThreadID)); len(list) != 0 {
				t.Errorf("still waits: %+v", list)
			}
		})
	}
	t.Run("once for a limit", func(t *testing.T) {
		r := remind(t, false, "")
		goal := dutyGoal(t, r.h)
		r.limit(r.first)
		clocked(t, r.h, r.at)
		if ok, err := r.h.store.LinkMissionThread(t.Context(), goal, r.first.ThreadID); err != nil || !ok {
			t.Fatal(ok, err)
		}
		p, err := r.h.progress(t.Context())
		if err != nil || strings.Contains(fmt.Sprint(p.Owner), "额度不足") {
			t.Errorf("the page asks the owner to do something about it: %+v %v", p.Owner, err)
		}
		setGoal(t, r.h, goal, domain.MissionCompleted)
		ended(t, r.h, r.id, evening(1), evening(40), evening(1).Add(24*time.Hour))
		r.mac.noMore(1)
	})
}

// A task met a limit in one of its conversations, which the owner made part of a goal and
// closed. The task is not for that goal: it goes on in another conversation.
func TestTaskAtItsLimitLeavesAClosedGoalAlone(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(0))
	newTask(t, h, nil)
	clocked(t, h, evening(15))
	first := mac.dispatched(1)
	mac.failed(first, domain.ErrRateLimit)
	settled(t, h, first.ThreadID)
	goal := dutyGoal(t, h)
	if ok, err := h.store.LinkMissionThread(t.Context(), goal, first.ThreadID); err != nil || !ok {
		t.Fatal(ok, err)
	}
	setGoal(t, h, goal, domain.MissionCompleted)
	if n := clocked(t, h, evening(30)); n != 1 {
		t.Fatalf("%d runs", n)
	}
	if cmd := mac.dispatched(2); cmd.ThreadID == first.ThreadID {
		t.Error("it goes on in the conversation of the goal")
	}
}
