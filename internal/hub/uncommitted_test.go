package hub

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// underCheck is a goal with one file changed, which is being checked.
func underCheck(s *site) (domain.ThreadID, domain.MissionID) {
	s.t.Helper()
	tid, mid, turn := s.goal("登录页你盯到上线", "登录页上线")
	s.edit("login.go", "2")
	s.ends(turn, "done")
	s.wants(mid, "正在做", "checking", "正在独立检查")
	return tid, mid
}

func (s *site) wants(mid domain.MissionID, lane, phase, text string) ProgressItem {
	s.t.Helper()
	l, p, d, it := s.shows(mid)
	if l != lane || p != phase || !strings.Contains(d, text) {
		s.t.Fatalf("显示 %s · %s · %s，应当是 %s · %s · %s", l, p, d, lane, phase, text)
	}
	return it
}

// passes has the check pass and the change committed, and nothing left over.
func (s *site) passes(mid domain.MissionID) {
	s.t.Helper()
	s.checks("passed")
	s.settle()
	if left := s.left(); len(left) > 0 {
		s.t.Fatalf("检查通过了，%v 还没提交", left)
	}
	s.checks("")
	s.wants(mid, "等你", "confirm", "检查通过，已提交")
}

func (s *site) refuses(mid domain.MissionID, want string) {
	s.t.Helper()
	if code, body := s.confirms(mid, ""); code != 409 || !strings.Contains(body, want) {
		s.t.Fatalf("确认做完 → %d %s，应当是 409 %s", code, body, want)
	}
}

func (s *site) turn(tid domain.ThreadID, text string) *aTurn {
	s.t.Helper()
	_, turn := s.says(tid, text, map[string]any{"permission_mode": "default"})
	if turn == nil || !strings.Contains(turn.cmd.UserPrompt, text) {
		s.t.Fatalf("「%s」没有交给模型：%+v", text, turn)
	}
	return turn
}

func (s *site) goesOn(tid domain.ThreadID, mid domain.MissionID) {
	s.t.Helper()
	turn := s.turn(tid, "接着做")
	s.edit("title.go", "短")
	s.ends(turn, "done")
	s.wants(mid, "正在做", "checking", "正在独立检查")
	s.passes(mid)
}

// inDoubt is what happens after a turn that nobody saw from start to end. Whatever
// the next one does, these files are committed only once the owner has said so.
func (s *site) inDoubt(tid domain.ThreadID, mid domain.MissionID, files string) {
	s.t.Helper()
	asked := "分不清 " + files + " 是谁改的，先不检查也不提交"
	s.wants(mid, "等你", "review", asked)
	turn := s.turn(tid, "接着做")
	s.edit("new.go", "1")
	s.checks("passed")
	s.ends(turn, "done")
	s.wants(mid, "等你", "review", asked)
	if told := toldIn(s.t, s.h, tid); len(s.took) > 0 || len(told) == 0 || !strings.Contains(told[len(told)-1], asked) {
		s.t.Fatalf("提交了 %v，说的是 %q", s.took, told)
	}
	s.says(tid, "检查并提交", nil)
	if left := s.left(); len(without(left, []string{"notes.md"})) > 0 {
		s.t.Fatalf("%v 还没提交", left)
	}
}

var brokenOff = map[string]string{"停下": "killed", "失败": "failed"}

// A question while a change is being checked says nothing about the change, not
// even if its turn is stopped or fails.
func TestACheckOutlastsAQuestionThatBreaksOff(t *testing.T) {
	for name, how := range brokenOff {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newSite(t)
			tid, mid := underCheck(s)
			turn := s.turn(tid, "顺便看下日志")
			if how == "killed" {
				mustStop(t, s.h, tid, "之前的改动还在检查，要停的话再停一次")
			}
			s.ends(turn, how)
			if lane, phase, detail, _ := s.shows(mid); !underWayOnPage(lane, phase, detail) {
				t.Fatalf("检查不见了：%s · %s · %s", lane, phase, detail)
			}
			s.refuses(mid, "正在检查")
			s.checks("passed")
			s.settle()
			want := 1
			if how == "failed" { // so the only executor rests, and cannot be asked what he meant by it
				if u := s.control(mid).Uncommitted; u.Hold != store.HoldKept || u.Why != lostWhy {
					t.Fatalf("留着的原因是 %s %q", u.Hold, u.Why)
				}
				s.says(tid, "检查并提交", nil)
				s.settle()
				want++
			}
			if left := s.left(); len(left) > 0 {
				t.Fatalf("%v 还没提交", left)
			}
			if told := toldIn(t, s.h, tid); len(told) != want || !strings.Contains(told[want-1], "检查通过，已提交") {
				t.Fatalf("说了 %q", told)
			}
		})
	}
}

// A turn can end without a word of what it changed. The device is asked until it
// can say, and the goal is not called done over that by accident.
func TestAChangeNobodyToldOfIsAskedAbout(t *testing.T) {
	s := newSite(t)
	tid, mid, turn := s.goal("登录页你盯到上线", "登录页上线")
	s.edit("login.go", "2")
	s.mute, s.stuck = true, true
	s.ends(turn, "killed")
	for range 3 {
		s.settle()
		s.refuses(mid, "还不知道它改了哪些文件")
	}
	s.clears()
	s.inDoubt(tid, mid, "login.go")
}

// Nor is one of two such turns forgotten over the other.
func TestTwoTurnsThatNobodyToldOf(t *testing.T) {
	s := newSite(t)
	_, mid, turn := s.goal("登录页你盯到上线", "登录页上线")
	s.ends(turn, "done")
	other := another(t, s.h, "登录页还差什么", nil).ThreadID
	s.settle()
	s.ends(s.running(), "done")
	if code, body := s.onPage(mid, "threads", map[string]any{"thread_id": other}); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	s.stuck = true
	for _, change := range []struct {
		tid  domain.ThreadID
		file string
	}{{turn.cmd.ThreadID, "login.go"}, {other, "title.go"}} {
		turn := s.turn(change.tid, "改一下")
		s.edit(change.file, "2")
		s.mute = true
		s.ends(turn, "failed")
	}
	s.refuses(mid, "还不知道它改了哪些文件")
	s.clears()
	s.refuses(mid, "login.go、title.go")
}

// A device that starts again in the middle of a turn comes back without it, and
// never says how it ended. What it had changed by then is still there.
func TestATurnTheDeviceLost(t *testing.T) {
	for name, before := range map[string]func(s *site, tid domain.ThreadID, turn *aTurn) *aTurn{
		"第一轮": func(_ *site, _ domain.ThreadID, turn *aTurn) *aTurn { return turn },
		"失败以后接着做的一轮": func(s *site, tid domain.ThreadID, turn *aTurn) *aTurn {
			s.edit("login.go", "2")
			s.ends(turn, "failed")
			return s.turn(tid, "接着做")
		},
		"返修的一轮": func(s *site, _ domain.ThreadID, turn *aTurn) *aTurn {
			s.edit("login.go", "2")
			s.ends(turn, "done")
			s.checks("failed")
			s.settle()
			s.checks("")
			return s.running()
		},
	} {
		for _, then := range []string{"接着做", "算做完"} {
			t.Run(name+"/"+then, func(t *testing.T) {
				t.Parallel()
				s := newSite(t)
				tid, mid, turn := s.goal("登录页你盯到上线", "登录页上线")
				turn = before(s, tid, turn)
				s.edit("title.go", "2")
				s.loses(turn)
				if _, _, detail, _ := s.shows(mid); !strings.Contains(detail, "title.go") {
					t.Errorf("没有说它改了 title.go：%s", detail)
				}
				s.refuses(mid, "title.go")
				if then == "接着做" {
					s.edit("notes.md", "本人写的") // after Alex has looked, so it is known to be his
					s.inDoubt(tid, mid, "title.go")
				} else if code, body := s.confirms(mid, s.control(mid).Generation); code != 200 {
					t.Errorf("再确认一次 → %d %s", code, body)
				}
			})
		}
	}
}

// He has it finished, and there was nothing left to change. The question is still open, so he
// hears it once more. It does not follow everything that he says from then on.
func TestALostTurnIsAskedAboutAgainWhenItNeedsNoMore(t *testing.T) {
	s := newSite(t)
	tid, turn := s.takesOn(twoColumns)
	s.edit("login.go", "两列")
	s.loses(turn)
	s.checks("passed")
	const asked = "分不清 login.go 是谁改的，先不检查也不提交。要一起提交，回「检查并提交」"
	for i, want := range []int{2, 2} {
		s.ends(s.turn(tid, []string{"接着把两列做完", "日志在哪"}[i]), "done")
		if told := toldIn(t, s.h, tid); len(told) != want || !strings.Contains(told[want-1], asked) || len(s.took) != 0 {
			t.Fatalf("提交了 %v，说的是 %q", s.took, told)
		}
	}
	turn = s.turn(tid, "标题也改短一点")
	s.edit("title.go", "短")
	s.ends(turn, "done")
	s.ends(s.turn(tid, "好了吗"), "done")
	if told := toldIn(t, s.h, tid); len(told) != 4 {
		t.Fatalf("说的是 %q", told)
	}
	s.says(tid, "检查并提交", nil)
	if left := s.left(); len(left) > 0 {
		t.Fatalf("还剩 %v", left)
	}
}

