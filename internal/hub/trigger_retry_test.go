package hub

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// reminder is one whose run may meet a limit everywhere, and the conversation it is in.
type reminder struct {
	*testing.T
	h      *Hub
	mac    *stopDevice
	id     domain.TriggerID
	first  protocol.DispatchCommandParams // its run
	at     time.Time
	turns  int                // that reached the device
	awake  []domain.SessionID // what is at work there
	reboot bool               // the Hub starts anew between any two steps
}

func (r *reminder) next() protocol.DispatchCommandParams {
	r.Helper()
	r.turns++
	return r.mac.dispatched(r.turns)
}

func (r *reminder) anew() {
	r.Helper()
	if r.reboot {
		r.h = rebootHub(r.T, r.h, r.mac, r.awake...)
		setTestNow(r.h, r.at)
	}
}

func remind(t *testing.T, reboot bool, harness string) *reminder {
	t.Helper()
	h, mac := ownerDesk(t)
	if harness != "" {
		if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": harness}}, "is_default": true}, nil); w.Code != http.StatusOK {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
	r := &reminder{T: t, h: h, mac: mac, at: evening(0), reboot: reboot}
	setTestNow(h, evening(-30))
	r.id = newTask(t, h, map[string]any{"name": "交周报", "kind": "once", "schedule_expr": "2026-12-23 20:00", "prompt": "提醒我交周报", "report": "web"})
	if n := clocked(t, h, r.at); n != 1 {
		t.Fatalf("%d runs", n)
	}
	r.first = r.next()
	r.awake = []domain.SessionID{r.first.SessionID}
	return r
}

func (r *reminder) limit(cmd protocol.DispatchCommandParams) {
	r.Helper()
	r.mac.failed(cmd, domain.ErrRateLimit)
	settled(r.T, r.h, cmd.ThreadID)
	r.awake = nil
}

// say has the owner say something in the conversation, which reaches the device.
func (r *reminder) say(words string) protocol.DispatchCommandParams {
	r.Helper()
	r.tell(words)
	cmd := r.next()
	if cmd.UserPrompt != words {
		r.Fatalf("the device got %q", cmd.UserPrompt)
	}
	r.awake = []domain.SessionID{cmd.SessionID}
	return cmd
}

func (r *reminder) tell(words string) {
	r.Helper()
	tell(r.T, r.h, r.first.ThreadID, words, nil)
}

// pass lets time go by. Every run the task begins meanwhile meets the limit again. A
// limit is left alone for half an hour at most, so later on a look now and then will do.
func (r *reminder) pass(d time.Duration) (runs int) {
	r.Helper()
	step := 10 * time.Minute
	for from, end := r.at, r.at.Add(d); r.at.Before(end); {
		if r.at.Sub(from) >= 2*time.Hour {
			step = 3 * time.Hour
		}
		r.at = r.at.Add(step)
		if n := clocked(r.T, r.h, r.at); n > 0 {
			runs += n
			cmd := r.next()
			if cmd.ThreadID != r.first.ThreadID {
				r.Fatal("it tries again in another conversation")
			}
			r.limit(cmd)
		}
	}
	return runs
}

func (r *reminder) turn(on bool) {
	r.Helper()
	if _, code, said := schedule(r.T, r.h, "PATCH", "/"+string(r.id), map[string]any{"enabled": on}); code != http.StatusOK {
		r.Fatalf("%d %s", code, said)
	}
}

// A run that met a limit is tried again, that one run and nothing else. Whatever comes
// after it in the conversation, whoever says it and however that goes, there is no more
// trying again, not then and not later.
func TestReminderIsTriedAgainOnlyWhileNothingElseHappens(t *testing.T) {
	for name, c := range map[string]struct {
		do      func(*reminder)
		want    bool   // it is tried again
		harness string // of the executor, if it matters
	}{
		"nobody says a word": {do: func(r *reminder) { r.limit(r.first) }, want: true},
		"he is at a limit too, before it is looked at": {do: func(r *reminder) {
			r.limit(r.first)
			r.anew()
			r.limit(r.say("算了，不用再提醒了"))
		}},
		"he is at a limit too, once it is promised": {do: func(r *reminder) {
			r.limit(r.first)
			clocked(r.T, r.h, r.at)
			r.anew()
			r.limit(r.say("算了，不用再提醒了"))
		}},
		"he is at a limit too, after it was tried again": {do: func(r *reminder) {
			r.limit(r.first)
			if n := r.pass(20 * time.Minute); n == 0 {
				r.Fatal("not tried again")
			}
			r.anew()
			r.limit(r.say("算了，不用再提醒了"))
		}},
		"he has it done, and meets a limit hours later": {do: func(r *reminder) {
			r.limit(r.first)
			clocked(r.T, r.h, r.at)
			r.mac.done(r.say("继续"))
			settled(r.T, r.h, r.first.ThreadID)
			r.awake = nil
			r.anew()
			if n := r.pass(3 * time.Hour); n != 0 {
				r.Errorf("%d runs after it was done", n)
			}
			r.limit(r.say("再润色一下"))
		}},
		"he has it done, and meets a limit three days later": {do: func(r *reminder) {
			r.limit(r.first)
			r.mac.done(r.say("继续"))
			settled(r.T, r.h, r.first.ThreadID)
			r.awake = nil
			r.anew()
			if n := r.pass(72 * time.Hour); n != 0 {
				r.Errorf("%d runs after it was done", n)
			}
			r.limit(r.say("再润色一下"))
		}},
		"his turn fails": {do: func(r *reminder) {
			r.limit(r.first)
			r.mac.failed(r.say("继续"), domain.ErrAPI5xx)
			settled(r.T, r.h, r.first.ThreadID)
			r.awake = nil
		}},
		"he stops his turn": {do: func(r *reminder) {
			r.limit(r.first)
			cmd := r.say("继续")
			if _, err := r.h.InterruptThread(r.Context(), cmd.ThreadID, "test"); err != nil {
				r.Fatal(err)
			}
			r.mac.killed(cmd)
			settled(r.T, r.h, cmd.ThreadID)
			r.awake = nil
		}},
		"his turn is still at work": {do: func(r *reminder) {
			r.limit(r.first)
			cmd := r.say("继续")
			r.anew()
			if n := r.pass(time.Hour); n != 0 {
				r.Errorf("%d runs beside him", n)
			}
			r.limit(cmd)
		}},
		"his words wait for the device": {do: func(r *reminder) {
			r.limit(r.first)
			turnedAway(r.Context(), r.h, r.say("算了，不用再提醒了").CommandID, &protocol.WireError{Code: protocol.CodeBusy, Message: "busy"})
			r.awake = nil
			if n := r.pass(time.Hour); n != 0 {
				r.Errorf("%d runs before his words", n)
			}
			r.anew()
			sendWaiting(r.Context(), r.h)
			r.limit(r.next())
		}},
		"he spoke during the run, which did not hear it": {do: func(r *reminder) {
			r.tell("算了，不用提醒了")
			r.limit(r.first)
		}},
		"he spoke during the run, which heard it": {do: func(r *reminder) {
			turn := must(r.h.store.LiveTurns(r.Context(), r.first.ThreadID))[0].Item
			waitForCondition(r.T, 5*time.Second, func() bool { return !cutOff(r.h, turn) }, "Alex to know after its restart that the run goes on")
			r.tell("算了，不用提醒了")
			var heard protocol.SteerTurnParams
			if r.mac.wait(protocol.MethodSteerTurn, 1, &heard); heard.SessionID != r.first.SessionID {
				r.Fatalf("%+v", heard)
			}
			r.limit(r.first)
		}, harness: "fake"},
		"his turn follows a run that worked": {do: func(r *reminder) {
			r.tell("再润色一下")
			r.mac.done(r.first)
			cmd := r.next()
			r.awake = []domain.SessionID{cmd.SessionID}
			r.anew()
			r.limit(cmd)
		}},
		"he stops the run at its limit": {do: func(r *reminder) {
			if _, err := r.h.InterruptThread(r.Context(), r.first.ThreadID, "test"); err != nil {
				r.Fatal(err)
			}
			r.limit(r.first)
		}},
		"he speaks while it is tried again": {do: func(r *reminder) {
			r.limit(r.first)
			for clocked(r.T, r.h, r.at) == 0 {
				r.at = r.at.Add(time.Minute)
			}
			again := r.next()
			r.awake = []domain.SessionID{again.SessionID}
			r.tell("算了，不用提醒了")
			r.anew()
			r.limit(again)
		}},
		"he goes on, and then presses the button": {do: func(r *reminder) {
			r.limit(r.first)
			clocked(r.T, r.h, r.at)
			r.limit(r.say("算了，不用再提醒了"))
			r.anew()
			if w := webCall(r.T, r.h, "POST", "/api/v1/triggers/"+string(r.id)+"/fire", nil, nil); w.Code != http.StatusOK {
				r.Fatalf("%d %s", w.Code, w.Body)
			}
			cmd := r.next()
			if cmd.ThreadID == r.first.ThreadID {
				r.Error("it goes on in the conversation he has gone on with")
			}
			r.limit(cmd)
		}},
		"he turns it off during the run": {do: func(r *reminder) {
			r.turn(false)
			r.anew()
			r.limit(r.first)
		}},
		"he turns it off before it is looked at": {do: func(r *reminder) {
			r.limit(r.first)
			r.anew()
			r.turn(false)
		}},
		"he turns it off once it is promised": {do: func(r *reminder) {
			r.limit(r.first)
			clocked(r.T, r.h, r.at)
			r.anew()
			r.turn(false)
		}},
		"he takes it over in a terminal": {do: func(r *reminder) {
			r.limit(r.first)
			if _, err := r.h.DetachSession(r.Context(), r.first.SessionID, ""); err != nil {
				r.Fatal(err)
			}
		}},
		"he gives it another name": {do: func(r *reminder) {
			r.limit(r.first)
			clocked(r.T, r.h, r.at)
			r.anew()
			if _, code, said := schedule(r.T, r.h, "PATCH", "/"+string(r.id), map[string]any{"name": "周报"}); code != http.StatusOK {
				r.Fatalf("%d %s", code, said)
			}
		}, want: true},
		"he goes on and gives it another name": {do: func(r *reminder) {
			r.limit(r.first)
			clocked(r.T, r.h, r.at)
			r.limit(r.say("算了，不用再提醒了"))
			r.anew()
			if _, code, said := schedule(r.T, r.h, "PATCH", "/"+string(r.id), map[string]any{"name": "周报"}); code != http.StatusOK {
				r.Fatalf("%d %s", code, said)
			}
		}},
	} {
		for how, reboot := range map[string]bool{"": false, ", with restarts": true} {
			t.Run(name+how, func(t *testing.T) {
				t.Parallel()
				r := remind(t, reboot, c.harness)
				r.anew()
				c.do(r)
				r.anew()
				if n := r.pass(72 * time.Hour); (n > 0) != c.want {
					t.Errorf("tried again %d times", n)
				}
				got := listed(t, r.h, r.id)
				if got.Enabled || got.Waiting != "" || (got.LastError != "") != c.want {
					t.Errorf("enabled=%v waits for %q, %q", got.Enabled, got.Waiting, got.LastError)
				}
				missed, err := missedRuns(t.Context(), r.h, time.Time{})
				if err != nil || (len(missed) == 1) != c.want {
					t.Errorf("the owner is told %+v %v", missed, err)
				}
			})
		}
	}
}

// It is time to try again, and just then the owner's words are on their way. They go
// first, and that is that.
func TestReminderIsNotTriedAgainPastWordsOnTheirWay(t *testing.T) {
	r := remind(t, false, "")
	r.limit(r.first)
	clocked(t, r.h, r.at)
	ctx, release := hold(t.Context(), r.h, r.first.ThreadID)
	r.at = r.at.Add(time.Hour)
	setTestNow(r.h, r.at)
	began := make(chan int)
	go func() { began <- r.h.TickTriggers(t.Context()) }()
	time.Sleep(200 * time.Millisecond) // it has looked and wants to go on in the conversation
	if _, err := r.h.startTurn(ctx, SendRequest{Channel: "web", ThreadID: r.first.ThreadID, Prompt: "算了，不用再提醒了"}); err != nil {
		t.Fatal(err)
	}
	r.limit(r.next())
	release()
	if n := <-began; n != 0 {
		t.Fatal("it was tried again all the same")
	}
	if n := r.pass(30 * time.Hour); n != 0 {
		t.Errorf("tried again %d times", n)
	}
	if got := listed(t, r.h, r.id); got.Enabled || got.LastError != "" {
		t.Errorf("enabled=%v %q", got.Enabled, got.LastError)
	}
}

// The run is over and what he said meanwhile goes out, and in that very moment the device
// leaves. Either it has his words, or they are still there for him to send again.
func TestOwnersWordsOutliveADeviceThatLeaves(t *testing.T) {
	for i := range 12 {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			t.Parallel()
			r := remind(t, false, "")
			r.tell("再润色一下")
			r.mac.done(r.first)
			time.Sleep(time.Duration(i) * time.Millisecond)
			r.mac.drop()
			r.mac.connect()
			waitForCondition(t, 5*time.Second, func() bool {
				sendWaiting(t.Context(), r.h)
				list := must(r.h.store.Followups(t.Context(), r.first.ThreadID))
				return len(list) == 1 && list[0].Status == store.FollowupUnsent && list[0].Text == "再润色一下" ||
					strings.Contains(openThread(t, r.h, r.first.ThreadID).said(), "再润色一下")
			}, "his words to be sent or handed back")
		})
	}
}

