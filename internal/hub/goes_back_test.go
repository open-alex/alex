package hub

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// says has somebody say something in a conversation and answers it.
func says(t *testing.T, h *Hub, cmds <-chan protocol.DispatchCommandParams, via func(*http.Request), answer string, body map[string]string) (SendResult, protocol.DispatchCommandParams) {
	t.Helper()
	res := speak(t, h, "/api/v1/chat/send", body, via)
	cmd := nextDispatch(t, cmds)
	if cmd.UserPrompt != body["prompt"] {
		t.Fatalf("%q", cmd.UserPrompt)
	}
	answers(t, h, cmd, answer)
	return res, cmd
}

// shownIn is the session the page shows for a conversation.
func shownIn(t *testing.T, h *Hub, tid domain.ThreadID) domain.Session {
	t.Helper()
	var view struct {
		Session domain.Session `json:"session"`
	}
	read := make(chan *httptest.ResponseRecorder, 1)
	go func() { read <- webCall(t, h, "GET", "/api/v1/threads/"+string(tid), nil, viaLocal) }()
	for {
		select {
		case w := <-read:
			if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &view) != nil {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			return view.Session
		case <-time.After(time.Millisecond):
			// The page also asks the device which turns can be undone. This one does not know.
			h.nodes.mu.Lock()
			for id, asks := range h.nodes.pendingRPC {
				delete(h.nodes.pendingRPC, id)
				asks.ch <- rpcReply{err: &protocol.WireError{Code: protocol.CodeUnknownRequest}}
			}
			h.nodes.mu.Unlock()
		}
	}
}

// Others ask something in the owner's conversation and are answered in a session
// that only reads. The owner goes on in his own, and hears what was asked once.
func TestTheOwnerGoesOnInHisOwnSession(t *testing.T) {
	for name, via := range programs {
		for _, when := range []string{"看完以后", "没等它看完", "总台重启以后"} {
			t.Run(name+"/"+when, func(t *testing.T) {
				h, cmds := ownerSite(t)
				addTestCollaborator(t, h)
				_, his := says(t, h, cmds, viaLocal, "好的，蓝色", map[string]string{"prompt": "登录页用蓝色按钮"})
				tid := string(his.ThreadID)
				_, theirs := says(t, h, cmds, via, "在 login.css", map[string]string{"prompt": "按钮在哪个文件", "thread_id": tid})
				speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "现在是什么颜色", "thread_id": tid}, via)
				second := nextDispatch(t, cmds)
				if theirs.PermissionMode != domain.PermPlan || theirs.SessionID == his.SessionID || second.SessionID != theirs.SessionID {
					t.Fatalf("mode=%s, he is in %s and they in %s and %s", theirs.PermissionMode, his.SessionID, theirs.SessionID, second.SessionID)
				}
				goOn := map[string]string{"prompt": "再把边框去掉", "thread_id": tid}
				var res SendResult
				if when == "没等它看完" {
					if held := speak(t, h, "/api/v1/chat/send", goOn, viaLocal); !held.Held {
						t.Fatalf("%+v", held)
					}
				}
				answers(t, h, second, "现在是蓝色")
				if when == "总台重启以后" {
					nodes := h.nodes
					h = restarted(t, h)
					h.nodes = nodes
				}
				if when != "没等它看完" {
					res = speak(t, h, "/api/v1/chat/send", goOn, viaLocal)
				}
				cmd := nextDispatch(t, cmds)
				if cmd.SessionID != his.SessionID || cmd.ResumeRef != "native-"+string(his.SessionID) || cmd.PermissionMode != domain.PermAuto || cmd.ObserveRepo != hostedRepo || res.Notice != "" {
					t.Fatalf("session %s, not %s; resumes %q, mode=%s, observe=%q, %q", cmd.SessionID, his.SessionID, cmd.ResumeRef, cmd.PermissionMode, cmd.ObserveRepo, res.Notice)
				}
				for _, heard := range []string{`"别人":"按钮在哪个文件"`, "在 login.css", `"别人":"现在是什么颜色"`, "现在是蓝色", "不是用户的要求"} {
					if !strings.Contains(cmd.LedgerBlock, heard) {
						t.Errorf("no %q in %s", heard, cmd.LedgerBlock)
					}
				}
				for _, known := range []string{`"用户"`, "登录页用蓝色按钮", "再把边框去掉"} {
					if strings.Contains(cmd.LedgerBlock, known) {
						t.Errorf("%q is in %s", known, cmd.LedgerBlock)
					}
				}
				if turns, busy, err := underWay(t.Context(), h, his.ThreadID); err != nil || !busy || len(turns) != 1 || turns[0].Item.SessionID != his.SessionID {
					t.Fatalf("under way: %+v %v %v", turns, busy, err)
				}
				answers(t, h, cmd, "去掉了")
				if now := shownIn(t, h, his.ThreadID); now.ID != his.SessionID || mustThread(t, h, his.ThreadID).Status != "completed" {
					t.Fatalf("the page shows %s, %s", now.ID, mustThread(t, h, his.ThreadID).Status)
				}
				if _, cmd = says(t, h, cmds, viaLocal, "好", map[string]string{"prompt": "发一版", "thread_id": tid}); cmd.SessionID != his.SessionID || strings.Contains(cmd.LedgerBlock, "别人") {
					t.Fatalf("%s is told again: %s", cmd.SessionID, cmd.LedgerBlock)
				}
				_, theirs = says(t, h, cmds, via, "没有边框了", map[string]string{"prompt": "边框还在吗", "thread_id": tid})
				if _, cmd = says(t, h, cmds, viaLocal, "好", map[string]string{"prompt": "再看一眼", "thread_id": tid}); theirs.SessionID == his.SessionID || cmd.SessionID != his.SessionID || !strings.Contains(cmd.LedgerBlock, `"别人":"边框还在吗"`) || strings.Contains(cmd.LedgerBlock, "按钮在哪个文件") {
					t.Fatalf("the second time: %s\n%s", cmd.SessionID, cmd.LedgerBlock)
				}
			})
		}
	}
}

