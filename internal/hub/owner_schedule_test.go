package hub

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

func only(t *testing.T, h *Hub) domain.Trigger {
	t.Helper()
	list, err := h.store.ListTriggers(t.Context())
	if err != nil || len(list) != 1 {
		t.Fatalf("%d schedules: %+v %v", len(list), list, err)
	}
	return list[0]
}

func newsIn(t *testing.T, h *Hub, id domain.ThreadID) (out []string) {
	t.Helper()
	for _, m := range messagesIn(t, h, id) {
		if m.SenderID == store.NewsSender {
			out = append(out, m.Content)
		}
	}
	return out
}

// has fails unless some text says all of it.
func has(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(text, p) {
			t.Errorf("no %q in %q", p, text)
		}
	}
}

func TestOwnerSchedulesFromEveryEntry(t *testing.T) {
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			setTestNow(h, evening(0))
			res := tell(t, h, "", "提醒我明天早上9点交周报，每天早上8点看看 Alex 仓库有没有新提交，有的话告诉我")
			cmd := nextDispatch(t, cmds)
			at9 := map[string]any{"action": "schedule", "what": "remind", "then": "交周报", "at": "2026-12-24T09:00", "today": "2026-12-23"}
			out := asks(t, h, cmd, at9)
			has(t, out["receipt"].(string), "明天（12-24 周四）09:00 提醒你「交周报」", "只提醒这一次", "/automations")
			tr := only(t, h)
			if tr.Action != domain.Remind || tr.Kind != "once" || !tr.Enabled || !tr.NextRunAt.Equal(evening(13*60)) || tr.Thread != res.ThreadID || !strings.Contains(tr.Said, "9点交周报") || out["schedule_id"] != string(tr.ID) {
				t.Fatalf("%+v", tr)
			}
			if again := asks(t, h, cmd, at9); again["repeated"] != true {
				t.Fatalf("set up twice: %v", again)
			}
			daily := asks(t, h, cmd, map[string]any{"action": "schedule", "what": "do", "name": "看新提交", "then": "看 /work/repo 有没有新提交，有的话列出来", "cron": "0 8 * * *", "news_only": true})
			has(t, daily["receipt"].(string), "每天 08:00 去做「看 /work/repo 有没有新提交，有的话列出来」", "下一次是明天（12-24 周四）08:00", "有新情况才告诉你")
			if told := receipts(t, h, res.ThreadID); len(told) != 2 || told[0] != out["receipt"] || told[1] != daily["receipt"] {
				t.Fatalf("he is told %q", told)
			}
			if where := map[bool]string{true: "发到飞书这里", false: "写在这条对话里"}[name == "飞书"]; !strings.Contains(daily["receipt"].(string), where) {
				t.Errorf("%q does not say where he hears of it", daily["receipt"])
			}

			list := asks(t, h, cmd, map[string]any{"action": "list_schedules"})
			rows := fmt.Sprint(list["schedules"])
			has(t, rows, "明天 09:00，一次", "每天 08:00", "看新提交", string(tr.ID))
			off := asks(t, h, cmd, map[string]any{"action": "cancel_schedule", "schedule_id": daily["schedule_id"]})
			has(t, off["receipt"].(string), "已停用定时「看新提交」（每天 08:00）", "/automations")
			if got := listed(t, h, domain.TriggerID(daily["schedule_id"].(string))); got.Enabled {
				t.Error("still on")
			}
			if got := listed(t, h, tr.ID); !got.Enabled {
				t.Error("the other one went off as well")
			}
			if _, refused := calls(t, h, cmd, ownerRequestTool, map[string]any{"action": "cancel_schedule", "schedule_id": "trg_none"}); !strings.Contains(refused, "没有这个定时") {
				t.Errorf("cancels what is not there: %q", refused)
			}
		})
	}
}

// How a model writes down what to do is for the one that does it.
func TestReceiptKeepsLongInstructionsShort(t *testing.T) {
	h, cmds := ownerSite(t)
	setTestNow(h, evening(0))
	ownerEntries["本机"](t, h, "", "每天早上8点看看有没有新提交")
	out := asks(t, h, nextDispatch(t, cmds), map[string]any{"action": "schedule", "what": "do", "name": "看新提交", "cron": "0 8 * * *",
		"then": "只读检查 /work/repo 的 main 分支，对比上次检查时的提交和现在的提交，首次以 a31cf6e10c21b0b828ccb45d490a500ccf4f7496 为基准，列出新增的数量、短哈希和标题"})
	receipt := out["receipt"].(string)
	has(t, receipt, "每天 08:00 去做「看新提交」", "具体怎么做，在自动化页看得到")
	if strings.Contains(receipt, "a31cf6e") {
		t.Errorf("%q", receipt)
	}
}

