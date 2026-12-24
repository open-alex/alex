package hub

import (
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

const lostWords = "把旧的都删了"

// sayAgain sends a sentence under its own number, which the page does once more
// if no answer to it came back. The owner may have picked another tier meanwhile.
func (w *tierDesk) sayAgain(id domain.ThreadID, tier domain.PermissionMode) (int, string) {
	w.Helper()
	path, body := "/api/v1/chat/send", map[string]any{"prompt": lostWords, "external_msg_id": "web_1", "permission_mode": tier}
	if id == "" {
		path = "/api/v1/intake/send"
	} else {
		body["thread_id"] = id
	}
	got := webCall(w.T, w.h, "POST", path, body, nil)
	return got.Code, strings.TrimSpace(got.Body.String())
}

func (w *tierDesk) mustSay(id domain.ThreadID, tier domain.PermissionMode) string {
	w.Helper()
	code, body := w.sayAgain(id, tier)
	if code != 200 {
		w.Fatalf("%d %s", code, body)
	}
	return body
}

// once checks that the conversation has these words one time, and that nothing
// else was done because of them.
func (w *tierDesk) once(id domain.ThreadID) {
	w.Helper()
	if said := openThread(w.T, w.h, id).said(); strings.Count(said, "user: "+lostWords) != 1 {
		w.Errorf("it does not stand there once:\n%s", said)
	}
	if list := waitingIn(w.T, w.h, id); len(list) != 0 {
		w.Errorf("and it waits: %+v", list)
	}
	w.mac.noMore(w.seen)
}

// The same sentence with less room is not a second one. Whatever became of it, it
// goes on with what is picked now.
func TestTheSameSentenceWithLessRoom(t *testing.T) {
	desk := func(t *testing.T) (*tierDesk, domain.ThreadID, string) {
		w := newTierDesk(t)
		id, title := w.conversation(domain.PermAuto)
		return w, id, title
	}
	t.Run("while it waits", func(t *testing.T) {
		w, id, _ := desk(t)
		cmd := w.runs(id)
		w.mustSay(id, "")
		w.mustSay(id, domain.PermDefault)
		wantTier(t, w.h, id, "default")
		wantWaiting(t, w.h, id, "held", "正在停下这一轮，停好后按新的权限继续", lostWords)
		w.mac.stopped(1)
		w.mac.killed(cmd)
		again := w.next()
		wantTurn(t, again, lostWords, domain.PermDefault)
		w.mac.done(again)
		w.once(id)
	})
	t.Run("while there is no room for it, or its device is away", func(t *testing.T) {
		for _, away := range []bool{false, true} {
			w, id, _ := desk(t)
			other, _ := w.conversation(domain.PermAuto)
			w.h.slots.SetCaps(map[domain.NodeID]int{w.mac.id: 1})
			busy := w.runs(other)
			w.mustSay(id, "")
			if away {
				w.mac.drop()
			}
			w.mustSay(id, domain.PermDefault)
			wantTier(t, w.h, id, "default")
			w.quiet()
			if away {
				w.mac.connect()
			} else {
				w.mac.done(busy)
			}
			again := w.next()
			wantTurn(t, again, lostWords, domain.PermDefault)
			w.mac.done(again)
			if n := w.mac.count(protocol.MethodInterruptTurn); n != 0 {
				t.Errorf("a turn was stopped that had not begun")
			}
			w.once(id)
		}
	})
	t.Run("while it runs", func(t *testing.T) {
		w, id, _ := desk(t)
		w.mustSay(id, "")
		cmd := w.next()
		w.mustSay(id, domain.PermDefault)
		wantTier(t, w.h, id, "default")
		if list := waitingIn(t, w.h, id); len(list) != 0 {
			t.Errorf("it is shown twice: %+v", list)
		}
		w.mustSay(id, domain.PermDefault) // and once more
		w.mac.stopped(1)
		w.mac.killed(cmd)
		again := w.next()
		wantTurn(t, again, lostWords, domain.PermDefault)
		w.mac.done(again)
		if n := w.mac.count(protocol.MethodInterruptTurn); n != 1 {
			t.Errorf("stopped %d times", n)
		}
		w.once(id)
	})
	t.Run("while it runs, and the Hub restarts before that has stopped", func(t *testing.T) {
		w, id, _ := desk(t)
		w.mustSay(id, "")
		cmd := w.next()
		w.mustSay(id, domain.PermDefault)
		w.mac.stopped(1)
		w.h = rebootHub(t, w.h, w.mac, cmd.SessionID)
		if said := openThread(t, w.h, id).said(); strings.Count(said, "user: "+lostWords) != 1 {
			t.Errorf("the words are gone:\n%s", said)
		}
		w.mac.killed(cmd)
		again := w.next()
		wantTurn(t, again, lostWords, domain.PermDefault)
		w.mac.done(again)
		w.once(id)
	})
	t.Run("just as it was done", func(t *testing.T) {
		w, id, _ := desk(t)
		w.mustSay(id, "")
		cmd := w.next()
		w.mustSay(id, domain.PermDefault)
		w.mac.stopped(1)
		w.mac.done(cmd)
		waitForCondition(t, 3*time.Second, func() bool {
			return strings.Contains(openThread(t, w.h, id).said(), "上一轮刚好做完，没有再做一遍。")
		}, "the conversation to say so")
		w.once(id)
		wantTier(t, w.h, id, "default")
	})
	t.Run("done before anybody could stop it", func(t *testing.T) {
		w, id, _ := desk(t)
		w.mustSay(id, "")
		cmd := w.next()
		turns, busy, err := underWay(t.Context(), w.h, id)
		if err != nil || len(turns) != 1 {
			t.Fatal(turns, err)
		}
		last, err := w.h.store.GetSession(t.Context(), cmd.SessionID)
		if err != nil {
			t.Fatal(err)
		}
		w.mac.done(cmd)
		waitForCondition(t, 3*time.Second, func() bool { return w.h.AtRest(t.Context(), id) }, "the turn to be over")
		ctx, release := hold(t.Context(), w.h, id)
		_, err = keepWords(ctx, w.h, SendRequest{ThreadID: id, Channel: "web", Prompt: lostWords, ExternalMsgID: "web_1", PermissionMode: domain.PermDefault, ownerBinding: webOwner,
			message: turns[0].Item.InputID, again: turns[0].Item.ID}, last, turns, busy, nil)
		release()
		if err != nil {
			t.Fatal(err)
		}
		w.once(id)
		wantTier(t, w.h, id, "default")
	})
	t.Run("and it cannot be stopped", func(t *testing.T) {
		w, id, _ := desk(t)
		w.mustSay(id, "")
		cmd := w.next()
		w.mac.refuse = "没有权限停下它"
		if code, body := w.sayAgain(id, domain.PermDefault); code == 200 || !strings.Contains(body, "没停下来") {
			t.Errorf("%d %s", code, body)
		}
		w.mac.done(cmd)
		w.once(id)
		wantTier(t, w.h, id, "default")
	})
	t.Run("long done", func(t *testing.T) {
		w, id, _ := desk(t)
		w.mustSay(id, "")
		w.mac.done(w.next())
		w.mustSay(id, domain.PermDefault)
		w.once(id)
		wantTier(t, w.h, id, "default")
	})
	t.Run("given back", func(t *testing.T) {
		w, id, _ := desk(t)
		cmd := w.runs(id)
		w.mustSay(id, "")
		mustStop(t, w.h, id, "")
		w.mac.killed(cmd)
		waitForCondition(t, 3*time.Second, func() bool {
			list := waitingIn(t, w.h, id)
			return len(list) == 1 && list[0].Status == "unsent"
		}, "the words to come back")
		w.mustSay(id, domain.PermDefault)
		again := w.next()
		wantTurn(t, again, lostWords, domain.PermDefault)
		w.mac.done(again)
		w.once(id)
	})
	t.Run("the first one of its conversation", func(t *testing.T) {
		w := newTierDesk(t)
		w.d.says(decide.New, "", 0.95)
		w.mustSay("", "")
		cmd := w.next()
		w.mustSay("", domain.PermDefault)
		w.mac.stopped(1)
		w.mac.killed(cmd)
		again := w.next()
		wantTurn(t, again, lostWords, domain.PermDefault)
		w.mac.done(again)
		wantTier(t, w.h, cmd.ThreadID, "default")
		w.once(cmd.ThreadID)
	})
	t.Run("Alex put it there", func(t *testing.T) {
		w, id, title := desk(t)
		w.d.says(decide.Say, title, 0.95)
		w.mustSay("", "")
		cmd := w.next()
		w.mustSay("", domain.PermDefault)
		w.mac.stopped(1)
		w.mac.killed(cmd)
		again := w.next()
		wantTurn(t, again, lostWords, domain.PermDefault)
		w.mac.done(again)
		w.once(id)
		wantTier(t, w.h, id, "auto") // it was not picked there
		// Moved from here, it takes that along.
		w.moved(routeOf(t, w.h, id, lostWords), "")
		wantTurn(t, w.next(), lostWords, domain.PermDefault)
	})
	t.Run("Alex asks where it belongs", func(t *testing.T) {
		w, id, title := desk(t)
		w.d.says(decide.Say, title, 0.4)
		w.mustSay("", "")
		body := w.mustSay("", domain.PermDefault)
		if list := waitingOnPage(t, w.h, nil); len(list) != 1 || !strings.Contains(body, list[0].ID) {
			t.Fatalf("%+v\n%s", list, body)
		} else {
			w.tap(list[0].ID, decide.Say+"_"+string(id))
		}
		again := w.next()
		wantTurn(t, again, lostWords, domain.PermDefault)
		w.mac.done(again)
		w.once(id)
		wantTier(t, w.h, id, "auto")
	})
	t.Run("with more room it is only the same one", func(t *testing.T) {
		w, id, _ := desk(t)
		w.mustSay(id, "")
		cmd := w.next()
		w.mustSay(id, domain.PermBypass)
		if n := w.mac.count(protocol.MethodInterruptTurn); n != 0 {
			t.Errorf("it was stopped")
		}
		wantTier(t, w.h, id, "auto")
		w.mac.done(cmd)
		w.once(id)
	})
	t.Run("while it waits, with more room or from the command line", func(t *testing.T) {
		w, id, _ := desk(t)
		cmd := w.runs(id)
		w.mustSay(id, "")
		w.mustSay(id, domain.PermBypass)
		body := map[string]any{"prompt": lostWords, "external_msg_id": "web_1", "permission_mode": "default", "thread_id": id}
		if got := webCall(t, w.h, "POST", "/api/v1/chat/send", body, notThePage); got.Code != 200 {
			t.Fatalf("%d %s", got.Code, got.Body)
		}
		wantWaiting(t, w.h, id, "held", "等它做完就发", lostWords)
		w.mac.done(cmd)
		again := w.next()
		wantTurn(t, again, lostWords, domain.PermAuto)
		w.mac.done(again)
		w.once(id)
		wantTier(t, w.h, id, "auto")
	})
	t.Run("not from the command line", func(t *testing.T) {
		w, id, _ := desk(t)
		w.mustSay(id, "")
		cmd := w.next()
		body := map[string]any{"prompt": lostWords, "external_msg_id": "web_1", "permission_mode": "default", "thread_id": id}
		if got := webCall(t, w.h, "POST", "/api/v1/chat/send", body, notThePage); got.Code != 200 {
			t.Fatalf("%d %s", got.Code, got.Body)
		}
		if n := w.mac.count(protocol.MethodInterruptTurn); n != 0 {
			t.Errorf("a program stopped the turn")
		}
		wantTier(t, w.h, id, "auto")
		w.mac.done(cmd)
		w.once(id)
	})
}

// A tier picked on the home page is for that one sentence. If it never runs, nothing
// of it stays. One picked in the conversation is the owner's choice for it.
func TestATierGoesWithTheSentenceItWasPickedFor(t *testing.T) {
	for name, stays := range map[string]domain.PermissionMode{"home": domain.PermDefault, "conversation": domain.PermBypass} {
		t.Run(name, func(t *testing.T) {
			w := newTierDesk(t)
			inSettings(t, w.h, "default")
			id, title := w.conversation(domain.PermDefault)
			cmd := w.runs(id)
			if name == "home" {
				w.d.says(decide.Say, title, 0.95)
				w.home(lostWords, domain.PermBypass)
			} else {
				tell(t, w.h, id, lostWords, map[string]any{"permission_mode": "bypass"})
			}
			list := waitingIn(t, w.h, id)
			if len(list) != 1 {
				t.Fatalf("%+v", list)
			}
			if got := webCall(t, w.h, "DELETE", "/api/v1/followups/"+list[0].ID, nil, nil); got.Code != 200 {
				t.Fatalf("%d %s", got.Code, got.Body)
			}
			wantTier(t, w.h, id, string(stays))
			w.mac.done(cmd)
			tell(t, w.h, id, "再加一节交接", nil)
			wantTurn(t, w.next(), "再加一节交接", stays)
		})
	}
}

// Full access that he gave one sentence is not taken back by the next one, which
// goes by the conversation once the first is done. Nor does what comes from the
// home page stop anything.
func TestWhatGoesByItsOwnTierIsNotCutShort(t *testing.T) {
	w := newTierDesk(t)
	id, title := w.conversation(domain.PermAuto)
	w.d.says(decide.Say, title, 0.95)
	w.home(lostWords, domain.PermBypass)
	first := w.next()
	wantTurn(t, first, lostWords, domain.PermBypass)
	tell(t, w.h, id, "再加一节交接", nil)
	w.home("先列个清单", domain.PermDefault)
	wantWaiting(t, w.h, id, "held", "等它做完就发", "再加一节交接", "先列个清单")
	if n := w.mac.count(protocol.MethodInterruptTurn); n != 0 {
		t.Fatal("the turn was stopped")
	}
	w.mac.done(first)
	second := w.next()
	wantTurn(t, second, "再加一节交接", domain.PermAuto)
	w.mac.done(second)
	wantTurn(t, w.next(), "先列个清单", domain.PermDefault)
	wantTier(t, w.h, id, "auto")
	// But what he picks in the conversation does take it back.
	w = newTierDesk(t)
	id, title = w.conversation(domain.PermAuto)
	w.d.says(decide.Say, title, 0.95)
	w.home(lostWords, domain.PermBypass)
	first = w.next()
	tell(t, w.h, id, "再加一节交接", map[string]any{"permission_mode": "auto"})
	w.mac.stopped(1)
	w.mac.killed(first)
	wantTurn(t, w.next(), "再加一节交接", domain.PermAuto)
}

// Said once before he allowed less, words come back. They were not stopped.
func TestWordsBehindANarrowedTurnSayWhy(t *testing.T) {
	w := newTierDesk(t)
	id, _ := w.conversation(domain.PermAuto)
	cmd := w.runs(id)
	tell(t, w.h, id, lostWords, nil)
	tell(t, w.h, id, "先别自己动手", map[string]any{"permission_mode": "default"})
	w.mac.stopped(1)
	w.mac.killed(cmd)
	wantTurn(t, w.next(), "先别自己动手", domain.PermDefault)
	wantWaiting(t, w.h, id, "unsent", "没有送到：你收窄了权限，上一轮先停下了。", lostWords)
}

// Alex asks him about work it does, and he answers in full access. No step of that
// work may have it, so the answer is a sentence like any other.
func TestAnAnswerInFullAccessIsNoStepOfTheWork(t *testing.T) {
	for _, tier := range []domain.PermissionMode{domain.PermAuto, domain.PermBypass} {
		t.Run(string(tier), func(t *testing.T) {
			w := newTierDesk(t)
			id, _ := w.conversation(domain.PermAuto)
			w.mac.done(w.asksOwner(id))
			w.overdue(id)
			tell(t, w.h, id, lostWords, picks(tier))
			cmd := w.next()
			if step := strings.HasPrefix(cmd.CommandID, "mbx_"); step != (tier == domain.PermAuto) || cmd.PermissionMode != tier {
				t.Fatalf("%s in %s", cmd.CommandID, cmd.PermissionMode)
			}
		})
	}
}

// Alex looked into it by itself in between, reading only. The conversation still
// shows auto, and that is what his answer goes by.
func TestAnAnswerIsNotHeldToWhatAlexOnlyRead(t *testing.T) {
	w := newTierDesk(t)
	id, _ := w.conversation(domain.PermAuto)
	w.mac.done(w.asksOwner(id))
	w.overdue(id)
	last, err := w.h.store.GetLatestSessionByThread(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if err = w.h.store.SetPermission(t.Context(), last.ID, domain.PermPlan); err != nil {
		t.Fatal(err)
	}
	tell(t, w.h, id, lostWords, nil)
	if cmd := w.next(); !strings.Contains(cmd.UserPrompt, lostWords) || cmd.PermissionMode != domain.PermAuto {
		t.Fatalf("%q in %s", cmd.UserPrompt, cmd.PermissionMode)
	}
}

// He picks ask along with his answer to work that is under way in full access,
// which he had given one sentence from the home page.
func TestAnAnswerTakesBackWhatOneSentenceHad(t *testing.T) {
	w := newTierDesk(t)
	id, title := w.conversation(domain.PermAuto)
	w.d.says(decide.Say, title, 0.95)
	w.home("整理日志", domain.PermBypass)
	cmd := w.next()
	wantTurn(t, cmd, "整理日志", domain.PermBypass)
	asks(t, w.h, cmd, map[string]any{"action": "wait", "until": "time", "seconds": 3600, "then": "继续整理日志"})
	w.asksMeanwhile(id)
	tell(t, w.h, id, lostWords, picks(domain.PermDefault))
	w.mac.stopped(1)
	w.mac.killed(cmd)
	wantTurn(t, w.next(), lostWords, domain.PermDefault)
	wantTier(t, w.h, id, "default")
}

// Moved to a wrong place once more, a sentence still has what was picked for it.
func TestATierGoesAlongEveryTimeASentenceIsMoved(t *testing.T) {
	w := newTierDesk(t)
	wrong := w.misplaced(lostWords, domain.PermDefault)
	id, _ := w.conversation(domain.PermAuto)
	w.moved(wrong, id)
	cmd := w.next()
	wantTurn(t, cmd, lostWords, domain.PermDefault)
	w.mac.done(cmd)
	w.moved(routeOf(t, w.h, id, lostWords), "")
	if cmd = w.next(); !strings.HasPrefix(cmd.UserPrompt, lostWords) || cmd.PermissionMode != domain.PermDefault {
		t.Fatalf("%q runs in %s", cmd.UserPrompt, cmd.PermissionMode)
	}
}

// What the owner chose cannot be read, so Alex asks him first.
func TestSettingsThatCannotBeReadAskFirst(t *testing.T) {
	for _, broken := range []string{`{"default_permission":"bypass"`, `{"default_permission":7}`, `[]`} {
		w := newTierDesk(t)
		inSettings(t, w.h, "bypass")
		if err := w.h.store.SetSystemState(t.Context(), runtimeConfigKey, broken); err != nil {
			t.Fatal(err)
		}
		chat(t, w.h, lostWords, map[string]string{"harness": "cc"})
		wantTurn(t, w.next(), lostWords, domain.PermDefault)
		if got := webCall(t, w.h, "GET", "/api/v1/status", nil, nil); !strings.Contains(got.Body.String(), `"default_permission":"default"`) {
			t.Errorf("the page shows something else: %s", got.Body)
		}
	}
	h, _ := ownerDesk(t)
	inSettings(t, h, "bypass")
	if _, err := h.store.Writer().ExecContext(t.Context(), "ALTER TABLE system_state RENAME TO lost"); err != nil {
		t.Fatal(err)
	}
	if tier := h.defaultTier(t.Context()); tier != domain.PermDefault {
		t.Errorf("unreadable, it is %s", tier)
	}
	// Nothing chosen yet is not the same.
	h, _ = ownerDesk(t)
	if tier := h.defaultTier(t.Context()); tier != domain.PermAuto {
		t.Errorf("without a choice it is %s", tier)
	}
}

// Trying again in Feishu does not give more than the sentence had.
func TestTryingAgainKeepsTheTierOfTheSentence(t *testing.T) {
	w := newTierDesk(t)
	id, title := w.conversation(domain.PermAuto)
	w.d.says(decide.Say, title, 0.95)
	w.home(lostWords, domain.PermDefault)
	cmd := w.next()
	w.mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrAPI5xx, "message": "503"}))
	w.h.circuit.ResetNode(w.mac.id)
	w.retry(id)
	wantTurn(t, w.next(), lostWords, domain.PermDefault)
	wantTier(t, w.h, id, "auto")
}

