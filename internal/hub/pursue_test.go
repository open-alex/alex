package hub

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// goalDesk is the owner's Alex with a model on this device that reads how an answer leaves
// things.
type goalDesk struct {
	*openDesk
	mu      sync.Mutex
	answer  string
	reports []decide.Report
	atJudge chan struct{}
	resume  chan struct{}
}

func goalSite(t *testing.T) *goalDesk {
	d := &goalDesk{openDesk: newOpenDesk(t), answer: decide.GoOn}
	judge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			State     string                     `json:"state"`
			Questions map[string]json.RawMessage `json:"questions"`
		}
		if json.NewDecoder(r.Body).Decode(&q) != nil || q.Questions["stands"] == nil {
			http.Error(w, "unrelated", http.StatusBadRequest)
			return
		}
		var report decide.Report
		if err := json.Unmarshal([]byte(q.State), &report); err != nil {
			t.Error(err)
			return
		}
		d.mu.Lock()
		d.reports = append(d.reports, report)
		answer, at, resume := d.answer, d.atJudge, d.resume
		d.atJudge = nil
		d.mu.Unlock()
		if at != nil {
			close(at)
			select {
			case <-resume:
			case <-r.Context().Done():
				return
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"answers": map[string]any{"stands": map[string]any{"choice": answer, "probabilities": map[string]float64{answer: 0.99}}}})
	}))
	t.Cleanup(judge.Close)
	setClassifier(t, d.h, true, nil, map[string]any{"endpoint": judge.URL + "/v1/systemone", "model": "local"})
	return d
}

func (d *goalDesk) says(answer string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.answer = answer
}

var twoReports = []string{"甲的结果", "乙的结果"}

// assign sets the goal in words, as the model understands them.
func (d *goalDesk) assign(id domain.ThreadID, more ...map[string]any) (domain.MissionID, protocol.DispatchCommandParams) {
	d.t.Helper()
	res := ownerEntries["域名"](d.t, d.h, id, "两份核对报告都由你负责到底")
	cmd := d.next()
	d.mac.works(cmd, "cli-"+string(cmd.SessionID))
	args := map[string]any{"action": "goal", "goal": "核对两份报告", "milestones": twoReports}
	for _, m := range more {
		for k, v := range m {
			args[k] = v
		}
	}
	asks(d.t, d.h, cmd, args)
	return mustThread(d.t, d.h, res.ThreadID).MissionID, cmd
}

// over waits for the end of a turn and has Alex look at it.
func (d *goalDesk) over(cmd protocol.DispatchCommandParams) {
	d.t.Helper()
	waitForCondition(d.t, 3*time.Second, func() bool { return d.h.AtRest(d.t.Context(), cmd.ThreadID) }, "the turn to end")
	d.h.tickControls(d.t.Context())
	carryOn(d.t.Context(), d.h)
}

func (d *goalDesk) finish(cmd protocol.DispatchCommandParams, text string) {
	d.t.Helper()
	d.finishes(cmd, text)
	d.over(cmd)
}

// changed is a turn that leaves something behind.
func (d *goalDesk) changed(cmd protocol.DispatchCommandParams, name string) {
	d.t.Helper()
	d.mac.works(cmd, "cli-"+string(cmd.SessionID))
	d.mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": "有实际改动，仍有下一步。"}))
	d.mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{"files": []protocol.TurnFile{{Path: name, Added: 1}}}))
	waitForCondition(d.t, 3*time.Second, func() bool { return d.h.AtRest(d.t.Context(), cmd.ThreadID) }, "the changes to be recorded")
	d.h.tickControls(d.t.Context())
}

func (d *goalDesk) fails(cmd protocol.DispatchCommandParams, class domain.ErrorClass, resets int64) {
	d.t.Helper()
	d.mac.works(cmd, "cli-"+string(cmd.SessionID))
	d.mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": class, "message": "exit 1", "resets_at": resets}))
	d.over(cmd)
}

