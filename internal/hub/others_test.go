package hub

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// What is not known to be the owner's word can be answered in a project that
// Alex looks after, but changes nothing there: that would be neither checked nor
// committed.
func TestOthersOnlyReadInTheOwnersProject(t *testing.T) {
	say := func(edit func(*http.Request)) func(t *testing.T, h *Hub, tid domain.ThreadID) {
		return func(t *testing.T, h *Hub, tid domain.ThreadID) {
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "接着改", "thread_id": string(tid)}, edit)
		}
	}
	instruct := func(edit func(*http.Request), named bool) func(t *testing.T, h *Hub, tid domain.ThreadID) {
		return func(t *testing.T, h *Hub, tid domain.ThreadID) {
			t.Helper()
			body := map[string]any{"instruction": "接着改"}
			if named {
				body["thread_id"] = tid
			}
			if w := webCall(t, h, "POST", "/api/v1/missions/"+string(mustThread(t, h, tid).MissionID)+"/instruct", body, edit); w.Code != 200 {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
		}
	}
	for name, goOn := range map[string]func(t *testing.T, h *Hub, tid domain.ThreadID){
		"命令行接着说":      say(noOwner),
		"协作者接着说":      say(asPrincipal("ops", "ops-token")),
		"命令行下指令":      instruct(noOwner, true),
		"协作者下指令":      instruct(asPrincipal("ops", "ops-token"), true),
		"协作者下指令，没选对话": instruct(asPrincipal("ops", "ops-token"), false),
		"另一条对话里的模型": func(t *testing.T, h *Hub, tid domain.ThreadID) {
			t.Helper()
			s, err := h.store.GetLatestSessionByThread(t.Context(), tid)
			if err == nil {
				_, err = h.gateway.sender()(t.Context(), domain.Session{}, s.ID, "接着改")
			}
			if err != nil {
				t.Fatal(err)
			}
		},
	} {
		for from, tell := range ownerEntries {
			t.Run(name+"/"+from+"开的", func(t *testing.T) {
				h, cmds := ownerSite(t)
				addTestCollaborator(t, h)
				tid := tell(t, h, "", "把登录页做上线").ThreadID
				cmd := nextDispatch(t, cmds)
				asks(t, h, cmd, map[string]any{"action": "goal", "goal": "登录页上线"})
				finishReply(t, h, cmd)
				goOn(t, h, tid)
				cmd = nextDispatch(t, cmds)
				if cmd.CWD != hostedRepo || cmd.PermissionMode != domain.PermPlan || cmd.ObserveRepo != "" {
					t.Fatalf("cwd=%q mode=%s observe=%q", cmd.CWD, cmd.PermissionMode, cmd.ObserveRepo)
				}
				if why := systemSays(t, h, cmd.ThreadID, "hub"); !slices.ContainsFunc(why, func(s string) bool { return strings.Contains(s, "只能看，不能改") }) {
					t.Fatalf("nobody is told why: %q", why)
				}
				finishReply(t, h, cmd)
				if cmd.ThreadID != tid {
					return
				}
				// It stays the owner's conversation, with the permission he left it with.
				var list struct{ Threads []threadListItem }
				if w := webCall(t, h, "GET", "/api/v1/threads", nil, viaDomain); json.Unmarshal(w.Body.Bytes(), &list) != nil {
					t.Fatal(w.Body)
				}
				i := slices.IndexFunc(list.Threads, func(th threadListItem) bool { return th.ID == tid })
				if shown := list.Threads[i].LatestSession.PermissionMode; shown != domain.PermDefault {
					t.Fatalf("the page would go on with %q", shown)
				}
				tell(t, h, tid, "登录页接着做")
				if cmd = nextDispatch(t, cmds); cmd.ThreadID != tid || cmd.PermissionMode != domain.PermDefault || cmd.ObserveRepo != hostedRepo {
					t.Fatalf("the owner: thread=%v mode=%s observe=%q", cmd.ThreadID == tid, cmd.PermissionMode, cmd.ObserveRepo)
				}
			})
		}
	}
}

