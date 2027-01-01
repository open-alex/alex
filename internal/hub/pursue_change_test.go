package hub

import (
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
)

// pursues is a goal that Alex goes on with, whose first turn has changed a file.
func (s *site) pursues(criteria ...string) (domain.ThreadID, domain.MissionID, *aTurn) {
	s.t.Helper()
	tid := another(s.t, s.h, "登录页你负责到底", nil).ThreadID
	s.settle()
	turn := s.running()
	if turn == nil {
		s.t.Fatal("the goal reached nobody")
	}
	mid := asks(s.t, s.h, turn.cmd, map[string]any{"action": "goal", "goal": "登录页上线", "milestones": criteria})["mission_id"].(string)
	s.edit("login.go", "2")
	return tid, domain.MissionID(mid), turn
}

// round is what Alex begins by itself, if anything.
func (s *site) round() *aTurn {
	s.t.Helper()
	carryOn(s.t.Context(), s.h)
	s.settle()
	return s.running()
}

func (s *site) isRound(tid domain.ThreadID, has ...string) *aTurn {
	s.t.Helper()
	turn := s.round()
	if turn == nil || turn.cmd.ThreadID != tid {
		r := pursuitIn(s.t.Context(), s.h, tid)
		lane, phase, detail, _ := s.shows(r.Mission)
		s.t.Fatalf("no round of this goal: %+v, %s %s %s, %+v", turn, lane, phase, detail, r)
	}
	for _, text := range has {
		if !strings.Contains(turn.cmd.UserPrompt, text) {
			s.t.Fatalf("does not say %q:\n%s", text, turn.cmd.UserPrompt)
		}
	}
	return turn
}

func (s *site) atRest() {
	s.t.Helper()
	if turn := s.round(); turn != nil {
		s.t.Fatalf("it goes on: %s", turn.cmd.UserPrompt)
	}
}

// What a round has changed is checked and committed before the next one begins, and he
// sees it being checked. What did not pass is what the next one begins with.
func TestTheChangesOfAGoalAreCheckedBetweenItsRounds(t *testing.T) {
	s := newSite(t)
	tid, mid, turn := s.pursues("能登录", "能退出")
	s.ends(turn, "done")
	if it := s.wants(mid, "正在做", "checking", "正在独立检查"); it.Goal == nil || it.Goal.Round != 1 || it.Goal.Total != 2 {
		t.Fatalf("%+v", it.Goal)
	}
	s.atRest()
	s.checks("failed")
	s.settle()
	for range 2 { // the repairs belong to the round
		mend := s.running()
		if mend == nil || !strings.Contains(mend.cmd.UserPrompt, "未通过") {
			t.Fatalf("no repair: %+v", mend)
		}
		s.wants(mid, "正在做", "repairing", "返修")
		s.edit("login.go", "2"+string(mend.cmd.CommandID))
		s.ends(mend, "done")
		s.settle()
	}
	if told := toldIn(t, s.h, tid); !strings.HasSuffix(told[len(told)-1], "下一轮接着做。") {
		t.Fatalf("%q", told)
	}
	second := s.isRound(tid, "第 2 轮", "没通过检查：", "calculation mismatch")
	s.edit("login.go", "3")
	s.checks("passed")
	s.ends(second, "done")
	s.settle()
	if left := s.left(); len(left) > 0 {
		t.Fatalf("没提交的 %v", left)
	}
	if told := toldIn(t, s.h, tid); !strings.HasSuffix(told[len(told)-1], "接着看目标还差什么。") {
		t.Fatalf("%q", told)
	}
	third := s.isRound(tid, "第 3 轮")
	if strings.Contains(third.cmd.UserPrompt, "没通过检查") {
		t.Fatal(third.cmd.UserPrompt)
	}
	s.wants(mid, "正在做", "working", "第 3 轮")
}

// Only he can say whether a file may go. The goal waits for that, and goes on after it.
func TestAGoalWaitsForHisWordOnItsChanges(t *testing.T) {
	s := newSite(t)
	tid, mid, turn := s.pursues("能登录", "能退出")
	s.edit("title.go", "")
	s.ends(turn, "done")
	s.wants(mid, "等你", "review", "删掉了 title.go。")
	s.atRest()
	s.wants(mid, "等你", "review", "删掉了 title.go。")
	if r := pursuitOf(t.Context(), s.h, mid); !r.active() || !r.His {
		t.Fatalf("%+v", r)
	}
	s.says(tid, "检查并提交", nil)
	s.checks("passed")
	s.settle()
	if left := s.left(); len(left) > 0 {
		t.Fatalf("没提交的 %v", left)
	}
	s.isRound(tid, "第 2 轮")
}

// He wants to see it before it is committed, which ends neither the goal nor his say.
func TestAGoalGoesOnWithWhatIsNotToBeCommittedYet(t *testing.T) {
	s := newSite(t)
	s.understands(map[string]string{"先别提交": "wait"})
	s.checks("passed")
	tid := another(t, s.h, "登录页你负责到底，先别提交", nil).ThreadID
	s.settle()
	turn := s.running()
	mid := domain.MissionID(asks(t, s.h, turn.cmd, map[string]any{"action": "goal", "goal": "登录页上线", "milestones": []string{"能登录", "能退出"}})["mission_id"].(string))
	s.edit("login.go", "2")
	s.ends(turn, "done")
	s.settle()
	second := s.isRound(tid, "第 2 轮")
	s.ends(second, "done")
	if left := s.left(); len(left) != 1 || s.begins() > 0 {
		t.Fatalf("没提交的 %v", left)
	}
	if r := pursuitOf(t.Context(), s.h, mid); !r.active() {
		t.Fatalf("%+v", r)
	}
}
