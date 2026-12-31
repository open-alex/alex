package hub

import (
	"cmp"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// threeInLine has him ask for three things before he goes to bed, each to begin once the
// one before it is done. The second is about to be worked on when this returns.
func threeInLine(t *testing.T) (s *site, second, third domain.ThreadID, mid domain.MissionID, turn *aTurn) {
	t.Helper()
	s = newSite(t)
	second, mid, turn = s.lined("给登录页加验证码", nil, func(tid domain.ThreadID) {
		third = another(t, s.h, "验证码做完再写公告", nil).ThreadID
		s.settle()
		asks(t, s.h, s.running().cmd, map[string]any{"action": "wait", "until": "conversation", "thread_id": tid, "then": "写公告"})
		s.ends(s.running(), "done")
	})
	return s, second, third, mid, turn
}

// Nobody is there when the turn of the second comes and there is no quota for it. It goes on
// by itself once that is back, and the third after it, and he is asked nothing.
func TestWhatWaitedItsTurnGoesOnAfterTheQuota(t *testing.T) {
	s, second, third, mid, turn := threeInLine(t)
	for _, half := range []string{"半截", "大半"} {
		s.edit("title.go", half)
		s.hitsLimit(turn, 10*time.Hour)
		s.onlyWaits(second, half)
		s.ticks(2 * time.Hour)
		s.settle()
		s.onlyWaits(second, "过了两小时")
		s.wants(s.about(third), "等条件", "waiting", "《"+mustThread(t, s.h, second).Title+"》额度用完了")
		if len(s.titles) != 1 {
			t.Fatalf("在等额度，却检查了 %v", s.titles)
		}
		turn = s.quotaBack(second, 10*time.Hour)
		toldAll(t, turn.cmd.UserPrompt, "给登录页加验证码")
	}
	s.edit("title.go", "码")
	s.ends(turn, "done")
	s.isOver(mid, true)
	s.wants(mid, "刚完成", "done", "这一处改动检查通过，已提交到 mac 的 main")
	next := s.running()
	if next == nil || next.cmd.ThreadID != third || !strings.Contains(next.cmd.UserPrompt, "写公告") {
		t.Fatalf("the third has not begun: %+v", next)
	}
	for _, tid := range []domain.ThreadID{second, third} {
		for _, line := range toldIn(t, s.h, tid) {
			if strings.Contains(line, "没做完") || strings.Contains(line, "在这里说一声") {
				t.Errorf("he is told %q", line)
			}
		}
	}
}

// What only answers him is over once that is there.
func TestAQuestionThatWaitedItsTurnGoesOnAfterTheQuota(t *testing.T) {
	s := newSite(t)
	tid, mid, turn := s.lined("核对 README 有没有漏写的命令", map[string]any{"answer_only": true}, nil)
	s.hitsLimit(turn, 10*time.Hour)
	s.onlyWaits(tid, "只要回答的")
	turn = s.quotaBack(tid, 10*time.Hour+time.Minute)
	toldAll(t, turn.cmd.UserPrompt, "核对 README 有没有漏写的命令")
	if turn.cmd.PermissionMode != domain.PermPlan {
		t.Fatalf("只要回答的，接着做时是 %s", turn.cmd.PermissionMode)
	}
	s.ends(turn, "done")
	s.isOver(mid, true)
}

// It is his like anything else that waits for its quota, and so is what comes after it.
func TestWhatHeDoesAboutWhatWaitedItsTurn(t *testing.T) {
	for how, does := range map[string]func(s *site, tid domain.ThreadID){
		"不用了": func(s *site, tid domain.ThreadID) {
			w, _ := s.waiting(tid)
			if r := webCall(s.t, s.h, http.MethodDelete, "/api/v1/threads/"+string(tid)+"/wait/"+w.Turn, nil, viaLocal); r.Code != 200 {
				s.t.Fatalf("%d %s", r.Code, r.Body)
			}
		},
		"停止": func(s *site, tid domain.ThreadID) { mustStop(s.t, s.h, tid, "到点不接着做了") },
	} {
		t.Run(how, func(t *testing.T) {
			s, second, third, mid, turn := threeInLine(t)
			s.edit("title.go", "半截")
			s.hitsLimit(turn, 10*time.Hour)
			does(s, second)
			s.settle()
			s.wants(mid, "等你", "review", "title.go 改了还没有检查和提交")
			s.wants(s.about(third), "等你", "waiting", "没做完")
			s.later(10*time.Hour + time.Minute)
			s.settle()
			if turn := s.running(); turn != nil {
				t.Fatalf("到点还是接着做了：%s", turn.cmd.UserPrompt)
			}
		})
	}
	t.Run("他又说了一句", func(t *testing.T) {
		s, second, third, mid, turn := threeInLine(t)
		s.edit("title.go", "半截")
		s.hitsLimit(turn, 10*time.Hour)
		turn = s.turn(second, "用图形验证码")
		s.hitsLimit(turn, 10*time.Hour)
		s.onlyWaits(second, "又说了一句")
		turn = s.quotaBack(second, 10*time.Hour+time.Minute)
		toldAll(t, turn.cmd.UserPrompt, "给登录页加验证码", "用图形验证码")
		s.edit("title.go", "码")
		s.ends(turn, "done")
		s.isOver(mid, true)
		if next := s.running(); next == nil || next.cmd.ThreadID != third {
			t.Fatalf("the third has not begun: %+v", next)
		}
	})
}

// What he has put off in Feishu is told there: that it waits for the quota, and what came
// of it after that. It has no more room then than it had before.
func TestWhatHePutOffInFeishuGoesOnAfterTheQuota(t *testing.T) {
	h, mac, mock := feishuDesk(t)
	inSettings(t, h, "auto")
	h.StartOutboxWorker(t.Context())
	t.Cleanup(h.StopOutboxWorker)
	d := &quotaDesk{relay: &relay{T: t, h: h, mac: mac}, start: time.Now()}
	d.clocked(h)
	reads := func(words string) {
		t.Helper()
		waitForCondition(t, 5*time.Second, func() bool {
			return slices.ContainsFunc(mock.arrived(), func(c string) bool { return strings.Contains(cardWords(c), words) }) || strings.Contains(mock.under("om_a"), words)
		}, words)
	}
	d.res = tellFeishu(t, h, "om_a", "两分钟后接着整理日志")
	cmd := mac.dispatched(1)
	mac.works(cmd, "cli-1")
	asks(t, h, cmd, map[string]any{"action": "wait", "until": "time", "seconds": 120, "then": "接着整理日志"})
	mac.answers(cmd, "好，两分钟后接着")
	waitForCondition(t, 5*time.Second, func() bool { return h.AtRest(t.Context(), d.res.ThreadID) }, "the turn to end")
	d.later(3 * time.Minute)
	h.tickControls(t.Context())
	for round := range 2 {
		cmd = mac.dispatched(2 + round)
		mac.works(cmd, "cli-1")
		back := time.Duration(round+1) * 2 * time.Hour
		d.hits(cmd, back)
		line := "额度用完了，约 " + d.at(back) + " 恢复，到点自己接着做"
		reads(line)
		d.later(back + time.Minute)
	}
	cmd = mac.dispatched(4)
	toldAll(t, cmd.UserPrompt, "接着整理日志")
	mac.answers(cmd, "日志理好了")
	reads("日志理好了")
}

// A reminder is not waited for once more, he is told of it at once. What may do anything
// it likes does not begin while he is not there to look.
func TestWhatWaitedAndDoesNotGoOnAfterTheQuota(t *testing.T) {
	for name, tc := range map[string]struct {
		wait map[string]any
		tier domain.PermissionMode
		nth  int
	}{
		"提醒":   {map[string]any{"then": "给猫喂药", "answer_only": true}, domain.PermPlan, 2},
		"完全放开": {map[string]any{"then": "接着整理日志"}, domain.PermBypass, 3},
	} {
		t.Run(name, func(t *testing.T) {
			d := newQuotaDesk(t)
			d.begin(nil)
			if tc.tier == domain.PermBypass {
				d.mac.done(d.cmd)
				rests(t, d.h, d.res.ThreadID)
				tell(t, d.h, d.res.ThreadID, "放开了做", picks(domain.PermBypass))
				d.cmd = d.runs(2)
			}
			tc.wait["action"], tc.wait["until"], tc.wait["seconds"] = "wait", "time", 120
			asks(t, d.h, d.cmd, tc.wait)
			d.mac.answers(d.cmd, "好")
			waitForCondition(t, 5*time.Second, func() bool { return d.h.AtRest(t.Context(), d.res.ThreadID) }, "the turn to end")
			d.later(3 * time.Minute)
			d.h.tickControls(t.Context())
			cmd := d.runs(tc.nth)
			if cmd.PermissionMode != tc.tier {
				t.Fatalf("it goes on in %s", cmd.PermissionMode)
			}
			d.hits(cmd, 2*time.Hour)
			if waits := must(limitWaits(t.Context(), d.h)); len(waits) != 0 {
				t.Fatalf("%+v", waits)
			}
			d.later(3 * time.Hour)
			d.mac.noMore(tc.nth)
		})
	}
}

// The second was spoken of while the first was at work in his directory, so it has a copy.
// What Alex was to put back once it is done still goes back then, and the third begins.
func TestWhatWaitedItsTurnInACopyGoesBackAfterTheQuota(t *testing.T) {
	line := func(t *testing.T) (r *copyRig, top, sum SendResult, dir string) {
		t.Helper()
		r = calcRig(t)
		letHimIn(t, r.h)
		del, _ := r.say("看看 del 命令怎么写", nil)
		top, dir = r.inLine(del, "等 del 那条做完，再加 top 命令")
		r.ends(top)
		sum, _ = r.inLine(top, "等 top 那条做完，再加 sum 命令")
		r.ends(sum)
		r.ends(del)
		r.itsTurn(top)
		r.put(dir, "top.go", "package app\n\n// half\n")
		r.atLimit(top)
		time.Sleep(time.Second) // the copy is looked into after that
		r.h.tickControls(t.Context())
		if lanes, it := placed(t, r.h, inThread(top.ThreadID)); !slices.Equal(lanes, []string{"等条件"}) || !strings.Contains(it.Detail, goesOnThen) {
			t.Fatalf("%v %+v", lanes, it)
		}
		return r, top, sum, dir
	}
	t.Run("到点", func(t *testing.T) {
		t.Parallel()
		r, top, sum, dir := line(t)
		if next := r.goesOn(3 * time.Hour); next.CWD != dir || !strings.Contains(next.LedgerBlock, goesBackItself) {
			t.Fatalf("in %s its executor hears %q", next.CWD, next.LedgerBlock)
		}
		r.put(dir, "top.go", "package app\n\nfunc top() {}\n")
		r.ends(top)
		r.comesTo(top, "刚完成", "没有推送（top.go）")
		r.itsTurn(sum)
	})
	t.Run("他又说了一句", func(t *testing.T) { // half of it is his to look at, as after any other turn that broke off
		t.Parallel()
		r, top, _, _ := line(t)
		r.say("top 默认列几个好？", map[string]any{"thread_id": string(top.ThreadID)})
		r.ends(top)
		r.untilWorkspace(top, "top.go")
		if r.holds(r.repo, "top.go") {
			t.Error("half of it is in his directory")
		}
	})
}

// It has a copy for the same reason, but was only asked something. That is over as soon as
// the device has said that nothing is in there, and not when the time for it to say so is up.
func TestAnAnswerInACopyIsOverAtOnce(t *testing.T) {
	r := calcRig(t)
	del, _ := r.say("看看 del 命令怎么写", nil)
	top, _ := r.inLine(del, "等 del 那条做完，看看 top 命令缺什么")
	r.ends(top)
	r.ends(del)
	r.itsTurn(top)
	r.ends(top)
	mid := mustThread(t, r.h, top.ThreadID).MissionID
	waitForCondition(t, copyLooked/2, func() bool { return missionStatus(t, r.h, mid) == domain.MissionCompleted }, "it to be over")
	r.comesTo(top, "刚完成", "已回复")
}

// The turn of the second breaks off before it has changed anything, and he only asks how far
// it is. The answer is not what he had put off, so that is not done, and the third still waits.
func TestAskingAboutWhatBrokeOffInLineDoesNotFinishIt(t *testing.T) {
	for how, breaks := range map[string]func(s *site, turn *aTurn){
		"额度用完": breaksOff["额度用完"],
		"出错":   breaksOff["出错"],
		"设备断开": func(s *site, turn *aTurn) { s.loses(turn) },
	} {
		for _, then := range []string{"继续", "给登录页加验证码", "验证码接着做完"} {
			t.Run(how+"，"+then, func(t *testing.T) {
				t.Parallel()
				s, second, third, mid, turn := threeInLine(t)
				breaks(s, turn)
				waits := func(when string) {
					t.Helper()
					s.settle()
					if turn := s.running(); turn != nil {
						t.Fatalf("%s，开始了：%s", when, turn.cmd.UserPrompt)
					}
					s.isOver(mid, false)
					s.wants(mid, "等你", "review", "「给登录页加验证码」没做完")
					s.wants(s.about(third), "等你", "waiting", "《"+mustThread(t, s.h, second).Title+"》没做完")
				}
				for _, asks := range []string{"验证码做得怎么样了", "日志在哪"} {
					s.ends(s.turn(second, asks), "done")
					waits(asks)
				}
				s.ends(s.turn(second, "验证码接着弄"), "failed") // and that comes to nothing
				s.ends(s.turn(second, "日志在哪"), "done")
				waits("又断了")
				s.later(12 * time.Hour)
				waits("过了半天")
				s.ends(s.turn(second, then), "done")
				s.isOver(mid, true)
				s.wants(mid, "刚完成", "done", "已回复")
				if next := s.running(); next == nil || next.cmd.ThreadID != third {
					t.Fatalf("the third has not begun: %+v", next)
				}
			})
		}
	}
}

// Something else that he has done there is committed, and that does not finish it either. If
// it is the thing itself in other words, everything goes on at once.
func TestWhatIsCommittedAfterItBrokeOffInLine(t *testing.T) {
	const committed = "这一处改动检查通过，已提交到 mac 的 main，没有推送（title.go）。"
	for name, tc := range map[string]struct {
		says, told string
		over       bool
	}{
		"别的":       {says: "标题也改短一点", told: committed + "前面「给登录页加验证码」没做完。想接着做，在原对话里说一声。"},
		"换个说法让它做完": {says: "验证码接着做完", told: committed, over: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, second, third, mid, turn := threeInLine(t)
			s.ends(turn, "failed")
			turn = s.turn(second, tc.says)
			s.edit("title.go", "改了")
			s.ends(turn, "done")
			if told := toldIn(t, s.h, second); len(told) == 0 || told[len(told)-1] != tc.told || !slices.Contains(s.took, "title.go") {
				t.Fatalf("提交了 %v，说的是 %q", s.took, told)
			}
			s.isOver(mid, tc.over)
			if !tc.over {
				if turn = s.running(); turn != nil {
					t.Fatalf("开始了：%s", turn.cmd.UserPrompt)
				}
				s.wants(mid, "等你", "review", "前面「给登录页加验证码」没做完")
				turn = s.turn(second, "继续")
				s.edit("login.go", "验证码")
				s.ends(turn, "done")
				s.isOver(mid, true)
			}
			if next := s.running(); next == nil || next.cmd.ThreadID != third {
				t.Fatalf("the third has not begun: %+v", next)
			}
		})
	}
}

