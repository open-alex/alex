package hub

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// hostedAt has Alex look after hostedRepo on a device.
func hostedAt(t *testing.T, h *Hub, node domain.NodeID, also ...store.ProjectFolder) {
	t.Helper()
	id, err := h.store.SaveProject(t.Context(), store.Project{Name: "app", Folders: append(sameRepoAt(hostedRepo, node), also...)})
	if err == nil {
		err = h.store.SetProjectPolicy(t.Context(), id, &store.ProjectPolicy{NodeID: node, Repository: hostedRepo, Check: "regression", CIProbe: "regression", Finish: "commit", Branch: "main", Default: true})
	}
	if err != nil {
		t.Fatal(err)
	}
}

// sameRepoAt says that a path is the same repository on each device. Two
// devices that merely use the same path are not known to have the same files.
func sameRepoAt(path string, nodes ...domain.NodeID) (list []store.ProjectFolder) {
	remote := "https://example.org" + path + ".git"
	for _, id := range nodes {
		list = append(list, store.ProjectFolder{NodeID: id, Path: path, VCS: "git", RepositoryID: "repo_" + path, Remote: remote})
	}
	return list
}

func rests(t *testing.T, h *Hub, tid domain.ThreadID) {
	t.Helper()
	waitForCondition(t, 3*time.Second, func() bool { return h.AtRest(t.Context(), tid) }, "the turn to be over")
}

// begins has the owner say the first sentence of a conversation on mac, and
// answers it there. mini is another device of his.
func begins(t *testing.T, cwd string) (h *Hub, mac, mini *stopDevice, his protocol.DispatchCommandParams) {
	t.Helper()
	h = newTestHub(t)
	addTestCollaborator(t, h)
	mac, mini = newStopDevice(t, h, "mac"), newStopDevice(t, h, "mini")
	hostedAt(t, h, "nod_mac", sameRepoAt(hostedRepo, "nod_mini")...)
	res := chat(t, h, "重写登录页", map[string]string{"node": "mac", "harness": "cc", "cwd": cwd})
	his = mac.dispatched(1)
	mac.ran(his, "写好了")
	rests(t, h, res.ThreadID)
	return h, mac, mini, his
}

// ran is a turn from its first sign of life to its answer.
func (d *stopDevice) ran(cmd protocol.DispatchCommandParams, answer string) {
	d.t.Helper()
	d.event(cmd.SessionID, protocol.EventSessionStarted, ending(cmd, map[string]any{"cli_session_ref": "native-" + string(cmd.SessionID)}))
	d.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": answer}))
	d.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
}

// stillThere is what waits in a conversation, as the page shows it.
func stillThere(t *testing.T, h *Hub, tid domain.ThreadID) map[string]followupView {
	t.Helper()
	out := map[string]followupView{}
	for _, f := range followupsIn(t.Context(), h, tid) {
		out[f.Text] = f
	}
	return out
}

// sentBack has mini go away while mac lacks the program for a sentence that waits,
// so that this comes back to who said it.
func sentBack(t *testing.T, h *Hub, mini *stopDevice, tid domain.ThreadID, text string) {
	t.Helper()
	set := func(status string) {
		if err := h.nodes.setHarnesses(t.Context(), "nod_mac", []domain.NodeHarness{{Harness: domain.HarnessCC, Status: status}}); err != nil {
			t.Fatal(err)
		}
	}
	set("missing")
	mini.drop()
	sendWaiting(t.Context(), h)
	if left := stillThere(t, h, tid)[text]; left.Status != store.FollowupUnsent {
		t.Fatalf("%+v", left)
	}
	set("ready")
}

// The owner's turn runs on a computer that is away. Somebody else names another
// one. That waits for his turn, which is not stopped for it.
func TestOthersDoNotStopHisTurn(t *testing.T) {
	for name, via := range programs {
		for _, cwd := range []string{hostedRepo, "/work/other"} {
			t.Run(name+cwd, func(t *testing.T) {
				h := newTestHub(t)
				addTestCollaborator(t, h)
				mac, mini := newStopDevice(t, h, "mac"), newStopDevice(t, h, "mini")
				hostedAt(t, h, "nod_mac", append(sameRepoAt(hostedRepo, "nod_mini"), sameRepoAt("/work/other", "nod_mac", "nod_mini")...)...)
				res := chat(t, h, "重写登录页", map[string]string{"node": "mac", "harness": "cc", "cwd": cwd})
				his := mac.dispatched(1)
				mac.event(his.SessionID, protocol.EventSessionStarted, map[string]any{"command_id": his.CommandID, "cli_session_ref": "native-his"})
				mac.drop()
				told := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "写到哪了", "thread_id": string(res.ThreadID), "node": "mini"}, via)
				if !told.Held || told.StatusText != "设备 mac 不在线，等它回来再发。" {
					t.Fatalf("held=%v %q", told.Held, told.StatusText)
				}
				if turns, err := h.store.LiveTurns(t.Context(), res.ThreadID); err != nil || len(turns) != 1 || turns[0].Item.StopAt != nil {
					t.Fatalf("%+v %v", turns, err)
				}
				mac.connect(his.SessionID)
				mac.heartbeat(his.SessionID)
				mac.ran(his, "写好了")
				if theirs := mini.dispatched(1); theirs.UserPrompt != "写到哪了" {
					t.Fatalf("%q", theirs.UserPrompt)
				}
				if n := mac.count(protocol.MethodInterruptTurn); n != 0 || !strings.Contains(openThread(t, h, res.ThreadID).said(), "assistant: 写好了") {
					t.Fatalf("stopped %d times\n%s", n, openThread(t, h, res.ThreadID).said())
				}
			})
		}
	}
	t.Run("别人自己那一轮可以丢下", func(t *testing.T) {
		h, mac, mini, his := begins(t, hostedRepo)
		via := programs["协作者"]
		speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "写到哪了", "thread_id": string(his.ThreadID), "node": "mini"}, via)
		first := mini.dispatched(1)
		// Words of theirs that wait do not matter, nor what came back to him.
		speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "那边框呢", "thread_id": string(his.ThreadID)}, via)
		speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "再把边框去掉", "thread_id": string(his.ThreadID)}, viaLocal)
		sentBack(t, h, mini, his.ThreadID, "再把边框去掉")
		if told := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "写到哪了，换一台看", "thread_id": string(his.ThreadID), "node": "mac"}, via); told.Held {
			t.Fatalf("%q", told.StatusText)
		}
		mac.dispatched(2)
		mini.connect(first.SessionID)
		mini.heartbeat(first.SessionID)
		mini.stopped(1)
	})
}

