package hub

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// atHisHand is all that a sentence of the owner's brings along at knownDesk.
var atHisHand = []string{"回答一律用中文", "核对产物与回复", "本人扩展修订"}

// standsInLine has a device at one turn while he says something in another conversation.
func standsInLine(t *testing.T, tell sayFunc, words string) (h *Hub, mac *stopDevice, busy protocol.DispatchCommandParams, said SendResult) {
	t.Helper()
	h, mac = knownDesk(t)
	h.SetClock(time.Now)
	connects(t, h)
	if err := setDeviceTurns(t.Context(), h, mac.id, 1); err != nil {
		t.Fatal(err)
	}
	chat(t, h, "先跑这个", nil)
	busy = mac.dispatched(1)
	if said = tell(t, h, "", words); !said.Queued {
		t.Fatalf("not in line: %+v", said)
	}
	return h, mac, busy, said
}

// leftWritten is what is written down of turns that have not left yet.
func leftWritten(t *testing.T, h *Hub) (kept string) {
	t.Helper()
	if err := h.store.Reader().QueryRowContext(t.Context(), `SELECT group_concat(item||queue_json) FROM instructions WHERE delivery='queued'`).Scan(&kept); err != nil || !strings.Contains(kept, "input_message_id") {
		t.Fatal(kept, err)
	}
	return kept
}

// Alex starts again, for a new version or with the computer, while what he said stands in
// line at its device. It goes out by itself, once and with all that it would have had. In
// between, nothing is written down of what he told Alex about himself.
func TestWhatStoodInLineGoesOutAfterARestart(t *testing.T) {
	for name, tell := range newEntries {
		t.Run(name, func(t *testing.T) {
			h, mac, busy, said := standsInLine(t, tell, "再写一份说明，先讲巡检")
			ownerEntries[name](t, h, said.ThreadID, "然后列出负责人")
			kept := leftWritten(t, h)
			for _, his := range append([]string{"林舟", "先看蓝鸟"}, atHisHand...) {
				if strings.Contains(kept, his) {
					t.Errorf("%q is written down: %s", his, kept)
				}
			}
			h = rebootHub(t, h, mac, busy.SessionID)
			mac.noMore(1)
			mac.done(busy)
			settled(t, h, busy.ThreadID)
			sendWaiting(t.Context(), h)
			next := mac.dispatched(2)
			if next.ThreadID != said.ThreadID || !strings.HasPrefix(next.UserPrompt, "再写一份说明，先讲巡检") || strings.Contains(next.UserPrompt, "然后列出负责人") {
				t.Fatalf("%q goes out in %s", next.UserPrompt, next.ThreadID)
			}
			has(t, next.PrefixBlock, atHisHand...)
			has(t, next.LedgerBlock, "林舟", "先看蓝鸟")
			if _, refused := calls(t, h, next, "alex_extension_list", map[string]any{}); refused != "" {
				t.Errorf("what he connected: %s", refused)
			}
			mac.done(next)
			last := mac.dispatched(3)
			if last.SessionID != next.SessionID || !strings.HasPrefix(last.UserPrompt, "然后列出负责人") {
				t.Errorf("then %q goes out in %s", last.UserPrompt, last.SessionID)
			}
			mac.done(last)
			settled(t, h, said.ThreadID)
			mac.noMore(3)
			var asked []string
			for _, m := range messagesIn(t, h, said.ThreadID) {
				switch m.SenderType {
				case "user":
					asked = append(asked, m.Content)
				case "system":
					t.Errorf("the page says %q", m.Content)
				}
			}
			if !slices.Equal(asked, []string{"再写一份说明，先讲巡检", "然后列出负责人"}) {
				t.Errorf("the page has %q", asked)
			}
			if off := board(t, h).Interrupted; len(off) != 0 {
				t.Errorf("he is to look into %+v", off)
			}
		})
	}
}

