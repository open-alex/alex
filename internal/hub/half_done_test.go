package hub

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// breaksOff is how a turn ends that he did not end himself.
var breaksOff = map[string]func(s *site, turn *aTurn){
	"额度用完": func(s *site, turn *aTurn) { s.hitsLimit(turn, 10*time.Hour) },
	"出错":   func(s *site, turn *aTurn) { s.ends(turn, "failed") },
}

const (
	twoColumns = "把登录页改成两列"
	bothHeld   = "前面「把登录页改成两列」没做完，login.go、title.go 改了还没有检查和提交。"
)

// saysOfHalf is what a model says when it is asked whether he has had something finished.
func (s *site) saysOfHalf(answer string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.small = func(prompt string) string {
		if strings.Contains(prompt, "unfinished_requests") {
			return answer
		}
		return ""
	}
}

// halfAndMore has one thing break off halfway, and another one that he says next done.
func halfAndMore(t *testing.T, how string) (s *site, tid domain.ThreadID, mid domain.MissionID) {
	t.Helper()
	s = newSite(t)
	tid, turn := s.takesOn(twoColumns)
	s.edit("login.go", "半截")
	breaksOff[how](s, turn)
	s.checks("passed")
	turn = s.turn(tid, "标题也改短一点")
	s.edit("title.go", "短")
	s.ends(turn, "done")
	return s, tid, mustThread(t, s.h, tid).MissionID
}

// What he says next is done, and what broke off before it is not. He is asked about that,
// and neither is checked or committed until he has said so.
func TestAHalfIsNotCommittedWithWhatHeSaysNext(t *testing.T) {
	for how := range breaksOff {
		for then, does := range map[string]func(s *site, tid domain.ThreadID){
			"按了继续": func(s *site, tid domain.ThreadID) {
				turn := s.turn(tid, "继续")
				s.edit("login.go", "两列")
				s.ends(turn, "done")
			},
			"按了继续，没有要再改的": func(s *site, tid domain.ThreadID) { s.ends(s.turn(tid, "继续"), "done") },
			"换个说法让它做完": func(s *site, tid domain.ThreadID) {
				turn := s.turn(tid, "两列那个接着弄好")
				s.edit("login.go", "两列")
				s.ends(turn, "done")
			},
			"检查并提交": func(s *site, tid domain.ThreadID) { s.says(tid, "检查并提交", nil) },
		} {
			t.Run(how+"，"+then, func(t *testing.T) {
				t.Parallel()
				s, tid, mid := halfAndMore(t, how)
				s.wants(mid, "等你", "review", bothHeld)
				if len(s.took)+len(s.titles) != 0 {
					t.Fatalf("检查了 %v，提交了 %v", s.titles, s.took)
				}
				told := toldIn(t, s.h, tid)
				if want := bothHeld + "想接着做，在这里说一声。不用再改的话，回「检查并提交」。"; len(told) == 0 || told[len(told)-1] != want {
					t.Fatalf("说的是 %q", told)
				}
				does(s, tid)
				if left := s.left(); len(left) != 0 {
					t.Fatalf("还剩 %v：%+v", left, s.control(mid).Uncommitted)
				}
				s.isOver(mid, true)
			})
		}
	}
}

// Stop leaves the changed files on disk. A later request in this same
// thread, even after a restart, cannot consent to committing those files.
func TestStopDoesNotApproveAChangeWithTheNextRequest(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run(map[bool]string{false: "同一会话", true: "重启后"}[restart], func(t *testing.T) {
			s := newSite(t)
			tid, turn := s.takesOn(twoColumns)
			s.edit("login.go", "半截")
			mustStop(t, s.h, tid, "正在停止")
			s.ends(turn, "killed")
			if restart {
				s.restart()
			}
			s.checks("passed")
			turn = s.turn(tid, "标题也改短一点")
			s.edit("title.go", "短")
			s.ends(turn, "done")
			mid := mustThread(t, s.h, tid).MissionID
			if len(s.took)+len(s.titles) != 0 {
				t.Fatalf("检查了 %v，提交了 %v", s.titles, s.took)
			}
			s.wants(mid, "等你", "review", bothHeld)
			s.ends(s.turn(tid, "日志在哪"), "done")
			if len(s.took) != 0 {
				t.Fatalf("只问日志却提交了 %v", s.took)
			}
			if restart {
				s.says(tid, "检查并提交", nil)
			} else {
				turn = s.turn(tid, "继续")
				s.edit("login.go", "两列")
				s.ends(turn, "done")
			}
			if left := s.left(); len(left) != 0 {
				t.Fatalf("仍未提交 %v", left)
			}
			s.isOver(mid, true)
		})
	}
}