// However it goes with what others asked, the owner's words behind it go out, and
// so do those of his schedules. Their own come back to them.
func TestHisWordsGoOutHoweverTheirsEnds(t *testing.T) {
	ends := map[string]string{
		"没做完": `"error_class":"protocol_error","message":"boom"`,
		"限流":  `"error_class":"quota_exhausted","message":"limit"`,
		"被停了": `"stopped":true,"error_class":"protocol_error","message":"signal: killed"`,
	}
	for name, via := range programs {
		for how, payload := range ends {
			t.Run(name+"/"+how, func(t *testing.T) {
				h, cmds := ownerSite(t)
				addTestCollaborator(t, h)
				_, his := says(t, h, cmds, viaLocal, "好的", map[string]string{"prompt": "登录页用蓝色按钮"})
				tid := string(his.ThreadID)
				speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "按钮在哪个文件", "thread_id": tid}, via)
				theirs := nextDispatch(t, cmds)
				speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "那边框呢", "thread_id": tid, "effort": "low"}, via)
				speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "再把边框去掉", "thread_id": tid}, viaLocal)
				if _, err := h.Send(t.Context(), SendRequest{Channel: "trigger", ThreadID: his.ThreadID, Prompt: "看看流水线", by: speaker{Name: itself}}); err != nil {
					t.Fatal(err)
				}
				if how == "被停了" {
					if w := webCall(t, h, "POST", "/api/v1/threads/"+tid+"/interrupt", nil, viaLocal); w.Code != http.StatusOK {
						t.Fatalf("%d %s", w.Code, w.Body)
					}
				}
				h.handleNodeEvent(t.Context(), protocol.NodeEventParams{SessionID: theirs.SessionID, EventType: protocol.EventSessionError, Payload: json.RawMessage(`{` + payload + `,"command_id":"` + theirs.CommandID + `"}`)})
				cmd := nextDispatch(t, cmds)
				if cmd.SessionID != his.SessionID || cmd.UserPrompt != "再把边框去掉" {
					t.Fatalf("%s, not %s: %q", cmd.SessionID, his.SessionID, cmd.UserPrompt)
				}
				if left := stillThere(t, h, his.ThreadID); left["那边框呢"].Status != store.FollowupUnsent {
					t.Fatalf("%+v", left)
				}
				answers(t, h, cmd, "去掉了")
				if cmd = nextDispatch(t, cmds); cmd.UserPrompt != "看看流水线" {
					t.Fatalf("%q", cmd.UserPrompt)
				}
			})
		}
	}
	t.Run("本人自己那一轮没做完就问他", func(t *testing.T) {
		h, cmds := ownerSite(t)
		speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "登录页用蓝色按钮"}, viaLocal)
		his := nextDispatch(t, cmds)
		speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "再把边框去掉", "thread_id": string(his.ThreadID), "effort": "low"}, viaLocal)
		h.handleNodeEvent(t.Context(), protocol.NodeEventParams{SessionID: his.SessionID, EventType: protocol.EventSessionError, Payload: json.RawMessage(`{` + ends["没做完"] + `,"command_id":"` + his.CommandID + `"}`)})
		if left := stillThere(t, h, his.ThreadID)["再把边框去掉"]; left.Status != store.FollowupUnsent || !strings.Contains(left.Note, "上一轮没有做完") {
			t.Fatalf("%+v", left)
		}
	})
}

// Somebody else has a question answered on another device, and that one goes away.
// The owner goes on in his own session on a device that is there. Their answer
// still comes in, and his session hears of it.
func TestHeGoesPastADeviceThatIsAway(t *testing.T) {
	for name, via := range programs {
		for _, when := range []string{"说的时候已经断了", "排着的时候断了"} {
			t.Run(name+"/"+when, func(t *testing.T) {
				h, mac, mini, his := begins(t, hostedRepo)
				tid := his.ThreadID
				speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "按钮在哪个文件", "thread_id": string(tid), "node": "mini"}, via)
				theirs := mini.dispatched(1)
				speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "那边框呢", "thread_id": string(tid)}, via)
				say := func() SendResult {
					return speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "再把边框去掉", "thread_id": string(tid)}, viaLocal)
				}
				if when == "排着的时候断了" {
					if told := say(); !told.Held || told.StatusText != "等它做完就发" {
						t.Fatalf("held=%v %q", told.Held, told.StatusText)
					}
					mini.drop()
					sendWaiting(t.Context(), h)
				} else {
					mini.drop()
					if told := say(); told.Held || told.SessionID != his.SessionID {
						t.Fatalf("held=%v in %s: %q", told.Held, told.SessionID, told.StatusText)
					}
				}
				cmd := mac.dispatched(2)
				if cmd.SessionID != his.SessionID || cmd.UserPrompt != "再把边框去掉" || !strings.Contains(cmd.LedgerBlock, `{"别人":"按钮在哪个文件"}`) {
					t.Fatalf("%s, not %s: %q\n%s", cmd.SessionID, his.SessionID, cmd.UserPrompt, cmd.LedgerBlock)
				}
				if left := stillThere(t, h, tid); len(left) != 1 || left["那边框呢"].Status != store.FollowupHeld {
					t.Fatalf("%+v", left)
				}
				mini.connect(theirs.SessionID)
				mini.heartbeat(theirs.SessionID)
				mini.ran(theirs, "在 login.css")
				if n := mini.count(protocol.MethodInterruptTurn); n != 0 || !strings.Contains(openThread(t, h, tid).said(), "assistant: 在 login.css") {
					t.Fatalf("stopped %d times\n%s", n, openThread(t, h, tid).said())
				}
				mac.ran(cmd, "去掉了")
				mac.ran(mac.dispatched(3), "也在那里") // what waited
				rests(t, h, tid)
				speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "再发一版", "thread_id": string(tid)}, viaLocal)
				if cmd = mac.dispatched(4); cmd.SessionID != his.SessionID || !strings.Contains(cmd.LedgerBlock, `{"别人":"按钮在哪个文件","助手":"在 login.css"}`) || !strings.Contains(cmd.LedgerBlock, `{"别人":"那边框呢","助手":"也在那里"}`) {
					t.Fatalf("%s\n%s", cmd.SessionID, cmd.LedgerBlock)
				}
			})
		}
	}
}

