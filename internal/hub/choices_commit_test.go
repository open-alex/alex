package hub

import (
	"net/http"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/store"
)

func ways(question string, options ...string) map[string]any {
	var list []map[string]string
	for i := 0; i < len(options); i += 2 {
		list = append(list, map[string]string{"name": options[i], "result": options[i+1]})
	}
	return map[string]any{"question": question, "options": list}
}

func (s *site) question() store.Choice {
	s.t.Helper()
	open := must(s.h.store.OpenChoices(s.t.Context(), ""))
	if len(open) != 1 {
		s.t.Fatalf("open questions: %+v", open)
	}
	return open[0]
}

func (s *site) answers(what string, body any) {
	s.t.Helper()
	if w := webCall(s.t, s.h, http.MethodPost, "/api/v1/choices/"+s.question().ID+"/"+what, body, nil); w.Code != http.StatusOK {
		s.t.Fatalf("%d %s", w.Code, w.Body)
	}
	s.settle()
}

func (s *site) picks(option int) { s.t.Helper(); s.answers("pick", map[string]any{"option": option}) }

func (s *site) over(edits ...string) {
	s.t.Helper()
	next := s.running()
	if next == nil {
		s.t.Fatal("nothing goes on")
	}
	for i := 0; i+1 < len(edits); i += 2 {
		s.edit(edits[i], edits[i+1])
	}
	s.ends(next, "done")
	s.settle()
}

// He wants to see one change first, and then answers a question about something else.
func TestAnAnswerLetsNoKeptChangeGo(t *testing.T) {
	for how, do := range map[string]func(*testing.T, *site, *aTurn){
		"a pick": func(t *testing.T, s *site, turn *aTurn) {
			putsQuestion(t, s.h, turn.cmd, s.mac.id, ways("页脚也换成新样式吗？", "可以", "页脚一起换", "先不动", "页脚照旧"))
			s.ends(turn, "done")
			s.picks(0)
			s.over()
		},
		"a pick, and more is changed": func(t *testing.T, s *site, turn *aTurn) {
			putsQuestion(t, s.h, turn.cmd, s.mac.id, ways("页脚也换成新样式吗？", "可以", "页脚一起换", "先不动", "页脚照旧"))
			s.ends(turn, "done")
			s.picks(0)
			s.over("footer.go", "2")
		},
		"the former tool": func(t *testing.T, s *site, turn *aTurn) {
			calls(t, s.h, turn.cmd, "alex_approval_request", map[string]any{"kind": "deploy", "summary": "页脚也换成新样式吗？"})
			s.ends(turn, "done")
			s.picks(0)
			s.over()
		},
	} {
		t.Run(how, func(t *testing.T) {
			s := newSite(t)
			s.understands(map[string]string{showFirst: "wait", "选了「可以」": "commit"})
			s.checks("passed")
			tid, mid := s.asksFor(showFirst)
			s.wants(mid, "等你", "review", keptWhy)
			do(t, s, s.turn(tid, "页脚打算怎么弄"))
			if s.begins() != 0 || len(s.took) != 0 {
				t.Fatalf("committed %v, which he wanted to see first", s.took)
			}
		})
	}
}

// Whoever judges what he said about a change has to know which question it answers.
func TestAJudgeIsToldWhatHeAnswered(t *testing.T) {
	const question = "页脚也换成新样式吗？"
	for how, answer := range map[string]func(s *site){
		"typed":  func(s *site) { s.says(s.question().Thread, "可以", nil); s.settle() },
		"picked": func(s *site) { s.picks(0) },
	} {
		t.Run(how, func(t *testing.T) {
			s := newSite(t)
			asked := s.understands(map[string]string{showFirst: "wait"})
			tid, _ := s.asksFor(showFirst)
			turn := s.turn(tid, "页脚打算怎么弄")
			putsQuestion(t, s.h, turn.cmd, s.mac.id, ways(question, "可以", "页脚一起换", "先不动", "页脚照旧"))
			s.ends(turn, "done")
			answer(s)
			s.over()
			s.checks("passed")
			s.settle()
			if all := strings.Join(asked(), "\n"); !strings.Contains(all, question) {
				t.Fatalf("the question is not there:\n%s", all)
			}
			if s.begins() != 0 {
				t.Fatalf("committed %v", s.took)
			}
		})
	}
}