// Whatever else he has done after it, the half is still one.
func TestAHalfStaysOneHoweverMuchComesAfterIt(t *testing.T) {
	s, tid, mid := halfAndMore(t, "出错")
	turn := s.turn(tid, "按钮再大一点")
	s.edit("notes.md", "大")
	s.ends(turn, "done")
	s.wants(mid, "等你", "review", "前面「把登录页改成两列」没做完，login.go、notes.md、title.go 改了还没有检查和提交。")
	s.ends(s.turn(tid, "日志在哪"), "done")
	s.wants(mid, "等你", "review", "前面「把登录页改成两列」没做完")
	if len(s.took) != 0 {
		t.Fatalf("提交了 %v", s.took)
	}
}

// Several sentences may be one turn, and then all of them are half done.
func TestAHalfOfSeveralSentences(t *testing.T) {
	s := newSite(t)
	tid, turn := s.takesOn("日志在哪")
	s.says(tid, twoColumns, map[string]any{"harness": "fake"})
	held, _ := s.says(tid, "按钮再大一点", nil)
	s.ends(turn, "done")
	if turn = s.running(); turn == nil || turn.cmd.UserPrompt != twoColumns {
		t.Fatalf("那一轮要做的是 %+v", turn)
	}
	mustSteer(t, s.h, held)
	s.edit("login.go", "半截")
	s.ends(turn, "failed")
	s.checks("passed")
	turn = s.turn(tid, "标题也改短一点")
	s.edit("title.go", "短")
	s.ends(turn, "done")
	s.wants(mustThread(t, s.h, tid).MissionID, "等你", "review", "前面「把登录页改成两列」等 2 句没做完，login.go、title.go 改了还没有检查和提交。")
}

// He goes on with it at once, in whatever words, and is asked nothing. One that breaks off
// once more is not finished either.
func TestHeHasAHalfFinished(t *testing.T) {
	for how, breaks := range breaksOff {
		for _, says := range []string{"继续", "接着把两列做完", twoColumns} {
			t.Run(how+"，"+says, func(t *testing.T) {
				t.Parallel()
				s := newSite(t)
				tid, turn := s.takesOn(twoColumns)
				s.edit("login.go", "半截")
				breaks(s, turn)
				was := len(toldIn(t, s.h, tid))
				s.checks("passed")
				turn = s.turn(tid, says)
				s.edit("login.go", "两列")
				s.ends(turn, "done")
				if left := s.left(); len(left) != 0 {
					t.Fatalf("还剩 %v：%+v", left, s.control(mustThread(t, s.h, tid).MissionID).Uncommitted)
				}
				if told := toldIn(t, s.h, tid)[was:]; len(told) != 1 || !strings.Contains(told[0], "已提交") {
					t.Fatalf("说的是 %q", told)
				}
			})
		}
	}
	t.Run("继续也断了，又说了别的", func(t *testing.T) {
		s := newSite(t)
		tid, turn := s.takesOn(twoColumns)
		for _, half := range []string{"半截", "大半"} {
			s.edit("login.go", half)
			s.ends(turn, "failed")
			turn = s.turn(tid, "继续")
		}
		s.edit("login.go", "九成")
		s.ends(turn, "failed")
		s.checks("passed")
		turn = s.turn(tid, "标题也改短一点")
		s.edit("title.go", "短")
		s.ends(turn, "done")
		s.wants(mustThread(t, s.h, tid).MissionID, "等你", "review", bothHeld)
	})
}

