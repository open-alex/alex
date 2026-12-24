package hub

import (
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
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
			if step == nil || threadOf(t, s.h, step.cmd) != tid || step.cmd.PermissionMode != domain.PermDefault || step.cmd.ObserveRepo != hostedRepo || !strings.Contains(step.cmd.UserPrompt, "还有 1 个文件改了没提交：title.go。") {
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

// What was made in a copy is not in his directory.
func TestAHandoverSaysWhatIsInACopy(t *testing.T) {
	d := newOpenDesk(t)
	tid := d.broken("整理值班手册", map[string]string{"cwd": "/work/repo"})
	if _, err := d.h.store.Writer().ExecContext(t.Context(), `UPDATE sessions SET worktree_path='/copies/1' WHERE thread_id=?`, tid); err != nil {
		t.Fatal(err)
	}
	id, _ := d.handOver("", sayOnWeb(viaDomain), nil)
	step := d.carries()
	if step.Copy != "/copies/1" {
		t.Fatalf("%+v", step)
	}
	d.finishes(step, "写好了。")
	if receipt := d.over(id); !strings.Contains(receipt, "写好了。 · 改动在副本里，还没放回你的目录") {
		t.Fatal(receipt)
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