// The owner goes past theirs, but his own turn does not come about. The conversation
// is still at theirs then: it hears how that ends, and what waits there goes on.
func TestHisTurnPastTheirsDoesNotStart(t *testing.T) {
	fails := map[string]func(t *testing.T, h *Hub, mini *stopDevice, tid domain.ThreadID){
		"没有这个执行器": func(t *testing.T, h *Hub, mini *stopDevice, tid domain.ThreadID) {
			mini.drop()
			if w := webCall(t, h, "POST", "/api/v1/chat/send", map[string]any{"prompt": "再把边框去掉", "thread_id": tid, "harness": "codex"}, viaLocal); w.Code != http.StatusBadRequest {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
		},
		"排着的那句退回来": func(t *testing.T, h *Hub, mini *stopDevice, tid domain.ThreadID) {
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "再把边框去掉", "thread_id": string(tid)}, viaLocal)
			sentBack(t, h, mini, tid, "再把边框去掉")
		},
	}
	for how, fail := range fails {
		t.Run(how, func(t *testing.T) {
			h, mac, mini, his := begins(t, hostedRepo)
			tid := string(his.ThreadID)
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "按钮在哪个文件", "thread_id": tid, "node": "mini"}, noOwner)
			theirs := mini.dispatched(1)
			mini.event(theirs.SessionID, protocol.EventSessionStarted, ending(theirs, map[string]any{"cli_session_ref": "native-theirs"}))
			fail(t, h, mini, his.ThreadID)
			if now := shownIn(t, h, his.ThreadID); now.ID != theirs.SessionID || mustThread(t, h, his.ThreadID).Status != "running" {
				t.Fatalf("the page shows %s, %s", now.ID, mustThread(t, h, his.ThreadID).Status)
			}
			mini.connect(theirs.SessionID)
			mini.heartbeat(theirs.SessionID)
			mini.ran(theirs, "在 login.css")
			rests(t, h, his.ThreadID)
			if th := mustThread(t, h, his.ThreadID); th.Status != "completed" || th.SlotState != domain.SlotReleased {
				t.Fatalf("it is still %q (%s)", th.Status, th.SlotState)
			}
			// The page repeats the device that it shows, which is theirs. That is no choice.
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "再发一版", "thread_id": tid, "node": "mini", "harness": "cc"}, viaLocal)
			if cmd := mac.dispatched(2); cmd.SessionID != his.SessionID || !strings.Contains(cmd.LedgerBlock, `{"别人":"按钮在哪个文件","助手":"在 login.css"}`) {
				t.Fatalf("%s, not %s\n%s", cmd.SessionID, his.SessionID, cmd.LedgerBlock)
			}
		})
	}
	t.Run("等着的事项照样醒", func(t *testing.T) {
		h, mac, mbp := twoDesks(t, hasDirs(hostedRepo))
		res := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "支付改造做完后部署到演练站"}, viaLocal)
		cmd := mac.dispatched(1)
		target := addMission(t, h, "支付改造")
		asks(t, h, cmd, map[string]any{"action": "wait", "until": "mission", "mission_id": target, "then": "部署到演练站"})
		mac.done(cmd)
		rests(t, h, res.ThreadID)
		speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "到哪一步了", "thread_id": string(res.ThreadID), "node": "mbp"}, noOwner)
		theirs := mbp.dispatched(1)
		fails["没有这个执行器"](t, h, mbp, res.ThreadID)
		mbp.connect(theirs.SessionID)
		mbp.heartbeat(theirs.SessionID)
		mbp.ran(theirs, "还没到")
		rests(t, h, res.ThreadID)
		if err := h.store.ChangeMission(t.Context(), target, store.MissionChange{Action: "complete", Checked: &[]int{}, Revision: 1}); err != nil {
			t.Fatal(err)
		}
		for range 2 { // it looks twice
			setTestNow(h, h.now().Add(5*time.Minute))
			h.tickControls(t.Context())
		}
		if next := mac.dispatched(2); next.SessionID != cmd.SessionID || !strings.Contains(next.UserPrompt, "部署到演练站") {
			t.Fatalf("%s, not %s: %q", next.SessionID, cmd.SessionID, next.UserPrompt)
		}
	})
}

// What others ask in his conversation is not handed over when it hits a limit. After
// he went past it, that would run beside his turn, and nothing would wait for his.
func TestWhatHeWentPastIsNotHandedOver(t *testing.T) {
	for _, past := range []bool{true, false} {
		h, mac, mini, his := begins(t, hostedRepo)
		tid := string(his.ThreadID)
		if _, err := h.UpdateModelTier(t.Context(), "workhorse", domain.ModelTier{IsDefault: true, Candidates: []domain.ModelCandidate{{Harness: domain.HarnessCC}, {Harness: domain.HarnessFake}}}); err != nil {
			t.Fatal(err)
		}
		speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "按钮在哪个文件", "thread_id": tid, "node": "mini", "tier": "workhorse"}, noOwner)
		theirs := mini.dispatched(1)
		limit := func() {
			mini.event(theirs.SessionID, protocol.EventSessionError, ending(theirs, map[string]any{"error_class": domain.ErrRateLimit, "message": "limit"}))
		}
		if !past {
			limit()
			rests(t, h, his.ThreadID)
			if said := openThread(t, h, his.ThreadID).said(); !strings.Contains(said, "没有自动换执行器：这句不是本人说的，请稍后再试") {
				t.Fatal(said)
			}
			mac.noMore(1)
			continue
		}
		mini.drop()
		speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "再把边框去掉", "thread_id": tid}, viaLocal)
		cmd := mac.dispatched(2)
		mini.connect(theirs.SessionID)
		mini.heartbeat(theirs.SessionID)
		limit()
		waitForCondition(t, 3*time.Second, func() bool {
			return strings.Contains(openThread(t, h, his.ThreadID).said(), "[error: rate_limit] limit")
		}, "their turn to be over")
		if told := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "再发一版", "thread_id": tid, "effort": "low"}, viaLocal); !told.Held {
			t.Fatalf("%+v", told)
		}
		mac.ran(cmd, "去掉了")
		if next := mac.dispatched(3); next.UserPrompt != "再发一版" {
			t.Fatalf("%q", next.UserPrompt)
		}
	}
}

// Something of the owner's waits in a conversation. Others wait behind it, and do
// not get in before him by dropping a turn of theirs for another device.
func TestOthersDoNotGetInBeforeHim(t *testing.T) {
	for name, via := range programs {
		t.Run(name, func(t *testing.T) {
			h, mac, mini, his := begins(t, hostedRepo)
			tid := string(his.ThreadID)
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "按钮在哪个文件", "thread_id": tid}, via)
			theirs := mac.dispatched(2)
			mac.drop()
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "再把边框去掉", "thread_id": tid}, viaLocal)
			if told := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "换一台看看", "thread_id": tid, "node": "mini"}, via); !told.Held || told.StatusText != "设备 mac 不在线，等它回来再发。" {
				t.Fatalf("held=%v %q", told.Held, told.StatusText)
			}
			mac.connect(theirs.SessionID)
			mac.heartbeat(theirs.SessionID)
			mac.ran(theirs, "在 login.css")
			cmd := mac.dispatched(3)
			if cmd.SessionID != his.SessionID || cmd.UserPrompt != "再把边框去掉" || mini.count(protocol.MethodDispatchCommand) != 0 || mac.count(protocol.MethodInterruptTurn) != 0 {
				t.Fatalf("%s, not %s: %q", cmd.SessionID, his.SessionID, cmd.UserPrompt)
			}
			mac.ran(cmd, "去掉了")
			if next := mini.dispatched(1); next.UserPrompt != "换一台看看" {
				t.Fatalf("%q", next.UserPrompt)
			}
		})
	}
	t.Run("没有本人的话在排，就按先后", func(t *testing.T) {
		h, mac, mini, his := begins(t, hostedRepo)
		say := func(text, node string, via func(*http.Request)) {
			t.Helper()
			if told := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": text, "thread_id": string(his.ThreadID), "node": node}, via); !told.Held {
				t.Fatalf("%q: %+v", text, told)
			}
		}
		speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "再把边框去掉", "thread_id": string(his.ThreadID)}, viaLocal)
		busy := mac.dispatched(2)
		say("写到哪了", "", noOwner)
		say("圆角也去掉", "", viaLocal)
		mac.ran(busy, "去掉了")
		theirs := mac.dispatched(3)
		say("那边框呢", "mini", noOwner)
		mini.drop()
		mac.ran(theirs, "写完了")
		next := mac.dispatched(4)
		if theirs.UserPrompt != "写到哪了" || next.UserPrompt != "圆角也去掉" {
			t.Fatalf("%q, then %q", theirs.UserPrompt, next.UserPrompt)
		}
		mac.ran(next, "去掉了")
		rests(t, h, his.ThreadID)
		say("什么时候好", "mini", noOwner) // their own words wait for the same device
	})
}