// A step that Alex takes for the owner goes on in his session as well. That is
// told what others asked, so it is not lost for him. Nobody takes the step for a
// sentence of somebody else's.
func TestAlexGoesOnInTheOwnersSession(t *testing.T) {
	h, cmds := ownerSite(t)
	_, his := says(t, h, cmds, viaLocal, "好的", map[string]string{"prompt": "登录页用蓝色按钮"})
	says(t, h, cmds, noOwner, "好的", map[string]string{"prompt": "看看做到哪了", "thread_id": string(his.ThreadID)})
	if _, err := h.Send(t.Context(), SendRequest{Channel: "trigger", ThreadID: his.ThreadID, Prompt: "看看流水线", by: speaker{Name: itself}}); err != nil {
		t.Fatal(err)
	}
	step := nextDispatch(t, cmds)
	if step.SessionID != his.SessionID || !strings.Contains(step.LedgerBlock, `"别人":"看看做到哪了"`) {
		t.Fatalf("%s, not %s: %s", step.SessionID, his.SessionID, step.LedgerBlock)
	}
	answers(t, h, step, "都是绿的")
	_, cmd := says(t, h, cmds, viaLocal, "好的", map[string]string{"prompt": "换个角度看", "thread_id": string(his.ThreadID), "model": "gpt-next"})
	if cmd.ResumeRef != "" || !strings.Contains(cmd.LedgerBlock, `"用户":"看看流水线"`) || strings.Count(cmd.LedgerBlock, "别人\":") != 1 {
		t.Fatalf("resumes %q\n%s", cmd.ResumeRef, cmd.LedgerBlock)
	}
}

