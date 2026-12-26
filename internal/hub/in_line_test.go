package hub

import (
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
)

// lined has a sentence begin once another conversation is done. It is about to be worked
// on when this returns. more goes into what is asked of Alex, and meanwhile is what he does
// while it still waits.
func (s *site) lined(words string, more map[string]any, meanwhile func(domain.ThreadID)) (domain.ThreadID, domain.MissionID, *aTurn) {
	s.t.Helper()
	s.checks("")
	first, _ := s.asksFor("按钮改大一点")
	tid := another(s.t, s.h, "按钮改完，"+words, nil).ThreadID
	s.settle()
	args := map[string]any{"action": "wait", "until": "conversation", "thread_id": first, "then": words}
	for k, v := range more {
		args[k] = v
	}
	turn := s.running()
	asks(s.t, s.h, turn.cmd, args)
	s.ends(turn, "done")
	mid := s.about(tid)
	s.wants(mid, "等条件", "waiting", "")
	if meanwhile != nil {
		meanwhile(tid)
	}
	s.checks("passed")
	s.settle()
	on := s.running()
	if on == nil || on.cmd.ThreadID != tid || !strings.Contains(on.cmd.UserPrompt, words) {
		s.t.Fatalf("it has not begun: %+v", on)
	}
	return tid, mid, on
}

func (s *site) isOver(mid domain.MissionID, over bool) {
	s.t.Helper()
	if got := missionStatus(s.t, s.h, mid); (got == domain.MissionCompleted) != over {
		s.t.Fatalf("%s: %+v", got, s.control(mid))
	}
}

// What had to wait for its turn ends like what he asks for right away: once it is checked
// and committed, nobody asks him whether it is done.
func TestWhatWaitedItsTurnIsOverOnceCommitted(t *testing.T) {
	s := newSite(t)
	tid, mid, turn := s.lined("给登录页加验证码", nil, nil)
	s.edit("title.go", "码")
	s.ends(turn, "done")
	s.isOver(mid, true)
	s.wants(mid, "刚完成", "done", "这一处改动检查通过，已提交到 mac 的 main")
	told := toldIn(t, s.h, tid)
	if last := told[len(told)-1]; !strings.HasPrefix(last, "这一处改动检查通过，已提交") {
		t.Errorf("he reads %q", last)
	}

	// What is to begin after it does, and is not told that he still has to look at it.
	third := another(t, s.h, "验证码做完再写公告", nil).ThreadID
	s.settle()
	receipt := asks(t, s.h, s.running().cmd, map[string]any{"action": "wait", "until": "conversation", "thread_id": tid, "then": "写公告"})["receipt"].(string)
	if !strings.Contains(receipt, "已经做完了，不用等") || strings.Contains(receipt, "还没确认") {
		t.Errorf("he reads %q", receipt)
	}
	s.ends(s.running(), "done")
	if got := s.about(third); got != "" {
		t.Errorf("there is %s for it", got)
	}

	// And what he says there next is a thing of its own, as after any other change.
	next := s.turn(tid, "验证码再大一点")
	s.edit("title.go", "大码")
	s.ends(next, "done")
	if got := s.about(tid); got == mid || got == "" {
		t.Errorf("belongs to %q, was %q", got, mid)
	}
}

// Not while something of it is not committed, however it comes to that in the end.
func TestWhatWaitedItsTurnStaysUntilItIsCommitted(t *testing.T) {
	t.Run("先别提交", func(t *testing.T) {
		s := newSite(t)
		s.understands(map[string]string{showFirst: "wait"})
		tid, mid, turn := s.lined("给登录页加验证码", nil, func(tid domain.ThreadID) {
			_, turn := s.says(tid, showFirst, nil)
			s.ends(turn, "done")
		})
		s.edit("title.go", "码")
		s.ends(turn, "done")
		s.isOver(mid, false)
		s.wants(mid, "等你", "review", keptWhy)
		s.says(tid, "检查并提交", nil)
		s.settle()
		s.isOver(mid, true)
	})
	t.Run("做到一半断了", func(t *testing.T) {
		s := newSite(t)
		tid, mid, turn := s.lined("给登录页加验证码", nil, nil)
		s.edit("title.go", "码")
		s.ends(turn, "failed")
		s.isOver(mid, false)
		next := s.turn(tid, "接着做")
		s.edit("title.go", "验证码")
		s.ends(next, "done")
		s.isOver(mid, true)
	})
}

// An answer is all there is to a question. It is not over if there was none, or while he
// is asked something himself.
func TestAQuestionThatWaitedItsTurnIsOverOnceAnswered(t *testing.T) {
	const question = "核对 README 有没有漏写的命令"
	t.Run("答完了", func(t *testing.T) {
		s := newSite(t)
		tid, mid, turn := s.lined(question, nil, nil)
		before := len(toldIn(t, s.h, tid))
		s.ends(turn, "done")
		s.isOver(mid, true)
		s.wants(mid, "刚完成", "done", "已回复")
		if told := toldIn(t, s.h, tid); len(told) != before {
			t.Errorf("the answer is there, and he is told on top of it: %q", told[before:])
		}
	})
	t.Run("没做完", func(t *testing.T) {
		s := newSite(t)
		tid, mid, turn := s.lined(question, nil, nil)
		s.ends(turn, "failed")
		s.isOver(mid, false)
		s.ends(s.turn(tid, "接着做"), "done")
		s.isOver(mid, true)
	})
	t.Run("问他选哪个", func(t *testing.T) {
		s := newSite(t)
		_, mid, turn := s.lined(question, nil, nil)
		putsQuestion(t, s.h, turn.cmd, s.mac.id, ways("漏了两条，要补上吗？", "补上", "README 写全", "先不动", "照旧"))
		s.ends(turn, "done")
		s.isOver(mid, false)
		s.picks(0)
		s.over("title.go", "写全")
		s.isOver(mid, true)
	})
}

// A turn that the device has lost is not over because it left nothing behind.
func TestWhatWaitedItsTurnIsNotOverIfItsTurnIsLost(t *testing.T) {
	s := newSite(t)
	tid, mid, turn := s.lined("核对 README 有没有漏写的命令", nil, nil)
	s.loses(turn)
	s.settle()
	if got := missionStatus(t, s.h, mid); got != domain.MissionActive || s.about(tid) != mid {
		t.Fatalf("%s: %+v", got, s.control(mid))
	}
}

// A goal that he has set, or said when it is done, is still his to close.
func TestWhatHasAGoalOfHisWaitsForHisWord(t *testing.T) {
	for name, tc := range map[string]struct {
		more      map[string]any
		meanwhile string
	}{
		"写了完成标准":    {more: map[string]any{"milestones": []string{"两种验证码都能用"}}},
		"目标不止这一件":   {more: map[string]any{"goal": "登录改版上线"}},
		"排着的时候定了目标": {meanwhile: "登录改版你负责到底"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSite(t)
			_, mid, turn := s.lined("给登录页加验证码", tc.more, func(tid domain.ThreadID) {
				if tc.meanwhile != "" {
					turn := s.turn(tid, tc.meanwhile)
					asks(t, s.h, turn.cmd, map[string]any{"action": "goal", "goal": "登录改版上线"})
					s.ends(turn, "done")
				}
			})
			s.edit("title.go", "码")
			s.ends(turn, "done")
			s.isOver(mid, false)
			s.wants(mid, "等你", "confirm", "已提交到 mac 的 main")
		})
	}
}