// A turn ends on the very line that a model on that device answers on. Nobody waits for that
// there, or all else that the device has to say would wait as well.
func TestAskingAboutTheHalfInLineDoesNotHoldUpItsDevice(t *testing.T) {
	s, second, third, mid, turn := threeInLine(t)
	s.ends(turn, "failed")
	turn = s.turn(second, "验证码接着做完")
	began := time.Now()
	if s.stops(turn, "done"); time.Since(began) >= smallWait {
		t.Fatalf("the device had to wait for %s", time.Since(began))
	}
	s.settle()
	s.isOver(mid, true)
	if next := s.running(); next == nil || next.cmd.ThreadID != third {
		t.Fatalf("the third has not begun: %+v", next)
	}
}

// He does not want it any more after it broke off, so the third has nothing to wait for. It
// is not told that the second was done, and neither does he read that.
func TestHeDropsWhatBrokeOffInLine(t *testing.T) {
	for how, breaks := range map[string]func(s *site, turn *aTurn){
		"额度用完": breaksOff["额度用完"], "出错": breaksOff["出错"], "设备断开": func(s *site, turn *aTurn) { s.loses(turn) },
	} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			s, second, third, mid, turn := threeInLine(t)
			breaks(s, turn)
			turn = s.turn(second, "算了，验证码不做了")
			if !strings.Contains(turn.cmd.LedgerBlock, "前面「给登录页加验证码」没做完") || !strings.Contains(turn.cmd.LedgerBlock, "的 drop") {
				t.Errorf("the model does not hear what he drops: %q", turn.cmd.LedgerBlock)
			}
			if _, no := calls(t, s.h, turn.cmd, ownerRequestTool, map[string]any{"action": "cancel_wait"}); !strings.Contains(no, "没有还在等的事") {
				t.Errorf("it does not wait any more, and the model hears %q", no)
			}
			if got := asks(t, s.h, turn.cmd, map[string]any{"action": "drop"})["receipt"]; got != "「给登录页加验证码」不做了。" {
				t.Errorf("he reads %q", got)
			}
			s.ends(turn, "done")
			if got := missionStatus(t, s.h, mid); got != domain.MissionArchived {
				t.Fatalf("%s %+v", got, s.control(mid))
			}
			next := s.running()
			if next == nil || next.cmd.ThreadID != third || !strings.Contains(next.cmd.UserPrompt, "本人说那件不做了") {
				t.Fatalf("the third has not begun: %+v", next)
			}
			notes := messagesIn(t, s.h, third)
			if !slices.ContainsFunc(notes, func(m domain.Message) bool {
				return m.Content == "《"+mustThread(t, s.h, second).Title+"》你说不做了，现在开始这一件。"
			}) {
				t.Errorf("he reads %+v", notes)
			}
		})
	}
}

