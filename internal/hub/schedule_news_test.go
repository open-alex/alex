package hub

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// rings lists what has come in Feishu since a call. A change to what is there already
// makes no sound.
func (r *awayRig) rings(since int) (out []string) {
	for _, c := range r.mock.snapshotCalls()[since:] {
		if c.Method == http.MethodPost && strings.Contains(c.Path, "/im/v1/messages") && !strings.Contains(c.Path, "/reactions") {
			out = append(out, readable(c.Body))
		}
	}
	return out
}

func (r *awayRig) calls() int { return len(r.mock.snapshotCalls()) }

// breaks ends a turn without a result.
func (r *awayRig) breaks(res SendResult, class domain.ErrorClass, message string) {
	r.Helper()
	r.fail(res, class, message)
	waitForCondition(r.T, 3*time.Second, func() bool { return r.h.AtRest(r.Context(), res.ThreadID) }, "the turn to be wound up")
}

// everyHour has Alex look for something every hour, asked for in Feishu.
func (r *awayRig) everyHour() SendResult {
	r.Helper()
	dm := r.dm("om_ask", "每小时看看新提交")
	r.asks(dm, map[string]any{"action": "schedule", "what": "do", "name": "看新提交", "then": "看", "cron": "@every 1h"})
	r.answers(dm, "好的")
	r.settled("om_ask", "好的")
	return dm
}

// Feishu was gone for an hour. He gets the last reminder and how many went by, not all
// sixty of them.
func TestAfterAnOutageOnlyTheLastOfASchedule(t *testing.T) {
	r := started(t)
	res := r.say("", "每分钟提醒我看一眼烤箱，每小时提醒我喝水")
	r.asks(res, map[string]any{"action": "schedule", "what": "remind", "then": "看一眼烤箱", "cron": "@every 1m"})
	r.asks(res, map[string]any{"action": "schedule", "what": "remind", "then": "喝水", "cron": "@every 1h"})
	r.finish(res)
	r.tick(time.Minute)
	r.want(1, "提醒你：看一眼烤箱")
	r.online(false)
	for i := range 60 {
		if r.tick(time.Minute); i == 30 {
			r.restart()
		}
	}
	var said int
	if err := r.h.store.Reader().QueryRow(`SELECT COUNT(*) FROM messages WHERE thread_id=? AND sender_id=?`, res.ThreadID, store.NewsSender).Scan(&said); err != nil || said != 62 {
		t.Fatalf("the page has %d: %v", said, err)
	}
	r.online(true)
	for range 3 {
		r.tick(10 * time.Second)
	}
	r.want(3)
	cards := r.cards()[1:]
	slices.SortFunc(cards, func(a, b string) int { return len(a) - len(b) })
	has(t, cards[0], "提醒你：喝水")
	has(t, cards[1], "提醒你：看一眼烤箱", "中间错过 59 条", linkTo(res))
	if strings.Contains(cards[0], "错过") {
		t.Errorf("only one was due: %q", cards[0])
	}
	r.tick(time.Minute)
	r.want(4, "提醒你：看一眼烤箱")
	if last := r.cards()[3]; strings.Contains(last, "错过") {
		t.Errorf("he has heard of it: %q", last)
	}
}

func TestAfterAnOutageOnlyTheLastResult(t *testing.T) {
	r := started(t)
	dm := r.everyHour()
	r.online(false)
	since := r.calls()
	for i := range 4 {
		r.answers(r.run(), fmt.Sprint("结果", i))
		r.tick(time.Second)
	}
	if said := newsIn(t, r.h, dm.ThreadID); len(said) != 4 {
		t.Fatalf("%q", said)
	}
	r.online(true)
	for range 3 {
		r.tick(10 * time.Second)
	}
	if got := r.rings(since); len(got) != 1 || !strings.Contains(got[0], "结果3") || !strings.Contains(got[0], "中间错过 3 条") {
		t.Errorf("%q", got)
	}
}