// While a turn of the owner's is under way, what they say waits for its end. It
// must not join a turn that writes there.
func TestOthersDoNotJoinATurnOfTheOwners(t *testing.T) {
	for name, say := range map[string]func(t *testing.T, h *Hub, cmds <-chan protocol.DispatchCommandParams, own protocol.DispatchCommandParams){
		"命令行": func(t *testing.T, h *Hub, _ <-chan protocol.DispatchCommandParams, own protocol.DispatchCommandParams) {
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "顺便改一下", "thread_id": string(own.ThreadID)}, noOwner)
		},
		"协作者": func(t *testing.T, h *Hub, _ <-chan protocol.DispatchCommandParams, own protocol.DispatchCommandParams) {
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "顺便改一下", "thread_id": string(own.ThreadID)}, asPrincipal("ops", "ops-token"))
		},
		"别人对话里的模型": func(t *testing.T, h *Hub, cmds <-chan protocol.DispatchCommandParams, own protocol.DispatchCommandParams) {
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "看看别的目录", "cwd": "/work/other"}, noOwner)
			other := nextDispatch(t, cmds)
			if _, refused := calls(t, h, other, "alex_session_send", map[string]any{"session_id": own.SessionID, "message": "顺便改一下"}); refused != "" {
				t.Fatal(refused)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			addTestCollaborator(t, h)
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "整理值班手册"}, viaDomain)
			own := nextDispatch(t, cmds)
			say(t, h, cmds, own)
			if list := followupsIn(t.Context(), h, own.ThreadID); len(list) != 1 || list[0].Status != store.FollowupHeld {
				t.Fatalf("%+v", list)
			}
			finishReply(t, h, own)
			if cmd := nextDispatch(t, cmds); cmd.ThreadID != own.ThreadID || cmd.UserPrompt != "顺便改一下" || cmd.PermissionMode != domain.PermPlan {
				t.Fatalf("%+v", cmd)
			}
		})
	}
}

// While somebody else reads there, and after that, the conversation keeps the
// permission the owner gave it, whichever executor ends up reading.
func TestReadingForOthersLeavesThePermissionAlone(t *testing.T) {
	const words = "登录页你盯到上线"
	for _, limited := range []bool{false, true} {
		start := func(t *testing.T) (*Hub, <-chan protocol.DispatchCommandParams, domain.ThreadID, protocol.DispatchCommandParams) {
			t.Helper()
			h, cmds := ownerSite(t)
			node, err := h.store.GetNode(t.Context(), "nod_test")
			if err == nil {
				node.Harnesses = append(node.Harnesses, domain.NodeHarness{Harness: domain.HarnessCC, Status: "ready"})
				err = h.store.UpsertNode(t.Context(), node)
			}
			if err == nil {
				_, err = h.UpdateModelTier(t.Context(), "workhorse", domain.ModelTier{IsDefault: true, Candidates: []domain.ModelCandidate{{Harness: domain.HarnessCodex}, {Harness: domain.HarnessCC}}})
			}
			if err != nil {
				t.Fatal(err)
			}
			tid := speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": words, "tier": "workhorse"}, viaDomain).ThreadID
			finishReply(t, h, nextDispatch(t, cmds))
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "看看做到哪了", "thread_id": string(tid), "tier": "workhorse"}, noOwner)
			cmd := nextDispatch(t, cmds)
			if limited {
				h.handleNodeEvent(t.Context(), protocol.NodeEventParams{SessionID: cmd.SessionID, EventType: protocol.EventSessionError, Payload: json.RawMessage(`{"error_class":"rate_limit","message":"quota","command_id":"` + cmd.CommandID + `"}`)})
				rests(t, h, tid)
				if said := openThread(t, h, tid).said(); !strings.Contains(said, "没有自动换执行器：这句不是本人说的，请稍后再试") {
					t.Fatal(said)
				}
				nothingMore(t, cmds)
			}
			if cmd.PermissionMode != domain.PermPlan {
				t.Fatalf("mode=%s", cmd.PermissionMode)
			}
			return h, cmds, tid, cmd
		}
		name := map[bool]string{false: "", true: "，它碰到了限流"}[limited]
		t.Run("本人没等它看完就接着说"+name, func(t *testing.T) {
			h, cmds, tid, cmd := start(t)
			if res := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "接着做", "thread_id": string(tid)}, viaDomain); res.Held == limited {
				t.Fatalf("%+v", res)
			}
			if !limited {
				finishReply(t, h, cmd)
			}
			if cmd = nextDispatch(t, cmds); cmd.ThreadID != tid || cmd.PermissionMode != domain.PermDefault || cmd.ObserveRepo != hostedRepo {
				t.Fatalf("mode=%s observe=%q", cmd.PermissionMode, cmd.ObserveRepo)
			}
		})
		t.Run("本人把原来那句挪走"+name, func(t *testing.T) {
			h, cmds, tid, cmd := start(t)
			if !limited {
				finishReply(t, h, cmd)
			}
			if code, _, body := move(t, h, routed(t, h, tid, words), ""); code != 200 {
				t.Fatalf("%d %s", code, body)
			}
			if cmd = nextDispatch(t, cmds); cmd.ThreadID == tid || cmd.PermissionMode != domain.PermDefault || cmd.ObserveRepo != hostedRepo {
				t.Fatalf("mode=%s observe=%q", cmd.PermissionMode, cmd.ObserveRepo)
			}
		})
	}
}