// The executor may have been through with it when it broke off, and find nothing left to do.
// He has had it finished all the same. If he only asks something, he is not told once more.
func TestHeHasAHalfFinishedThatNeedsNoMore(t *testing.T) {
	for how, breaks := range breaksOff {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			s := newSite(t)
			tid, turn := s.takesOn(twoColumns)
			s.edit("login.go", "两列")
			breaks(s, turn)
			s.checks("passed")
			s.ends(s.turn(tid, "日志在哪"), "done")
			mid := mustThread(t, s.h, tid).MissionID
			s.wants(mid, "等你", "review", "login.go 改了还没有检查和提交")
			was := toldIn(t, s.h, tid)
			s.ends(s.turn(tid, "日志有多大"), "done")
			if told := toldIn(t, s.h, tid); len(told) != len(was) || len(s.took) != 0 {
				t.Fatalf("提交了 %v，又说了 %q", s.took, told[len(was):])
			}
			s.saysOfHalf("breaks")
			s.ends(s.turn(tid, "接着弄"), "done")
			told := toldIn(t, s.h, tid)
			if len(told) != len(was)+1 || !strings.HasPrefix(told[len(was)], "前面「把登录页改成两列」没做完") { // nobody can tell, so it is up to him
				t.Fatalf("说的是 %q", told[len(was):])
			}
			s.saysOfHalf("")
			s.ends(s.turn(tid, "接着把两列做完"), "done")
			if left := s.left(); len(left) != 0 {
				t.Fatalf("还剩 %v：%+v", left, s.control(mid).Uncommitted)
			}
			if told = toldIn(t, s.h, tid)[len(told):]; len(told) != 1 || !strings.Contains(told[0], "已提交") {
				t.Fatalf("说的是 %q", told)
			}
		})
	}
}

// It broke off when all was there already, so the turn after it has nothing left to change.
func TestHeGoesOnWithNothingLeftToChange(t *testing.T) {
	for how, breaks := range breaksOff {
		for _, words := range []string{"继续", twoColumns} {
			t.Run(how+"，"+words, func(t *testing.T) {
				t.Parallel()
				s := newSite(t)
				s.checks("passed")
				tid, turn := s.takesOn(twoColumns)
				s.edit("login.go", "两列")
				breaks(s, turn)
				s.ends(s.turn(tid, words), "done")
				if told := toldIn(t, s.h, tid); len(s.left()) != 0 || len(told) == 0 || !strings.Contains(told[len(told)-1], "已提交") {
					t.Fatalf("还剩 %v，说的是 %q", s.left(), told)
				}
			})
		}
	}
}

// He wants to know whether it passes, half done or not. That is no word to commit the half,
// however it is said, and he hears what is still missing. Then it is up to him again.
func TestAHalfThatHeHasCheckedAgain(t *testing.T) {
	recheck := map[string]func(s *site, tid domain.ThreadID){
		"他打的": func(s *site, tid domain.ThreadID) { s.says(tid, "重新检查", nil) },
		"他说的，模型照做": func(s *site, tid domain.ThreadID) {
			turn := s.turn(tid, "再跑一遍检查，看看现在能不能过")
			asks(s.t, s.h, turn.cmd, map[string]any{"action": "recheck"})
			s.ends(turn, "done")
		},
	}
	const passed = "检查通过了，前面「把登录页改成两列」没做完，所以还没提交。"
	for how, does := range recheck {
		for then, says := range map[string]string{"检查并提交": "检查并提交", "没有要再改的": "接着把两列做完", "只问一句": "日志在哪"} {
			t.Run(how+"，"+then, func(t *testing.T) {
				t.Parallel()
				s, tid, mid := halfAndMore(t, "出错")
				was := len(toldIn(t, s.h, tid))
				does(s, tid)
				s.settle()
				s.wants(mid, "等你", "review", passed)
				if told := toldIn(t, s.h, tid)[was:]; len(s.took) != 0 || len(s.titles) != 1 || len(told) != 1 || told[0] != passed+"想接着做，在这里说一声。不用再改的话，回「检查并提交」。" {
					t.Fatalf("检查了 %v，提交了 %v，说的是 %q", s.titles, s.took, told)
				}
				if _, turn := s.says(tid, says, nil); turn != nil {
					s.ends(turn, "done")
				}
				if then != "只问一句" {
					if left := s.left(); len(left) != 0 {
						t.Fatalf("还剩 %v：%+v", left, s.control(mid).Uncommitted)
					}
					return
				}
				s.wants(mid, "等你", "review", passed)
				if told := toldIn(t, s.h, tid)[was:]; len(s.took) != 0 || len(told) != 1 {
					t.Fatalf("提交了 %v，说的是 %q", s.took, told)
				}
			})
		}
		for then, want := range map[string]string{"返修也没通过": "独立检查尚未通过", "返修以后通过了": passed} {
			t.Run(how+"，没通过，"+then, func(t *testing.T) {
				t.Parallel()
				s, tid, mid := halfAndMore(t, "出错")
				s.checks("failed")
				does(s, tid)
				s.settle()
				for i, turn := 0, s.running(); turn != nil; i, turn = i+1, s.running() { // it is mended as ever, and a half is still one after that
					if turn.cmd.ThreadID != tid || i > 1 {
						t.Fatalf("还在做 %s", turn.cmd.UserPrompt)
					}
					if want == passed {
						s.checks("passed")
					}
					s.edit("title.go", strings.Repeat("短", i+2))
					s.ends(turn, "done")
				}
				s.wants(mid, "等你", "review", want)
				if len(s.took) != 0 || s.now["title.go"] == "短" {
					t.Fatalf("提交了 %v，没有返修：%+v", s.took, s.control(mid).Uncommitted)
				}
			})
		}
	}
}