// What he has written himself is still his, whatever is done next, so he is asked that once.
func TestHisOwnIsNotAskedAboutAgain(t *testing.T) {
	s := newSite(t)
	s.edit("login.go", "本人写的")
	tid, turn := s.takesOn(twoColumns)
	s.edit("login.go", "两列")
	s.ends(turn, "done")
	s.ends(s.turn(tid, "接着把两列做完"), "done")
	if told := toldIn(t, s.h, tid); len(told) != 1 || !strings.Contains(told[0], "动手之前，login.go 里就有没提交的改动。") {
		t.Fatalf("说的是 %q", told)
	}
}

// If it had changed nothing, everything goes on as it was.
func TestAQuestionTheDeviceLost(t *testing.T) {
	s := newSite(t)
	tid, mid := underCheck(s)
	s.loses(s.turn(tid, "做到哪了"))
	s.wants(mid, "正在做", "checking", "正在独立检查")
	s.checks("failed")
	s.settle()
	s.checks("")
	s.loses(s.running())
	_, turn := s.says(tid, "做到哪了", map[string]any{"permission_mode": "plan"})
	s.ends(turn, "done")
	s.wants(mid, "等你", "review", "独立检查尚未通过")
	s.goesOn(tid, mid)
	s.loses(s.turn(tid, "做到哪了"))
	if it := s.wants(mid, "等你", "confirm", "检查通过，已提交"); strings.Contains(it.Detail, "没能从头看到尾") {
		t.Fatalf("那一轮什么都没留下，却说 %q", it.Detail)
	}
}

// A turn that may only read is not even asked about. The goal is back where it was
// right away, and does not look as if something still ran.
func TestAReadOnlyQuestionTheDeviceLost(t *testing.T) {
	for name, st := range map[string]struct{ end, verdict, text string }{
		"没做完":  {"failed", "", "login.go 改了还没有检查和提交"},
		"没法检查": {"done", "review", "独立检查尚未通过"},
		"正在检查": {"done", "", "正在独立检查"},
		"等确认":  {"done", "passed", "检查通过，已提交"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newSite(t)
			tid, mid, turn := s.goal("登录页你盯到上线", "登录页上线")
			s.edit("login.go", "2")
			s.checks(st.verdict)
			s.ends(turn, st.end)
			s.checks("")
			before := s.control(mid)
			_, turn = s.says(tid, "做到哪了", map[string]any{"permission_mode": "plan"})
			s.loses(turn)
			if c := s.control(mid); c.Phase != before.Phase || c.Asked != before.Asked || c.Detail != before.Detail {
				t.Errorf("停在 %s（%s），之前是 %s（%s）", c.Phase, c.Detail, before.Phase, before.Detail)
			}
			if _, _, detail, _ := s.shows(mid); !strings.Contains(detail, st.text) {
				t.Errorf("显示的是 %s", detail)
			}
			s.goesOn(tid, mid)
		})
	}
}

// Nor does it get in the way of what he says next. "Check and commit" is followed by a
// check, wherever the goal was when that turn was lost.
func TestCheckAndCommitAfterALostTurn(t *testing.T) {
	for name, get := range map[string]func(s *site, tid domain.ThreadID){
		"没通过": func(s *site, _ domain.ThreadID) {
			for range 3 {
				s.checks("failed")
				s.settle()
				if turn := s.running(); turn != nil {
					s.edit("login.go", s.time().String())
					s.ends(turn, "done")
				}
			}
		},
		"没法检查":  func(s *site, _ domain.ThreadID) { s.checks("review"); s.settle() },
		"停下了检查": func(s *site, tid domain.ThreadID) { pressStop(s.t, s.h, tid) },
		"正在检查":  func(*site, domain.ThreadID) {},
	} {
		for _, mode := range []string{"plan", "default"} {
			t.Run(name+"/"+mode, func(t *testing.T) {
				t.Parallel()
				s := newSite(t)
				tid, mid := underCheck(s)
				get(s, tid)
				s.checks("")
				_, turn := s.says(tid, "做到哪了", map[string]any{"permission_mode": mode})
				s.loses(turn)
				// Nothing is committed from a conversation that he has only read.
				res, turn := s.says(tid, "检查并提交", map[string]any{"permission_mode": "default"})
				if turn != nil { // it is being checked already, and the model may say so
					s.ends(turn, "done")
				} else if !strings.Contains(res.StatusText, "好，检查通过就提交。") {
					t.Fatalf("回答是 %q", res.StatusText)
				}
				s.wants(mid, "正在做", "checking", "正在独立检查")
				s.passes(mid)
			})
		}
	}
}

// A repair that waits for the owner's answer is off once he changes the goal. It
// never ran, so nothing may look as if it did.
func TestAChangedGoalCallsOffAWaitingRepair(t *testing.T) {
	s := newSite(t)
	tid, mid := underCheck(s)
	s.later(2 * time.Hour)
	s.settle()
	s.checks("failed")
	s.settle()
	s.checks("")
	s.wants(mid, "等你", "repairing", "没有新进展")
	s.revises(mid, "登录页上线，含找回密码")
	s.settle()
	s.wants(mid, "等你", "review", "独立检查尚未通过")
	s.goesOn(tid, mid)
}

// It is the same in a conversation without a goal. What the owner writes before Alex
// has looked, or while it cannot, is not committed without a word from him.
func TestATurnOfNoGoalThatNobodySawEnd(t *testing.T) {
	for name, breaks := range map[string]func(s *site, turn *aTurn){
		"设备重启": func(s *site, turn *aTurn) { s.loses(turn) },
		"设备重启，看之前本人写了别的": func(s *site, turn *aTurn) {
			s.stuck = true
			s.loses(turn)
			s.edit("notes.md", "本人写到一半")
			s.clears()
		},
		"看不清时本人写了别的": func(s *site, turn *aTurn) {
			s.dark = "Permission denied"
			s.ends(turn, "done")
			s.ticks(2 * time.Minute)
			if told := toldIn(s.t, s.h, turn.cmd.ThreadID); len(told) != 1 || !strings.Contains(told[0], "看不清项目目录里有哪些改动，原因是「Permission denied」") {
				s.t.Errorf("说的是 %q", told)
			}
			s.edit("notes.md", "本人写到一半")
			s.clears()
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newSite(t)
			tid := another(t, s.h, "把标题改短", nil).ThreadID
			s.settle()
			s.edit("title.go", "2")
			breaks(s, s.running())
			files := strings.Join(s.left(), "、")
			if !strings.Contains(name, "写了别的") {
				s.edit("notes.md", "本人事后写的")
			}
			mid := mustThread(t, s.h, tid).MissionID
			s.wants(mid, "等你", "review", "分不清 "+files+" 是谁改的，先不检查也不提交")
			turn := s.turn(tid, "接着做")
			s.edit("login.go", "3")
			s.checks("passed")
			s.ends(turn, "done")
			s.wants(mid, "等你", "review", "分不清 "+files+" 是谁改的")
			if len(s.took) > 0 {
				t.Fatalf("没问就提交了 %v", s.took)
			}
		})
	}
}

// If it left nothing behind, that is all there is to say. The sentence still has no
// answer, so the page goes on showing it.
func TestAQuestionOfNoGoalThatTheDeviceLost(t *testing.T) {
	s := newSite(t)
	tid := another(t, s.h, "登录页还差什么", nil).ThreadID
	s.settle()
	s.loses(s.running())
	if told := toldIn(t, s.h, tid); len(told) != 1 || !strings.Contains(told[0], "看过了，这一轮没有留下没提交的改动") {
		t.Fatalf("说的是 %q", told)
	}
	if open, err := s.h.store.Controls(t.Context()); err != nil || len(open) > 0 {
		t.Fatalf("还开着：%+v %v", open, err)
	}
	if lanes, it := placed(t, s.h, inThread(tid)); !slices.Equal(lanes, []string{"已中断"}) || it.Mission != "" {
		t.Fatalf("这句话没有答复，页面上在 %v：%+v", lanes, it)
	}
	s.ends(s.turn(tid, "继续"), "done")
	if lanes, _ := placed(t, s.h, inThread(tid)); !slices.Equal(lanes, []string{"刚完成"}) {
		t.Fatalf("答复了，页面上在 %v", lanes)
	}
}

