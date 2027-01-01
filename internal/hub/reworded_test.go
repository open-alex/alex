package hub

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

// rewords is the model putting into the record what he has just said.
func (s *site) rewords(turn *aTurn, mid domain.MissionID, goal string) (note string) {
	s.t.Helper()
	out, refused := calls(s.t, s.h, turn.cmd, "alex_mission_revise", map[string]any{"mission_id": mid, "goal": goal, "reason": "他改主意了"})
	if refused != "" {
		s.t.Fatal(refused)
	}
	if _, rev := latestGoal(s.t, s.h, mid); rev.Goal != strings.TrimSpace(goal) {
		s.t.Fatalf("%+v", rev)
	}
	note, _ = out["note"].(string)
	return note
}

// He changes his mind while Alex is at it, and the model keeps the record up to date with
// that. What the turn makes is what he wants now, so it is checked and committed like any
// other, and a small thing ends with that.
func TestAChangeOfMindIsCommitted(t *testing.T) {
	t.Run("一处小改动", func(t *testing.T) {
		s := newSite(t)
		tid, mid := s.asksFor("加一个统计命令，打印平均每笔")
		turn := s.turn(tid, "平均那个不要了，换成最大一笔")
		s.rewords(turn, mid, "加一个统计命令，打印最大一笔")
		s.edit("title.go", "最大")
		s.checks("passed")
		s.ends(turn, "done")
		if left := s.left(); len(left) > 0 {
			t.Fatalf("%v is not committed: %+v", left, s.control(mid))
		}
		s.isOver(mid, true)
		if told := toldIn(t, s.h, tid); len(told) != 1 || !strings.HasPrefix(told[0], "这一处改动检查通过，已提交") {
			t.Errorf("he reads %q", told)
		}

		// That is over. What he says next is a thing of its own, and the model does not
		// bother him with a record that it cannot change any more.
		next := s.turn(tid, "并列的都列出来")
		if _, refused := calls(t, s.h, next.cmd, "alex_mission_revise", map[string]any{"mission_id": mid, "goal": "都列出来", "reason": "他补了一句"}); !strings.Contains(refused, "不用跟本人提") {
			t.Errorf("the model hears %q", refused)
		}
	})
	t.Run("他定的目标", func(t *testing.T) {
		s := newSite(t)
		tid, mid, turn := s.goal("登录页你盯到上线", "登录页上线")
		s.rewords(turn, mid, "登录页上线，先做网页")
		s.rewords(turn, mid, "登录页上线，只做网页")
		s.edit("login.go", "2")
		s.checks("passed")
		s.ends(turn, "done")
		if left := s.left(); len(left) > 0 {
			t.Fatalf("%v is not committed: %+v", left, s.control(mid))
		}
		s.isOver(mid, false) // that is his to say
		s.wants(mid, "等你", "confirm", "检查通过，已提交")
		if told := toldIn(t, s.h, tid); len(told) != 1 || !strings.Contains(told[0], "是否做完由你确认") {
			t.Errorf("he reads %q", told)
		}

		// Once he has said that it is done, only he opens it again.
		next := s.turn(tid, "就这样，算做完")
		offer := markToConfirm.FindStringSubmatch(next.cmd.LedgerBlock)
		if offer == nil {
			t.Fatalf("the model does not know: %s", next.cmd.LedgerBlock)
		}
		asks(t, s.h, next.cmd, map[string]any{"action": "confirm_done", "generation": offer[1]})
		s.ends(next, "done")
		s.isOver(mid, true)
		next = s.turn(tid, "手机上也要能用")
		if _, refused := calls(t, s.h, next.cmd, "alex_mission_revise", map[string]any{"mission_id": mid, "goal": "手机上也能用", "reason": "他补了一句"}); refused != "请先重新打开事项" {
			t.Errorf("the model hears %q", refused)
		}
	})
	// He has pressed the button instead. What he says next opens it again, so the model
	// can go by that, and what comes of it is checked and committed as before.
	t.Run("他定的目标，确认之后又说", func(t *testing.T) {
		s := newSite(t)
		tid, mid, turn := s.goal("登录页你盯到上线", "登录页上线")
		s.edit("login.go", "2")
		s.checks("passed")
		s.ends(turn, "done")
		if code, body := s.confirms(mid, ""); code != 200 {
			t.Fatal(code, body)
		}
		s.isOver(mid, true)
		turn = s.turn(tid, "手机上也要能用")
		s.isOver(mid, false)
		s.rewords(turn, mid, "登录页上线，手机上也能用")
		s.edit("title.go", "窄")
		s.ends(turn, "done")
		if left := s.left(); len(left) > 0 {
			t.Fatalf("%v is not committed: %+v", left, s.control(mid))
		}
		s.isOver(mid, false) // his word was on what it was before
		s.wants(mid, "等你", "confirm", "检查通过，已提交")
	})
}