// He may name a device while theirs is still out on one that is away: his own
// conversation is at rest. What the page sends along, theirs or his, is no choice.
func TestADeviceHeNamesIsHeardPastTheirs(t *testing.T) {
	h, _, mini, his := begins(t, "")
	newStopDevice(t, h, "mbp")
	speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "按钮在哪个文件", "thread_id": string(his.ThreadID), "node": "mini"}, noOwner)
	mini.dispatched(1)
	mini.drop()
	for node, heard := range map[string]bool{"": true, "mini": true, "mac": true, "mbp": false} {
		req := SendRequest{ThreadID: his.ThreadID, Prompt: "换到 mbp 接着做", NodeName: node, by: speaker{Name: theOwner}}
		if n := len(placesToName(t.Context(), h, req, his.ThreadID).devices); n > 0 != heard {
			t.Errorf("with %q there are %d to name", node, n)
		}
	}
	if n := len(placesToName(t.Context(), h, SendRequest{ThreadID: his.ThreadID, Prompt: "换到 mbp 看", by: speaker{Name: "cli"}}, his.ThreadID).devices); n != 0 {
		t.Errorf("others are at it, and have %d to name", n)
	}
}

// He does wait for his own device, and is told so. The page repeats the one that
// it shows, which is theirs. That is no choice of his.
func TestHeWaitsForHisOwnDevice(t *testing.T) {
	h, mac, mini, his := begins(t, hostedRepo)
	tid := string(his.ThreadID)
	speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "按钮在哪个文件", "thread_id": tid, "node": "mini"}, noOwner)
	mini.dispatched(1)
	mini.drop()
	mac.drop()
	told := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "再把边框去掉", "thread_id": tid, "node": "nod_mini"}, viaLocal)
	if !told.Held || told.StatusText != "设备 mac 不在线，等它回来再发。" {
		t.Fatalf("held=%v %q", told.Held, told.StatusText)
	}
	mac.connect()
	sendWaiting(t.Context(), h)
	if cmd := mac.dispatched(2); cmd.SessionID != his.SessionID || cmd.UserPrompt != "再把边框去掉" {
		t.Fatalf("%s, not %s: %q", cmd.SessionID, his.SessionID, cmd.UserPrompt)
	}
}

