package hub

import (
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
	s.says(tid, twoColumns, nil) // it hears nothing while it works
	s.says(tid, "按钮再大一点", nil)
	s.ends(turn, "done")
	if turn = s.running(); turn == nil || turn.cmd.UserPrompt != twoColumns+"\n\n按钮再大一点" {
		t.Fatalf("那一轮要做的是 %+v", turn)
	}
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
		s.says(tid, twoColumns, nil)
		s.says(tid, "按钮再大一点", nil)
		s.ends(turn, "done")
		turn = s.running()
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
}