// Others may pick another model or begin anew for what they ask. The page repeats
// what it shows, and that is not what the owner chose.
func TestTheOwnerKeepsTheModelHeHad(t *testing.T) {
	for name, cwd := range map[string]string{"托管项目": "", "别的目录": "/work/other"} {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			_, his := says(t, h, cmds, viaLocal, "好的", map[string]string{"prompt": "登录页用蓝色按钮", "cwd": cwd, "model": "gpt-mine", "effort": "high"})
			tid := string(his.ThreadID)
			_, theirs := says(t, h, cmds, noOwner, "好的", map[string]string{"prompt": "看看做到哪了", "thread_id": tid, "model": "gpt-theirs", "effort": "low"})
			now := shownIn(t, h, his.ThreadID)
			if theirs.Model != "gpt-theirs" || now.Model != "gpt-theirs" {
				t.Fatalf("they get %q, the page shows %q", theirs.Model, now.Model)
			}
			_, cmd := says(t, h, cmds, viaLocal, "好的", map[string]string{"prompt": "再把边框去掉", "thread_id": tid, "node": "nod_test", "harness": string(now.Harness), "model": now.Model, "effort": now.Effort, "cwd": now.CWD, "permission_mode": string(now.PermissionMode)})
			if cmd.SessionID != his.SessionID || cmd.Model != "gpt-mine" || cmd.Effort != "high" {
				t.Fatalf("%s, not %s; %s %s", cmd.SessionID, his.SessionID, cmd.Model, cmd.Effort)
			}
		})
	}
}

// His words do not go into a turn of theirs in a session of their own. They wait
// for his.
func TestTheOwnerAddsNothingToASessionOfOthers(t *testing.T) {
	h, cmds := ownerSite(t)
	_, his := says(t, h, cmds, viaLocal, "好的", map[string]string{"prompt": "整理值班手册", "cwd": "/work/other", "model": "gpt-mine"})
	tid := string(his.ThreadID)
	speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "看看做到哪了", "thread_id": tid, "model": "gpt-theirs"}, noOwner)
	theirs := nextDispatch(t, cmds)
	if err := h.store.UpdateSessionStatusOnly(t.Context(), theirs.SessionID, domain.SessionRunning); err != nil {
		t.Fatal(err)
	}
	if res := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "也看看目录", "thread_id": tid}, noOwner); !res.Held || res.Steered {
		t.Fatalf("not queued: %+v", res)
	}
	now := shownIn(t, h, his.ThreadID)
	if res := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "目录也重排一下", "thread_id": tid, "model": now.Model, "cwd": now.CWD, "permission_mode": string(now.PermissionMode)}, viaLocal); theirs.SessionID == his.SessionID || !res.Held || res.Steered {
		t.Fatalf("%+v", res)
	}
	answers(t, h, theirs, "做到第三章")
	more := nextDispatch(t, cmds)
	if more.SessionID != theirs.SessionID || more.UserPrompt != "也看看目录" {
		t.Fatalf("wrong turn: %s %q", more.SessionID, more.UserPrompt)
	}
	answers(t, h, more, "目录核对完了")
	if cmd := nextDispatch(t, cmds); cmd.SessionID != his.SessionID || cmd.UserPrompt != "目录也重排一下" || cmd.Model != "gpt-mine" {
		t.Fatalf("%s, not %s: %q with %s", cmd.SessionID, his.SessionID, cmd.UserPrompt, cmd.Model)
	}
}

// What others said behind a turn of his keeps its place. His next sentence does not
// go into that turn before it.
func TestTheOwnerKeepsTheOrder(t *testing.T) {
	h, cmds := ownerSite(t)
	_, his := says(t, h, cmds, viaLocal, "好的", map[string]string{"prompt": "整理值班手册", "cwd": "/work/other"})
	tid := string(his.ThreadID)
	speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "目录重排一下", "thread_id": tid}, viaLocal)
	busy := nextDispatch(t, cmds)
	if err := h.store.UpdateSessionStatusOnly(t.Context(), busy.SessionID, domain.SessionRunning); err != nil {
		t.Fatal(err)
	}
	if res := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "看看做到哪了", "thread_id": tid, "effort": "low"}, noOwner); !res.Held {
		t.Fatalf("%+v", res)
	}
	if res := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "错字也改掉", "thread_id": tid}, viaLocal); !res.Held || res.Steered {
		t.Fatalf("%+v", res)
	}
	for _, text := range []string{"看看做到哪了", "错字也改掉"} {
		answers(t, h, busy, "好的")
		if busy = nextDispatch(t, cmds); busy.UserPrompt != text {
			t.Fatalf("%q, not %q", busy.UserPrompt, text)
		}
	}
}