// What it brings along goes by how things stand once it goes out.
func TestWhatStoodInLineGoesByWhatHoldsNow(t *testing.T) {
	h, mac, busy, said := standsInLine(t, newEntries["域名"], "再写一份说明")
	h = rebootHub(t, h, mac, busy.SessionID)
	if w := webCall(t, h, "PUT", "/api/v1/settings/instructions", map[string]any{"revision": 1, "markdown": "先给三条要点", "on": true}, nil); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	mac.done(busy)
	settled(t, h, busy.ThreadID)
	sendWaiting(t.Context(), h)
	next := mac.dispatched(2)
	if next.ThreadID != said.ThreadID || strings.Contains(next.PrefixBlock, "回答一律用中文") {
		t.Errorf("%s is told %q", next.ThreadID, next.PrefixBlock)
	}
	has(t, next.PrefixBlock, "先给三条要点")
}

// A step of a goal that knows him stood in line as well.
func TestAStepThatKnowsHimGoesOutAfterARestart(t *testing.T) {
	h, mac := knownDesk(t)
	h.SetClock(time.Now)
	if err := setDeviceTurns(t.Context(), h, mac.id, 1); err != nil {
		t.Fatal(err)
	}
	talk := sayOnWeb(viaDomain)(t, h, "", "灰度报告你负责到底")
	cmd := mac.dispatched(1)
	goal := asks(t, h, cmd, map[string]any{"action": "goal", "goal": "写完灰度报告"})["mission_id"].(string)
	mac.done(cmd)
	settled(t, h, talk.ThreadID)
	chat(t, h, "先跑这个", nil)
	busy := mac.dispatched(2)
	if w := webCall(t, h, "POST", "/api/v1/missions/"+goal+"/instruct", map[string]string{"instruction": "写第二节", "thread_id": string(talk.ThreadID)}, viaDomain); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	mac.noMore(2)
	h = rebootHub(t, h, mac, busy.SessionID)
	mac.done(busy)
	settled(t, h, busy.ThreadID)
	h.drainPendingMissions(t.Context())
	next := mac.dispatched(3)
	if next.SessionID != cmd.SessionID || next.ResumeRef == "" || next.PrefixBlock != cmd.PrefixBlock || !strings.Contains(next.UserPrompt, "写第二节") {
		t.Errorf("%q goes out in %s, not in %s: %q", next.UserPrompt, next.SessionID, cmd.SessionID, next.PrefixBlock)
	}
	mac.done(next)
	settled(t, h, talk.ThreadID)
	mac.noMore(3)
	if it := missionItem(t, h, domain.MissionID(goal)); it.Status != "done" {
		t.Errorf("the step is %s: %s", it.Status, it.Error)
	}
}

// What the device may have, he has stopped or taken back is not sent once more.
func TestNothingIsDoneTwiceAfterARestart(t *testing.T) {
	for name, tc := range map[string]struct {
		before func(t *testing.T, h *Hub, said SendResult)
		sent   int
	}{
		"停过": {func(t *testing.T, h *Hub, said SendResult) { mustStop(t, h, said.ThreadID, "已停止") }, 1},
		"撤回": {func(t *testing.T, h *Hub, said SendResult) {
			if _, err := h.HandleFeishuRecall(t.Context(), recalledIn(t, h, said.ThreadID)); err != nil {
				t.Fatal(err)
			}
		}, 1},
		"发给设备了，没有回音": {func(t *testing.T, h *Hub, said SendResult) {
			turns, err := h.store.LiveTurns(t.Context(), said.ThreadID)
			if err != nil || len(turns) != 1 {
				t.Fatal(turns, err)
			}
			if err := h.store.ClaimDelivery(t.Context(), turns[0].Item.ID); err != nil {
				t.Fatal(err)
			}
		}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			h, mac, busy, said := standsInLine(t, newEntries["飞书"], "再写一份说明")
			tc.before(t, h, said)
			h = rebootHub(t, h, mac, busy.SessionID)
			mac.done(busy)
			settled(t, h, busy.ThreadID)
			sendWaiting(t.Context(), h)
			mac.noMore(tc.sent)
		})
	}
}

// recalledIn is what Feishu calls the last message that he sent there.
func recalledIn(t *testing.T, h *Hub, tid domain.ThreadID) string {
	t.Helper()
	for _, m := range slices.Backward(messagesIn(t, h, tid)) {
		if m.SenderType == "user" {
			return m.ExternalMsgID
		}
	}
	t.Fatal("nothing was said")
	return ""
}