// proves puts something on record for a criterion, as a turn does.
func (d *goalDesk) proves(cmd protocol.DispatchCommandParams, n int) {
	d.t.Helper()
	d.mac.works(cmd, "cli-"+string(cmd.SessionID))
	if _, refused := calls(d.t, d.h, cmd, "alex_product", map[string]any{
		"result":   map[string]any{"title": "核对报告", "summary": "对过了"},
		"products": []map[string]any{{"kind": "finding", "title": fmt.Sprintf("第 %d 份", n), "note": "逐行对过，一致", "for": []int{n}}},
	}); refused != "" {
		d.t.Fatal(refused)
	}
}

func (d *goalDesk) is(mid domain.MissionID, state string, round int) *pursuit {
	d.t.Helper()
	r := pursuitOf(d.t.Context(), d.h, mid)
	if r == nil || r.State != state || r.Round != round {
		d.t.Fatalf("want %s in round %d, got %+v", state, round, r)
	}
	return r
}

func (d *goalDesk) isRound(cmd protocol.DispatchCommandParams, tid domain.ThreadID, has ...string) {
	d.t.Helper()
	if cmd.ThreadID != tid {
		d.t.Fatalf("not a round of this goal: %+v", cmd)
	}
	for _, text := range has {
		if !strings.Contains(cmd.UserPrompt, text) {
			d.t.Fatalf("does not say %q:\n%s", text, cmd.UserPrompt)
		}
	}
}

// From every entrance, with either program: three rounds, and only the owner closes it.
func TestAGoalIsPursuedUntilEveryCriterionIsProved(t *testing.T) {
	for entry, tell := range ownerEntries {
		for _, harness := range []string{"cc", "codex"} {
			t.Run(entry+" "+harness, func(t *testing.T) {
				ctx := t.Context()
				d := goalSite(t)
				if harness == "codex" {
					d.mac.drop()
					d.mac = newStopDevice(t, d.h, "codex", runs(domain.HarnessCodex))
					if w := webCall(t, d.h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": harness}}, "is_default": true}, nil); w.Code != 200 {
						t.Fatal(w.Code, w.Body)
					}
				}
				res := tell(t, d.h, "", "/goal 核对两份报告")
				first := d.next()
				if string(first.Harness) != harness {
					t.Fatalf("runs %s", first.Harness)
				}
				th := mustThread(t, d.h, res.ThreadID)
				if th.MissionID == "" || strings.Contains(th.Title, "/goal") || missionStatus(t, d.h, th.MissionID) != domain.MissionActive {
					t.Fatalf("no goal: %+v", th)
				}
				if strings.Contains(first.UserPrompt, "/goal 核对") || !strings.Contains(first.UserPrompt, "目标：核对两份报告") || !strings.Contains(first.UserPrompt, "milestones") {
					t.Fatalf("the program got the command itself:\n%s", first.UserPrompt)
				}
				mid := th.MissionID
				d.is(mid, goalUnderWay, 1)
				d.mac.works(first, "cli-"+string(first.SessionID))
				out := asks(t, d.h, first, map[string]any{"action": "goal", "milestones": twoReports})
				if receipt := fmt.Sprint(out["receipt"]); !strings.Contains(receipt, "1. 甲的结果") || !strings.Contains(receipt, "一轮轮") {
					t.Fatal(receipt)
				}
				d.finish(first, "先把两份都找到了，还没有核对。")
				second := d.next()
				d.isRound(second, res.ThreadID, "第 2 轮", "1. 甲的结果（还没有证据）", "2. 乙的结果（还没有证据）", "alex_product")
				if second.SessionID != first.SessionID || second.ChatNetwork != first.ChatNetwork {
					t.Fatal("it began all over again, or has less than the conversation had")
				}
				d.proves(second, 1)
				d.finish(second, "甲核对过了。")
				third := d.next()
				d.isRound(third, res.ThreadID, "第 3 轮", "1. 甲的结果（已有证据）", "2. 乙的结果（还没有证据）")
				d.proves(third, 2)
				d.finish(third, "乙也核对过了。")
				d.passes(first, 2)
				d.rests()
				if r := d.is(mid, goalMet, 3); !strings.Contains(r.Reason, "核对过了") || len(r.Rounds) != 3 {
					t.Fatalf("%+v", r)
				}
				p, err := d.h.progress(ctx)
				if err != nil || !slices.ContainsFunc(p.Owner, func(it ProgressItem) bool {
					return it.Mission == mid && it.Phase == "confirm" && it.Goal != nil && it.Goal.Met == 2 && it.Goal.Total == 2
				}) {
					t.Fatalf("he is not asked: %+v %v", p.Owner, err)
				}
				if missionStatus(t, d.h, mid) != domain.MissionActive {
					t.Fatal("it closed its own goal")
				}
			})
		}
	}
}