// Such a turn is over for a small thing as well, which ends with its files
// although nobody ever learns how the turn did.
func TestASmallThingEndsAfterALostTurn(t *testing.T) {
	for name, then := range map[string]struct {
		does func(s *site)
		want domain.MissionStatus
	}{
		"本人改回去了":  {func(s *site) { s.edit("title.go", "1") }, domain.MissionArchived},
		"本人自己提交了": {func(s *site) { s.commitsItself() }, domain.MissionCompleted},
		"检查通过了":   {func(s *site) { s.checks("passed") }, domain.MissionCompleted},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newSite(t)
			tid := another(t, s.h, "把标题改短", nil).ThreadID
			s.settle()
			turn := s.running()
			s.edit("title.go", "2")
			s.ends(turn, "done")
			mid := mustThread(t, s.h, tid).MissionID
			s.wants(mid, "正在做", "checking", "正在独立检查")
			s.loses(s.turn(tid, "做到哪了"))
			then.does(s)
			s.settle()
			if got := missionStatus(t, s.h, mid); got != then.want {
				t.Fatalf("还是 %s，应当是 %s：%+v", got, then.want, s.control(mid))
			}
		})
	}
}

// It is not over with its files if it was to do more than that.
func TestASmallThingWithStepsLeft(t *testing.T) {
	s := newSite(t)
	tid := another(t, s.h, "把标题改短", nil).ThreadID
	s.settle()
	turn := s.running()
	s.edit("title.go", "2")
	s.checks("review")
	s.ends(turn, "done")
	mid := mustThread(t, s.h, tid).MissionID
	if _, err := s.h.store.CreateTask(t.Context(), domain.Task{MissionID: mid, Title: "副标题也改"}); err != nil {
		t.Fatal(err)
	}
	s.edit("title.go", "1")
	s.later(time.Minute)
	s.settle()
	s.wants(mid, "待开始", "idle", "改动已经回到原样，没有要提交的了。还有 1 个子任务未完成")
	c := s.control(mid) // and not if the step was added while it was about to end
	c.Gone = &store.Fate{How: "restored"}
	if _, err := s.h.store.ChangeControl(t.Context(), mid, store.ControlChange{State: c, Now: s.time()}); err != nil {
		t.Fatal(err)
	}
	s.settle()
	s.wants(mid, "待开始", "idle", "还有 1 个子任务未完成")
}

// Nor as long as a turn is left that nobody has told of.
func TestASmallThingWaitsForEveryTurn(t *testing.T) {
	s := newSite(t)
	tid := another(t, s.h, "把标题改短", nil).ThreadID
	s.settle()
	turn := s.running()
	s.edit("title.go", "2")
	s.ends(turn, "failed")
	mid := mustThread(t, s.h, tid).MissionID
	other := another(t, s.h, "登录页还差什么", nil).ThreadID
	s.settle()
	s.ends(s.running(), "done")
	if code, body := s.onPage(mid, "threads", map[string]any{"thread_id": other}); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	s.stuck = true
	for _, in := range []domain.ThreadID{tid, other} {
		turn = s.turn(in, "接着做")
		if in == other {
			s.edit("login.go", "2")
		}
		s.mute = true
		s.ends(turn, "failed")
	}
	s.edit("title.go", "1")
	s.clears()
	s.wants(mid, "等你", "failed", "还有 1 个文件改了没提交：login.go")
}

// A step that he sent himself and that got lost is his to check before.
func TestASmallThingWaitsForTheOwnersStep(t *testing.T) {
	s := newSite(t)
	tid := another(t, s.h, "把标题改短", nil).ThreadID
	s.settle()
	turn := s.running()
	s.edit("title.go", "2")
	s.ends(turn, "failed")
	mid := mustThread(t, s.h, tid).MissionID
	if code, body := s.onPage(mid, "instruct", map[string]any{"instruction": "副标题也改", "thread_id": tid}); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	s.settle()
	s.loses(s.running())
	s.edit("title.go", "1")
	s.later(time.Minute)
	s.settle()
	s.wants(mid, "已中断", "outcome_unknown", "设备执行结果未确认")
	items, err := s.h.store.ListMissionMailbox(t.Context(), mid)
	if err != nil || len(items) != 1 {
		t.Fatalf("%v %+v", err, items)
	}
	if err = s.h.reviewRun(t.Context(), mid, items[0].ID); err != nil {
		t.Fatal(err)
	}
	s.settle()
	if got := missionStatus(t, s.h, mid); got != domain.MissionArchived {
		t.Fatalf("还是 %s：%+v", got, s.control(mid))
	}
}

// What is changed right after something was put back is another change.
func TestAChangeRightAfterOneWasPutBack(t *testing.T) {
	s := newSite(t)
	tid := another(t, s.h, "把标题改短", nil).ThreadID
	s.settle()
	turn := s.running()
	s.edit("title.go", "2")
	s.ends(turn, "failed")
	mid := mustThread(t, s.h, tid).MissionID
	turn = s.turn(tid, "改回去")
	s.says(tid, "登录页的字改大一点", nil)
	s.edit("title.go", "1")
	s.ends(turn, "done")
	turn = s.running()
	s.edit("login.go", "2")
	s.ends(turn, "done")
	s.wants(mid, "正在做", "checking", "正在独立检查")
	s.checks("passed")
	s.settle()
	if left := s.left(); len(left) > 0 || missionStatus(t, s.h, mid) != domain.MissionCompleted {
		t.Fatalf("没提交的 %v，%s", left, missionStatus(t, s.h, mid))
	}
}

// What a goal has changed and not committed is its own when it goes on, however
// its last turn ended.
func TestAGoalGoesOnWithItsOwnFiles(t *testing.T) {
	for name, how := range brokenOff {
		for _, next := range []string{"接着做", "检查并提交", "在页面上检查并提交"} {
			t.Run(name+"/"+next, func(t *testing.T) {
				t.Parallel()
				s := newSite(t)
				tid, mid, turn := s.goal("登录页你盯到上线", "登录页上线")
				s.edit("login.go", "2")
				if how == "killed" {
					mustStop(t, s.h, tid, "正在停止")
				}
				s.ends(turn, how)
				if _, _, detail, _ := s.shows(mid); !strings.Contains(detail, "login.go") {
					t.Fatalf("没有说改了哪个文件：%s", detail)
				}
				s.ends(s.turn(tid, "刚才的改动检查得怎么样了"), "done")
				s.wants(mid, "等你", "review", "login.go 改了还没有检查和提交")
				switch next {
				case "接着做":
					s.goesOn(tid, mid)
					return
				case "检查并提交":
					if res, turn := s.says(tid, next, nil); turn != nil || !strings.Contains(res.StatusText, "好，检查通过就提交。") {
						t.Fatalf("%+v %+v", res, turn)
					}
				default:
					if code, body := s.replies(mid, "检查并提交"); code != 200 || !strings.Contains(body, "好，检查通过就提交。") {
						t.Fatalf("%d %s", code, body)
					}
					s.settle()
				}
				s.wants(mid, "正在做", "checking", "正在独立检查")
				s.passes(mid)
			})
		}
	}
}

// What else lies in the checkout is not this goal's business. It is not committed,
// and it is in nobody's way.
func TestFilesOfOthersStayAsTheyAre(t *testing.T) {
	t.Run("本人写到一半的", func(t *testing.T) {
		s := newSite(t)
		s.edit("notes.md", "本人写到一半")
		tid, mid, turn := s.goal("登录页你盯到上线", "登录页上线")
		s.edit("login.go", "2")
		s.ends(turn, "done")
		s.wants(mid, "正在做", "checking", "正在独立检查")
		s.edit("title.go", "本人这时也在改别的")
		s.checks("passed")
		s.settle()
		if left := s.left(); !slices.Equal(left, []string{"notes.md", "title.go"}) {
			t.Fatalf("没提交的 %v", left)
		}
		it := s.wants(mid, "等你", "confirm", "检查通过，已提交到 mac 的 main，没有推送（login.go）")
		if told := toldIn(t, s.h, tid); len(it.Files) > 0 || !strings.Contains(told[len(told)-1], "没有推送（login.go）") {
			t.Fatalf("%v %q", it.Files, told)
		}
	})
	t.Run("另一件事留下的", func(t *testing.T) {
		s := newSite(t)
		tid, mid := underCheck(s)
		s.checks("review")
		s.settle()
		s.wants(mid, "等你", "review", "请核对")
		_, second, turn := s.goal("把标题改短，盯到做完", "标题改短")
		s.edit("title.go", "短")
		s.checks("passed")
		s.ends(turn, "done")
		s.settle()
		s.wants(second, "等你", "confirm", "没有推送（title.go）")
		if left := s.left(); !slices.Equal(left, []string{"login.go"}) {
			t.Fatalf("没提交的 %v", left)
		}
		s.says(tid, "检查并提交", nil)
		s.settle()
		s.wants(mid, "等你", "confirm", "没有推送（login.go）")
	})
}