// That he has it gone on with counts only once that is done. If it breaks off as well, or
// he stops it, what he says next has not finished anything, though none of it has changed
// a file.
func TestAHalfThatWasNotFinishedEither(t *testing.T) {
	for how, over := range map[string]func(*site, *aTurn){
		"出错":   func(s *site, turn *aTurn) { s.ends(turn, "failed") },
		"断了联系": (*site).loses,
		"他停下了": func(s *site, turn *aTurn) {
			mustStop(s.t, s.h, turn.cmd.ThreadID, "")
			s.ends(turn, "killed")
		},
	} {
		for _, next := range []string{"日志在哪", "标题也改短一点"} {
			t.Run(how+"，"+next, func(t *testing.T) {
				t.Parallel()
				s := newSite(t)
				tid, turn := s.takesOn(twoColumns)
				s.edit("login.go", "半截")
				s.ends(turn, "failed")
				s.checks("passed")
				over(s, s.turn(tid, "接着弄"))
				if turn = s.turn(tid, next); next != "日志在哪" {
					s.edit("title.go", "短")
				}
				s.ends(turn, "done")
				mid := mustThread(t, s.h, tid).MissionID
				if len(s.took) != 0 {
					t.Fatalf("提交了 %v", s.took)
				}
				s.wants(mid, "等你", "review", "改了还没有检查和提交")
				s.ends(s.turn(tid, "接着弄"), "done")
				if left := s.left(); len(left) != 0 {
					t.Fatalf("还剩 %v：%+v", left, s.control(mid).Uncommitted)
				}
			})
		}
	}
}

// What he said to go on with it ran out of quota as well, and Alex went on with that when it
// was back. That has been done then, though the turn he said it for was not.
func TestAHalfThatAlexWentOnWith(t *testing.T) {
	for name, more := range map[string]string{"又改了一点": "大半", "还没来得及改": ""} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newSite(t)
			tid, turn := s.takesOn(twoColumns)
			s.edit("login.go", "半截")
			s.ends(turn, "failed")
			s.checks("passed")
			turn = s.turn(tid, "接着弄")
			if more != "" {
				s.edit("login.go", more)
			}
			s.hitsLimit(turn, 10*time.Hour)
			was := len(toldIn(t, s.h, tid))
			turn = s.quotaBack(tid, 10*time.Hour+time.Minute)
			s.edit("login.go", "两列")
			s.ends(turn, "done")
			if left := s.left(); len(left) != 0 {
				t.Fatalf("还剩 %v：%+v", left, s.control(mustThread(t, s.h, tid).MissionID).Uncommitted)
			}
			if told := toldIn(t, s.h, tid)[was:]; len(told) != 1 || !strings.Contains(told[0], "已提交") {
				t.Fatalf("说的是 %q", told)
			}
		})
	}
}