// What runs by itself has what the conversation had when he said so, without limits too.
func TestARoundHasTheTierOfItsConversation(t *testing.T) {
	for _, tier := range []domain.PermissionMode{domain.PermDefault, domain.PermAuto, domain.PermBypass} {
		t.Run(string(tier), func(t *testing.T) {
			d := goalSite(t)
			id := chat(t, d.h, "/goal 核对两份报告", withCC(map[string]string{"permission_mode": string(tier)})).ThreadID
			first := d.next()
			mid := mustThread(t, d.h, id).MissionID
			d.changed(first, "a")
			second := d.carries()
			if first.PermissionMode != tier || second.PermissionMode != tier {
				t.Fatalf("%s goes on with %s", first.PermissionMode, second.PermissionMode)
			}
			// He gives it less meanwhile, and that counts from the next round on.
			d.changed(second, "b")
			if err := d.h.store.SetSystemState(t.Context(), tierKey(id), string(domain.PermDefault)); err != nil {
				t.Fatal(err)
			}
			if third := d.carries(); third.PermissionMode != domain.PermDefault {
				t.Fatalf("it has still %s", third.PermissionMode)
			}
			d.is(mid, goalUnderWay, 3)
		})
	}
}

func TestWhatHeSaysInBetweenEndsNothing(t *testing.T) {
	d := goalSite(t)
	mid, cmd := d.assign("")
	tid := cmd.ThreadID
	d.changed(cmd, "a")
	ownerEntries["域名"](t, d.h, tid, "甲那份按新表头核对")
	word := d.next()
	if !strings.Contains(word.UserPrompt, "新表头") {
		t.Fatal(word.UserPrompt)
	}
	if state := goalState(t.Context(), d.h, mid); !strings.Contains(state, "pause_goal") || !strings.Contains(state, "第 1 轮") {
		t.Fatal(state)
	}
	d.finish(word, "好，按新表头来。")
	second := d.next()
	d.isRound(second, tid, "第 2 轮")
	// The round that his word went right behind is on record too, with what came of it.
	if r := d.is(mid, goalUnderWay, 2); len(r.Rounds) != 2 || r.Rounds[0].Own || !r.Rounds[0].Progress || r.Rounds[0].Files != 1 || !r.Rounds[1].Aside {
		t.Fatalf("%+v", r.Rounds)
	}
	d.proves(second, 1)
	d.finishes(second, "甲对完了。")
	ownerEntries["域名"](t, d.h, tid, "乙那份也是")
	d.finish(d.next(), "好。")
	d.isRound(d.next(), tid, "第 3 轮", "甲的结果（已有证据）")
	if r := d.is(mid, goalUnderWay, 3); len(r.Rounds) != 4 || !r.Rounds[2].Own || !r.Rounds[2].Progress || r.Rounds[2].Round != 2 || !r.Rounds[3].Aside {
		t.Fatalf("%+v", r.Rounds)
	}
}