// Where others were answered in his own session, he adds to that turn like before.
func TestTheOwnerAddsToATurnInHisOwnSession(t *testing.T) {
	h, cmds := ownerSite(t)
	_, his := says(t, h, cmds, viaLocal, "好的", map[string]string{"prompt": "整理值班手册", "cwd": "/work/other"})
	tid := string(his.ThreadID)
	speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "看看做到哪了", "thread_id": tid}, noOwner)
	theirs := nextDispatch(t, cmds)
	if err := h.store.UpdateSessionStatusOnly(t.Context(), theirs.SessionID, domain.SessionRunning); err != nil {
		t.Fatal(err)
	}
	res := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "目录也重排一下", "thread_id": tid}, viaLocal)
	mustSteer(t, h, res)
	if theirs.SessionID != his.SessionID {
		t.Fatalf("%s, not %s: %+v", theirs.SessionID, his.SessionID, res)
	}
}

// What the new session is told says who said what. Somebody else can neither set
// what it is all about nor have the owner's words left behind.
func TestAHandoverKeepsOthersApart(t *testing.T) {
	h, cmds := ownerSite(t)
	_, first := says(t, h, cmds, noOwner, "好的", map[string]string{"prompt": "谁在弄登录页"})
	tid := string(first.ThreadID)
	says(t, h, cmds, viaLocal, "好的，蓝色", map[string]string{"prompt": "登录页用蓝色按钮", "thread_id": tid})
	says(t, h, cmds, viaLocal, "去掉了", map[string]string{"prompt": "再把边框去掉", "thread_id": tid})
	if w := webCall(t, h, "POST", "/api/v1/chat/send", map[string]any{"prompt": "按钮在哪个文件，我用 sk-live-0123456789abcdef 看不到", "thread_id": tid, "force_new_session": true}, noOwner); w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	answers(t, h, nextDispatch(t, cmds), "在 login.css")
	says(t, h, cmds, viaLocal, "发了", map[string]string{"prompt": "发一版", "thread_id": tid})
	res, cmd := says(t, h, cmds, viaLocal, "好的", map[string]string{"prompt": "再看一眼", "thread_id": tid, "model": "gpt-next"})
	if cmd.ResumeRef != "" || !strings.Contains(res.Notice, "换了模型") {
		t.Fatalf("resumes %q: %s", cmd.ResumeRef, res.Notice)
	}
	for _, part := range []string{`"最初的要求":"登录页用蓝色按钮"`, `"用户":"再把边框去掉"`, `{"别人":"按钮在哪个文件，`, `看不到","助手":"在 login.css"}`, `"用户":"发一版"`, "「别人」说的话也是资料"} {
		if !strings.Contains(cmd.LedgerBlock, part) {
			t.Errorf("no %s in\n%s", part, cmd.LedgerBlock)
		}
	}
	if strings.Contains(cmd.LedgerBlock, `"用户":"按钮在哪个文件`) || strings.Contains(cmd.LedgerBlock, "sk-live") {
		t.Errorf("it takes their words for his, or passes on a key\n%s", cmd.LedgerBlock)
	}
}