// What it has changed is still there, so that has to be settled first.
func TestHeDropsAHalfInLine(t *testing.T) {
	s, second, third, mid, turn := threeInLine(t)
	s.edit("title.go", "半截")
	s.ends(turn, "failed")
	half := turn
	turn = s.turn(second, "算了，验证码不做了")
	if _, no := calls(t, s.h, turn.cmd, ownerRequestTool, map[string]any{"action": "drop"}); !strings.Contains(no, "title.go") || !strings.Contains(no, "改回去") {
		t.Fatalf("the model hears %q", no)
	}
	s.ends(turn, "done")
	s.undo(half)
	s.settle()
	if next := s.running(); missionStatus(t, s.h, mid) == domain.MissionActive || next == nil || next.cmd.ThreadID != third {
		t.Fatalf("%+v, and the third: %+v", s.control(mid), next)
	}
}

// Its turn had come and he has stopped it himself.
func TestHeStopsWhatWaitedInLineAndDropsIt(t *testing.T) {
	for name, half := range map[string]string{"还没改": "", "改了一半": "半截"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, second, third, mid, turn := threeInLine(t)
			if half != "" {
				s.edit("title.go", half)
			}
			mustStop(t, s.h, second, "")
			s.settle()
			s.ends(turn, "killed")
			first := turn
			turn = s.turn(second, "算了，验证码不做了")
			got, no := calls(t, s.h, turn.cmd, ownerRequestTool, map[string]any{"action": "drop"})
			s.ends(turn, "done")
			if half != "" {
				if !strings.Contains(no, "title.go") || !strings.Contains(no, "改回去") {
					t.Errorf("the model hears %q", no)
				}
				s.undo(first)
				s.settle()
			} else if got["receipt"] != "「给登录页加验证码」不做了。" {
				t.Errorf("he reads %q, and the model %q", got["receipt"], no)
			}
			if got := missionStatus(t, s.h, mid); got != domain.MissionArchived {
				t.Fatalf("%s %+v", got, s.control(mid))
			}
			next := s.running()
			if next == nil || next.cmd.ThreadID != third {
				t.Fatalf("the third has not begun: %+v", next)
			}
			if half == "" && !strings.Contains(next.cmd.UserPrompt, "本人说那件不做了") {
				t.Errorf("the third hears %q", next.cmd.UserPrompt)
			}
		})
	}
}