// News that comes in while the notices are being gone through is not among them, and
// has to go out the next time.
func TestNewsIsNotDroppedBetweenTwoLooks(t *testing.T) {
	r := started(t)
	res := r.say("", "提醒我一小时后喝水")
	r.asks(res, map[string]any{"action": "schedule", "what": "remind", "then": "喝水", "seconds": 3600})
	r.finish(res)
	r.forward(time.Hour)
	r.h.TickTriggers(t.Context())
	r.n.deliver(t.Context(), r.h.GetFeishuConfig(t.Context()), nil, true)
	r.want(0)
	r.wait(10 * time.Second)
	r.want(1, "提醒你：喝水")
}

// A limit lasts for hours. He hears of it once, in the program's own words, which may
// say how long, and again only if it worked meanwhile or he has changed the task.
func TestTheSameTroubleIsToldOnce(t *testing.T) {
	for _, private := range []bool{true, false} {
		t.Run(fmt.Sprint("private notices ", private), func(t *testing.T) {
			r := started(t)
			r.private(private)
			dm := r.everyHour()
			since := r.calls()
			limit := func(times, said, rings int) {
				t.Helper()
				for range times {
					r.breaks(r.run(), domain.ErrRateLimit, "limit reached, resets 3pm")
					r.tick(time.Minute)
					r.tick(time.Minute)
				}
				if got := newsIn(t, r.h, dm.ThreadID); len(got) != said {
					t.Fatalf("%d times: %q", len(got), got)
				}
				if got := r.rings(since); len(got) != rings {
					t.Fatalf("Feishu got %d: %q", len(got), got)
				}
			}
			limit(5, 1, 1)
			has(t, newsIn(t, r.h, dm.ThreadID)[0], "「看新提交」", "没做成", "额度用完了", "resets 3pm", "跑成功之前，再失败不再重复提醒")
			r.restart()
			limit(1, 1, 1)
			r.answers(r.run(), "有两个")
			r.tick(time.Second)
			limit(2, 3, 3) // the result, and the next time it failed
			edit := func(what string) {
				t.Helper()
				if w := r.web("PATCH", "/api/v1/triggers/"+string(only(t, r.h).ID), map[string]any{"prompt": what}); w.Code != http.StatusOK {
					t.Fatal(w.Code, w.Body)
				}
			}
			edit("只看主干")
			for range 5 { // with nothing new to say
				r.tick(time.Minute)
				limit(0, 3, 3)
			}
			if private {
				return // of the card, see oldNews
			}
			limit(2, 4, 4)
			// What he did not know when he changed it is worth a word.
			run := r.run()
			edit("看所有分支")
			r.breaks(run, domain.ErrRateLimit, "limit")
			r.tick(time.Minute)
			r.tick(time.Minute)
			limit(0, 5, 5)
		})
	}
}

// Every step a run wants approved is worth a word, not only the first.
func TestEachApprovalOfARunIsTold(t *testing.T) {
	r := started(t)
	r.private(false)
	dm := r.everyHour()
	since := r.calls()
	run := r.run()
	for i, step := range []string{"git fetch", "git push"} {
		id := fmt.Sprint("ap_", i)
		r.ask(run, id, step)
		for range 4 {
			r.tick(time.Minute)
		}
		if said, rings := newsIn(t, r.h, dm.ThreadID), r.rings(since); len(said) != i+1 || len(rings) != i+1 || !strings.Contains(rings[i], "停下来等你批准") {
			t.Fatalf("after %s: %q %q", step, said, rings)
		}
		if w := r.web("POST", "/api/v1/approvals/"+id+"/resolve", map[string]any{"decision": "approve"}); w.Code != http.StatusOK {
			t.Fatal(w.Code, w.Body)
		}
	}
}