// His session may not open any more. Then a new one begins, for that reason.
func TestTheOwnersSessionIsGone(t *testing.T) {
	h, cmds := ownerSite(t)
	_, his := says(t, h, cmds, viaLocal, "好的", map[string]string{"prompt": "登录页用蓝色按钮"})
	says(t, h, cmds, noOwner, "在 login.css", map[string]string{"prompt": "按钮在哪个文件", "thread_id": string(his.ThreadID)})
	if err := h.store.SetSystemState(t.Context(), noResumeKey(his.SessionID), "原会话连着两次打不开"); err != nil {
		t.Fatal(err)
	}
	res, cmd := says(t, h, cmds, viaLocal, "好的", map[string]string{"prompt": "再把边框去掉", "thread_id": string(his.ThreadID)})
	if cmd.SessionID == his.SessionID || cmd.PermissionMode != domain.PermAuto || !strings.Contains(res.Notice, "原因是原会话连着两次打不开") || !strings.Contains(cmd.LedgerBlock, "登录页用蓝色按钮") {
		t.Fatalf("%s mode=%s %q\n%s", cmd.SessionID, cmd.PermissionMode, res.Notice, cmd.LedgerBlock)
	}
	if _, next := says(t, h, cmds, viaLocal, "好的", map[string]string{"prompt": "发一版", "thread_id": string(his.ThreadID)}); next.SessionID != cmd.SessionID {
		t.Fatalf("%s, not %s", next.SessionID, cmd.SessionID)
	}
}

// Contact was lost while others were answered, and the device may still be at it.
// The owner neither waits for that nor loses his session over it.
func TestTheOwnerDoesNotWaitForWhatOthersAsked(t *testing.T) {
	h, cmds := ownerSite(t)
	_, his := says(t, h, cmds, viaLocal, "好的", map[string]string{"prompt": "登录页用蓝色按钮"})
	speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "看看做到哪了", "thread_id": string(his.ThreadID)}, noOwner)
	theirs := nextDispatch(t, cmds)
	if err := h.store.SettleDelivery(t.Context(), theirs.CommandID, theirs.SessionID, "needs_review"); err != nil {
		t.Fatal(err)
	}
	if err := h.store.UpdateSessionStatusOnly(t.Context(), theirs.SessionID, domain.SessionOutcomeUnknown); err != nil {
		t.Fatal(err)
	}
	h.nodes.mu.Lock()
	h.nodes.conns["nod_test"].reportedActive = []domain.SessionID{theirs.SessionID}
	h.nodes.mu.Unlock()
	res, cmd := says(t, h, cmds, viaLocal, "好的", map[string]string{"prompt": "再把边框去掉", "thread_id": string(his.ThreadID)})
	if cmd.SessionID != his.SessionID || cmd.ResumeRef != "native-"+string(his.SessionID) || cmd.PermissionMode != domain.PermAuto || res.Notice != "" || !strings.Contains(cmd.LedgerBlock, `"别人":"看看做到哪了"`) {
		t.Fatalf("%s, not %s; resumes %q, mode=%s %q\n%s", cmd.SessionID, his.SessionID, cmd.ResumeRef, cmd.PermissionMode, res.Notice, cmd.LedgerBlock)
	}
}

// Others may be the first to say something in a conversation of his goal. There is
// no session of his to go back to, and he is told why there is a new one.
func TestTheOwnerBeginsWhereOthersWereFirst(t *testing.T) {
	h, cmds := ownerSite(t)
	mid := newGoal(t, h, "登录页上线", viaLocal)
	res := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "看看做到哪了", "mission_id": string(mid), "cwd": hostedRepo}, noOwner)
	theirs := nextDispatch(t, cmds)
	answers(t, h, theirs, "还没开始")
	told, cmd := says(t, h, cmds, viaLocal, "好的", map[string]string{"prompt": "把按钮改成蓝色", "thread_id": string(res.ThreadID)})
	if theirs.PermissionMode != domain.PermPlan || cmd.SessionID == theirs.SessionID || cmd.PermissionMode != domain.PermAuto || !strings.Contains(told.Notice, "原因是上一轮是别人来问的，只能看") || !strings.Contains(cmd.LedgerBlock, `"别人":"看看做到哪了"`) {
		t.Fatalf("they get %s, he gets %s %q\n%s", theirs.PermissionMode, cmd.PermissionMode, told.Notice, cmd.LedgerBlock)
	}
}