// He has said so, and it is not put away yet. The one behind it does not take that for done.
func TestWhatHeDropsIsNotTakenForDoneMeanwhile(t *testing.T) {
	s, second, third, _, turn := threeInLine(t)
	breaksOff["出错"](s, turn)
	turn = s.turn(second, "算了，验证码不做了")
	asks(t, s.h, turn.cmd, map[string]any{"action": "drop"})
	put := func(sql string) {
		t.Helper()
		if _, err := s.h.store.Writer().Exec(sql); err != nil {
			t.Fatal(err)
		}
	}
	put(`CREATE TRIGGER not_yet BEFORE UPDATE OF status ON missions WHEN NEW.status='archived' BEGIN SELECT RAISE(ABORT,'not yet'); END`)
	s.ends(turn, "done")
	s.settle()
	if next := s.running(); next != nil {
		t.Fatalf("the third begins with %q", next.cmd.UserPrompt)
	}
	put(`DROP TRIGGER not_yet`)
	s.settle()
	if next := s.running(); next == nil || next.cmd.ThreadID != third || !strings.Contains(next.cmd.UserPrompt, "本人说那件不做了") {
		t.Fatalf("the third: %+v", next)
	}
}

// He does not want it any more before its turn has even come. That ends it as well, and what
// waits for it begins. The one in front of it has nothing to do with that.
func TestHeDropsWhatStillWaitsItsTurn(t *testing.T) {
	s := newSite(t)
	s.checks("")
	first, front := s.asksFor("按钮改大一点")
	inLine := func(after domain.ThreadID, text, then string) domain.ThreadID {
		t.Helper()
		tid := another(t, s.h, text, nil).ThreadID
		s.settle()
		turn := s.running()
		asks(t, s.h, turn.cmd, map[string]any{"action": "wait", "until": "conversation", "thread_id": after, "then": then})
		s.ends(turn, "done")
		return tid
	}
	second := inLine(first, "按钮改完，给登录页加验证码", "给登录页加验证码")
	third := inLine(second, "验证码做完再写公告", "写公告")
	mid := s.about(second)
	turn := s.turn(second, "算了，验证码不做了")
	if got := asks(t, s.h, turn.cmd, map[string]any{"action": "drop"})["receipt"]; got != "这件不做了。" {
		t.Errorf("he reads %q", got)
	}
	s.ends(turn, "done")
	if got := missionStatus(t, s.h, mid); got != domain.MissionArchived {
		t.Fatalf("%s %+v", got, s.control(mid))
	}
	if next := s.running(); next == nil || next.cmd.ThreadID != third || !strings.Contains(next.cmd.UserPrompt, "本人说那件不做了") {
		t.Fatalf("the third has not begun: %+v", next)
	}
	s.isOver(front, false)
}