// A file that was changed before by somebody else, or that the check cannot do
// without, is committed only if the owner says so. He is told which one it is, and
// the model is not sent to repair what it cannot.
func TestFilesOfOthersGoAlongOnlyWithTheOwnersWord(t *testing.T) {
	before := map[string]func(*site) (domain.ThreadID, domain.MissionID, string){
		"同一个文件": func(s *site) (domain.ThreadID, domain.MissionID, string) {
			tid, mid, turn := s.goal("登录页你盯到上线", "登录页上线")
			s.edit("notes.md", "接着本人的往下写")
			s.ends(turn, "done")
			return tid, mid, "动手之前，notes.md 里就有没提交的改动。"
		},
		"检查要用到": func(s *site) (domain.ThreadID, domain.MissionID, string) {
			s.needs = "notes.md"
			tid, mid, turn := s.goal("登录页你盯到上线", "登录页上线")
			s.edit("login.go", "2")
			s.ends(turn, "done")
			return tid, mid, "只检查这件事改的文件没通过，和目录里另外这些没提交的文件一起就能通过：notes.md。"
		},
	}
	for name, get := range before {
		for _, way := range []string{"一起提交", "自己提交", "先问一句"} {
			t.Run(name+"/"+way, func(t *testing.T) {
				t.Parallel()
				s := newSite(t)
				s.edit("notes.md", "本人写到一半")
				s.checks("passed")
				tid, mid, why := get(s)
				s.settle()
				jobs, turns := len(s.jobs), len(s.turns)
				for range 3 {
					s.wants(mid, "等你", "review", why)
					if way == "先问一句" {
						s.ends(s.turn(tid, "这个文件是谁改的"), "done")
						turns++
					}
					s.later(2 * time.Hour)
					s.settle()
					s.restart()
					s.settle()
				}
				if len(s.jobs) != jobs || len(s.turns) != turns || !slices.Contains(s.left(), "notes.md") {
					t.Fatalf("本人没说就检查了，或者又派了返修：%+v，派了 %d 次，没提交的 %v", s.jobs, len(s.turns), s.left())
				}
				if way == "自己提交" {
					s.commitsItself()
					s.settle()
					s.wants(mid, "待开始", "idle", "改动已经提交，不是 Alex 提交的")
					return
				}
				s.says(tid, "检查并提交", nil)
				s.passes(mid)
			})
		}
	}
}

// The commit does not wait for the next round once the check has passed, though the
// device first says that it has begun.
func TestTheCommitFollowsTheCheckAtOnce(t *testing.T) {
	s := newSite(t)
	_, mid := underCheck(s)
	s.checks("passed")
	s.mu.Lock()
	s.busy = 3
	s.mu.Unlock()
	s.h.tickControls(t.Context())
	s.wants(mid, "等你", "confirm", "检查通过，已提交到 mac 的 main")
}

// A file is gone after a turn, and the owner is asked whether that is to be committed.
// Once it is there again, by whoever that was, there is nothing left to ask him.
func TestADeletionThatIsNoneAnyMore(t *testing.T) {
	const asked = "删掉了 title.go。要一起提交，回「检查并提交」"
	gone := func(t *testing.T) (*site, domain.ThreadID, domain.MissionID) {
		t.Parallel()
		s := newSite(t)
		s.checks("passed")
		tid, mid, turn := s.goal("登录页你盯到上线", "登录页上线")
		s.edit("login.go", "2")
		s.edit("title.go", "")
		s.ends(turn, "done")
		s.wants(mid, "等你", "review", "删掉了 title.go。")
		if told := toldIn(t, s.h, tid); len(told) != 1 || !strings.Contains(told[0], asked) {
			t.Fatalf("说了 %q", told)
		}
		return s, tid, mid
	}
	t.Run("写了新的", func(t *testing.T) {
		s, tid, mid := gone(t)
		turn := s.turn(tid, "标题那个文件重新写一个")
		s.edit("title.go", "新写的")
		s.ends(turn, "done")
		s.wants(mid, "等你", "confirm", "没有推送（login.go、title.go）")
	})
	t.Run("恢复成原来的", func(t *testing.T) {
		s, tid, mid := gone(t)
		turn := s.turn(tid, "标题那个文件别删")
		s.edit("title.go", "1")
		s.ends(turn, "done")
		s.wants(mid, "等你", "confirm", "没有推送（login.go）")
	})
	t.Run("改的是别的，删除还要问", func(t *testing.T) {
		s, tid, mid := gone(t)
		turn := s.turn(tid, "登录页再改一处")
		s.edit("login.go", "3")
		s.ends(turn, "done")
		s.wants(mid, "等你", "review", "删掉了 title.go。")
		s.says(tid, "检查并提交", nil)
		s.wants(mid, "等你", "confirm", "没有推送（login.go、title.go）")
	})
	t.Run("只问一句，还是要问", func(t *testing.T) {
		s, tid, mid := gone(t)
		s.ends(s.turn(tid, "为什么删"), "done")
		s.wants(mid, "等你", "review", "删掉了 title.go。")
		if len(s.took) > 0 {
			t.Fatalf("没问就提交了 %v", s.took)
		}
	})
	t.Run("写回来的里面有本人的话", func(t *testing.T) {
		s, tid, mid := gone(t)
		s.edit("title.go", "本人自己又写了一个")
		turn := s.turn(tid, "登录页再改一处")
		s.edit("login.go", "3")
		s.ends(turn, "done")
		s.wants(mid, "等你", "review", "这件事改完以后，title.go 又被改过，那部分不是这件事改的。")
		if len(s.took) > 0 {
			t.Fatalf("没问就提交了 %v", s.took)
		}
	})
}

// Another goal does not take back what was changed for the last one.
func TestAnotherGoalLeavesTheCheckAlone(t *testing.T) {
	s := newSite(t)
	tid, mid := underCheck(s)
	s.revises(mid, "登录页上线，只做网页")
	s.settle()
	s.wants(mid, "正在做", "checking", "正在独立检查")
	s.refuses(mid, "正在检查")
	s.checks("passed")
	s.settle()
	s.checks("")
	if left := s.left(); len(left) > 0 {
		t.Fatalf("%v 还没提交", left)
	}
	told := toldIn(t, s.h, tid)
	if len(told) != 1 || !strings.Contains(told[0], "调整目标之前的改动检查通过，已提交") || !strings.Contains(told[0], "新的目标还没有开始做") {
		t.Fatalf("说了 %q", told)
	}
	s.wants(mid, "待开始", "idle", "第 2 版")
	s.goesOn(tid, mid)
}

// The page of a goal and its conversation are two places to say the same.
func TestAnAnswerIsTheSameWhereverItIsGiven(t *testing.T) {
	const words = "标题改短一点再查"
	standing := map[string]func(*site) (domain.ThreadID, domain.MissionID){
		"没通过": func(s *site) (domain.ThreadID, domain.MissionID) {
			tid, mid := underCheck(s)
			for range 3 {
				s.checks("failed")
				s.settle()
				if turn := s.running(); turn != nil {
					s.edit("login.go", fmt.Sprint(len(s.turns)+2))
					s.ends(turn, "done")
				}
			}
			s.checks("")
			return tid, mid
		},
		"停到一半": func(s *site) (domain.ThreadID, domain.MissionID) {
			tid, mid, turn := s.goal("登录页你盯到上线", "登录页上线")
			s.edit("login.go", "2")
			mustStop(s.t, s.h, tid, "正在停止")
			s.ends(turn, "killed")
			return tid, mid
		},
		"检查了一个多小时": func(s *site) (domain.ThreadID, domain.MissionID) {
			tid, mid := underCheck(s)
			s.later(2 * time.Hour)
			s.settle()
			s.wants(mid, "等你", "checking", "没有新进展")
			return tid, mid
		},
	}
	for name, get := range standing {
		for _, away := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/设备不在=%v", name, away), func(t *testing.T) {
				t.Parallel()
				var came [2]string
				for i, onPage := range []bool{false, true} {
					s := newSite(t)
					tid, mid := get(s)
					if away {
						s.drop()
						s.later(2 * time.Hour)
						s.settle()
					}
					var said string
					if onPage {
						_, it := placed(t, s.h, ofMission(mid))
						for range 2 { // he presses twice
							code, body := s.onPage(mid, "answer", map[string]any{"generation": it.Generation, "instruction": words})
							if code != 200 {
								t.Fatalf("%d %s", code, body)
							}
							said = body
						}
						if code, body := s.onPage(mid, "answer", map[string]any{"generation": it.Generation, "instruction": "算了，别改标题"}); code != 409 || !strings.Contains(body, words) {
							t.Fatalf("另一句话用了同一个编号：%d %s", code, body)
						}
					} else {
						res, _ := s.says(tid, words, map[string]any{"permission_mode": "default"})
						said = res.StatusText
					}
					if away && !strings.Contains(said, "等它回来再发") {
						t.Fatalf("没说在等设备：%q", said)
					}
					if away {
						s.later(2 * time.Hour)
						s.settle()
						s.restart()
						s.back()
					}
					s.settle()
					turn := s.running()
					if turn == nil {
						t.Fatal("没有交给模型")
					}
					s.edit("title.go", "短")
					s.ends(turn, "done")
					n := 0
					for _, turn := range s.turns {
						if strings.Contains(turn.cmd.UserPrompt, words) {
							n++
						}
					}
					lane, phase, detail, it := s.shows(mid)
					came[i] = fmt.Sprintf("派了 %d 次 · %s · %s · %s · %v", n, lane, phase, detail, it.Files)
					if name == "停到一半" {
						if len(s.took) != 0 || len(s.left()) != 2 {
							t.Fatalf("改标题时不该顺带提交已停的登录页，提交了 %v", s.took)
						}
						s.wants(mid, "等你", "review", "没做完")
						s.says(tid, "检查并提交", nil)
						s.settle()
					}
					s.passes(mid)
				}
				want := "派了 1 次 · 正在做 · checking"
				if name == "停到一半" {
					want = "派了 1 次 · 等你 · review"
				}
				if came[0] != came[1] || !strings.HasPrefix(came[0], want) {
					t.Fatalf("对话里说：%s\n页面上说：%s", came[0], came[1])
				}
			})
		}
	}
}