// A run that could not even begin is told where he asked for it.
func TestARunThatDidNotBeginIsTold(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(0))
	res := speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": "明天早上8点看看有没有新提交"}, viaLocal)
	cmd := mac.dispatched(1)
	asks(t, h, cmd, map[string]any{"action": "schedule", "what": "do", "name": "看新提交", "then": "看新提交", "at": "2026-12-24T08:00", "today": "2026-12-23"})
	mac.done(cmd)
	mac.away()
	for i := range 30 {
		clocked(t, h, time.Date(2026, 12, 24, 8, 0, 0, 0, time.Local).Add(time.Duration(i)*time.Hour))
	}
	said := newsIn(t, h, res.ThreadID)
	if len(said) != 1 || !mustThread(t, h, res.ThreadID).Unread {
		t.Fatalf("%q", said)
	}
	has(t, said[0], "「看新提交」", "不在线", "[自动化页](/automations)", "重新定个时间")
}

// A schedule he turns off by saying so takes the run along that has not begun yet.
func TestTurningOffTakesBackTheRunInLine(t *testing.T) {
	h, mac := ownerDesk(t)
	oneAtATime(t, h)
	setTestNow(h, evening(0))
	speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": "每天早上8点看看有没有新提交"}, viaLocal)
	cmd := mac.dispatched(1)
	id := asks(t, h, cmd, map[string]any{"action": "schedule", "what": "do", "then": "看新提交", "cron": "0 8 * * *"})["schedule_id"]
	mac.done(cmd)
	settled(t, h, cmd.ThreadID)
	speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": "早上那个别看了"}, viaLocal)
	cmd = mac.dispatched(2)
	eight := time.Date(2026, 12, 24, 8, 0, 0, 0, time.Local)
	if n := clocked(t, h, eight); n != 1 {
		t.Fatalf("%d are in line", n)
	}
	run := listed(t, h, only(t, h).ID).LastRun
	has(t, asks(t, h, cmd, map[string]any{"action": "cancel_schedule", "schedule_id": id})["receipt"].(string), "已停用定时")
	mac.done(cmd)
	settled(t, h, cmd.ThreadID)
	clocked(t, h, eight.Add(time.Minute))
	mac.noMore(2)
	if at := openThread(t, h, run.Thread); at.Thread.Status != "interrupted" {
		t.Errorf("it stands as %s:\n%s", at.Thread.Status, at.said())
	}
}

