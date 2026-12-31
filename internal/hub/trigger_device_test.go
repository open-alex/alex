package hub

import (
	"maps"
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
	inSettings(t, h, "auto")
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

// Its own device comes back in the moment in which the run moves, and Alex goes by a look at
// what that device had in line a little earlier. Only one of the two gets it.
func TestRunThatHasMovedIsNotSentFromAnOlderLook(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(-30))
	oneAtATime(t, h)
	chat(t, h, "先跑这个", nil)
	busy := mac.dispatched(1)
	id := newTask(t, h, map[string]any{"name": "交周报", "kind": "once", "schedule_expr": "2026-12-23 20:00", "prompt": "提醒我交周报"})
	clocked(t, h, evening(0))
	thread := listed(t, h, id).LastRun.Thread
	mac.away()
	nas := newStopDevice(t, h, "nas")
	h = rebootHub(t, h, nas)
	line := must(h.store.LiveTurns(t.Context(), thread))
	clocked(t, h, evening(1))
	cmd := nas.dispatched(1)
	mac.serve(h)
	mac.connect(busy.SessionID)
	for _, d := range line {
		recoverTurn(t.Context(), h, d)
	}
	mac.done(busy)
	settled(t, h, busy.ThreadID)
	mac.noMore(1)
	if v := openThread(t, h, thread); v.Thread.Status != "running" || strings.Contains(v.said(), "没发出去") {
		t.Errorf("it stands as %s:\n%s", v.Thread.Status, v.said())
	}
	nas.done(cmd)
	settled(t, h, thread)
	if got := listed(t, h, id); got.RunCount != 1 || got.LastRun.Status != "done" {
		t.Errorf("%d runs, %+v", got.RunCount, got.LastRun)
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

// The owner has led the conversation a task goes on in to a directory. The next run works
// there too, on another device only if that is known to have the same repository. The path
// alone will do where the owner picked the device, unless something else is seen to be there.
func TestRunStaysInTheDirectoryOfItsConversation(t *testing.T) {
	const here, copied = "/work/oncall", "/srv/oncall"
	for name, c := range map[string]struct {
		has, picked, in string
		same            bool   // both are known to have the repository
		remote          string // of what the other one has there
		away            bool   // the one it was in cannot be asked about its repository
	}{
		"the other has it":                             {has: here, same: true, in: here},
		"the other has a directory of that name":       {has: here},
		"the other has not":                            {has: "/work/else"},
		"the other has a copy":                         {has: copied, same: true, in: copied},
		"the owner picked it":                          {has: here, picked: "nas", in: here},
		"the owner picked it, it has a copy":           {has: copied, same: true, picked: "nas", in: copied},
		"the owner picked it, something else is there": {has: here, picked: "nas", remote: "git.example/team/other"},
		"the owner picked it, something else is there, the first one is away": {has: here, picked: "nas", remote: "git.example/team/other", away: true},
		"the owner picked it, it has not":                                     {has: "/work/else", picked: "nas"},
	} {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			setTestNow(h, evening(-30))
			id := newTask(t, h, map[string]any{"name": "交周报", "kind": "once", "schedule_expr": "2026-12-23 20:00", "prompt": "提醒我交周报", "mode": "enqueue"})
			pressed(t, h, id)
			first := mac.dispatched(1)
			mac.done(first)
			settled(t, h, first.ThreadID)
			chat(t, h, "看看这个目录", map[string]string{"thread_id": string(first.ThreadID), "cwd": here})
			mac.done(mac.dispatched(2))
			settled(t, h, first.ThreadID)

			nas := newStopDevice(t, h, "nas", func(d *stopDevice, _ *domain.Node) { d.dirs = []string{c.has} })
			if c.remote != "" {
				for d, remote := range map[*stopDevice]string{mac: "git.example/team/oncall", nas: c.remote} {
					d.drop()
					d.dirs, d.git, d.tree = []string{here}, true, &protocol.CheckoutState{Remote: remote}
					d.connect()
				}
			}
			if c.same {
				project(t, h, "值班", store.ProjectFolder{NodeID: mac.id, Path: here, RepositoryID: "repo_oncall"}, store.ProjectFolder{NodeID: nas.id, Path: c.has, RepositoryID: "repo_oncall"})
			}
			if c.picked == "" {
				mac.away()
			} else {
				changeTask(t, h, "PATCH", id, map[string]any{"target_node": c.picked})
			}
			if c.away {
				onRecord(t, h, map[*stopDevice][]protocol.RepositoryIdentity{mac: {{Path: here, Remote: "git.example/team/oncall"}}})
				mac.away()
			}
			clocked(t, h, evening(0))
			if c.picked != "" && c.in == "" { // nobody is there to be asked, so the task says why
				nas.noMore(0)
				mac.noMore(2)
				if why := listed(t, h, id).LastError; !strings.Contains(why, "nas 上没有找到与 "+here+" 对应的仓库目录") || strings.Contains(why, "请选设备") {
					t.Errorf("it says %q", why)
				}
				return
			}
			var cmd protocol.DispatchCommandParams
			if c.in != "" {
				cmd = nas.dispatched(1)
			} else {
				nas.noMore(0)
				mac.connect()
				clocked(t, h, evening(1))
				cmd, c.in = mac.dispatched(3), here
			}
			if cmd.CWD != c.in || cmd.ThreadID != first.ThreadID {
				t.Errorf("it runs in %s", cmd.CWD)
			}
		})
	}
}