// While the device or Alex itself is away nothing can come of a check, so that
// time does not count. It goes on by itself, and so do the repairs after it.
func TestTimeAwayDoesNotCount(t *testing.T) {
	for _, who := range []string{"设备不在", "总台没开"} {
		t.Run(who, func(t *testing.T) {
			s := newSite(t)
			_, mid := underCheck(s)
			s.drop()
			s.later(26 * time.Hour)
			if who == "设备不在" {
				s.settle()
				s.wants(mid, "正在做", "offline", "不在线，等它回来接着检查，这段时间不计时")
			} else {
				s.restart()
			}
			s.back()
			s.settle()
			s.wants(mid, "正在做", "checking", "正在独立检查")
			s.checks("failed")
			s.settle()
			s.wants(mid, "正在做", "repairing", "正在进行第 1 次返修")
			s.checks("")
			s.edit("login.go", "3")
			s.ends(s.running(), "done")
			s.later(2 * time.Hour)
			s.settle()
			s.wants(mid, "等你", "checking", "没有新进展")
			s.passes(mid)
		})
	}
}

func TestARepairThatChangesNothingStillSaysWhatDidNotPass(t *testing.T) {
	s := newSite(t)
	_, mid := underCheck(s)
	s.checks("failed")
	s.settle()
	s.ends(s.running(), "done")
	s.settle()
	s.wants(mid, "等你", "review", "返修没有产生新改动，已停止重复检查。独立检查尚未通过，请核对。"+wentWrong)
}

// Alex stops by itself after three failures. The page says so and why, whatever
// else is on record, and one sentence gets it going again.
func TestAPausedGoalSaysSo(t *testing.T) {
	s := newSite(t)
	tid, mid := underCheck(s)
	for i := range 3 {
		if i > 0 {
			turn := s.turn(tid, "接着做")
			s.edit("login.go", fmt.Sprint("第", i, "次"))
			s.ends(turn, "done")
		}
		s.checks("failed")
		s.settle()
		s.ends(s.running(), "failed")
		s.checks("")
	}
	it := s.wants(mid, "等你", "paused", "连续 3 次没做完，已自动暂停。最后一次：执行器报了错。还有 1 个文件改了没提交：login.go。想接着做，在原对话里说一声。")
	if it.Recheck == "" || !slices.Equal(it.Files, []string{"login.go"}) {
		t.Fatalf("%+v", it)
	}
	s.refuses(mid, "它已自动暂停")
	s.goesOn(tid, mid)
}

// A turn without limits changes no evidence by being one. What it changes goes on
// record and is not checked until the owner says so.
func TestATurnWithoutLimits(t *testing.T) {
	free := map[string]any{"permission_mode": "bypass"}
	t.Run("只问一句", func(t *testing.T) {
		s := newSite(t)
		tid, mid := underCheck(s)
		s.passes(mid)
		_, turn := s.says(tid, "改了哪些文件？", free)
		s.ends(turn, "done")
		s.wants(mid, "等你", "confirm", "检查通过，已提交")
		if code, body := s.confirms(mid, ""); code != 200 {
			t.Fatalf("%d %s", code, body)
		}
	})
	for _, way := range []string{"检查并提交", "它自己提交了"} {
		t.Run(way, func(t *testing.T) {
			s := newSite(t)
			tid, mid := underCheck(s)
			s.passes(mid)
			s.checks("passed")
			jobs := len(s.jobs)
			_, turn := s.says(tid, "标题再改短", free)
			s.edit("title.go", "短")
			s.ends(turn, "done")
			const says = "这一轮完全放开，改了 1 个文件，没有检查和提交：title.go。"
			it := s.wants(mid, "等你", "review", says)
			if told := toldIn(t, s.h, tid); !strings.Contains(told[len(told)-1], says) || !strings.Contains(told[len(told)-1], "检查并提交") || it.Recheck != "检查并提交" {
				t.Fatalf("说了 %q，按钮 %q", told, it.Recheck)
			}
			s.later(2 * time.Hour)
			s.settle()
			if len(s.jobs) != jobs || len(s.left()) != 1 {
				t.Fatal("没说就检查了")
			}
			if way == "检查并提交" {
				s.says(tid, way, free)
				s.passes(mid)
				return
			}
			_, turn = s.says(tid, "你直接提交吧", free)
			s.commitsItself()
			s.ends(turn, "done")
			s.wants(mid, "待开始", "idle", "改动已经提交，不是 Alex 提交的，没有独立检查过")
		})
	}
}

// Whoever asks about a goal while it is being checked hears what comes of it, and
// so does the conversation where the change was made.
func TestEveryConversationHearsTheResult(t *testing.T) {
	s := newSite(t)
	tid, mid, turn := s.goal("登录页你盯到上线", "登录页上线")
	other := another(t, s.h, "登录页还差什么", nil).ThreadID
	s.edit("login.go", "2")
	s.ends(turn, "done")
	s.ends(s.running(), "done")
	if code, body := s.onPage(mid, "threads", map[string]any{"thread_id": other}); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	s.ends(s.turn(other, "现在检查到哪了"), "done")
	s.passes(mid)
	for _, id := range []domain.ThreadID{tid, other} {
		if told := toldIn(t, s.h, id); len(told) != 1 || !strings.Contains(told[0], "检查通过，已提交") {
			t.Fatalf("%s 里说了 %q", id, told)
		}
	}
	// On the page where he reads everything it stands once.
	results := slices.DeleteFunc(timelineOf(t, s.h, "").Rows, func(r *timelineRow) bool { return r.Kind != "result" })
	if len(results) != 1 || !strings.Contains(results[0].Text, "检查通过，已提交") || wholeOf(t, s.h, results[0].ID).Text == "" {
		t.Fatalf("%d of them: %+v", len(results), results)
	}
}

// Stop stops a check too, and what was found meanwhile does not count.
func TestStopEndsACheck(t *testing.T) {
	s := newSite(t)
	tid, mid := underCheck(s)
	previous := s.control(mid)
	mustStop(t, s.h, tid, "已停下检查，login.go 改了还没有提交。想接着做，在这里说一声。不用再改的话，回「检查并提交」。")
	s.checks("passed")
	// A hint sent just before the stop must not revive the check.
	before := s.mac.count(protocol.MethodProjectJob)
	pending := map[domain.MissionID]int{mid: quickProjectReads}
	s.h.pollRecentChecks(t.Context(), pending)
	// Simulate a scan blocked on another device after reading that job.
	s.h.pollProjectJob(t.Context(), mid, previous)
	if len(pending) != 0 || s.mac.count(protocol.MethodProjectJob) != before {
		t.Fatal("a stale wakeup reissued a stopped job")
	}
	s.later(2 * time.Hour)
	s.settle()
	it := s.wants(mid, "等你", "review", "你停下了检查，login.go 改了还没有提交")
	if len(s.left()) != 1 || it.Recheck != "检查并提交" {
		t.Fatalf("%v %+v", s.left(), it)
	}
	if n := s.mac.count("hub.project_job"); n == 0 || !slices.ContainsFunc(s.mac.got, func(m protocol.WireMessage) bool { return strings.Contains(string(m.Params), `"step":"stop"`) }) {
		t.Fatal("设备上的检查没有停")
	}
	s.says(tid, "检查并提交", nil)
	s.passes(mid)
}