// The model fills in fields. What cannot be meant is refused, with what it takes to
// get it right, and nothing is left behind.
func TestScheduleChecksItsFields(t *testing.T) {
	h, cmds := ownerSite(t)
	setTestNow(h, evening(0))
	speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": "提醒我交周报"}, viaLocal)
	cmd := nextDispatch(t, cmds)
	_, offset := evening(0).Zone()
	elsewhere := time.FixedZone("", offset+3600)
	for _, c := range []struct {
		says string
		args map[string]any
	}{
		{"现在是 2026-12-23T20:00", map[string]any{"at": "2026-12-24T09:00"}},
		{"现在是 2026-12-23T20:00", map[string]any{"at": "2026-12-23T09:00", "today": "2026-12-22"}},
		{"已经过了", map[string]any{"at": "2026-12-23T19:59", "today": "2026-12-23"}},
		{"已经过了", map[string]any{"at": "2026-12-23T20:00", "today": "2026-12-23"}},
		{"时区", map[string]any{"at": evening(60).In(elsewhere).Format(time.RFC3339), "today": "2026-12-23"}},
		{"2026-12-25T09:00", map[string]any{"at": "明早九点", "today": "2026-12-23"}},
		{"不认得时区", map[string]any{"cron": "0 9 * * *", "zone": "纽约"}},
		{"看不懂时间", map[string]any{"cron": "每天八点"}},
		{"看不懂时间", map[string]any{"cron": "0 9 * * 7"}},
		{"改成每 1 分钟一次", map[string]any{"cron": "@every 30s"}},
		{"改成每 10 分钟一次", map[string]any{"cron": "*/5 * * * *", "what": "do"}},
		{"只要提醒，那样最密每 1 分钟一次", map[string]any{"cron": "* * * * *", "what": "do"}},
		{"只能选一样", map[string]any{"cron": "0 9 * * *", "at": "2026-12-24T09:00", "today": "2026-12-23"}},
		{"写明时间", map[string]any{}},
		{"写明时间", map[string]any{"seconds": -5}},
		{"what", map[string]any{"seconds": 60, "what": ""}},
		{"then", map[string]any{"seconds": 60, "then": " "}},
	} {
		args := map[string]any{"action": "schedule", "what": "remind", "then": "交周报"}
		for k, v := range c.args {
			args[k] = v
		}
		if out, refused := calls(t, h, cmd, ownerRequestTool, args); !strings.Contains(refused, c.says) {
			t.Errorf("%v: %v %q, want %q", c.args, out, refused, c.says)
		}
	}
	if list, _ := h.store.ListTriggers(t.Context()); len(list) != 0 || len(receipts(t, h, cmd.ThreadID)) != 0 {
		t.Fatalf("left behind: %+v", list)
	}
	for i := range perSentence {
		asks(t, h, cmd, map[string]any{"action": "schedule", "what": "remind", "then": "喝水", "seconds": 600 * (i + 1)})
	}
	if _, refused := calls(t, h, cmd, ownerRequestTool, map[string]any{"action": "schedule", "what": "remind", "then": "喝水", "seconds": 9000}); !strings.Contains(refused, "还剩哪些没定") {
		t.Errorf("one sentence sets up more than %d: %q", perSentence, refused)
	}
}

// A reminder costs no quota, so it may come as often as he likes to hear it.
func TestRemindsEveryTwoMinutes(t *testing.T) {
	h, cmds := ownerSite(t)
	setTestNow(h, evening(0))
	res := speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": "每两分钟提醒我看一眼烤箱"}, viaLocal)
	cmd := nextDispatch(t, cmds)
	closest := asks(t, h, cmd, map[string]any{"action": "schedule", "what": "remind", "then": "看一眼烤箱", "cron": "* * * * *"})
	asks(t, h, cmd, map[string]any{"action": "cancel_schedule", "schedule_id": closest["schedule_id"]})
	out := asks(t, h, cmd, map[string]any{"action": "schedule", "what": "remind", "then": "看一眼烤箱", "cron": "*/2 * * * *"})
	has(t, out["receipt"].(string), "每隔 2 分钟", "看一眼烤箱")
	finishReply(t, h, cmd)
	for i := 1; i <= 3; i++ {
		setTestNow(h, evening(2*i))
		h.TickTriggers(t.Context())
		if got := newsIn(t, h, res.ThreadID); len(got) != i {
			t.Fatalf("after %d minutes he heard %q", 2*i, got)
		}
	}
}