// passes does what the Hub does while time goes by, and returns the runs that began.
// A run that another device takes over has no more room than its conversation and the
// settings by then, whether it had not begun yet or broke off and is due again.
func TestRunOnAnotherDeviceGetsNoMoreRoom(t *testing.T) {
	const ask, auto, full = domain.PermDefault, domain.PermAuto, domain.PermBypass
	for _, how := range []string{"kept", "in line", "cut off"} {
		for mode, wants := range map[string]map[domain.PermissionMode]domain.PermissionMode{
			"":        {ask: ask, full: auto},
			"enqueue": {ask: ask, full: auto},
		} {
			for now, want := range wants {
				t.Run(how+" "+mode+", then "+string(now), func(t *testing.T) {
					allow := func(d *stopDevice, _ *domain.Node) { inSettings(t, d.h, string(now)) }
					if how != "cut off" {
						_, _, nas, _, _, _ := waitsOnMac(t, how, map[string]any{"mode": mode}, allow)
						if got := nas.dispatched(1).PermissionMode; got != want {
							t.Fatalf("goes out in %s, want %s", got, want)
						}
						return
					}
					h, mac := ownerDesk(t)
					setTestNow(h, evening(-60))
					inSettings(t, h, "auto")
					newTask(t, h, map[string]any{"kind": "cron", "schedule_expr": "0 * * * *", "mode": mode})
					var hub awake
					minutes(t, h, &hub, 0, 0)
					first := mac.dispatched(1)
					mac.works(first, "cli-1")
					mac.away()
					lastSeen(t, h, mac.id, evening(5))
					nas := newStopDevice(t, h, "nas", allow)
					minutes(t, h, &hub, 45, 61)
					if mode == "" { // it begins a conversation of its own, which goes by the settings
						want = now
					}
					if got := nas.dispatched(1); first.PermissionMode != auto || got.PermissionMode != want {
						t.Fatalf("began in %s and is done again in %s, want %s", first.PermissionMode, got.PermissionMode, want)
					}
				})
			}
		}
	}
}

func minutes(t *testing.T, h *Hub, hub *awake, from, to int) (began int) {
	t.Helper()
	return passesFrom(t, h, hub, evening(0), from, to)
}

func passesFrom(t *testing.T, h *Hub, hub *awake, base time.Time, from, to int) (began int) {
	t.Helper()
	for minute := from; minute <= to; minute++ {
		now := base.Add(time.Duration(minute) * time.Minute)
		began += clocked(t, h, now) // several times a minute
		hub.settle(t.Context(), h)
		began += clocked(t, h, now)
	}
	return began
}