// What others asked under the owner's goal is with a device that went away. His
// next step does not wait for that, whoever takes it and wherever it runs.
func TestAGoalGoesPastADeviceThatIsAway(t *testing.T) {
	for name, via := range programs {
		for _, same := range []bool{true, false} {
			t.Run(name+map[bool]string{true: "/同一条对话", false: "/另一条对话"}[same], func(t *testing.T) {
				h := newTestHub(t)
				addTestCollaborator(t, h)
				mac, mini := newStopDevice(t, h, "mac"), newStopDevice(t, h, "mini")
				mid := newGoal(t, h, "登录页上线", viaLocal)
				tellGoal(t, h, mid, map[string]any{"instruction": "把标题改短", "node": "mac", "harness": "cc"}, viaLocal)
				his := mac.dispatched(1)
				mac.ran(his, "改短了")
				rests(t, h, his.ThreadID)
				asks := map[string]any{"instruction": "看看进度", "node": "mini", "harness": "cc"}
				if same {
					asks["thread_id"] = his.ThreadID
				}
				tellGoal(t, h, mid, asks, via)
				theirs := mini.dispatched(1)
				tellGoal(t, h, mid, map[string]any{"instruction": "边框去掉", "thread_id": his.ThreadID}, viaLocal)
				tellGoal(t, h, mid, map[string]any{"instruction": "再看看", "node": "mini", "harness": "cc"}, via)
				h.drainPendingMissions(t.Context())
				if n := mac.count(protocol.MethodDispatchCommand); n != 1 {
					t.Fatalf("mini is at it, and mac got %d", n)
				}
				mini.drop()
				h.drainPendingMissions(t.Context())
				cmd := mac.dispatched(2)
				if cmd.SessionID != his.SessionID || !strings.HasSuffix(cmd.UserPrompt, "边框去掉") {
					t.Fatalf("%s, not %s: %q", cmd.SessionID, his.SessionID, cmd.UserPrompt)
				}
				h.drainPendingMissions(t.Context()) // one of his at a time, and none of theirs
				mac.ran(cmd, "去掉了")
				waitForCondition(t, 3*time.Second, func() bool { return goalNow(t, h, mid).Phase == "review" }, "his step to be over")
				mini.connect(theirs.SessionID)
				mini.heartbeat(theirs.SessionID)
				mini.ran(theirs, "还没上线")
				if next := mini.dispatched(2); !strings.HasSuffix(next.UserPrompt, "再看看") {
					t.Fatalf("%q", next.UserPrompt)
				}
				items, err := h.store.ListMissionMailbox(t.Context(), mid)
				if err != nil || len(items) != 4 || items[1].Status != "done" || items[2].Status != "done" || statusOf(t, h, mid) != domain.MissionActive {
					t.Fatalf("%v %s", err, asJSON(t, items))
				}
			})
		}
	}
	t.Run("自动接力", func(t *testing.T) {
		h := newTestHub(t)
		addTestCollaborator(t, h)
		mac, mini := newStopDevice(t, h, "mac"), newStopDevice(t, h, "mini")
		mid := newGoal(t, h, "登录页上线", viaLocal)
		if w := webCall(t, h, "POST", "/api/v1/missions/"+string(mid)+"/advance", map[string]any{"revision": 1, "node": "nod_mac", "harness": "cc", "cwd": "/work/other", "steps": 3, "request_id": "r1"}, viaLocal); w.Code/100 != 2 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		step := mac.dispatched(1)
		tellGoal(t, h, mid, map[string]any{"instruction": "看看进度", "node": "mini", "harness": "cc"}, programs["协作者"])
		mac.ran(step, `{"action":"work","task":"改标题","check":"标题变短"}`)
		mini.dispatched(1)
		mini.drop()
		h.drainPendingMissions(t.Context())
		if next := mac.dispatched(2); !strings.Contains(next.UserPrompt, "改标题") {
			t.Fatalf("%q", next.UserPrompt)
		}
	})
	for who, via := range map[string]func(*http.Request){"别人": programs["协作者"], "本人": viaLocal} {
		t.Run(who+"排着的话在等那台设备", func(t *testing.T) {
			h := newTestHub(t)
			addTestCollaborator(t, h)
			mac, mini := newStopDevice(t, h, "mac"), newStopDevice(t, h, "mini")
			mid := newGoal(t, h, "登录页上线", viaLocal)
			tellGoal(t, h, mid, map[string]any{"instruction": "把标题改短", "node": "mac", "harness": "cc"}, viaLocal)
			his := mac.dispatched(1)
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "写到哪了", "thread_id": string(his.ThreadID), "node": "mini"}, via)
			mini.drop()
			mac.ran(his, "改短了")
			rests(t, h, his.ThreadID)
			tellGoal(t, h, mid, map[string]any{"instruction": "边框去掉", "thread_id": his.ThreadID}, viaLocal)
			h.drainPendingMissions(t.Context())
			if who == "本人" { // in the order he said it
				if items, err := h.store.ListMissionMailbox(t.Context(), mid); err != nil || len(items) != 2 || items[1].Status != "pending" {
					t.Fatalf("%v %s", err, asJSON(t, items))
				}
				return
			}
			cmd := mac.dispatched(2)
			if cmd.SessionID != his.SessionID || !strings.HasSuffix(cmd.UserPrompt, "边框去掉") || stillThere(t, h, his.ThreadID)["写到哪了"].Status != store.FollowupHeld {
				t.Fatalf("%s, not %s: %q", cmd.SessionID, his.SessionID, cmd.UserPrompt)
			}
			mac.ran(cmd, "去掉了")
			mini.connect()
			sendWaiting(t.Context(), h)
			if next := mini.dispatched(1); next.UserPrompt != "写到哪了" {
				t.Fatalf("%q", next.UserPrompt)
			}
		})
	}
	t.Run("退回来的话不挡下一步", func(t *testing.T) {
		h := newTestHub(t)
		mac := newStopDevice(t, h, "mac")
		mid := newGoal(t, h, "登录页上线", viaLocal)
		tellGoal(t, h, mid, map[string]any{"instruction": "把标题改短", "node": "mac", "harness": "cc"}, viaLocal)
		his := mac.dispatched(1)
		speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "边框去掉", "thread_id": string(his.ThreadID), "effort": "low"}, viaLocal)
		mac.event(his.SessionID, protocol.EventSessionError, ending(his, map[string]any{"error_class": domain.ErrProtocol, "message": "boom"}))
		waitForCondition(t, 3*time.Second, func() bool { return stillThere(t, h, his.ThreadID)["边框去掉"].Status == store.FollowupUnsent }, "his words to come back")
		tellGoal(t, h, mid, map[string]any{"instruction": "目录重排一下", "thread_id": his.ThreadID}, viaLocal)
		h.drainPendingMissions(t.Context())
		if cmd := mac.dispatched(2); !strings.HasSuffix(cmd.UserPrompt, "目录重排一下") {
			t.Fatalf("%q", cmd.UserPrompt)
		}
	})
	t.Run("别人那一步刚领走，还没定设备", func(t *testing.T) {
		h := newTestHub(t)
		mac := newStopDevice(t, h, "mac")
		mid := newGoal(t, h, "登录页上线", viaLocal)
		for _, it := range []store.MissionMailboxItem{{Instruction: "看看进度", AuthorID: "cli", Others: true, NodeName: "mac", Harness: "cc"}, {Instruction: "边框去掉", AuthorID: "owner", OwnerEntry: "web", NodeName: "mac", Harness: "cc"}} {
			if _, _, err := h.store.EnqueueMissionMailbox(t.Context(), mid, it); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := h.store.ClaimNextMissionMailboxItem(t.Context(), mid); err != nil {
			t.Fatal(err)
		}
		if stuck := occupied(t.Context(), h, mid); len(stuck) != 0 {
			t.Fatalf("%v", stuck)
		}
		h.drainPendingMissions(t.Context())
		if n := mac.count(protocol.MethodDispatchCommand); n != 0 {
			t.Fatalf("two steps at once: mac got %d", n)
		}
	})
	t.Run("他的下一步也在那台上", func(t *testing.T) {
		h := newTestHub(t)
		mini := newStopDevice(t, h, "mini")
		newStopDevice(t, h, "mac")
		mid := newGoal(t, h, "登录页上线", viaLocal)
		tellGoal(t, h, mid, map[string]any{"instruction": "看看进度", "node": "mini", "harness": "cc"}, noOwner)
		mini.dispatched(1)
		mini.drop()
		for range 3 {
			tellGoal(t, h, mid, map[string]any{"instruction": "边框去掉", "node": "mini", "harness": "cc"}, viaLocal)
		}
		items, err := h.store.ListMissionMailbox(t.Context(), mid)
		if err != nil || len(items) != 4 || items[1].Status != "pending" || statusOf(t, h, mid) != domain.MissionActive {
			t.Fatalf("%v %s", err, asJSON(t, items))
		}
	})
	t.Run("他自己的按顺序", func(t *testing.T) {
		h := newTestHub(t)
		mac, mini := newStopDevice(t, h, "mac"), newStopDevice(t, h, "mini")
		mid := newGoal(t, h, "登录页上线", viaLocal)
		tellGoal(t, h, mid, map[string]any{"instruction": "把标题改短", "node": "mac", "harness": "cc"}, viaLocal)
		his := mac.dispatched(1)
		mac.ran(his, "改短了")
		rests(t, h, his.ThreadID)
		speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "边框去掉", "thread_id": string(his.ThreadID)}, viaLocal)
		said := mac.dispatched(2)
		tellGoal(t, h, mid, map[string]any{"instruction": "目录重排一下", "thread_id": his.ThreadID}, viaLocal)
		tellGoal(t, h, mid, map[string]any{"instruction": "写份说明", "node": "mini", "harness": "cc"}, viaLocal)
		h.drainPendingMissions(t.Context())
		items, err := h.store.ListMissionMailbox(t.Context(), mid)
		if n := mini.count(protocol.MethodDispatchCommand); err != nil || n != 0 || len(items) != 3 || items[1].Status != "pending" || items[2].Status != "pending" {
			t.Fatalf("%v mini got %d: %s", err, n, asJSON(t, items))
		}
		mac.ran(said, "去掉了")
		next := mac.dispatched(3)
		if !strings.HasSuffix(next.UserPrompt, "目录重排一下") || mini.count(protocol.MethodDispatchCommand) != 0 {
			t.Fatalf("%q", next.UserPrompt)
		}
		mac.ran(next, "排好了")
		if next = mini.dispatched(1); !strings.HasSuffix(next.UserPrompt, "写份说明") {
			t.Fatalf("%q", next.UserPrompt)
		}
	})
	t.Run("排着的那句没有设备能做", func(t *testing.T) {
		h := newTestHub(t)
		mac := newStopDevice(t, h, "mac")
		mid := newGoal(t, h, "登录页上线", viaLocal)
		for _, it := range []store.MissionMailboxItem{{Instruction: "看看进度", AuthorID: "cli", Others: true, NodeName: "nowhere"}, {Instruction: "边框去掉", AuthorID: "owner", OwnerEntry: "web", NodeName: "mac", Harness: "cc"}} {
			if _, _, err := h.store.EnqueueMissionMailbox(t.Context(), mid, it); err != nil {
				t.Fatal(err)
			}
		}
		h.drainPendingMissions(t.Context())
		if cmd := mac.dispatched(1); !strings.HasSuffix(cmd.UserPrompt, "边框去掉") {
			t.Fatalf("%q", cmd.UserPrompt)
		}
	})
}