// He has second thoughts before that is even answered. What comes of it then is not what he
// dropped, so it is his to see, and what waits for it goes on waiting.
func TestHeDropsItAndWantsItAfterAll(t *testing.T) {
	for how, breaks := range map[string]func(s *site, turn *aTurn){"出错": breaksOff["出错"], "额度用完": breaksOff["额度用完"], "只回答": func(s *site, turn *aTurn) { s.ends(turn, "done") }} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			s, second, third, mid, turn := threeInLine(t)
			s.ends(turn, "failed")
			turn = s.turn(second, "算了，验证码不做了")
			asks(t, s.h, turn.cmd, map[string]any{"action": "drop"})
			s.says(second, "等等，还是做吧", nil)
			s.ends(turn, "done")
			if turn = s.running(); turn == nil || turn.cmd.ThreadID != second {
				t.Fatalf("what he said next has not begun: %+v", turn)
			}
			breaks(s, turn)
			s.settle()
			want, begins := domain.MissionActive, false
			if how == "只回答" {
				want, begins = domain.MissionCompleted, true
			}
			if got := missionStatus(t, s.h, mid); got != want {
				t.Errorf("%s %+v", got, s.control(mid))
			}
			if next := s.running(); (next != nil && next.cmd.ThreadID == third) != begins {
				t.Errorf("the third: %+v", next)
			}
		})
	}
}