// An option may be to commit. The turn that carries it out has that done.
func TestAPickMayBeToCommit(t *testing.T) {
	s := newSite(t)
	s.understands(map[string]string{showFirst: "wait"})
	s.checks("passed")
	tid, mid := s.asksFor(showFirst)
	s.wants(mid, "等你", "review", keptWhy)
	turn := s.turn(tid, "看过了，还要做什么")
	putsQuestion(t, s.h, turn.cmd, s.mac.id, ways("按钮那处现在提交吗？", "提交", "按钮改动进主线", "再等等", "先留着"))
	s.ends(turn, "done")
	s.picks(0)
	next := s.running()
	asks(t, s.h, next.cmd, map[string]any{"action": "check"})
	s.ends(next, "done")
	s.settle()
	if s.begins() != 1 {
		t.Fatalf("committed %d times", s.begins())
	}
}

// What is left to decide does not go with an earlier change that is finished.
func TestAQuestionOutlivesAnEarlierChange(t *testing.T) {
	for how, earlier := range map[string]func(t *testing.T, s *site) *aTurn{
		"its check ends": func(_ *testing.T, s *site) *aTurn {
			tid, mid := s.asksFor("按钮改大一点")
			s.wants(mid, "正在做", "checking", "正在独立检查")
			return s.turn(tid, "接下来该做哪个")
		},
		"he has it committed": func(_ *testing.T, s *site) *aTurn {
			s.understands(map[string]string{showFirst: "wait"})
			s.checks("passed")
			tid, mid := s.asksFor(showFirst)
			s.wants(mid, "等你", "review", keptWhy)
			return s.turn(tid, "接下来该做哪个")
		},
	} {
		t.Run(how, func(t *testing.T) {
			s := newSite(t)
			turn := earlier(t, s)
			putsQuestion(t, s.h, turn.cmd, s.mac.id, ways("接下来先做哪个？", "页脚", "半天", "首页", "一天"))
			s.ends(turn, "done")
			q := s.question()
			if how == "its check ends" {
				s.checks("passed")
			} else {
				s.says(q.Thread, "检查并提交", nil)
			}
			s.settle()
			if s.begins() != 1 {
				t.Fatalf("the earlier change was committed %d times", s.begins())
			}
			if now := s.question(); now.ID != q.ID {
				t.Fatalf("%+v", now)
			}
			s.picks(0)
			if next := s.running(); next == nil || next.cmd.SessionID != turn.cmd.SessionID || !strings.Contains(next.cmd.UserPrompt, "半天") {
				t.Fatalf("%+v", next)
			}
			s.over("footer.go", "2")
			if s.begins() != 2 {
				t.Fatalf("what came of his answer was committed %d times", s.begins()-1)
			}
		})
	}
}

// Half of something waits for a question that he has put off.
func TestWhatIsPutOffIsNotCommitted(t *testing.T) {
	s := newSite(t)
	s.checks("passed")
	tid := atHome(t, s.h, "把标题改短，拿不准就问我", nil).ThreadID
	s.settle()
	turn := s.running()
	s.edit("title.go", "half")
	putsQuestion(t, s.h, turn.cmd, s.mac.id, ways("短到几个字？", "六个字", "要改两处", "十个字", "只改一处"))
	s.ends(turn, "done")
	s.answers("dismiss", nil)
	s.ends(s.turn(tid, "今天星期几"), "done")
	s.settle()
	if lane, _, detail, _ := s.shows(s.about(tid)); s.begins() != 0 || lane != "等你" {
		t.Fatalf("committed %v; %s %s", s.took, lane, detail)
	}
	// Once it has gone on with it, that is finished.
	s.turn(tid, "那就六个字，改完")
	s.over("title.go", "whole")
	s.settle()
	if s.begins() != 1 {
		t.Fatalf("committed %d times", s.begins())
	}
}