// He is not told of a limit that Alex waits out by itself, unless there is something he
// said that nobody got to.
func TestOwnerHearsOfALimitOnlyIfItIsHisTurn(t *testing.T) {
	for words, want := range map[string]int{"": 0, "再列一下这周做了什么": 1} {
		r := remind(t, false, "")
		if words != "" {
			r.tell(words)
		}
		r.limit(r.first)
		setTestNow(r.h, time.Now().Add(time.Hour))
		if list, err := stoppedTurns(t.Context(), r.h, time.Time{}); err != nil || len(list) != want {
			t.Errorf("after %q he is told %+v %v", words, list, err)
		}
	}
}

// A task that comes round again goes on where it met the limit, but not once the owner
// has gone on there himself.
func TestTaskAtItsLimitLeavesTheConversationToTheOwner(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(0))
	newTask(t, h, nil)
	clocked(t, h, evening(15))
	first := mac.dispatched(1)
	mac.failed(first, domain.ErrRateLimit)
	settled(t, h, first.ThreadID)
	tell(t, h, first.ThreadID, "先放着，我晚点再看", nil)
	mac.failed(mac.dispatched(2), domain.ErrRateLimit)
	settled(t, h, first.ThreadID)
	if n := clocked(t, h, evening(30)); n != 1 {
		t.Fatalf("%d runs", n)
	}
	if cmd := mac.dispatched(3); cmd.ThreadID == first.ThreadID {
		t.Error("it goes on in his conversation")
	}
}