// cutInHalf has a device restart in the middle of what he asked for.
func cutInHalf(t *testing.T, tell sayFunc, hub bool, meanwhile func(h *Hub)) (h *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams) {
	t.Helper()
	h, mac = knownDesk(t)
	connects(t, h)
	tell(t, h, "", "看一遍巡检日志")
	cmd = mac.dispatched(1)
	has(t, cmd.PrefixBlock, atHisHand...)
	return cutThere(t, h, mac, cmd, hub, meanwhile), mac, cmd
}

func cutThere(t *testing.T, h *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams, hub bool, meanwhile func(h *Hub)) *Hub {
	t.Helper()
	mac.event(cmd.SessionID, protocol.EventSessionStarted, map[string]any{"command_id": cmd.CommandID, "cli_session_ref": "cli-1", "checkpoint_ready": true})
	mac.drop()
	waitForCondition(t, 3*time.Second, func() bool { return !h.nodes.IsOnline(mac.id) }, "the device to leave")
	if meanwhile != nil {
		meanwhile(h)
	}
	if hub {
		return rebootHub(t, h, mac)
	}
	mac.connect()
	return h
}

// The device restarts in the middle of a turn that has his instructions, his skills and what
// he connected. It goes on with them by itself, also if Alex has restarted as well.
func TestHalfDoneGoesOnWithWhatIsHis(t *testing.T) {
	for name, tell := range ownerEntries {
		for _, hub := range []bool{false, true} {
			t.Run(fmt.Sprint(name, hub), func(t *testing.T) {
				h, mac, cmd := cutInHalf(t, tell, hub, nil)
				next := mac.dispatched(2)
				if next.PriorCommandID != cmd.CommandID || next.SessionID != cmd.SessionID || next.ResumeRef != "cli-1" || next.PrefixBlock != cmd.PrefixBlock || next.By != cmd.By {
					t.Fatalf("goes on as %+v", next)
				}
				if _, refused := calls(t, h, next, "alex_extension_list", map[string]any{}); refused != "" {
					t.Errorf("what he connected: %s", refused)
				}
				mac.done(next)
				settled(t, h, cmd.ThreadID)
				mac.noMore(2)
			})
		}
	}
}

// A device with a workspace of its own is handed his skills, and is handed them again.
func TestHalfDoneGoesOnWithTheSkillsOnTheDevice(t *testing.T) {
	h, mac := knownDesk(t)
	mac.drop()
	mac.grant = true
	mac.connect()
	sayOnWeb(viaDomain)(t, h, "", "看一遍巡检日志")
	cmd := mac.dispatched(1)
	if len(cmd.Skills) != 1 {
		t.Fatalf("it has %+v", cmd.Skills)
	}
	cutThere(t, h, mac, cmd, true, nil)
	if next := mac.dispatched(2); next.PriorCommandID != cmd.CommandID || next.PrefixBlock != cmd.PrefixBlock || next.SkillDigest != cmd.SkillDigest || !reflect.DeepEqual(next.Skills, cmd.Skills) {
		t.Errorf("goes on as %+v", next)
	}
}

// What he asks for in Feishu goes on by itself whichever way an earlier version left his
// profile and his instructions: on in both places, on in one of them, or not written at all.
func TestFeishuGoesOnAfterARestart(t *testing.T) {
	for name, was := range map[string]struct{ page, feishu, wrote bool }{"两边都开着": {true, true, true}, "只开了网页": {true, false, true}, "只开了飞书": {false, true, true}, "只接过外部服务": {}} {
		for _, queued := range []bool{true, false} {
			t.Run(fmt.Sprint(name, queued), func(t *testing.T) {
				h, mac, _, _ := ownerPhone(t)
				inSettings(t, h, "auto")
				h.cfg.HomeDir = t.TempDir()
				connects(t, h)
				if was.wrote {
					leftBy(t, h, was.page, was.feishu)
				}
				var next protocol.DispatchCommandParams
				if queued {
					if err := setDeviceTurns(t.Context(), h, mac.id, 1); err != nil {
						t.Fatal(err)
					}
					chat(t, h, "先跑这个", nil)
					busy := mac.dispatched(1)
					if res := tellFeishu(t, h, "om_a", "/new 整理值班手册"); !res.Queued {
						t.Fatalf("not in line: %+v", res)
					}
					h = rebootHub(t, h, mac, busy.SessionID)
					mac.done(busy)
					settled(t, h, busy.ThreadID)
					sendWaiting(t.Context(), h)
					next = mac.dispatched(2)
					has(t, next.UserPrompt, "整理值班手册")
				} else {
					tellFeishu(t, h, "om_a", "整理值班手册")
					cmd := mac.dispatched(1)
					cutThere(t, h, mac, cmd, false, nil)
					if next = mac.dispatched(2); next.PriorCommandID != cmd.CommandID || next.PrefixBlock != cmd.PrefixBlock {
						t.Errorf("goes on as %+v", next)
					}
				}
				if was.wrote {
					has(t, next.PrefixBlock, "回答一律用中文", "规程day-log")
				}
			})
		}
	}
}

