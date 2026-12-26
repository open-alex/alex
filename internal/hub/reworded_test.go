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
		if _, refused := calls(t, s.h, next.cmd, "alex_mission_revise", map[string]any{"mission_id": mid, "goal": "都列出来", "reason": "他补了一句"}); !strings.Contains(refused, "也不用跟本人提") {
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
	})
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