// The same sentence sets something up once, however the time is written. If it was turned
// off in between, the same words mean a new one, and the owner is not told of one that is
// not there.
func TestScheduleIsSetUpAnewAfterItWasTurnedOff(t *testing.T) {
	_, offset := evening(0).Zone()
	zoned := evening(13 * 60).In(time.FixedZone("", offset)).Format(time.RFC3339)
	for name, c := range map[string]struct{ first, again map[string]any }{
		"a reminder":           {map[string]any{"at": "2026-12-24T09:00"}, map[string]any{"at": "2026-12-24T09:00:00"}},
		"with its zone":        {map[string]any{"at": "2026-12-24 09:00"}, map[string]any{"at": zoned}},
		"every day":            {map[string]any{"cron": "0 9 * * *"}, map[string]any{"cron": " 0 9  * * *"}},
		"something to look at": {map[string]any{"cron": "0 9 * * *", "what": "do"}, map[string]any{"cron": "0 9 * * *", "what": "do", "news_only": true}},
	} {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			setTestNow(h, evening(0))
			speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": "明早九点叫我"}, viaLocal)
			cmd := nextDispatch(t, cmds)
			defer finishReply(t, h, cmd)
			on := func() (n int) {
				for _, tr := range must(h.store.ListTriggers(t.Context())) {
					if tr.Enabled {
						n++
					}
				}
				return n
			}
			ask := func(more map[string]any) map[string]any {
				t.Helper()
				args := map[string]any{"action": "schedule", "what": "remind", "then": "交周报", "today": "2026-12-23"}
				maps.Copy(args, more)
				return asks(t, h, cmd, args)
			}
			one := ask(c.first)
			if again := ask(c.again); again["repeated"] != true || again["schedule_id"] != one["schedule_id"] || on() != 1 {
				t.Fatalf("%v, %d are on", again, on())
			}
			for range 2 {
				asks(t, h, cmd, map[string]any{"action": "cancel_schedule", "schedule_id": one["schedule_id"]})
				two := ask(c.again)
				if two["repeated"] == true || two["schedule_id"] == one["schedule_id"] || on() != 1 {
					t.Fatalf("%v, %d are on", two, on())
				}
				if tr := must(h.store.GetTrigger(t.Context(), domain.TriggerID(two["schedule_id"].(string)))); tr.NewsOnly != (c.again["news_only"] == true) {
					t.Errorf("%+v", tr)
				}
				one = two
			}
			if again := ask(c.first); again["repeated"] != true || on() != 1 {
				t.Errorf("%v, %d are on", again, on())
			}
		})
	}
	t.Run("one that has gone off", func(t *testing.T) {
		h, cmds := ownerSite(t)
		setTestNow(h, evening(0))
		speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": "一分钟后叫我，然后把手册理一遍"}, viaLocal)
		cmd := nextDispatch(t, cmds)
		defer finishReply(t, h, cmd)
		args := map[string]any{"action": "schedule", "what": "remind", "then": "看火", "seconds": 60}
		asks(t, h, cmd, args)
		clocked(t, h, evening(2))
		again := asks(t, h, cmd, args)
		if tr := only(t, h); tr.Enabled || again["repeated"] != true {
			t.Fatalf("%+v %v", tr, again)
		}
		has(t, again["note"].(string), "时间已经过了")
	})
}

