package hub

import (
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// handsOver is the owner handing over all that is open, and Alex beginning with it.
func (s *site) handsOver() (domain.ThreadID, *aTurn) {
	s.t.Helper()
	res, turn := s.says("", "没完成的都做掉", nil)
	asks(s.t, s.h, turn.cmd, map[string]any{"action": "take_over"})
	s.ends(turn, "done")
	return res.ThreadID, s.carries()
}

func (s *site) carries() *aTurn {
	s.t.Helper()
	carryOn(s.t.Context(), s.h)
	s.settle()
	return s.running()
}

// receipt is what he is told at the end.
func (s *site) receipt(id domain.ThreadID) string {
	s.t.Helper()
	s.carries()
	if v, err := handoverView(s.t.Context(), s.h, id); err != nil || v.State != "ended" {
		s.t.Fatalf("it is not over: %+v %v", v, err)
	}
	list := receipts(s.t, s.h, id)
	return list[len(list)-1]
}

// What broke off half done goes on in the files it left. They are checked and
// committed as after any other turn, and what is not committed is on the receipt.
func TestWhatIsHandedOverGoesOnInItsFiles(t *testing.T) {
	for _, tc := range []struct{ how, check, state, says string }{
		{"done", "passed", "检查通过，等你确认 · 1", "已提交"},
		{"done", "review", "等你 · 1", "尚未通过，请核对"},
		{"failed", "", "没做成 · 1", "还有 1 个文件改了没提交：title.go"},
		{"killed", "", "停下了 · 1", "还有 1 个文件改了没提交：title.go"},
	} {
		t.Run(tc.how+tc.check, func(t *testing.T) {
			s := newSite(t)
			tid, mid, turn := s.goal("把标题改短", "标题改短")
			s.edit("title.go", "2")
			s.ends(turn, "failed")
			if c := s.control(mid); !brokeOff(c, false) || !controlHeld(s.h, c) {
				t.Fatalf("%+v", c)
			}
			id, step := s.handsOver()
			if step == nil || threadOf(t, s.h, step.cmd) != tid || step.cmd.PermissionMode != domain.PermAuto || step.cmd.ObserveRepo != hostedRepo || !strings.Contains(step.cmd.UserPrompt, "还有 1 个文件改了没提交：title.go。") {
				t.Fatalf("%+v", step)
			}
			s.edit("title.go", "3")
			s.checks(tc.check)
			if tc.how == "killed" {
				mustStop(t, s.h, tid, "")
			}
			s.ends(step, tc.how)
			if text := s.receipt(id); !strings.Contains(text, tc.state) || !strings.Contains(text, tc.says) {
				t.Fatal(text)
			}
			if done := len(s.left()) == 0; done != (tc.check == "passed") {
				t.Fatalf("%v", s.left())
			}
		})
	}
}

// Calling it off stops the check too, so that nothing is committed after that.
func TestWhatIsCheckedForAHandoverIsStoppedWithIt(t *testing.T) {
	s := newSite(t)
	_, _, turn := s.goal("把标题改短", "标题改短")
	s.ends(turn, "failed")
	id, step := s.handsOver()
	s.edit("title.go", "2")
	s.ends(step, "done")
	mustStop(t, s.h, id, "不再接着做了，在跑的 1 件正在停下。")
	s.checks("passed")
	if text := s.receipt(id); !strings.Contains(text, "等你 · 1") || !strings.Contains(text, "你停下了检查，title.go 改了还没有提交") {
		t.Fatal(text)
	}
	if len(s.left()) != 1 || len(s.took) != 0 {
		t.Fatalf("%v %v", s.left(), s.took)
	}
}

// A small change is over once it has passed its checks. He has not said so, and
// the receipt does not either.
func TestASmallThingThatWasHandedOverIsNotClosedByHim(t *testing.T) {
	s := newSite(t)
	_, turn := s.says("", "把标题改短", nil)
	s.edit("title.go", "2")
	s.ends(turn, "failed")
	id, step := s.handsOver()
	s.edit("title.go", "3")
	s.checks("passed")
	s.ends(step, "done")
	if text := s.receipt(id); !strings.Contains(text, "做了一轮，等你看 · 1") || !strings.Contains(text, "已提交") {
		t.Fatal(text)
	}
}

// What was made in a copy is not in his directory. A copy in which nothing was changed is
// not worth a word, neither to him nor to the model.
func TestAHandoverSaysWhatIsInACopy(t *testing.T) {
	const there, unsure = "改动在副本里，还没放回你的目录", "在副本里做的"
	for _, tc := range []struct {
		how           string
		before, after []string
		first, last   string // what the model is told, and he
	}{
		{"改了", []string{}, []string{"/copies/1"}, "", there},
		{"没有改", []string{}, []string{}, "", ""},
		{"上一轮就改了", []string{"/copies/1"}, []string{"/copies/1"}, there, there},
		{"设备看不了", nil, nil, "在副本里做的，现在看不到有没有改动", "在副本里做的，现在看不到有没有改动"},
	} {
		t.Run(tc.how, func(t *testing.T) {
			d := newOpenDesk(t)
			if tc.before != nil {
				d.finds(tc.before...)
			}
			tid := d.broken("整理值班手册", map[string]string{"cwd": "/work/repo"})
			d.sets(`UPDATE sessions SET worktree_path='/copies/1' WHERE thread_id=?`, tid)
			id, _ := d.handOver("", sayOnWeb(viaDomain), nil)
			step := d.carries()
			if step.Copy != "/copies/1" || !strings.Contains(step.UserPrompt, tc.first) || tc.first == "" && strings.Contains(step.UserPrompt, "副本") {
				t.Fatalf("%+v", step)
			}
			if tc.after != nil {
				d.finds(tc.after...)
			}
			d.finishes(step, "写好了。")
			receipt := d.over(id)
			if !strings.Contains(receipt, "写好了。") || !strings.Contains(receipt, tc.last) || tc.last == "" && (strings.Contains(receipt, there) || strings.Contains(receipt, unsure)) {
				t.Fatal(receipt)
			}
			d.stands(id, "整理值班手册", "answered", tc.last)
			// It is asked about once. The page and whatever else looks at the list go by that.
			asked := d.mac.count(protocol.MethodTurnChanges)
			d.list(id)
			d.rests()
			if n := d.mac.count(protocol.MethodTurnChanges); n != asked {
				t.Fatalf("the device was asked %d times more", n-asked)
			}
		})
	}
}

// So does what broke off with its device. Nobody saw who changed what there, so the
// files stay for him to look at, however well it goes on.
func TestWhatBrokeOffWithItsDeviceGoesOnInItsFiles(t *testing.T) {
	s := newSite(t)
	tid, mid, turn := s.goal("把标题改短", "标题改短")
	s.edit("title.go", "2")
	s.loses(turn)
	s.wants(mid, "等你", "review", "分不清 title.go 是谁改的")
	id, step := s.handsOver()
	if step == nil || threadOf(t, s.h, step.cmd) != tid || !strings.Contains(step.cmd.UserPrompt, "设备断开或者重启了") || !strings.Contains(step.cmd.UserPrompt, "title.go") {
		t.Fatalf("%+v", step)
	}
	s.edit("title.go", "3")
	s.checks("passed")
	s.ends(step, "done")
	if text := s.receipt(id); !strings.Contains(text, "title.go") || len(s.left()) == 0 {
		t.Fatal(text, s.left())
	}
}