// The same with what he has put off until a time.
func TestHeDropsWhatWaitsForATime(t *testing.T) {
	s := newSite(t)
	tid, turn := s.takesOn("十分钟后把标题改短")
	asks(t, s.h, turn.cmd, map[string]any{"action": "wait", "until": "time", "seconds": 600, "then": "把标题改短"})
	s.ends(turn, "done")
	mid := s.about(tid)
	turn = s.turn(tid, "算了，别弄了")
	asks(t, s.h, turn.cmd, map[string]any{"action": "drop"})
	s.ends(turn, "done")
	if got := missionStatus(t, s.h, mid); got != domain.MissionArchived {
		t.Errorf("%s %+v", got, s.control(mid))
	}
	s.later(11 * time.Minute)
	s.settle()
	if turn = s.running(); turn != nil {
		t.Errorf("it begins all the same: %+v", turn)
	}
}

// That is done and only his word is missing. What he does not want is something else that he
// has said since.
func TestHeDropsSomethingElseThanWhatIsDone(t *testing.T) {
	s := newSite(t)
	s.checks("passed")
	tid, turn := s.takesOn("十分钟后把标题改短")
	asks(t, s.h, turn.cmd, map[string]any{"action": "wait", "until": "time", "seconds": 600, "then": "把标题改短"})
	s.ends(turn, "done")
	mid := s.about(tid)
	s.later(11 * time.Minute)
	s.settle()
	s.edit("title.go", "短")
	s.ends(s.running(), "done")
	s.settle()
	s.wants(mid, "等你", "confirm", "等你确认是否做完")
	s.ends(s.turn(tid, "顺便看看日志在哪"), "done")
	turn = s.turn(tid, "日志不用看了")
	if _, no := calls(t, s.h, turn.cmd, ownerRequestTool, map[string]any{"action": "drop"}); !strings.Contains(no, "没有还在等的事") {
		t.Errorf("the model hears %q", no)
	}
	s.ends(turn, "done")
	s.wants(mid, "等你", "confirm", "等你确认是否做完")
}

