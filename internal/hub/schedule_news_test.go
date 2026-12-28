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
	for _, goal := range []bool{false, true} {
		t.Run(fmt.Sprint("goal ", goal), func(t *testing.T) { eachOfHisWords(t, goal) })
	}
}

func eachOfHisWords(t *testing.T, goal bool) {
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
	if goal {
		asks(t, h, first, map[string]any{"action": "goal", "goal": "能发版"})
	}
	if !say("再把手册理一遍，也告诉我", tid).Held {
		t.Fatal("it does not wait")
	}
	answers(first, "测试都通过")
	second := mac.dispatched(2)
	asks(t, h, second, await)
	told("测试都通过") // although something else goes on there
	say("三天后把日志整理一下", tid)
	answers(second, "手册理好了")
	third := mac.dispatched(3)
	told("测试都通过", "手册理好了")
	asks(t, h, third, map[string]any{"action": "wait", "until": "time", "seconds": 3 * 24 * 3600, "then": "整理日志"})
	answers(third, "好，三天后整理")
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

// While it runs he sets something else as a task. That tells what it finds by itself, and
// has no bearing on what he waits for.
func TestDoneThoughHeSetATaskMeanwhile(t *testing.T) {
	r := started(t)
	res := r.say("", "把测试跑一遍，跑完告诉我")
	r.asks(res, map[string]any{"action": "tell_when_done"})
	if more := r.say(res.ThreadID, "以后每天早上八点也跑一遍"); !more.Steered {
		t.Fatalf("%+v", more)
	}
	r.asks(res, map[string]any{"action": "schedule", "what": "do", "cron": "0 8 * * *", "name": "跑测试", "then": "跑测试"})
	r.answers(res, "都通过，以后每天八点跑。")
	r.later(3, time.Minute)
	r.want(1, "都通过，以后每天八点跑。")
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
		{"failed", true, false, func(r *awayRig, res SendResult) { r.breaks(res, domain.ErrQuotaExhaust, "limit") }, "没做完：额度用完了", "没做完"},
		{"failed, with other notices on", true, true, func(r *awayRig, res SendResult) { r.breaks(res, domain.ErrQuotaExhaust, "limit") }, "没做完：额度用完了", "没做完"},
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

// later lets time pass with everything Alex does by itself.
func (r *awayRig) later(times int, d time.Duration) {
	r.Helper()
	for range times {
		r.tick(d)
		r.h.tickControls(r.Context())
	}
}

// speaks says something on the page or in Feishu. Without a conversation it begins one.
func (r *awayRig) speaks(feishu bool, tid domain.ThreadID, text string) SendResult {
	r.Helper()
	if !feishu {
		return r.say(tid, text)
	}
	res := r.dm("om_"+text, text)
	if tid != "" && res.ThreadID != tid {
		r.Fatalf("%q went to another conversation", text)
	}
	waitForCondition(r.T, 3*time.Second, func() bool { return r.mock.under("om_"+text) != "" }, "the card")
	return res
}

// A goal is his to close, and he does that once he has heard. So hearing of it cannot
// depend on the goal being closed.
func TestDoneComesWhileTheGoalIsOpen(t *testing.T) {
	tell := map[string]any{"action": "tell_when_done"}
	for _, begin := range []struct {
		name string
		last func(r *awayRig, feishu bool) SendResult // the turn with the answer
	}{
		{"it waits first", func(r *awayRig, feishu bool) SendResult {
			res := r.speaks(feishu, "", "过两分钟接着跑测试，跑完告诉我")
			r.asks(res, tell)
			r.asks(res, map[string]any{"action": "wait", "until": "time", "seconds": 120, "then": "接着跑测试"})
			r.answers(res, "好的，过两分钟接着跑。")
			r.later(3, 50*time.Second)
			return r.running()
		}},
		{"it waits longer", func(r *awayRig, feishu bool) SendResult {
			res := r.speaks(feishu, "", "过两分钟接着跑测试，跑完告诉我")
			r.asks(res, tell)
			r.asks(res, map[string]any{"action": "wait", "until": "time", "seconds": 120, "then": "接着跑测试"})
			r.answers(res, "好的，过两分钟接着跑。")
			more := r.speaks(feishu, res.ThreadID, "再晚一小时")
			r.asks(more, map[string]any{"action": "extend_wait", "at": r.h.now().Add(62 * time.Minute).Format(time.RFC3339)})
			r.answers(more, "好的，一小时后再跑。")
			r.later(5, 13*time.Minute)
			return r.running()
		}},
		{"with a goal", func(r *awayRig, feishu bool) SendResult {
			res := r.speaks(feishu, "", "把登录页的测试修好，做完告诉我")
			r.asks(res, map[string]any{"action": "goal", "goal": "登录页的测试全部通过"})
			r.asks(res, tell)
			return res
		}},
		{"where there is a goal", func(r *awayRig, feishu bool) SendResult {
			res := r.speaks(feishu, "", "把登录页负责到底")
			r.asks(res, map[string]any{"action": "goal", "goal": "登录页上线"})
			r.answers(res, "先做到这里。")
			r.later(2, time.Minute)
			res = r.speaks(feishu, res.ThreadID, "把测试跑一遍，跑完告诉我")
			r.asks(res, tell)
			return res
		}},
		{"where something else is put off", func(r *awayRig, feishu bool) SendResult {
			res := r.speaks(feishu, "", "三天后整理日志")
			r.asks(res, map[string]any{"action": "wait", "until": "time", "seconds": 3 * 24 * 3600, "then": "整理日志"})
			r.answers(res, "好的，三天后整理。")
			res = r.speaks(feishu, res.ThreadID, "把测试跑一遍，跑完告诉我")
			r.asks(res, tell)
			return res
		}},
	} {
		for _, from := range []struct {
			feishu, private bool
		}{{false, true}, {true, true}, {true, false}} {
			t.Run(fmt.Sprintf("%s/Feishu %v/private notices %v", begin.name, from.feishu, from.private), func(t *testing.T) {
				r := started(t)
				r.private(from.private)
				last := begin.last(r, from.feishu)
				r.later(3, time.Minute)
				r.want(0)
				if early := strings.Join(r.rings(0), ""); strings.Contains(early, "有结果了") {
					t.Fatalf("it goes on: %q", early)
				}
				since := r.calls()
				r.answers(last, "跑完了，都通过。")
				r.later(3, time.Minute)
				r.restart()
				r.later(48, time.Hour)
				if got := r.rings(since); len(got) != 1 || !strings.Contains(got[0], "跑完了，都通过。") && !strings.Contains(got[0], "有结果了。") {
					t.Errorf("%q", got)
				}
				if !from.feishu && !r.unread(last.ThreadID) {
					t.Error("the page does not say so")
				}
				if m, _, err := r.h.store.GetMission(t.Context(), mustThread(t, r.h, last.ThreadID).MissionID); err != nil || m.Status != domain.MissionActive {
					t.Errorf("%+v %v", m, err)
				}
			})
		}
	}
}

// told lists what he wanted to hear of and what became of that.
func (r *awayRig) told() (out []string) {
	r.Helper()
	rows, err := r.h.store.Reader().Query(`SELECT o.status||' '||COALESCE(m.content,'') FROM outbox o LEFT JOIN messages m ON m.id=json_extract(o.payload_json,'$.say') WHERE o.idempotency_key LIKE 'notice-job-%' ORDER BY o.rowid`)
	if err != nil {
		r.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			r.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

// He goes on talking right after the answer. What he hears of is that answer, and what he
// says next does not hold it up, though that lasts for days.
func TestDoneIsAboutThoseWords(t *testing.T) {
	for _, goal := range []bool{false, true} {
		for _, feishu := range []bool{false, true} {
			t.Run(fmt.Sprintf("goal %v/Feishu %v", goal, feishu), func(t *testing.T) {
				r := started(t)
				r.private(!feishu)
				res := r.speaks(feishu, "", "把登录页负责到底")
				if goal {
					r.asks(res, map[string]any{"action": "goal", "goal": "登录页上线"})
				}
				r.answers(res, "先做到这里。")
				r.later(2, time.Minute)
				res = r.speaks(feishu, res.ThreadID, "把测试跑一遍，跑完告诉我")
				r.asks(res, map[string]any{"action": "tell_when_done"})
				r.answers(res, "测试跑完了，都通过。")
				next := r.speaks(feishu, res.ThreadID, "看看磁盘，三天后再看一次")
				want := []string{"sent 测试跑完了，都通过。"}
				r.later(3, time.Minute)
				if got := r.told(); !slices.Equal(got, want) {
					t.Fatalf("%q", got)
				}
				r.asks(next, map[string]any{"action": "wait", "until": "time", "seconds": 3 * 24 * 3600, "then": "看看磁盘"})
				r.answers(next, "磁盘还剩 40%。")
				r.later(3, time.Hour)
				if got := r.told(); !slices.Equal(got, want) {
					t.Errorf("%q", got)
				}
			})
		}
	}
}

// hosted makes the folder of the device a project whose changes are checked and
// committed.
func (r *awayRig) hosted() {
	r.Helper()
	inSettings(r.T, r.h, "auto")
	id, err := r.h.store.SaveProject(r.Context(), store.Project{Name: "app", Folders: []store.ProjectFolder{{NodeID: "nod_test", Path: hostedRepo, VCS: "git"}}})
	if err == nil {
		err = r.h.store.SetProjectPolicy(r.Context(), id, &store.ProjectPolicy{NodeID: "nod_test", Repository: hostedRepo, Check: "go-test", Finish: "commit", Branch: "main", Default: true})
	}
	if err != nil {
		r.Fatal(err)
	}
}

// What he changed is checked, repaired, checked again and committed, all by itself. It
// is over after that, and the last answer does not say so.
func TestDoneWaitsForTheCheck(t *testing.T) {
	const page, asks, card, rings = "the page", "the page, and he goes on asking", "Feishu", "Feishu, where the answer rings"
	for _, from := range []string{page, asks, card, rings} {
		feishu, process := from == card || from == rings, from == card
		for _, passes := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/passes %v", from, passes), func(t *testing.T) {
				r := started(t)
				r.hosted()
				cfg := r.h.GetFeishuConfig(t.Context())
				cfg.ShowProcess = &process
				if _, err := r.h.UpdateFeishuConfig(t.Context(), cfg); err != nil {
					t.Fatal(err)
				}
				var res SendResult
				if feishu {
					res = r.dm("om_ask", "把登录页的测试修好，做完告诉我")
				} else {
					res = speak(t, r.h, "/api/v1/intake/send", map[string]string{"prompt": "把登录页的测试修好，做完告诉我"}, viaLocal)
				}
				r.asks(res, map[string]any{"action": "goal", "goal": "登录页的测试全部通过"})
				r.asks(res, map[string]any{"action": "tell_when_done"})
				mid := mustThread(t, r.h, res.ThreadID).MissionID
				changed := func(res SendResult, before, after, text string) {
					t.Helper()
					r.device(res, protocol.EventAssistantMessage, map[string]any{"text": text})
					r.device(res, protocol.EventSessionCompleted, map[string]any{"project_change": protocol.ProjectChange{Repository: hostedRepo, Branch: "main", Base: "a", Before: before, After: after}})
					waitForCondition(t, 3*time.Second, func() bool { return r.h.AtRest(t.Context(), res.ThreadID) }, "the turn to be wound up")
				}
				phase := func(want string) store.MissionControl {
					t.Helper()
					c, err := r.h.store.Control(t.Context(), mid)
					if err != nil || c.Phase != want {
						t.Fatalf("%+v %v, want %s", c, err, want)
					}
					return c
				}
				checked := func(status string) {
					t.Helper()
					c, err := r.h.store.Control(t.Context(), mid)
					if err != nil {
						t.Fatal(err)
					}
					r.h.recordProjectResult(t.Context(), mid, c, protocol.ProjectResult{Status: status, Summary: "go test ./...", Commit: strings.Repeat("a", 40)})
				}
				changed(res, "b", "c", "改好了。")
				if feishu {
					r.settled("om_ask", "改好了。")
					c, err := r.h.store.Control(t.Context(), mid) // what he says there is not checked yet
					if err != nil {
						t.Fatal(err)
					}
					c.Phase, c.CWD, c.AskAt = "checking", hostedRepo, r.now().Add(stallInterval)
					c.Job = &protocol.ProjectJob{ID: "job", Step: "check", Check: "go-test", Finish: "commit", Change: protocol.ProjectChange{Repository: hostedRepo, Branch: "main", Base: "a", Before: "b", After: "c"}}
					if _, err = r.h.store.ChangeControl(t.Context(), mid, store.ControlChange{State: c, Now: r.now()}); err != nil {
						t.Fatal(err)
					}
				}
				since := r.calls()
				quiet := func(phases string) {
					t.Helper()
					phase(phases)
					r.tick(time.Minute)
					r.restart()
					r.tick(time.Minute)
					if got := r.rings(since); len(got) != 0 || r.unread(res.ThreadID) {
						t.Fatalf("it is still %s: %q", phases, got)
					}
				}
				quiet("checking")
				switch from {
				case asks:
					changed(r.say(res.ThreadID, "改了哪几个文件"), "c", "c", "改了 login_test.go。")
					r.tick(20 * time.Second)
					quiet("checking")
				case page:
					checked("failed")
					r.h.tickControls(t.Context())
					quiet("repairing")
					changed(r.running(), "c", "d", "补了一处。")
					quiet("checking")
				}
				if passes {
					checked("passed")
					quiet("closing")
					checked("passed")
				} else {
					checked("review")
				}
				r.later(5, time.Minute)
				got := r.rings(since)
				for i := range got {
					if !strings.Contains(got[i], "「把登录页的测试修好，做完告诉我」有结果了。") {
						got[i] = ""
					}
				}
				if got = slices.DeleteFunc(got, func(s string) bool { return s == "" }); len(got) != 1 || !feishu && !r.unread(res.ThreadID) {
					t.Errorf("%q of %q", got, r.rings(since))
				}
			})
		}
	}
}

// A check that was over before he said it has nothing to do with it.
func TestDoneIsNotAboutTheCheckBefore(t *testing.T) {
	r := started(t)
	r.hosted()
	res := speak(t, r.h, "/api/v1/intake/send", map[string]string{"prompt": "把登录页的测试修好"}, viaLocal)
	r.device(res, protocol.EventAssistantMessage, map[string]any{"text": "改好了。"})
	r.device(res, protocol.EventSessionCompleted, map[string]any{"project_change": protocol.ProjectChange{Repository: hostedRepo, Branch: "main", Base: "a", Before: "b", After: "c"}})
	waitForCondition(t, 3*time.Second, func() bool { return r.h.AtRest(t.Context(), res.ThreadID) }, "the turn to be wound up")
	mid := mustThread(t, r.h, res.ThreadID).MissionID
	for range 2 { // tested, then committed
		c, err := r.h.store.Control(t.Context(), mid)
		if err != nil {
			t.Fatal(err)
		}
		r.h.recordProjectResult(t.Context(), mid, c, protocol.ProjectResult{Status: "passed", Summary: "go test ./...", Commit: strings.Repeat("a", 40)})
	}
	if c, err := r.h.store.Control(t.Context(), mid); err != nil || len(c.Evidence) != 2 {
		t.Fatalf("%+v %v", c, err)
	}
	res = r.say(res.ThreadID, "再跑一遍，跑完告诉我")
	r.asks(res, map[string]any{"action": "tell_when_done"})
	r.answers(res, "跑完了，都通过。")
	r.later(3, time.Minute)
	r.want(1, "跑完了，都通过。")
}

// It does not come true, Alex asks, and he gives it more time. His answer ends the wait
// before the model has set it anew.
func TestDoneThoughHeWasAskedMeanwhile(t *testing.T) {
	r := started(t)
	other := r.say("", "把首页负责到底")
	r.asks(other, map[string]any{"action": "goal", "goal": "首页上线"})
	r.answers(other, "先做到这里。")
	res := r.say("", "等我确认首页那件事做完就跑测试，跑完告诉我")
	r.asks(res, map[string]any{"action": "tell_when_done"})
	r.asks(res, map[string]any{"action": "wait", "until": "mission", "mission_id": string(mustThread(t, r.h, other.ThreadID).MissionID), "confirmed": true, "then": "跑测试"})
	r.answers(res, "好的。")
	r.later(2, stallInterval)
	more := r.say(res.ThreadID, "再等一小时")
	mid := mustThread(t, r.h, res.ThreadID).MissionID
	if c, err := r.h.store.Control(t.Context(), mid); err != nil || c.WaitID != "" {
		t.Fatalf("%+v %v", c, err)
	}
	r.tick(10 * time.Second)
	r.asks(more, map[string]any{"action": "extend_wait", "at": r.h.now().Add(62 * time.Minute).Format(time.RFC3339)})
	r.answers(more, "好的，再等一小时。")
	r.later(3, time.Minute)
	if got := r.told(); len(got) != 0 {
		t.Errorf("it goes on: %q", got)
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
	open := func() {
		t.Helper()
		if got := told(); len(got) != 0 {
			t.Fatalf("it goes on: %q", got)
		}
	}
	tick(time.Minute)
	open()
	tick(2 * time.Minute)
	h.tickControls(t.Context())
	next := mac.dispatched(3)
	tick(time.Minute)
	open()
	mac.finds(next, "跑完了，都通过。")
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
		r.h.ending.now[res.ThreadID] += n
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
	for range 2 { // a tick that sends nothing
		r.forward(5 * time.Second)
		r.h.TickTriggers(t.Context())
		r.wait(0)
	}
	if got := r.rings(0); len(got) != 1 {
		t.Fatalf("it is not there yet: %q", got[1:])
	}
	waitForCondition(t, 3*time.Second, func() bool {
		all, err := r.h.store.ListOutbox(t.Context(), "pending")
		return err == nil && slices.ContainsFunc(all, func(row domain.OutboxEntry) bool {
			return strings.Contains(row.PayloadJSON, "跑完了，都通过。")
		})
	}, "the refusal to be noted")
	r.later(6, time.Minute)
	if got := r.rings(0); len(got) != 2 || !strings.Contains(got[1], "跑完了，都通过。") {
		t.Errorf("%q", got[1:])
	}
}

func (r *awayRig) stops(res SendResult) {
	r.Helper()
	if w := r.web("POST", "/api/v1/threads/"+string(res.ThreadID)+"/interrupt", map[string]any{"session_id": res.SessionID}); w.Code != http.StatusOK {
		r.Fatal(w.Code, w.Body)
	}
	r.breaks(res, domain.ErrProtocol, "interrupted")
}

// What he stopped himself needs no word.
func TestNothingRingsForWhatHeStopped(t *testing.T) {
	r := started(t)
	dm := r.speaks(true, "", "把测试跑一遍，跑完告诉我")
	r.asks(dm, map[string]any{"action": "tell_when_done"})
	since := r.calls()
	r.stops(dm)
	r.settled("om_把测试跑一遍，跑完告诉我", "已停止")
	for range 3 {
		r.tick(time.Minute)
	}
	if got := r.rings(since); len(got) != 0 {
		t.Errorf("%q", got)
	}
}

// He has done away with it before anything came of it, or has set it as a task, which tells
// what it finds by itself. What he asks afterwards is another matter.
func TestNothingRingsForWhatHeCalledOff(t *testing.T) {
	tell, wait := map[string]any{"action": "tell_when_done"}, map[string]any{"action": "wait", "until": "time", "seconds": 7200, "then": "跑测试"}
	schedule := map[string]any{"action": "schedule", "what": "do", "seconds": 7200, "name": "跑测试", "then": "跑测试"}
	onPage := func(action string, body func(c store.MissionControl) map[string]any) func(r *awayRig, feishu bool, res SendResult) {
		return func(r *awayRig, _ bool, res SendResult) {
			r.asks(res, wait)
			r.answers(res, "好的，过两小时跑。")
			r.later(3, time.Minute)
			mid := mustThread(r.T, r.h, res.ThreadID).MissionID
			c, err := r.h.store.Control(r.Context(), mid)
			if err != nil {
				r.Fatal(err)
			}
			if w := r.web("POST", "/api/v1/missions/"+string(mid)+"/"+action, body(c)); w.Code != http.StatusOK {
				r.Fatal(w.Code, w.Body)
			}
		}
	}
	for _, c := range []struct {
		name string
		off  func(r *awayRig, feishu bool, res SendResult)
	}{
		{"stopped", func(r *awayRig, _ bool, res SendResult) { r.stops(res) }},
		{"cancelled in words", func(r *awayRig, feishu bool, res SendResult) {
			r.asks(res, wait)
			r.answers(res, "好的，过两小时跑。")
			r.later(3, time.Minute)
			no := r.speaks(feishu, res.ThreadID, "不用了")
			r.asks(no, map[string]any{"action": "cancel_wait"})
			r.answers(no, "好，不跑了。")
		}},
		{"cancelled on the page", onPage("cancel-wait", func(c store.MissionControl) map[string]any { return map[string]any{"generation": c.Generation} })},
		{"closed on the page", onPage("workspace", func(c store.MissionControl) map[string]any {
			return map[string]any{"revision": c.Revision, "action": "complete", "checked": []int{}}
		})},
		{"it is a task", func(r *awayRig, _ bool, res SendResult) {
			r.asks(res, schedule)
			r.answers(res, "定好了。")
		}},
		{"stopped, and then it is a task", func(r *awayRig, feishu bool, res SendResult) {
			r.stops(res)
			r.later(1, time.Minute)
			res = r.speaks(feishu, res.ThreadID, "先别做，过两小时再做")
			r.asks(res, schedule)
			r.answers(res, "好，过两小时再做。")
		}},
	} {
		for _, feishu := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/Feishu %v", c.name, feishu), func(t *testing.T) {
				r := started(t)
				res := r.speaks(feishu, "", "把测试跑一遍，跑完告诉我")
				r.asks(res, tell)
				since := r.calls()
				c.off(r, feishu, res)
				r.later(1, time.Minute)
				r.answers(r.speaks(feishu, res.ThreadID, "现在几点"), "八点。")
				r.later(12, time.Minute)
				if got := r.told(); len(got) != 1 || !strings.HasPrefix(got[0], "canceled ") || r.unread(res.ThreadID) {
					t.Errorf("%q", got)
				}
				if got := r.rings(since); !feishu && len(got) != 0 || strings.Contains(strings.Join(got, ""), "有结果了") {
					t.Errorf("%q", got)
				}
			})
		}
	}
}