// The owner may choose to only read, also right after somebody else did.
func TestTheOwnersChoiceToReadStays(t *testing.T) {
	h, cmds := ownerSite(t)
	tid := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "把日志采样率调低"}, viaLocal).ThreadID
	finishReply(t, h, nextDispatch(t, cmds))
	for _, by := range []struct {
		via  func(*http.Request)
		mode string
	}{{noOwner, ""}, {viaDomain, "plan"}} {
		speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "看看改了什么", "thread_id": string(tid), "permission_mode": by.mode}, by.via)
		cmd := nextDispatch(t, cmds)
		if cmd.PermissionMode != domain.PermPlan {
			t.Fatalf("mode=%s", cmd.PermissionMode)
		}
		finishReply(t, h, cmd)
	}
	fromPhone(t, h, "oc_dm", "om_1", "接着 "+string(tid)+" 再看一眼")
	if cmd := nextDispatch(t, cmds); cmd.ThreadID != tid || cmd.PermissionMode != domain.PermPlan {
		t.Fatalf("mode=%s", cmd.PermissionMode)
	}
}

// Outside such a project nothing is taken away from a program on this machine.
func TestACommandLineStillWorksInItsOwnDirectory(t *testing.T) {
	h, cmds := ownerSite(t)
	tid := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "改一下脚本", "cwd": "/work/other"}, noOwner).ThreadID
	finishReply(t, h, nextDispatch(t, cmds))
	speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "接着改", "thread_id": string(tid)}, noOwner)
	if cmd := nextDispatch(t, cmds); cmd.CWD != "/work/other" || cmd.PermissionMode != domain.PermDefault {
		t.Fatalf("cwd=%q mode=%s", cmd.CWD, cmd.PermissionMode)
	}
}

// The former account can still read the private chat it had. The owner may go on
// with that conversation on the page and look at things, no more.
func TestThePageOnlyReadsInTheFormerAccountsChat(t *testing.T) {
	h, mock, cmds := phoneSite(t)
	tid := fromPhone(t, h, "oc_old", "om_1", "整理值班手册").ThreadID
	finishReply(t, h, nextDispatch(t, cmds))
	bindTo(t, h, "ou_new")
	for range 2 {
		speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "接着改", "thread_id": string(tid)}, viaDomain)
		cmd := nextDispatch(t, cmds)
		if cmd.CWD != hostedRepo || cmd.PermissionMode != domain.PermPlan || cmd.ObserveRepo != "" {
			t.Fatalf("cwd=%q mode=%s observe=%q", cmd.CWD, cmd.PermissionMode, cmd.ObserveRepo)
		}
		answers(t, h, cmd, confidential)
	}
	if why := systemSays(t, h, tid, "hub"); len(why) != 1 || !strings.Contains(why[0], "只能看，不能改") || !strings.Contains(why[0], "新开一条对话") {
		t.Fatalf("%q", why)
	}
	if got := phoneGot(t, h, mock); strings.Contains(got, confidential) {
		t.Fatalf("the former account reads it: %s", got)
	}
}

