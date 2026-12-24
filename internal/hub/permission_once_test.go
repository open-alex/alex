package hub

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// says checks that a conversation tells once, and last, what a turn has for itself.
func (w *tierDesk) says(id domain.ThreadID, turn, has domain.PermissionMode) {
	w.Helper()
	line := fmt.Sprintf("system: 这一轮按「%s」执行，这条对话仍是「%s」。", tierName(turn), tierName(has))
	if said := openThread(w.T, w.h, id).said(); strings.Count(said, line) != 1 {
		w.Errorf("want once %q:\n%s", line, said)
	}
}

// takenOver has the program of a turn reach its limit. Another one goes on in the same tier.
func (w *tierDesk) takenOver(cmd protocol.DispatchCommandParams) {
	w.Helper()
	w.mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrRateLimit, "message": "429"}))
	took := w.next()
	if took.Harness == cmd.Harness || took.PermissionMode != cmd.PermissionMode {
		w.Fatalf("%s in %s", took.Harness, took.PermissionMode)
	}
	w.mac.done(took)
}

// Full access for the sentence that begins a conversation is for that sentence.
// The conversation goes on with what the settings have. Ask is remembered.
func TestFullAccessForANewConversationIsForOneSentence(t *testing.T) {
	const first, second = "把旧的都删了", "再加一节交接"
	begins := func(w *tierDesk, tier domain.PermissionMode) protocol.DispatchCommandParams {
		w.d.says(decide.New, "", 0.95)
		w.home(first, tier)
		cmd := w.begun()
		wantTurn(w.T, cmd, first, tier)
		return cmd
	}
	for name, run := range map[string]func(w *tierDesk, settings domain.PermissionMode){
		"then it is over": func(w *tierDesk, settings domain.PermissionMode) {
			cmd := begins(w, domain.PermBypass)
			w.mac.done(cmd)
			tell(w.T, w.h, cmd.ThreadID, second, nil)
			wantTurn(w.T, w.next(), second, settings)
			w.says(cmd.ThreadID, domain.PermBypass, settings)
		},
		"more is said while it runs": func(w *tierDesk, settings domain.PermissionMode) {
			cmd := begins(w, domain.PermBypass)
			wantTier(w.T, w.h, cmd.ThreadID, string(settings)) // so the next one has less, and that is no reason to stop it
			tell(w.T, w.h, cmd.ThreadID, second, nil)
			w.quiet()
			if n := w.mac.count(protocol.MethodInterruptTurn); n != 0 {
				w.Fatal("the turn in full access was stopped")
			}
			w.mac.done(cmd)
			wantTurn(w.T, w.next(), second, settings)
		},
		"he takes it back while it runs": func(w *tierDesk, _ domain.PermissionMode) {
			cmd := begins(w, domain.PermBypass)
			tell(w.T, w.h, cmd.ThreadID, second, picks(domain.PermDefault))
			w.mac.stopped(1)
			w.mac.killed(cmd)
			wantTurn(w.T, w.next(), second, domain.PermDefault)
			wantTier(w.T, w.h, cmd.ThreadID, "default")
		},
		"the device was too busy at first": func(w *tierDesk, settings domain.PermissionMode) {
			w.d.says(decide.New, "", 0.95)
			w.home(first, domain.PermBypass)
			w.busy(w.next())
			cmd := w.next()
			wantTurn(w.T, cmd, first, domain.PermBypass)
			w.says(cmd.ThreadID, domain.PermBypass, settings)
			w.mac.done(cmd)
			wantTurn(w.T, w.runs(cmd.ThreadID), "先核对名单", settings)
		},
		"it is sent again under its number": func(w *tierDesk, settings domain.PermissionMode) {
			number := map[string]string{"harness": "", "tier": "workhorse", "permission_mode": "bypass", "external_msg_id": "web_first"}
			id := chat(w.T, w.h, first, number).ThreadID
			cmd := w.begun()
			if again := chat(w.T, w.h, first, number); again.ThreadID != id {
				w.Errorf("begun twice: %+v", again)
			}
			w.quiet()
			w.mac.done(cmd)
			wantTurn(w.T, w.runs(id), "先核对名单", settings)
		},
		"it never went out, and is sent again under its number": func(w *tierDesk, settings domain.PermissionMode) {
			number := map[string]any{"prompt": first, "tier": "workhorse", "permission_mode": "bypass", "external_msg_id": "web_first"}
			breakSessions(w.T, w.h, true)
			if got := webCall(w.T, w.h, "POST", "/api/v1/chat/send", number, nil); got.Code < 400 {
				w.Fatalf("wrong fixture: %s", got.Body)
			}
			breakSessions(w.T, w.h, false)
			if got := webCall(w.T, w.h, "POST", "/api/v1/chat/send", number, nil); got.Code != 200 {
				w.Fatalf("%d %s", got.Code, got.Body)
			}
			cmd := w.next()
			wantTurn(w.T, cmd, first, domain.PermBypass)
			wantTier(w.T, w.h, cmd.ThreadID, string(settings))
			w.mac.done(cmd)
			wantTurn(w.T, w.runs(cmd.ThreadID), "先核对名单", settings)
		},
		// The sentence is the same, so whoever takes it over may do as much.
		"somebody takes over": func(w *tierDesk, settings domain.PermissionMode) {
			cmd := begins(w, domain.PermBypass)
			w.takenOver(cmd)
			wantTier(w.T, w.h, cmd.ThreadID, string(settings))
			wantTurn(w.T, w.runs(cmd.ThreadID), "先核对名单", settings)
		},
		// It goes on in a new session then, but with the same people.
		"somebody takes over the next one": func(w *tierDesk, settings domain.PermissionMode) {
			cmd := begins(w, domain.PermBypass)
			w.mac.done(cmd)
			w.takenOver(w.runs(cmd.ThreadID))
		},
		"he picks it there as well": func(w *tierDesk, _ domain.PermissionMode) {
			cmd := begins(w, domain.PermBypass)
			w.mac.done(cmd)
			tell(w.T, w.h, cmd.ThreadID, second, picks(domain.PermBypass))
			w.mac.done(w.next())
			wantTurn(w.T, w.runs(cmd.ThreadID), "先核对名单", domain.PermBypass)
			wantTier(w.T, w.h, cmd.ThreadID, "bypass")
		},
		"a conversation that begins with ask": func(w *tierDesk, _ domain.PermissionMode) {
			cmd := begins(w, domain.PermDefault)
			w.mac.done(cmd)
			inSettings(w.T, w.h, "auto")
			wantTurn(w.T, w.runs(cmd.ThreadID), "先核对名单", domain.PermDefault)
		},
	} {
		for _, settings := range []domain.PermissionMode{domain.PermDefault, domain.PermAuto} {
			t.Run(name+", settings "+string(settings), func(t *testing.T) {
				t.Parallel()
				w := newTierDesk(t)
				w.mac.can(domain.HarnessFake, "asks", true)
				inSettings(t, w.h, string(settings))
				run(w, settings)
				if n := threadCount(t, w.h); n != 1 {
					t.Errorf("%d conversations", n)
				}
			})
		}
	}
}

