package hub

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

// lined has a sentence begin once another conversation is done. It is about to be worked
// on when this returns. more goes into what is asked of Alex, and meanwhile is what he does
// while it still waits. If he words it differently by then, that is what it begins with.
func (s *site) lined(words string, more map[string]any, meanwhile func(domain.ThreadID), then ...string) (domain.ThreadID, domain.MissionID, *aTurn) {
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
	if len(then) > 0 {
		words = then[0]
	}
	if on == nil || on.cmd.ThreadID != tid || !strings.Contains(on.cmd.UserPrompt, "「"+words+"」") {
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

const question = "核对 README 有没有漏写的命令"

// An answer is all there is to a question. It is not over if there was none, or while he
// is asked something himself.
func TestAQuestionThatWaitedItsTurnIsOverOnceAnswered(t *testing.T) {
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
	t.Run("还有子任务", func(t *testing.T) {
		s := newSite(t)
		_, mid, turn := s.lined(question, nil, nil)
		if _, err := s.h.store.CreateTask(t.Context(), domain.Task{ID: "tsk_1", MissionID: mid, Title: "补上漏写的"}); err != nil {
			t.Fatal(err)
		}
		s.ends(turn, "done")
		s.isOver(mid, false)
	})
	// He has changed something in the same conversation while it was in line, and wants to
	// see that first. The question is over with it, however much later that is.
	t.Run("另一处改动后来才提交", func(t *testing.T) {
		s := newSite(t)
		s.understands(map[string]string{showFirst: "wait"})
		tid, mid, turn := s.lined(question, nil, func(tid domain.ThreadID) {
			_, turn := s.says(tid, showFirst, nil)
			s.edit("title.go", "大")
			s.ends(turn, "done")
		})
		s.ends(turn, "done")
		s.isOver(mid, false)
		s.says(tid, "检查并提交", nil)
		s.settle()
		s.isOver(mid, true)
	})
}

// What is over so has no record of a check. Its page says what became of it, and does not
// call it something that nobody has checked, or that he has closed.
func TestThePageOfWhatWasOnlyAnsweredSaysSo(t *testing.T) {
	for _, tc := range []struct {
		words, edit, ended string
		verified           bool
	}{{words: question, ended: "已回复。"}, {words: "给登录页加验证码", edit: "码", verified: true}} {
		s := newSite(t)
		_, mid, turn := s.lined(tc.words, nil, nil)
		if tc.edit != "" {
			s.edit("title.go", tc.edit)
		}
		s.ends(turn, "done")
		s.isOver(mid, true)
		var got struct{ Delivery MissionDelivery }
		w := webCall(t, s.h, http.MethodGet, "/api/v1/missions/"+string(mid), nil, nil)
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.Delivery.Ended != tc.ended || got.Delivery.Verified != tc.verified {
			t.Errorf("%s: %d %+v %v", tc.words, w.Code, got.Delivery, err)
		}
		m, _, err := s.h.store.GetMission(t.Context(), mid)
		facts, e := s.h.deliveryFacts(t.Context(), m)
		if others := facts.public(false); err != nil || e != nil || others.Ended != "" {
			t.Errorf("others read %q %v %v", others.Ended, err, e)
		}
	}
}

// The next one may be looked at first, before what it waited for is closed. Neither he nor
// the model is told then that he has yet to confirm it.
func TestNobodyIsToldToConfirmWhatIsOverByItself(t *testing.T) {
	s := newSite(t)
	var third domain.ThreadID
	_, mid, turn := s.lined(question, nil, func(second domain.ThreadID) {
		third = another(t, s.h, "核对完再写公告", nil).ThreadID
		s.settle()
		asks(t, s.h, s.running().cmd, map[string]any{"action": "wait", "until": "conversation", "thread_id": second, "then": "写公告"})
		s.ends(s.running(), "done")
	})
	s.stops(turn, "done")
	last := s.about(third)
	s.h.tickControl(t.Context(), last, s.control(last))
	s.settle()
	s.isOver(mid, true)
	on := s.running()
	if on == nil || on.cmd.ThreadID != third {
		t.Fatalf("it has not begun: %+v", on)
	}
	read := ""
	for _, m := range messagesIn(t, s.h, third) {
		if strings.Contains(m.Content, "现在开始这一件") {
			read = m.Content
		}
	}
	if read == "" || strings.Contains(read+on.cmd.UserPrompt+on.cmd.LedgerBlock, "还没确认") {
		t.Errorf("he reads %q, and the model\n%s", read, on.cmd.UserPrompt+on.cmd.LedgerBlock)
	}
}

// What broke off and was handed over is done like any other once it has been answered.
func TestWhatWasHandedOverIsOverOnceAnswered(t *testing.T) {
	s := newSite(t)
	_, mid, turn := s.lined(question, nil, nil)
	s.ends(turn, "failed")
	id, step := s.handsOver()
	if step == nil {
		t.Fatal("nobody goes on with it")
	}
	s.ends(step, "done")
	s.isOver(mid, true)
	if got := s.receipt(id); !strings.Contains(got, "已回复") || strings.Contains(got, "收尾") {
		t.Errorf("the receipt:\n%s", got)
	}
}

// A turn that the device has lost is not over because it left nothing behind.
func TestWhatWaitedItsTurnIsNotOverIfItsTurnIsLost(t *testing.T) {
	s := newSite(t)
	tid, mid, turn := s.lined(question, nil, nil)
	s.loses(turn)
	stays := func(when string) {
		t.Helper()
		if got := missionStatus(t, s.h, mid); got != domain.MissionActive || s.about(tid) != mid {
			t.Fatalf("%s: %s %+v", when, got, s.control(mid))
		}
	}
	stays("lost")

	// Nor because he says on its page that he has looked at it. It is once it is answered.
	items, err := s.h.store.ListMissionMailbox(t.Context(), mid)
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, it := range items {
		if it.Status == "needs_review" {
			if code, body := s.onPage(mid, "review/"+it.ID, map[string]any{}); code != http.StatusOK {
				t.Fatal(code, body)
			}
			seen++
		}
	}
	if seen != 1 {
		t.Fatalf("%d turns to look at", seen)
	}
	s.settle()
	stays("seen")
	s.ends(s.turn(tid, "接着做"), "done")
	s.isOver(mid, true)
}

// Its conversation says that it broke off, so whatever he says next there is said knowing
// that. What Alex says there in his place is not, and as long as it may still be going on
// nobody goes on beside it.
func TestHeHasSeenThatItBrokeOff(t *testing.T) {
	s := newSite(t)
	tid, mid, turn := s.lined(question, nil, nil)
	s.loses(turn)
	unseen := func() bool {
		items, err := s.h.store.ListMissionMailbox(t.Context(), mid)
		if err != nil {
			t.Fatal(err)
		}
		return slices.ContainsFunc(items, store.MissionMailboxItem.InDoubt)
	}
	if _, err := tellConversation(t.Context(), s.h, tid, "提交好了", "提交好了，接着做。", ""); !errors.Is(err, store.ErrMissionReview) || !unseen() {
		t.Fatalf("Alex went on by itself: %v", err)
	}
	s.drop()
	s.mac.connect(turn.cmd.SessionID)
	if w := webCall(t, s.h, "POST", "/api/v1/chat/send", map[string]any{"thread_id": tid, "prompt": "继续"}, viaLocal); w.Code != 400 || !strings.Contains(w.Body.String(), "设备仍在执行") || !unseen() {
		t.Fatalf("it goes on beside the other: %d %s", w.Code, w.Body)
	}
	s.drop()
	s.back()
	s.ends(s.turn(tid, "继续"), "done")
	if s.isOver(mid, true); unseen() {
		t.Fatal("he still has to look into it")
	}
}

// Nor is what he has called off before its turn came. It has not been begun.
func TestWhatIsCalledOffInLineIsNotOver(t *testing.T) {
	s := newSite(t)
	s.checks("")
	first, _ := s.asksFor("按钮改大一点")
	tid := another(t, s.h, "按钮改完，"+question, nil).ThreadID
	s.settle()
	turn := s.running()
	asks(t, s.h, turn.cmd, map[string]any{"action": "wait", "until": "conversation", "thread_id": first, "then": question})
	s.ends(turn, "done")
	mid := s.about(tid)
	if code, body := s.onPage(mid, "cancel-wait", map[string]any{"generation": s.control(mid).Generation}); code != http.StatusOK {
		t.Fatal(code, body)
	}
	s.checks("passed")
	s.settle()
	s.ticks(30 * time.Minute)
	s.isOver(mid, false)
	s.wants(mid, "等你", "review", "等待已取消")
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
					asks(t, s.h, turn.cmd, map[string]any{"action": "goal", "hold": true, "goal": "登录改版上线"})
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