// The computer that does a task closes in the middle of it. The next time is not held up by
// that: another device does it as always. What the first one still has to say is kept with
// what it was at, and nothing more comes of it.
func TestRunThatIsCutOffDoesNotHoldUpTheNext(t *testing.T) {
	for name, fields := range map[string]map[string]any{
		"every hour":         {"kind": "cron", "schedule_expr": "0 * * * *"},
		"an hour in between": {"kind": "interval", "schedule_expr": "1h"},
		"with key":           {"kind": "cron", "schedule_expr": "0 * * * *", "coalesce_key": "nightly"},
		"goes on":            {"kind": "cron", "schedule_expr": "0 * * * *", "mode": "enqueue"},
		"a trial":            {"kind": "once", "schedule_expr": "2026-12-23 21:00"},
	} {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			setTestNow(h, evening(-60))
			body := map[string]any{"name": "看日志", "prompt": "看看有没有报错", "report": "feishu"}
			for k, v := range fields {
				body[k] = v
			}
			id := newTask(t, h, body)
			var hub awake
			minutes(t, h, &hub, 0, 0)
			if name == "a trial" {
				pressed(t, h, id)
			}
			first := mac.dispatched(1)
			mac.works(first, "cli-1")
			mac.away()
			lastSeen(t, h, mac.id, evening(5))
			nas := newStopDevice(t, h, "nas")
			if n := minutes(t, h, &hub, 45, 59); n != 0 {
				t.Fatalf("%d runs before it is time", n)
			}
			if v := openThread(t, h, first.ThreadID); v.Session.Status != domain.SessionRunning {
				t.Fatalf("given up although nothing is due: %s\n%s", v.Session.Status, v.said())
			}
			if n := minutes(t, h, &hub, 60, 61); n != 1 {
				t.Fatalf("%d runs when it is time: %+v", n, listed(t, h, id))
			}
			next := nas.dispatched(1)
			if next.UserPrompt != "看看有没有报错" || (next.ThreadID == first.ThreadID) != (name == "goes on") {
				t.Fatalf("the other device got %q", next.UserPrompt)
			}
			if said := openThread(t, h, first.ThreadID).said(); strings.Count(said, "设备 mac 不在线，这一轮已中断，还不知道做到哪了") != 1 {
				t.Errorf("the first one says:\n%s", said)
			}
			mac.connect() // it was done before the device was back
			mac.answers(first, "有 3 处报错")
			if n := mac.count(protocol.MethodInterruptTurn); n != 0 {
				t.Errorf("told to stop %d times", n)
			}
			if v := openThread(t, h, next.ThreadID); v.Thread.Status != "running" {
				t.Errorf("the one at work stands as %s", v.Thread.Status)
			}
			nas.answers(next, "没有报错")
			settled(t, h, next.ThreadID)
			minutes(t, h, &hub, 62, 66)
			sendWaiting(t.Context(), h)
			mac.noMore(1)
			nas.noMore(1)
			if v := openThread(t, h, first.ThreadID); strings.Count(v.said(), "有 3 处报错") != 1 || v.Thread.Status != "completed" {
				t.Errorf("the first one stands as %s:\n%s", v.Thread.Status, v.said())
			}
			if got := listed(t, h, id); got.RunCount != 2 || got.LastRun.Status != "done" || got.LastRun.Thread != next.ThreadID || got.LastError != "" {
				t.Errorf("%d runs, the last one %+v, %q", got.RunCount, got.LastRun, got.LastError)
			}
			if out := must(taskAnswers(t.Context(), h, evening(-60))); len(out) != 1 || out[0].answer != "没有报错" {
				t.Errorf("the owner is sent %+v", out)
			}
			if name != "a trial" {
				if n := minutes(t, h, &hub, 119, 120); n != 1 {
					t.Errorf("%d runs an hour later", n)
				}
			}
		})
	}
}

