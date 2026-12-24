package hub

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// A reminder that is over is off only because its time is used up. The owner is told to give
// it another time, and that is all he has to do: it is on, what was wrong is gone, and it
// goes off then, once. It stays off if he says so.
func TestReminderGivenAnotherTimeIsOn(t *testing.T) {
	late := evening(60).AddDate(0, 0, 1)
	for name, over := range map[string]func(*testing.T, *Hub, *stopDevice, domain.TriggerID){
		"missed": func(t *testing.T, h *Hub, mac *stopDevice, id domain.TriggerID) {
			mac.away()
			clocked(t, h, evening(0))
			clocked(t, h, evening(1).AddDate(0, 0, 1))
			if list := must(missedItems(t.Context(), h)); len(list) != 1 || !strings.Contains(list[0].Detail, "重新定个时间") {
				t.Fatalf("the owner reads %+v", list)
			}
			mac.connect()
		},
		"done": func(t *testing.T, h *Hub, mac *stopDevice, id domain.TriggerID) {
			clocked(t, h, evening(0))
			cmd := mac.dispatched(1)
			mac.done(cmd)
			settled(t, h, cmd.ThreadID)
		},
		"failed": func(t *testing.T, h *Hub, mac *stopDevice, id domain.TriggerID) {
			clocked(t, h, evening(0))
			cmd := mac.dispatched(1)
			mac.failed(cmd, domain.ErrAPI5xx)
			settled(t, h, cmd.ThreadID)
		},
		"turned off": func(t *testing.T, h *Hub, _ *stopDevice, id domain.TriggerID) {
			changeTask(t, h, "PATCH", id, map[string]any{"enabled": false})
		},
	} {
		for kind, fields := range map[string]map[string]any{
			"another time": {"schedule_expr": "2026-12-24 21:00"},
			"every day":    {"kind": "cron", "schedule_expr": "0 21 * * *"},
			"and off":      {"schedule_expr": "2026-12-24 21:00", "enabled": false},
		} {
			t.Run(name+", "+kind, func(t *testing.T) {
				h, mac := ownerDesk(t)
				setTestNow(h, evening(-30))
				id := newTask(t, h, map[string]any{"name": "交周报", "kind": "once", "schedule_expr": "2026-12-23 20:00", "prompt": "提醒我交周报"})
				over(t, h, mac, id)
				if got := listed(t, h, id); got.Enabled {
					t.Fatal("it is on before he changes it")
				}
				setTestNow(h, evening(2).AddDate(0, 0, 1))
				changeTask(t, h, "PATCH", id, map[string]any{"name": "交月报"})
				if got := listed(t, h, id); got.Enabled {
					t.Error("another name turns it on")
				}
				on, n := kind != "and off", 0
				changeTask(t, h, "PATCH", id, fields)
				got, told := listed(t, h, id), must(missedItems(t.Context(), h))
				if got.Enabled != on || on && (got.LastError != "" || len(told) != 0) {
					t.Errorf("on: %v, still says %q, told %+v", got.Enabled, got.LastError, told)
				}
				if on {
					n = 1
				}
				if early := clocked(t, h, late.Add(-time.Minute)); early != 0 {
					t.Errorf("%d runs ahead of the new time", early)
				}
				if runs := clocked(t, h, late) + clocked(t, h, late.Add(time.Minute)); runs != n {
					t.Errorf("%d runs at the new time", runs)
				}
			})
		}
	}
}

// A task that comes round and that the owner turned off stays off whatever time he gives it.
func TestAnotherTimeDoesNotTurnADailyTaskOn(t *testing.T) {
	h, _ := ownerDesk(t)
	setTestNow(h, evening(-30))
	id := newTask(t, h, map[string]any{"kind": "cron", "schedule_expr": "0 20 * * *", "enabled": false})
	changeTask(t, h, "PATCH", id, map[string]any{"schedule_expr": "0 21 * * *"})
	if listed(t, h, id).Enabled {
		t.Error("it is on")
	}
}