// He may call a goal done with files left over, once he has been told of them.
// They stay where they are.
func TestDoneWithFilesLeftOver(t *testing.T) {
	left := func(t *testing.T) (*site, domain.ThreadID, domain.MissionID) {
		s := newSite(t)
		tid, mid := underCheck(s)
		s.checks("review")
		s.settle()
		s.wants(mid, "等你", "review", "请核对")
		return s, tid, mid
	}
	over := func(t *testing.T, s *site, mid domain.MissionID) {
		t.Helper()
		s.settle()
		s.wants(mid, "刚完成", "done", "确认时还有 1 个文件改了没提交：login.go")
		if status := missionStatus(t, s.h, mid); status != domain.MissionCompleted || !slices.Equal(s.left(), []string{"login.go"}) {
			t.Fatalf("%s %v", status, s.left())
		}
	}
	t.Run("页面", func(t *testing.T) {
		s, _, mid := left(t)
		s.refuses(mid, "还有 1 个文件改了没提交：login.go")
		old := s.control(mid).Generation
		s.revises(mid, "登录页上线，只做网页")
		if code, body := s.confirms(mid, old); code != 409 {
			t.Fatalf("说的是之前的样子：%d %s", code, body)
		}
		if code, body := s.confirms(mid, s.control(mid).Generation); code != 200 {
			t.Fatalf("%d %s", code, body)
		}
		over(t, s, mid)
	})
	t.Run("对话", func(t *testing.T) {
		s, tid, mid := left(t)
		for i, want := range []string{"目标还没有关。还有 1 个文件改了没提交：login.go。", "目标「登录页上线」已算做完"} {
			turn := s.turn(tid, []string{"做完了", "就这样，算做完"}[i])
			offer := markToConfirm.FindStringSubmatch(turn.cmd.LedgerBlock)
			if offer == nil {
				t.Fatalf("模型不知道怎么替他确认：%s", turn.cmd.LedgerBlock)
			}
			asks(t, s.h, turn.cmd, map[string]any{"action": "confirm_done", "generation": offer[1]})
			s.ends(turn, "done")
			if all := receipts(t, s.h, tid); !strings.Contains(all[len(all)-1], want) {
				t.Fatalf("回执 %q", all)
			}
			if i == 0 && missionStatus(t, s.h, mid) != domain.MissionActive {
				t.Fatal("第一次就关了")
			}
		}
		over(t, s, mid)
	})
}

// "Make the title shorter, and then it is done": the change comes first, and he is
// asked again.
func TestAChangeInTheSentenceThatCallsItDone(t *testing.T) {
	s := newSite(t)
	tid, mid := underCheck(s)
	s.passes(mid)
	turn := s.turn(tid, "把标题改短，然后就算做完了")
	offer := markToConfirm.FindStringSubmatch(turn.cmd.LedgerBlock)
	asks(t, s.h, turn.cmd, map[string]any{"action": "confirm_done", "generation": offer[1]})
	s.edit("title.go", "短")
	s.ends(turn, "done")
	s.wants(mid, "正在做", "checking", "正在独立检查")
	s.passes(mid)
	if status := missionStatus(t, s.h, mid); status != domain.MissionActive {
		t.Fatalf("没等结果就关了：%s", status)
	}
	if told := toldIn(t, s.h, tid); !strings.Contains(told[len(told)-1], "是否做完由你确认") {
		t.Fatalf("说了 %q", told)
	}
}

// The commit of a change stays when he undoes it, so what is there now is a change of
// its own. It is on record, and is committed when he says so.
func TestWhatIsUndoneAfterItsCommit(t *testing.T) {
	const why = "撤销改回来的 login.go 还没有检查和提交。"
	small := func(s *site) (domain.ThreadID, *aTurn) {
		tid := another(t, s.h, "按钮改大", nil).ThreadID
		s.settle()
		turn := s.running()
		s.edit("login.go", "2")
		s.ends(turn, "done")
		s.settle()
		return tid, turn
	}
	at := func(t *testing.T, s *site, tid domain.ThreadID, lane, phase, detail string) ProgressItem {
		t.Helper()
		th, err := s.h.store.GetThread(t.Context(), tid)
		if err != nil {
			t.Fatal(err)
		}
		return s.wants(th.MissionID, lane, phase, detail)
	}
	t.Run("小改动", func(t *testing.T) {
		s := newSite(t)
		s.checks("passed")
		tid, turn := small(s)
		at(t, s, tid, "刚完成", "done", "已提交到 mac 的 main，没有推送（login.go）")
		first, _ := s.h.store.GetThread(t.Context(), tid)
		s.undo(turn)
		it := at(t, s, tid, "等你", "review", why)
		if it.Recheck != "检查并提交" || !slices.Equal(it.Files, []string{"login.go"}) || it.Title != "撤销「按钮改大」" {
			t.Fatalf("%+v", it)
		}
		if told := toldIn(t, s.h, tid); !strings.HasSuffix(told[len(told)-1], why+"想接着做，在这里说一声。不用再改的话，回「检查并提交」。") {
			t.Fatalf("%q", told)
		}
		for range 3 { // nothing goes on without him
			s.later(2 * time.Hour)
			s.restart()
			s.settle()
		}
		at(t, s, tid, "等你", "review", why)
		s.says(tid, "检查并提交", nil)
		s.settle()
		at(t, s, tid, "刚完成", "done", "已提交到 mac 的 main，没有推送（login.go）")
		if left := s.left(); len(left) > 0 || s.committed["login.go"] != "1" {
			t.Fatalf("没提交的 %v，提交里是 %v", left, s.committed)
		}
		if m, _, err := s.h.store.GetMission(t.Context(), first.MissionID); err != nil || m.Status != domain.MissionCompleted {
			t.Fatalf("%+v %v", m, err) // that one is over
		}
	})
	t.Run("加的文件跟着没了", func(t *testing.T) { // which is what he has just agreed to
		s := newSite(t)
		s.checks("passed")
		tid := another(t, s.h, "加一页说明", nil).ThreadID
		s.settle()
		turn := s.running()
		s.edit("help.go", "2")
		s.ends(turn, "done")
		s.settle()
		s.undo(turn)
		at(t, s, tid, "等你", "review", "撤销改回来的 help.go 还没有检查和提交。")
		s.says(tid, "检查并提交", nil)
		s.settle()
		at(t, s, tid, "刚完成", "done", "已提交到 mac 的 main，没有推送（help.go）")
	})
	t.Run("本人定的目标", func(t *testing.T) {
		s := newSite(t)
		_, mid := underCheck(s)
		s.checks("passed")
		s.settle()
		s.wants(mid, "等你", "confirm", "已提交到 mac 的 main")
		s.undo(s.turns[0])
		s.wants(mid, "等你", "review", why)
	})
	t.Run("只提交了一部分", func(t *testing.T) { // what was in no commit is his again, as it was
		s := newSite(t)
		s.edit("notes.md", "本人写到一半")
		tid := another(t, s.h, "按钮改大", nil).ThreadID
		s.settle()
		turn := s.running()
		s.edit("login.go", "2")
		s.edit("notes.md", "接着本人的往下写")
		s.ends(turn, "done")
		s.edit("notes.md", "1")
		s.commitsItself()
		s.edit("notes.md", "接着本人的往下写")
		s.settle()
		s.undo(turn)
		if it := at(t, s, tid, "等你", "review", why); !slices.Equal(it.Files, []string{"login.go"}) {
			t.Fatalf("%+v", it)
		}
	})
	t.Run("提交的是本人又写过的", func(t *testing.T) { // so nothing differs from it now
		s := newSite(t)
		s.checks("passed")
		_, turn := small(s)
		s.edit("login.go", "1")
		s.commitsItself()
		s.edit("login.go", "2")
		s.undo(turn)
		if owner := board(t, s.h).Owner; len(owner) > 0 {
			t.Fatalf("%+v", owner)
		}
	})
	t.Run("设备是旧版", func(t *testing.T) { // it does not say which of them are in the commit
		s := newSite(t)
		s.checks("passed")
		tid, turn := small(s)
		s.old = true
		s.undo(turn)
		at(t, s, tid, "等你", "review", why)
	})
}