func TestHeStopsAGoalAndHasItGoOn(t *testing.T) {
	steer := func(d *goalDesk, mid domain.MissionID, body map[string]any) int {
		return webCall(d.t, d.h, "POST", "/api/v1/missions/"+string(mid)+"/pursuit", body, viaDomain).Code
	}
	for name, how := range map[string]struct {
		stop, resume func(d *goalDesk, mid domain.MissionID, tid domain.ThreadID)
	}{
		"the stop button": {func(d *goalDesk, _ domain.MissionID, tid domain.ThreadID) {
			if text, err := d.h.InterruptThread(d.t.Context(), tid, "owner"); err != nil || !strings.Contains(text, "目标也暂停了") {
				d.t.Fatal(text, err)
			}
		}, func(d *goalDesk, mid domain.MissionID, _ domain.ThreadID) {
			if code := steer(d, mid, map[string]any{"action": "resume"}); code != 200 {
				d.t.Fatal(code)
			}
		}},
		"pause": {func(d *goalDesk, mid domain.MissionID, _ domain.ThreadID) {
			if code := steer(d, mid, map[string]any{"action": "pause"}); code != 200 {
				d.t.Fatal(code)
			}
		}, func(d *goalDesk, mid domain.MissionID, _ domain.ThreadID) {
			if code := steer(d, mid, map[string]any{"action": "resume"}); code != 200 {
				d.t.Fatal(code)
			}
		}},
		"/goal": {func(d *goalDesk, _ domain.MissionID, tid domain.ThreadID) {
			if res := ownerEntries["域名"](d.t, d.h, tid, "/goal 暂停"); !strings.Contains(res.StatusText, "已暂停") {
				d.t.Fatal(res.StatusText)
			}
		}, func(d *goalDesk, _ domain.MissionID, tid domain.ThreadID) {
			if res := ownerEntries["域名"](d.t, d.h, tid, "/goal 继续"); !strings.Contains(res.StatusText, "接着推") {
				d.t.Fatal(res.StatusText)
			}
		}},
		"Feishu": {func(d *goalDesk, _ domain.MissionID, _ domain.ThreadID) {
			if res := sayInFeishu(d.t, d.h, "", "/stop"); !strings.Contains(res.StatusText, "目标也暂停了") {
				d.t.Fatal(res.StatusText)
			}
		}, func(d *goalDesk, _ domain.MissionID, _ domain.ThreadID) {
			if res := sayInFeishu(d.t, d.h, "", "/goal resume"); !strings.Contains(res.StatusText, "接着推") {
				d.t.Fatal(res.StatusText)
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			d := goalSite(t)
			mid, cmd := d.assign("")
			tid := cmd.ThreadID
			d.changed(cmd, "a")
			how.stop(d, mid, tid)
			d.rests()
			if r := pursuitOf(t.Context(), d.h, mid); r.State != goalPaused {
				t.Fatalf("%+v", r)
			}
			// Something else that he says there does not have it go on.
			ownerEntries["域名"](t, d.h, tid, "现在几点")
			d.finish(d.next(), "三点。")
			d.rests()
			how.resume(d, mid, tid)
			waitForCondition(t, 3*time.Second, func() bool { return pursuitOf(t.Context(), d.h, mid).Round == 2 }, "the next round")
			d.isRound(d.next(), tid, "第 2 轮")
		})
	}
}

// He stops it in words, with nothing under way but the goal itself, and the model of the
// conversation has it go on when he says so.
func TestHeStopsAGoalInWords(t *testing.T) {
	d := goalSite(t)
	mid, cmd := d.assign("")
	d.changed(cmd, "a")
	second := d.carries()
	d.mac.works(second, "cli-"+string(second.SessionID))
	if _, err := d.h.InterruptThread(t.Context(), cmd.ThreadID, "owner"); err != nil {
		t.Fatal(err)
	}
	d.mac.killed(second)
	d.over(second)
	d.rests()
	d.is(mid, goalPaused, 2)
	ownerEntries["域名"](t, d.h, cmd.ThreadID, "接着推吧")
	word := d.next()
	d.mac.works(word, "cli-"+string(word.SessionID))
	asks(t, d.h, word, map[string]any{"action": "goal"})
	d.finish(word, "好。")
	d.isRound(d.next(), cmd.ThreadID, "第 3 轮")
	ownerEntries["域名"](t, d.h, cmd.ThreadID, "先别推了")
	waiting := pursuitOf(t.Context(), d.h, mid)
	if !waiting.active() {
		t.Fatalf("%+v", waiting)
	}
}

func TestAGoalWaitsForWhatComesFirst(t *testing.T) {
	type step struct {
		first  func(d *goalDesk, cmd protocol.DispatchCommandParams) // in the turn that is under way
		says   string
		his    bool
		after  func(d *goalDesk, cmd protocol.DispatchCommandParams)
		itself bool // the turn that comes is the one waited for, and then a round
	}
	for name, s := range map[string]step{
		"a question": {func(d *goalDesk, cmd protocol.DispatchCommandParams) {
			if _, refused := calls(d.t, d.h, cmd, "alex_ask_owner", map[string]any{"question": "用哪张表", "options": []map[string]string{{"name": "旧表", "result": "快"}, {"name": "新表", "result": "准"}}}); refused != "" {
				d.t.Fatal(refused)
			}
			d.finish(cmd, "等你选。")
		}, "等你选", true, func(d *goalDesk, cmd protocol.DispatchCommandParams) {
			ownerEntries["域名"](d.t, d.h, cmd.ThreadID, "用新表")
		}, true},
		"a time": {func(d *goalDesk, cmd protocol.DispatchCommandParams) {
			asks(d.t, d.h, cmd, map[string]any{"action": "wait", "until": "time", "seconds": 600, "then": "接着核对"})
			d.finish(cmd, "十分钟后再看。")
		}, "接着推", false, func(d *goalDesk, _ protocol.DispatchCommandParams) {
			d.later(11 * time.Minute)
			d.h.tickControls(d.t.Context())
		}, true},
		"a device": {func(d *goalDesk, cmd protocol.DispatchCommandParams) {
			d.changed(cmd, "b")
			d.mac.drop()
			carryOn(d.t.Context(), d.h)
		}, "等设备", false, func(d *goalDesk, _ protocol.DispatchCommandParams) { d.mac.connect() }, false},
		"the quota": {func(d *goalDesk, cmd protocol.DispatchCommandParams) {
			d.fails(cmd, domain.ErrQuotaExhaust, d.h.now().Add(time.Hour).Unix())
		}, "额度用完了", false, func(d *goalDesk, _ protocol.DispatchCommandParams) { d.later(61 * time.Minute) }, false},
		"the budget": {func(d *goalDesk, cmd protocol.DispatchCommandParams) {
			spendAll(d.t, d.h)
			d.finish(cmd, "还有一份。")
		}, "每天的上限", false, func(d *goalDesk, _ protocol.DispatchCommandParams) {
			if _, err := d.h.UpdateBudgetConfig(d.t.Context(), BudgetConfig{DailyCostLimitUSD: 100}); err != nil {
				d.t.Fatal(err)
			}
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			d := goalSite(t)
			mid, cmd := d.assign("")
			tid := cmd.ThreadID
			d.changed(cmd, "a")
			second := d.carries()
			d.mac.works(second, "cli-"+string(second.SessionID))
			s.first(d, second)
			d.mac.noMore(d.seen)
			r := d.is(mid, goalHeld, 2)
			if !strings.Contains(r.Reason, s.says) || r.His != s.his {
				t.Fatalf("waits for %q (his %v)", r.Reason, r.His)
			}
			p, err := d.h.progress(ctx)
			if err != nil {
				t.Fatal(err)
			}
			at := func(list []ProgressItem) bool {
				return slices.ContainsFunc(list, func(it ProgressItem) bool { return it.Mission == mid })
			}
			if at(p.Owner) != s.his || at(p.Replied) || at(p.Idle) {
				t.Fatalf("listed wrong: %+v", p)
			}
			s.after(d, second)
			if s.itself {
				d.finish(d.next(), "接上了。")
			} else {
				carryOn(ctx, d.h)
			}
			d.isRound(d.next(), tid, "第 3 轮")
			d.is(mid, goalUnderWay, 3)
		})
	}
}

func TestAGoalAsksHim(t *testing.T) {
	for name, s := range map[string]struct {
		leads func(d *goalDesk, mid domain.MissionID, cmd protocol.DispatchCommandParams) protocol.DispatchCommandParams
		round int
		says  string
	}{
		"nothing new twice": {func(d *goalDesk, _ domain.MissionID, cmd protocol.DispatchCommandParams) protocol.DispatchCommandParams {
			d.finish(cmd, "看了一遍。")
			cmd = d.next()
			d.finish(cmd, "又看了一遍。")
			cmd = d.next()
			d.finish(cmd, "再看一遍。")
			return cmd
		}, 3, "连续两轮没有新进展，2 条标准里还差第 1、2 条"},
		"three failures": {func(d *goalDesk, _ domain.MissionID, cmd protocol.DispatchCommandParams) protocol.DispatchCommandParams {
			for range 2 {
				d.fails(cmd, domain.ErrProtocol, 0)
				cmd = d.next()
			}
			d.fails(cmd, domain.ErrProtocol, 0)
			return cmd
		}, 3, "连续 3 次没做完"},
		"its rounds are used up": {func(d *goalDesk, mid domain.MissionID, cmd protocol.DispatchCommandParams) protocol.DispatchCommandParams {
			if w := webCall(d.t, d.h, "POST", "/api/v1/missions/"+string(mid)+"/pursuit", map[string]any{"action": "every", "every": 10}, viaDomain); w.Code != 200 {
				d.t.Fatal(w.Code, w.Body)
			}
			for n := range 10 {
				d.changed(cmd, fmt.Sprint("file", n))
				carryOn(d.t.Context(), d.h)
				if n < 9 {
					cmd = d.next()
				}
			}
			return cmd
		}, 10, "已经推了 10 轮"},
		"it took long": {func(d *goalDesk, _ domain.MissionID, cmd protocol.DispatchCommandParams) protocol.DispatchCommandParams {
			d.later(pursuitLasts + time.Minute)
			d.changed(cmd, "a")
			carryOn(d.t.Context(), d.h)
			return cmd
		}, 1, "已经推了很久"},
		"it has a question": {func(d *goalDesk, _ domain.MissionID, cmd protocol.DispatchCommandParams) protocol.DispatchCommandParams {
			d.says(decide.Asks)
			d.finish(cmd, "要用哪张表？")
			return cmd
		}, 1, "它有事问你"},
		"it cannot go on": {func(d *goalDesk, _ domain.MissionID, cmd protocol.DispatchCommandParams) protocol.DispatchCommandParams {
			d.says(decide.Stuck)
			d.finish(cmd, "没有权限看那份报告。")
			return cmd
		}, 1, "做不下去"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			d := goalSite(t)
			mid, cmd := d.assign("")
			cmd = s.leads(d, mid, cmd)
			d.rests()
			r := d.is(mid, goalAsks, s.round)
			if !strings.Contains(r.Reason, s.says) {
				t.Fatal(r.Reason)
			}
			told := func() (n int) {
				for _, m := range messagesIn(t, d.h, cmd.ThreadID) {
					if strings.Contains(m.Content, "目标 · ") {
						n++
					}
				}
				return n
			}
			if told() != 1 {
				t.Fatalf("told him %d times", told())
			}
			p, err := d.h.progress(ctx)
			if i := slices.IndexFunc(p.Owner, func(it ProgressItem) bool { return it.Mission == mid }); err != nil || i < 0 {
				t.Fatalf("not on his list: %+v %v", p, err)
			} else if _, kind := missionNotice(p.Owner[i]); kind != noticeFailure {
				t.Fatalf("nobody tells him: %+v", p.Owner[i])
			}
			// Whatever he answers there has it go on, with as much room as before.
			d.says(decide.GoOn)
			ownerEntries["域名"](t, d.h, cmd.ThreadID, "用新表，继续")
			d.changed(d.next(), "answer")
			d.isRound(d.carries(), cmd.ThreadID, fmt.Sprintf("第 %d 轮", s.round+1))
			if r = d.is(mid, goalUnderWay, s.round+1); r.Limit-r.Round < 9 && s.round == 10 {
				t.Fatalf("no room: %+v", r)
			}
		})
	}
}