// A Claude that does not come back with a question is no help to somebody who
// counts on being asked, or on what is risky being checked.
func TestAnOldClaudeDoesNotTakeOver(t *testing.T) {
	for _, mode := range []domain.PermissionMode{domain.PermDefault, domain.PermAuto, domain.PermBypass} {
		t.Run(string(mode), func(t *testing.T) {
			h := newTestHub(t)
			mac := newStopDevice(t, h, "mac", runs(domain.HarnessCodex, domain.HarnessCC), func(d *stopDevice, _ *domain.Node) { d.silent = true })
			onlyThese(t, h, domain.HarnessCodex, domain.HarnessCC)
			inSettings(t, h, string(mode))
			res := chat(t, h, lostWords, map[string]string{"harness": "", "tier": "workhorse"})
			first := mac.dispatched(1)
			mac.event(first.SessionID, protocol.EventSessionError, ending(first, map[string]any{"error_class": domain.ErrRateLimit, "message": "429"}))
			if mode == domain.PermBypass { // there is nothing to ask
				if took := mac.dispatched(2); took.Harness != domain.HarnessCC || took.PermissionMode != mode {
					t.Fatalf("%s in %s", took.Harness, took.PermissionMode)
				}
				return
			}
			waitForCondition(t, 3*time.Second, func() bool {
				return strings.Contains(openThread(t, h, res.ThreadID).said(), "它碰到要你批准的步骤不会停下来问")
			}, "the conversation to say why nobody took over")
			mac.noMore(1)
		})
	}
}

