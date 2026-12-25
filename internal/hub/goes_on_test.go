package hub

import (
	"net/http"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
)

// Without a classifier a sentence that points nowhere goes on where the owner
// spoke last, whichever entry that was and whichever he uses now. What he asks
// to be a new matter is one, and a day later nothing goes on by itself.
func TestOneConversationFromEveryEntry(t *testing.T) {
	for _, order := range [][]string{{"本机", "域名", "飞书"}, {"飞书", "本机", "域名"}, {"域名", "飞书", "本机"}} {
		t.Run(order[0], func(t *testing.T) {
			h, mac := ownerDesk(t)
			first := ownerEntries[order[0]](t, h, "", "整理手册")
			mac.rest(1)
			for i, words := range []string{"再加一节", "写短一点"} {
				res := ownerEntries[order[i+1]](t, h, "", words)
				if res.ThreadID != first.ThreadID || res.RouteAction != "append_warm" || res.RouteReason != "接着最近一条对话" {
					t.Fatalf("%s from %s: %+v", words, order[i+1], res)
				}
				mac.rest(i + 2)
			}
			if n := threadCount(t, h); n != 1 {
				t.Fatalf("%d conversations", n)
			}
			other := newOnWeb(viaDomain)(t, h, "", "另外查一下账单")
			if other.ThreadID == first.ThreadID || threadCount(t, h) != 2 {
				t.Fatalf("a new matter: %+v", other)
			}
			mac.rest(4)
			// He opens the first one again, and is there from then on.
			sayOnWeb(viaLocal)(t, h, first.ThreadID, "加上目录")
			mac.rest(5)
			for i, name := range order {
				if next := ownerEntries[name](t, h, "", "再检查一遍"); next.ThreadID != first.ThreadID {
					t.Fatalf("%s goes on in %q", name, next.RouteReason)
				}
				mac.rest(6 + i)
			}
			setTestNow(h, h.now().Add(25*time.Hour))
			if later := ownerEntries[order[2]](t, h, "", "写短一点"); later.RouteAction != "new_session" {
				t.Fatalf("a day later: %+v", later)
			}
		})
	}
}

// An answer that comes in, or work Alex does by itself, is no word of the owner's.
func TestGoesOnWhereHeSpokeNotWhereSomethingHappened(t *testing.T) {
	h, mac := ownerDesk(t)
	slow := chat(t, h, "核对账单", map[string]string{"harness": "cc"})
	cmd := mac.dispatched(1)
	quick := chat(t, h, "整理手册", map[string]string{"harness": "cc"})
	mac.rest(2)
	mac.answers(cmd, "账单核对好了")
	if res := sayInFeishu(t, h, "", "再加一节"); res.ThreadID != quick.ThreadID {
		t.Fatalf("goes on with %s, he spoke in %s last (and before in %s)", res.ThreadID, quick.ThreadID, slow.ThreadID)
	}
}

// What waited goes out while he is busy with something else. He said it before.
func TestWhatGoesOutLaterWasSaidBefore(t *testing.T) {
	h, mac := ownerDesk(t)
	slow := newOnWeb(viaLocal)(t, h, "", "核对账单")
	cmd := mac.dispatched(1)
	speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "再对一下去年的", "thread_id": string(slow.ThreadID), "effort": "high"}, viaLocal)
	quick := newOnWeb(viaLocal)(t, h, "", "整理手册")
	mac.rest(2)
	mac.answers(cmd, "账单对上了")
	if later := mac.dispatched(3); later.ThreadID != slow.ThreadID {
		t.Fatalf("%+v", later)
	}
	if on := timelineOf(t, h, "").GoesOn; on == nil || on.ID != quick.ThreadID {
		t.Errorf("the page changes under his hands to %+v", on)
	}
	if res := sayOnWeb(viaDomain)(t, h, "", "再加一节"); res.ThreadID != quick.ThreadID {
		t.Errorf("goes on in %s, he spoke in %s last", res.ThreadID, quick.ThreadID)
	}
}

// What he has put away, or goes on with in a terminal, is over here. What comes
// next is neither put into it nor into one from before it.
func TestAfterWhatHePutAwayANewMatterBegins(t *testing.T) {
	for name, tell := range ownerEntries {
		for how, over := range map[string]func(*testing.T, *Hub, SendResult, domain.SessionID) int{
			"archived": func(t *testing.T, h *Hub, last SendResult, _ domain.SessionID) int {
				return webCall(t, h, "PATCH", "/api/v1/threads/"+string(last.ThreadID), map[string]any{"archived": true}, viaDomain).Code
			},
			"terminal": func(t *testing.T, h *Hub, _ SendResult, sess domain.SessionID) int {
				return webCall(t, h, "POST", "/api/v1/sessions/"+string(sess)+"/detach", map[string]string{}, viaLocal).Code
			},
		} {
			t.Run(name+"/"+how, func(t *testing.T) {
				h, mac := ownerDesk(t)
				before := newOnWeb(viaLocal)(t, h, "", "整理手册")
				mac.rest(1)
				last := newOnWeb(viaLocal)(t, h, "", "核对账单")
				cmd := mac.rest(2)
				waitForCondition(t, 3*time.Second, func() bool { return over(t, h, last, cmd.SessionID) == http.StatusOK }, "it to be over")
				if on := timelineOf(t, h, "").GoesOn; on != nil {
					t.Errorf("the page says he goes on with %+v", on)
				}
				if res := tell(t, h, "", "查一下发票"); res.ThreadID == before.ThreadID || res.ThreadID == last.ThreadID {
					t.Errorf("went into what is over or was before it: %+v", res)
				}
				if away, err := h.store.Archived(t.Context(), last.ThreadID); err != nil || away != (how == "archived") {
					t.Errorf("archived: %v %v", away, err)
				}
			})
		}
	}
}