// However many there have been, he can hear of all that will still go off, and cancel them.
func TestListShowsAllThatWillGoOff(t *testing.T) {
	h, cmds := ownerSite(t)
	setTestNow(h, evening(0))
	add := func(name string, on bool, at time.Time, kind string) {
		t.Helper()
		tr := domain.Trigger{Name: name, Kind: kind, ScheduleExpr: map[string]string{"once": at.Format("2006-01-02 15:04"), "cron": "0 8 * * *"}[kind], Prompt: name, Action: domain.Remind, Report: domain.ReportBack, NextRunAt: at, Enabled: on}
		if _, err := h.store.CreateTrigger(t.Context(), tr); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 70 {
		add(fmt.Sprint("提醒过 ", i), false, evening(-60*24*(70-i)), "once")
	}
	add("早就停了的", false, evening(-60*24*200), "cron")
	add("停着的", false, evening(12*60), "cron")
	for i := range 70 {
		add(fmt.Sprint("开着的 ", i), true, evening(60*(70-i)), "once")
	}
	speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": "我定了哪些提醒"}, viaLocal)
	cmd := nextDispatch(t, cmds)
	defer finishReply(t, h, cmd)
	out := asks(t, h, cmd, map[string]any{"action": "list_schedules"})
	var names []string
	var first string
	for i, row := range out["schedules"].([]any) {
		row := row.(map[string]any)
		if names = append(names, row["name"].(string)); i == 0 {
			first = row["schedule_id"].(string)
		}
	}
	if len(names) != 110 || names[0] != "开着的 69" || names[69] != "开着的 0" || names[70] != "停着的" || names[71] != "早就停了的" || names[72] != "提醒过 69" {
		t.Fatalf("%d: %q", len(names), names)
	}
	has(t, out["note"].(string), "还有 32 个没列")
	has(t, asks(t, h, cmd, map[string]any{"action": "cancel_schedule", "schedule_id": first})["receipt"].(string), "已停用定时「开着的 69」")
}

// He names a clock time. It stays that one when the clocks there change, and "today"
// ends at midnight although the model has been talking since yesterday.
func TestScheduleKeepsToTheClockHeMeans(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	h, cmds := ownerSite(t)
	begin := func(now time.Time, args map[string]any) (domain.Trigger, string) {
		t.Helper()
		setTestNow(h, now)
		speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": "提醒我"}, viaLocal)
		cmd := nextDispatch(t, cmds)
		defer finishReply(t, h, cmd)
		args["action"], args["what"] = "schedule", cmpOr(args["what"], "remind")
		out, refused := calls(t, h, cmd, ownerRequestTool, mergeThen(args))
		if refused != "" {
			return domain.Trigger{}, refused
		}
		tr, err := h.store.GetTrigger(t.Context(), domain.TriggerID(out["schedule_id"].(string)))
		if err != nil {
			t.Fatal(err)
		}
		return tr, out["receipt"].(string)
	}

	t.Run("the clocks go forward and back in New York", func(t *testing.T) {
		tr, said := begin(time.Date(2027, 3, 12, 15, 0, 0, 0, ny), map[string]any{"cron": "0 9 * * *", "zone": "America/New_York"})
		has(t, said, "每天 09:00（America/New_York 时间）")
		at := tr.NextRunAt
		for _, want := range []string{"2027-03-13 14:00", "2027-03-14 13:00", "2027-03-15 13:00"} { // in UTC
			if got := at.UTC().Format("2006-01-02 15:04"); got != want {
				t.Errorf("goes off at %s, want %s", got, want)
			}
			if at, err = computeInitialNextRun(tr.Kind, tr.ScheduleExpr, at); err != nil {
				t.Fatal(err)
			}
		}
		at = time.Date(2027, 11, 6, 12, 0, 0, 0, ny)
		for _, want := range []string{"2027-11-07 14:00", "2027-11-08 14:00"} {
			if at, err = computeInitialNextRun(tr.Kind, tr.ScheduleExpr, at); err != nil || at.UTC().Format("2006-01-02 15:04") != want {
				t.Errorf("goes off at %s, want %s: %v", at.UTC(), want, err)
			}
		}
	})
	t.Run("once, on another clock", func(t *testing.T) {
		now := time.Date(2026, 12, 23, 23, 0, 0, 0, ny)
		tr, _ := begin(now, map[string]any{"at": "2026-12-24T09:00", "today": "2026-12-23", "zone": "America/New_York"})
		if want := time.Date(2026, 12, 24, 9, 0, 0, 0, ny); !tr.NextRunAt.Equal(want) {
			t.Errorf("at %s, want %s", tr.NextRunAt, want)
		}
	})
	t.Run("a zone with the same clock is not worth a word", func(t *testing.T) {
		if _, offset := evening(0).Zone(); offset != 8*3600 {
			t.Skip("this machine is not in UTC+8")
		}
		tr, said := begin(evening(0), map[string]any{"cron": "0 9 * * *", "zone": "Asia/Shanghai"})
		if tr.ScheduleExpr != "0 9 * * *" || strings.Contains(said, "时间）") {
			t.Errorf("%q %q", tr.ScheduleExpr, said)
		}
	})
	t.Run("past midnight", func(t *testing.T) {
		night := time.Date(2026, 12, 24, 0, 10, 0, 0, time.Local)
		if _, refused := begin(night, map[string]any{"at": "2026-12-24T09:00", "today": "2026-12-23"}); !strings.Contains(refused, "现在是 2026-12-24T00:10") {
			t.Fatalf("takes yesterday's tomorrow: %q", refused)
		}
		_, said := begin(night, map[string]any{"at": "2026-12-25T09:00", "today": "2026-12-24"})
		has(t, said, "明天（12-25 周五）09:00")
		_, said = begin(evening(3*60+50), map[string]any{"seconds": 1200})
		has(t, said, "明天（12-24 周四）00:10")
	})
}

func cmpOr(v any, or string) any {
	if v == nil {
		return or
	}
	return v
}

func mergeThen(args map[string]any) map[string]any {
	if args["then"] == nil {
		args["then"] = "交周报"
	}
	return args
}

// asks is the model of a turn in res asking for something.
func (r *awayRig) asks(res SendResult, args map[string]any) map[string]any {
	r.Helper()
	return asks(r.T, r.h, protocol.DispatchCommandParams{SessionID: res.SessionID, ThreadID: res.ThreadID}, args)
}

func (r *awayRig) tick(d time.Duration) {
	r.Helper()
	r.forward(d)
	r.h.TickTriggers(r.Context())
	r.wait(0)
	if _, err := r.h.DrainOutboxOnce(r.Context()); err != nil {
		r.Fatal(err)
	}
}

func (r *awayRig) private(on bool) {
	r.Helper()
	cfg := r.h.GetFeishuConfig(r.Context())
	cfg.PrivateNotices = &on
	if _, err := r.h.UpdateFeishuConfig(r.Context(), cfg); err != nil {
		r.Fatal(err)
	}
}

func (r *awayRig) unread(id domain.ThreadID) bool {
	r.Helper()
	return mustThread(r.T, r.h, id).Unread
}

// A reminder takes neither a device nor quota, and it comes once.
func TestReminderReachesTheOwner(t *testing.T) {
	r := started(t)
	res := r.say("", "提醒我一小时后喝水")
	r.asks(res, map[string]any{"action": "schedule", "what": "remind", "then": "喝水", "seconds": 3600})
	r.finish(res)
	if r.unread(res.ThreadID) {
		t.Fatal("unread before anything was said")
	}
	r.h.nodes.detachConn("nod_test", r.h.nodes.conn("nod_test"))
	r.tick(59 * time.Minute)
	r.want(0)
	r.tick(61 * time.Second)
	r.want(1, "提醒你：喝水")
	r.restart()
	for range 3 {
		r.tick(10 * time.Second)
	}
	r.want(1)
	if said := newsIn(t, r.h, res.ThreadID); len(said) != 1 || said[0] != "提醒你：喝水" || !r.unread(res.ThreadID) {
		t.Fatalf("%q unread=%v", said, r.unread(res.ThreadID))
	}
	if tr := only(t, r.h); tr.Enabled || tr.RunCount != 1 || tr.LastError != "" {
		t.Fatalf("%+v", tr)
	}
	if w := r.web("POST", "/api/v1/threads/"+string(res.ThreadID)+"/seen", nil); w.Code != http.StatusOK || r.unread(res.ThreadID) {
		t.Fatalf("seen, but still unread: %d %s", w.Code, w.Body)
	}
}

// He answers a reminder like anything else Alex says, and the model knows what about.
func TestOwnerAnswersAReminder(t *testing.T) {
	h, cmds := ownerSite(t)
	res := speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": "提醒我两分钟后喝水"}, viaLocal)
	cmd := nextDispatch(t, cmds)
	asks(t, h, cmd, map[string]any{"action": "schedule", "what": "remind", "then": "喝水", "seconds": 120})
	finishReply(t, h, cmd)
	setTestNow(h, h.now().Add(2*time.Minute))
	h.TickTriggers(t.Context())
	speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "推迟十分钟", "thread_id": string(res.ThreadID)}, viaLocal)
	next := nextDispatch(t, cmds)
	has(t, next.UserPrompt, "推迟十分钟", "告诉过他", "提醒你：喝水")
	if mustThread(t, h, res.ThreadID).Unread {
		t.Error("he answers what he has not seen")
	}
	finishReply(t, h, next)
	speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "好了", "thread_id": string(res.ThreadID)}, viaLocal)
	if last := nextDispatch(t, cmds); strings.Contains(last.UserPrompt, "喝水") {
		t.Errorf("told twice: %q", last.UserPrompt)
	}
}