// Feishu shows no tier, so it says when a turn does not have the conversation's.
func TestFeishuSaysThatATurnHasItsOwnTier(t *testing.T) {
	h, mac, mock := feishuDesk(t)
	onlyThese(t, h, domain.HarnessCC)
	d := sorted(t, h)
	free := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
	mac.done(mac.dispatched(1))
	tell(t, h, free.ThreadID, "放开做", map[string]any{"permission_mode": "bypass"})
	mac.done(mac.dispatched(2))
	d.says(decide.Say, "整理值班手册", 0.95)
	if res := tellFeishu(t, h, "om_1", lostWords); res.ThreadID != free.ThreadID {
		t.Fatalf("%+v", res)
	}
	wantTurn(t, mac.dispatched(3), lostWords, domain.PermAuto)
	waitForCondition(t, 5*time.Second, func() bool {
		return strings.Contains(mock.under("om_1"), "这一轮按「自动」执行，这条对话仍是「完全放开」。")
	}, "the card to say so")
}

// The line about it stands once, however often the sentence had to be sent, and
// goes when it does not hold any more.
func TestTheLineAboutATierStandsOnce(t *testing.T) {
	w := newTierDesk(t)
	id, title := w.conversation(domain.PermBypass)
	w.d.says(decide.Say, title, 0.95)
	w.home(lostWords, "")
	const auto, ask = "这一轮按「自动」执行，这条对话仍是「完全放开」。", "这一轮按「询问」执行，这条对话仍是「完全放开」。"
	lines := func(want string) {
		t.Helper()
		said := openThread(t, w.h, id).said()
		if n := strings.Count(said, "这一轮按「"); n != 1 || !strings.HasSuffix(said, "system: "+want) {
			t.Errorf("%d lines, want %q at the end:\n%s", n, want, said)
		}
	}
	first := w.next()
	lines(auto)
	w.busy(first)
	second := w.next()
	lines(auto)
	turnedAway(t.Context(), w.h, second.CommandID, &protocol.WireError{Code: protocol.CodeBusy, Message: "busy"})
	inSettings(t, w.h, "default")
	flushAll(t, w.h)
	wantTurn(t, w.next(), lostWords, domain.PermDefault)
	lines(ask)
}

