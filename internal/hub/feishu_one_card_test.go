package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
)

// refusedDesk is a conversation from Feishu whose device can turn sentences away.
type refusedDesk struct {
	*testing.T
	h      *Hub
	mac    *stopDevice
	mock   *mockFeishuOpenAPI
	thread domain.ThreadID
}

func newRefusedDesk(t *testing.T, shows, busy bool, harnesses ...string) *refusedDesk {
	t.Helper()
	h, mac, mock, _ := ownerPhone(t)
	showProcess(t, h, shows)
	if len(harnesses) > 0 {
		var candidates []map[string]string
		for _, harness := range harnesses {
			candidates = append(candidates, map[string]string{"harness": harness})
		}
		if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": candidates, "is_default": true}, nil); w.Code != 200 {
			t.Fatal(w.Body)
		}
	}
	// Said anywhere but in Feishu, a sentence would have to begin a new session.
	if w := webCall(t, h, "PUT", "/api/v1/settings/instructions", map[string]any{"revision": 0, "markdown": "回答尽量短", "on": true}, nil); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	d := &refusedDesk{T: t, h: h, mac: mac, mock: mock}
	d.busy(busy)
	d.thread = tellFeishu(t, h, "om_a", "整理值班手册").ThreadID
	return d
}

func (d *refusedDesk) busy(on bool) {
	d.mac.mu.Lock()
	defer d.mac.mu.Unlock()
	if d.mac.full = nil; on {
		d.mac.full = &protocol.WireError{Code: protocol.CodeBusy, Message: "session busy or node stopping"}
	}
}

// withoutClaude takes Claude Code away from the device until back is called.
func (d *refusedDesk) withoutClaude() (back func()) {
	d.Helper()
	node, err := d.h.store.GetNode(d.Context(), d.mac.id)
	if err != nil {
		d.Fatal(err)
	}
	runs := func(list []domain.NodeHarness) {
		node.Harnesses = list
		if err := d.h.store.UpsertNode(d.Context(), node); err != nil {
			d.Fatal(err)
		}
	}
	all := node.Harnesses
	runs(all[:1])
	return func() { runs(all) }
}

func (d *refusedDesk) says(id, text string) SendResult {
	return tellFeishu(d.T, d.h, id, text+" #"+string(d.thread))
}

func (d *refusedDesk) row(id string) domain.OutboxID {
	d.Helper()
	row, err := d.h.store.OutboxByKey(d.Context(), "feishu-reply-"+id)
	if err != nil {
		d.Fatal(id, err)
	}
	return row.ID
}

func (d *refusedDesk) waits(id string) {
	d.Helper()
	waitForCondition(d.T, 5*time.Second, func() bool {
		return d.h.feishuLive.holds(d.row(id)) && len(waitingIn(d.T, d.h, d.thread)) > 0
	}, id+" to wait with its card")
}

// turnedAway lets om_b wait behind om_a, and the device then turns it away.
func (d *refusedDesk) turnedAway() {
	d.Helper()
	first := d.mac.taken(1)
	d.says("om_b", "把标题改短")
	d.busy(true)
	d.mac.answers(first, "手册分三章")
	d.mac.dispatched(2)
	d.waits("om_b")
}

func (d *refusedDesk) followup(method, then string) {
	d.Helper()
	if w := webCall(d.T, d.h, method, "/api/v1/followups/"+waitingIn(d.T, d.h, d.thread)[0].ID+then, nil, nil); w.Code != 200 {
		d.Fatalf("%d %s", w.Code, w.Body)
	}
}