// He says it with something else while a turn is at work, and the turn for both breaks off
// before anybody has looked at the first. It has not been gone on with either.
func TestAHalfThatHeOnlyAddedTo(t *testing.T) {
	s := newSite(t)
	tid, turn := s.takesOn(twoColumns)
	s.edit("login.go", "半截")
	s.ends(turn, "failed")
	s.checks("passed")
	turn = s.turn(tid, "日志在哪")
	s.says(tid, "两列也接着弄完", nil)
	s.says(tid, "按钮再大一点", nil)
	s.ends(turn, "done") // both of them are the next one
	s.ends(s.running(), "failed")
	turn = s.turn(tid, "标题也改短一点")
	s.edit("title.go", "短")
	s.ends(turn, "done")
	s.wants(mustThread(t, s.h, tid).MissionID, "等你", "review", bothHeld)
	if len(s.took) != 0 {
		t.Fatalf("提交了 %v", s.took)
	}
}

// Nobody can say whether he has had it finished, so he is asked.
func TestAHalfThatNobodyCanTellAbout(t *testing.T) {
	for name, answer := range map[string]string{"没问到": "breaks", "太久没答": "takes too long", "答不准": `{"choice":"goes_on","sure":0.55}`} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newSite(t)
			tid, turn := s.takesOn(twoColumns)
			s.edit("login.go", "半截")
			s.ends(turn, "failed")
			s.checks("passed")
			s.saysOfHalf(answer)
			turn = s.turn(tid, "接着弄，标题也短一点")
			s.edit("title.go", "短")
			s.ends(turn, "done")
			s.wants(mustThread(t, s.h, tid).MissionID, "等你", "review", bothHeld)
			if len(s.took) != 0 {
				t.Fatalf("提交了 %v", s.took)
			}
		})
	}
}

// What he asked for in another conversation about the same goal goes no further with it.
func TestAHalfOfAnotherConversation(t *testing.T) {
	s := newSite(t)
	other, turn := s.takesOn("登录页还差什么")
	s.ends(turn, "done")
	tid, mid, turn := s.goal("登录页你盯到上线", "登录页上线")
	if code, body := s.onPage(mid, "threads", map[string]any{"thread_id": other}); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	s.edit("login.go", "半截")
	s.ends(turn, "failed")
	s.checks("passed")
	turn = s.turn(other, "标题改短")
	s.edit("title.go", "短")
	s.ends(turn, "done")
	s.wants(mid, "等你", "failed", "还有 2 个文件改了没提交：login.go、title.go") // it broke off there, and that comes first
	for _, id := range []domain.ThreadID{tid, other} {
		if told := toldIn(t, s.h, id); len(told) == 0 || !strings.Contains(told[len(told)-1], "前面「登录页你盯到上线」没做完，login.go、title.go 改了还没有检查和提交。") {
			t.Errorf("说的是 %q", told)
		}
	}
	if len(s.took) != 0 {
		t.Fatalf("提交了 %v", s.took)
	}
	turn = s.turn(tid, "继续")
	s.edit("login.go", "两列")
	s.ends(turn, "done")
	if left := s.left(); len(left) != 0 || !slices.Contains(s.took, "login.go") {
		t.Fatalf("还剩 %v：%+v", left, s.control(mid).Uncommitted)
	}
}

// Where nothing is committed he is to have it checked once more, and that is what he gets.
func TestAHalfThatIsOnlyChecked(t *testing.T) {
	s := newSite(t)
	all, err := s.h.store.HostedProjects(t.Context())
	if err != nil || len(all) == 0 {
		t.Fatal(err, all)
	}
	p := all[0].ProjectPolicy
	p.Finish = "verify"
	if err = s.h.store.SetProjectPolicy(t.Context(), all[0].ID, &p); err != nil {
		t.Fatal(err)
	}
	tid, turn := s.takesOn(twoColumns)
	s.edit("login.go", "半截")
	s.ends(turn, "failed")
	s.checks("passed")
	turn = s.turn(tid, "标题也改短一点")
	s.edit("title.go", "短")
	s.ends(turn, "done")
	mid := mustThread(t, s.h, tid).MissionID
	s.wants(mid, "等你", "review", bothHeld)
	if told := toldIn(t, s.h, tid); !strings.HasSuffix(told[len(told)-1], "回「重新检查」。") || len(s.titles) != 0 {
		t.Fatalf("检查了 %v，说的是 %q", s.titles, told)
	}
	s.says(tid, "重新检查", nil)
	s.settle()
	if told := toldIn(t, s.h, tid); !strings.Contains(told[len(told)-1], "检查通过") || len(s.took) != 0 {
		t.Fatalf("提交了 %v，说的是 %q", s.took, told)
	}
}