// A goal without criteria goes by how the answer leaves things, and where no model on this
// device reads that, by what the turn has put down itself.
func TestAGoalWithoutCriteria(t *testing.T) {
	for _, judged := range []bool{true, false} {
		t.Run(fmt.Sprint(judged), func(t *testing.T) {
			d := goalSite(t)
			if !judged {
				setClassifier(t, d.h, false, nil)
			}
			id := ownerEntries["域名"](t, d.h, "", "/goal 核对两份报告").ThreadID
			cmd := d.next()
			mid := mustThread(t, d.h, id).MissionID
			d.mac.works(cmd, "a")
			if !judged {
				asks(t, d.h, cmd, map[string]any{"action": "wrap", "pending": []string{"还差乙"}, "need_owner": []string{}})
			}
			d.changed(cmd, "a")
			second := d.carries()
			d.isRound(second, id, "还没有列完成标准")
			d.mac.works(second, "a")
			if judged {
				d.says(decide.Done)
			} else {
				asks(t, d.h, second, map[string]any{"action": "wrap", "pending": []string{}, "need_owner": []string{}})
			}
			d.finish(second, "两份都核对过了。")
			d.passes(second, 1)
			d.rests()
			d.is(mid, goalMet, 2)
		})
	}
}

func TestAGoalGoesOnAfterARestart(t *testing.T) {
	d := goalSite(t)
	mid, cmd := d.assign("")
	d.changed(cmd, "a")
	d.h = rebootHub(t, d.h, d.mac)
	next := d.carries()
	d.isRound(next, cmd.ThreadID, "第 2 轮")
	d.mac.works(next, "second")
	d.h = rebootHub(t, d.h, d.mac, next.SessionID)
	d.rests()
	d.is(mid, goalUnderWay, 2)
	d.changed(next, "b")
	d.isRound(d.carries(), cmd.ThreadID, "第 3 轮")
}