// can has the device say what one of its programs does there.
func (d *stopDevice) can(kind domain.HarnessKind, what string, value any) {
	d.t.Helper()
	n, err := d.h.store.GetNode(d.t.Context(), d.id)
	if err != nil {
		d.t.Fatal(err)
	}
	for i, on := range n.Harnesses {
		if on.Harness == kind {
			caps := map[string]any{what: value}
			for k, v := range on.Capabilities {
				if k != what {
					caps[k] = v
				}
			}
			n.Harnesses[i].Capabilities = caps
		}
	}
	if err = d.h.store.UpsertNode(d.t.Context(), n); err != nil {
		d.t.Fatal(err)
	}
}

// A device that is limited to certain directories turns full access down. So it
// goes to another one that can do it, and with none it says so before it begins.
func TestFullAccessPassesOverALimitedDevice(t *testing.T) {
	const words, refused = "整理值班手册", "限定的 限定了目录，不能用「完全放开」。换一台设备，或者改用「询问」或「自动」"
	sends := map[string]func(t *testing.T, h *Hub, tier string) (int, string){
		"the home page": func(t *testing.T, h *Hub, tier string) (int, string) {
			w := webCall(t, h, "POST", "/api/v1/intake/send", map[string]any{"prompt": words, "tier": "workhorse", "permission_mode": tier}, nil)
			return w.Code, w.Body.String()
		},
		"a named executor": func(t *testing.T, h *Hub, tier string) (int, string) {
			w := webCall(t, h, "POST", "/api/v1/chat/send", map[string]any{"prompt": words, "harness": "cc", "permission_mode": tier}, nil)
			return w.Code, w.Body.String()
		},
		"the executor from the settings": func(t *testing.T, h *Hub, tier string) (int, string) {
			if w := webCall(t, h, "PATCH", "/api/v1/config", map[string]any{"default_harness": "cc"}, nil); w.Code != 200 {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			w := webCall(t, h, "POST", "/api/v1/chat/send", map[string]any{"prompt": words, "permission_mode": tier}, nil)
			return w.Code, w.Body.String()
		},
		"nothing named": func(t *testing.T, h *Hub, tier string) (int, string) {
			w := webCall(t, h, "POST", "/api/v1/chat/send", map[string]any{"prompt": words, "permission_mode": tier}, nil)
			return w.Code, w.Body.String()
		},
	}
	for name, send := range sends {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newTestHub(t)
			h.nodes.DisconnectNode("nod_test")
			onlyThese(t, h, domain.HarnessCC)
			// The one that sorts first is limited, so that nothing but the tier speaks for the other.
			kept := newStopDevice(t, h, "a", runs(domain.HarnessCC), func(_ *stopDevice, n *domain.Node) { n.Name = "限定的" })
			kept.can(domain.HarnessCC, "edits", "/work")
			if code, body := send(t, h, "bypass"); code == 200 || !strings.Contains(body, refused) {
				t.Fatalf("%d %s, want %s", code, body, refused)
			}
			if n := threadCount(t, h); n != 0 {
				t.Errorf("%d conversations for nothing", n)
			}
			if code, body := send(t, h, "auto"); code != 200 {
				t.Fatalf("%d %s", code, body)
			}
			kept.done(kept.dispatched(1))
			free := newStopDevice(t, h, "b", runs(domain.HarnessCC))
			for i := range 2 {
				if code, body := send(t, h, "bypass"); code != 200 {
					t.Fatalf("%d %s", code, body)
				}
				if cmd := free.dispatched(i + 1); cmd.PermissionMode != domain.PermBypass {
					t.Fatalf("in %s", cmd.PermissionMode)
				}
			}
			kept.noMore(1)
		})
	}
}