// The button in Feishu says the same once more. However often it broke off, that is one
// thing, and nobody has to be asked whether he means it.
func TestTheSameWordsUntilItIsDone(t *testing.T) {
	broken := func(t *testing.T, times int) (*site, domain.ThreadID, *aTurn) {
		s := newSite(t)
		s.saysOfHalf("breaks")
		s.checks("passed")
		tid, turn := s.takesOn(twoColumns)
		for i := range times {
			s.edit("login.go", strings.Repeat("半", i+1))
			s.ends(turn, "failed")
			if i < times-1 {
				turn = s.turn(tid, twoColumns)
			}
		}
		return s, tid, turn
	}
	for _, times := range []int{1, 2, 3} {
		t.Run(strings.Repeat("断了", times)+"，又做完", func(t *testing.T) {
			t.Parallel()
			s, tid, _ := broken(t, times)
			turn := s.turn(tid, twoColumns)
			s.edit("login.go", "两列")
			s.ends(turn, "done")
			if left := s.left(); len(left) != 0 {
				t.Fatalf("还剩 %v：%+v", left, s.control(mustThread(t, s.h, tid).MissionID).Uncommitted)
			}
		})
	}
	t.Run("几句合成的一轮断了两次，又做完", func(t *testing.T) {
		t.Parallel()
		const both = twoColumns + "\n\n按钮再大一点"
		s := newSite(t)
		s.saysOfHalf("breaks")
		s.checks("passed")
		tid, turn := s.takesOn("日志在哪")
		// Each waits for its own turn; the second is one with the first only if he has it heard.
		s.says(tid, twoColumns, map[string]any{"harness": "fake"})
		held, _ := s.says(tid, "按钮再大一点", nil)
		s.ends(turn, "done")
		turn = s.running()
		mustSteer(t, s.h, held)
		for _, half := range []string{"半", "大半"} {
			s.edit("login.go", half)
			s.ends(turn, "failed")
			turn = s.turn(tid, both)
		}
		s.edit("login.go", "两列")
		s.ends(turn, "done")
		if left := s.left(); len(left) != 0 {
			t.Fatalf("还剩 %v：%+v", left, s.control(mustThread(t, s.h, tid).MissionID).Uncommitted)
		}
	})
	t.Run("断了两次，又说了别的", func(t *testing.T) {
		t.Parallel()
		s, tid, _ := broken(t, 2)
		turn := s.turn(tid, "标题也改短一点")
		s.edit("title.go", "短")
		s.ends(turn, "done")
		s.wants(mustThread(t, s.h, tid).MissionID, "等你", "review", bothHeld)
	})
}