// The device program went down with a round, and is back without it. Nobody has to look at
// that first: the next round does.
func TestAGoalGoesOnAfterItsDeviceWentDown(t *testing.T) {
	d := goalSite(t)
	mid, cmd := d.assign("")
	d.changed(cmd, "a")
	second := d.carries()
	d.mac.works(second, "cli-"+string(second.SessionID))
	d.mac.drop()
	d.mac.connect()
	setTestNow(d.h, d.h.now().Add(time.Minute))
	if _, err := d.h.ReconcileOrphanSessions(t.Context(), d.mac.id, nil, time.Second); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, 3*time.Second, func() bool { return d.h.AtRest(t.Context(), cmd.ThreadID) }, "the lost round to be settled")
	d.isRound(d.carries(), cmd.ThreadID, "第 3 轮", "上一轮中途断了")
	if r := d.is(mid, goalUnderWay, 3); !r.Rounds[1].Broke {
		t.Fatalf("%+v", r.Rounds)
	}
}

func TestHeStopsItWhileTheAnswerIsRead(t *testing.T) {
	d := goalSite(t)
	ctx := t.Context()
	mid, cmd := d.assign("")
	d.changed(cmd, "a")
	at, resume := make(chan struct{}), make(chan struct{})
	d.mu.Lock()
	d.atJudge, d.resume = at, resume
	d.mu.Unlock()
	done := make(chan struct{})
	go func() { defer close(done); carryOn(ctx, d.h) }()
	select {
	case <-at:
	case <-time.After(3 * time.Second):
		close(resume)
		t.Fatal("nobody reads it")
	}
	if w, err := workOf(ctx, d.h, waitRequest{Kind: "mission", Mission: mid, Early: true}); err != nil || !w.goesOn || w.done {
		t.Errorf("what waits for it is let go between two rounds: %+v %v", w, err)
	}
	_, err := d.h.InterruptThread(ctx, cmd.ThreadID, "owner")
	close(resume)
	<-done
	if err != nil {
		t.Fatal(err)
	}
	d.rests()
	d.is(mid, goalPaused, 1)
}