// He stopped it to put it in other words. That these are what he wants to hear of now is
// for the model to understand and register.
func TestDoneAfterHeSaidItAnew(t *testing.T) {
	for _, feishu := range []bool{false, true} {
		t.Run(fmt.Sprint("Feishu ", feishu), func(t *testing.T) {
			r := started(t)
			r.private(!feishu)
			res := r.speaks(feishu, "", "把测试跑一遍，跑完告诉我")
			r.asks(res, map[string]any{"action": "tell_when_done"})
			r.stops(res)
			r.tick(time.Minute)
			next := r.speaks(feishu, res.ThreadID, "只跑登录那几个")
			r.asks(next, map[string]any{"action": "tell_when_done"})
			r.tick(time.Minute)
			since := r.calls()
			r.answers(next, "跑完了，都通过。")
			if feishu {
				r.settled("om_只跑登录那几个", "跑完了，都通过。")
			}
			for range 4 {
				r.tick(time.Minute)
			}
			if !feishu && !r.unread(res.ThreadID) {
				t.Error("the page does not say so")
			}
			r.answers(r.speaks(feishu, res.ThreadID, "现在几点"), "八点。")
			for range 4 {
				r.tick(time.Minute)
			}
			want := "跑完了，都通过。"
			if feishu {
				want = "「只跑登录那几个」有结果了。"
			}
			told := slices.DeleteFunc(r.rings(since), func(s string) bool { return !strings.Contains(s, "有结果了") && !strings.Contains(s, "都通过") })
			if len(told) != 1 || !strings.Contains(told[0], want) {
				t.Errorf("%q", told)
			}
		})
	}
}

