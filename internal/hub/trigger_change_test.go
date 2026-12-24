package hub

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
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

// He mends what a task says while its run waits. Whatever has not begun says the new words,
// in the same conversation and once. A run that is at work goes on, and the page says that it
// is about the old ones.
func TestRunThatHasNotBegunSaysTheNewWords(t *testing.T) {
	const was, now = "提醒我交周报", "提醒我交月报，不是周报"
	for _, how := range []string{"kept", "in line", "in line again", "turned away since", "turned away twice since", "not begun", "at work"} {
		for name, fields := range map[string]map[string]any{
			"once":     {"kind": "once", "schedule_expr": "2026-12-23 20:00"},
			"cron":     {"kind": "cron", "schedule_expr": "0 20 * * *"},
			"with key": {"kind": "once", "schedule_expr": "2026-12-23 20:00", "coalesce_key": "nightly"},
		} {
			t.Run(name+", "+how, func(t *testing.T) {
				h, mac := ownerDesk(t)
				setTestNow(h, evening(-30))
				fields["name"], fields["prompt"] = "交周报", was
				id := newTask(t, h, fields)
				turns := 0
				var hog, first protocol.DispatchCommandParams
				full := func() {
					oneAtATime(t, h)
					chat(t, h, "先跑这个", nil)
					turns++
					hog = mac.dispatched(turns)
				}
				switch how {
				case "in line":
					full()
				case "not begun":
					mac.away()
				}
				clocked(t, h, evening(0))
				if how != "in line" && how != "not begun" {
					turns++
					first = mac.dispatched(turns)
				}
				switch how {
				case "kept":
					busy(t, h, first)
				case "in line again":
					busy(t, h, first)
					full()
					sendWaiting(t.Context(), h)
				case "turned away twice since":
					busy(t, h, first)
					sendWaiting(t.Context(), h)
					turns++
					first = mac.dispatched(turns)
				}
				changeTask(t, h, "PATCH", id, map[string]any{"prompt": now})
				got := listed(t, h, id)
				if old := got.LastRun != nil && strings.HasSuffix(got.LastRun.Words, "，这次按原来的内容跑"); old != (how == "at work" || strings.HasPrefix(how, "turned away")) {
					t.Errorf("the page says %+v", got.LastRun)
				}
				if how == "at work" {
					mac.done(first)
					settled(t, h, first.ThreadID)
					if got := listed(t, h, id); got.LastRun.Words != "做完了" {
						t.Errorf("then it says %q", got.LastRun.Words)
					}
					mac.noMore(turns)
					return
				}
				if strings.HasPrefix(how, "turned away") {
					busy(t, h, first)
				}
				if got.LastRun != nil {
					if said := openThread(t, h, got.LastRun.Thread).said(); strings.Contains(said, "没有开始") {
						t.Errorf("the conversation says:\n%s", said)
					}
				}
				if hog.CommandID != "" {
					mac.done(hog)
				} else if how == "not begun" {
					mac.connect()
				}
				clocked(t, h, evening(5))
				sendWaiting(t.Context(), h)
				cmd := mac.dispatched(turns + 1)
				if cmd.UserPrompt != now || got.LastRun != nil && cmd.ThreadID != got.LastRun.Thread {
					t.Errorf("the device gets %q in %s", cmd.UserPrompt, cmd.ThreadID)
				}
				if v := openThread(t, h, cmd.ThreadID); strings.Contains(v.said(), was) || !strings.Contains(v.said(), now) {
					t.Errorf("the conversation has:\n%s", v.said())
				}
				mac.done(cmd)
				settled(t, h, cmd.ThreadID)
				clocked(t, h, evening(6))
				sendWaiting(t.Context(), h)
				mac.noMore(turns + 1)
				if got := listed(t, h, id); got.RunCount != 1 || got.LastRun.Status != "done" {
					t.Errorf("%d runs, the last one %+v", got.RunCount, got.LastRun)
				}
			})
		}
	}
}

// A run that goes on in the conversation of the last one still does so in its session.
func TestRunThatGoesOnStaysInItsSessionWithNewWords(t *testing.T) {
	h, mac := ownerDesk(t)
	oneAtATime(t, h)
	setTestNow(h, evening(-30))
	id := newTask(t, h, map[string]any{"name": "交周报", "kind": "once", "schedule_expr": "2026-12-23 20:00", "prompt": "提醒我交周报", "mode": "enqueue"})
	pressed(t, h, id)
	first := mac.dispatched(1)
	mac.done(first)
	settled(t, h, first.ThreadID)
	chat(t, h, "先跑这个", nil)
	hog := mac.dispatched(2)
	clocked(t, h, evening(0))
	changeTask(t, h, "PATCH", id, map[string]any{"prompt": "提醒我交月报"})
	mac.done(hog)
	settled(t, h, hog.ThreadID)
	cmd := mac.dispatched(3)
	if cmd.UserPrompt != "提醒我交月报" || cmd.ThreadID != first.ThreadID || cmd.ResumeRef != "cli-"+string(first.SessionID) {
		t.Errorf("the device gets %q in %s, session %q", cmd.UserPrompt, cmd.ThreadID, cmd.ResumeRef)
	}
	if said := openThread(t, h, cmd.ThreadID).said(); strings.Contains(said, "已换新会话") {
		t.Errorf("the conversation says:\n%s", said)
	}
}