// Only he takes up what was there before, and what he has put off stays put off.
func TestAnOldGoalStaysAsItIs(t *testing.T) {
	d := goalSite(t)
	mid, cmd := d.assign("", map[string]any{"hold": true})
	if got := receipts(t, d.h, cmd.ThreadID); !strings.Contains(got[len(got)-1], "先不开工") {
		t.Fatal(got)
	}
	d.finish(cmd, "记下了。")
	d.rests()
	if r := pursuitOf(t.Context(), d.h, mid); r.active() {
		t.Fatalf("%+v", r)
	}
	if code := webCall(t, d.h, "POST", "/api/v1/missions/"+string(mid)+"/pursuit", map[string]any{"action": "resume", "thread_id": cmd.ThreadID}, viaDomain).Code; code != 200 {
		t.Fatal(code)
	}
	d.isRound(d.next(), cmd.ThreadID, "1. 甲的结果（还没有证据）")
}

// A goal set anew in the same conversation is that goal reworded, and the command waits for
// the turn that is under way.
func TestHeSetsAnotherGoalInTheConversation(t *testing.T) {
	ctx := t.Context()
	d := goalSite(t)
	mid, cmd := d.assign("")
	tid := cmd.ThreadID
	if res := ownerEntries["域名"](t, d.h, tid, "/goal 改成核对三份"); res.ThreadID != tid {
		t.Fatalf("%+v", res)
	}
	d.mac.noMore(d.seen)
	d.finishes(cmd, "先看了一遍。")
	next := d.next()
	if next.ThreadID != tid || !strings.Contains(next.UserPrompt, "目标：改成核对三份") {
		t.Fatal(next.UserPrompt)
	}
	m, revs, err := d.h.store.GetMission(ctx, mid)
	if last := revs[len(revs)-1]; err != nil || mustThread(t, d.h, tid).MissionID != mid || last.Goal != "改成核对三份" || len(last.Milestones) != 0 || m.Title != "改成核对三份" {
		t.Fatalf("%+v %+v %v", m, last, err)
	}
	d.is(mid, goalUnderWay, 1)
	// Done, and then another one: that is work of its own.
	if err := d.h.store.ChangeMission(ctx, mid, store.MissionChange{Action: "complete", Revision: m.CurrentRevisionNo, Checked: &[]int{}}); err == nil {
		t.Fatal("closed while it runs")
	}
	d.changed(next, "b")
	if err := d.h.store.ChangeMission(ctx, mid, store.MissionChange{Action: "complete", Revision: m.CurrentRevisionNo, Checked: &[]int{}}); err != nil {
		t.Fatal(err)
	}
	d.rests()
	ownerEntries["域名"](t, d.h, tid, "/goal 写周报")
	d.next()
	if now := mustThread(t, d.h, tid).MissionID; now == mid || now == "" {
		t.Fatalf("still %s", now)
	}
}

