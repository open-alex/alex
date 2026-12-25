package hub

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// The owner may bind another Feishu account, and the one before is a stranger's
// from then on. These follow what it left behind.

const confidential = "机密清单"

// fromPhone is a private message of whichever account is bound right now.
func fromPhone(t *testing.T, h *Hub, chat, id, text string) SendResult {
	t.Helper()
	cfg := h.GetFeishuConfig(t.Context())
	res, err := h.HandleFeishuInbound(t.Context(), FeishuInboundEvent{MessageID: id, ChatID: chat, ChatType: "p2p", SenderID: cfg.OwnerOpenID, MsgType: "text", Text: text, ownerBinding: feishuOwnerBinding(cfg)})
	if err != nil {
		t.Fatal(text, err)
	}
	return res
}

func bindTo(t *testing.T, h *Hub, account string) {
	t.Helper()
	cfg := h.GetFeishuConfig(t.Context())
	cfg.OwnerOpenID = account
	if _, err := h.UpdateFeishuConfig(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
}

// phoneGot is all that went out, or is about to go out, to Feishu.
func phoneGot(t *testing.T, h *Hub, mock *mockFeishuOpenAPI) string {
	t.Helper()
	waitForCondition(t, 5*time.Second, func() bool {
		h.feishuLive.mu.Lock()
		defer h.feishuLive.mu.Unlock()
		return len(h.feishuLive.turns) == 0
	}, "the cards to be finished")
	rows := pendingRows(t, h)
	var all strings.Builder
	for _, c := range mock.snapshotCalls() {
		all.WriteString(c.Body)
	}
	for _, row := range rows {
		all.WriteString(row.PayloadJSON)
	}
	return all.String()
}

func nothingMore(t *testing.T, cmds <-chan protocol.DispatchCommandParams) {
	t.Helper()
	select {
	case cmd := <-cmds:
		t.Fatalf("it went to the model: %q", cmd.UserPrompt)
	case <-time.After(150 * time.Millisecond):
	}
}

// Alex asked where a sentence belongs, in a chat that is not the owner's any
// more. He can still choose on the page, and reads the answer there.
func TestAQuestionLeftByTheFormerAccountIsAnsweredOnThePage(t *testing.T) {
	for name, via := range map[string]func(*http.Request){"本机": viaLocal, "域名": viaDomain} {
		for _, bound := range []string{"ou_new", ""} {
			t.Run(name+"选，现在绑定的是「"+bound+"」", func(t *testing.T) {
				h, mock, cmds := phoneSite(t)
				d := sorted(t, h)
				speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "整理值班手册"}, viaLocal)
				finishReply(t, h, nextDispatch(t, cmds))
				d.says(decide.New, "", 0.2)
				q := fromPhone(t, h, "oc_old", "om_old", "看看仓库里有什么没提交").Asking
				if q == nil {
					t.Fatal("not asked")
				}
				bindTo(t, h, bound)
				code, body := pick(t, h, q.ID, decide.New, via)
				var res SendResult
				if code != 200 || json.Unmarshal([]byte(body), &res) != nil {
					t.Fatalf("%d %s", code, body)
				}
				cmd := nextDispatch(t, cmds)
				if cmd.CWD != hostedRepo || cmd.ObserveRepo != hostedRepo {
					t.Fatalf("not where his own words go: cwd=%q observe=%q", cmd.CWD, cmd.ObserveRepo)
				}
				answers(t, h, cmd, confidential)
				if got := phoneGot(t, h, mock); strings.Contains(got, confidential) {
					t.Fatalf("the former account reads it: %s", got)
				}
				all := messagesIn(t, h, res.ThreadID)
				if all[0].SenderID != "web" || all[len(all)-1].Content != confidential {
					t.Fatalf("not on the page: %+v", all)
				}
			})
		}
	}
}

