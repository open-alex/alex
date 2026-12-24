package hub

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// waitingDesk is a desk whose first or second sentence a busy device has turned
// away, and how many turns there were by then.
func waitingDesk(t *testing.T, shows, first bool) (d *refusedDesk, id string, turns int) {
	t.Helper()
	d, id, turns = newRefusedDesk(t, shows, first), "om_a", 0
	if first {
		d.mac.dispatched(1)
		d.waits("om_a")
	} else {
		d.turnedAway()
		id, turns = "om_b", 1
	}
	waitForCondition(t, 3*time.Second, func() bool { return d.h.AtRest(t.Context(), d.thread) }, "the refusal to be noted")
	return d, id, turns
}

// free lets the device have room again, and Alex try as it does time and again,
// until so many turns are taken.
func (d *refusedDesk) free(turns int) protocol.DispatchCommandParams {
	d.Helper()
	d.busy(false)
	for end := time.Now().Add(3 * time.Second); len(d.mac.begun()) < turns && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		flushAll(d.T, d.h)
	}
	return d.mac.taken(turns)
}

// staysPut lets the device have room again and finds that nothing more goes there.
func (d *refusedDesk) staysPut() {
	d.Helper()
	before := d.mac.count(protocol.MethodDispatchCommand)
	d.busy(false)
	flushAll(d.T, d.h)
	time.Sleep(100 * time.Millisecond)
	if n := d.mac.count(protocol.MethodDispatchCommand) - before; n != 0 {
		d.Fatalf("%d more turns went out", n)
	}
}

func eachDesk(t *testing.T, run func(t *testing.T, shows, first bool)) {
	for _, shows := range []bool{true, false} {
		for _, first := range []bool{true, false} {
			t.Run(map[bool]string{true: "显示过程", false: "只看结果"}[shows]+map[bool]string{true: "，第一句", false: "，第二句"}[first], func(t *testing.T) { run(t, shows, first) })
		}
	}
}

// A sentence that waits for a busy device is taken back in Feishu. What is said
// next was answered under it.
func TestFeishuRecallsASentenceThatWaits(t *testing.T) {
	eachDesk(t, func(t *testing.T, shows, first bool) {
		d, id, turns := waitingDesk(t, shows, first)
		if shows {
			waitForCondition(t, 3*time.Second, func() bool { return keepsCard(t, d.h, id) }, "the card")
		}
		cards := cardsUnder(d.mock, id)
		if m, err := d.h.HandleFeishuRecall(t.Context(), id); err != nil || !m.Recalled {
			t.Fatal(m, err)
		}
		if shows {
			d.reads(id, "", "这句已经撤回，不会再发。")
		}
		waitForCondition(t, 3*time.Second, func() bool { return !d.h.feishuLive.holds(d.row(id)) }, "it to be over")
		if n := cardsUnder(d.mock, id); n != cards {
			t.Errorf("%d more messages under one that is gone\n%s", n-cards, d.mock.under(id))
			row, _ := d.h.store.OutboxByKey(t.Context(), "feishu-reply-"+id)
			t.Logf("%s %s", row.Status, row.PayloadJSON)
		}
		th, err := d.h.store.GetThread(t.Context(), d.thread)
		if err != nil || strings.Contains(th.Title, "整理值班手册") == first {
			t.Errorf("the conversation is called %q %v", th.Title, err)
		}
		if err == nil && th.Status != "interrupted" {
			t.Errorf("nothing failed, but the conversation is %s", th.Status)
		}
		d.staysPut()
		d.goesOnAfter(turns)
		if got := d.mock.under(id); strings.Contains(got, "今天是老王") {
			t.Errorf("the next answer stands under it:\n%s", got)
		}
	})
}

// What waits behind it goes out all the same.
func TestFeishuRecallsOneOfTwoSentencesThatWait(t *testing.T) {
	eachView(t, func(t *testing.T, shows bool) {
		d, _, turns := waitingDesk(t, shows, false)
		d.says("om_c", "再加一章")
		d.mac.dispatched(3)
		waitForCondition(t, 3*time.Second, func() bool { return len(waitingIn(t, d.h, d.thread)) == 2 && d.h.AtRest(t.Context(), d.thread) }, "both to wait")
		if m, err := d.h.HandleFeishuRecall(t.Context(), "om_b"); err != nil || !m.Recalled {
			t.Fatal(m, err)
		}
		cmd := d.free(turns + 1)
		if !strings.HasPrefix(cmd.UserPrompt, "再加一章") || strings.Contains(cmd.UserPrompt, "把标题改短") {
			t.Fatalf("%q", cmd.UserPrompt)
		}
		d.mac.answers(cmd, "加好了")
		d.reads("om_c", "DONE", "加好了")
		d.goesOnAfter(turns + 1)
	})
}

