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

// The owner makes a choice for this conversation only, including on its first turn.
func TestAConversationKeepsWhatItBeginsWith(t *testing.T) {
	const first, second = "把旧的都删了", "再加一节交接"
	begins := func(w *tierDesk, tier domain.PermissionMode) protocol.DispatchCommandParams {
		before := w.h.defaultTier(w.Context())
		w.d.says(decide.New, "", 0.95)
		w.home(first, tier)
		if got := w.h.defaultTier(w.Context()); got != before {
			w.Fatalf("selecting a conversation changed the default: %s", got)
		}
		cmd := w.begun()
		wantTurn(w.T, cmd, first, tier)
		return cmd
	}
	for name, run := range map[string]func(w *tierDesk){
		"then it is over": func(w *tierDesk) {
			cmd := begins(w, domain.PermBypass)
			w.mac.done(cmd)
			tell(w.T, w.h, cmd.ThreadID, second, nil)
			wantTurn(w.T, w.next(), second, domain.PermBypass)
			wantTier(w.T, w.h, cmd.ThreadID, "bypass")
		},
		"more is said while it runs": func(w *tierDesk) {
			cmd := begins(w, domain.PermBypass)
			wantTier(w.T, w.h, cmd.ThreadID, "bypass")
			tell(w.T, w.h, cmd.ThreadID, second, nil)
			w.quiet()
			if n := w.mac.count(protocol.MethodInterruptTurn); n != 0 {
				w.Fatal("the turn in full access was stopped")
			}
			w.mac.done(cmd)
			wantTurn(w.T, w.next(), second, domain.PermBypass)
		},
		"he takes it back while it runs": func(w *tierDesk) {
			cmd := begins(w, domain.PermBypass)
			tell(w.T, w.h, cmd.ThreadID, second, picks(domain.PermDefault))
			w.mac.stopped(1)
			w.mac.killed(cmd)
			wantTurn(w.T, w.next(), second, domain.PermDefault)
			wantTier(w.T, w.h, cmd.ThreadID, "default")
		},
		"the device was too busy at first": func(w *tierDesk) {
			w.d.says(decide.New, "", 0.95)
			w.home(first, domain.PermBypass)
			w.busy(w.next())
			cmd := w.next()
			wantTurn(w.T, cmd, first, domain.PermBypass)
			wantTier(w.T, w.h, cmd.ThreadID, "bypass")
			w.mac.done(cmd)
			wantTurn(w.T, w.runs(cmd.ThreadID), "先核对名单", domain.PermBypass)
		},
		"it is sent again under its number": func(w *tierDesk) {
			number := map[string]string{"harness": "", "tier": "workhorse", "permission_mode": "bypass", "external_msg_id": "web_first"}
			id := chat(w.T, w.h, first, number).ThreadID
			cmd := w.begun()
			if again := chat(w.T, w.h, first, number); again.ThreadID != id {
				w.Errorf("begun twice: %+v", again)
			}
			w.quiet()
			w.mac.done(cmd)
			wantTurn(w.T, w.runs(id), "先核对名单", domain.PermBypass)
		},
		"it never went out, and is sent again under its number": func(w *tierDesk) {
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
			wantTier(w.T, w.h, cmd.ThreadID, "bypass")
			w.mac.done(cmd)
			wantTurn(w.T, w.runs(cmd.ThreadID), "先核对名单", domain.PermBypass)
		},
		// The sentence is the same, so whoever takes it over may do as much.
		"somebody takes over": func(w *tierDesk) {
			cmd := begins(w, domain.PermBypass)
			w.takenOver(cmd)
			wantTier(w.T, w.h, cmd.ThreadID, "bypass")
			wantTurn(w.T, w.runs(cmd.ThreadID), "先核对名单", domain.PermBypass)
		},
		// It goes on in a new session then, but with the same people.
		"somebody takes over the next one": func(w *tierDesk) {
			cmd := begins(w, domain.PermBypass)
			w.mac.done(cmd)
			w.takenOver(w.runs(cmd.ThreadID))
		},
		"he picks it there as well": func(w *tierDesk) {
			cmd := begins(w, domain.PermBypass)
			w.mac.done(cmd)
			tell(w.T, w.h, cmd.ThreadID, second, picks(domain.PermBypass))
			w.mac.done(w.next())
			wantTurn(w.T, w.runs(cmd.ThreadID), "先核对名单", domain.PermBypass)
			wantTier(w.T, w.h, cmd.ThreadID, "bypass")
		},
		"a conversation that begins with ask": func(w *tierDesk) {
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
				run(w)
				if n := threadCount(t, w.h); n != 1 {
					t.Errorf("%d conversations", n)
				}
			})
		}
	}
}