// If he has changed any of it since, the turn does not go on with something else than it
// began with. He is told why, and what he says next goes by the new one.
func TestHalfDoneStopsWhereHeChangedSomething(t *testing.T) {
	for name, change := range map[string]struct {
		method, path string
		body         map[string]any
	}{
		"指令":  {"PUT", "/instructions", map[string]any{"revision": 1, "markdown": "先给三条要点", "on": true}},
		"关掉了": {"PUT", "/instructions", map[string]any{"revision": 1, "markdown": "回答一律用中文", "on": false}},
		"技能":  {"POST", "/skills", map[string]any{"name": "day-log", "action": "disable", "revision": 2}},
	} {
		for _, hub := range []bool{false, true} {
			t.Run(fmt.Sprint(name, hub), func(t *testing.T) {
				h, mac, cmd := cutInHalf(t, sayOnWeb(viaDomain), hub, func(h *Hub) {
					if w := webCall(t, h, change.method, "/api/v1/settings"+change.path, change.body, nil); w.Code != 200 {
						t.Fatal(w.Code, w.Body)
					}
				})
				waitForCondition(t, 3*time.Second, func() bool {
					return strings.Contains(openThread(t, h, cmd.ThreadID).said(), "你的全局指令、角色、技能或外部服务和它开始时对不上了，所以没有自动接着做")
				}, "why it does not go on")
				mac.noMore(1)
				if st, err := h.store.GetSession(t.Context(), cmd.SessionID); err != nil || st.Status != domain.SessionOutcomeUnknown {
					t.Errorf("%s %v", st.Status, err)
				}
				sayOnWeb(viaDomain)(t, h, cmd.ThreadID, "接着看")
				if next := mac.dispatched(2); next.PrefixBlock == cmd.PrefixBlock || next.SessionID == cmd.SessionID {
					t.Errorf("goes on in %s: %q", next.SessionID, next.PrefixBlock)
				}
			})
		}
	}
}

// In Feishu that is what its card ends with.
func TestFeishuSaysWhyHalfDoneStops(t *testing.T) {
	h, mac, mock, _ := ownerPhone(t)
	inSettings(t, h, "auto")
	tellFeishu(t, h, "om_a", "看一遍巡检日志")
	cmd := mac.dispatched(1)
	h = cutThere(t, h, mac, cmd, true, func(h *Hub) {
		if w := webCall(t, h, "PUT", "/api/v1/settings/instructions", map[string]any{"revision": 0, "markdown": "先给三条要点", "on": true}, nil); w.Code != 200 {
			t.Fatal(w.Code, w.Body)
		}
	})
	h.StartOutboxWorker(t.Context())
	t.Cleanup(h.StopOutboxWorker)
	waitForCondition(t, 8*time.Second, func() bool {
		return strings.Contains(mock.under("om_a"), "和它开始时对不上了，所以没有自动接着做")
	}, "the card to say so")
	mac.noMore(1)
}

// A turn of an account that is not his any more gets nothing of his once more.
func TestHalfDoneOfAnAccountThatIsNotHisAnyMore(t *testing.T) {
	_, mac, _ := cutInHalf(t, sayInFeishu, false, func(h *Hub) { bindTo(t, h, "ou_new") })
	mac.noMore(1)
}