// Another device has begun the same work, so the one that is back ends its own, whether the
// owner had told it to or not, and nothing of it is left for the owner to look into. Nor is
// there if it is back without that run. What is said there after that goes on as always.
func TestRunThatIsCutOffIsStoppedOnceItsDeviceIsBack(t *testing.T) {
	const why = "之前在 mac 上的那一轮已由 nas 接手，停下了。"
	for name, c := range map[string]struct {
		mode   string
		inTime bool // the owner stopped it before it gave way
		asks   bool // it had come to a step that needs a yes
		goal   bool // the task belongs to one
		gone   bool // the device was restarted
	}{
		"in a new one":               {"new_session", false, false, false, false},
		"it waits for a yes":         {"new_session", false, true, false, false},
		"under a goal":               {"new_session", false, false, true, false},
		"goes on":                    {"enqueue", false, true, false, false},
		"the owner stopped it":       {"new_session", true, false, false, false},
		"stopped it, it goes on":     {"enqueue", true, false, false, false},
		"gone":                       {"new_session", false, true, false, true},
		"gone, under a goal":         {"new_session", false, false, true, true},
		"gone, it goes on":           {"enqueue", false, false, false, true},
		"gone, the owner stopped it": {"new_session", true, false, false, true},
	} {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			setTestNow(h, evening(-60))
			body := map[string]any{"name": "更新依赖", "kind": "cron", "schedule_expr": "0 * * * *", "prompt": "更新依赖并提交", "mode": c.mode}
			if c.goal {
				body["mission_id"] = dutyGoal(t, h)
			}
			id := newTask(t, h, body)
			var hub awake
			minutes(t, h, &hub, 0, 0)
			first := mac.dispatched(1)
			mac.works(first, "cli-1")
			mac.away()
			lastSeen(t, h, mac.id, evening(5))
			nas := newStopDevice(t, h, "nas")
			if c.inTime {
				mustStop(t, h, first.ThreadID, "设备 mac 不在线，等设备回来再停。")
			}
			minutes(t, h, &hub, 45, 61)
			next := nas.dispatched(1)
			nas.works(next, "cli-2")

			there := []domain.SessionID{first.SessionID}
			if c.gone {
				there = nil
			}
			mac.back(func() {
				if !c.gone {
					mac.event(first.SessionID, protocol.EventToolStarted, ending(first, map[string]any{"id": "step-1", "kind": "command", "tool": "Bash", "target": "npm update"}))
				}
				mac.says(first, "p1", "正在更新第三个包，")
				if c.asks {
					mac.event(first.SessionID, protocol.EventApprovalRequested, map[string]any{"command_id": first.CommandID, "approval_id": "apr_1", "payload": `{"command":"git push origin main"}`})
				}
			}, there...)
			if c.gone {
				mac.heartbeat()
				waitForCondition(t, 3*time.Second, func() bool { return strings.Contains(openThread(t, h, first.ThreadID).said(), why) }, "the page to say so")
			} else {
				if got := mac.stopped(1); got.SessionID != first.SessionID {
					t.Fatalf("told to stop %s", got.SessionID)
				}
				if said := openThread(t, h, first.ThreadID).said(); strings.Contains(said, why) {
					t.Errorf("it has not stopped yet:\n%s", said)
				}
				mac.killed(first)
				mac.killed(first)
			}
			stands := map[string]string{"new_session": "interrupted", "enqueue": "running"}[c.mode]
			if v := openThread(t, h, first.ThreadID); strings.Count(v.said(), why) != 1 || v.Thread.Status != stands {
				t.Errorf("it stands as %s:\n%s", v.Thread.Status, v.said())
			}
			if s := must(h.store.GetSession(t.Context(), first.SessionID)); s.Status != domain.SessionInterrupted {
				t.Errorf("its session stands as %s", s.Status)
			}
			if steps, asked := must(h.store.OpenToolRuns(t.Context(), first.SessionID)), must(h.store.ListApprovals(t.Context(), string(domain.ApprovalPending))); len(steps)+len(asked) != 0 {
				t.Errorf("%d steps at work, %d wait for a yes", len(steps), len(asked))
			}
			nas.heartbeat(next.SessionID)
			nas.answers(next, "更新了 3 个包")
			settled(t, h, next.ThreadID)
			if got := listed(t, h, id); nas.count(protocol.MethodInterruptTurn) != 0 || got.RunCount != 2 || got.LastRun.Status != "done" || got.LastRun.Thread != next.ThreadID {
				t.Errorf("%d runs, the last one %+v", got.RunCount, got.LastRun)
			}
			if page := webCall(t, h, "GET", "/api/v1/progress", nil, nil).Body.String(); strings.Contains(page, "待核对") || strings.Contains(page, "未确认") {
				t.Errorf("the owner is asked to look into it: %s", page)
			}
			mac.heartbeat()
			waitForCondition(t, 3*time.Second, func() bool { return h.nodes.confirmsIdle(mac.id, first.SessionID) }, "it to be idle")
			waitForCondition(t, 3*time.Second, func() bool {
				return strings.Count(openThread(t, h, first.ThreadID).said(), "正在更新第三个包，") == 1
			}, "its last words")
			if c.mode == "enqueue" {
				return
			}
			chat(t, h, "看看停在哪了", map[string]string{"thread_id": string(first.ThreadID), "harness": ""})
			mine, told := mac.dispatched(2), mac.count(protocol.MethodInterruptTurn)
			mac.works(mine, "cli-1")
			mac.heartbeat(mine.SessionID)
			mac.answers(mine, "停在第三个包")
			if n := mac.count(protocol.MethodInterruptTurn); mine.SessionID != first.SessionID || n != told {
				t.Errorf("told to stop %d times more, in the same session: %v\n%s", n-told, mine.SessionID == first.SessionID, openThread(t, h, first.ThreadID).said())
			}
		})
	}
}