// A selection on the web is local to one conversation, even before a second turn there.
// A new private chat and an independent schedule still go by the settings.
func TestFullAccessDoesNotChangeOtherEntrances(t *testing.T) {
	for _, entry := range []string{"web", "schedule", "feishu"} {
		t.Run(entry, func(t *testing.T) {
			h, mac := ownerDesk(t)
			inSettings(t, h, "default")
			id := chat(t, h, "核对清单", map[string]string{"permission_mode": "bypass", "harness": "cc"}).ThreadID
			first := mac.dispatched(1)
			wantTurn(t, first, "核对清单", domain.PermBypass)
			mac.done(first)
			settled(t, h, id)
			wantTier(t, h, id, "bypass")
			if h.defaultTier(t.Context()) != domain.PermDefault {
				t.Fatal("the default changed")
			}
			switch entry {
			case "web":
				speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "起草文档"}, viaDomain)
			case "schedule":
				comesDue(t, h, newTask(t, h, nil))
			case "feishu":
				_, err := h.HandleFeishuInbound(t.Context(), FeishuInboundEvent{MessageID: "om_scope", ChatID: "oc_dm", ChatType: "p2p", SenderID: "ou_owner", MsgType: "text", Text: "起草文档", ownerBinding: feishuOwnerBinding(h.GetFeishuConfig(t.Context()))})
				if err != nil {
					t.Fatal(err)
				}
			}
			next := mac.dispatched(2)
			if next.PermissionMode != domain.PermDefault {
				t.Fatalf("%s was given %s", entry, next.PermissionMode)
			}
			mac.done(next)
			wantTier(t, h, id, "bypass")
		})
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
	if d.grant {
		err = d.h.nodes.catalogFrom(d.t.Context(), d.id, d.h.nodes.conn(d.id), n.Harnesses)
	} else {
		err = d.h.store.UpsertNode(d.t.Context(), n)
	}
	if err != nil {
		d.t.Fatal(err)
	}
}

