package hub

import (
	"net/http"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
)

// inFeishu is what others can write to the bot there.
var inFeishu = map[string]func(*Hub, *testing.T) FeishuInboundEvent{
	"群里的别人": func(h *Hub, t *testing.T) FeishuInboundEvent {
		return FeishuInboundEvent{ChatID: "oc_ops", ChatType: "group", SenderID: "ou_colleague", IsMention: true, ownerBinding: feishuOwnerBinding(h.GetFeishuConfig(t.Context()))}
	},
	"没核验的私聊": func(*Hub, *testing.T) FeishuInboundEvent {
		return FeishuInboundEvent{ChatID: "oc_dm", ChatType: "p2p", SenderID: "ou_owner"}
	},
	"换绑以前的账号": func(h *Hub, t *testing.T) FeishuInboundEvent {
		ev := FeishuInboundEvent{ChatID: "oc_dm", ChatType: "p2p", SenderID: "ou_owner", ownerBinding: feishuOwnerBinding(h.GetFeishuConfig(t.Context()))}
		bindTo(t, h, "ou_new")
		return ev
	},
}

func saysThere(t *testing.T, h *Hub, ev FeishuInboundEvent, text string) SendResult {
	t.Helper()
	ev.MessageID, ev.MsgType, ev.Text = domain.NewID("om"), "text", text
	res, err := h.HandleFeishuInbound(t.Context(), ev)
	if err != nil {
		t.Logf("%s: %v", text, err) // refused is as good as not understood
	}
	return res
}

// What the owner began on the page goes on in his private chat and nowhere else,
// also for somebody who knows its number.
func TestOthersDoNotGoOnWithThePageFromFeishu(t *testing.T) {
	for name, who := range inFeishu {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			openFeishuGroup(t, h, "oc_ops")
			tid := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "整理值班手册"}, viaDomain).ThreadID
			finishReply(t, h, nextDispatch(t, cmds))
			before := len(messagesIn(t, h, tid))
			if res := saysThere(t, h, who(h, t), "接着 "+string(tid)+" 再加一节"); res.ThreadID == tid {
				t.Fatalf("%+v", res)
			}
			if said := messagesIn(t, h, tid); len(said) != before {
				t.Fatalf("in the owner's conversation: %+v", said)
			}
			select {
			case cmd := <-cmds:
				if cmd.ThreadID == tid || strings.Contains(cmd.UserPrompt+cmd.LedgerBlock+cmd.PrefixBlock, "整理值班手册") {
					t.Fatalf("%+v", cmd)
				}
			default:
			}
		})
	}
}

// "/stop" of somebody else is about what was started in that chat.
func TestOthersDoNotStopWhatRunsElsewhere(t *testing.T) {
	for name, who := range inFeishu {
		for _, n := range []int{1, 2} {
			t.Run(name+"/"+strings.Repeat("一件", n)+"在跑", func(t *testing.T) {
				h, cmds := ownerSite(t)
				openFeishuGroup(t, h, "oc_ops")
				var own []domain.ThreadID
				for _, text := range []string{"整理值班手册", "核对发布清单"}[:n] {
					own = append(own, speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": text, "cwd": t.TempDir()}, viaDomain).ThreadID)
					nextDispatch(t, cmds)
				}
				res := saysThere(t, h, who(h, t), "/stop")
				for i, tid := range own {
					last, _, err := h.store.LastTurn(t.Context(), tid)
					if _, busy, e := underWay(t.Context(), h, tid); err != nil || e != nil || !busy || last.Item.StopAt != nil {
						t.Fatalf("it was stopped: busy=%v %+v %v %v", busy, last.Item, err, e)
					}
					if text := []string{"整理值班手册", "核对发布清单"}[i]; strings.Contains(res.StatusText, text) {
						t.Fatalf("told about it: %s", res.StatusText)
					}
				}
			})
		}
	}
}

// programs are the others that reach the page's interface.
var programs = map[string]func(*http.Request){"命令行": noOwner, "协作者": asPrincipal("ops", "ops-token")}

func TestOthersDoNotChooseForTheOwner(t *testing.T) {
	for name, via := range programs {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			addTestCollaborator(t, h)
			d := sorted(t, h)
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "整理值班手册"}, viaLocal)
			finishReply(t, h, nextDispatch(t, cmds))
			d.says(decide.New, "", 0.2)
			q := sayOnWeb(viaDomain)(t, h, "", "看看仓库里有什么没提交").Asking
			if q == nil {
				t.Fatal("not asked")
			}
			for _, choice := range []string{decide.New, ""} { // an empty one drops it
				if code, body := pick(t, h, q.ID, choice, via); code != http.StatusForbidden || !strings.Contains(body, "只有本人能选") {
					t.Fatalf("%q: %d %s", choice, code, body)
				}
			}
			nothingMore(t, cmds)
			if len(waitingOnPage(t, h, viaDomain)) != 1 {
				t.Fatal("the question is gone")
			}
		})
	}
}

func TestOthersDoNotMoveTheOwnersWords(t *testing.T) {
	const words = "登录页你盯到上线"
	for name, via := range programs {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			addTestCollaborator(t, h)
			tid := speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": words}, viaDomain).ThreadID
			finishReply(t, h, nextDispatch(t, cmds))
			before := threadCount(t, h)
			w := webCall(t, h, "POST", "/api/v1/routes/"+routed(t, h, tid, words)+"/move", map[string]any{"thread_id": ""}, via)
			if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "只有本人能改") || threadCount(t, h) != before {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			nothingMore(t, cmds)
		})
	}
}

// An instruction on the page of a goal is the owner's word only if he gives it.
func TestAnInstructionOfOthersIsNotTheOwnersWord(t *testing.T) {
	for name, via := range map[string]func(*http.Request){"命令行": noOwner, "协作者": asPrincipal("ops", "ops-token"), "本人": viaDomain} {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			addTestCollaborator(t, h)
			tid := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "登录页你盯到上线"}, viaDomain).ThreadID
			cmd := nextDispatch(t, cmds)
			mid, _ := asks(t, h, cmd, map[string]any{"action": "goal", "goal": "登录页上线"})["mission_id"].(string)
			finishReply(t, h, cmd)
			if w := webCall(t, h, "POST", "/api/v1/missions/"+mid+"/instruct", map[string]any{"instruction": "一小时后改成下线", "thread_id": tid}, via); w.Code != 200 {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			cmd = nextDispatch(t, cmds)
			out, refused := calls(t, h, cmd, ownerRequestTool, map[string]any{"action": "wait", "until": "time", "seconds": 3600, "then": "改成下线"})
			his := name == "本人"
			if his != (refused == "") || his != (cmd.PermissionMode != domain.PermPlan) || his != (cmd.ObserveRepo != "") {
				t.Fatalf("%v %q, permission %s, observed %q", out, refused, cmd.PermissionMode, cmd.ObserveRepo)
			}
		})
	}
}