// What passed while Alex was away comes once, and says so.
func TestReminderComesLateButOnce(t *testing.T) {
	h, cmds := ownerSite(t)
	setTestNow(h, evening(0))
	speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": "提醒我"}, viaLocal)
	cmd := nextDispatch(t, cmds)
	asks(t, h, cmd, map[string]any{"action": "schedule", "what": "remind", "then": "交周报", "at": "2026-12-24T09:00", "today": "2026-12-23"})
	asks(t, h, cmd, map[string]any{"action": "schedule", "what": "remind", "then": "吃药", "cron": "0 8 * * *"})
	finishReply(t, h, cmd)
	back := time.Date(2026, 12, 27, 10, 0, 0, 0, time.Local) // three days on
	for i := range 3 {
		setTestNow(h, back.Add(time.Duration(i)*10*time.Second))
		h.TickTriggers(t.Context())
	}
	said := newsIn(t, h, cmd.ThreadID)
	slices.Sort(said)
	if len(said) != 2 {
		t.Fatalf("%q", said)
	}
	has(t, said[0], "提醒你：交周报", "本该 12-24 09:00 提醒，那时 Alex 没在运行")
	has(t, said[1], "提醒你：吃药", "本该 08:00 提醒，那时 Alex 没在运行")
	list, _ := h.store.ListTriggers(t.Context())
	for _, tr := range list {
		if tr.Kind == "cron" && (!tr.Enabled || !tr.NextRunAt.Equal(back.Add(22*time.Hour))) {
			t.Errorf("goes on at %s", tr.NextRunAt)
		}
	}
	setTestNow(h, back.Add(22*time.Hour+10*time.Second))
	h.TickTriggers(t.Context())
	if said = newsIn(t, h, cmd.ThreadID); len(said) != 3 || said[2] != "提醒你：吃药" {
		t.Errorf("the day after: %q", said)
	}
}