// A device that is limited to certain directories turns full access down, unless the
// owner has said there that it may. So it goes to another one that can do it, and with
// none it says so before it begins.
func TestFullAccessPassesOverALimitedDevice(t *testing.T) {
	const words, refused = "整理值班手册", "限定的 限定了目录，不能用「完全放开」。换一台设备，或者改用「询问」或「自动」"
	sends := map[string]func(t *testing.T, h *Hub, tier string) (int, string){
		"the home page": func(t *testing.T, h *Hub, tier string) (int, string) {
			w := webCall(t, h, "POST", "/api/v1/intake/send", map[string]any{"prompt": words, "tier": "workhorse", "permission_mode": tier, "force_new_session": true}, nil)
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
			kept := newStopDevice(t, h, "a", runs(domain.HarnessCC), func(d *stopDevice, n *domain.Node) { n.Name, d.grant, d.rights = "限定的", true, true })
			kept.can(domain.HarnessCC, "edits", "/work")
			if code, body := send(t, h, "bypass"); code == 200 || !strings.Contains(body, refused) {
				t.Fatalf("explicit full access: %d %s, want %s", code, body, refused)
			}
			if n := threadCount(t, h); n != 0 {
				t.Errorf("%d conversations for nothing", n)
			}
			for i, pick := range []string{"", "auto"} {
				if code, body := send(t, h, pick); code != 200 || strings.Contains(body, directoryNotice) != (pick == "") {
					t.Fatalf("%q: %d %s", pick, code, body)
				}
				got := kept.dispatched(i + 1)
				if got.PermissionMode != domain.PermAuto {
					t.Fatalf("%q ran with %s", pick, got.PermissionMode)
				}
				kept.done(got)
			}
			free := newStopDevice(t, h, "b", runs(domain.HarnessCC))
			for i := range 2 {
				if code, body := send(t, h, "bypass"); code != 200 {
					t.Fatalf("%d %s", code, body)
				}
				if cmd := free.dispatched(i + 1); cmd.PermissionMode != domain.PermBypass {
					t.Fatalf("in %s", cmd.PermissionMode)
				}
			}
			kept.noMore(2)
			// The owner has said on that device that it may.
			free.away()
			kept.can(domain.HarnessCC, "full_access", true)
			if code, body := send(t, h, "bypass"); code != 200 {
				t.Fatalf("%d %s", code, body)
			}
			if cmd := kept.dispatched(3); cmd.PermissionMode != domain.PermBypass || cmd.SkillDigest != "" {
				t.Fatalf("in %s, in a home of its own: %q", cmd.PermissionMode, cmd.SkillDigest)
			}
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

// A limited device can take over a full-access turn only when it explicitly opts in.
func TestALimitedDeviceDoesNotTakeOverInFullAccess(t *testing.T) {
	for _, c := range []struct {
		tier domain.PermissionMode
		may  bool
	}{{domain.PermBypass, false}, {domain.PermBypass, true}, {domain.PermAuto, false}, {"", false}} {
		tier := c.tier
		t.Run(fmt.Sprintf("%s, may %t", tier, c.may), func(t *testing.T) {
			h := newTestHub(t)
			h.nodes.DisconnectNode("nod_test")
			onlyThese(t, h, domain.HarnessCodex, domain.HarnessCC)
			mac := newStopDevice(t, h, "mac", runs(domain.HarnessCodex))
			kept := newStopDevice(t, h, "kept", runs(domain.HarnessCC), func(d *stopDevice, _ *domain.Node) { d.grant, d.rights = true, true })
			kept.can(domain.HarnessCC, "edits", "/work")
			kept.can(domain.HarnessCC, "asks", true)
			kept.can(domain.HarnessCC, "full_access", c.may)
			res := chat(t, h, lostWords, map[string]string{"harness": "", "tier": "workhorse", "permission_mode": string(tier)})
			first := mac.dispatched(1)
			mac.event(first.SessionID, protocol.EventSessionError, ending(first, map[string]any{"error_class": domain.ErrRateLimit, "message": "429"}))
			if tier == "" {
				if took := kept.dispatched(1); first.PermissionMode != domain.PermBypass || took.PermissionMode != domain.PermAuto {
					t.Fatalf("inherited %s, took over in %s", first.PermissionMode, took.PermissionMode)
				}
				wantDirectoryNotice(t, h, res.ThreadID)
				return
			}
			if tier != domain.PermBypass || c.may {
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

func TestOldManagedNodeAndPerExecutorFullAccess(t *testing.T) {
	h := newTestHub(t)
	h.cfg.PrivateWeb = privateTestHub(t).cfg.PrivateWeb
	h.nodes.DisconnectNode("nod_test")
	d := newStopDevice(t, h, "limited", runs(domain.HarnessCC, domain.HarnessCodex, domain.HarnessAgy), func(d *stopDevice, _ *domain.Node) { d.grant, d.rights = true, true })
	send := func(kind, mode, refusal string) {
		t.Helper()
		r := webCall(t, h, "POST", "/api/v1/chat/send", map[string]any{"node": "limited", "harness": kind, "permission_mode": mode, "prompt": "检查清单"}, viaDomain)
		if (r.Code == 200) != (refusal == "") || !strings.Contains(r.Body.String(), refusal) {
			t.Fatalf("%s %s: %d %s", kind, mode, r.Code, r.Body)
		}
	}
	send("cc", "bypass", "限定了目录")
	d.can(domain.HarnessAgy, "full_access", true)
	send("codex", "bypass", "限定了目录")
	send("agy", "auto", "不支持设备要求的目录隔离")
	d.noMore(0)
	send("agy", "bypass", "")
	cmd := d.dispatched(1)
	if cmd.By != protocol.ByOwner || cmd.PermissionMode != domain.PermBypass || cmd.Harness != domain.HarnessAgy {
		t.Fatalf("wrong turn: %+v", cmd)
	}
	d.done(cmd)
	settled(t, h, cmd.ThreadID)
	onlyThese(t, h, domain.HarnessAgy, domain.HarnessCC)
	r := webCall(t, h, "POST", "/api/v1/chat/send", map[string]any{"thread_id": cmd.ThreadID, "node_name": "limited", "harness": "agy", "permission_mode": "auto", "prompt": "接下来按目录限制来检查"}, viaDomain)
	if r.Code != 200 {
		t.Fatalf("back to auto: %d %s", r.Code, r.Body)
	}
	next := d.dispatched(2)
	if next.ThreadID != cmd.ThreadID || next.Harness != domain.HarnessCC || next.PermissionMode != domain.PermAuto || next.SkillDigest == "" {
		t.Fatalf("back to auto with %s in %s, managed: %t", next.Harness, next.PermissionMode, next.SkillDigest != "")
	}
	d.done(next)
}

// A queued turn still needs the device's permission when its slot opens.
// Withdrawing it leaves the following, restricted turn free to run.
func TestQueuedFullAccessRechecksTheGrant(t *testing.T) {
	h := newTestHub(t)
	h.nodes.DisconnectNode("nod_test")
	oneAtATime(t, h)
	d := newStopDevice(t, h, "limited", runs(domain.HarnessCC), func(d *stopDevice, _ *domain.Node) { d.grant, d.rights = true, true })
	d.can(domain.HarnessCC, "full_access", true)
	send := func(words, mode string) SendResult {
		t.Helper()
		return chat(t, h, words, map[string]string{"harness": "cc", "permission_mode": mode})
	}
	send("先看一遍", "auto")
	busy := d.dispatched(1)
	waiting := send("核对其它目录的清单", "bypass")
	later := send("再看这个目录", "auto")
	if !waiting.Queued || !later.Queued {
		t.Fatal("both requests should wait for the device")
	}
	d.can(domain.HarnessCC, "full_access", false)
	d.done(busy)
	next := d.dispatched(2)
	if next.ThreadID != later.ThreadID || next.PermissionMode != domain.PermAuto || next.SkillDigest == "" {
		t.Fatalf("after revocation: %s in %s", next.UserPrompt, next.PermissionMode)
	}
	d.done(next)
	settled(t, h, waiting.ThreadID)
	if got := openThread(t, h, waiting.ThreadID); got.Session.Status != domain.SessionFailed || !strings.Contains(got.said(), "限定了目录") {
		t.Fatalf("withdrawn turn: %s %s", got.Session.Status, got.said())
	}
	d.noMore(2)
}