// While it is tried again there is nothing for the owner to do, and the page does not
// ask him to. After a day there is.
func TestProgressDoesNotAskForWhatIsTriedAgain(t *testing.T) {
	r := remind(t, false, "")
	r.limit(r.first)
	look := func(when string) {
		t.Helper()
		p, err := r.h.progress(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if len(p.Owner) != 0 {
			t.Errorf("%s: asks for %+v", when, p.Owner)
		}
		if len(p.Waiting) != 1 || p.Waiting[0].Thread != r.first.ThreadID || !strings.Contains(p.Waiting[0].Detail, "再试") {
			t.Errorf("%s: waits for %+v", when, p.Waiting)
		}
		if got := listed(t, r.h, r.id); !got.Enabled || !strings.Contains(got.Waiting, "额度") {
			t.Errorf("%s: enabled=%v, waits for %q", when, got.Enabled, got.Waiting)
		}
	}
	look("at once")
	clocked(t, r.h, r.at)
	look("once it is promised")
	r.pass(20 * time.Hour)
	look("hours later")
	r.pass(8 * time.Hour)
	if p, err := r.h.progress(t.Context()); err != nil || len(p.Waiting) != 0 || !strings.Contains(fmt.Sprint(p.Owner), "没跑成") {
		t.Errorf("after a day: %+v %v", p.Owner, err)
	}
}

// He gives a reminder that is tried again another time. It runs at that time, once, and
// not before.
func TestReminderAtALimitIsGivenAnotherTime(t *testing.T) {
	for name, promised := range map[string]bool{"at once": false, "once it is promised": true} {
		t.Run(name, func(t *testing.T) {
			r := remind(t, false, "")
			r.limit(r.first)
			if promised {
				clocked(t, r.h, r.at)
			}
			if _, code, said := schedule(t, r.h, "PATCH", "/"+string(r.id), map[string]any{"schedule_expr": "2026-12-23 22:00"}); code != http.StatusOK {
				t.Fatalf("%d %s", code, said)
			}
			for _, minute := range []int{0, 30, 90, 119} {
				if n := clocked(t, r.h, evening(minute)); n != 0 {
					t.Fatalf("%d runs at minute %d", n, minute)
				}
			}
			if n := clocked(t, r.h, evening(120)); n != 1 {
				t.Fatalf("%d runs when it is time", n)
			}
			r.mac.done(r.next())
			r.at = evening(121)
			if n := r.pass(26 * time.Hour); n != 0 {
				t.Errorf("%d more", n)
			}
		})
	}
}

// Every other week something of Alex's own is broken when a task is to begin. What came
// of that is put away, and nothing else: the owner talks in a conversation of the task
// all the while.
func TestPuttingAwayARunLeavesTheOwnersWordsAlone(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(0))
	id := newTask(t, h, nil)
	if _, _, err := h.FireTriggerByID(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	first := mac.dispatched(1)
	mac.done(first)
	settled(t, h, first.ThreadID)
	threads := count(t, h, "threads")
	if _, err := h.store.Writer().Exec(`CREATE TRIGGER broken BEFORE INSERT ON instructions WHEN json_extract(NEW.item,'$.firing') IS NOT NULL BEGIN SELECT RAISE(ABORT,'disk'); END`); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	var tries sync.WaitGroup
	for range 3 {
		tries.Go(func() {
			for ctx.Err() == nil {
				if _, _, err := h.FireTriggerByID(ctx, id); err == nil {
					t.Error("it ran")
				}
			}
		})
	}
	const said = 25
	for i := range said {
		words := fmt.Sprintf("第 %d 句", i+1)
		more := map[string]any{"prompt": words, "thread_id": first.ThreadID, "force_new_session": i%2 == 0}
		if w := webCall(t, h, "POST", "/api/v1/chat/send", more, nil); w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", words, w.Code, w.Body)
		}
		mac.done(mac.dispatched(i + 2))
		settled(t, h, first.ThreadID)
	}
	stop()
	tries.Wait()
	conversation := openThread(t, h, first.ThreadID).said()
	for i := range said {
		words := fmt.Sprintf("第 %d 句", i+1)
		if !strings.Contains(conversation, "user: "+words+"\n") || !strings.Contains(conversation, "做完了："+words) {
			t.Errorf("%s or its answer is gone", words)
		}
	}
	if n := count(t, h, "threads"); n != threads {
		t.Errorf("%d conversations are left behind", n-threads)
	}
}