func TestTheGoalIsShownWithItsConversation(t *testing.T) {
	d := goalSite(t)
	mid, cmd := d.assign("")
	d.proves(cmd, 2)
	d.mac.event(cmd.SessionID, protocol.EventUsageReported, ending(cmd, map[string]any{"input_tokens": 900, "output_tokens": 100}))
	d.changed(cmd, "a")
	d.carries()
	w := webCall(t, d.h, "GET", "/api/v1/threads/"+string(cmd.ThreadID), nil, viaDomain)
	var got struct{ Goal threadGoal }
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.Goal.Mission != mid || got.Goal.Goal != "核对两份报告" || got.Goal.Standards.Count != 1 || got.Goal.Pursuit == nil || got.Goal.Pursuit.Round != 2 || got.Goal.Pursuit.State != goalUnderWay || got.Goal.Pursuit.Tokens != 1000 {
		t.Fatalf("%v %+v", err, got.Goal)
	}
	w = webCall(t, d.h, "GET", "/api/v1/missions/"+string(mid), nil, viaDomain)
	var one struct {
		Pursuit pursuitView
		Mailbox []store.MissionMailboxItem
	}
	if err := json.Unmarshal(w.Body.Bytes(), &one); err != nil || len(one.Pursuit.Rounds) != 1 || one.Pursuit.Rounds[0].Files != 1 || !slices.Equal(one.Pursuit.Rounds[0].Missing, []int{1}) {
		t.Fatalf("%v %+v", err, one.Pursuit)
	}
	if last := one.Mailbox[len(one.Mailbox)-1]; !strings.Contains(last.Instruction, "第 2 轮") || strings.Contains(last.Instruction, "alex_product") {
		t.Fatalf("shows what only the model is told: %q", last.Instruction)
	}
	for _, secret := range []string{"fingerprint", `"word"`, `"tier"`} {
		if strings.Contains(w.Body.String(), secret) {
			t.Errorf("gives away %s", secret)
		}
	}
}
