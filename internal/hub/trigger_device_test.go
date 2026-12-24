package hub

import (
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// waitsOnMac is a task that is due and whose run waits for its device, which then goes away
// while another one is there. how is what it waits as. turns is how many the device had.
func waitsOnMac(t *testing.T, how string, fields map[string]any, with ...func(*stopDevice, *domain.Node)) (h *Hub, mac, nas *stopDevice, id domain.TriggerID, thread domain.ThreadID, turns int) {
	t.Helper()
	h, mac = ownerDesk(t)
	setTestNow(h, evening(-30))
	body := map[string]any{"name": "交周报", "kind": "once", "schedule_expr": "2026-12-23 20:00", "prompt": "提醒我交周报"}
	for k, v := range fields {
		body[k] = v
	}
	if body["mode"] == "enqueue" { // it goes on in the conversation it had
		id = newTask(t, h, body)
		pressed(t, h, id)
		cmd := mac.dispatched(1)
		mac.done(cmd)
		settled(t, h, cmd.ThreadID)
		turns = 1
	}
	if how != "kept" {
		oneAtATime(t, h)
		chat(t, h, "先跑这个", nil)
		turns++
		mac.dispatched(turns)
	}
	if id == "" {
		id = newTask(t, h, body)
	}
	if n := clocked(t, h, evening(0)); n != 1 {
		t.Fatalf("%d runs", n)
	}
	if how == "kept" {
		turns++
		busy(t, h, mac.dispatched(turns))
	}
	thread = listed(t, h, id).LastRun.Thread
	mac.away()
	nas = newStopDevice(t, h, "nas", with...)
	if how == "in line since before a restart" {
		h = rebootHub(t, h, nas)
		mac.serve(h)
	}
	clocked(t, h, evening(2))
	sendWaiting(t.Context(), h)
	return h, mac, nas, id, thread, turns
}

// Being there is one condition among others. A run that has not begun goes to any device that
// can do it, says so, stays the same run, and is not done again by the one it waited for.
func TestRunGoesToAnotherDeviceIfItsOwnLeaves(t *testing.T) {
	for _, how := range []string{"kept", "in line", "in line since before a restart"} {
		for name, fields := range map[string]map[string]any{
			"once":     nil,
			"cron":     {"kind": "cron", "schedule_expr": "0 20 * * *"},
			"with key": {"coalesce_key": "nightly"},
			"goes on":  {"mode": "enqueue"},
		} {
			t.Run(how+", "+name, func(t *testing.T) {
				h, mac, nas, id, thread, turns := waitsOnMac(t, how, fields)
				cmd := nas.dispatched(1)
				if cmd.UserPrompt != "提醒我交周报" || cmd.ThreadID != thread {
					t.Fatalf("the other device got %q in %s", cmd.UserPrompt, cmd.ThreadID)
				}
				v := openThread(t, h, thread)
				if said := v.said(); strings.Count(said, "设备 mac 不在线，改在 nas 上做") != 1 || strings.Contains(said, "没有开始") || (name != "goes on") == strings.Contains(said, "已换新会话") {
					t.Errorf("the conversation says:\n%s", said)
				}
				if v.Thread.Status != "running" {
					t.Errorf("it stands as %s", v.Thread.Status)
				}
				runs := 1
				if name == "goes on" {
					runs = 2
				}
				if got := listed(t, h, id); got.RunCount != runs || got.LastRun.Status != "running" || got.LastRun.Words != "正在执行" {
					t.Errorf("%d runs, the last one is %+v", got.RunCount, got.LastRun)
				}
				mac.connect()
				sendWaiting(t.Context(), h)
				clocked(t, h, evening(3))
				mac.noMore(turns)
				nas.done(cmd)
				settled(t, h, thread)
				sendWaiting(t.Context(), h)
				clocked(t, h, evening(4))
				mac.noMore(turns)
				nas.noMore(1)
				if got := listed(t, h, id); got.LastRun.Status != "done" || got.LastRun.Thread != thread || got.LastError != "" {
					t.Errorf("then %+v, %q", got.LastRun, got.LastError)
				}
				if list := must(missedRuns(t.Context(), h, time.Time{})); len(list) != 0 {
					t.Errorf("the owner is told %+v", list)
				}
			})
		}
	}
}

// It stays where it is if the owner wants it there, or if nobody else could do it.
func TestRunWaitsForTheOnlyDeviceThatCanDoIt(t *testing.T) {
	for _, how := range []string{"kept", "in line"} {
		for name, c := range map[string]struct {
			fields map[string]any
			with   func(*stopDevice, *domain.Node)
		}{
			"the owner picked it":       {fields: map[string]any{"target_node": "mac"}},
			"the other has no executor": {with: func(d *stopDevice, _ *domain.Node) { d.runs = []domain.HarnessKind{domain.HarnessAgy} }},
		} {
			t.Run(how+", "+name, func(t *testing.T) {
				if c.with == nil {
					c.with = func(*stopDevice, *domain.Node) {}
				}
				h, mac, nas, id, thread, turns := waitsOnMac(t, how, c.fields, c.with)
				for _, minute := range []int{3, 60} {
					clocked(t, h, evening(minute))
					sendWaiting(t.Context(), h)
				}
				nas.noMore(0)
				if got := listed(t, h, id); got.LastRun.Status != "offline" || !strings.Contains(got.LastRun.Words, "mac 不在线，回来后再开始") {
					t.Errorf("the page says %+v", got.LastRun)
				}
				if said := openThread(t, h, thread).said(); strings.Contains(said, "nas") {
					t.Errorf("the conversation says:\n%s", said)
				}
				if line := must(h.store.LiveTurns(t.Context(), thread)); how == "in line" && len(line) != 1 {
					t.Error("it has lost its place in line")
				}
				mac.connect()
				sendWaiting(t.Context(), h)
				if cmd := mac.dispatched(turns + 1); cmd.UserPrompt != "提醒我交周报" || cmd.ThreadID != thread {
					t.Errorf("then it gets %q", cmd.UserPrompt)
				}
			})
		}
	}
}

// A project is on some devices only, each with a directory of its own.
func TestRunMovesWithinItsProject(t *testing.T) {
	for name, both := range map[string]bool{"on both": true, "on one": false} {
		for _, mode := range []string{"new_session", "enqueue"} {
			for _, how := range []string{"in line", "due"} {
				t.Run(name+", "+mode+", "+how, func(t *testing.T) {
					h, mac := ownerDesk(t)
					nas := newStopDevice(t, h, "nas")
					folders := []store.ProjectFolder{{NodeID: mac.id, Path: "/work/oncall"}}
					if both {
						folders = append(folders, store.ProjectFolder{NodeID: nas.id, Path: "/srv/oncall"})
					}
					setTestNow(h, evening(-30))
					id := newTask(t, h, map[string]any{"name": "交周报", "kind": "once", "schedule_expr": "2026-12-23 20:00", "prompt": "提醒我交周报", "mode": mode, "project_id": project(t, h, "值班", folders...)})
					nas.away()
					pressed(t, h, id)
					first := mac.dispatched(1)
					mac.done(first)
					settled(t, h, first.ThreadID)
					turns := 1
					if how == "in line" {
						oneAtATime(t, h)
						chat(t, h, "先跑这个", nil)
						mac.dispatched(2)
						turns = 2
						clocked(t, h, evening(0))
					}
					mac.away()
					nas.connect()
					clocked(t, h, evening(1))
					sendWaiting(t.Context(), h)
					if !both {
						nas.noMore(0)
						mac.connect()
						clocked(t, h, evening(2))
						if cmd := mac.dispatched(turns + 1); cmd.CWD != "/work/oncall" {
							t.Errorf("it runs in %s", cmd.CWD)
						}
						return
					}
					cmd := nas.dispatched(1)
					if cmd.CWD != "/srv/oncall" || (cmd.ThreadID == first.ThreadID) != (mode == "enqueue") {
						t.Errorf("it runs in %s, in the same conversation: %v", cmd.CWD, cmd.ThreadID == first.ThreadID)
					}
					if got := listed(t, h, id); got.RunCount != 2 || got.LastError != "" {
						t.Errorf("%d runs, %q", got.RunCount, got.LastError)
					}
				})
			}
		}
	}
}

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