// The same for ask, where the executor he wants asks on one device and not on the other.
func TestANamedExecutorGoesWhereItAsks(t *testing.T) {
	for _, from := range []string{"named", "from the settings"} {
		t.Run(from, func(t *testing.T) {
			h := newTestHub(t)
			h.nodes.DisconnectNode("nod_test")
			old := newStopDevice(t, h, "a", runs(domain.HarnessCodex, domain.HarnessCC), func(d *stopDevice, _ *domain.Node) { d.old = true }) // but Claude would ask there
			asks := newStopDevice(t, h, "b", runs(domain.HarnessCodex))
			more := map[string]string{"harness": "codex", "permission_mode": "default"}
			if from != "named" {
				if w := webCall(t, h, "PATCH", "/api/v1/config", map[string]any{"default_harness": "codex"}, nil); w.Code != 200 {
					t.Fatalf("%d %s", w.Code, w.Body)
				}
				more["harness"] = ""
			}
			chat(t, h, "整理值班手册", more)
			if cmd := asks.dispatched(1); cmd.Harness != domain.HarnessCodex || cmd.PermissionMode != domain.PermDefault {
				t.Fatalf("%s in %s", cmd.Harness, cmd.PermissionMode)
			}
			old.noMore(0)
		})
	}
}

// Nor does somebody on such a device take over a turn in full access.
func TestALimitedDeviceDoesNotTakeOverInFullAccess(t *testing.T) {
	for _, tier := range []domain.PermissionMode{domain.PermBypass, domain.PermAuto} {
		t.Run(string(tier), func(t *testing.T) {
			h := newTestHub(t)
			h.nodes.DisconnectNode("nod_test")
			onlyThese(t, h, domain.HarnessCodex, domain.HarnessCC)
			mac := newStopDevice(t, h, "mac", runs(domain.HarnessCodex))
			kept := newStopDevice(t, h, "kept", runs(domain.HarnessCC))
			kept.can(domain.HarnessCC, "edits", "/work")
			kept.can(domain.HarnessCC, "asks", true)
			res := chat(t, h, lostWords, map[string]string{"harness": "", "tier": "workhorse", "permission_mode": string(tier)})
			first := mac.dispatched(1)
			mac.event(first.SessionID, protocol.EventSessionError, ending(first, map[string]any{"error_class": domain.ErrRateLimit, "message": "429"}))
			if tier != domain.PermBypass {
				if took := kept.dispatched(1); took.PermissionMode != tier {
					t.Fatalf("in %s", took.PermissionMode)
				}
				return
			}
			waitForCondition(t, 3*time.Second, func() bool {
				return strings.Contains(openThread(t, h, res.ThreadID).said(), "能接手的只有 Claude Code，kept 限定了目录，不能用「完全放开」")
			}, "the conversation to say why nobody took over")
			kept.noMore(0)
		})
	}
}