// A sentence comes into the very conversation a task could not go on in, before what
// the task left there is put away.
func TestPuttingAwayARunWaitsForNobody(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(0))
	id := newTask(t, h, map[string]any{"mode": "enqueue"})
	if _, _, err := h.FireTriggerByID(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	first := mac.dispatched(1)
	mac.done(first)
	settled(t, h, first.ThreadID)
	if _, err := h.store.Writer().Exec(`CREATE TRIGGER broken BEFORE INSERT ON instructions WHEN json_extract(NEW.item,'$.firing') IS NOT NULL BEGIN SELECT RAISE(ABORT,'disk'); END`); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	var tries sync.WaitGroup
	tries.Go(func() {
		for ctx.Err() == nil {
			_, _, _ = h.FireTriggerByID(ctx, id)
		}
	})
	for i := range 25 {
		words := fmt.Sprintf("第 %d 句", i+1)
		tell(t, h, first.ThreadID, words, nil)
		cmd := mac.dispatched(i + 2)
		if cmd.UserPrompt != words {
			t.Fatalf("the device got %q", cmd.UserPrompt)
		}
		mac.done(cmd)
		settled(t, h, first.ThreadID)
		if v := openThread(t, h, first.ThreadID); !strings.Contains(v.said(), "做完了："+words) {
			t.Fatalf("no answer to %q:\n%s", words, v.said())
		}
	}
	stop()
	tries.Wait()
	if v := openThread(t, h, first.ThreadID); v.Thread.Status != "completed" || v.Session.Status != domain.SessionCompleted {
		t.Errorf("it stands as %s, %s", v.Thread.Status, v.Session.Status)
	}
}