// Only he can say that he has seen something.
func TestOthersCannotMarkWhatHeHasNotSeen(t *testing.T) {
	r := started(t)
	res := r.say("", "提醒我一小时后喝水")
	r.asks(res, map[string]any{"action": "schedule", "what": "remind", "then": "喝水", "seconds": 3600})
	r.finish(res)
	r.tick(time.Hour)
	addTestCollaborator(t, r.h)
	for name, from := range map[string]func(*http.Request){
		"somebody he works with": func(q *http.Request) {
			q.Header.Set("X-Alex-Principal", "ops")
			q.Header.Set("Authorization", "Bearer ops-token")
		},
		"a visitor of the domain": func(q *http.Request) {
			q.RemoteAddr, q.Host = "192.0.2.10:443", "alex.example.org"
			q.Header.Set("X-Forwarded-Proto", "https")
			q.Header.Set("Origin", "https://alex.example.org")
		},
		"somebody in the same network": func(q *http.Request) { q.RemoteAddr, q.Host = "192.168.1.9:4000", "192.168.1.2:9740" },
	} {
		if w := webCall(t, r.h, "POST", "/api/v1/threads/"+string(res.ThreadID)+"/seen", nil, from); w.Code < 400 || !r.unread(res.ThreadID) {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
}

// Whatever he wants to hear of is told with its own answer, once.
func TestEachOfHisWordsGetsItsOwnAnswer(t *testing.T) {
	h, mac := ownerDesk(t)
	n := &ownerNotices{hub: h}
	tick := func() {
		setTestNow(h, h.now().Add(10*time.Second))
		h.TickTriggers(t.Context())
		n.tick(t.Context())
	}
	tick()
	told := func(want ...string) {
		t.Helper()
		tick()
		rows, err := h.store.Reader().Query(`SELECT m.content FROM outbox o JOIN messages m ON m.id=json_extract(o.payload_json,'$.say') WHERE o.idempotency_key LIKE 'notice-job-%' AND o.status='pending' ORDER BY o.rowid`)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rows.Close() }()
		var got []string
		for rows.Next() {
			var text string
			_ = rows.Scan(&text)
			got = append(got, text)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("told %q, want %q", got, want)
		}
	}
	say := func(text, tid string) SendResult {
		t.Helper()
		return speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": text, "thread_id": tid, "harness": "cc"}, viaLocal)
	}
	await := map[string]any{"action": "tell_when_done"}
	answers := func(cmd protocol.DispatchCommandParams, text string) {
		mac.event(cmd.SessionID, protocol.EventSessionStarted, map[string]any{"command_id": cmd.CommandID, "cli_session_ref": "cli-1"})
		mac.event(cmd.SessionID, protocol.EventAssistantMessage, map[string]any{"text": text, "command_id": cmd.CommandID})
		mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
	}

	tid := string(say("把测试跑一遍，跑完告诉我", "").ThreadID)
	first := mac.dispatched(1)
	asks(t, h, first, await)
	if !say("再把手册理一遍，也告诉我", tid).Held {
		t.Fatal("it does not wait")
	}
	answers(first, "测试都通过")
	second := mac.dispatched(2)
	asks(t, h, second, await)
	told("测试都通过") // although something else goes on there
	say("顺便看看磁盘", tid)
	answers(second, "手册理好了")
	third := mac.dispatched(3)
	told("测试都通过", "手册理好了")
	answers(third, "磁盘还够")
	waitForCondition(t, 3*time.Second, func() bool { return h.AtRest(t.Context(), domain.ThreadID(tid)) }, "all of it to be over")
	tick()
	told("测试都通过", "手册理好了")
}

// Two sentences that were answered together are one answer.
func TestWordsAnsweredTogetherAreToldOnce(t *testing.T) {
	r := started(t)
	res := r.say("", "把测试跑一遍，跑完告诉我")
	r.asks(res, map[string]any{"action": "tell_when_done"})
	if more := r.say(res.ThreadID, "也看看格式，好了告诉我"); !more.Steered {
		t.Fatalf("%+v", more)
	}
	r.asks(res, map[string]any{"action": "tell_when_done"})
	r.answers(res, "都通过，格式也对。")
	for range 3 {
		r.tick(10 * time.Second)
	}
	r.want(1, "都通过，格式也对。")
}

// He asked in Feishu to be told. A change to the old card does not ring, so a short
// message does, once. Where the answer itself came as a message, that was it.
func TestDoneRingsInFeishu(t *testing.T) {
	for _, tc := range []struct {
		name    string
		process bool
		private bool
		end     func(r *awayRig, res SendResult)
		under   string
		says    string // the new message
	}{
		{"done", true, false, func(r *awayRig, res SendResult) { r.answers(res, "跑完了，都通过。") }, "跑完了，都通过。", "有结果了"},
		{"done, with other notices on", true, true, func(r *awayRig, res SendResult) { r.answers(res, "跑完了，都通过。") }, "跑完了，都通过。", "有结果了"},
		{"failed", true, false, func(r *awayRig, res SendResult) { r.breaks(res, domain.ErrQuotaExhaust, "limit") }, "limit", "没做完"},
		{"failed, with other notices on", true, true, func(r *awayRig, res SendResult) { r.breaks(res, domain.ErrQuotaExhaust, "limit") }, "limit", "没做完"},
		{"the answer is the message", false, true, func(r *awayRig, res SendResult) { r.answers(res, "跑完了，都通过。") }, "跑完了，都通过。", "跑完了，都通过。"},
		{"the answer is too long for the card", true, true, func(r *awayRig, res SendResult) {
			r.answers(res, "跑完了。"+strings.Repeat("这一项也通过了。", 4000))
		}, "跑完了。", "跑完了。"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := started(t)
			r.private(tc.private)
			cfg := r.h.GetFeishuConfig(t.Context())
			cfg.ShowProcess = &tc.process
			if _, err := r.h.UpdateFeishuConfig(t.Context(), cfg); err != nil {
				t.Fatal(err)
			}
			dm := r.dm("om_ask", "把测试跑一遍，跑完告诉我")
			r.asks(dm, map[string]any{"action": "tell_when_done"})
			if tc.process {
				waitForCondition(t, 3*time.Second, func() bool { return len(r.rings(0)) == 1 }, "the card")
			}
			r.tick(10 * time.Minute)
			since := r.calls()
			tc.end(r, dm)
			r.settled("om_ask", tc.under)
			for range 4 {
				r.tick(30 * time.Second)
			}
			r.restart()
			r.tick(time.Minute)
			got := r.rings(since)
			if len(got) == 0 || !strings.Contains(got[len(got)-1], tc.says) && len(got) == 1 {
				t.Fatalf("%q", got)
			}
			short := strings.Contains(got[0], "没做完") || strings.Contains(got[0], "有结果了")
			if short && (len(got) != 1 || !strings.Contains(got[0], "把测试跑一遍，跑完告诉我") || !strings.Contains(got[0], linkTo(dm))) {
				t.Errorf("%q", got)
			}
			for _, text := range got {
				if !short && strings.Contains(text, "有结果了") {
					t.Errorf("rings again: %q", text)
				}
			}
			r.want(0) // it came below his words
		})
	}
}