// Its end is heard of late, before the device reports that nothing runs there or after that.
// What got done reads as done either way, and what failed does not.
func TestRunThatIsCutOffEndsLate(t *testing.T) {
	for name, c := range map[string]struct {
		failed, reported bool
		status           domain.SessionStatus
		told             int
	}{
		"done, then reported":   {false, false, domain.SessionCompleted, 0},
		"reported, then done":   {false, true, domain.SessionCompleted, 1},
		"failed, then reported": {true, false, domain.SessionInterrupted, 1},
		"reported, then failed": {true, true, domain.SessionInterrupted, 1},
	} {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			setTestNow(h, evening(-60))
			newTask(t, h, map[string]any{"name": "看日志", "kind": "cron", "schedule_expr": "0 * * * *", "prompt": "看看有没有报错"})
			var hub awake
			minutes(t, h, &hub, 0, 0)
			first := mac.dispatched(1)
			mac.away()
			lastSeen(t, h, mac.id, evening(5))
			nas := newStopDevice(t, h, "nas")
			minutes(t, h, &hub, 45, 61)
			nas.dispatched(1)
			told := func() int { return strings.Count(openThread(t, h, first.ThreadID).said(), "已由 nas 接手") }
			if c.reported {
				mac.connect()
				waitForCondition(t, 3*time.Second, func() bool { return told() == 1 }, "the page to say so")
			} else {
				mac.connect(first.SessionID)
				mac.stopped(1)
			}
			if c.failed {
				mac.failed(first, domain.ErrAPI5xx)
			} else {
				mac.answers(first, "有 3 处报错")
			}
			mac.heartbeat()
			waitForCondition(t, 3*time.Second, func() bool { return h.nodes.confirmsIdle(mac.id, first.SessionID) }, "it to be idle")
			mac.heartbeat()
			if v := openThread(t, h, first.ThreadID); v.Thread.Status != string(c.status) || v.Session.Status != c.status || told() != c.told || strings.Contains(v.said(), "有 3 处报错") == c.failed {
				t.Errorf("it stands as %s, %s:\n%s", v.Thread.Status, v.Session.Status, v.said())
			}
		})
	}
}

// The owner is not asked to go on with a run that another one has taken the place of.
func TestRunThatIsCutOffIsNoNewsWhileTheNextIsAtWork(t *testing.T) {
	h, mac := ownerDesk(t)
	now := time.Now()
	setTestNow(h, now.Add(-time.Hour))
	newTask(t, h, map[string]any{"name": "看日志", "kind": "interval", "schedule_expr": "30m", "prompt": "看看有没有报错"})
	var hub awake
	passesFrom(t, h, &hub, now, -30, -30)
	first := mac.dispatched(1)
	mac.away()
	lastSeen(t, h, mac.id, now.Add(-19*time.Minute))
	nas := newStopDevice(t, h, "nas")
	passesFrom(t, h, &hub, now, -15, 1)
	nas.dispatched(1)
	setTestNow(h, now.Add(20*time.Minute))
	for _, when := range []string{"while its device is away", "once it was stopped there"} {
		if out := must(stoppedTurns(t.Context(), h, now.Add(-time.Hour).UTC())); len(out) != 0 {
			t.Errorf("the owner is told %+v %s", out, when)
		}
		mac.connect(first.SessionID)
		mac.killed(first)
	}
}