// Nor is what waits to be done if a schedule or the command line put it there.
func TestWhatOthersHaveWaitingIsNotHisWord(t *testing.T) {
	t.Run("command line", func(t *testing.T) {
		h, mac := ownerDesk(t)
		busyOne := newOnWeb(viaLocal)(t, h, "", "核对账单")
		mac.dispatched(1)
		quick := newOnWeb(viaLocal)(t, h, "", "整理手册")
		mac.rest(2)
		speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "顺便改一下", "thread_id": string(busyOne.ThreadID)}, noOwner)
		if held, err := h.store.Followups(t.Context(), busyOne.ThreadID); err != nil || len(held) != 1 {
			t.Fatalf("%+v %v", held, err)
		}
		if res := sayOnWeb(viaDomain)(t, h, "", "再加一节"); res.ThreadID != quick.ThreadID {
			t.Errorf("goes on in %s, he spoke in %s last", res.ThreadID, quick.ThreadID)
		}
	})
	t.Run("schedule", func(t *testing.T) {
		h, mac := ownerDesk(t)
		base := time.Now()
		id := newTask(t, h, map[string]any{"name": "交周报", "kind": "once", "schedule_expr": base.Add(48 * time.Hour).Format("2006-01-02 15:04"), "prompt": "提醒我交周报", "target_node": "mac"})
		nas := newStopDevice(t, h, "nas")
		work := chat(t, h, "整理手册", map[string]string{"harness": "cc", "node": "nas"})
		if w := webCall(t, h, "POST", "/api/v1/timeline/seen", map[string]string{"id": timelineOf(t, h, "").Rows[0].ID}, viaLocal); w.Code != http.StatusOK {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		nas.answers(nas.dispatched(1), "手册分三章")
		waitForCondition(t, 3*time.Second, func() bool { return len(board(t, h).Done) == 1 }, "it to be done")
		setTestNow(h, base.Add(200*time.Minute))
		pressed(t, h, id)
		run := mac.dispatched(1)
		busy(t, h, run) // its device goes to sleep on it
		mac.away()
		if held, err := h.store.Followups(t.Context(), run.ThreadID); err != nil || len(held) != 1 {
			t.Fatalf("%+v %v", held, err)
		}
		setTestNow(h, base.Add(400*time.Minute))
		v := timelineOf(t, h, "")
		if v.Away == nil || v.Away.Done != 1 {
			t.Errorf("what was done while he was away: %+v", v.Away)
		}
		if res := sayOnWeb(viaDomain)(t, h, "", "再加一节"); res.ThreadID != work.ThreadID {
			t.Errorf("goes on in %s, he spoke in %s last", res.ThreadID, work.ThreadID)
		}
	})
}

// What he answers to a run of a schedule is about that alone.
func TestAfterARunOfAScheduleANewMatterBegins(t *testing.T) {
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			before := sayOnWeb(viaLocal)(t, h, "", "整理手册")
			mac.rest(1)
			tr := scheduled(t, h, "cron", "0 9 * * *")
			pressed(t, h, tr.ID)
			run := mac.dispatched(2)
			mac.answers(run, "都正常")
			sayOnWeb(viaLocal)(t, h, run.ThreadID, "再看一眼磁盘")
			mac.rest(3)
			if res := tell(t, h, "", "再加一节"); res.ThreadID == run.ThreadID || res.ThreadID == before.ThreadID {
				t.Errorf("went on in %s", res.ThreadID)
			}
		})
	}
}

// What he says while Alex gets to know him is about that alone.
func TestAfterTheMeetingANewMatterBegins(t *testing.T) {
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			h.cfg.HomeDir = t.TempDir()
			before := tell(t, h, "", "整理手册")
			mac.rest(1)
			m, err := beginMeeting(t.Context(), h)
			if err != nil {
				t.Fatal(err)
			}
			sayOnWeb(viaLocal)(t, h, m.Thread, "叫我小李")
			mac.rest(2)
			if res := tell(t, h, "", "查一下账单"); res.RouteAction != "new_session" || res.ThreadID == m.Thread || res.ThreadID == before.ThreadID {
				t.Fatalf("%+v", res)
			}
		})
	}
}

// Small talk has one conversation, however long ago the last of it was.
func TestSmallTalkGoesOnWeeksLater(t *testing.T) {
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			d := sorted(t, h)
			d.says(decide.Chat, "", 0.9)
			first := tell(t, h, "", "珠峰有多高")
			mac.rest(1)
			for i := range 25 {
				chat(t, h, "整理第"+string(rune('A'+i))+"份资料", map[string]string{"harness": "cc"})
				mac.rest(i + 2)
			}
			setTestNow(h, h.now().Add(20*24*time.Hour))
			d.says(decide.Chat, "", 0.9)
			if later := tell(t, h, "", "晚饭吃什么好"); later.ThreadID != first.ThreadID {
				t.Fatalf("%+v", later)
			}
		})
	}
}