// It is taken back while it is on its way, and only then does the device turn it away.
func TestFeishuDoesNotSendAgainWhatWasRecalledOnTheWay(t *testing.T) {
	d := newRefusedDesk(t, true, false)
	cmd := d.mac.taken(1)
	waitForCondition(t, 3*time.Second, func() bool { return keepsCard(t, d.h, "om_a") }, "the card")
	if _, err := d.h.HandleFeishuRecall(t.Context(), "om_a"); err != nil {
		t.Fatal(err)
	}
	turnedAway(t.Context(), d.h, cmd.CommandID, &protocol.WireError{Code: protocol.CodeBusy, Message: "busy"})
	d.reads("om_a", "", "这句已经撤回，不会再发。")
	d.staysPut()
	if th, err := d.h.store.GetThread(t.Context(), d.thread); err != nil || th.Status != "interrupted" {
		t.Errorf("nothing failed, but the conversation is %s %v", th.Status, err)
	}
}

// There is nothing to stop on the device yet, but the owner sees a card that is
// being worked on. What he stops stays unsent until he says so.
func TestStopsASentenceThatIsStillToBegin(t *testing.T) {
	for name, stop := range map[string]func(d *refusedDesk){
		// Alex may be asking the device once more at that very moment.
		"卡片上的停止": func(d *refusedDesk) {
			if got := stopFromCard(d.Context(), d.h, d.thread).Toast.Content; !strings.Contains(got, "停止") {
				d.Error(got)
			}
		},
		"在飞书发 /stop": func(d *refusedDesk) {
			tellFeishu(d.T, d.h, "om_s", "/stop")
			d.reads("om_s", "DONE", "已停止。")
			about := "停的是「" + waitingIn(d.T, d.h, d.thread)[0].Text // not what was done before
			if about == "停的是「把标题改短" {
				about = "停的是「整理值班手册 · 把标题改短"
			}
			if got := d.mock.under("om_s"); !strings.Contains(got, about) {
				d.Errorf("not %s in %s", about, got)
			}
		},
		"网页上的停止": func(d *refusedDesk) { mustStop(d.T, d.h, d.thread, "停止") },
	} {
		t.Run(name, func(t *testing.T) {
			eachDesk(t, func(t *testing.T, shows, first bool) {
				d, id, turns := waitingDesk(t, shows, first)
				stop(d)
				if shows {
					d.reads(id, "", "已停止，还没开始做。")
				}
				waitForCondition(t, 3*time.Second, func() bool { return !d.h.feishuLive.holds(d.row(id)) }, "it to be over")
				d.staysPut()
				if list := waitingIn(t, d.h, d.thread); len(list) != 1 || list[0].Status != "unsent" || list[0].Note != "没有送到：你让它停了。" {
					t.Fatalf("%+v", list)
				}
				d.followup("POST", "/resend") // it is his to send after all
				d.mac.answers(d.mac.taken(turns+1), "这就去做")
				d.reads(id, "DONE", "这就去做")
				d.goesOnAfter(turns + 1)
			})
		})
	}
}

// Said on the page, it has no card.
func TestStopsAPageSentenceThatIsStillToBegin(t *testing.T) {
	d := newRefusedDesk(t, true, false)
	d.mac.answers(d.mac.taken(1), "手册分三章")
	d.reads("om_a", "DONE", "手册分三章")
	d.busy(true)
	tell(t, d.h, d.thread, "把标题改短", nil)
	waitForCondition(t, 3*time.Second, func() bool { return len(waitingIn(t, d.h, d.thread)) == 1 && d.h.AtRest(t.Context(), d.thread) }, "it to wait")
	mustStop(t, d.h, d.thread, "停止")
	d.staysPut()
	if list := waitingIn(t, d.h, d.thread); len(list) != 1 || list[0].Note != "没有送到：你让它停了。" {
		t.Fatalf("%+v", list)
	}
	d.followup("POST", "/resend")
	d.mac.answers(d.mac.taken(2), "改短了")
	d.goesOnAfter(2)
}

