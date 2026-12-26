package hub

import (
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// inLine is a new conversation that is to begin once another one is done. That one is at
// work in his directory, so this one has a copy.
func (r *copyRig) inLine(first SendResult, prompt string) (SendResult, string) {
	r.t.Helper()
	res, req := r.say(prompt, nil)
	if req.CWD == r.repo {
		r.t.Fatal("two at once in his directory")
	}
	asks(r.t, r.h, protocol.DispatchCommandParams{SessionID: res.SessionID}, map[string]any{"action": "wait", "until": "conversation", "thread_id": first.ThreadID, "then": prompt})
	return res, req.CWD
}

// itsTurn waits until Alex has it begin, and is what its executor hears then.
func (r *copyRig) itsTurn(res SendResult) protocol.AdapterStartRequest {
	r.t.Helper()
	for end := time.Now().Add(time.Minute); time.Now().Before(end); {
		r.h.tickControls(r.t.Context())
		select {
		case req := <-r.hand.began:
			if req.SessionID != res.SessionID {
				r.t.Fatalf("another one began: %s", req.SessionID)
			}
			return req
		case <-time.After(50 * time.Millisecond):
		}
	}
	lanes, it := placed(r.t, r.h, inThread(res.ThreadID))
	r.t.Fatalf("it never began: %v %+v", lanes, it)
	return protocol.AdapterStartRequest{}
}

// He has three things done in one directory, one after another, and goes to bed. Each is
// checked and committed there before the next begins, though the later ones were spoken of
// while the first was at work, and nobody asks him to have anything put back.
func TestOneAfterAnotherNeedsNoWordOfHis(t *testing.T) {
	r := calcRig(t)
	del, req := r.say("加一个 del 命令", nil)
	if req.CWD != r.repo {
		t.Fatalf("works in %s", req.CWD)
	}
	top, _ := r.inLine(del, "等 del 那条做完，再加 top 命令")
	r.ends(top)
	sum, _ := r.inLine(top, "等 top 那条做完，再加 sum 命令")
	r.ends(sum)
	r.put(r.repo, "del.go", "package app\n\nfunc del() {}\n")
	r.ends(del)
	for _, next := range []struct {
		SendResult
		name string
	}{{top, "top"}, {sum, "sum"}} {
		req := r.itsTurn(next.SendResult)
		if !strings.Contains(req.UserPrompt, "不用本人说「放回去」") {
			t.Fatalf("the executor hears %q", req.UserPrompt)
		}
		r.put(req.CWD, next.name+".go", "package app\n\nfunc "+next.name+"() {}\n")
		r.ends(next.SendResult)
	}
	r.comesTo(sum, "等你", "没有推送（sum.go）。等你确认是否做完。")
	if files := r.git("log --reverse --name-only --format= HEAD~3.."); files != "del.go\ntop.go\nsum.go" {
		t.Errorf("committed %q", files)
	}
	for _, res := range []SendResult{top, sum} {
		if r.lines(res, "放回去了 1 个文件") != 1 || r.lines(res, "还没有检查和提交") != 0 || len(r.copies(res)) != 0 {
			t.Errorf("he is asked for something: %+v", messagesIn(t, r.h, res.ThreadID))
		}
	}
}

// It stays his to look at when he said so, when the turn came to nothing, when it has
// stopped to ask him, and when the copy held something before.
func TestWhatWaitedInLineAndIsHisToSee(t *testing.T) {
	const kept = "等 del 那条做完，再加 top 命令，做完先别提交，我要看"
	begins := func(t *testing.T, prompt string, before bool, more ...string) (r *copyRig, top SendResult, dir string) {
		t.Helper()
		r = calcRig(t)
		r.judges()
		del, _ := r.say("看看 del 命令怎么写", nil)
		top, dir = r.inLine(del, prompt)
		if before {
			r.put(dir, "plan.md", "先这么写\n")
		}
		r.ends(top)
		if before {
			waitForCondition(t, 30*time.Second, func() bool {
				_, there := leftInCopy(t.Context(), r.h, top.ThreadID)
				return there
			}, "the copy to be looked into")
		}
		for _, text := range more {
			r.say(text, map[string]any{"thread_id": string(top.ThreadID)})
			r.ends(top)
		}
		r.ends(del)
		if dir != r.itsTurn(top).CWD {
			t.Fatal("works somewhere else")
		}
		r.put(dir, "top.go", "package app\n\nfunc top() {}\n")
		return r, top, dir
	}
	t.Run("先别提交", func(t *testing.T) {
		t.Parallel()
		r, top, _ := begins(t, kept, false, "默认列 5 个")
		head := r.git("rev-parse HEAD")
		r.ends(top)
		r.comesTo(top, "等你", "检查通过了，你说过先别提交，等你看。")
		if !r.holds(r.repo, "top.go") || r.git("rev-parse HEAD") != head {
			t.Error("not there, or committed")
		}
		all, err := r.h.store.OwnersWords(t.Context(), theOwner, map[domain.ThreadID]domain.MessageID{top.ThreadID: ""})
		if u := r.record(top).Uncommitted; err != nil || len(all) != 2 || u == nil || u.Said != all[0].ID {
			t.Errorf("it is not known what it began with: %+v %+v %v", all, u, err)
		}
	})
	t.Run("没做完", func(t *testing.T) {
		t.Parallel()
		r, top, _ := begins(t, "等 del 那条做完，再加 top 命令", false)
		r.hand.events <- protocol.AdapterEvent{SessionID: top.SessionID, Kind: "error", Text: "exit 1"}
		waitForCondition(t, 30*time.Second, func() bool {
			_, asked := backWordOf(t.Context(), r.h, top.ThreadID)
			return asked == "" && r.h.AtRest(t.Context(), top.ThreadID) && len(r.waits(top)) > 0
		}, "it to be shown to him")
		if r.holds(r.repo, "top.go") || r.lines(top, "没有放回去") != 0 {
			t.Error("half of it is in his directory, or he reads that it is not")
		}
	})
	t.Run("副本里本来就有改动", func(t *testing.T) {
		t.Parallel()
		r, top, _ := begins(t, "等 del 那条做完，再加 top 命令", true)
		r.ends(top)
		waitForCondition(t, 30*time.Second, func() bool {
			w := r.waits(top)
			return len(w) > 0 && strings.Contains(w[0].Detail, "top.go")
		}, "it to be shown to him")
		if r.holds(r.repo, "top.go") || r.holds(r.repo, "plan.md") {
			t.Error("he has not seen that")
		}
	})
	t.Run("停下来问他", func(t *testing.T) {
		t.Parallel()
		r, top, _ := begins(t, "等 del 那条做完，再加 top 命令", false)
		if _, refused := calls(t, r.h, protocol.DispatchCommandParams{SessionID: top.SessionID}, protocol.ChoiceTool, threeWays); refused != "" {
			t.Fatal(refused)
		}
		r.ends(top)
		time.Sleep(time.Second)
		if r.holds(r.repo, "top.go") {
			t.Fatal("half of it is in his directory")
		}
		again, _ := r.say("先发一版", map[string]any{"thread_id": string(top.ThreadID)})
		r.ends(again)
		r.comesTo(top, "等你", "没有推送（top.go）。等你确认是否做完。")
		if _, there := leftInCopy(t.Context(), r.h, top.ThreadID); there {
			t.Error("it is said to be in a copy still")
		}
	})
}