// Giving a reminder another time turns it on, so whatever keeps it from being turned on is
// said right then and nothing is saved.
func TestReminderThatCannotRunIsNotGivenAnotherTime(t *testing.T) {
	h, _ := ownerDesk(t)
	setTestNow(h, evening(-30))
	goal := dutyGoal(t, h)
	id := newTask(t, h, map[string]any{"kind": "once", "schedule_expr": "2026-12-23 20:00", "mission_id": goal, "enabled": false})
	setGoal(t, h, goal, domain.MissionCompleted)
	_, code, said := schedule(t, h, "PATCH", "/"+string(id), map[string]any{"schedule_expr": "2026-12-23 21:00"})
	if code != http.StatusBadRequest || !strings.Contains(said, "已经结束") {
		t.Errorf("%d %s", code, said)
	}
	if got := listed(t, h, id); got.ScheduleExpr != "2026-12-23 20:00" || got.Enabled {
		t.Errorf("saved as %q, on: %v", got.ScheduleExpr, got.Enabled)
	}
}

// The owner deletes the words of a run that waits right in its conversation. That does not
// stand there empty, and it is no failure.
func TestDeletingTheWordsOfARunSaysThatItNeverBegan(t *testing.T) {
	for _, kind := range []string{"once", "cron"} {
		for _, away := range []bool{false, true} {
			t.Run(kind, func(t *testing.T) {
				h, mac, id, thread := keptWaiting(t, kind)
				if away {
					mac.away()
				}
				list := waitingIn(t, h, thread)
				if len(list) != 1 {
					t.Fatalf("waits: %+v", list)
				}
				if w := webCall(t, h, "DELETE", "/api/v1/followups/"+list[0].ID, nil, nil); w.Code != http.StatusOK {
					t.Fatalf("%d %s", w.Code, w.Body)
				}
				v := openThread(t, h, thread)
				if v.Thread.Status != "interrupted" || v.Session.Status != domain.SessionInterrupted || !strings.Contains(v.said(), "没有开始：你删掉了这句话") {
					t.Errorf("it stands as %s, %s and says %q", v.Thread.Status, v.Session.Status, v.said())
				}
				p := must(h.progress(t.Context()))
				for _, i := range append(append(p.Owner, p.Waiting...), p.Recent...) {
					if i.Thread == thread && (i.Phase == "failed" || i.Phase == "waiting") {
						t.Errorf("the page has it as %s: %q", i.Phase, i.Detail)
					}
				}
				if got := listed(t, h, id); got.LastRun != nil && got.LastRun.Status == "failed" || got.LastError != "" || got.Waiting != "" || got.Enabled != (kind == "cron") {
					t.Errorf("the task: on %v, %+v, %q", got.Enabled, got.LastRun, got.LastError)
				}
				if away {
					mac.connect()
				}
				sendWaiting(t.Context(), h)
				clocked(t, h, evening(1))
				mac.noMore(1)
				if kind == "cron" {
					if n := clocked(t, h, evening(0).AddDate(0, 0, 1)); n != 1 {
						t.Errorf("%d runs on the next day", n)
					}
				}
			})
		}
	}
}

// The same goes for his own first words, which a busy device turned away. In a conversation
// that has more in it, there is nothing to say.
func TestDeletingWaitingWordsLeavesNoEmptyConversation(t *testing.T) {
	h, mac := ownerDesk(t)
	chat(t, h, "看看仓库", map[string]string{"harness": "agy"}) // which hears nothing once it works
	cmd := mac.dispatched(1)
	busy(t, h, cmd)
	drop := func() {
		t.Helper()
		if w := webCall(t, h, "DELETE", "/api/v1/followups/"+waitingIn(t, h, cmd.ThreadID)[0].ID, nil, nil); w.Code != http.StatusOK {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
	drop()
	if v := openThread(t, h, cmd.ThreadID); v.Thread.Status != "interrupted" || !strings.Contains(v.said(), "没有开始") {
		t.Errorf("it stands as %s and says %q", v.Thread.Status, v.said())
	}
	tell(t, h, cmd.ThreadID, "再看看日志", nil)
	cmd = mac.dispatched(2)
	tell(t, h, cmd.ThreadID, "顺便看看磁盘", nil)
	drop()
	if said := openThread(t, h, cmd.ThreadID).said(); strings.Count(said, "没有开始") != 1 {
		t.Errorf("it says:\n%s", said)
	}
}