// The disk is full: not even what is left behind can be put away. That is done once
// there is room, also after a restart.
func TestWhatIsLeftBehindIsPutAwayLater(t *testing.T) {
	for name, reboot := range map[string]bool{"at the next look": false, "after a restart": true} {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			setTestNow(h, evening(0))
			newTask(t, h, nil)
			before := count(t, h, "threads")
			for _, full := range []string{
				`CREATE TRIGGER full1 BEFORE INSERT ON instructions BEGIN SELECT RAISE(ABORT,'disk'); END`,
				`CREATE TRIGGER full2 BEFORE DELETE ON sessions BEGIN SELECT RAISE(ABORT,'disk'); END`,
			} {
				if _, err := h.store.Writer().Exec(full); err != nil {
					t.Fatal(err)
				}
			}
			for range 3 {
				if n := clocked(t, h, evening(15)); n != 0 {
					t.Fatalf("%d runs", n)
				}
			}
			if n := count(t, h, "threads") - before; n != 1 {
				t.Fatalf("%d conversations are left behind, this checks nothing", n)
			}
			if _, err := h.store.Writer().Exec(`DROP TRIGGER full2`); err != nil {
				t.Fatal(err)
			}
			if reboot {
				h = rebootHub(t, h, mac)
			}
			clocked(t, h, evening(10)) // also if it is not to begin anything now
			for _, what := range []string{"threads", "sessions", "messages"} {
				if n := count(t, h, what); n != before {
					t.Errorf("%d %s", n, what)
				}
			}
		})
	}
}