// "继续" after a stop means what was stopped, also if no executor has heard of it.
// A sentence that waits for a busy device and one that waits for a free place both
// read "已停止，还没开始做。".
func TestGoOnMeansWhatWasStoppedBeforeItBegan(t *testing.T) {
	const pointed = "还没交给你就被他停下了"
	goesOn := func(t *testing.T, d *refusedDesk, turns int, words string) {
		t.Helper()
		tellFeishu(t, d.h, "om_go", "继续")
		cmd := d.mac.taken(turns + 1)
		if !strings.HasPrefix(cmd.UserPrompt, "继续") || !strings.Contains(cmd.UserPrompt, "「"+words) || !strings.Contains(cmd.UserPrompt, pointed) {
			t.Errorf("sent %q", cmd.UserPrompt)
		}
		if strings.Contains(cmd.LedgerBlock, "上一轮怎么结束") && !strings.Contains(cmd.LedgerBlock, words) {
			t.Errorf("what it did before that was finished, but it reads %s", cmd.LedgerBlock)
		}
		d.mac.answers(cmd, "这就去做")
		d.reads("om_go", "DONE", "这就去做")
		if msgs, err := d.h.store.ListMessages(t.Context(), d.thread, 50); err != nil || slices.ContainsFunc(msgs, func(m domain.Message) bool { return strings.Contains(m.Content, pointed) }) {
			t.Errorf("he reads the note himself: %+v %v", msgs, err)
		}
		d.says("om_after", "顺便看下日期") // it has heard of it now
		after := d.mac.taken(turns + 2)
		if strings.Contains(after.UserPrompt, pointed) {
			t.Errorf("points at it once more: %q", after.UserPrompt)
		}
	}
	t.Run("设备太忙", func(t *testing.T) {
		eachDesk(t, func(t *testing.T, shows, first bool) {
			d, _, turns := waitingDesk(t, shows, first)
			words := waitingIn(t, d.h, d.thread)[0].Text
			tellFeishu(t, d.h, "om_s", "/stop")
			d.busy(false)
			goesOn(t, d, turns, words)
		})
	})
	t.Run("排着队", func(t *testing.T) {
		eachView(t, func(t *testing.T, shows bool) {
			d := newRefusedDesk(t, shows, false)
			oneAtATime(t, d.h)
			d.mac.answers(d.mac.taken(1), "手册分三章")
			d.reads("om_a", "DONE", "手册分三章")
			chat(t, d.h, "核对发布清单", map[string]string{"harness": "cc"})
			other := d.mac.taken(2)
			d.says("om_b", "把标题改短")
			waitForCondition(t, 5*time.Second, func() bool { return d.mock.mark("om_b") == "OneSecond" }, "it to queue")
			mustStop(t, d.h, d.thread, "已停止")
			d.mac.answers(other, "核对完了")
			goesOn(t, d, 2, "把标题改短")
		})
	})
}

// "重试" on its card means this sentence and not the one before it, which is the
// last that the executor has heard.
func TestFeishuRetrySendsWhatWasStoppedBeforeItBegan(t *testing.T) {
	for _, first := range []bool{true, false} {
		for _, deleted := range []bool{false, true} {
			d, id, turns := waitingDesk(t, true, first)
			waitForCondition(t, 3*time.Second, func() bool { return keepsCard(t, d.h, id) }, "the card")
			words := waitingIn(t, d.h, d.thread)[0].Text
			stopFromCard(t.Context(), d.h, d.thread)
			d.reads(id, "", "重试")
			d.busy(false)
			if deleted {
				d.followup("DELETE", "")
			}
			resp, err := d.h.handleFeishuCardAction(t.Context(), &callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
				Operator: &callback.Operator{OpenID: "ou_owner"},
				Context:  &callback.Context{OpenMessageID: noted(t, d.h, id).Message},
				Action:   &callback.CallBackAction{Value: map[string]any{"action": "retry", "thread_id": string(d.thread)}},
			}})
			if err != nil || (resp.Toast.Type == "success") == deleted {
				t.Fatalf("%+v %v", resp.Toast, err)
			}
			if deleted {
				d.staysPut()
				continue
			}
			cmd := d.mac.taken(turns + 1)
			if !strings.HasPrefix(cmd.UserPrompt, words) {
				t.Errorf("sent %q, not %q", cmd.UserPrompt, words)
			}
			d.mac.answers(cmd, "这就去做")
			d.reads(id, "DONE", "这就去做")
			d.goesOnAfter(turns + 1)
			if w := waitingIn(t, d.h, d.thread); len(w) != 0 {
				t.Errorf("still waits: %+v", w)
			}
		}
	}
}