// What the owner puts back or commits himself is off the record as soon as the
// device has looked.
func TestTheRecordFollowsTheFiles(t *testing.T) {
	half := func(t *testing.T) (*site, domain.ThreadID, domain.MissionID, *aTurn) {
		s := newSite(t)
		tid, mid, turn := s.goal("登录页你盯到上线", "登录页上线")
		s.edit("login.go", "2")
		mustStop(t, s.h, tid, "正在停止")
		s.ends(turn, "killed")
		s.wants(mid, "等你", "review", "login.go 改了还没有检查和提交")
		return s, tid, mid, turn
	}
	t.Run("撤销这一轮", func(t *testing.T) {
		s, _, mid, turn := half(t)
		s.undo(turn)
		s.wants(mid, "待开始", "idle", "")
		if c := s.control(mid); c.Uncommitted != nil {
			t.Fatalf("%+v", c.Uncommitted)
		}
	})
	t.Run("两轮改了不同文件，只撤销后一轮", func(t *testing.T) {
		s, tid, mid, _ := half(t)
		_, turn := s.says(tid, "接着改标题", map[string]any{"permission_mode": "default"})
		s.edit("title.go", "2")
		mustStop(t, s.h, tid, "正在停止")
		s.ends(turn, "killed")
		s.wants(mid, "等你", "review", "login.go、title.go 改了还没有检查和提交")
		s.undo(turn)
		s.wants(mid, "等你", "review", "login.go 改了还没有检查和提交")
		if u := s.control(mid).Uncommitted; !slices.Equal(u.Files, []string{"login.go"}) {
			t.Fatalf("%+v", u)
		}
	})
	t.Run("本人改回去", func(t *testing.T) {
		s, _, mid, _ := half(t)
		s.edit("login.go", "1")
		s.settle()
		if c := s.control(mid); c.Uncommitted != nil {
			t.Fatalf("%+v", c.Uncommitted)
		}
	})
	t.Run("本人改回去，又提交了别的", func(t *testing.T) {
		s, tid, mid, _ := half(t)
		s.edit("login.go", "1")
		s.edit("notes.md", "本人自己的")
		s.commitsItself()
		s.settle()
		s.wants(mid, "待开始", "idle", "改动已经回到原样")
		if told := toldIn(t, s.h, tid); strings.Contains(strings.Join(told, ""), "已经提交") {
			t.Fatalf("说了 %q", told)
		}
	})
	t.Run("本人自己提交", func(t *testing.T) {
		s, tid, mid, _ := half(t)
		s.commitsItself()
		s.settle()
		s.wants(mid, "待开始", "idle", "改动已经提交，不是 Alex 提交的，没有独立检查过")
		if told := toldIn(t, s.h, tid); !strings.Contains(told[len(told)-1], "改动已经提交") {
			t.Fatalf("说了 %q", told)
		}
	})
	t.Run("一轮只读的跑了很久，本人这时自己提交", func(t *testing.T) {
		s, tid, mid, _ := half(t)
		_, turn := s.says(tid, "到哪了", map[string]any{"permission_mode": "plan"})
		s.commitsItself()
		s.settle()
		s.later(65 * time.Minute)
		s.settle()
		s.ends(turn, "done")
		s.settle()
		s.wants(mid, "待开始", "idle", "改动已经提交")
	})
	t.Run("本人自己提交，又接着写同一个文件", func(t *testing.T) {
		s, tid, mid, _ := half(t)
		s.commitsItself()
		s.edit("login.go", "本人新写的")
		s.settle()
		s.checks("passed")
		s.says(tid, "检查并提交", nil)
		s.wants(mid, "等你", "review", "login.go 中间被提交过，现在里面又有新的改动。")
		turn := s.turn(tid, "接着做")
		s.edit("title.go", "2")
		s.ends(turn, "done")
		s.wants(mid, "等你", "review", "login.go 中间被提交过，现在里面又有新的改动。")
		if left := s.left(); !slices.Equal(left, []string{"login.go", "title.go"}) {
			t.Fatalf("没提交的 %v", left)
		}
		s.says(tid, "检查并提交", nil)
		s.passes(mid)
	})
	t.Run("本人自己提交，这一轮从干净的改起", func(t *testing.T) {
		s, tid, mid, _ := half(t)
		s.commitsItself()
		turn := s.turn(tid, "接着做")
		s.edit("login.go", "3")
		s.checks("passed")
		s.ends(turn, "done")
		s.wants(mid, "等你", "confirm", "没有推送（login.go）")
	})
	t.Run("检查时又改了", func(t *testing.T) {
		s := newSite(t)
		tid, mid := underCheck(s)
		s.edit("login.go", "本人也改了")
		s.checks("passed")
		s.settle()
		s.wants(mid, "等你", "review", "这件事改完以后，login.go 又被改过，那部分不是这件事改的")
		s.says(tid, "检查并提交", nil)
		s.passes(mid)
	})
}

// No turn runs, and a file of the goal is another one all the same. Whoever wrote
// to it, that was not the goal, so the owner is asked before it is committed.
func TestAFileWrittenToWhileNoTurnRuns(t *testing.T) {
	const asked = "这件事改完以后，login.go 又被改过"
	for name, does := range map[string]func(s *site, tid domain.ThreadID){
		"正在检查": func(s *site, _ domain.ThreadID) {
			s.edit("login.go", "本人写到一半")
			s.checks("passed")
			s.settle()
		},
		"检查过了，还没提交": func(s *site, _ domain.ThreadID) {
			s.checks("committing")
			s.settle()
			s.drop()
			s.edit("login.go", "本人写到一半")
			s.checks("passed")
			s.back()
			s.settle()
		},
		"没通过，接着做": func(s *site, tid domain.ThreadID) {
			s.checks("review")
			s.settle()
			s.edit("login.go", "本人写到一半")
			s.checks("passed")
			turn := s.turn(tid, "接着做")
			s.edit("title.go", "短")
			s.ends(turn, "done")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newSite(t)
			tid, mid := underCheck(s)
			s.edit("notes.md", "本人另一份")
			does(s, tid)
			s.wants(mid, "等你", "review", asked)
			if len(s.took) > 0 {
				t.Fatalf("没问就提交了 %v", s.took)
			}
			if told := toldIn(t, s.h, tid); !strings.Contains(strings.Join(told, ""), asked) {
				t.Errorf("对话里说的是 %q", told)
			}
			// What he agrees to is what he has written by then.
			s.checks("")
			s.says(tid, "检查并提交", nil)
			s.wants(mid, "正在做", "checking", "正在独立检查")
			s.edit("login.go", "又写了一段")
			s.checks("passed")
			s.settle()
			s.wants(mid, "等你", "review", asked)
			s.says(tid, "检查并提交", nil)
			s.wants(mid, "等你", "confirm", "检查通过，已提交")
			if left := s.left(); !slices.Equal(left, []string{"notes.md"}) {
				t.Errorf("没提交的 %v", left)
			}
		})
	}
}

// He has put right himself what did not pass, or has gone on writing since he was
// asked. What lies there when he says so is what he means.
func TestCheckAndCommitMeansWhatLiesThere(t *testing.T) {
	for _, state := range []string{"没通过", "问过以后"} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()
			s := newSite(t)
			tid, mid := underCheck(s)
			s.checks("review")
			if state == "问过以后" {
				s.edit("login.go", "本人写到一半")
				s.checks("passed")
			}
			s.settle()
			s.wants(mid, "等你", "review", "")
			s.edit("login.go", "本人写完了")
			s.checks("passed")
			s.says(tid, "检查并提交", nil)
			s.wants(mid, "等你", "confirm", "检查通过，已提交")
			if left := s.left(); len(left) > 0 {
				t.Fatalf("%v 还没提交", left)
			}
		})
	}
}

// The model broke off, and the owner has what it did checked. From then on the page
// says what comes of that, and not that the model broke off.
func TestTheCheckSpeaksForAFailedTurn(t *testing.T) {
	for verdict, want := range map[string][3]string{
		"passed": {"等你", "confirm", "检查通过，已提交"},
		"review": {"等你", "review", "独立检查尚未通过"},
		"":       {"正在做", "checking", "正在独立检查"},
	} {
		t.Run(cmp.Or(verdict, "还在检查"), func(t *testing.T) {
			t.Parallel()
			s := newSite(t)
			tid, mid, turn := s.goal("登录页你盯到上线", "登录页上线")
			s.edit("login.go", "2")
			s.ends(turn, "failed")
			s.wants(mid, "等你", "failed", "执行器报了错")
			s.checks(verdict)
			s.says(tid, "检查并提交", nil)
			s.wants(mid, want[0], want[1], want[2])
			if _, _, detail, _ := s.shows(mid); strings.Contains(detail, "没做完") {
				t.Fatalf("还写着 %q", detail)
			}
		})
	}
}

// What the owner takes back by the button changes the files as well, and is no
// reason to ask who has written to them.
func TestATurnTakenBackIsNotSomebodyElse(t *testing.T) {
	s := newSite(t)
	tid, mid := underCheck(s)
	s.checks("review")
	s.settle()
	s.checks("")
	turn := s.turn(tid, "接着做")
	s.edit("login.go", "3")
	s.ends(turn, "done")
	s.undo(turn)
	s.settle()
	s.wants(mid, "正在做", "checking", "正在独立检查")
	s.passes(mid)
}