// keptWaiting is a task whose run could not begin: the device was too busy to take it, so
// its words are kept. It goes off for good once.
func keptWaiting(t *testing.T, kind string) (h *Hub, mac *stopDevice, id domain.TriggerID, thread domain.ThreadID) {
	t.Helper()
	h, mac = ownerDesk(t)
	setTestNow(h, evening(-30))
	id = newTask(t, h, map[string]any{"name": "交周报", "kind": kind, "schedule_expr": map[string]string{"once": "2026-12-23 20:00", "cron": "0 20 * * *"}[kind], "prompt": "提醒我交周报"})
	if n := clocked(t, h, evening(0)); n != 1 {
		t.Fatalf("%d runs", n)
	}
	cmd := mac.dispatched(1)
	turnedAway(t.Context(), h, cmd.CommandID, &protocol.WireError{Code: protocol.CodeBusy, Message: "busy"})
	return h, mac, id, cmd.ThreadID
}

// What a task has said waits for its device. Turned off or deleted, it does not run
// once the device can take it.
func TestTaskTurnedOffTakesBackWhatWaitsForTheDevice(t *testing.T) {
	for _, kind := range []string{"once", "cron"} {
		for how, method := range map[string]string{"turned off": "PATCH", "deleted": "DELETE"} {
			for _, away := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s %s, device away: %v", kind, how, away), func(t *testing.T) {
					h, mac, id, thread := keptWaiting(t, kind)
					if away {
						mac.away()
					}
					if got := listed(t, h, id); !got.Enabled {
						t.Error("the page has no way to turn it off")
					}
					if w := webCall(t, h, method, "/api/v1/triggers/"+string(id), map[string]any{"enabled": false}, nil); w.Code != http.StatusOK {
						t.Fatalf("%d %s", w.Code, w.Body)
					}
					if away {
						mac.connect()
					}
					sendWaiting(t.Context(), h)
					clocked(t, h, evening(1))
					mac.noMore(1)
					if list, err := h.store.Followups(t.Context(), thread); err != nil || len(list) != 0 {
						t.Errorf("still waits: %+v %v", list, err)
					}
					if how == "turned off" && listed(t, h, id).Enabled {
						t.Error("still on")
					}
				})
			}
		}
	}
}

// It is turned off while the device has yet to take it, and then does not take it. There
// is nothing to keep.
func TestTaskTurnedOffBeforeTheDeviceTurnsItAway(t *testing.T) {
	for _, kind := range []string{"once", "cron"} {
		for how, method := range map[string]string{"turned off": "PATCH", "deleted": "DELETE"} {
			t.Run(kind+" "+how, func(t *testing.T) {
				h, mac := ownerDesk(t)
				setTestNow(h, evening(-30))
				id := newTask(t, h, map[string]any{"kind": kind, "schedule_expr": map[string]string{"once": "2026-12-23 20:00", "cron": "0 20 * * *"}[kind]})
				clocked(t, h, evening(0))
				cmd := mac.dispatched(1)
				if w := webCall(t, h, method, "/api/v1/triggers/"+string(id), map[string]any{"enabled": false}, nil); w.Code != http.StatusOK {
					t.Fatalf("%d %s", w.Code, w.Body)
				}
				turnedAway(t.Context(), h, cmd.CommandID, &protocol.WireError{Code: protocol.CodeBusy, Message: "busy"})
				sendWaiting(t.Context(), h)
				clocked(t, h, evening(1))
				mac.noMore(1)
				if !h.AtRest(t.Context(), cmd.ThreadID) {
					t.Error("its conversation is still at work")
				}
			})
		}
	}
}