func (d *refusedDesk) deleted(id string) {
	d.Helper()
	was, err := d.h.store.GetThread(d.Context(), d.thread)
	if err != nil {
		d.Fatal(err)
	}
	d.followup("DELETE", "")
	d.reads(id, "", "已经在网页上删掉")
	if th, err := d.h.store.GetThread(d.Context(), d.thread); err != nil || th.Status != "interrupted" && (th.Status != was.Status || was.Status != "detached_external") {
		d.Errorf("nothing failed, but the conversation is %s %v", th.Status, err)
	}
	if strings.Contains(d.mock.under(id), "重试") {
		d.Errorf("offers to try something else again:\n%s", d.mock.under(id))
	}
	d.busy(false)
}

func (d *refusedDesk) reads(id, mark, words string) {
	d.Helper()
	for range 100 {
		if d.mock.mark(id) == mark && strings.Contains(d.mock.under(id), words) {
			return
		}
		// An answer that missed its card waits in its row for the worker, which a test has not.
		if _, err := d.h.DrainOutboxOnce(d.Context()); err != nil {
			d.Fatal(err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	d.Fatalf("%s is marked %q and reads:\n%s", id, d.mock.mark(id), d.mock.under(id))
}

// goesOnAfter says something else after so many turns, and finds it answered and
// every card closed.
func (d *refusedDesk) goesOnAfter(turns int) {
	d.Helper()
	d.says("om_z", "查一下排班")
	last := d.mac.taken(turns + 1)
	if !strings.HasPrefix(last.UserPrompt, "查一下排班") {
		d.Fatalf("wrong fixture: %q", last.UserPrompt)
	}
	d.mac.answers(last, "今天是老王")
	d.reads("om_z", "DONE", "今天是老王")
	d.closed()
}

func (d *refusedDesk) closed() {
	d.Helper()
	waitForCondition(d.T, 5*time.Second, func() bool {
		d.h.feishuLive.mu.Lock()
		defer d.h.feishuLive.mu.Unlock()
		return len(d.h.feishuLive.turns) == 0
	}, "every card to be closed")
}

// A device may turn a sentence away, and Alex sends it again. The message in
// Feishu has one card all the while. One left open would take the answer to what
// is said next.
func TestAFeishuSentenceKeepsItsCardUntilItIsAnswered(t *testing.T) {
	for name, goes := range map[string]func(d *refusedDesk) (turns int){
		"the first sentence": func(d *refusedDesk) int {
			d.mac.dispatched(1)
			d.waits("om_a")
			d.busy(false)
			flushAll(d.T, d.h)
			d.mac.answers(d.mac.taken(1), "手册分三章")
			d.reads("om_a", "DONE", "手册分三章")
			if n := cardsUnder(d.mock, "om_a"); n != 1 {
				d.Errorf("%d cards under om_a", n)
			}
			return 1
		},
		"the first sentence, deleted on the page": func(d *refusedDesk) int {
			d.mac.dispatched(1)
			d.waits("om_a")
			d.deleted("om_a")
			return 0
		},
		"one that waited": func(d *refusedDesk) int {
			d.turnedAway()
			d.busy(false)
			flushAll(d.T, d.h)
			d.mac.answers(d.mac.taken(2), "标题改短了")
			d.reads("om_b", "DONE", "标题改短了")
			if n := cardsUnder(d.mock, "om_b"); n != 2 { // the first says that it waits
				d.Errorf("%d cards under om_b", n)
			}
			return 2
		},
		"one that goes into a new session": func(d *refusedDesk) int {
			d.turnedAway()
			old := d.mac.dispatched(2).SessionID
			if err := d.h.store.SetSystemState(d.Context(), noResumeKey(old), "原来的会话打不开了"); err != nil {
				d.Fatal(err)
			}
			d.busy(false)
			flushAll(d.T, d.h)
			next := d.mac.taken(2)
			if next.SessionID == old {
				d.Fatal("wrong fixture: the same session")
			}
			d.mac.answers(next, "标题改短了")
			d.reads("om_b", "DONE", "标题改短了")
			return 2
		},
		"two that go out one by one": func(d *refusedDesk) int {
			d.turnedAway()
			d.says("om_c", "再加一章")
			d.mac.dispatched(3)
			waitForCondition(d.T, 3*time.Second, func() bool { return len(waitingIn(d.T, d.h, d.thread)) == 2 }, "both to wait")
			first := d.free(2)
			if !strings.HasPrefix(first.UserPrompt, "把标题改短") || strings.Contains(first.UserPrompt, "再加一章") {
				d.Fatalf("wrong first message: %q", first.UserPrompt)
			}
			d.mac.answers(first, "标题改短了")
			second := d.mac.taken(3)
			if !strings.HasPrefix(second.UserPrompt, "再加一章") {
				d.Fatalf("wrong second message: %q", second.UserPrompt)
			}
			d.mac.answers(second, "加好了")
			d.reads("om_b", "DONE", "标题改短了")
			d.reads("om_c", "DONE", "加好了")
			if strings.Contains(d.mock.under("om_b"), "加好了") || strings.Contains(d.mock.under("om_c"), "标题改短了") {
				d.Error("answered under the wrong message")
			}
			return 3
		},
		"deleted on the page": func(d *refusedDesk) int {
			d.turnedAway()
			d.deleted("om_b")
			return 1
		},
		"given back, and another with it": func(d *refusedDesk) int {
			d.turnedAway()
			d.busy(false)
			back := d.withoutClaude()
			d.says("om_c", "再加一章")
			d.reads("om_b", "", "没有送到")
			d.reads("om_c", "DONE", "没有送到")
			back() // the first one goes out after all
			d.followup("POST", "/resend")
			d.mac.answers(d.mac.taken(2), "标题改短了")
			d.reads("om_b", "DONE", "标题改短了")
			return 2
		},
	} {
		for _, shows := range []bool{true, false} {
			t.Run(name+map[bool]string{true: ", with the process", false: ", with the result only"}[shows], func(t *testing.T) {
				d := newRefusedDesk(t, shows, strings.HasPrefix(name, "the first sentence"))
				d.goesOnAfter(goes(d))
			})
		}
	}
}

// Deleting the later sentence leaves the earlier one on its own card.
func TestASentenceIsAnsweredWhenTheNextIsDeleted(t *testing.T) {
	d := newRefusedDesk(t, true, false)
	d.turnedAway()
	d.says("om_c", "再加一章")
	d.mac.dispatched(3)
	d.waits("om_b")
	waitForCondition(t, 3*time.Second, func() bool { return len(waitingIn(t, d.h, d.thread)) == 2 }, "both to wait")
	if w := webCall(t, d.h, "DELETE", "/api/v1/followups/"+waitingIn(t, d.h, d.thread)[1].ID, nil, nil); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	waitForCondition(t, 3*time.Second, func() bool {
		row, err := d.h.store.OutboxByKey(t.Context(), "feishu-reply-om_c")
		var shown OutboxPayload
		if err != nil || json.Unmarshal([]byte(row.PayloadJSON), &shown) != nil {
			return false
		}
		return strings.Contains(strings.Join(d.mock.rewritten()[shown.Card], ""), "已经在网页上删掉")
	}, "the waiting card to show that it was deleted")
	d.busy(false)
	flushAll(t, d.h)
	d.mac.answers(d.mac.taken(2), "标题改短了")
	d.reads("om_b", "DONE", "标题改短了")
}

// The turn may be over before Alex has noted which card goes on with it.
func TestAnAnswerThatOvertakesTheBookkeepingIsToldOnce(t *testing.T) {
	// Whichever card is open for the session by then takes the answer.
	overtaken := func(d *refusedDesk) (over *atomic.Bool) {
		row := d.row("om_b")
		over = new(atomic.Bool)
		// Once the turn is sent, the limit of the day is what looks at the clock.
		if _, err := d.h.UpdateBudgetConfig(d.Context(), BudgetConfig{DailyCostLimitUSD: 100}); err != nil {
			d.Fatal(err)
		}
		d.h.SetClock(func() time.Time {
			// A card looks at the clock while it is locked, and could not take the answer.
			turns, _ := d.h.store.LiveTurns(d.Context(), d.thread)
			if len(turns) != 1 || turns[0].State != "sent" || strings.Contains(string(debug.Stack()), ").runTurn") || !over.CompareAndSwap(false, true) {
				return time.Now()
			}
			if sid := turns[0].Item.SessionID; d.h.feishuLive.running(sid) != nil {
				d.h.feishuLive.OnAssistantMessage(sid, "msg_early", "标题改短了", "")
				d.h.feishuLive.OnSessionTerminal(d.Context(), d.thread, sid, feishu.TurnStateCompleted, "")
				for end := time.Now().Add(3 * time.Second); d.h.feishuLive.holds(row) && time.Now().Before(end); {
					time.Sleep(5 * time.Millisecond)
				}
			}
			return time.Now()
		})
		return over
	}
	t.Run("alone", func(t *testing.T) {
		d := newRefusedDesk(t, true, false)
		d.turnedAway()
		d.busy(false)
		over := overtaken(d)
		flushAll(t, d.h)
		d.mac.answers(d.mac.taken(2), "标题改短了")
		d.reads("om_b", "DONE", "标题改短了")
		waitForCondition(t, 3*time.Second, func() bool { return d.h.AtRest(t.Context(), d.thread) && !d.h.feishuLive.holds(d.row("om_b")) }, "the turn to end")
		if n := cardsUnder(d.mock, "om_b"); !over.Load() || n != 2 {
			t.Fatalf("%d cards under om_b, one of them says that it waits", n)
		}
	})
	t.Run("with another", func(t *testing.T) {
		d := newRefusedDesk(t, true, false)
		d.turnedAway()
		d.busy(false)
		over := overtaken(d)
		d.says("om_c", "再加一章")
		d.mac.answers(d.mac.taken(2), "标题改短了")
		d.reads("om_b", "DONE", "标题改短了")
		d.mac.answers(d.mac.taken(3), "加好了")
		d.reads("om_c", "DONE", "加好了")
		if under := d.mock.under("om_c"); !over.Load() || strings.Contains(under, "标题改短了") {
			t.Fatalf("answered under the later one too:\n%s", under)
		}
	})
}

// While a device has no place left, a question from a group waits for it. The
// answer is said where the question came from.
func TestAQuestionFromAGroupWaitsForTheDevice(t *testing.T) {
	h, mac, mock, _ := ownerPhone(t)
	mac.answersOthers(func(protocol.OutsiderParams) protocol.OutsiderResult {
		return protocol.OutsiderResult{Text: "下午三点"}
	})
	d := &refusedDesk{T: t, h: h, mac: mac, mock: mock}
	var work []protocol.DispatchCommandParams
	for h.slots.spare(mac.id) {
		chat(t, h, fmt.Sprint("整理第", len(work)+1, "份手册"), map[string]string{"harness": "cc"})
		work = append(work, mac.dispatched(len(work)+1))
	}
	ask := sayInGroup(t, h, "ou_colleague", "明天几点开会", func(ev *FeishuInboundEvent) { ev.MessageID = "om_g" })
	time.Sleep(100 * time.Millisecond)
	if q, asked := asideOf(h).of(ask); asked {
		t.Fatalf("a full device was asked: %+v", q)
	}
	mac.answers(work[0], "好了")
	if ask = untilSettled(t, h, ask); ask.State != domain.AskAnswered {
		t.Fatalf("%+v", ask)
	}
	d.reads("om_g", "DONE", "下午三点")
}

// The owner sends it after all while Feishu is still being told that it is not sent.
func TestASentenceSentAfterAllIsAnsweredAfterItsLastWords(t *testing.T) {
	d := newRefusedDesk(t, false, true)
	d.mac.dispatched(1)
	d.waits("om_a")
	d.busy(false)
	back := d.withoutClaude()
	var first sync.Once
	telling, told := make(chan struct{}), make(chan struct{})
	d.mock.mu.Lock()
	d.mock.onSendInteractive = func(string) { first.Do(func() { close(telling); <-told }) }
	d.mock.mu.Unlock()
	flushAll(t, d.h)
	<-telling
	back()
	sent := make(chan int)
	go func() {
		sent <- webCall(t, d.h, "POST", "/api/v1/followups/"+waitingIn(t, d.h, d.thread)[0].ID+"/resend", nil, nil).Code
	}()
	d.mac.answers(d.mac.taken(1), "手册分三章")
	time.Sleep(100 * time.Millisecond)
	close(told)
	if code := <-sent; code != 200 {
		t.Fatal(code)
	}
	d.reads("om_a", "DONE", "手册分三章")
	waitForCondition(t, 3*time.Second, func() bool { return !d.h.feishuLive.holds(d.row("om_a")) && len(pendingRows(t, d.h)) == 0 }, "the message to be settled")
	d.reads("om_a", "DONE", "手册分三章")
}

// What does not get through at once is sent again, and not under the number of
// what the message was told first.
func TestThatASentenceIsNotSentIsToldOnceFeishuListens(t *testing.T) {
	d := newRefusedDesk(t, false, false)
	first := d.mac.taken(1)
	d.says("om_b", "把标题改短")
	d.reads("om_b", "DONE", "等它做完就发")
	d.withoutClaude()
	refuse := func(code int) {
		d.mock.mu.Lock()
		defer d.mock.mu.Unlock()
		d.mock.replyErrByMsgID["om_b"], d.mock.createFail = code, code != 0
	}
	refuse(230013)
	d.mac.answers(first, "手册分三章")
	waitForCondition(t, 5*time.Second, func() bool {
		row, err := d.h.store.OutboxByKey(t.Context(), "feishu-reply-om_b")
		return err == nil && row.Status == "pending" && strings.Contains(row.PayloadJSON, "没有送到")
	}, "the words to be kept")
	d.reads("om_a", "DONE", "手册分三章")
	refuse(0)
	refused := cardsUnder(d.mock, "om_b")
	waitForCondition(t, 3*time.Second, func() bool { return len(pendingRows(t, d.h)) == 0 }, "every message to be settled")
	if cardsUnder(d.mock, "om_b") != refused+1 {
		t.Fatalf("under the message:\n%s", d.mock.under("om_b"))
	}
}

// Feishu and the outbox worker both leave out what they have seen under a number.
func TestTheWorkerSendsWhatARowSaysTheSecondTime(t *testing.T) {
	mock := newMockFeishuOpenAPI(t)
	h, _ := setupFeishuLiveHub(t, mock, true)
	row, err := h.store.CreateOutbox(t.Context(), domain.OutboxEntry{Channel: "feishu", IdempotencyKey: "feishu-reply-om_a", PayloadJSON: `{"inbound":true,"chat_id":"oc_dm","chat_type":"p2p","reply_to":"om_a","text":"等它做完就发"}`})
	if err != nil {
		t.Fatal(err)
	}
	pendingRows(t, h)
	if _, err = h.store.ReopenOutbox(t.Context(), row.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = h.store.PatchOutbox(t.Context(), row.ID, OutboxPayload{Text: "手册分三章"}); err != nil {
		t.Fatal(err)
	}
	if rows := pendingRows(t, h); len(rows) != 0 || !strings.Contains(mock.under("om_a"), "手册分三章") {
		t.Fatalf("%+v, and under the message:\n%s", rows, mock.under("om_a"))
	}
}

// Another hand left the mark, so its emoji is not known here.
func TestAMessageThatIsNotAnsweredLosesItsMark(t *testing.T) {
	mock := newMockFeishuOpenAPI(t)
	h, client := setupFeishuLiveHub(t, mock, true)
	h.feishuLive.reactions.Keep("om_a", "", "rx_9")
	h.feishuLive.reactions.SetState(t.Context(), client, "om_a", feishu.ReactionStopped)
	for _, c := range mock.snapshotCalls() {
		if c.Method == http.MethodDelete && strings.HasSuffix(c.Path, "/messages/om_a/reactions/rx_9") {
			return
		}
	}
	t.Fatal("it is still there")
}

// Sent again and turned away again, a sentence is under way all the time. Taken
// for one that broke off, its message would be told so.
func TestASentenceThatIsSentAgainAndAgainIsAlwaysUnderWay(t *testing.T) {
	d := newRefusedDesk(t, false, true)
	d.mac.dispatched(1)
	d.waits("om_a")
	held, err := d.h.store.Followups(t.Context(), d.thread)
	if err != nil {
		t.Fatal(err)
	}
	var seen, lost atomic.Int32
	var looking sync.WaitGroup
	ctx, stop := context.WithCancel(t.Context())
	for range 4 {
		looking.Go(func() {
			for ctx.Err() == nil {
				if _, open, err := openTurn(ctx, d.h, d.thread, held[0].Message); err == nil && !open {
					lost.Add(1)
				}
				seen.Add(1)
			}
		})
	}
	for n := 2; n < 17; n++ {
		flushAll(t, d.h)
		d.mac.dispatched(n)
		d.waits("om_a")
	}
	stop()
	looking.Wait()
	if seen.Load() < 60 || lost.Load() > 0 {
		t.Fatalf("looked %d times, and %d times it was not there", seen.Load(), lost.Load())
	}
}

// Whoever shows a message a second time goes on with the card it has.
func TestShowingAMessageTwiceOpensOneCard(t *testing.T) {
	d := newRefusedDesk(t, true, false)
	cmd := d.mac.taken(1)
	client, _ := d.h.getFeishuClient(t.Context()).(feishu.RichClient)
	d.h.feishuLive.StartTurn(t.Context(), client, SendResult{ThreadID: d.thread, SessionID: cmd.SessionID}, feishu.ReplyTarget{OriginMessageID: "om_a", ChatID: "oc_dm", ChatType: "p2p"}, true, d.row("om_a"))
	d.mac.answers(cmd, "手册分三章")
	d.reads("om_a", "DONE", "手册分三章")
	if n := cardsUnder(d.mock, "om_a"); n != 1 {
		t.Fatalf("%d cards under the message", n)
	}
	d.goesOnAfter(1)
}

// The message handler shows the turn it began while Alex sends that turn once more.
func TestTwoAtOnceShowOneFeishuCard(t *testing.T) {
	d := newRefusedDesk(t, true, false)
	d.mac.taken(1)
	client, _ := d.h.getFeishuClient(t.Context()).(feishu.RichClient)
	row, err := d.h.store.CreateOutbox(t.Context(), domain.OutboxEntry{Channel: "feishu", IdempotencyKey: "feishu-reply-om_t", PayloadJSON: `{"inbound":true,"chat_id":"oc_dm","chat_type":"p2p","reply_to":"om_t"}`})
	if err != nil {
		t.Fatal(err)
	}
	var all sync.WaitGroup
	for range 12 {
		all.Go(func() {
			d.h.feishuLive.StartTurn(t.Context(), client, SendResult{ThreadID: d.thread, SessionID: "ses_x"}, feishu.ReplyTarget{OriginMessageID: "om_t", ChatID: "oc_dm", ChatType: "p2p"}, true, row.ID)
		})
	}
	all.Wait()
	d.h.feishuLive.mu.Lock()
	defer d.h.feishuLive.mu.Unlock()
	n := 0
	for _, turn := range d.h.feishuLive.turns {
		if turn.outboxID == row.ID {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d cards for one message", n)
	}
}