// A sentence that stood in line over a restart goes out in the tier it would have had
// without one, wherever he said it, whether he picked one, and whatever he narrowed before
// or after.
func TestTierIsTheSameAfterARestart(t *testing.T) {
	const words = "把旧的都删了"
	// Each comparison owns two Hubs, their databases and real loopback
	// connections. Keep the matrix from bursting to every host core while
	// the other race batches and browsers are also active. Smaller test
	// runners keep their own lower parallelism and all 112 combinations.
	admission := make(chan struct{}, 12)
	for _, where := range []string{"new", "placed", "in it"} {
		for _, picked := range []domain.PermissionMode{noChoice, domain.PermBypass, domain.PermAuto, domain.PermDefault} {
			for _, had := range []domain.PermissionMode{domain.PermBypass, domain.PermAuto} {
				for _, narrow := range []string{"no", "settings before", "settings after", "conversation before", "conversation after"} {
					if where == "new" && strings.HasPrefix(narrow, "conv") && had == domain.PermAuto {
						continue
					}
					t.Run(where+"/"+string(picked)+"/had "+string(had)+"/"+narrow, func(t *testing.T) {
						t.Parallel()
						admission <- struct{}{}
						t.Cleanup(func() { <-admission })
						run := func(reboot bool) (string, string) {
							w := newTierDesk(t)
							w.mac.observeAcks = true
							inSettings(t, w.h, string(had))
							id, title := w.conversation(had)
							other, _ := w.conversation(domain.PermAuto)
							if err := setDeviceTurns(t.Context(), w.h, w.mac.id, 1); err != nil {
								t.Fatal(err)
							}
							busy := w.runs(other)
							var tid domain.ThreadID
							defer func() {
								if !t.Failed() {
									return
								}
								last, status, readErr := w.h.store.LastTurn(t.Context(), tid)
								waiters, waitErr := w.h.store.Followups(t.Context(), tid)
								var states []string
								for _, pending := range waiters {
									states = append(states, pending.Status)
								}
								_, scanning := w.h.placing.Load(holding{})
								t.Logf("reboot=%t dispatches=%d expected=%d slots=%+v session=%s delivery=%s pending=%v scanning=%t read=%v/%v",
									reboot, w.mac.count(protocol.MethodDispatchCommand), w.seen, w.h.slots.Status(w.mac.id),
									status, last.State, states, scanning, readErr, waitErr)
							}()
							switch where {
							case "new":
								w.d.says(decide.New, "", 0.95)
								queued := w.home(words, picked)
								tid = queued.ThreadID
								if !queued.Queued || tid == "" || tid == id || tid == other {
									t.Fatalf("new conversation did not enter the queue: queued=%t held=%t route=%s", queued.Queued, queued.Held, queued.RouteAction)
								}
							case "placed":
								w.d.says(decide.Say, title, 0.9)
								tid = w.home(words, picked).ThreadID
							default:
								tell(t, w.h, id, words, picks(picked))
								tid = id
							}
							less := func(when string) {
								switch narrow {
								case "settings " + when:
									inSettings(t, w.h, "default")
								case "conversation " + when:
									if err := noteNarrowed(t.Context(), w.h, tid); err != nil {
										t.Fatal(err)
									}
									if err := w.h.store.SetSystemState(t.Context(), tierKey(tid), "default"); err != nil {
										t.Fatal(err)
									}
								}
							}
							less("before")
							if reboot {
								w.h = rebootHub(t, w.h, w.mac, busy.SessionID)
							}
							if slots := w.h.slots.Status(w.mac.id); slots.SlotCap != 1 || slots.Active != 1 {
								t.Fatalf("the other turn must still occupy the only slot: %+v", slots)
							}
							less("after")
							w.mac.done(busy)
							settled(t, w.h, busy.ThreadID)
							sendWaiting(t.Context(), w.h)
							cmd := w.next()
							if !strings.Contains(cmd.UserPrompt, words) || cmd.ThreadID != tid {
								t.Fatalf("%q in %s", cmd.UserPrompt, cmd.ThreadID)
							}
							shown, _ := shownTier(t, w.h, tid)
							w.mac.done(cmd)
							w.mac.noMore(w.seen)
							return string(cmd.PermissionMode), shown
						}
						a, b := run(false)
						c, d := run(true)
						if a != c || b != d {
							t.Errorf("without: %s, shows %s. With a restart: %s, shows %s", a, b, c, d)
						}
					})
				}
			}
		}
	}
}