// What was said after it does not go out by itself either.
func TestStopKeepsWhatWaitsBehindASentenceStillToBegin(t *testing.T) {
	d, _, turns := waitingDesk(t, true, false)
	d.says("om_c", "再加一章")
	d.mac.dispatched(3)
	d.reads("om_b", "", "结果回在后一句下面")
	waitForCondition(t, 3*time.Second, func() bool { return len(waitingIn(t, d.h, d.thread)) == 2 && !d.h.feishuLive.holds(d.row("om_b")) }, "both to wait")
	mustStop(t, d.h, d.thread, "停止")
	d.reads("om_c", "", "已停止，还没开始做。")
	d.reads("om_b", "DONE", "没有送到：你停止了上一轮。")
	d.staysPut()
	for _, w := range waitingIn(t, d.h, d.thread) {
		if w.Status != "unsent" {
			t.Errorf("%+v", w)
		}
	}
	d.goesOnAfter(turns)
}

// The device turns it away at the very moment the owner stops it.
func TestStopsASentenceThatIsJustTurnedAway(t *testing.T) {
	for _, shows := range []bool{true, false} {
		d := newRefusedDesk(t, shows, false)
		cmd := d.mac.taken(1)
		mustStop(t, d.h, d.thread, "正在停止")
		turnedAway(t.Context(), d.h, cmd.CommandID, &protocol.WireError{Code: protocol.CodeBusy, Message: "busy"})
		d.reads("om_a", "", "已停止，还没开始做。")
		d.staysPut()
		d.goesOnAfter(1)
	}
}

// The first executor is out of quota, and the device has no room for the second.
// The sentence waits for it as any other does. It used to be lost, with the words
// of the device on the card.
func TestASentenceWaitsAlsoForWhoeverTakesItOver(t *testing.T) {
	for _, shows := range []bool{true, false} {
		for _, waited := range []bool{true, false} {
			t.Run(map[bool]string{true: "显示过程", false: "只看结果"}[shows]+map[bool]string{true: "，先前已经等过一次", false: ""}[waited], func(t *testing.T) {
				d := newRefusedDesk(t, shows, waited)
				if w := webCall(t, d.h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "cc"}, {"harness": "agy"}}, "is_default": true}, nil); w.Code != 200 {
					t.Fatal(w.Body)
				}
				if waited {
					d.mac.dispatched(1)
					d.waits("om_a")
				}
				first := d.free(1)
				d.mac.works(first, "cli-1")
				d.busy(true)
				d.mac.fails(first, domain.ErrRateLimit, "429")
				waitForCondition(t, 3*time.Second, func() bool {
					list, last := waitingIn(t, d.h, d.thread), d.mac.dispatched(d.mac.count(protocol.MethodDispatchCommand))
					return len(list) == 1 && list[0].Text == "整理值班手册" && list[0].Status == "held" && last.Harness != first.Harness
				}, "the sentence to wait for another executor")
				d.mac.answers(d.free(2), "手册分三章")
				d.reads("om_a", "DONE", "手册分三章")
				if got := d.mock.under("om_a"); strings.Contains(got, "node stopping") || strings.Contains(got, "没做完") {
					t.Errorf("%s", got)
				}
				msgs, err := d.h.store.ListMessages(t.Context(), d.thread, 20)
				said := 0
				for _, m := range msgs {
					if m.SenderType == "user" && m.SenderID == "feishu" {
						said++
					}
				}
				if err != nil || said != 1 {
					t.Errorf("he said it once, not %d times: %+v %v", said, msgs, err)
				}
				d.goesOnAfter(2)
			})
		}
	}
}

// "停" while it waits for the second executor said that nothing was running, and then
// it went out.
func TestStopsASentenceThatWaitsForWhoeverTakesItOver(t *testing.T) {
	eachView(t, func(t *testing.T, shows bool) {
		d := newRefusedDesk(t, shows, false)
		if w := webCall(t, d.h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "cc"}, {"harness": "agy"}}, "is_default": true}, nil); w.Code != 200 {
			t.Fatal(w.Body)
		}
		first := d.mac.taken(1)
		d.mac.works(first, "cli-1")
		d.busy(true)
		d.mac.fails(first, domain.ErrRateLimit, "429")
		if other := d.mac.dispatched(2); other.Harness == first.Harness {
			t.Fatal("wrong fixture: nobody took it over")
		}
		waitForCondition(t, 3*time.Second, func() bool { return len(waitingIn(t, d.h, d.thread)) == 1 && d.h.AtRest(t.Context(), d.thread) }, "it to wait")
		tellFeishu(t, d.h, "om_s", "/stop")
		d.reads("om_s", "DONE", "停的是「整理值班手册」。已停止。")
		d.staysPut()
		d.goesOnAfter(1)
	})
}