// A turn after that has left a file half done. Whether the goal is done is not answered
// with the checks of what was made before it.
func TestWhatWasCommittedSaysNothingOfWhatIsHalfDone(t *testing.T) {
	s := newSite(t)
	tid, mid, turn := s.goal("登录页你盯到上线", "登录页上线")
	s.edit("login.go", "2")
	s.checks("passed")
	s.ends(turn, "done")
	s.wants(mid, "等你", "confirm", "检查通过，已提交")
	turn = s.turn(tid, "标题也改短一点")
	s.edit("title.go", "短")
	s.ends(turn, "failed")
	turn = s.turn(tid, "这件事做完了吗")
	out, refused := calls(t, s.h, turn.cmd, "alex_mission_status", nil)
	report := fmt.Sprint(out["report"])
	if refused != "" || strings.Contains(report, "已满足") || strings.Contains(report, "检查通过") || !strings.Contains(report, "还有 1 个文件改了没提交：title.go") {
		t.Fatalf("%s %s", refused, report)
	}
}

// What was made before he changed his mind is committed, but that is not what he wants now.
func TestAChangeOfMindIsNotDoneByWhatWasMadeBefore(t *testing.T) {
	for _, how := range []string{"问他一句", "只回了话"} {
		t.Run(how, func(t *testing.T) {
			s := newSite(t)
			tid, mid := s.asksFor("加一个统计命令，打印平均每笔")
			turn := s.turn(tid, "平均那个不要了，换成最大一笔")
			s.rewords(turn, mid, "加一个统计命令，打印最大一笔")
			s.checks("passed")
			if how == "问他一句" {
				putsQuestion(t, s.h, turn.cmd, s.mac.id, ways("最大一笔要按币种分开吗？", "分开", "按币种", "不分", "一个数"))
			}
			s.ends(turn, "done")
			if left := s.left(); len(left) > 0 {
				t.Fatalf("%v is not committed: %+v", left, s.control(mid))
			}
			s.isOver(mid, false)
			if told := toldIn(t, s.h, tid); len(told) == 0 || !strings.Contains(strings.Join(told, "\n"), "新的目标还没有开始做") {
				t.Errorf("he reads %q", told)
			}
			if how == "问他一句" {
				s.picks(0)
				turn = s.running()
			} else {
				turn = s.turn(tid, "接着做")
			}
			s.edit("title.go", "最大")
			s.ends(turn, "done")
			if got := s.about(tid); got != mid {
				t.Errorf("it goes on as %q", got)
			}
			s.isOver(mid, true)
		})
	}
}

