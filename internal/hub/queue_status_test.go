package hub

import (
	"net/http"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
)

// Stop the second task before or after it begins. An answer to a different
// question is not the result the third one needs.
func TestAQuestionDoesNotFinishWorkHeStoppedInLine(t *testing.T) {
	for _, before := range []bool{false, true} {
		how := "开始以后叫停"
		if before {
			how = "还没开始就取消等待"
		}
		for _, action := range []string{"继续", "不做了"} {
			t.Run(how+"，"+action, func(t *testing.T) {
				t.Parallel()
				s, second, third, mid := stoppedInLine(t, before)
				s.ends(s.turn(second, "日志在哪"), "done")
				s.wants(mid, "等你", "review", "没做完")
				if next := s.running(); next != nil {
					t.Fatalf("an unrelated answer started %q", next.cmd.UserPrompt)
				}
				turn := s.turn(second, action)
				want := domain.MissionCompleted
				if action == "不做了" {
					asks(t, s.h, turn.cmd, map[string]any{"action": "drop"})
					want = domain.MissionArchived
				}
				s.ends(turn, "done")
				if got := missionStatus(t, s.h, mid); got != want {
					t.Fatalf("got %s, want %s", got, want)
				}
				if next := s.running(); next == nil || next.cmd.ThreadID != third || strings.Contains(next.cmd.UserPrompt, "本人说那件不做了") != (want == domain.MissionArchived) {
					t.Fatalf("wrong handoff: %+v", next)
				}
			})
		}
	}
}

func stoppedInLine(t *testing.T, before bool) (*site, domain.ThreadID, domain.ThreadID, domain.MissionID) {
	t.Helper()
	if !before {
		s, second, third, mid, turn := threeInLine(t)
		mustStop(t, s.h, second, "")
		s.settle()
		s.ends(turn, "killed")
		return s, second, third, mid
	}
	s := newSite(t)
	s.checks("")
	first, _ := s.asksFor("按钮改大一点")
	queue := func(after domain.ThreadID, text string) domain.ThreadID {
		t.Helper()
		tid := another(t, s.h, "前一件做完再"+text, nil).ThreadID
		s.settle()
		turn := s.running()
		asks(t, s.h, turn.cmd, map[string]any{"action": "wait", "until": "conversation", "thread_id": after, "then": text})
		s.ends(turn, "done")
		return tid
	}
	second := queue(first, question)
	third := queue(second, "写公告")
	mid := s.about(second)
	if code, body := s.onPage(mid, "cancel-wait", map[string]any{"generation": s.control(mid).Generation}); code != http.StatusOK {
		t.Fatal(code, body)
	}
	s.checks("passed")
	s.settle()
	return s, second, third, mid
}

// He may call a wait off in the same turn he set it, and then register it
// again. The receipt is not an answer and the new wait need only run once.
func TestReplacingACancelledWaitInLine(t *testing.T) {
	s := newSite(t)
	s.checks("")
	first, _ := s.asksFor("按钮改大一点")
	tid := another(t, s.h, "按钮改完再"+question, nil).ThreadID
	s.settle()
	turn := s.running()
	wait := map[string]any{"action": "wait", "until": "conversation", "thread_id": first, "then": question}
	asks(t, s.h, turn.cmd, wait)
	asks(t, s.h, turn.cmd, map[string]any{"action": "cancel_wait"})
	s.ends(turn, "done")
	mid := s.about(tid)
	s.wants(mid, "等你", "review", "等待已取消")
	turn = s.turn(tid, "还是等它吧")
	asks(t, s.h, turn.cmd, wait)
	s.ends(turn, "done")
	s.wants(mid, "等条件", "waiting", "")
	s.checks("passed")
	s.settle()
	turn = s.running()
	if turn == nil || turn.cmd.ThreadID != tid || !strings.Contains(turn.cmd.UserPrompt, question) {
		t.Fatalf("the replacement never began: %+v", turn)
	}
	s.ends(turn, "done")
	s.isOver(mid, true)
}