// A goal goes on after the turn it was set in. He hears of it when it is reached, even
// if the last answer came as a message long before that.
func TestDoneWaitsForTheGoal(t *testing.T) {
	for _, process := range []bool{true, false} {
		t.Run(fmt.Sprint("shows the process ", process), func(t *testing.T) {
			r := started(t)
			r.private(false)
			cfg := r.h.GetFeishuConfig(t.Context())
			cfg.ShowProcess = &process
			if _, err := r.h.UpdateFeishuConfig(t.Context(), cfg); err != nil {
				t.Fatal(err)
			}
			dm := r.dm("om_ask", "把登录页交付上线，做完告诉我")
			r.asks(dm, map[string]any{"action": "goal", "goal": "登录页上线"})
			r.asks(dm, map[string]any{"action": "tell_when_done"})
			r.answers(dm, "先提交了，等检查。")
			r.settled("om_ask", "先提交了，等检查。")
			before := len(r.rings(0))
			for range 3 {
				r.tick(time.Minute)
			}
			if got := r.rings(0); len(got) != before {
				t.Fatalf("it is not over yet: %q", got[before:])
			}
			if err := r.h.store.UpdateMissionStatus(t.Context(), mustThread(t, r.h, dm.ThreadID).MissionID, domain.MissionCompleted); err != nil {
				t.Fatal(err)
			}
			for range 3 {
				r.tick(time.Minute)
			}
			if got := r.rings(0)[before:]; len(got) != 1 || !strings.Contains(got[0], "「把登录页交付上线，做完告诉我」有结果了。") {
				t.Errorf("%q", got)
			}
		})
	}
}