// What he asks for in Feishu comes back there, under his own words, even if he wants
// no other notices. What he asks for on the page does not go to a chat he has shut.
func TestReminderGoesBackToWhereHeAsked(t *testing.T) {
	r := started(t)
	r.private(false)
	web := r.say("", "提醒我一小时后喝水")
	r.asks(web, map[string]any{"action": "schedule", "what": "remind", "then": "喝水", "seconds": 3600})
	r.finish(web)
	r.tick(time.Hour)
	r.want(0)
	if said := newsIn(t, r.h, web.ThreadID); len(said) != 1 {
		t.Fatalf("%q", said)
	}
	dm := r.dm("om_ask", "/new 提醒我一小时后交周报")
	out := r.asks(dm, map[string]any{"action": "schedule", "what": "remind", "then": "交周报", "seconds": 3600})
	has(t, out["receipt"].(string), "发到飞书这里")
	r.device(dm, protocol.EventAssistantMessage, map[string]any{"text": "好的"})
	r.finish(dm)
	r.settled("om_ask", "好的")
	r.tick(time.Hour)
	r.tick(10 * time.Second)
	if got := r.mock.under("om_ask"); !strings.Contains(got, "提醒你：交周报") || sentToFeishu(r.mock, "提醒你：交周报") != 1 {
		t.Fatalf("under his own words: %q", got)
	}
	if r.unread(dm.ThreadID) || !r.unread(web.ThreadID) {
		t.Error("the page still calls him to what he got in Feishu, or not to what he did not")
	}
	if got := r.mock.under("om_ask"); !strings.Contains(got, "](https://alex.example.org/automations)") {
		t.Errorf("no way to the page from the receipt: %q", got)
	}
	r.private(true)
	r.tick(time.Minute)
	r.want(0) // what he shut out does not come after all
}

func TestResultGoesBackToWhereHeAsked(t *testing.T) {
	r := started(t)
	res := r.say("", "每小时看看新提交，有的话告诉我")
	r.asks(res, map[string]any{"action": "schedule", "what": "do", "name": "看新提交", "then": "看 /work/repo 的新提交", "cron": "@every 1h", "news_only": true})
	r.finish(res)

	first := r.run()
	r.answers(first, "没有新情况。")
	r.tick(time.Second)
	r.want(0)
	if said := newsIn(t, r.h, res.ThreadID); len(said) != 0 || r.unread(res.ThreadID) {
		t.Fatalf("disturbed for nothing: %q", said)
	}

	second := r.run()
	r.answers(second, "有两个新提交：甲和乙。")
	r.tick(time.Second)
	r.want(1, "看新提交", "有两个新提交：甲和乙。")
	r.restart()
	r.tick(time.Minute)
	r.want(1)
	said := newsIn(t, r.h, res.ThreadID)
	if len(said) != 1 || !r.unread(res.ThreadID) {
		t.Fatalf("%q", said)
	}
	has(t, said[0], "「看新提交」", "/c/"+string(second.ThreadID), "有两个新提交：甲和乙。")

	third := r.run()
	r.fail(third, domain.ErrAPI5xx, "no")
	waitForCondition(t, 3*time.Second, func() bool { return r.h.AtRest(t.Context(), third.ThreadID) }, "the run to be wound up")
	r.tick(time.Minute)
	if said = newsIn(t, r.h, res.ThreadID); len(said) != 2 {
		t.Fatalf("a run that failed: %q", said)
	}
	has(t, said[1], "「看新提交」", "没做成", "/c/"+string(third.ThreadID))
	r.want(2, "看新提交", "已停下") // as for any other task, and once
}