// The time came to go on, and the limit was reached. No words of his began that turn,
// so the answer he has does not say so.
func TestDoneTellsThatTheWaitLedNowhere(t *testing.T) {
	for _, feishu := range []bool{false, true} {
		t.Run(fmt.Sprint("Feishu ", feishu), func(t *testing.T) {
			r := started(t)
			r.private(!feishu)
			res := r.speaks(feishu, "", "过两分钟接着跑测试，跑完告诉我")
			r.asks(res, map[string]any{"action": "tell_when_done"})
			r.asks(res, map[string]any{"action": "wait", "until": "time", "seconds": 120, "then": "接着跑测试"})
			r.answers(res, "好的，过两分钟接着跑。")
			r.later(3, 50*time.Second)
			since := r.calls()
			r.breaks(r.running(), domain.ErrQuotaExhaust, "limit")
			r.later(6, time.Minute)
			if got := r.rings(since); len(got) != 1 || !strings.Contains(got[0], "没做完：额度用完了") {
				t.Errorf("%q", got)
			}
			if !feishu && !r.unread(res.ThreadID) {
				t.Error("the page does not say so")
			}
		})
	}
}

// He turned notices on after something had stopped. The reminder in the same conversation
// is news, that stop is not.
func TestAReminderDoesNotBringUpAnOldStop(t *testing.T) {
	r := started(t)
	r.private(false)
	res := r.say("", "提醒我一天后喝水")
	r.asks(res, map[string]any{"action": "schedule", "what": "remind", "seconds": 24 * 3600, "name": "喝水", "then": "喝水"})
	r.breaks(res, domain.ErrProtocol, "gone")
	r.later(1, time.Hour)
	r.private(true)
	r.later(2, time.Minute)
	since := r.calls()
	r.later(1, 23*time.Hour)
	r.later(2, time.Minute)
	if got := r.rings(since); len(got) != 1 || !strings.Contains(got[0], "提醒你：喝水") {
		t.Errorf("%q", got)
	}
}