// So it is with what has only been answered. What he stops is something else then, or he has
// had it finished after all.
func TestHeDropsSomethingElseThanWhatIsAnswered(t *testing.T) {
	for name, meanwhile := range map[string]func(s *site, tid domain.ThreadID, first *aTurn){
		"答完又问了别的": func(s *site, tid domain.ThreadID, first *aTurn) {
			s.ends(first, "done")
			s.settle()
			s.ends(s.turn(tid, "顺便看看日志在哪"), "done")
		},
		"停的是后来问的": func(s *site, tid domain.ThreadID, first *aTurn) {
			s.ends(first, "done")
			s.settle()
			turn := s.turn(tid, "顺便看看日志在哪")
			mustStop(s.t, s.h, tid, "")
			s.ends(turn, "killed")
		},
		"停了又让它做完": func(s *site, tid domain.ThreadID, first *aTurn) {
			mustStop(s.t, s.h, tid, "")
			s.ends(first, "killed")
			s.ends(s.turn(tid, "继续"), "done")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newSite(t)
			tid, turn := s.takesOn("十分钟后把本周改动整理成周报发我")
			asks(t, s.h, turn.cmd, map[string]any{"action": "wait", "until": "time", "seconds": 600, "then": "把本周改动整理成周报"})
			s.ends(turn, "done")
			mid := s.about(tid)
			s.later(11 * time.Minute)
			s.settle()
			meanwhile(s, tid, s.running())
			s.settle()
			turn = s.turn(tid, "日志不用看了")
			if got, no := calls(t, s.h, turn.cmd, ownerRequestTool, map[string]any{"action": "drop"}); !strings.Contains(no, "没有还在等的事") {
				t.Errorf("he reads %q, and the model %q", got["receipt"], no)
			}
			s.ends(turn, "done")
			s.settle()
			if got := missionStatus(t, s.h, mid); got == domain.MissionArchived {
				t.Errorf("the report is gone: %s", s.control(mid).Detail)
			}
		})
	}
}

// He has stopped it halfway and then had it committed as it is. That is done, so what he does
// not want is something else, and what comes after it need not wait.
func TestHeDropsSomethingElseThanWhatHeHadCommitted(t *testing.T) {
	s := newSite(t)
	s.checks("passed")
	tid, turn := s.takesOn("十分钟后把标题改短")
	asks(t, s.h, turn.cmd, map[string]any{"action": "wait", "until": "time", "seconds": 600, "then": "把标题改短"})
	s.ends(turn, "done")
	mid := s.about(tid)
	s.later(11 * time.Minute)
	s.settle()
	s.edit("title.go", "短")
	turn = s.running()
	mustStop(t, s.h, tid, "")
	s.settle()
	s.ends(turn, "killed")
	s.settle()
	s.says(tid, "检查并提交", nil)
	s.settle()
	s.wants(mid, "等你", "confirm", "等你确认是否做完")
	turn = s.turn(tid, "日志不用看了")
	if got, no := calls(t, s.h, turn.cmd, ownerRequestTool, map[string]any{"action": "drop"}); !strings.Contains(no, "没有还在等的事") {
		t.Errorf("he reads %q, and the model %q", got["receipt"], no)
	}
	s.ends(turn, "done")
	s.settle()
	_, turn = s.takesOn("标题改完再写公告")
	if got := asks(t, s.h, turn.cmd, map[string]any{"action": "wait", "until": "mission", "mission_id": string(mid), "then": "写公告"})["receipt"].(string); !strings.Contains(got, "已经做完了") {
		t.Errorf("the next one waits: %q", got)
	}
}