// A sentence waited for room, and by then Alex cannot tell any more when it was
// said or what is allowed. It gets no more than there is now.
func TestWhatCannotBeLookedUpBeginsWithLess(t *testing.T) {
	const words = "把旧的都删了"
	for name, tc := range map[string]struct {
		spoil func(w *tierDesk, id domain.ThreadID)
		want  []domain.PermissionMode // empty if it does not begin
	}{
		"a lot was said since": {func(w *tierDesk, id domain.ThreadID) {
			th := mustThread(w.T, w.h, id)
			for i := range 45 {
				if _, err := w.h.store.AppendMessage(w.Context(), domain.Message{ChatID: th.ChatID, ThreadID: id, SenderType: "system", SenderID: "hub", Direction: "internal", Content: fmt.Sprintf("第 %d 条", i)}); err != nil {
					w.Fatal(err)
				}
			}
		}, []domain.PermissionMode{domain.PermDefault}},
		"the sentence is gone": {func(w *tierDesk, _ domain.ThreadID) {
			w.change("PRAGMA foreign_keys=OFF")
			w.change("DELETE FROM messages WHERE content=?", words)
		}, []domain.PermissionMode{domain.PermDefault, ""}},
		"what runs there cannot be read": {func(w *tierDesk, _ domain.ThreadID) {
			w.change("UPDATE instructions SET item=json_set(item,'$.last_answer','?') WHERE delivery='queued'")
		}, []domain.PermissionMode{domain.PermDefault, ""}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newTierDesk(t)
			id, title := w.conversation(domain.PermBypass)
			other, _ := w.conversation(domain.PermAuto)
			w.h.slots.SetCaps(map[domain.NodeID]int{w.mac.id: 1})
			busy := w.runs(other)
			w.d.says(decide.Say, title, 0.9)
			if res := w.home(words, domain.PermBypass); !res.Queued || res.ThreadID != id {
				t.Fatalf("%+v", res)
			}
			inSettings(t, w.h, "default")
			tc.spoil(w, id)
			w.mac.done(busy)
			if tc.want[len(tc.want)-1] != "" {
				wantTurn(t, w.next(), words, tc.want[0])
				return
			}
			time.Sleep(300 * time.Millisecond)
			for n := w.seen + 1; n <= w.mac.count(protocol.MethodDispatchCommand); n++ {
				if cmd := w.mac.dispatched(n); cmd.PermissionMode != tc.want[0] {
					t.Errorf("%q runs in %s", cmd.UserPrompt, cmd.PermissionMode)
				}
			}
		})
	}
}