// What an account said waits for the turn before it. If the owner has changed
// accounts by then, nobody can tell any more that it is his word.
func TestWaitingWordsOfTheFormerAccountAreGivenBack(t *testing.T) {
	const words = "再把仓库里的" + confidential + "列出来"
	for _, again := range []bool{false, true} {
		t.Run(map[bool]string{false: "没有重启", true: "中间重启过"}[again], func(t *testing.T) {
			h, mock, cmds := phoneSite(t)
			tid := fromPhone(t, h, "oc_old", "om_1", "整理值班手册").ThreadID
			first := nextDispatch(t, cmds)
			was := feishuOwnerBinding(h.GetFeishuConfig(t.Context()))
			held, err := h.Send(t.Context(), SendRequest{Channel: "feishu", ExternalChatID: "main", ExternalMsgID: "om_2", ThreadID: tid, Prompt: words, ForceNewSession: true, ownerBinding: was,
				feishuRoute: &OutboxPayload{Inbound: true, ChatID: "oc_old", ChatType: "p2p", ReplyTo: "om_2", OwnerScope: was}})
			if err != nil || !held.Held {
				t.Fatalf("%+v %v", held, err)
			}
			bindTo(t, h, "ou_new")
			if again {
				nodes := h.nodes
				h = restarted(t, h)
				h.nodes = nodes
			}
			finishReply(t, h, first)
			nothingMore(t, cmds)
			unsent := func() string { // the device of this site cannot say what its page asks for
				t.Helper()
				list := followupsIn(t.Context(), h, tid)
				if len(list) != 1 || list[0].Text != words || list[0].Status != store.FollowupUnsent || !strings.Contains(list[0].Note, "不再绑定说这句话的账号") {
					t.Fatalf("%+v", list)
				}
				return list[0].ID
			}
			id := unsent()
			if got := phoneGot(t, h, mock); strings.Contains(got, confidential) {
				t.Fatalf("the former account is told: %s", got)
			}
			// Nor does it go out for somebody else who asks for that.
			press := func(via func(*http.Request), want int) {
				t.Helper()
				if w := webCall(t, h, "POST", "/api/v1/followups/"+id+"/resend", nil, via); w.Code != want {
					t.Fatalf("%d %s", w.Code, w.Body)
				}
			}
			press(noOwner, http.StatusForbidden)
			nothingMore(t, cmds)
			unsent()
			// The owner reads it on the page and wants it sent, so it is his word now.
			press(viaDomain, http.StatusOK)
			cmd := nextDispatch(t, cmds)
			if cmd.ThreadID != tid || cmd.UserPrompt != words {
				t.Fatalf("%+v", cmd)
			}
			answers(t, h, cmd, confidential)
			if got := phoneGot(t, h, mock); strings.Contains(got, confidential) {
				t.Fatalf("the former account reads it: %s", got)
			}
		})
	}
}

// The same goes for a turn that waits for another one in its directory.
func TestAQueuedTurnOfTheFormerAccountIsGivenBack(t *testing.T) {
	const words = "把仓库里的" + confidential + "列出来"
	for _, again := range []bool{false, true} {
		t.Run(map[bool]string{false: "没有重启", true: "中间重启过"}[again], func(t *testing.T) {
			h, mock, cmds := phoneSite(t)
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "整理值班手册"}, viaLocal)
			first := nextDispatch(t, cmds)
			res := fromPhone(t, h, "oc_old", "om_1", "/new "+words)
			if !res.Queued {
				t.Fatalf("%+v", res)
			}
			bindTo(t, h, "ou_new")
			if again {
				nodes := h.nodes
				h = restarted(t, h)
				h.nodes = nodes
				h.reconcileDeliveries(t.Context(), "nod_test", []domain.SessionID{first.SessionID})
			}
			finishReply(t, h, first)
			nothingMore(t, cmds)
			if again { // a turn that was told the owner's profile is not kept across a restart
				if told := systemSays(t, h, res.ThreadID, "hub-interrupted"); len(told) != 1 {
					t.Fatalf("%q", told)
				}
				return
			}
			list := followupsIn(t.Context(), h, res.ThreadID)
			if len(list) != 1 || list[0].Text != words || list[0].Status != store.FollowupUnsent || !strings.Contains(list[0].Note, "不再绑定说这句话的账号") {
				t.Fatalf("%+v", list)
			}
			if w := webCall(t, h, "POST", "/api/v1/followups/"+list[0].ID+"/resend", nil, viaDomain); w.Code != 200 {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			cmd := nextDispatch(t, cmds)
			if cmd.ThreadID != res.ThreadID || cmd.UserPrompt != words {
				t.Fatalf("%+v", cmd)
			}
			answers(t, h, cmd, confidential)
			if got := phoneGot(t, h, mock); strings.Contains(got, confidential) {
				t.Fatalf("the former account reads it: %s", got)
			}
		})
	}
}

// noOwner is a program on this machine that does not claim to be the owner's page.
func noOwner(r *http.Request) {
	for _, name := range []string{"X-Alex-Web", "Origin", "Sec-Fetch-Site"} {
		r.Header.Del(name)
	}
}