// A device that has just left may be back in a moment, and the run is still its own then.
func TestRunThatIsCutOffHasTenMinutes(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(-60))
	id := newTask(t, h, map[string]any{"name": "看日志", "kind": "interval", "schedule_expr": "1h", "prompt": "看看有没有报错"})
	var hub awake
	minutes(t, h, &hub, 0, 0)
	first := mac.dispatched(1)
	mac.away()
	lastSeen(t, h, mac.id, evening(55))
	nas := newStopDevice(t, h, "nas")
	if n := minutes(t, h, &hub, 45, 64); n != 0 {
		t.Fatalf("%d runs beside it", n)
	}
	mac.connect(first.SessionID)
	if v := openThread(t, h, first.ThreadID); v.Session.Status != domain.SessionRunning {
		t.Fatalf("back in time, it stands as %s", v.Session.Status)
	}
	mac.answers(first, "没有报错")
	settled(t, h, first.ThreadID)
	if n := minutes(t, h, &hub, 65, 66); n != 1 {
		t.Errorf("%d runs once it is over", n)
	}
	turns := func() int {
		return mac.count(protocol.MethodDispatchCommand) + nas.count(protocol.MethodDispatchCommand)
	}
	waitForCondition(t, 3*time.Second, func() bool { return turns() > 1 }, "the next run")
	if n := turns(); n != 2 {
		t.Errorf("%d turns: %+v", n, listed(t, h, id))
	}
}

// Nobody else can do it, or the owner wants it on that device. The run may still be at work
// there when the device is back, so the next one waits for its end as always.
func TestRunThatIsCutOffIsWaitedForIfNobodyElseCanDoIt(t *testing.T) {
	for name, fields := range map[string]map[string]any{
		"no other device":     {},
		"the owner picked it": {"target_node": "mac"},
		"the other has not the directory of the conversation": {"mode": "enqueue"},
	} {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			setTestNow(h, evening(-60))
			body := map[string]any{"name": "看日志", "kind": "cron", "schedule_expr": "0 * * * *", "prompt": "看看有没有报错"}
			maps.Copy(body, fields)
			id := newTask(t, h, body)
			before := 0
			if fields["mode"] != nil {
				pressed(t, h, id)
				talk := mac.dispatched(1)
				mac.done(talk)
				settled(t, h, talk.ThreadID)
				chat(t, h, "看看这个目录", map[string]string{"thread_id": string(talk.ThreadID), "cwd": "/work/oncall"})
				mac.done(mac.dispatched(2))
				settled(t, h, talk.ThreadID)
				before = 2
			}
			ran := listed(t, h, id).RunCount
			var hub awake
			minutes(t, h, &hub, 0, 0)
			first := mac.dispatched(before + 1)
			mac.away()
			lastSeen(t, h, mac.id, evening(5))
			if len(fields) != 0 {
				newStopDevice(t, h, "nas", func(d *stopDevice, _ *domain.Node) { d.dirs = []string{"/work/else"} })
			}
			if n := minutes(t, h, &hub, 45, 70); n != 0 {
				t.Fatalf("%d runs while it is away", n)
			}
			if got := listed(t, h, id); got.LastRun.Status != "offline" || got.LastRun.Thread != first.ThreadID || !strings.Contains(got.Waiting, "上一轮还没跑完") {
				t.Errorf("the page says %q, and of the last run %+v", got.Waiting, got.LastRun)
			}
			mac.connect(first.SessionID)
			if n := minutes(t, h, &hub, 71, 73); n != 0 {
				t.Fatalf("%d runs beside the one that is still at work", n)
			}
			mac.answers(first, "没有报错")
			settled(t, h, first.ThreadID)
			if n := minutes(t, h, &hub, 74, 75); n != 1 {
				t.Errorf("%d runs to make up for it", n)
			}
			mac.dispatched(before + 2)
			if got := listed(t, h, id); got.RunCount != ran+2 || got.LastRun.Status != "running" {
				t.Errorf("%d runs, the last one %+v", got.RunCount, got.LastRun)
			}
		})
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