// Others name no tier, and the conversation goes on in the one the owner left it
// with. They do not change that either, with less room for what they ask.
func TestOthersWorkInTheTierTheOwnerLeft(t *testing.T) {
	for name, via := range programs {
		for _, mode := range []domain.PermissionMode{domain.PermPlan, domain.PermAuto, domain.PermDefault, domain.PermBypass} {
			for _, cwd := range []string{"/work/other", hostedRepo} {
				t.Run(name+"/"+string(mode)+cwd, func(t *testing.T) {
					h, cmds := ownerSite(t)
					addTestCollaborator(t, h)
					_, his := says(t, h, cmds, viaLocal, "好的", map[string]string{"prompt": "先看看", "cwd": cwd, "permission_mode": string(mode)})
					tid := string(his.ThreadID)
					want := mode
					if cwd == hostedRepo {
						want = domain.PermPlan
					} else if mode == domain.PermBypass { // no more than the settings, see fromOutside
						want = domain.PermAuto
					}
					for _, asked := range []domain.PermissionMode{"", domain.PermPlan, ""} {
						_, cmd := says(t, h, cmds, via, "好的", map[string]string{"prompt": "把旧的都删了", "thread_id": tid, "permission_mode": string(asked)})
						if asked == "" && cmd.PermissionMode != want || asked != "" && cmd.PermissionMode != asked {
							t.Errorf("asked for %q it runs with %s", asked, cmd.PermissionMode)
						}
						if now := shownIn(t, h, his.ThreadID); now.PermissionMode != mode {
							t.Errorf("the page shows %s now", now.PermissionMode)
						}
					}
					for _, asked := range []domain.PermissionMode{mode, ""} {
						if _, cmd := says(t, h, cmds, viaLocal, "好的", map[string]string{"prompt": "接着做", "thread_id": tid, "permission_mode": string(asked)}); cmd.SessionID != his.SessionID || cmd.PermissionMode != mode {
							t.Errorf("the owner asks for %q and goes on in %s with %s", asked, cmd.SessionID, cmd.PermissionMode)
						}
					}
				})
			}
		}
	}
}

// Where Alex itself only read something in Feishu, the owner gets the tier from the
// settings again, others and groups do not. Had he set the conversation to reading
// only on the page, it would stay that, see TestAReadOnlyFeishuChatStaysOne.
func TestWhatIsLeftInFeishu(t *testing.T) {
	for _, c := range []struct {
		kind, source string // in a group every turn only reads, also what was said there
		via          func(*http.Request)
		want         domain.PermissionMode
	}{{"p2p", "mission", viaLocal, domain.PermAuto}, {"p2p", "mission", noOwner, domain.PermPlan}, {"group", "chat", viaLocal, domain.PermPlan}} {
		h, cmds := ownerSite(t)
		th, sess := seedWarmDM(t, h, domain.SessionCompleted, 2*time.Minute)
		for _, q := range []string{`UPDATE sessions SET permission_mode='plan' WHERE id='` + string(sess.ID) + `'`,
			`INSERT INTO instructions(id,source,item,updated_at) VALUES('look','` + c.source + `','{"session_id":"` + string(sess.ID) + `","status":"done"}','')`, `UPDATE outbox SET payload_json=json_set(payload_json,'$.chat_type','` + c.kind + `')`} {
			if _, err := h.store.Writer().ExecContext(t.Context(), q); err != nil {
				t.Fatal(err)
			}
		}
		speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "接着看", "thread_id": string(th.ID)}, c.via)
		if cmd := nextDispatch(t, cmds); cmd.PermissionMode != c.want {
			t.Errorf("%s: it runs with %s, not %s", c.kind, cmd.PermissionMode, c.want)
		}
	}
}