// A conversation of the page that was once read in Feishu goes on by itself
// later: a condition is met or not, a check ends. Feishu hears of it only while
// that chat is still the owner's.
func TestLaterNewsDoesNotReachTheFormerAccount(t *testing.T) {
	for _, bound := range []string{"ou_owner", "ou_new", ""} {
		still := bound == "ou_owner"
		start := func(t *testing.T) (*Hub, *mockFeishuOpenAPI, <-chan protocol.DispatchCommandParams, domain.ThreadID) {
			t.Helper()
			h, mock, cmds := phoneSite(t)
			tid := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "整理值班手册"}, viaLocal).ThreadID
			finishReply(t, h, nextDispatch(t, cmds))
			if res := fromPhone(t, h, "oc_old", "om_a", "接着 "+string(tid)+" 再加一节"); res.ThreadID != tid {
				t.Fatalf("not there: %+v", res)
			}
			finishReply(t, h, nextDispatch(t, cmds))
			bindTo(t, h, bound)
			return h, mock, cmds, tid
		}
		heard := func(t *testing.T, h *Hub, mock *mockFeishuOpenAPI, what string) {
			t.Helper()
			if got := phoneGot(t, h, mock); strings.Contains(got, what) != still {
				t.Fatalf("Feishu got it: %v, want %v", !still, still)
			}
		}
		t.Run("条件满足/"+bound, func(t *testing.T) {
			h, mock, cmds, tid := start(t)
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "一小时后看一下清单", "thread_id": string(tid)}, viaDomain)
			cmd := nextDispatch(t, cmds)
			asks(t, h, cmd, map[string]any{"action": "wait", "until": "time", "seconds": 3600, "then": "看清单"})
			finishReply(t, h, cmd)
			setTestNow(h, h.now().Add(time.Hour+time.Second))
			h.tickControls(t.Context())
			answers(t, h, nextDispatch(t, cmds), confidential)
			heard(t, h, mock, confidential)
		})
		t.Run("条件一直不满足/"+bound, func(t *testing.T) {
			h, mock, cmds, tid := start(t)
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "等那件做完", "thread_id": string(tid)}, viaDomain)
			cmd := nextDispatch(t, cmds)
			asks(t, h, cmd, map[string]any{"action": "wait", "until": "mission", "mission_id": addMission(t, h, confidential), "then": "接着做"})
			finishReply(t, h, cmd)
			setTestNow(h, h.now().Add(time.Hour+time.Minute))
			h.tickControls(t.Context())
			heard(t, h, mock, confidential)
		})
		t.Run("检查出了结果/"+bound, func(t *testing.T) {
			h, mock, cmds, tid := start(t)
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "把日志采样率调低", "thread_id": string(tid)}, viaDomain)
			cmd := nextDispatch(t, cmds)
			edited(t, h, cmd, "b", "c")
			passes(t, h, mustThread(t, h, tid).MissionID)
			heard(t, h, mock, "没有推送")
		})
	}
}

// A turn that the former account began keeps running after the change. It may
// finish its work. It cannot act for the owner any more, nor read his other
// conversations for that account.
func TestARunningTurnOfTheFormerAccountIsNotTheOwners(t *testing.T) {
	for _, bound := range []string{"ou_owner", "ou_new"} {
		t.Run(bound, func(t *testing.T) {
			h, _, cmds := phoneSite(t)
			tid := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "整理值班手册"}, viaLocal).ThreadID
			finishReply(t, h, nextDispatch(t, cmds))
			fromPhone(t, h, "oc_old", "om_a", "接着 "+string(tid)+" 做到上线")
			cmd := nextDispatch(t, cmds)
			bindTo(t, h, bound)
			for tool, args := range map[string]map[string]any{
				ownerRequestTool:      {"action": "goal", "goal": "值班手册上线"},
				"alex_mission_status": {"all": true},
				"alex_thread_list":    {},
			} {
				_, refused := calls(t, h, cmd, tool, args)
				if (refused == "") != (bound == "ou_owner") {
					t.Errorf("%s: refused=%q", tool, refused)
				}
			}
			// The owner says something himself, and has his say again.
			finishReply(t, h, cmd)
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "接着做到上线", "thread_id": string(tid)}, viaDomain)
			asks(t, h, nextDispatch(t, cmds), map[string]any{"action": "goal", "goal": "值班手册上线"})
		})
	}
}