// Two things have changed the same file, and he lets it go along with the second. The
// first one is told how its files got committed, not that somebody else did it.
func TestFilesCommittedWithSomethingElse(t *testing.T) {
	const with = "login.go 的改动已经在「按钮改大」那次提交里了。"
	for name, st := range map[string]struct {
		small bool
		more  func(s *site, btid domain.ThreadID)
		want  string
	}{
		"目标": {want: with},
		"小事": {small: true, want: with},
		"那件事已经又做了别的": {want: with, more: func(s *site, btid domain.ThreadID) {
			turn := s.turn(btid, "再把标题改短")
			s.edit("title.go", "短")
			s.ends(turn, "done")
		}},
		"另一个文件是本人提交的": {want: with + "title.go 也已经提交，不是 Alex 提交的，没有独立检查过。", more: func(s *site, _ domain.ThreadID) { s.commitsItself() }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newSite(t)
			var tid domain.ThreadID
			var turn *aTurn
			if st.small {
				tid = another(t, s.h, "把登录页标题改短", nil).ThreadID
				s.settle()
				turn = s.running()
			} else {
				tid, _, turn = s.goal("登录页你盯到上线", "登录页上线")
			}
			s.edit("login.go", "2")
			if strings.Contains(st.want, "title.go") {
				s.edit("title.go", "短")
			}
			s.checks("review")
			s.ends(turn, "done")
			mid := mustThread(t, s.h, tid).MissionID
			s.wants(mid, "等你", "review", "独立检查尚未通过")
			s.checks("passed")
			btid, second, turn := s.goal("把登录按钮改大，盯到做完", "按钮改大")
			s.edit("login.go", "3")
			s.ends(turn, "done")
			s.wants(second, "等你", "review", "留下的）")
			s.checks("committing")
			s.says(btid, "检查并提交", nil)
			s.settle()
			s.stuck = st.more != nil // so the first one is only looked at after that
			s.checks("passed")
			if s.settle(); st.more != nil {
				st.more(s, btid)
			}
			s.clears()
			if told := toldIn(t, s.h, tid); told[len(told)-1] != st.want {
				t.Errorf("说的是 %q，应当是 %s", told, st.want)
			}
			if c := s.control(mid); c.Uncommitted != nil || !strings.Contains(c.Detail, with) {
				t.Errorf("%+v", c)
			}
			// The home page has the one commit that did it, and not a line more for each thing that was in it.
			// That somebody else committed a part is written nowhere else.
			if home := slices.ContainsFunc(timelineOf(t, s.h, "").Rows, func(r *timelineRow) bool {
				return r.Kind == "result" && strings.Contains(r.Text, with)
			}); home != (st.want != with) {
				t.Errorf("首页写了这件事：%v", home)
			}
			if !slices.ContainsFunc(timelineOf(t, s.h, "").Rows, func(r *timelineRow) bool {
				return r.Kind == "result" && r.Thread.ID == btid && strings.Contains(r.Text, "已提交")
			}) {
				t.Error("首页没有那次提交")
			}
		})
	}
}

// Git cannot take a snapshot of the checkout, for a file that nobody may read, say.
// The owner hears why, and it goes on by itself once that is put right. Meanwhile the
// device is asked less and less often, for each look costs it all the files.
func TestACheckoutTheDeviceCannotMakeOut(t *testing.T) {
	const why = `open("secret"): Permission denied`
	for _, state := range []string{"这一轮刚做完", "正在检查", "停着时本人改了"} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()
			s := newSite(t)
			tid, mid, turn := s.goal("登录页你盯到上线", "登录页上线")
			s.edit("login.go", "2")
			if state != "这一轮刚做完" {
				s.checks(map[string]string{"停着时本人改了": "review"}[state])
				s.ends(turn, "done")
			}
			s.mu.Lock()
			s.dark = why
			s.mu.Unlock()
			switch state {
			case "这一轮刚做完":
				s.ends(turn, "done")
			case "停着时本人改了":
				s.commitsItself()
			}
			before := s.looks()
			s.ticks(10 * time.Minute)
			if n := s.looks() - before; n > 12 {
				t.Errorf("十分钟里全量看了 %d 次", n)
			}
			before = s.looks()
			s.ticks(24 * time.Hour)
			if n := s.looks() - before; n > 150 {
				t.Errorf("一天里全量看了 %d 次", n)
			}
			s.wants(mid, "等你", "review", why)
			s.refuses(mid, why)
			told := toldIn(t, s.h, tid)
			if n := strings.Count(strings.Join(told, ""), why); n != 1 {
				t.Errorf("对话里说了 %d 次：%q", n, told)
			}
			s.mu.Lock()
			s.dark = ""
			s.mu.Unlock()
			s.ticks(11 * time.Minute) // which is as long as he ever has to wait
			if state == "停着时本人改了" {
				s.wants(mid, "待开始", "idle", "不是 Alex 提交的")
				return
			}
			if state == "这一轮刚做完" {
				s.wants(mid, "等你", "review", "分不清 login.go 是谁改的，先不检查也不提交")
				s.says(tid, "检查并提交", nil)
			}
			s.wants(mid, "正在做", "checking", "正在独立检查")
			s.passes(mid)
		})
	}
}

// Nor does he have to wait at all once he says something in the conversation, or
// something else happens there.
func TestTheDeviceIsAskedAgainRightAway(t *testing.T) {
	for name, then := range map[string]func(s *site, tid domain.ThreadID){
		"检查并提交": func(s *site, tid domain.ThreadID) { s.says(tid, "检查并提交", nil) },
		"接着做": func(s *site, tid domain.ThreadID) {
			turn := s.turn(tid, "接着做")
			s.edit("login.go", "4")
			s.ends(turn, "done")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newSite(t)
			tid, mid := underCheck(s)
			s.checks("review")
			s.settle()
			s.checks("")
			s.dark = "Permission denied"
			s.edit("title.go", "本人写的")
			s.says(tid, "检查并提交", nil)
			s.ticks(24 * time.Hour)
			if it := s.wants(mid, "等你", "review", "Permission denied"); it.Recheck != "检查并提交" {
				t.Errorf("按钮是 %q", it.Recheck)
			}
			s.dark = ""
			then(s, tid)
			s.wants(mid, "正在做", "checking", "正在独立检查")
		})
	}
}

// asBefore puts the record of a goal back to how the version before wrote it. That
// had only the job, which says what the checkout was like and names no file.
func (s *site) asBefore(mid domain.MissionID, dirty bool) {
	s.t.Helper()
	c := s.control(mid)
	job := *c.Job
	job.Paths, job.Agreed, job.Change = nil, nil, c.Uncommitted.Change
	if job.Change.DirtyStart = dirty; dirty {
		c.Phase, c.Detail, c.Evidence = "review", "本轮开始前已有未提交的文件。请核对范围后决定如何处理。", nil
	}
	c.Job, c.Uncommitted = &job, nil
	raw, err := json.Marshal(c)
	if err == nil {
		_, err = s.h.store.Writer().ExecContext(s.t.Context(), `UPDATE mission_workspace SET control_json=? WHERE mission_id=?`, string(raw), mid)
	}
	if err != nil {
		s.t.Fatal(err)
	}
}

// Such a record does not say which files were of the goal. They are all named to the
// owner, and nothing is committed before he agrees to what he was told.
func TestARecordFromTheVersionBefore(t *testing.T) {
	for name, st := range map[string]struct {
		dirty   bool
		verdict string
		next    func(s *site, tid domain.ThreadID)
	}{
		"正在检查，本人又写了别的": {next: func(s *site, _ domain.ThreadID) { s.edit("notes.md", "本人又写了一段") }},
		"没通过，让它再查":     {verdict: "review", next: func(s *site, tid domain.ThreadID) { s.says(tid, "重新检查", nil) }},
		"没通过，接着做": {verdict: "review", next: func(s *site, tid domain.ThreadID) {
			turn := s.turn(tid, "接着做")
			s.edit("title.go", "短")
			s.ends(turn, "done")
		}},
		"开工前就有没提交的":         {verdict: "review", dirty: true, next: func(*site, domain.ThreadID) {}},
		"开工前就有没提交的，没看清就让它查": {verdict: "review", dirty: true, next: func(s *site, tid domain.ThreadID) { s.says(tid, "检查并提交", nil) }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newSite(t)
			tid, mid := underCheck(s)
			s.checks(st.verdict)
			s.settle()
			s.asBefore(mid, st.dirty)
			s.edit("notes.md", "本人写到一半")
			s.checks("passed")
			st.next(s, tid)
			s.settle()
			s.wants(mid, "等你", "review", "没有记清 login.go、notes.md 是谁改的。")
			if len(s.took) > 0 {
				t.Fatalf("没问就提交了 %v", s.took)
			}
			s.says(tid, "检查并提交", nil)
			s.passes(mid)
		})
	}
}