// He is not there when it stops for his approval, so he is told where he asked for it.
func TestOwnerHearsThatARunWaitsForHim(t *testing.T) {
	r := started(t)
	res := r.say("", "每小时看看新提交，有的话告诉我")
	r.asks(res, map[string]any{"action": "schedule", "what": "do", "name": "看新提交", "then": "看 /work/repo 的新提交", "cron": "@every 1h", "news_only": true})
	r.finish(res)
	run := r.run()
	r.ask(run, "ap_1", "git fetch")
	r.tick(20 * time.Second)
	if said := newsIn(t, r.h, res.ThreadID); len(said) != 0 {
		t.Fatalf("told while he may be settling it: %q", said)
	}
	r.tick(time.Minute)
	r.tick(time.Minute)
	r.want(1, "看新提交", "git fetch") // the card with the buttons, and no other
	said := newsIn(t, r.h, res.ThreadID)
	if len(said) != 1 || !r.unread(res.ThreadID) {
		t.Fatalf("%q", said)
	}
	has(t, said[0], "「看新提交」", "/c/"+string(run.ThreadID), "等你批准")
}

func (d *stopDevice) finds(cmd protocol.DispatchCommandParams, text string) {
	d.t.Helper()
	d.event(cmd.SessionID, protocol.EventSessionStarted, map[string]any{"command_id": cmd.CommandID, "cli_session_ref": "cli-" + string(cmd.SessionID)})
	d.event(cmd.SessionID, protocol.EventAssistantMessage, map[string]any{"text": text, "command_id": cmd.CommandID})
	d.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
	waitForCondition(d.t, 3*time.Second, func() bool { return d.h.AtRest(d.t.Context(), cmd.ThreadID) }, "the run to be wound up")
}

// Nobody is there to ask. The run is told so, and what it needs from before.
func TestRunKnowsWhatTheOwnerSaid(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(0))
	res := speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": "每天早上8点看看有没有新提交，有的话告诉我"}, viaLocal)
	cmd := mac.dispatched(1)
	asks(t, h, cmd, map[string]any{"action": "schedule", "what": "do", "then": "看新提交", "cron": "0 8 * * *", "news_only": true})
	mac.done(cmd)
	id := only(t, h).ID
	eight := time.Date(2026, 12, 24, 8, 0, 0, 0, time.Local)
	clocked(t, h, eight)
	run := mac.dispatched(2)
	has(t, run.UserPrompt, "看新提交", "他不在场", "批不了命令", "每天早上8点看看有没有新提交，有的话告诉我", nothingNew)
	if run.ThreadID == res.ThreadID || listed(t, h, id).LastRun == nil {
		t.Error("runs in the conversation he talks in")
	}
	if _, refused := calls(t, h, run, ownerRequestTool, map[string]any{"action": "schedule", "what": "remind", "then": "再来", "seconds": 60}); refused != errNotOwner.Error() {
		t.Errorf("a run sets up more: %q", refused)
	}
	mac.finds(run, "昨晚有一个：甲")
	clocked(t, h, eight.Add(time.Minute))

	// Late the next day because the device was away.
	mac.away()
	clocked(t, h, eight.AddDate(0, 0, 1))
	mac.connect()
	clocked(t, h, eight.AddDate(0, 0, 1).Add(90*time.Minute))
	late := mac.dispatched(3)
	has(t, late.UserPrompt, "上一次做是", "昨晚有一个：甲")
	mac.finds(late, "又有一个：乙")
	clocked(t, h, eight.AddDate(0, 0, 1).Add(91*time.Minute))
	said := newsIn(t, h, res.ThreadID)
	if len(said) != 2 {
		t.Fatalf("%q", said)
	}
	has(t, said[1], "又有一个：乙", "本该 08:00 做", "不在线", "这是补做的")
	if strings.Contains(said[0], "本该") {
		t.Errorf("on time, but %q", said[0])
	}
}

// In one conversation that is only said where a schedule is what runs there.
func TestStoppingARunSaysThatTheScheduleStands(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(-30))
	newTask(t, h, nil)
	clocked(t, h, evening(0))
	run := mac.dispatched(1)
	other := chat(t, h, "整理手册", nil)
	mac.dispatched(2)
	for id, want := range map[domain.ThreadID]bool{run.ThreadID: true, other.ThreadID: false} {
		if res := chat(t, h, "/stop", map[string]string{"thread_id": string(id), "harness": ""}); strings.Contains(res.StatusText, "定时没有动") != want {
			t.Errorf("%v: %q", want, res.StatusText)
		}
	}
}