// What a wait leads to is a turn that nobody's words began. Its answer is what he waits
// for, although he said something else in between.
func TestDoneIsWhatTheWaitLedTo(t *testing.T) {
	h, mac := ownerDesk(t)
	n := &ownerNotices{hub: h}
	tick := func(d time.Duration) {
		setTestNow(h, h.now().Add(d))
		h.TickTriggers(t.Context())
		n.tick(t.Context())
	}
	tick(0)
	res := speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": "过两分钟接着跑，跑完告诉我"}, viaLocal)
	cmd := mac.dispatched(1)
	asks(t, h, cmd, map[string]any{"action": "tell_when_done"})
	asks(t, h, cmd, map[string]any{"action": "wait", "until": "time", "seconds": 120, "then": "接着跑"})
	mac.finds(cmd, "好的，过两分钟接着跑。")
	speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "现在几点", "thread_id": string(res.ThreadID)}, viaLocal)
	mac.finds(mac.dispatched(2), "八点。")
	tick(3 * time.Minute)
	h.tickControls(t.Context())
	mac.finds(mac.dispatched(3), "跑完了，都通过。")
	tick(time.Minute)
	told := func() (out []string) {
		t.Helper()
		rows, err := h.store.UnsentNews(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range rows {
			out = append(out, n.Text)
		}
		return out
	}
	if got := told(); len(got) != 0 {
		t.Fatalf("it is still open: %q", got)
	}
	if err := h.store.UpdateMissionStatus(t.Context(), mustThread(t, h, res.ThreadID).MissionID, domain.MissionCompleted); err != nil {
		t.Fatal(err)
	}
	h.TickTriggers(t.Context())
	if got := told(); !slices.Equal(got, []string{"跑完了，都通过。"}) {
		t.Errorf("%q", got)
	}
}

// A turn that has only just ended may still be handed to another executor.
func TestDoneWaitsUntilTheTurnIsWoundUp(t *testing.T) {
	r := started(t)
	res := r.say("", "把测试跑一遍，跑完告诉我")
	r.asks(res, map[string]any{"action": "tell_when_done"})
	r.answers(res, "都通过。")
	ending := func(n int) {
		r.h.mu.Lock()
		defer r.h.mu.Unlock()
		r.h.ending[res.ThreadID] += n
	}
	ending(1)
	r.tick(time.Minute)
	r.want(0)
	if r.unread(res.ThreadID) {
		t.Error("the page says so already")
	}
	ending(-1)
	r.tick(time.Minute)
	r.want(1, "都通过。")
}

// The old card takes no more changes, so the answer comes as a message after all. While
// it is on its way nothing says that it is there.
func TestDoneRingsOnceWhenTheOldCardIsGone(t *testing.T) {
	r := started(t)
	dm := r.dm("om_ask", "把测试跑一遍，跑完告诉我")
	r.asks(dm, map[string]any{"action": "tell_when_done"})
	waitForCondition(t, 3*time.Second, func() bool { return len(r.rings(0)) == 1 }, "the card")
	r.tamper(func(m *mockFeishuOpenAPI) { m.cardUpdateCode = 300309 })
	r.answers(dm, "跑完了，都通过。")
	r.tick(time.Second)
	r.tick(10 * time.Second)
	if got := r.rings(0); len(got) != 1 {
		t.Fatalf("it is not there yet: %q", got[1:])
	}
	for range 6 {
		pendingRows(t, r.h) // sends what is due
		r.tick(time.Minute)
	}
	if got := r.rings(0); len(got) != 2 || !strings.Contains(got[1], "跑完了，都通过。") {
		t.Errorf("%q", got[1:])
	}
}

// What he stopped himself needs no word.
func TestNothingRingsForWhatHeStopped(t *testing.T) {
	r := started(t)
	dm := r.dm("om_ask", "把测试跑一遍，跑完告诉我")
	r.asks(dm, map[string]any{"action": "tell_when_done"})
	waitForCondition(t, 3*time.Second, func() bool { return len(r.rings(0)) == 1 }, "the card")
	if w := r.web("POST", "/api/v1/threads/"+string(dm.ThreadID)+"/interrupt", map[string]any{"session_id": dm.SessionID}); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
	r.breaks(dm, domain.ErrProtocol, "interrupted")
	r.settled("om_ask", "已停止")
	for range 3 {
		r.tick(time.Minute)
	}
	if got := r.rings(0); len(got) != 1 {
		t.Errorf("%q", got)
	}
}