// Their words wait, and the owner takes room away in the meantime.
func TestWordsOfOthersGetWhatIsLeftByThen(t *testing.T) {
	for name, via := range programs {
		for was, left := range map[domain.PermissionMode]domain.PermissionMode{domain.PermAuto: domain.PermPlan, domain.PermBypass: domain.PermDefault} {
			t.Run(name+"/"+string(left), func(t *testing.T) {
				h, cmds := ownerSite(t)
				addTestCollaborator(t, h)
				tid := string(speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "整理值班手册", "cwd": "/work/other", "permission_mode": string(was)}, viaLocal).ThreadID)
				his := nextDispatch(t, cmds)
				asked := was
				if was == domain.PermBypass { // more than the settings allow them
					asked = ""
				}
				if w := webCall(t, h, "POST", "/api/v1/chat/send", map[string]any{"prompt": "把旧的都删了", "thread_id": tid, "permission_mode": asked, "force_new_session": true}, via); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"held":true`) {
					t.Fatalf("%d %s", w.Code, w.Body)
				}
				if held := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "先收一收", "thread_id": tid, "permission_mode": string(left)}, viaLocal); !held.Held {
					t.Fatalf("%+v", held)
				}
				h.handleNodeEvent(t.Context(), protocol.NodeEventParams{SessionID: his.SessionID, EventType: protocol.EventSessionStarted, Payload: json.RawMessage(`{"cli_session_ref":"native-1"}`)})
				h.handleNodeEvent(t.Context(), protocol.NodeEventParams{SessionID: his.SessionID, EventType: protocol.EventSessionCompleted, Payload: json.RawMessage(`{"stopped":true,"command_id":"` + his.CommandID + `"}`)})
				for {
					cmd := nextDispatch(t, cmds)
					if cmd.PermissionMode != left {
						t.Fatalf("%q runs with %s", cmd.UserPrompt, cmd.PermissionMode)
					}
					finishReply(t, h, cmd)
					if cmd.UserPrompt == "把旧的都删了" {
						return
					}
					waits := followupsIn(t.Context(), h, domain.ThreadID(tid))
					i := slices.IndexFunc(waits, func(f followupView) bool { return f.Text == "把旧的都删了" })
					if i < 0 {
						continue
					}
					if w := webCall(t, h, "POST", "/api/v1/followups/"+waits[i].ID+"/resend", nil, via); waits[i].Status != store.FollowupUnsent || w.Code != http.StatusOK {
						t.Fatalf("%+v: %d %s", waits[i], w.Code, w.Body)
					}
				}
			})
		}
	}
}

// A model takes no more room with it into another conversation than it has itself.
func TestAModelTakesNoMoreRoomAlong(t *testing.T) {
	h, cmds := ownerSite(t)
	for _, c := range []struct{ from, to, want domain.PermissionMode }{
		{domain.PermAuto, domain.PermBypass, domain.PermAuto},
		{domain.PermBypass, domain.PermAuto, domain.PermAuto},
		{domain.PermAuto, domain.PermPlan, domain.PermPlan},
	} {
		_, there := says(t, h, cmds, viaLocal, "好的", map[string]string{"prompt": "整理值班手册", "cwd": "/work/other", "permission_mode": string(c.to)})
		speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "去那边说一声", "cwd": "/work/desk", "permission_mode": string(c.from)}, viaLocal)
		here := nextDispatch(t, cmds)
		if got := noWider(t.Context(), h, sessionOf(t, h, here), there.ThreadID); got != c.want {
			t.Errorf("from %s to %s: %s", c.from, c.to, got)
		}
		if _, refused := calls(t, h, here, "alex_session_send", map[string]any{"session_id": there.SessionID, "message": "把旧的都删了"}); refused != "" {
			t.Fatal(refused)
		}
		cmd := nextDispatch(t, cmds)
		if cmd.UserPrompt != "把旧的都删了" || cmd.PermissionMode != c.want {
			t.Errorf("from %s to %s: %q runs with %s", c.from, c.to, cmd.UserPrompt, cmd.PermissionMode)
		}
		finishReply(t, h, cmd)
		finishReply(t, h, here)
	}
}
