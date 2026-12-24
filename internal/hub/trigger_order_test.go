package hub

import (
	"fmt"
	"math/rand"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// work is a turn that a device has begun.
type work struct {
	cmd protocol.DispatchCommandParams
	on  *stopDevice
}

// A reminder and the owner share a conversation, and things happen there in any order:
// turns end in every way, wait for their device or are turned away by it, the owner
// speaks, stops, presses the button or turns the reminder off, and Alex starts anew.
// He may have another device go on. Whatever the order, once he has said something or
// turned it off it does not run by itself any more, until then a limit is not the end of
// it, there is one turn at a time and nothing he said gets lost.
func TestReminderAndOwnerInAnyOrder(t *testing.T) {
	rounds := 40
	if n, err := strconv.Atoi(os.Getenv("ALEX_ROUNDS")); err == nil {
		rounds = n
	}
	for seed := range rounds {
		t.Run(strconv.Itoa(seed), func(t *testing.T) {
			t.Parallel()
			rnd := rand.New(rand.NewSource(int64(seed)))
			h, mac := ownerDesk(t)
			nas := newStopDevice(t, h, "nas")
			// The real time is before all that, or after it.
			today := time.Now().AddDate(0, 0, []int{40, -40}[seed/4%2])
			fresh, due := true, time.Date(today.Year(), today.Month(), today.Day(), 20, 0, 0, 0, time.Local) // it has not run for that time
			now := due.Add(-30 * time.Minute)
			setTestNow(h, now)
			mode, tier := []string{"new_session", "enqueue"}[seed%2], "workhorse"
			if seed%4 > 1 { // an executor that hears what is said during its turn
				if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "fake"}}, "is_default": true}, nil); w.Code != http.StatusOK {
					t.Fatalf("%d %s", w.Code, w.Body)
				}
			}
			id := newTask(t, h, map[string]any{"name": "交周报", "kind": "once", "schedule_expr": due.Format("2006-01-02 15:04"), "prompt": "提醒我交周报", "report": "web", "mode": mode, "tier": tier})
			var (
				log     []string
				seen    = map[*stopDevice]int{}      // turns that reached it
				began   int                          // that reached any
				live    = map[domain.ThreadID]work{} // under way
				said    []string                     // by him
				heard   strings.Builder              // by a device
				pressed bool                         // he pressed the button just now
				passed  bool                         // the device just met a limit, another may go on with it

				// about the last run
				thread  domain.ThreadID
				before  int  // what he had said by then
				byHand  bool // the button began it, for nothing it was due for
				kept    bool // it waits for the device
				limited bool // it met a limit
				over    bool // he has said something since, or turned it off
				off     bool // he has turned it off
			)
			note := func(format string, args ...any) {
				log = append(log, now.Format("02 15:04 ")+fmt.Sprintf(format, args...))
			}
			t.Cleanup(func() {
				if t.Failed() {
					t.Log(strings.Join(log, "\n"))
				}
			})
			look := func() {
				t.Helper()
				time.Sleep(30 * time.Millisecond) // what follows on an ending does so by itself
				waitForCondition(t, 5*time.Second, func() bool {
					if _, busy := h.placing.Load(holding{}); busy {
						return false
					}
					got := map[string]bool{}
					for _, d := range []*stopDevice{mac, nas} {
						for n := range d.count(protocol.MethodDispatchCommand) {
							got[d.dispatched(n+1).CommandID] = true
						}
					}
					turns, err := h.store.LiveTurns(t.Context(), "")
					return err == nil && !slices.ContainsFunc(turns, func(d store.Delivery) bool { return d.State == "sent" && !got[d.Item.ID] })
				}, "the device to get what was sent")
				var more []work
				for _, d := range []*stopDevice{mac, nas} {
					for ; seen[d] < d.count(protocol.MethodDispatchCommand); seen[d]++ {
						more = append(more, work{d.dispatched(seen[d] + 1), d})
					}
				}
				for _, w := range more {
					cmd := w.cmd
					note("  %s gets %q", w.on.id, cmd.UserPrompt)
					if _, ok := live[cmd.ThreadID]; ok {
						t.Fatalf("two turns in one conversation")
					}
					live[cmd.ThreadID] = w
					began++
					heard.WriteString(cmd.UserPrompt + "\n")
					if !strings.HasPrefix(cmd.UserPrompt, "提醒我交周报") {
						continue
					}
					if passed {
						thread, limited, passed = cmd.ThreadID, false, false
						continue
					}
					its, owed := fresh && !now.Before(due), limited && !over
					if !pressed && !its && !kept && !owed {
						t.Fatalf("it runs by itself, though he has spoken or turned it off")
					}
					if fresh = fresh && !its; !kept {
						byHand, before, off = pressed && !its && !owed, len(said), false
					} // or it is the same run, which he may have spoken after
					over = off || byHand || slices.ContainsFunc(said[before:], func(words string) bool { return !strings.Contains(heard.String(), words) })
					thread, kept, limited, pressed = cmd.ThreadID, false, false, false
				}
			}
			// What waited may have left for the device a moment before he changed the task, and
			// goes on there. What has not left stays.
			hasLeft := func() bool {
				t.Helper()
				turns := must(h.store.LiveTurns(t.Context(), ""))
				if slices.ContainsFunc(turns, func(d store.Delivery) bool { return d.Item.Firing != nil && d.State == "queued" }) {
					t.Fatalf("it still waits in line")
				}
				return slices.ContainsFunc(turns, func(d store.Delivery) bool { return d.Item.Firing != nil })
			}
			at := func(d *stopDevice) bool {
				for _, w := range live {
					if w.on == d {
						return true
					}
				}
				return false
			}
			tick := func(d time.Duration) {
				now = now.Add(d)
				clocked(t, h, now)
				look()
			}
			end := func(how string, f func(*stopDevice, protocol.DispatchCommandParams)) {
				for tid, w := range live {
					cmd := w.cmd
					his := !strings.HasPrefix(cmd.UserPrompt, "提醒我交周报")
					note("%s: %q", how, cmd.UserPrompt)
					delete(live, tid)
					f(w.on, cmd)
					waitForCondition(t, 5*time.Second, func() bool { // more may come right after it
						var over bool
						err := h.store.Reader().QueryRow(`SELECT status<>'in_flight' FROM instructions WHERE id=?`, cmd.CommandID).Scan(&over)
						return err == nil && over && !isEnding(h, tid)
					}, "the turn to be over")
					if !his {
						limited, kept = how == "limit", how == "turned away" && !off
					}
					passed = limited && !his
					look()
					passed = false
					return
				}
			}
			for range 40 {
				switch op := rnd.Intn(19); {
				case op < 4:
					tick(time.Duration(1+rnd.Intn(40)) * time.Minute)
				case op < 7:
					end("limit", func(d *stopDevice, c protocol.DispatchCommandParams) { d.failed(c, domain.ErrRateLimit) })
				case op == 7:
					end("done", (*stopDevice).done)
				case op == 8:
					end("breaks off", func(d *stopDevice, c protocol.DispatchCommandParams) { d.failed(c, domain.ErrAPI5xx) })
				case op == 9:
					end("stopped", func(d *stopDevice, c protocol.DispatchCommandParams) {
						if _, err := h.InterruptThread(t.Context(), c.ThreadID, "test"); err != nil {
							t.Fatal(err)
						}
						d.killed(c)
					})
				case op == 10:
					end("turned away", func(_ *stopDevice, c protocol.DispatchCommandParams) { noRoom(t, h, c) })
				case op == 11 && thread != "" && rnd.Intn(3) == 0:
					words := fmt.Sprintf("第 %d 句", len(said)+1)
					to := map[string]any{"prompt": words, "thread_id": thread}
					if rnd.Intn(3) == 0 { // whatever the run waits for, he has another device do it
						to["node"] = "nas"
					}
					note("he says %q, device %v", words, to["node"])
					over = true
					if w := webCall(t, h, "POST", "/api/v1/chat/send", to, nil); w.Code != http.StatusOK {
						t.Fatalf("%d %s", w.Code, w.Body)
					}
					said = append(said, words)
					look()
				case op == 12:
					active := map[*stopDevice][]domain.SessionID{}
					for _, w := range live {
						active[w.on] = append(active[w.on], w.cmd.SessionID)
					}
					note("restart")
					nas.drop()
					h = rebootHub(t, h, mac, active[mac]...)
					setTestNow(h, now)
					nas.serve(h)
					nas.connect(active[nas]...)
					look()
				case op == 13 && rnd.Intn(4) == 0:
					note("turned off")
					off, over, fresh = true, true, false
					if _, code, words := schedule(t, h, "PATCH", "/"+string(id), map[string]any{"enabled": false}); code != http.StatusOK {
						t.Fatalf("%d %s", code, words)
					}
					kept = kept && hasLeft()
					if got := listed(t, h, id); got.Enabled {
						t.Fatalf("still on")
					}
					look()
				case op == 14 && thread != "" && rnd.Intn(3) == 0:
					note("the button")
					pressed = true
					if w := webCall(t, h, "POST", "/api/v1/triggers/"+string(id)+"/fire", nil, nil); w.Code != http.StatusOK && !strings.Contains(w.Body.String(), "它接着用的那条对话") {
						t.Fatalf("%d %s", w.Code, w.Body)
					}
					look()
					pressed = false
				case op == 15:
					note("another name")
					if _, code, words := schedule(t, h, "PATCH", "/"+string(id), map[string]any{"name": fmt.Sprintf("周报 %d", rnd.Intn(100))}); code != http.StatusOK {
						t.Fatalf("%d %s", code, words)
					}
				case op == 16 && thread != "" && rnd.Intn(4) == 0:
					due = now.Add(time.Duration(20+rnd.Intn(40)) * time.Minute)
					note("another time, %s", due.Format("02 15:04"))
					fresh, off, over = true, true, true // the run before that is over
					if _, code, words := schedule(t, h, "PATCH", "/"+string(id), map[string]any{"schedule_expr": due.Format("2006-01-02 15:04"), "enabled": true}); code != http.StatusOK {
						t.Fatalf("%d %s", code, words)
					}
					kept = kept && hasLeft()
				case op == 17 && !at(mac):
					if !kept { // what he said goes first, see TestOwnersWordsOutliveADeviceThatLeaves
						sendWaiting(t.Context(), h)
					}
					if look(); at(mac) { // it left for the device a moment ago
						break
					}
					note("the device is away for a while")
					mac.away()
					tick(time.Duration(10+rnd.Intn(300)) * time.Minute)
					sendWaiting(t.Context(), h)
					mac.connect()
					look()
				case op == 18:
					note("what waits is sent")
					sendWaiting(t.Context(), h)
					look()
				}
			}
			// The limit is over some day, if nobody has spoken.
			if limited && !over && len(live) == 0 && now.Before(due.Add(22*time.Hour)) {
				note("nothing else happens")
				before := began
				for range 8 {
					tick(10 * time.Minute)
				}
				if began == before {
					t.Fatalf("not tried again: %+v", listed(t, h, id))
				}
			}
			var waiting strings.Builder
			for _, th := range must(h.store.ListThreads(t.Context(), 100)) {
				for _, f := range must(h.store.Followups(t.Context(), th.ID)) {
					waiting.WriteString(f.Text + "\n")
				}
				waiting.WriteString(openThread(t, h, th.ID).said())
			}
			for _, words := range said {
				if !strings.Contains(waiting.String(), words) {
					t.Fatalf("%s is lost", words)
				}
			}
			if v := listed(t, h, id); v.Enabled && over && !kept && !fresh && !slices.ContainsFunc(must(h.store.TriggerRuns(t.Context(), id)), func(r store.TriggerRun) bool { return r.Live }) {
				t.Fatalf("still on: %+v", v)
			}
		})
	}
}