// The device could take it by now, but something else is wrong. What the task said is not
// handed back to nobody: it is sent once that is mended.
func TestRunThatWaitedIsNotDropped(t *testing.T) {
	h, mac, id, thread := keptWaiting(t, "once")
	if _, err := h.store.Writer().Exec(`CREATE TRIGGER broken BEFORE INSERT ON instructions WHEN json_extract(NEW.item,'$.firing') IS NOT NULL BEGIN SELECT RAISE(ABORT,'disk'); END`); err != nil {
		t.Fatal(err)
	}
	for minute := range 5 {
		clocked(t, h, evening(minute+1))
		sendWaiting(t.Context(), h)
	}
	mac.noMore(1)
	if got := listed(t, h, id); !got.Enabled || got.LastRun == nil || got.LastRun.Status != "queued" || strings.Contains(got.LastRun.Words, "disk") {
		t.Errorf("enabled=%v, %+v", got.Enabled, got.LastRun)
	}
	if _, err := h.store.Writer().Exec(`DROP TRIGGER broken`); err != nil {
		t.Fatal(err)
	}
	sendWaiting(t.Context(), h)
	if cmd := mac.dispatched(2); cmd.ThreadID != thread || cmd.UserPrompt != "提醒我交周报" {
		t.Errorf("%q in %s", cmd.UserPrompt, cmd.ThreadID)
	}
}

// The owner speaks while what a task has said waits for the device. That goes first and he
// comes after it, or he goes alone if he turns the task off.
func TestOwnerSpeaksBehindARunThatWaits(t *testing.T) {
	for name, off := range map[string]bool{"and it runs": false, "and it is turned off": true} {
		t.Run(name, func(t *testing.T) {
			h, mac, id, thread := keptWaiting(t, "once")
			mac.away()
			if _, err := h.store.Writer().Exec(`UPDATE instructions SET item=json_set(item,'$.enqueued_at','2026-12-23T11:00:00Z') WHERE source='followup'`); err != nil {
				t.Fatal(err) // its time is the real one, unlike what the test makes of the clock
			}
			tell(t, h, thread, "顺便列一下这周做了什么", nil)
			if off {
				if w := webCall(t, h, "PATCH", "/api/v1/triggers/"+string(id), map[string]any{"enabled": false}, nil); w.Code != http.StatusOK {
					t.Fatalf("%d %s", w.Code, w.Body)
				}
			}
			mac.connect()
			sendWaiting(t.Context(), h)
			n := 1
			if !off {
				n++
				cmd := mac.dispatched(n)
				if cmd.UserPrompt != "提醒我交周报" {
					t.Fatalf("first comes %q", cmd.UserPrompt)
				}
				mac.done(cmd)
			}
			if cmd := mac.dispatched(n + 1); cmd.UserPrompt != "顺便列一下这周做了什么" {
				t.Fatalf("then comes %q", cmd.UserPrompt)
			}
			mac.noMore(n + 1)
			if said := openThread(t, h, thread).said(); off && !strings.Contains(said, "没有开始：你停用了这个任务") {
				t.Errorf("the conversation does not say so:\n%s", said)
			}
		})
	}
}

// The page says what a run waits for, and nothing that is not so: it has not begun, and
// nothing is to be found in its conversation. After a day it is let go like any other
// time that nothing came of.
func TestRunThatWaitsForTheDeviceSaysSo(t *testing.T) {
	for _, kind := range []string{"once", "cron"} {
		t.Run(kind, func(t *testing.T) {
			h, mac, id, thread := keptWaiting(t, kind)
			if got := listed(t, h, id); got.LastRun == nil || got.LastRun.Thread != thread || !strings.Contains(got.LastRun.Words, "mac") || strings.Contains(got.LastRun.Words, "做完") {
				t.Errorf("the device is busy: %+v", got.LastRun)
			}
			mac.away()
			if got := listed(t, h, id); got.LastRun == nil || got.LastRun.Status != "offline" || !strings.Contains(got.LastRun.Words, "mac 不在线") {
				t.Errorf("the device is away: %+v", got.LastRun)
			}
			for at := evening(10); at.Before(evening(0).Add(23 * time.Hour)); at = at.Add(30 * time.Minute) {
				clocked(t, h, at)
			}
			if missed, err := missedRuns(t.Context(), h, time.Time{}); err != nil || len(missed) != 0 {
				t.Errorf("told too early: %+v %v", missed, err)
			}
			clocked(t, h, evening(1).Add(24*time.Hour))
			clocked(t, h, evening(2).Add(24*time.Hour))
			missed, err := missedRuns(t.Context(), h, time.Time{})
			if err != nil || len(missed) != 1 {
				t.Fatalf("%+v %v", missed, err)
			}
			said := missed[0].why + missed[0].next
			if !strings.Contains(said, "12-23 20:00") || !strings.Contains(said, "mac 不在线") || strings.Contains(said, "没跑完") || strings.Contains(said, "停在哪") {
				t.Errorf("the owner reads %q", said)
			}
			mac.connect()
			sendWaiting(t.Context(), h)
			clocked(t, h, evening(3).Add(24*time.Hour))
			if kind == "once" {
				mac.noMore(1)
			} else if cmd := mac.dispatched(2); cmd.ThreadID == thread { // for the next day
				t.Error("goes on where it was let go")
			}
		})
	}
}