// The owner goes on in a terminal after others asked something. That is where he
// was himself, and nothing is said there from the page until he takes it back.
func TestHeTakesOverHisOwnSession(t *testing.T) {
	for name, via := range programs {
		for _, by := range []string{"对话", "别人那条会话", "他自己那条会话"} {
			t.Run(name+"/"+by, func(t *testing.T) {
				h, cmds := ownerSite(t)
				addTestCollaborator(t, h)
				_, his := says(t, h, cmds, viaLocal, "好的", map[string]string{"prompt": "登录页用蓝色按钮"})
				tid := string(his.ThreadID)
				_, theirs := says(t, h, cmds, via, "在 login.css", map[string]string{"prompt": "按钮在哪个文件", "thread_id": tid})
				for id, resume := range map[domain.SessionID]string{his.SessionID: "claude --resume his", theirs.SessionID: "claude --resume theirs"} {
					if err := h.store.UpdateSessionStatus(t.Context(), id, domain.SessionCompleted, "", resume, ""); err != nil {
						t.Fatal(err)
					}
				}
				if now := shownIn(t, h, his.ThreadID); now.ID != theirs.SessionID || now.CLIResumeCmd != "claude --resume his" {
					t.Fatalf("%s: %q", now.ID, now.CLIResumeCmd)
				}
				path := map[string]string{"对话": "threads/" + tid, "别人那条会话": "sessions/" + string(theirs.SessionID), "他自己那条会话": "sessions/" + string(his.SessionID)}[by]
				w := webCall(t, h, "POST", "/api/v1/"+path+"/detach", map[string]string{}, viaLocal)
				var taken domain.Session
				if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &taken) != nil || taken.ID != his.SessionID {
					t.Fatalf("%d %s, not %s", w.Code, taken.ID, his.SessionID)
				}
				refused := func(via func(*http.Request), extra map[string]any, want string) {
					t.Helper()
					body := map[string]any{"prompt": "再把边框去掉", "thread_id": tid}
					for k, v := range extra {
						body[k] = v
					}
					if w := webCall(t, h, "POST", "/api/v1/chat/send", body, via); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), want) {
						t.Fatalf("%d %s", w.Code, w.Body)
					}
				}
				refused(viaLocal, nil, "先打开对话点「交还给 Alex」")
				refused(via, nil, "本人正在终端里接着做这条对话")
				refused(via, map[string]any{"force_new_session": true}, "本人正在终端里接着做这条对话")
				if now := shownIn(t, h, his.ThreadID); now.ID != his.SessionID || now.Status != domain.SessionDetachedExternal {
					t.Fatalf("the page shows %s, %s", now.ID, now.Status)
				}
				if w := webCall(t, h, "POST", "/api/v1/chat/send", map[string]any{"prompt": "再把边框去掉", "thread_id": tid, "force_new_session": true}, viaLocal); w.Code != http.StatusOK {
					t.Fatalf("%d %s", w.Code, w.Body)
				}
				if cmd := nextDispatch(t, cmds); cmd.ResumeRef != "" || cmd.PermissionMode != domain.PermAuto {
					t.Fatalf("resumes %q, mode=%s", cmd.ResumeRef, cmd.PermissionMode)
				}
			})
		}
	}
	t.Run("别人那一轮还没完", func(t *testing.T) {
		h, cmds := ownerSite(t)
		_, his := says(t, h, cmds, viaLocal, "好的", map[string]string{"prompt": "登录页用蓝色按钮"})
		tid := string(his.ThreadID)
		speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "按钮在哪个文件", "thread_id": tid}, noOwner)
		theirs := nextDispatch(t, cmds)
		speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "再把边框去掉", "thread_id": tid}, viaLocal)
		if w := webCall(t, h, "POST", "/api/v1/threads/"+tid+"/detach", map[string]string{}, viaLocal); w.Code != http.StatusOK {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		answers(t, h, theirs, "在 login.css")
		nothingMore(t, cmds)
		if left := stillThere(t, h, his.ThreadID)["再把边框去掉"]; left.Status != store.FollowupUnsent || !strings.Contains(left.Note, "已经转到终端里继续") {
			t.Fatalf("%+v", left)
		}
		if now := shownIn(t, h, his.ThreadID); now.ID != his.SessionID || now.Status != domain.SessionDetachedExternal || mustThread(t, h, his.ThreadID).Status != "detached_external" {
			t.Fatalf("the page shows %s, %s", now.ID, now.Status)
		}
	})
}

// Everybody who can read a conversation sees the number of a sentence. Whoever
// sends one of the owner's again under it neither sends it nor signs it.
func TestOnlyHeSendsHisSentenceAgain(t *testing.T) {
	const text = "把旧页面都删了"
	unsent := map[string]func(t *testing.T, h *Hub, cmds <-chan protocol.DispatchCommandParams, via func(*http.Request)) domain.ThreadID{
		"第一句": func(t *testing.T, h *Hub, cmds <-chan protocol.DispatchCommandParams, via func(*http.Request)) domain.ThreadID {
			res := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": text, "external_msg_id": "web-1"}, via)
			cmd := nextDispatch(t, cmds)
			closeUnsent(t.Context(), h, QueuedTurn{ThreadID: res.ThreadID, SessionID: cmd.SessionID, NodeID: "nod_test", Dispatch: cmd}, errNodeOffline)
			return res.ThreadID
		},
		"排着的一句": func(t *testing.T, h *Hub, cmds <-chan protocol.DispatchCommandParams, via func(*http.Request)) domain.ThreadID {
			res := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "登录页用蓝色按钮"}, via)
			cmd := nextDispatch(t, cmds)
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": text, "thread_id": string(res.ThreadID), "effort": "low", "external_msg_id": "web-1"}, via)
			h.handleNodeEvent(t.Context(), protocol.NodeEventParams{SessionID: cmd.SessionID, EventType: protocol.EventSessionError, Payload: json.RawMessage(`{"error_class":"protocol_error","message":"boom","command_id":"` + cmd.CommandID + `"}`)})
			return res.ThreadID
		},
	}
	for what, make := range unsent {
		for name, via := range programs {
			for _, path := range []string{"/api/v1/chat/send", "/api/v1/intake/send"} {
				t.Run(what+"/"+name+path, func(t *testing.T) {
					h, cmds := ownerSite(t)
					addTestCollaborator(t, h)
					tid := make(t, h, cmds, viaLocal)
					was := signedBy(t, h, tid)
					for _, in := range []domain.ThreadID{tid, ""} {
						if w := webCall(t, h, "POST", path, map[string]any{"prompt": text, "thread_id": in, "external_msg_id": "web-1"}, via); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "这句话只有本人能改发法或删掉") {
							t.Fatalf("%d %s", w.Code, w.Body)
						}
					}
					nothingMore(t, cmds)
					if now := signedBy(t, h, tid); asJSON(t, now) != asJSON(t, was) {
						t.Fatalf("%v, not %v", now, was)
					}
					if w := webCall(t, h, "POST", "/api/v1/threads/"+string(tid)+"/interrupt", nil, via); w.Code != http.StatusForbidden {
						t.Fatalf("it is theirs now: %d %s", w.Code, w.Body)
					}
					if w := webCall(t, h, "POST", path, map[string]any{"prompt": text, "thread_id": tid, "external_msg_id": "web-1"}, viaLocal); w.Code != http.StatusOK {
						t.Fatalf("%d %s", w.Code, w.Body)
					}
					if cmd := nextDispatch(t, cmds); cmd.UserPrompt != text || cmd.ThreadID != tid || signedBy(t, h, tid)[text] != theOwner {
						t.Fatalf("%q in %s, signed %v", cmd.UserPrompt, cmd.ThreadID, signedBy(t, h, tid))
					}
				})
			}
		}
		t.Run(what+"/他们自己的", func(t *testing.T) {
			h, cmds := ownerSite(t)
			addTestCollaborator(t, h)
			via := programs["协作者"]
			tid := make(t, h, cmds, via)
			if w := webCall(t, h, "POST", "/api/v1/chat/send", map[string]any{"prompt": text, "thread_id": tid, "external_msg_id": "web-1"}, via); w.Code != http.StatusOK {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			if cmd := nextDispatch(t, cmds); cmd.UserPrompt != text || signedBy(t, h, tid)[text] != "principal:ops" {
				t.Fatalf("%q, signed %v", cmd.UserPrompt, signedBy(t, h, tid))
			}
		})
	}
	// Feishu sends a message once more when Alex went down over it. Nobody else can do
	// that there, also where Alex had not come to note who said it.
	t.Run("飞书自己再送一次", func(t *testing.T) {
		h, cmds := ownerSite(t)
		_, his := says(t, h, cmds, viaLocal, "好的", map[string]string{"prompt": "登录页用蓝色按钮"})
		if _, err := h.store.AppendMessage(t.Context(), domain.Message{ChatID: mustThread(t, h, his.ThreadID).ChatID, ThreadID: his.ThreadID, SenderType: "user", Direction: "inbound", ExternalMsgID: "om_1", Content: text}); err != nil {
			t.Fatal(err)
		}
		req := SendRequest{Prompt: text, ExternalMsgID: "om_1", by: fromFeishu("")}
		if _, _, err := saidBefore(t.Context(), h, &req); !errors.Is(err, errHisWords) {
			t.Fatalf("%v", err)
		}
		req.feishuRoute = &OutboxPayload{}
		if _, done, err := saidBefore(t.Context(), h, &req); done || err != nil || req.ThreadID != his.ThreadID {
			t.Fatalf("done=%v in %s: %v", done, req.ThreadID, err)
		}
	})
}