// Stopping what runs has nothing to do with schedules.
func TestStoppingLeavesSchedulesAlone(t *testing.T) {
	h, cmds := ownerSite(t)
	speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": "每天提醒我吃药"}, viaLocal)
	cmd := nextDispatch(t, cmds)
	asks(t, h, cmd, map[string]any{"action": "schedule", "what": "remind", "then": "吃药", "cron": "0 8 * * *"})
	res := speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": "/stop"}, viaLocal)
	has(t, res.StatusText, "定时没有动")
	if tr := only(t, h); !tr.Enabled {
		t.Fatal("the reminder went off with it")
	}
	h2, cmds2 := ownerSite(t)
	ag, _, err := h2.EnsureDefaults(t.Context())
	if err == nil {
		_, err = h2.store.CreateTrigger(t.Context(), domain.Trigger{AgentID: ag.ID, Name: "吃药", Kind: "cron", ScheduleExpr: "0 8 * * *", Prompt: "吃药", Action: domain.Remind, Enabled: true, NextRunAt: time.Now().Add(time.Hour)})
	}
	if err != nil {
		t.Fatal(err)
	}
	speak(t, h2, "/api/v1/intake/send", map[string]string{"prompt": "整理手册"}, viaLocal)
	nextDispatch(t, cmds2)
	if res = speak(t, h2, "/api/v1/intake/send", map[string]string{"prompt": "/stop"}, viaLocal); !strings.Contains(res.StatusText, "整理手册") || strings.Contains(res.StatusText, "定时") {
		t.Errorf("speaks of a schedule that has nothing to do with it: %q", res.StatusText)
	}
}

func TestOwnerHearsWhenItIsDone(t *testing.T) {
	r := started(t)
	res := r.say("", "把测试跑一遍，跑完告诉我")
	out := r.asks(res, map[string]any{"action": "tell_when_done"})
	has(t, out["note"].(string), "事情本身还要你来做") // it is asked for before anything has been done
	has(t, out["receipt"].(string), "做完就告诉你")
	r.tick(time.Minute)
	r.want(0)
	r.answers(res, "跑完了，都通过。")
	r.tick(time.Second)
	r.want(1, "跑完了，都通过。", linkTo(res))
	if !r.unread(res.ThreadID) {
		t.Error("the page does not show it")
	}
	r.restart()
	r.tick(time.Minute)
	r.want(1)

	quiet := r.say("", "把手册理一遍")
	r.answers(quiet, "理好了。")
	r.tick(time.Minute)
	r.want(1) // nobody asked

	given := r.say("", "把手册再理一遍，好了叫我")
	r.asks(given, map[string]any{"action": "tell_when_done"})
	if w := r.web("POST", "/api/v1/threads/"+string(given.ThreadID)+"/interrupt", map[string]any{"session_id": given.SessionID}); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
	r.fail(given, domain.ErrProtocol, "interrupted")
	waitForCondition(t, 3*time.Second, func() bool { return r.h.AtRest(t.Context(), given.ThreadID) }, "the turn to be wound up")
	r.tick(time.Minute)
	r.want(1)
	if r.unread(given.ThreadID) {
		t.Error("called to what he stopped himself")
	}
}

// "What have I got scheduled" may be answered from the overall progress.
func TestProgressListsSchedules(t *testing.T) {
	h, cmds := ownerSite(t)
	setTestNow(h, evening(0))
	if got := summaryOf(t, h, true); strings.Contains(got, "定时") {
		t.Fatalf("speaks of what is not there: %q", got)
	}
	speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": "每天提醒我"}, viaLocal)
	cmd := nextDispatch(t, cmds)
	for i, what := range []string{"吃药", "喝水", "站起来", "睡觉"} {
		asks(t, h, cmd, map[string]any{"action": "schedule", "what": "remind", "then": what, "cron": fmt.Sprintf("0 %d * * *", 8+i)})
	}
	web, dm := summaryOf(t, h, true), summaryOf(t, h, false)
	has(t, web, "**定时 · 4**", "[另有 1 个，查看全部](/automations)", "- 每天 08:00 · 吃药")
	has(t, dm, "**定时 · 4**", "另有 1 个，可在自动化页查看")
	if strings.Contains(dm, "](/") || strings.Contains(web, "睡觉") {
		t.Errorf("%q", dm)
	}
}