// What a task said and could not be sent is the owner's to send again: it would count
// as a run.
func TestOnlyTheOwnerSendsWhatATaskSaid(t *testing.T) {
	h, mac, _, thread := keptWaiting(t, "once")
	kept := must(h.store.Followups(t.Context(), thread))
	kept[0].Status, kept[0].Why = store.FollowupUnsent, "没送到" // Alex used to give it back
	if ok, err := h.store.MoveFollowup(t.Context(), kept[0], store.FollowupHeld); err != nil || !ok {
		t.Fatal(ok, err)
	}
	guest := func(r *http.Request) { r.Header.Del("X-Alex-Web") }
	for method, path := range map[string]string{"POST": "/resend", "DELETE": ""} {
		if w := webCall(t, h, method, "/api/v1/followups/"+kept[0].ID+path, nil, guest); w.Code != http.StatusForbidden {
			t.Errorf("%s by somebody else: %d %s", method, w.Code, w.Body)
		}
	}
	mac.noMore(1)
	if w := webCall(t, h, "POST", "/api/v1/followups/"+kept[0].ID+"/resend", nil, nil); w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	mac.dispatched(2)
}

// The same goes for what the owner said himself. What others said they may send again.
func TestOnlyTheOwnerSendsWhatHeSaid(t *testing.T) {
	guest := func(r *http.Request) { r.Header.Del("X-Alex-Web") }
	for who, c := range map[string]struct {
		edit func(*http.Request)
		code int
	}{"the owner": {nil, http.StatusForbidden}, "somebody else": {guest, http.StatusOK}} {
		t.Run(who, func(t *testing.T) {
			r := remind(t, false, "")
			if w := webCall(t, r.h, "POST", "/api/v1/chat/send", map[string]any{"prompt": "再列一下这周做了什么", "thread_id": r.first.ThreadID}, c.edit); w.Code != http.StatusOK {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			r.limit(r.first)
			waitForCondition(t, 5*time.Second, func() bool {
				list := must(r.h.store.Followups(t.Context(), r.first.ThreadID))
				return len(list) == 1 && list[0].Status == store.FollowupUnsent
			}, "the words to come back")
			id := must(r.h.store.Followups(t.Context(), r.first.ThreadID))[0].ID
			if w := webCall(t, r.h, "POST", "/api/v1/followups/"+id+"/resend", nil, guest); w.Code != c.code {
				t.Errorf("sent again by somebody else: %d %s", w.Code, w.Body)
			}
		})
	}
}

// Another task took the key while the words of this one waited for the device. They wait
// for that as well.
func TestRunThatWaitedStillMindsItsKey(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(-30))
	for i, at := range []string{"0 20 * * *", "5 20 * * *"} {
		newTask(t, h, map[string]any{"name": fmt.Sprintf("任务 %d", i+1), "kind": "cron", "schedule_expr": at, "coalesce_key": "nightly", "prompt": fmt.Sprintf("做第 %d 件", i+1)})
	}
	clocked(t, h, evening(0))
	turnedAway(t.Context(), h, mac.dispatched(1).CommandID, &protocol.WireError{Code: protocol.CodeBusy, Message: "busy"})
	if n := clocked(t, h, evening(5)); n != 1 {
		t.Fatalf("%d runs of the other one", n)
	}
	other := mac.dispatched(2)
	sendWaiting(t.Context(), h)
	mac.noMore(2)
	mac.done(other)
	settled(t, h, other.ThreadID)
	clocked(t, h, evening(6))
	sendWaiting(t.Context(), h)
	if cmd := mac.dispatched(3); cmd.UserPrompt != "做第 1 件" {
		t.Errorf("then comes %q", cmd.UserPrompt)
	}
	clocked(t, h, evening(7))
	mac.noMore(3)
}