// What others asked is told to his session until that has heard it, and once. A
// turn that never began told it nothing.
func TestHisSessionIsToldUntilItHears(t *testing.T) {
	const asked = `{"别人":"按钮在哪个文件","助手":"在 login.css"}`
	told := func(cmd protocol.DispatchCommandParams) bool { return strings.Contains(cmd.LedgerBlock, asked) }
	for how, never := range map[string]func(t *testing.T, h *Hub, mac *stopDevice, tid domain.ThreadID) (next int){
		"设备忙，退回来重送": func(t *testing.T, h *Hub, mac *stopDevice, tid domain.ThreadID) int {
			busy := func(e *protocol.WireError) { mac.mu.Lock(); mac.full = e; mac.mu.Unlock() }
			busy(&protocol.WireError{Code: protocol.CodeBusy, Message: "busy"})
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "再把边框去掉", "thread_id": string(tid)}, viaLocal)
			if !told(mac.dispatched(3)) {
				t.Fatal("it was not told at all")
			}
			waitForCondition(t, 3*time.Second, func() bool { return stillThere(t, h, tid)["再把边框去掉"].Status == store.FollowupHeld }, "it to come back")
			busy(nil)
			sendWaiting(t.Context(), h)
			return 4
		},
		"排队时停了，换一句": func(t *testing.T, h *Hub, mac *stopDevice, tid domain.ThreadID) int {
			oneAtATime(t, h)
			chat(t, h, "别的事占着设备", map[string]string{"node": "mac", "harness": "cc", "cwd": "/work/x"})
			first := mac.dispatched(3)
			if res := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "再把边框去掉", "thread_id": string(tid)}, viaLocal); !res.Queued {
				t.Fatalf("%+v", res)
			}
			mustStop(t, h, tid, "已停止")
			mac.done(first)
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "把圆角去掉", "thread_id": string(tid)}, viaLocal)
			return 4
		},
		"一动没动就断了": func(t *testing.T, h *Hub, mac *stopDevice, tid domain.ThreadID) int {
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "再把边框去掉", "thread_id": string(tid)}, viaLocal)
			cmd := mac.dispatched(3)
			mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrProtocol, "message": "no such file"}))
			rests(t, h, tid)
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "把圆角去掉", "thread_id": string(tid)}, viaLocal)
			return 4
		},
	} {
		t.Run(how, func(t *testing.T) {
			h, mac, _, his := begins(t, hostedRepo)
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "按钮在哪个文件", "thread_id": string(his.ThreadID)}, noOwner)
			mac.ran(mac.dispatched(2), "在 login.css")
			rests(t, h, his.ThreadID)
			n := never(t, h, mac, his.ThreadID)
			cmd := mac.dispatched(n)
			if cmd.SessionID != his.SessionID || !told(cmd) {
				t.Fatalf("%s, not %s: %q\n%s", cmd.SessionID, his.SessionID, cmd.UserPrompt, cmd.LedgerBlock)
			}
		})
	}
	for how, hears := range map[string]func(mac *stopDevice, cmd protocol.DispatchCommandParams){
		"动过工具才停": func(mac *stopDevice, cmd protocol.DispatchCommandParams) {
			mac.event(cmd.SessionID, protocol.EventToolStarted, ending(cmd, map[string]any{"id": "trn_1", "kind": "file", "tool": "Read", "target": "login.css"}))
			mac.killed(cmd)
		},
		"说了半句才停": func(mac *stopDevice, cmd protocol.DispatchCommandParams) {
			mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": "先看一下"}))
			mac.killed(cmd)
		},
		"做完了，一句没说": func(mac *stopDevice, cmd protocol.DispatchCommandParams) {
			mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
		},
	} {
		t.Run(how, func(t *testing.T) {
			h, mac, _, his := begins(t, hostedRepo)
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "按钮在哪个文件", "thread_id": string(his.ThreadID)}, noOwner)
			mac.ran(mac.dispatched(2), "在 login.css")
			rests(t, h, his.ThreadID)
			for i, want := range []bool{true, false} {
				speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "再把边框去掉", "thread_id": string(his.ThreadID)}, viaLocal)
				cmd := mac.dispatched(3 + i)
				if cmd.SessionID != his.SessionID || told(cmd) != want {
					t.Fatalf("%s, not %s, is told: %v\n%s", cmd.SessionID, his.SessionID, !want, cmd.LedgerBlock)
				}
				hears(mac, cmd)
				rests(t, h, his.ThreadID)
			}
		})
	}
	t.Run("晚到的回答，只补那一问", func(t *testing.T) {
		h, mac, mini, his := begins(t, hostedRepo)
		tid := string(his.ThreadID)
		speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "按钮在哪个文件", "thread_id": tid, "node": "mini"}, noOwner)
		first := mini.dispatched(1)
		mini.ran(first, "在 login.css")
		rests(t, h, his.ThreadID)
		speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "那边框呢", "thread_id": tid}, noOwner)
		late := mini.dispatched(2)
		mini.drop()
		speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "再把边框去掉", "thread_id": tid}, viaLocal)
		cmd := mac.dispatched(2)
		if late.SessionID != first.SessionID || !told(cmd) || !strings.Contains(cmd.LedgerBlock, `{"别人":"那边框呢"}`) {
			t.Fatalf("%s after %s\n%s", late.SessionID, first.SessionID, cmd.LedgerBlock)
		}
		mini.connect(late.SessionID)
		mini.heartbeat(late.SessionID)
		mini.ran(late, "也在那里")
		mac.ran(cmd, "去掉了")
		rests(t, h, his.ThreadID)
		speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "再发一版", "thread_id": tid}, viaLocal)
		if cmd = mac.dispatched(3); told(cmd) || !strings.Contains(cmd.LedgerBlock, `{"别人":"那边框呢","助手":"也在那里"}`) {
			t.Fatalf("%s", cmd.LedgerBlock)
		}
	})
	for how, with := range map[string]struct {
		set  map[string]any
		told bool
	}{"他已换了新会话": {map[string]any{"effort": "high"}, true}, "他重新开始了": {map[string]any{"force_new_session": true}, false}} {
		t.Run("晚到的回答，"+how, func(t *testing.T) {
			h, mac, mini, his := begins(t, hostedRepo)
			tid := string(his.ThreadID)
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "页面有几个", "thread_id": tid, "node": "mini"}, noOwner)
			first := mini.dispatched(1)
			mini.ran(first, "四个")
			rests(t, h, his.ThreadID)
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "按钮在哪个文件", "thread_id": tid}, noOwner)
			late := mini.dispatched(2)
			mini.drop()
			with.set["prompt"], with.set["thread_id"] = "再把边框去掉", tid
			if w := webCall(t, h, "POST", "/api/v1/chat/send", with.set, viaLocal); w.Code != http.StatusOK {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			cmd := mac.dispatched(2)
			breaks := func(cmd protocol.DispatchCommandParams) { // nobody knows whether it has read what it was told
				mac.event(cmd.SessionID, protocol.EventSessionStarted, ending(cmd, map[string]any{"cli_session_ref": "native-new"}))
				mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrProtocol, "message": "boom"}))
				rests(t, h, his.ThreadID)
			}
			breaks(cmd)
			mini.connect(late.SessionID)
			mini.heartbeat(late.SessionID)
			mini.ran(late, "在 login.css")
			next := map[string]string{"prompt": "再发一版", "thread_id": tid}
			if e, ok := with.set["effort"].(string); ok {
				next["effort"] = e
			}
			for i := range 2 {
				speak(t, h, "/api/v1/chat/send", next, viaLocal)
				again := mac.dispatched(3 + i)
				if again.SessionID != cmd.SessionID || cmd.SessionID == his.SessionID || told(again) != with.told || strings.Contains(again.LedgerBlock, "页面有几个") {
					t.Fatalf("%s after %s and %s\n%s", again.SessionID, cmd.SessionID, his.SessionID, again.LedgerBlock)
				}
				breaks(again)
			}
		})
	}
	t.Run("别人的会话不补", func(t *testing.T) {
		h, mac, mini, his := begins(t, hostedRepo)
		addTestCollaborator(t, h)
		say := func(text, node string, via func(*http.Request)) {
			t.Helper()
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": text, "thread_id": string(his.ThreadID), "node": node}, via)
		}
		say("按钮在哪个文件", "mini", noOwner)
		late := mini.dispatched(1)
		mini.drop()
		say("再把边框去掉", "", viaLocal)
		mac.ran(mac.dispatched(2), "去掉了")
		rests(t, h, his.ThreadID)
		say("写到哪了", "", programs["协作者"])
		first := mac.dispatched(3)
		mac.ran(first, "写完了")
		rests(t, h, his.ThreadID)
		mini.connect(late.SessionID)
		mini.heartbeat(late.SessionID)
		mini.ran(late, "在 login.css")
		say("什么时候好", "", programs["协作者"])
		if cmd := mac.dispatched(4); cmd.SessionID != first.SessionID || strings.Contains(cmd.LedgerBlock, "login.css") {
			t.Fatalf("%s after %s\n%s", cmd.SessionID, first.SessionID, cmd.LedgerBlock)
		}
	})
}