// Before 2026-12-24 the owner could set a conversation to reading only, also one
// from Feishu. It stays that until he picks something else. What Alex only looked
// up there by itself does not make it one.
func TestAReadOnlyFeishuChatStaysOne(t *testing.T) {
	for name, tc := range map[string]struct {
		before func(w *tierDesk, id domain.ThreadID)
		want   domain.PermissionMode
	}{
		"he set it": {func(w *tierDesk, id domain.ThreadID) {
			w.change("UPDATE sessions SET permission_mode='plan' WHERE thread_id=?", id)
		}, domain.PermPlan},
		"he set it, and Alex reminded him since": {func(w *tierDesk, id domain.ThreadID) {
			w.reminded(id, func() { w.change("UPDATE sessions SET permission_mode='plan' WHERE thread_id=?", id) })
		}, domain.PermPlan},
		"Alex reminded him": {func(w *tierDesk, id domain.ThreadID) { w.reminded(id, func() {}) }, domain.PermAuto},
		"Alex reminded him in a session of its own, as it was before": {func(w *tierDesk, id domain.ThreadID) {
			w.reminded(id, func() {})
			said, err := w.h.store.GetLatestSessionByThread(w.Context(), id)
			look := said
			look.ID = ""
			if err == nil {
				look, err = w.h.store.CreateSession(w.Context(), look)
			}
			if err != nil {
				w.Fatal(err)
			}
			w.change("UPDATE instructions SET item=json_set(item,'$.session_id',?) WHERE source='mission'", look.ID)
			w.change("UPDATE sessions SET permission_mode='auto' WHERE id=?", said.ID)
			w.change("DELETE FROM system_state WHERE key LIKE ?", leftKey("%"))
		}, domain.PermAuto},
	} {
		t.Run(name, func(t *testing.T) {
			w := newTierDesk(t)
			id := sayInFeishu(t, w.h, "", "整理值班手册").ThreadID
			w.mac.done(w.next())
			tc.before(w, id)
			w.change("DELETE FROM system_state WHERE key=?", tierKey(id)) // from before it was kept
			wantTier(t, w.h, id, string(tc.want))
			for _, says := range []func(){
				func() {
					w.d.says(decide.Say, "整理值班手册", 0.95)
					sayInFeishu(t, w.h, id, "再加一节交接")
				},
				func() { tell(t, w.h, id, "再看看", nil) },
			} {
				says()
				cmd := w.next()
				if cmd.ThreadID != id || cmd.PermissionMode != tc.want {
					t.Fatalf("%q in %s", cmd.UserPrompt, cmd.PermissionMode)
				}
				w.mac.done(cmd)
			}
			tell(t, w.h, id, "可以改了", picks(domain.PermAuto))
			w.mac.done(w.next())
			wantTier(t, w.h, id, "auto")
		})
	}
}

// reminded has Alex tell the owner something in a turn that only reads.
func (w *tierDesk) reminded(id domain.ThreadID, before func()) {
	w.Helper()
	cmd := w.runs(id)
	asks(w.T, w.h, cmd, map[string]any{"action": "wait", "until": "time", "seconds": 60, "then": "喝水", "answer_only": true})
	w.mac.done(cmd)
	before()
	wake := w.wakes()
	if wake.PermissionMode != domain.PermPlan {
		w.Fatalf("reminded in %s", wake.PermissionMode)
	}
	w.mac.done(wake)
	if last, err := w.h.store.GetLatestSessionByThread(w.Context(), id); err != nil || last.PermissionMode != domain.PermPlan {
		w.Fatalf("wrong fixture: %s %v", last.PermissionMode, err)
	}
}