// He adds something to what waits for its turn. It still begins when that comes, and is
// only what he wants by then.
func TestWhatWaitsIsRewordedAndStillComes(t *testing.T) {
	const old, now = "给登录页加验证码", "给登录页加图形验证码"
	t.Run("还没轮到", func(t *testing.T) {
		s := newSite(t)
		tid, mid, turn := s.lined(old, nil, func(tid domain.ThreadID) {
			turn, mid := s.turn(tid, "要图形的，别用短信"), s.about(tid)
			if note := s.rewords(turn, mid, now); !strings.Contains(note, "还在等") || !strings.Contains(note, now) || !strings.Contains(note, "的 drop") {
				t.Errorf("the model hears %q", note)
			}
			s.ends(turn, "done")
			s.wants(mid, "等条件", "waiting", "")
		}, now)
		s.edit("title.go", "码")
		s.ends(turn, "done")
		s.isOver(mid, true)
		if told := toldIn(t, s.h, tid); !strings.HasPrefix(told[len(told)-1], "这一处改动检查通过，已提交") {
			t.Errorf("he reads %q", told)
		}
	})
	t.Run("轮到了还没发出去", func(t *testing.T) {
		s := newSite(t)
		first, _ := s.asksFor("按钮改大一点")
		tid := another(t, s.h, "按钮改完，"+old, nil).ThreadID
		s.settle()
		turn := s.running()
		asks(t, s.h, turn.cmd, map[string]any{"action": "wait", "until": "conversation", "thread_id": first, "then": old})
		s.ends(turn, "done")
		mid := s.about(tid)
		s.checks("passed")
		s.drop()
		c := s.control(mid)
		next := controlItem(c, old)
		next.AuthorID, next.Permission = "condition", domain.PermDefault
		resumeState(&c, c.Thread, s.h.now(), true)
		if _, err := s.h.store.ChangeControl(t.Context(), mid, store.ControlChange{State: c, FinishWait: c.WaitID, Enqueue: &next, Now: s.h.now()}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.h.store.RewordMission(t.Context(), mid, now, alexAuthor, "他补了一句", false); err != nil {
			t.Fatal(err)
		}
		if items, err := s.h.store.ListMissionMailbox(t.Context(), mid); err != nil || items[len(items)-1].ControlRevision != 2 { // or it is not known to only read any more
			t.Errorf("%+v %v", items, err)
		}
		s.back()
		s.settle()
		if turn = s.running(); turn == nil || !strings.Contains(turn.cmd.UserPrompt, now) || strings.Contains(turn.cmd.UserPrompt, "「"+old+"」") {
			t.Fatalf("%+v", turn)
		}
	})
	t.Run("到点提醒他", func(t *testing.T) {
		s := newSite(t)
		tid := another(t, s.h, "十分钟后提醒我交周报", nil).ThreadID
		s.settle()
		turn := s.running()
		asks(t, s.h, turn.cmd, map[string]any{"action": "wait", "until": "time", "seconds": 600, "then": "交周报", "answer_only": true})
		s.ends(turn, "done")
		turn = s.turn(tid, "不是周报，是月报")
		s.rewords(turn, s.about(tid), "交月报")
		s.ends(turn, "done")
		s.later(11 * time.Minute)
		s.settle()
		if turn = s.running(); turn == nil || !strings.Contains(turn.cmd.UserPrompt, "「交月报」") || strings.Contains(turn.cmd.UserPrompt, "周报") {
			t.Fatalf("%+v", turn)
		}
	})
}

// What waits for something else than the goal says was meant for the goal as it was. It is
// not done behind his back, and the model hears that it is called off.
func TestAnotherGoalCallsOffWhatWaits(t *testing.T) {
	s := newSite(t)
	first, _ := s.asksFor("按钮改大一点")
	tid, turn := s.takesOn("登录页你盯到上线，按钮改完就部署到演练站")
	asks(t, s.h, turn.cmd, map[string]any{"action": "goal", "goal": "登录页上线，含部署"})
	asks(t, s.h, turn.cmd, map[string]any{"action": "wait", "until": "conversation", "thread_id": first, "then": "部署到演练站"})
	s.ends(turn, "done")
	turn = s.turn(tid, "先不部署了，只把文案改好")
	if note := s.rewords(turn, s.about(tid), "登录页文案改好，不部署"); !strings.Contains(note, "部署到演练站") || !strings.Contains(note, "已经取消") {
		t.Errorf("the model hears %q", note)
	}
	s.ends(turn, "done")
	s.checks("passed")
	s.settle()
	if turn = s.running(); turn != nil {
		t.Errorf("it begins all the same: %s", turn.cmd.UserPrompt)
	}
}

// What he changes on the page meanwhile, the turn knows nothing of, whatever the model
// writes down before or after that.
func TestAGoalChangedElsewhereMeanwhileIsNotWhatTheTurnMade(t *testing.T) {
	for _, first := range []string{"页面先改", "模型先改"} {
		t.Run(first, func(t *testing.T) {
			s := newSite(t)
			_, mid, turn := s.goal("登录页你盯到上线", "登录页上线")
			if first == "页面先改" {
				s.revises(mid, "登录页下线")
				s.rewords(turn, mid, "登录页上线，只做网页")
			} else {
				s.rewords(turn, mid, "登录页上线，只做网页")
				s.revises(mid, "登录页下线")
			}
			s.edit("login.go", "2")
			s.checks("passed")
			s.ends(turn, "done")
			s.wants(mid, "等你", "review", "执行期间目标或托管范围变了，login.go 改了还没有检查和提交。")
			if len(s.took) > 0 {
				t.Errorf("committed %v", s.took)
			}
		})
	}
}

// What he puts off in the same breath is what he wants now, whichever the model writes down
// first. And a reminder has nothing to do with what the goal says.
func TestWhatIsPutOffInTheSameBreathStillComes(t *testing.T) {
	t.Run("目标里另有一步", func(t *testing.T) {
		s := newSite(t)
		first, _ := s.asksFor("按钮改大一点")
		tid, turn := s.takesOn("登录页你盯到上线")
		asks(t, s.h, turn.cmd, map[string]any{"action": "goal", "goal": "登录页上线"})
		s.ends(turn, "done")
		turn = s.turn(tid, "只做网页版。按钮改完就部署到演练站")
		asks(t, s.h, turn.cmd, map[string]any{"action": "wait", "until": "conversation", "thread_id": first, "then": "把网页版部署到演练站"})
		if note := s.rewords(turn, s.about(tid), "登录页上线，只做网页版"); !strings.Contains(note, "还在等") || !strings.Contains(note, "把网页版部署到演练站") {
			t.Errorf("the model hears %q", note)
		}
		s.ends(turn, "done")
		s.checks("passed")
		s.settle()
		if turn = s.running(); turn == nil || !strings.Contains(turn.cmd.UserPrompt, "把网页版部署到演练站") {
			t.Fatalf("%+v", turn)
		}
	})
	t.Run("换了时间也换了说法", func(t *testing.T) {
		s := newSite(t)
		tid := another(t, s.h, "十分钟后把 README 改成中文", nil).ThreadID
		s.settle()
		turn := s.running()
		asks(t, s.h, turn.cmd, map[string]any{"action": "wait", "until": "time", "seconds": 600, "then": "把 README 改成中文"})
		s.ends(turn, "done")
		turn = s.turn(tid, "改成英文，二十分钟后")
		asks(t, s.h, turn.cmd, map[string]any{"action": "cancel_wait"})
		asks(t, s.h, turn.cmd, map[string]any{"action": "wait", "until": "time", "seconds": 1200, "then": "把 README 改成英文"})
		s.rewords(turn, s.about(tid), "把 README 改成英文 ")
		s.ends(turn, "done")
		s.later(21 * time.Minute)
		s.settle()
		if turn = s.running(); turn == nil || !strings.Contains(turn.cmd.UserPrompt, "把 README 改成英文") {
			t.Fatalf("%+v", turn)
		}
	})
	t.Run("前一半做完了又加一半", func(t *testing.T) {
		s := newSite(t)
		tid, mid, turn := s.goal("登录页你盯到上线", "登录页上线")
		s.edit("login.go", "2")
		s.checks("passed")
		s.ends(turn, "done")
		s.wants(mid, "等你", "confirm", "检查通过，已提交")
		turn = s.turn(tid, "还要加找回密码，十分钟后再做")
		asks(t, s.h, turn.cmd, map[string]any{"action": "wait", "until": "time", "seconds": 600, "then": "加找回密码"})
		s.rewords(turn, mid, "登录页上线，含找回密码")
		s.ends(turn, "done")
		s.later(11 * time.Minute)
		s.settle()
		if turn = s.running(); turn == nil {
			t.Fatal("it does not begin")
		}
		s.ends(turn, "done") // without a change
		if lane, phase, text, _ := s.shows(mid); phase == "confirm" || strings.Contains(text, "检查通过") {
			t.Errorf("what was made before counts for it: %s · %s · %s", lane, phase, text)
		}
	})
	t.Run("提醒他喝水", func(t *testing.T) {
		s := newSite(t)
		tid, mid, turn := s.goal("登录页你盯到上线", "登录页上线")
		s.ends(turn, "done")
		turn = s.turn(tid, "十分钟后提醒我喝水")
		asks(t, s.h, turn.cmd, map[string]any{"action": "wait", "until": "time", "seconds": 600, "then": "喝水", "answer_only": true})
		s.ends(turn, "done")
		turn = s.turn(tid, "登录页只做网页版")
		if note := s.rewords(turn, mid, "登录页上线，只做网页版"); !strings.Contains(note, "喝水") || !strings.Contains(note, "不动手") {
			t.Errorf("the model hears %q", note)
		}
		s.ends(turn, "done")
		s.drop()
		s.later(11 * time.Minute)
		s.h.tickControls(t.Context()) // it is due, and in line for the device
		if _, _, err := s.h.store.RewordMission(t.Context(), mid, "登录页下周上线", "owner", "他补了一句", true); err != nil {
			t.Fatal(err)
		}
		if items, err := s.h.store.ListMissionMailbox(t.Context(), mid); err != nil || items[len(items)-1].Status != "pending" || items[len(items)-1].Instruction != "喝水" {
			t.Errorf("%+v %v", items, err)
		}
		s.back()
		s.settle()
		if turn = s.running(); turn == nil || !strings.Contains(turn.cmd.UserPrompt, "「喝水」") {
			t.Fatalf("%+v", turn)
		}
	})
}