// What broke off in a copy and is put back is as much a half as if it had been in his
// directory all along.
func TestAHalfThatComesOutOfACopy(t *testing.T) {
	half := func(t *testing.T, how string) (*copyRig, SendResult, protocol.AdapterStartRequest) {
		r := calcRig(t)
		letHimIn(t, r.h)
		r.judges()
		res, req := r.say("再写上说明", map[string]any{"write_intent": true})
		r.put(req.CWD, "help.go", "package app\n\n// half\n")
		if how == "额度用完" {
			r.atLimit(res)
		} else {
			r.hand.events <- protocol.AdapterEvent{SessionID: res.SessionID, Kind: "error", ErrorClass: domain.ErrAPI5xx, ErrorMessage: "exit 1"}
			waitForCondition(t, 30*time.Second, func() bool { return r.h.AtRest(t.Context(), res.ThreadID) }, "it to break off")
		}
		return r, res, req
	}
	another := func(r *copyRig, res SendResult) {
		next, req := r.say("标题也改短", map[string]any{"thread_id": string(res.ThreadID)})
		if req.CWD != r.repo {
			r.t.Fatalf("在 %s", req.CWD)
		}
		r.put(r.repo, "title.go", "package app\n")
		r.ends(next)
	}
	for how := range breaksOff {
		t.Run(how+"，放回去，又说了别的", func(t *testing.T) {
			t.Parallel()
			r, res, _ := half(t, how)
			was := r.git("rev-parse HEAD")
			r.calls(res, http.MethodPost, "merge", nil, http.StatusOK, "放回去了")
			another(r, res)
			r.comesTo(res, "等你", "前面「再写上说明」没做完，help.go、title.go 改了还没有检查和提交。")
			if r.git("rev-parse HEAD") != was {
				t.Error("一半提交了")
			}
		})
	}
	t.Run("在副本里接着弄又断了，再放回去，又说了别的", func(t *testing.T) {
		t.Parallel()
		r, res, _ := half(t, "出错")
		next, _ := r.say("接着弄", map[string]any{"thread_id": string(res.ThreadID)})
		r.hand.events <- protocol.AdapterEvent{SessionID: next.SessionID, Kind: "error", ErrorClass: domain.ErrAPI5xx, ErrorMessage: "exit 1"}
		waitForCondition(t, 30*time.Second, func() bool {
			return len(halfCopyOf(t, r, res).Vain) == 1 && r.h.AtRest(t.Context(), res.ThreadID)
		}, "it to break off")
		r.calls(res, http.MethodPost, "merge", nil, http.StatusOK, "放回去了")
		another(r, res)
		r.comesTo(res, "等你", "前面「再写上说明」没做完，help.go、title.go 改了还没有检查和提交。")
	})
	t.Run("在副本里接着做完，再放回去，又说了别的", func(t *testing.T) {
		t.Parallel()
		r, res, req := half(t, "出错")
		next, on := r.say("继续", map[string]any{"thread_id": string(res.ThreadID)})
		if on.CWD != req.CWD {
			t.Fatalf("在 %s", on.CWD)
		}
		r.put(on.CWD, "help.go", "package app\n\n// all of it\n")
		r.ends(next)
		r.calls(res, http.MethodPost, "merge", nil, http.StatusOK, "放回去了")
		another(r, res)
		r.comesTo(res, "刚完成", "没有推送（help.go、title.go）")
	})
	t.Run("他说放回去并提交", func(t *testing.T) {
		t.Parallel()
		r, res, _ := half(t, "出错")
		sess, err := r.h.store.GetSession(t.Context(), res.SessionID)
		if err != nil {
			t.Fatal(err)
		}
		word := backWord{Session: sess.ID, Commit: messagesIn(t, r.h, res.ThreadID)[0].ID}
		if _, _, err = putBack(t.Context(), r.h, sess, protocol.TurnUndoRequest{SessionID: sess.ID}, word); err != nil {
			t.Fatal(err)
		}
		r.comesTo(res, "刚完成", "没有推送（help.go）")
	})
	t.Run("副本里没做完的，只算在那一份副本里", func(t *testing.T) {
		t.Parallel()
		r, res, req := half(t, "出错")
		if in := halfCopyOf(t, r, res); in.Path != req.CWD || len(in.Half) != 1 {
			t.Fatalf("记着 %+v", in)
		}
		r.git("worktree remove --force '" + req.CWD + "'") // not by way of Alex
		r.calls(res, http.MethodGet, "diff", nil, http.StatusOK, "")
		next, on := r.say("标题也改短", map[string]any{"thread_id": string(res.ThreadID), "write_intent": true})
		if on.CWD == r.repo || on.CWD == req.CWD {
			t.Fatalf("在 %s", on.CWD)
		}
		r.put(on.CWD, "title.go", "package app\n")
		r.ends(next)
		r.calls(next, http.MethodPost, "merge", nil, http.StatusOK, "放回去了")
		if u := r.record(next).Uncommitted; u == nil || len(u.Half) != 0 {
			t.Errorf("还记着原来那份副本里的：%+v", u)
		}
		r.orders(next, "检查并提交")
		if in := halfCopyOf(t, r, res); len(in.Half) != 0 { // that copy has gone back, and nothing was half done in it
			t.Errorf("还记着 %+v", in)
		}
	})
}

func halfCopyOf(t *testing.T, r *copyRig, res SendResult) (in halfCopy) {
	t.Helper()
	if raw, err := r.h.store.GetSystemState(t.Context(), halfCopies+string(res.ThreadID)); err == nil {
		if err = json.Unmarshal([]byte(raw), &in); err != nil {
			t.Fatal(err)
		}
	}
	return in
}