// Nobody can put these turns together again, so they are changed as they wait, or
// they do not begin. A step of a mission is one of them.
func TestAStepThatWaitsBeginsWithLess(t *testing.T) {
	for name, kind := range map[string]domain.HarnessKind{"by somebody who asks": domain.HarnessCC, "by somebody who would not": domain.HarnessAgy} {
		t.Run(name, func(t *testing.T) {
			w := newTierDesk(t)
			inSettings(t, w.h, "bypass")
			other, _ := w.conversation(domain.PermAuto)
			w.h.slots.SetCaps(map[domain.NodeID]int{w.mac.id: 1})
			busy := w.runs(other)
			ag, _, err := w.h.EnsureDefaults(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			m, _, err := w.h.store.CreateMission(t.Context(), domain.Mission{Title: "整理", AgentID: ag.ID}, "整理值班手册", nil, nil, "owner")
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := w.h.store.EnqueueMissionMailbox(t.Context(), m.ID, store.MissionMailboxItem{Instruction: lostWords, Harness: string(kind), NodeName: "mac"}); err != nil {
				t.Fatal(err)
			}
			_, res, err := w.h.DispatchNextMissionItem(t.Context(), m.ID)
			if err != nil || !res.Queued {
				t.Fatalf("%+v %v", res, err)
			}
			inSettings(t, w.h, "default")
			w.mac.done(busy)
			if kind == domain.HarnessCC {
				if cmd := w.next(); !strings.Contains(cmd.UserPrompt, lostWords) || cmd.PermissionMode != domain.PermDefault {
					t.Fatalf("%q in %s", cmd.UserPrompt, cmd.PermissionMode)
				}
				if sess, err := w.h.store.GetSession(t.Context(), res.SessionID); err != nil || sess.PermissionMode != domain.PermDefault {
					t.Errorf("the page has it in %s", sess.PermissionMode)
				}
				return
			}
			waitForCondition(t, 3*time.Second, func() bool {
				items, _ := w.h.store.ListMissionMailbox(t.Context(), m.ID)
				return len(items) > 0 && items[0].Status == "failed" && strings.Contains(items[0].Error, "Antigravity 动手之前不会问你")
			}, "the step to say why")
			w.mac.noMore(w.seen)
		})
	}
}

// Nor can a turn from before a restart, and its program would go on where it was,
// in full access. The Hub still knows that this sentence was not said in the
// conversation, so that the settings hold for it.
func TestWhatWaitedForRoomDuringARestartDoesNotBeginWithMore(t *testing.T) {
	w := newTierDesk(t)
	inSettings(t, w.h, "bypass")
	id, title := w.conversation(domain.PermBypass)
	other, _ := w.conversation(domain.PermAuto)
	w.h.slots.SetCaps(map[domain.NodeID]int{w.mac.id: 1})
	busy := w.runs(other)
	w.d.says(decide.Say, title, 0.9)
	if res := w.home(lostWords, noChoice); !res.Queued || res.ThreadID != id {
		t.Fatalf("%+v", res)
	}
	inSettings(t, w.h, "default")
	w.h = rebootHub(t, w.h, w.mac, busy.SessionID)
	w.mac.done(busy)
	waitForCondition(t, 3*time.Second, func() bool {
		return strings.Contains(openThread(t, w.h, id).said(), "你收窄了权限，这一轮没有开始。还要它做，就再说一次。")
	}, "the conversation to say why")
	w.mac.noMore(w.seen)
	wantTier(t, w.h, id, "bypass")
}