// routed is what the page has to move a sentence by.
func routed(t *testing.T, h *Hub, tid domain.ThreadID, words string) string {
	t.Helper()
	views := routesIn(t.Context(), h, tid)
	for _, m := range messagesIn(t, h, tid) {
		if m.Content == words {
			return views[m.ID].ID
		}
	}
	t.Fatalf("%q is not in the conversation", words)
	return ""
}

// Only what the owner said himself can be moved as his word.
func TestOnlyTheOwnersOwnWordsAreMoved(t *testing.T) {
	const words = "登录页你盯到上线"
	in := func(change func(*Hub, *FeishuInboundEvent)) sayFunc {
		return func(t *testing.T, h *Hub, _ domain.ThreadID, text string) SendResult {
			t.Helper()
			ev := FeishuInboundEvent{MessageID: domain.NewID("om"), ChatID: "oc_ops", ChatType: "group", SenderID: "ou_colleague", MsgType: "text", Text: text, IsMention: true, ownerBinding: feishuOwnerBinding(h.GetFeishuConfig(t.Context()))}
			change(h, &ev)
			res, err := h.HandleFeishuInbound(t.Context(), ev)
			if err != nil {
				t.Fatal(err)
			}
			return res
		}
	}
	home := func(edit func(*http.Request)) sayFunc {
		return func(t *testing.T, h *Hub, _ domain.ThreadID, text string) SendResult {
			t.Helper()
			return speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": text}, edit)
		}
	}
	for _, tc := range []struct {
		name string
		say  sayFunc
		his  bool
	}{
		{"群里的别人", in(func(*Hub, *FeishuInboundEvent) {}), false},
		{"群里的本人", in(func(_ *Hub, ev *FeishuInboundEvent) { ev.SenderID = "ou_owner" }), false},
		{"命令行", home(noOwner), false},
		{"协作者", home(asPrincipal("ops", "ops-token")), false},
		{"换绑以前的私聊", func(t *testing.T, h *Hub, _ domain.ThreadID, text string) SendResult {
			res := fromPhone(t, h, "oc_old", "om_old", text)
			bindTo(t, h, "ou_new")
			return res
		}, false},
		{"本机", home(viaLocal), true},
		{"域名", home(viaDomain), true},
		{"飞书", sayInFeishu, true},
	} {
		for _, into := range []string{"新对话", "本人的对话"} {
			t.Run(tc.name+"/"+into, func(t *testing.T) {
				h, cmds := ownerSite(t)
				addTestCollaborator(t, h)
				openFeishuGroup(t, h, "oc_ops")
				var to domain.ThreadID
				if into == "本人的对话" {
					to = speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "整理值班手册"}, viaLocal).ThreadID
					finishReply(t, h, nextDispatch(t, cmds))
				}
				said := tc.say(t, h, "", words)
				finishReply(t, h, nextDispatch(t, cmds))
				before := threadCount(t, h)
				code, res, body := move(t, h, routed(t, h, said.ThreadID, words), to)
				if tc.his {
					cmd := nextDispatch(t, cmds)
					if code != 200 || cmd.ThreadID != res.ThreadID || cmd.ObserveRepo != hostedRepo {
						t.Fatalf("%d %s observe=%q", code, body, cmd.ObserveRepo)
					}
					asks(t, h, cmd, map[string]any{"action": "goal", "goal": "登录页上线"})
					return
				}
				if code != 409 || !strings.Contains(body, "分不清是不是你本人说的") || threadCount(t, h) != before {
					t.Fatalf("%d %s", code, body)
				}
				nothingMore(t, cmds)
			})
		}
	}
}

// What Alex answered by itself never went to a model, and is the owner's word all
// the same.
func TestWhatAlexAnsweredItselfCanBeMoved(t *testing.T) {
	const words = "都做到哪了"
	h, cmds := ownerSite(t)
	progressAsked(t, h, words)
	res := speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": words}, viaDomain)
	if res.SessionID != "" {
		t.Fatalf("%+v", res)
	}
	code, moved, body := move(t, h, routed(t, h, res.ThreadID, words), "")
	if code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	if cmd := nextDispatch(t, cmds); cmd.ThreadID != moved.ThreadID || cmd.UserPrompt != words {
		t.Fatalf("%+v", cmd)
	}
}