// Of many questions only the last ones are passed on, and it is said how many are
// not. Two that waited behind his turn both count.
func TestHowMuchOfTheirsHeIsNotTold(t *testing.T) {
	h, cmds := ownerSite(t)
	addTestCollaborator(t, h)
	via := programs["协作者"]
	_, his := says(t, h, cmds, viaLocal, "好的", map[string]string{"prompt": "登录页用蓝色按钮"})
	tid := string(his.ThreadID)
	next := func(want bool, texts ...string) {
		t.Helper()
		_, cmd := says(t, h, cmds, viaLocal, "好的", map[string]string{"prompt": "接着做", "thread_id": tid})
		for _, text := range texts {
			if strings.Contains(cmd.LedgerBlock, text) != want {
				t.Fatalf("%q is there=%v\n%s", text, !want, cmd.LedgerBlock)
			}
		}
	}
	for _, n := range []string{"一", "二", "三"} {
		says(t, h, cmds, via, "第"+n+"答", map[string]string{"prompt": "第" + n + "问", "thread_id": tid})
	}
	next(false, "没列出")
	next(false, "别人")
	for _, n := range []string{"四", "五", "六", "七", "八"} {
		says(t, h, cmds, via, "第"+n+"答", map[string]string{"prompt": "第" + n + "问", "thread_id": tid})
	}
	_, cmd := says(t, h, cmds, viaLocal, "好的", map[string]string{"prompt": "接着做", "thread_id": tid})
	if !strings.Contains(cmd.LedgerBlock, "这里只有最近 3 轮，另有 2 轮没列出。") || strings.Contains(cmd.LedgerBlock, "第五问") || !strings.Contains(cmd.LedgerBlock, `{"别人":"第六问","助手":"第六答"}`) {
		t.Fatalf("%s", cmd.LedgerBlock)
	}
	speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "再改改", "thread_id": tid}, viaLocal)
	busy := nextDispatch(t, cmds)
	for _, text := range []string{"第九问", "第十问"} {
		speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": text, "thread_id": tid}, via)
	}
	answers(t, h, busy, "改了")
	for _, n := range []string{"九", "十"} {
		cmd := nextDispatch(t, cmds)
		if cmd.UserPrompt != "第"+n+"问" {
			t.Fatalf("%q", cmd.UserPrompt)
		}
		answers(t, h, cmd, "第"+n+"答")
	}
	next(true, `{"别人":"第九问","助手":"第九答"}`, `{"别人":"第十问","助手":"第十答"}`)
}

// A goal asks its owner something. What others still have to say there is no answer
// of his: it goes on asking, and gets on by itself once it can.
func TestTheirWordsAreNoAnswerOfHis(t *testing.T) {
	h, mac, mbp := twoDesks(t, hasDirs(hostedRepo))
	projects, err := h.store.ListProjects(t.Context())
	if err != nil || len(projects) != 1 {
		t.Fatal(projects, err)
	}
	projects[0].Folders = sameRepoAt(hostedRepo, mac.id, mbp.id) // or what they ask there would be refused, see worksThere
	if _, err := h.store.SaveProject(t.Context(), projects[0]); err != nil {
		t.Fatal(err)
	}
	res := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "支付改造做完后部署到演练站"}, viaLocal)
	cmd := mac.dispatched(1)
	target := addMission(t, h, "支付改造")
	asks(t, h, cmd, map[string]any{"action": "wait", "until": "mission", "mission_id": target, "then": "部署到演练站"})
	mac.done(cmd)
	rests(t, h, res.ThreadID)
	mid, c := mustThread(t, h, res.ThreadID).MissionID, controlOf(t, h, res.ThreadID)
	c.AskAt = h.now().Add(-time.Second)
	if _, err := h.store.ChangeControl(t.Context(), mid, store.ControlChange{State: c, Now: h.now()}); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"到哪一步了", "什么时候能好"} {
		speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": text, "thread_id": string(res.ThreadID), "node": "mbp"}, noOwner)
		if text == "到哪一步了" {
			mbp.dispatched(1)
			mbp.drop()
		}
	}
	if left := stillThere(t, h, res.ThreadID)["什么时候能好"]; left.Status != store.FollowupHeld || !strings.Contains(left.Note, "mbp 不在线") {
		t.Fatalf("%+v", left)
	}
	h.tickControls(t.Context())
	if lanes, it := placed(t, h, ofMission(mid)); !slices.Equal(lanes, []string{"等你"}) || strings.Contains(it.Detail, "已收到你的答复") {
		t.Fatalf("%v %+v", lanes, it)
	}
	if err := h.store.ChangeMission(t.Context(), target, store.MissionChange{Action: "complete", Checked: &[]int{}, Revision: 1}); err != nil {
		t.Fatal(err)
	}
	for range 2 { // it looks twice
		setTestNow(h, h.now().Add(5*time.Minute))
		h.tickControls(t.Context())
	}
	if next := mac.dispatched(2); next.SessionID != cmd.SessionID || !strings.Contains(next.UserPrompt, "部署到演练站") {
		t.Fatalf("%s, not %s: %q", next.SessionID, cmd.SessionID, next.UserPrompt)
	}
}