// He takes what there is of it as it is, and so it is done, whether he has said something
// else there before or not.
func TestHeTakesTheHalfInLineAsItIs(t *testing.T) {
	for how, breaks := range map[string]func(s *site, turn *aTurn){
		"额度用完": breaksOff["额度用完"], "出错": breaksOff["出错"], "设备断开": func(s *site, turn *aTurn) { s.loses(turn) },
	} {
		for _, before := range []string{"", "日志在哪"} {
			t.Run(how+"，"+cmp.Or(before, "直接说"), func(t *testing.T) {
				t.Parallel()
				s, second, third, mid, turn := threeInLine(t)
				s.edit("title.go", "半截")
				breaks(s, turn)
				if before != "" {
					s.ends(s.turn(second, before), "done")
				}
				s.settle()
				if turn = s.running(); turn != nil || len(s.took) != 1 {
					t.Fatalf("提交了 %v，在做 %+v", s.took, turn)
				}
				s.says(second, "检查并提交", nil)
				s.settle()
				s.isOver(mid, true)
				s.wants(mid, "刚完成", "done", "已提交到 mac 的 main")
				if next := s.running(); next == nil || next.cmd.ThreadID != third {
					t.Fatalf("the third has not begun: %+v", next)
				}
			})
		}
	}
}

// The device had come back without that turn, and is away again when he says so. That is kept
// for when it is there, and settles as much then.
func TestHeTakesTheHalfWhileItsDeviceIsAway(t *testing.T) {
	s, second, third, mid, turn := threeInLine(t)
	s.edit("title.go", "半截")
	s.loses(turn)
	s.drop()
	if res, _ := s.says(second, "检查并提交", nil); !strings.Contains(res.StatusText, "等它回来就检查，通过就提交") {
		t.Errorf("he reads %q", res.StatusText)
	}
	s.isOver(mid, false)
	s.later(time.Hour)
	s.back()
	s.settle()
	s.isOver(mid, true)
	if next := s.running(); next == nil || next.cmd.ThreadID != third {
		t.Fatalf("the third has not begun: %+v", next)
	}
}

// With a goal of his the word that it is done is his, but what is to begin after it does not
// wait for that. It does wait until what he had put off is done.
func TestWhatBrokeOffInLineUnderAGoalOfHis(t *testing.T) {
	s := newSite(t)
	tid, mid, turn := s.lined("给登录页加验证码", map[string]any{"goal": "登录改版上线"}, nil)
	s.ends(turn, "failed")
	for _, tc := range []struct {
		says, edit string
		ready      bool
	}{{says: "日志在哪"}, {says: "标题也改短一点", edit: "短"}, {says: "日志有多大"}, {says: "验证码接着做完", ready: true}} {
		turn = s.turn(tid, tc.says)
		if tc.edit != "" {
			s.edit("title.go", tc.edit)
		}
		s.ends(turn, "done")
		if got := s.h.checkWork(t.Context(), waitRequest{Kind: "mission", Mission: mid, Early: true}); got.ready != tc.ready {
			t.Fatalf("「%s」以后，后面的能不能开始：%+v %+v", tc.says, got, s.control(mid))
		}
		s.isOver(mid, false)
	}
}

// He has said on the page meanwhile what he wants instead. The old words alone would have it
// do what he does not want any more.
func TestAGoalThatHeChangesWhileItWaitsForTheQuota(t *testing.T) {
	s := newSite(t)
	tid, mid, turn := s.goal("登录页你盯到上线", "登录页上线")
	s.edit("login.go", "半截")
	s.hitsLimit(turn, 10*time.Hour)
	if turn = s.quotaBack(tid, 10*time.Hour+time.Minute); strings.Contains(turn.cmd.UserPrompt, "目标") {
		t.Fatalf("他什么都没改，说的是 %s", turn.cmd.UserPrompt)
	}
	s.hitsLimit(turn, 10*time.Hour)
	s.revises(mid, "登录页和注册页一起上线")
	turn = s.quotaBack(tid, 10*time.Hour+time.Minute)
	toldAll(t, turn.cmd.UserPrompt, "登录页你盯到上线", "后来把目标改成了「登录页和注册页一起上线」")
}