// Feishu may be connected anew while a card is open, and the row of its message is
// then open anew too. The card has to close that one, or the next Hub says the answer
// once more.
func TestFeishuCardClosesTheRowThatIsOpenAnew(t *testing.T) {
	eachView(t, func(t *testing.T, shows bool) {
		d, _, turns := waitingDesk(t, shows, true)
		d.begins()
		if _, err := d.h.store.ReopenOutbox(t.Context(), d.row("om_a")); err != nil {
			t.Fatal(err)
		}
		d.mac.answers(d.free(turns+1), "手册分三章")
		d.reads("om_a", "DONE", "手册分三章")
		waitForCondition(t, 5*time.Second, func() bool { return len(pendingRows(t, d.h)) == 0 }, "the row to be closed")
		if n := timesTold(d.mock, "手册分三章"); n != 1 {
			t.Fatalf("said %d times", n)
		}
	})
}

// slowlyUnsent has a sentence given back, and Feishu does not come to an end with
// saying so until told is called.
func slowlyUnsent(t *testing.T, shows bool) (d *refusedDesk, told func()) {
	t.Helper()
	d, _, _ = waitingDesk(t, shows, true)
	if shows {
		waitForCondition(t, 3*time.Second, func() bool { return keepsCard(t, d.h, "om_a") }, "the card")
	}
	d.busy(false)
	back, open := d.withoutClaude(), make(chan struct{})
	at, before := map[bool]string{true: "/cards/card_ck_1", false: "/om_a/reply"}[shows], len(d.mock.snapshotCalls())
	d.mock.mu.Lock()
	d.mock.until, d.mock.slow = open, at
	d.mock.mu.Unlock()
	flushAll(t, d.h)
	waitForCondition(t, 3*time.Second, func() bool {
		list := waitingIn(t, d.h, d.thread)
		return len(list) == 1 && list[0].Status == "unsent" && d.h.feishuLive.holds(d.row("om_a"))
	}, "it to be given back")
	waitForCondition(t, 3*time.Second, func() bool {
		return slices.ContainsFunc(d.mock.snapshotCalls()[before:], func(c mockFeishuCall) bool { return strings.HasSuffix(c.Path, at) })
	}, "the last words to be on their way")
	d.mock.mu.Lock()
	d.mock.slow = "" // only those words are late
	d.mock.mu.Unlock()
	back()
	return d, func() { close(open) }
}

func eachView(t *testing.T, run func(t *testing.T, shows bool)) {
	for _, shows := range []bool{true, false} {
		t.Run(map[bool]string{true: "显示过程", false: "只看结果"}[shows], func(t *testing.T) { run(t, shows) })
	}
}

// Nobody waits for Feishu: not the button that sends it after all, nor what is said
// next in that conversation.
func TestFeishuBeingSlowHoldsUpNoConversation(t *testing.T) {
	eachView(t, func(t *testing.T, shows bool) {
		d, told := slowlyUnsent(t, shows)
		done := make(chan struct{})
		go func() {
			defer close(done)
			d.followup("POST", "/resend")
			tell(t, d.h, d.thread, "顺便看下日期", nil)
		}()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("the page waits for Feishu")
		}
		<-done
		d.mac.answers(d.mac.taken(1), "手册分三章")
		next := d.mac.taken(2)
		time.Sleep(300 * time.Millisecond)
		if got := d.mock.under("om_a"); strings.Contains(got, "手册分三章") {
			t.Errorf("the answer came before \"it was not sent\":\n%s", got)
		}
		told()
		d.closed()
		d.reads("om_a", "DONE", "手册分三章")
		d.mac.answers(next, "今天是周四")
		d.goesOnAfter(2)
	})
}

// "It was not sent" closes the row of a message late. The answer comes later still,
// also to the next Hub.
func TestFeishuGetsTheAnswerAfterLateWords(t *testing.T) {
	eachView(t, func(t *testing.T, shows bool) {
		for _, restart := range []string{"", "at once", "later"} {
			d, told := slowlyUnsent(t, shows)
			d.followup("POST", "/resend")
			cmd := d.mac.taken(1)
			told()
			if restart != "at once" { // the new card has its own mark by now, and the next Hub can take it off
				waitForCondition(t, 5*time.Second, func() bool {
					d.h.feishuLive.mu.Lock()
					cards := len(d.h.feishuLive.turns)
					d.h.feishuLive.mu.Unlock()
					return cards == 1 && d.mock.mark("om_a") == "OnIt" && keepsMark(t, d.h, "om_a")
				}, "the mark of the new card")
			}
			if restart != "" {
				d.h = rebootHub(t, d.h, d.mac, cmd.SessionID)
				d.h.StartOutboxWorker(t.Context())
				t.Cleanup(d.h.StopOutboxWorker)
			}
			d.mac.answers(cmd, "手册分三章")
			d.reads("om_a", "DONE", "手册分三章")
			d.goesOnAfter(1)
		}
	})
}