// Nothing of it is left behind if he turns the task off after all.
func TestRunThatGoesOnIsCalledOffAfterNewWords(t *testing.T) {
	h, mac, nas, id, thread, turns := waitsOnMac(t, "in line", map[string]any{"mode": "enqueue", "target_node": "mac", "coalesce_key": "nightly"})
	pressed(t, h, newTask(t, h, map[string]any{"name": "巡检", "kind": "cron", "schedule_expr": "0 3 * * *", "prompt": "看看仓库", "coalesce_key": "nightly"}))
	nas.noMore(0)
	changeTask(t, h, "PATCH", id, map[string]any{"prompt": "提醒我交月报"})
	if v := openThread(t, h, thread); v.Thread.Status != "completed" || strings.Count(v.said(), "user: 提醒我交周报") != 1 { // that of its last run
		t.Errorf("while it waits it stands as %s:\n%s", v.Thread.Status, v.said())
	}
	clocked(t, h, evening(3))
	if cmd := nas.dispatched(1); cmd.UserPrompt != "看看仓库" { // nothing in line has the key
		t.Errorf("the other device gets %q", cmd.UserPrompt)
	}
	changeTask(t, h, "PATCH", id, map[string]any{"enabled": false})
	if v := openThread(t, h, thread); !h.AtRest(t.Context(), thread) || !strings.Contains(v.said(), "没有开始：你停用了这个任务") {
		t.Errorf("it stands as %s:\n%s", v.Thread.Status, v.said())
	}
	mac.connect()
	mac.noMore(turns)
}

// The last run in a conversation failed, the next one is in line there, and the owner says
// something behind it. New words for the run do not leave his to the one that failed.
func TestWordsBehindARunThatBeginsAnew(t *testing.T) {
	h, mac := ownerDesk(t)
	oneAtATime(t, h)
	setTestNow(h, evening(-30))
	id := newTask(t, h, map[string]any{"name": "交周报", "kind": "cron", "schedule_expr": "0 20 * * *", "prompt": "提醒我交周报", "mode": "enqueue"})
	pressed(t, h, id)
	first := mac.dispatched(1)
	mac.failed(first, domain.ErrAPI5xx)
	settled(t, h, first.ThreadID)
	chat(t, h, "先跑这个", nil)
	hog := mac.dispatched(2)
	clocked(t, h, evening(0))
	setTestNow(h, evening(1))
	chat(t, h, "再列一下这周做了什么", map[string]string{"thread_id": string(first.ThreadID)})
	changeTask(t, h, "PATCH", id, map[string]any{"prompt": "提醒我交月报"})
	mac.done(hog)
	for i, want := range []string{"提醒我交月报", "再列一下这周做了什么"} {
		cmd := mac.dispatched(3 + i)
		if cmd.UserPrompt != want || cmd.ThreadID != first.ThreadID {
			t.Fatalf("the device gets %q in %s", cmd.UserPrompt, cmd.ThreadID)
		}
		mac.done(cmd)
	}
}

// The same holds for where it is done: he sees that the run waits for a device, and picks
// another one, or another project.
func TestRunThatHasNotBegunGoesWhereItsTaskSays(t *testing.T) {
	for _, how := range []string{"kept", "in line"} {
		t.Run(how, func(t *testing.T) {
			h, mac, nas, id, thread, turns := waitsOnMac(t, how, map[string]any{"target_node": "mac"})
			nas.noMore(0)
			changeTask(t, h, "PATCH", id, map[string]any{"name": "周报"}) // nothing to do with it
			nas.noMore(0)
			changeTask(t, h, "PATCH", id, map[string]any{"target_node": "nas", "project_id": project(t, h, "值班", store.ProjectFolder{NodeID: nas.id, Path: "/srv/oncall"})})
			cmd := nas.dispatched(1)
			if cmd.ThreadID != thread || cmd.CWD != "/srv/oncall" {
				t.Errorf("it runs in %s at %q", cmd.ThreadID, cmd.CWD)
			}
			busy(t, h, cmd)
			changeTask(t, h, "PATCH", id, map[string]any{"project_id": ""})
			if cmd := nas.dispatched(2); cmd.CWD != "." {
				t.Errorf("without its project it runs at %q", cmd.CWD)
			}
			mac.connect()
			sendWaiting(t.Context(), h)
			mac.noMore(turns)
		})
	}
}

// The owner deletes the words of a run that waits right in its conversation. That does not
// stand there empty, and it is no failure.
func TestDeletingTheWordsOfARunSaysThatItNeverBegan(t *testing.T) {
	for _, kind := range []string{"once", "cron"} {
		for _, how := range []string{"busy", "away"} {
			t.Run(kind+", "+how, func(t *testing.T) {
				h, mac, id, thread := keptWaiting(t, kind)
				if how == "away" {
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
				if how == "away" {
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

// In a conversation that has more in it, a run that never was still says so.
func TestDeletingTheWordsOfARunThatGoesOn(t *testing.T) {
	h, mac, _, id, thread, turns := waitsOnMac(t, "kept", map[string]any{"mode": "enqueue", "target_node": "mac"})
	if w := webCall(t, h, "DELETE", "/api/v1/followups/"+waitingIn(t, h, thread)[0].ID, nil, nil); w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if said := openThread(t, h, thread).said(); !strings.HasSuffix(strings.TrimSpace(said), "没有开始：你删掉了这句话。") {
		t.Errorf("it says:\n%s", said)
	}
	if got := listed(t, h, id); got.Enabled || got.LastRun.Status == "failed" || got.LastError != "" {
		t.Errorf("the task: on %v, %+v, %q", got.Enabled, got.LastRun, got.LastError)
	}
	mac.connect()
	mac.noMore(turns)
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
