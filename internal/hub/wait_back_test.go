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

// goesBackItself is what the executor hears of its copy, else that he has to ask for it.
const goesBackItself = "由 Alex 放进用户的目录"

// inLine is a new conversation that is to begin once another one is done. That one is at
// work in his directory, so this one has a copy.
func (r *copyRig) inLine(first SendResult, prompt string, more ...string) (SendResult, string) {
	r.t.Helper()
	body, wait := map[string]any{}, map[string]any{"action": "wait", "until": "conversation", "thread_id": first.ThreadID, "then": prompt}
	for _, k := range more {
		body[k], wait[k] = true, true
	}
	delete(body, "in_copy")
	delete(wait, "write_intent")
	res, req := r.say(prompt, body)
	if req.CWD == r.repo {
		r.t.Fatal("two at once in his directory")
	}
	receipt := asks(r.t, r.h, protocol.DispatchCommandParams{SessionID: res.SessionID}, wait)["receipt"].(string)
	if said := strings.Contains(receipt, "等你看过再放回你的目录"); said != (len(more) > 0) {
		r.t.Fatalf("he reads %q", receipt)
	}
	return res, req.CWD
}

// itsTurn waits until Alex has it begin, and is what its executor hears then.
func (r *copyRig) itsTurn(res SendResult) protocol.AdapterStartRequest {
	r.t.Helper()
	for end := time.Now().Add(time.Minute); time.Now().Before(end); {
		r.h.tickControls(r.t.Context())
		select {
		case req := <-r.hand.began:
			if sess, err := r.h.store.GetSession(r.t.Context(), req.SessionID); err != nil || sess.ThreadID != res.ThreadID {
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
		if !strings.Contains(req.LedgerBlock, goesBackItself) {
			t.Fatalf("the executor hears %q", req.LedgerBlock)
		}
		r.put(req.CWD, next.name+".go", "package app\n\nfunc "+next.name+"() {}\n")
		r.ends(next.SendResult)
	}
	r.comesTo(sum, "刚完成", "没有推送（sum.go）")
	if files := r.git("log --reverse --name-only --format= HEAD~3.."); files != "del.go\ntop.go\nsum.go" {
		t.Errorf("committed %q", files)
	}
	for _, res := range []SendResult{top, sum} {
		if r.lines(res, "放回去了 1 个文件") != 1 || r.lines(res, "还没有检查和提交") != 0 || len(r.copies(res)) != 0 {
			t.Errorf("he is asked for something: %+v", messagesIn(t, r.h, res.ThreadID))
		}
	}
}

// What is left in its copy has not come to him. That he puts the line about it away does
// not make it over. It is once he has it put back, where nothing is committed for him.
func TestWhatIsLeftInItsCopyIsNotOver(t *testing.T) {
	r := newCopyRig(t)
	del, _ := r.say("看看 del 命令怎么写", nil)
	top, dir := r.inLine(del, "等 del 那条做完，再加 top 命令", "in_copy")
	r.ends(top)
	r.ends(del)
	r.itsTurn(top)
	r.put(dir, "top.go", "package app\n\nfunc top() {}\n")
	r.ends(top)
	row := r.untilWorkspace(top, "top.go")
	if w := webCall(t, r.h, http.MethodPost, "/api/v1/progress/seen", map[string]any{"message_id": row.Message}, nil); w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	r.h.SetClock(func() time.Time { return time.Now().Add(2 * copyLooked) })
	for range 3 {
		r.h.tickControls(t.Context())
	}
	mid := mustThread(t, r.h, top.ThreadID).MissionID
	if got := missionStatus(t, r.h, mid); got != domain.MissionActive || len(r.copies(top)) != 1 {
		t.Fatalf("%s with %d copies: %+v", got, len(r.copies(top)), r.record(top))
	}
	r.calls(top, http.MethodPost, "merge", map[string]any{}, http.StatusOK, "")
	waitForCondition(t, 30*time.Second, func() bool {
		r.h.tickControls(t.Context())
		return missionStatus(t, r.h, mid) == domain.MissionCompleted
	}, "it to be over")
	if !r.holds(r.repo, "top.go") {
		t.Error("it is not in his directory")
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
	// Once he has had it finished it goes back after all, and he need not ask for that.
	for how, breaks := range map[string]func(r *copyRig, top SendResult){
		"没做完": func(r *copyRig, top SendResult) {
			r.hand.events <- protocol.AdapterEvent{SessionID: top.SessionID, Kind: "error", Text: "exit 1"}
		},
		"断了联系": func(r *copyRig, top SendResult) {
			t := r.t
			turns, err := r.h.store.LiveTurns(t.Context(), top.ThreadID)
			sess, e := r.h.store.GetSession(t.Context(), top.SessionID)
			if err != nil || e != nil || len(turns) != 1 || !giveUp(t.Context(), r.h, sess, turns[0], orphanOnReturn) {
				t.Fatalf("%+v %v %v", turns, err, e)
			}
			r.hand.events <- protocol.AdapterEvent{SessionID: top.SessionID, Kind: "error", Text: "killed"} // it tells so much later
			// giveUp leaves the Hub at rest before the device has finished.
			// Wait for this turn's late report, then for any busy heartbeat to clear.
			waitForCondition(t, 30*time.Second, func() bool {
				last, _, err := r.h.store.LastTurn(t.Context(), top.ThreadID)
				return err == nil && last.Item.ID == turns[0].Item.ID && last.Item.SessionID == sess.ID && last.State == "failed"
			}, "the device to report the interrupted turn's failure")
			waitForCondition(t, time.Minute, func() bool {
				return r.h.nodes.confirmsIdle(sess.NodeID, sess.ID)
			}, "the device to confirm the session is idle")
		},
	} {
		for _, finish := range []string{"继续", "等 del 那条做完，再加 top 命令", "top 那个接着弄完"} {
			t.Run(how+"，"+finish, func(t *testing.T) {
				t.Parallel()
				r, top, dir := begins(t, "等 del 那条做完，再加 top 命令", false)
				in := map[string]any{"thread_id": string(top.ThreadID)}
				breaks(r, top)
				waitForCondition(t, 30*time.Second, func() bool { return r.h.AtRest(t.Context(), top.ThreadID) }, "the turn to end")
				half := func(when string) {
					t.Helper()
					r.untilWorkspace(top, "top.go")
					r.h.tickControls(t.Context())
					putBackWaiting(t.Context(), r.h)
					if r.holds(r.repo, "top.go") || r.lines(top, "放回去") != 0 {
						t.Fatalf("%s: half of it is in his directory: %+v", when, messagesIn(t, r.h, top.ThreadID))
					}
				}
				again, req := r.say("top 默认列几个？", in)
				if strings.Contains(req.LedgerBlock, goesBackItself) {
					t.Errorf("he only asks something, and the executor hears %q", req.LedgerBlock)
				}
				r.ends(again)
				half("他只问了一句")
				again, req = r.say(finish, in)
				if finish != "top 那个接着弄完" && !strings.Contains(req.LedgerBlock, goesBackItself) { // that one takes a model to understand
					t.Errorf("the executor hears %q", req.LedgerBlock)
				}
				r.put(dir, "top.go", "package app\n\nfunc top() { list() }\n")
				r.ends(again)
				waitForCondition(t, time.Minute, func() bool {
					putBackWaiting(t.Context(), r.h)
					r.h.tickControls(t.Context())
					return missionStatus(t, r.h, mustThread(t, r.h, top.ThreadID).MissionID) == domain.MissionCompleted
				}, "it to be over")
				if r.comesTo(top, "刚完成", "没有推送（top.go）"); len(r.copies(top)) != 0 || !r.holds(r.repo, "top.go") {
					t.Error("it is not in his directory")
				}
			})
		}
	}
	t.Run("副本里本来就有改动", func(t *testing.T) {
		t.Parallel()
		r, top, _ := begins(t, "等 del 那条做完，再加 top 命令", true)
		r.ends(top)
		waitForCondition(t, 30*time.Second, func() bool {
			w := r.workspaces(top)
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
		again, req := r.say("先发一版", map[string]any{"thread_id": string(top.ThreadID)})
		if !strings.Contains(req.LedgerBlock, goesBackItself) {
			t.Errorf("the executor hears %q", req.LedgerBlock)
		}
		r.ends(again)
		r.comesTo(top, "刚完成", "没有推送（top.go）")
		if _, there := leftInCopy(t.Context(), r.h, top.ThreadID); there {
			t.Error("it is said to be in a copy still")
		}
	})
	for why, how := range map[string]string{"他选了在副本里改": "write_intent", "他说先别放回": "in_copy", "他说先别放回，那时目录空着": ""} {
		t.Run(why, func(t *testing.T) {
			t.Parallel()
			r := calcRig(t)
			const add = "等 del 那条做完，再加 top 命令"
			first, _ := r.say("看看 del 命令怎么写", nil)
			del, top := first, SendResult{}
			if how != "" {
				top, _ = r.inLine(del, add, how)
			} else { // it waits for one in a copy
				del, _ = r.inLine(first, "等那条看完，再加 del 命令")
				r.ends(del)
				r.ends(first)
				r.itsTurn(del)
				var req protocol.AdapterStartRequest
				if top, req = r.say(add, nil); req.CWD != r.repo {
					t.Fatalf("setup: works in %s", req.CWD)
				}
				asks(t, r.h, protocol.DispatchCommandParams{SessionID: top.SessionID}, map[string]any{"action": "wait", "until": "conversation", "thread_id": del.ThreadID, "then": add, "in_copy": true})
			}
			r.ends(top)
			r.ends(del)
			req := r.itsTurn(top)
			if top.SessionID = req.SessionID; req.CWD == r.repo || !strings.Contains(req.LedgerBlock, "要放回去，用户说一声就行") {
				t.Errorf("in %s the executor hears %q", req.CWD, req.LedgerBlock)
			}
			r.put(req.CWD, "top.go", "package app\n\nfunc top() {}\n")
			r.ends(top)
			waitForCondition(t, 30*time.Second, func() bool { return len(r.workspaces(top)) > 0 }, "it to be shown to him")
			if r.holds(r.repo, "top.go") || !strings.Contains(r.workspaces(top)[0].Detail, "top.go") {
				t.Errorf("he has not seen that: %+v", r.workspaces(top))
			}
		})
	}
}

// It broke off in its copy, and he does not want it any more. The next one begins. What it had
// changed stays there, and he is not asked about it. If he only wants it left there for now, he
// still has it to finish, and the next one waits.
func TestHeDropsWhatBrokeOffInItsCopy(t *testing.T) {
	broken := func(t *testing.T, half bool) (r *copyRig, top, sum SendResult, does func(words string, actions ...string)) {
		t.Helper()
		r = calcRig(t)
		r.judges()
		del, _ := r.say("看看 del 命令怎么写", nil)
		top, dir := r.inLine(del, "等 del 那条做完，再加 top 命令")
		r.ends(top)
		sum, _ = r.inLine(top, "等 top 那条做完，再加 sum 命令")
		r.ends(sum)
		r.ends(del)
		r.itsTurn(top)
		if half {
			r.put(dir, "top.go", "package app\n\n// half\n")
		}
		r.hand.events <- protocol.AdapterEvent{SessionID: top.SessionID, Kind: "error", Text: "exit 1"}
		waitForCondition(t, 30*time.Second, func() bool { return r.h.AtRest(t.Context(), top.ThreadID) }, "the turn to end")
		if half {
			r.untilWorkspace(top, "top.go")
		}
		return r, top, sum, func(words string, actions ...string) {
			t.Helper()
			res, _ := r.say(words, map[string]any{"thread_id": string(top.ThreadID)})
			for _, action := range actions {
				asks(t, r.h, protocol.DispatchCommandParams{SessionID: res.SessionID}, map[string]any{"action": action})
			}
			r.ends(res)
		}
	}
	for name, half := range map[string]bool{"还没改": false, "改了一半": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, top, sum, does := broken(t, half)
			does("算了，top 不做了", "drop")
			if next := r.itsTurn(sum); !strings.Contains(next.UserPrompt, "本人说那件不做了") {
				t.Errorf("the next one hears %q", next.UserPrompt)
			}
			if got := missionStatus(t, r.h, mustThread(t, r.h, top.ThreadID).MissionID); got != domain.MissionArchived {
				t.Errorf("%s %+v", got, r.record(top))
			}
			if r.holds(r.repo, "top.go") {
				t.Error("half of it is in his directory")
			}
			if _, there := leftInCopy(t.Context(), r.h, top.ThreadID); there != half {
				t.Errorf("on record in its copy: %v", there)
			}
			if half {
				r.untilWorkspace(top, "top.go")
			}
			for _, it := range board(t, r.h).Owner {
				if it.Thread == top.ThreadID {
					t.Fatalf("asks after drop: %+v", it)
				}
			}
		})
	}
	t.Run("说了放回去，又先别放", func(t *testing.T) {
		t.Parallel()
		r, top, sum, does := broken(t, true)
		other, _ := r.say("整理台账", nil)
		does("放回去", "put_back")
		waitForCondition(t, 30*time.Second, func() bool { return r.lines(top, "等它做完就自动放回去") == 1 }, "to be told")
		does("先别放了", "cancel_wait")
		r.ends(other)
		for range 20 {
			r.h.tickControls(t.Context())
			putBackWaiting(t.Context(), r.h)
			select {
			case <-r.hand.began:
				t.Fatal("the next one begins")
			case <-time.After(100 * time.Millisecond):
			}
		}
		if _, there := leftInCopy(t.Context(), r.h, top.ThreadID); !there || r.holds(r.repo, "top.go") {
			t.Error("it was put back all the same")
		}
		does("那 top 不做了", "drop")
		r.itsTurn(sum)
	})
	t.Run("放回去并提交", func(t *testing.T) { // he takes the half as it is
		t.Parallel()
		r, top, sum, does := broken(t, true)
		does("放回去并提交", "put_back", "check")
		r.itsTurn(sum)
		if r.comesTo(top, "刚完成", "没有推送（top.go）"); !r.holds(r.repo, "top.go") {
			t.Error("it is not in his directory")
		}
	})
	t.Run("检查并提交", func(t *testing.T) { // that is about his directory, where nothing is
		t.Parallel()
		r, top, _, _ := broken(t, true)
		res, _ := r.say("这样就行，检查提交吧", map[string]any{"thread_id": string(top.ThreadID)})
		if _, no := calls(t, r.h, protocol.DispatchCommandParams{SessionID: res.SessionID}, ownerRequestTool, map[string]any{"action": "check"}); !strings.Contains(no, "改动还在副本里") {
			t.Errorf("the model hears %q", no)
		}
		r.ends(res)
	})
}

// What an earlier piece has left in the copy is not what he drops, and he still has to see it,
// also when the one that he drops has changed something beside it.
func TestHeDropsTheNextPieceNotWhatIsInTheCopy(t *testing.T) {
	for name, begun := range map[string]bool{"还没轮到": false, "改了一半": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := calcRig(t)
			r.judges()
			top, req := r.say("加一个 top 命令，先放在副本里我看看", map[string]any{"write_intent": true})
			r.put(req.CWD, "top.go", "package app\n\nfunc top() {}\n")
			r.ends(top)
			r.untilWorkspace(top, "top.go")
			lib, _ := r.say("看看 lib 怎么写", map[string]any{"write_intent": true})
			const then = "等 lib 那条做完，再加 sum 命令"
			in := map[string]any{"thread_id": string(top.ThreadID)}
			more, _ := r.say(then, in)
			asks(t, r.h, protocol.DispatchCommandParams{SessionID: more.SessionID}, map[string]any{"action": "wait", "until": "conversation", "thread_id": lib.ThreadID, "then": then})
			r.ends(more)
			if begun {
				r.ends(lib)
				next := r.itsTurn(top)
				r.put(next.CWD, "sum.go", "package app\n\n// half\n")
				r.hand.events <- protocol.AdapterEvent{SessionID: next.SessionID, Kind: "error", Text: "exit 1"}
				waitForCondition(t, 30*time.Second, func() bool { return r.h.AtRest(t.Context(), top.ThreadID) }, "the turn to end")
				r.untilWorkspace(top, "sum.go")
			}
			more, _ = r.say("sum 不做了", in)
			asks(t, r.h, protocol.DispatchCommandParams{SessionID: more.SessionID}, map[string]any{"action": "drop"})
			r.ends(more)
			waitForCondition(t, 30*time.Second, func() bool {
				return missionStatus(t, r.h, mustThread(t, r.h, top.ThreadID).MissionID) == domain.MissionArchived
			}, "it to be over")
			r.untilWorkspace(top, "top.go")
		})
	}
}

// 「在副本里改」 and 「先留在副本里」 are about what he sends then. Once he has seen that and
// had it put back, the next piece that waits in line in the same conversation is done in his
// directory, and lets the one behind it begin.
func TestWhatHeSaidOfOneCopyIsNotOfTheNext(t *testing.T) {
	for why, how := range map[string]string{"他选了在副本里改": "write_intent", "他说先别放回": "in_copy"} {
		t.Run(why, func(t *testing.T) {
			t.Parallel()
			r := calcRig(t)
			first, _ := r.say("看看 del 命令怎么写", nil)
			// The avg conversation must start while lib and sum are both still open.
			r.h.slots.SetCaps(map[domain.NodeID]int{first.NodeID: 3})
			top, _ := r.inLine(first, "等 del 那条做完，再加 top 命令", how)
			r.ends(top)
			r.ends(first)
			req := r.itsTurn(top)
			top.SessionID = req.SessionID
			r.put(req.CWD, "top.go", "package app\n\nfunc top() {}\n")
			r.ends(top)
			r.untilWorkspace(top, "top.go")
			r.calls(top, http.MethodPost, "merge", nil, 200, "")
			r.orders(top, "检查并提交")
			r.comesTo(top, "刚完成", "没有推送（top.go）")

			const then = "等 lib 那条做完，再加 sum 命令"
			lib, _ := r.say("看看 lib 怎么写", map[string]any{"write_intent": true}) // not in his directory
			more, _ := r.say(then, map[string]any{"thread_id": string(top.ThreadID)})
			receipt := asks(t, r.h, protocol.DispatchCommandParams{SessionID: more.SessionID}, map[string]any{"action": "wait", "until": "conversation", "thread_id": lib.ThreadID, "then": then})["receipt"].(string)
			if strings.Contains(receipt, "等你看过再放回你的目录") {
				t.Errorf("he reads %q", receipt)
			}
			behind, _ := r.inLine(more, "等 sum 那条做完，再加 avg 命令")
			r.ends(behind)
			r.ends(more)
			r.ends(lib)
			req = r.itsTurn(more)
			more.SessionID = req.SessionID
			if req.CWD != r.repo {
				t.Errorf("works in %s", req.CWD)
			}
			r.put(req.CWD, "sum.go", "package app\n\nfunc sum() {}\n")
			r.ends(more)
			r.comesTo(more, "刚完成+刚完成", "没有推送（") // it is a thing of its own, as the one before was
			if files := r.git("show --name-only --format="); files != "sum.go" {
				t.Errorf("committed %q", files)
			}
			if !r.holds(r.repo, "sum.go") || len(r.copies(more)) != 0 {
				t.Error("it is in a copy still")
			}
			r.itsTurn(behind)
		})
	}
}

// What broke off he throws away together with its copy. The next piece that waits in line
// there has another one, and that goes back by itself like any other.
func TestACopyThatHeThrewAwayIsForgotten(t *testing.T) {
	r := calcRig(t)
	r.judges()
	del, _ := r.say("看看 del 命令怎么写", nil)
	top, dir := r.inLine(del, "等 del 那条做完，再加 top 命令")
	r.ends(top)
	r.ends(del)
	r.itsTurn(top)
	r.put(dir, "top.go", "package app\n\n// half\n")
	r.hand.events <- protocol.AdapterEvent{SessionID: top.SessionID, Kind: "error", Text: "exit 1"}
	r.untilWorkspace(top, "top.go")
	r.calls(top, http.MethodPost, "clean", map[string]any{"force": true, "agreed": "*"}, http.StatusOK, "")
	if w, _ := backWordOf(t.Context(), r.h, top.ThreadID); w.Own {
		t.Fatalf("what is gone is still to go back: %+v", w)
	}
}

// He said it in Feishu. What comes back by itself he hears of there once it is committed.
// What does not come back stops all that waits behind it, so he hears of that.
func TestInFeishuHeHearsOnlyOfWhatDoesNotComeBack(t *testing.T) {
	for _, clash := range []bool{false, true} {
		t.Run(map[bool]string{false: "回得来", true: "回不来"}[clash], func(t *testing.T) {
			t.Parallel()
			r := calcRig(t)
			del, _ := r.say("看看 del 命令怎么写", nil)
			top, dir := r.inLine(del, "等 del 那条做完，再加 top 命令")
			r.ends(top)
			r.ends(del)
			r.itsTurn(top)
			w, _ := backWordOf(t.Context(), r.h, top.ThreadID)
			if w.Entry = entryFeishu; w.keep(t.Context(), r.h, top.ThreadID) != nil || !w.Own {
				t.Fatalf("setup: %+v", w)
			}
			r.put(dir, "calc.go", calc("top"))
			want := 0
			if clash {
				r.put(r.repo, "calc.go", calc("mine"))
				want = 1
			}
			r.ends(top)
			waitForCondition(t, 30*time.Second, func() bool {
				_, asked := backWordOf(t.Context(), r.h, top.ThreadID)
				return asked == "" && r.h.AtRest(t.Context(), top.ThreadID) && r.lines(top, "放回去") > 0
			}, "it to be dealt with")
			rows, err := r.h.store.ListOutbox(t.Context(), "pending")
			rows = slices.DeleteFunc(rows, func(o domain.OutboxEntry) bool { return !strings.Contains(o.PayloadJSON, `"back":true`) })
			if err != nil || len(rows) != want {
				t.Errorf("he hears of %d: %+v %v; %+v", len(rows), rows, err, messagesIn(t, r.h, top.ThreadID))
			}
		})
	}
}