// What a program said, or the account that he had before, may use what he has connected as
// little after a restart as before it.
func TestToolsOfOthersAfterARestart(t *testing.T) {
	for name, begin := range map[string]func(t *testing.T, h *Hub){
		"a program": func(t *testing.T, h *Hub) {
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "写一段"}, noOwner)
		},
		"the account he had before": func(t *testing.T, h *Hub) { sayInFeishu(t, h, "", "/new 写一段") },
	} {
		t.Run(name, func(t *testing.T) {
			h, mac := knownDesk(t)
			connects(t, h)
			begin(t, h)
			cmd := mac.dispatched(1)
			mac.event(cmd.SessionID, protocol.EventSessionStarted, map[string]any{"command_id": cmd.CommandID, "cli_session_ref": "cli-1"})
			if name == "the account he had before" {
				bindTo(t, h, "ou_new")
			}
			h = rebootHub(t, h, mac, cmd.SessionID)
			if _, refused := calls(t, h, cmd, "alex_extension_list", map[string]any{}); refused == "" {
				t.Error("it may use what he connected")
			}
		})
	}
}

// On reconnect the Hub rebuilds a queued request, including a fresh check of
// its working directory. The owner can narrow the tier while the device is
// answering. Cover both orders of the answer and the slot becoming free.
func TestNarrowWhileRestoringAQueuedTurn(t *testing.T) {
	for _, tc := range []struct {
		name              string
		placed, slotFirst bool
	}{
		{"new/probe first", false, false}, {"new/slot first", false, true},
		{"placed/probe first", true, false}, {"placed/slot first", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newTierDesk(t)
			ctx := t.Context()
			inSettings(t, w.h, "auto")
			var topic domain.ThreadID
			var title string
			if tc.placed {
				topic, title = w.conversation(domain.PermBypass)
			}
			other, _ := w.conversation(domain.PermAuto)
			if err := setDeviceTurns(ctx, w.h, w.mac.id, 1); err != nil {
				t.Fatal(err)
			}
			busy := w.runs(other)
			const text = "核对两份测试清单"
			body := map[string]string{"prompt": text, "tier": "workhorse", "permission_mode": "bypass", "cwd": "/work/checklists"}
			if tc.placed {
				w.d.says(decide.Say, title, 0.95)
				body["permission_mode"] = "auto"
				delete(body, "cwd")
			} else {
				w.d.says(decide.New, "", 0.95)
			}
			said := speak(t, w.h, "/api/v1/intake/send", body, viaDomain)
			if !said.Queued || tc.placed && said.ThreadID != topic {
				t.Fatalf("not queued: %+v", said)
			}
			w.mac.looksUp = make(chan struct{})
			before := w.mac.count(protocol.MethodNodeWorkdirInfo)
			w.h = rebootHub(t, w.h, w.mac, busy.SessionID)
			var asked protocol.WorkdirInfo
			w.mac.wait(protocol.MethodNodeWorkdirInfo, before+1, &asked)
			inSettings(t, w.h, "default")
			if tc.slotFirst {
				w.mac.done(busy)
				settled(t, w.h, busy.ThreadID)
			}
			close(w.mac.looksUp)
			if !tc.slotFirst {
				waitForCondition(t, 4*time.Second, func() bool { return w.h.slots.Status(w.mac.id).Queued == 1 }, "the restored turn to be queued")
				w.mac.done(busy)
			}
			got := w.next()
			wantTurn(t, got, text, domain.PermDefault)
			wantTier(t, w.h, said.ThreadID, "bypass")
			w.mac.done(got)
			w.mac.noMore(w.seen)
			if said := openThread(t, w.h, said.ThreadID).said(); strings.Count(said, "user: "+text) != 1 {
				t.Fatalf("expected one copy of the queued words: %s", said)
			}
		})
	}
}
