package hub

import (
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
)

// rewords is the model putting into the record what he has just said.
func (s *site) rewords(turn *aTurn, mid domain.MissionID, goal string) {
	s.t.Helper()
	if _, refused := calls(s.t, s.h, turn.cmd, "alex_mission_revise", map[string]any{"mission_id": mid, "goal": goal, "reason": "他改主意了"}); refused != "" {
		s.t.Fatal(refused)
	}
	if _, rev := latestGoal(s.t, s.h, mid); rev.Goal != goal {
		s.t.Fatalf("%+v", rev)
	}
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
		if code, body := s.confirms(mid, ""); code != 200 {
			t.Fatal(code, body)
		}
		next := s.turn(tid, "手机上也要能用")
		if _, refused := calls(t, s.h, next.cmd, "alex_mission_revise", map[string]any{"mission_id": mid, "goal": "手机上也能用", "reason": "他补了一句"}); refused != "请先重新打开事项" {
			t.Errorf("the model hears %q", refused)
		}
	})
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

// He adds something to what waits for its turn. It still begins when that comes.
func TestWhatWaitsIsRewordedAndStillComes(t *testing.T) {
	s := newSite(t)
	tid, mid, turn := s.lined("给登录页加验证码", nil, func(tid domain.ThreadID) {
		turn := s.turn(tid, "验证码要图形的，别用短信")
		s.rewords(turn, s.about(tid), "给登录页加图形验证码")
		s.ends(turn, "done")
		s.wants(s.about(tid), "等条件", "waiting", "")
	})
	if !strings.Contains(turn.cmd.UserPrompt, "现在要做的是「给登录页加图形验证码」") {
		t.Errorf("nobody tells the model what it is to do now: %s", turn.cmd.UserPrompt)
	}
	s.edit("title.go", "码")
	s.ends(turn, "done")
	s.isOver(mid, true)
	if told := toldIn(t, s.h, tid); !strings.HasPrefix(told[len(told)-1], "这一处改动检查通过，已提交") {
		t.Errorf("he reads %q", told)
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
