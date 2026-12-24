package hub

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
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
			if private {
				return // of the card, see oldNews
			}
			path := "/api/v1/triggers/" + string(only(t, r.h).ID)
			if w := r.web("PATCH", path, map[string]any{"prompt": "只看主干"}); w.Code != http.StatusOK {
				t.Fatal(w.Code, w.Body)
			}
			limit(2, 4, 4)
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
