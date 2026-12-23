package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// The owner with a phone browser, a Feishu chat with Alex, and one device at
// home. The test moves the clock on by hand. It also runs by itself, because the
// store writes the real time down, and a slow machine takes some.
type awayRig struct {
	*testing.T
	h      *Hub
	mock   *mockFeishuOpenAPI
	n      *ownerNotices
	passed atomic.Int64
}

func (r *awayRig) now() time.Time          { return time.Now().UTC().Add(time.Duration(r.passed.Load())) }
func (r *awayRig) forward(d time.Duration) { r.passed.Add(int64(d)) }

func newAwayRig(t *testing.T) *awayRig {
	t.Helper()
	r := &awayRig{T: t, mock: newMockFeishuOpenAPI(t)}
	h, cli := setupFeishuLiveHub(t, r.mock, true)
	t.Cleanup(func() { h.StopFeishu(t.Context()) })
	h.publicHubURL = "" // only the domain the owner logs in at is known
	h.cfg.PrivateWeb = privateTestHub(t).cfg.PrivateWeb
	h.feishuMgr.activeClient = cli
	h.SetClock(r.now)
	r.h, r.n = h, &ownerNotices{hub: h}
	return r
}

// started is an Alex that has been sending notices for a while.
func started(t *testing.T) *awayRig {
	t.Helper()
	r := newAwayRig(t)
	r.wait(0)
	return r
}

func (r *awayRig) wait(d time.Duration) {
	r.Helper()
	r.forward(d)
	r.n.tick(r.Context())
}

// restart replaces the Hub process. The devices reconnect, memory is gone.
func (r *awayRig) restart() {
	r.Helper()
	h := New(r.h.store, r.h.vault, r.h.cfg)
	h.SetClock(r.now)
	if device := r.h.nodes.conn("nod_test"); device != nil {
		h.nodes.attachConn("nod_test", device)
	}
	h.feishuMgr.activeClient, h.feishuClient = r.h.feishuMgr.activeClient, r.h.feishuClient
	r.h, r.n = h, &ownerNotices{hub: h}
	takeUpReplies(r.Context(), h)
	if _, err := h.DrainOutboxOnce(r.Context()); err != nil {
		r.Fatal(err)
	}
	r.wait(0)
}

// online takes the Feishu connection away or brings it back.
func (r *awayRig) online(on bool) {
	cli, _ := r.h.feishuClient.(*OpenLarkFeishuClient)
	if !on {
		cli = nil
	}
	r.h.feishuMgr.activeClient = cli
}

func (r *awayRig) web(method, path string, body any) *httptest.ResponseRecorder {
	r.Helper()
	raw, _ := json.Marshal(body)
	return peerCall(r.h, method, path, string(raw), "192.0.2.10:8443", func(req *http.Request) {
		req.Host = "alex.example.org"
		req.Header.Set("X-Forwarded-Proto", "https")
		req.Header.Set("Origin", "https://alex.example.org")
		req.Header.Set("X-Alex-Web", "1")
		req.AddCookie(&http.Cookie{Name: ownerCookieName, Value: "session-primary"})
	})
}

// say sends a message from the phone browser, into a new conversation when tid is empty.
func (r *awayRig) say(tid domain.ThreadID, prompt string) SendResult {
	r.Helper()
	w := r.web("POST", "/api/v1/chat/send", map[string]any{"prompt": prompt, "thread_id": tid, "node": "TestNode", "harness": "codex"})
	var res SendResult
	if err := json.Unmarshal(w.Body.Bytes(), &res); w.Code != http.StatusOK || err != nil {
		r.Fatalf("send %q: %d %s", prompt, w.Code, w.Body.String())
	}
	return res
}

// dm sends a message to Alex in the owner's own Feishu chat.
func (r *awayRig) dm(msgID, text string) SendResult {
	r.Helper()
	res, err := r.h.HandleFeishuInbound(r.Context(), FeishuInboundEvent{
		MessageID: msgID, ChatID: "oc_owner", ChatType: "p2p", SenderID: "ou_owner", MsgType: "text", Text: text,
		ownerBinding: feishuOwnerBinding(r.h.GetFeishuConfig(r.Context())),
	})
	if err != nil {
		r.Fatal(err)
	}
	return res
}

// device reports something about the turn that is running in res.
func (r *awayRig) device(res SendResult, kind string, payload map[string]any) {
	r.Helper()
	var command string
	if err := r.h.store.Reader().QueryRowContext(r.Context(), `SELECT id FROM instructions WHERE session_id=? ORDER BY rowid DESC LIMIT 1`, res.SessionID).Scan(&command); err != nil {
		r.Fatal(err)
	}
	payload["command_id"] = command
	raw, _ := json.Marshal(payload)
	if err := r.h.processNodeEvent(r.Context(), protocol.NodeEventParams{SessionID: res.SessionID, EventType: kind, Payload: raw}); err != nil {
		r.Fatal(err)
	}
}

func (r *awayRig) ask(res SendResult, id, command string) {
	r.Helper()
	body, _ := json.Marshal(map[string]string{"command": command})
	r.device(res, protocol.EventApprovalRequested, map[string]any{"approval_id": id, "payload": string(body)})
}

func (r *awayRig) fail(res SendResult, class domain.ErrorClass, message string) {
	r.Helper()
	r.device(res, protocol.EventSessionError, map[string]any{"error_class": class, "message": message})
}

func (r *awayRig) finish(res SendResult) {
	r.Helper()
	r.device(res, protocol.EventSessionCompleted, map[string]any{})
}

// settled waits until nothing in Feishu is left to answer, and checks what the
// owner reads below a message then.
func (r *awayRig) settled(id, want string) {
	r.Helper()
	waitForCondition(r.T, 3*time.Second, func() bool { return len(pendingRows(r.T, r.h)) == 0 }, "every message to be answered")
	if got := r.mock.under(id); !strings.Contains(got, want) {
		r.Errorf("under %s: %q, want %q", id, got, want)
	}
}

func (r *awayRig) tap(id, decision string) *callback.CardActionTriggerResponse {
	r.Helper()
	resp, err := r.h.handleFeishuCardAction(r.Context(), &callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
		Operator: &callback.Operator{OpenID: "ou_owner"},
		Action:   &callback.CallBackAction{Value: map[string]any{"action": "approval_resolve", "approval_id": id, "decision": decision}},
	}})
	if err != nil {
		r.Fatal(err)
	}
	return resp
}

// readable turns the request body of a card call back into the card.
func readable(body string) string {
	var msg struct{ Content string }
	var card any
	if json.Unmarshal([]byte(body), &msg) != nil || json.Unmarshal([]byte(msg.Content), &card) != nil {
		return ""
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(card)
	return out.String()
}

// cards lists what the owner found in the private chat, outside of replies.
func (r *awayRig) cards() (out []string) {
	for _, c := range r.mock.snapshotCalls() {
		if c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/messages" && strings.Contains(c.Query, "receive_id_type=open_id") && strings.Contains(c.Body, `"ou_owner"`) {
			out = append(out, readable(c.Body))
		}
	}
	return out
}

// want checks the number of cards so far and what the last one says.
func (r *awayRig) want(n int, says ...string) {
	r.Helper()
	got := r.cards()
	if len(got) != n {
		r.Fatalf("the owner got %d private cards, want %d:\n%s", len(got), n, strings.Join(got, "\n"))
	}
	for _, s := range says {
		if !strings.Contains(got[n-1], s) {
			r.Errorf("the card does not say %q:\n%s", s, got[n-1])
		}
	}
}

func (r *awayRig) rows() (out []domain.OutboxEntry) {
	r.Helper()
	all, err := r.h.store.ListOutbox(r.Context(), "")
	if err != nil {
		r.Fatal(err)
	}
	for _, o := range all {
		if strings.HasPrefix(o.IdempotencyKey, "notice-") {
			out = append(out, o)
		}
	}
	return out
}

func linkTo(res SendResult) string {
	return "https%3A%2F%2Falex.example.org%2Fc%2F" + string(res.ThreadID)
}

func TestFeishuTellsOwnerAboutWebApproval(t *testing.T) {
	r := started(t)
	res := r.say("", "把发布分支推上去")
	r.ask(res, "apr_push", "git push origin main")
	r.wait(44 * time.Second)
	r.want(0)
	r.wait(2 * time.Second)
	r.want(1, "git push origin main", "TestNode", "把发布分支推上去", linkTo(res), "批准")
	r.wait(time.Minute)
	r.restart()
	r.wait(time.Minute)
	r.want(1)

	if resp := r.tap("apr_push", "approve"); resp.Toast == nil || resp.Toast.Type != "success" {
		t.Fatalf("approving from the private card: %+v", resp)
	}
	if s, _ := r.h.store.GetSession(t.Context(), res.SessionID); s.Status != domain.SessionRunning {
		t.Fatalf("the task is %s after the approval", s.Status)
	}
	if list, _ := r.h.store.ListApprovals(t.Context(), "pending"); len(list) != 0 {
		t.Fatalf("still waiting on the page: %+v", list)
	}
	r.wait(time.Minute)
	r.want(1)
}

func TestFeishuPrivateCardFollowsAnswerOnThePage(t *testing.T) {
	r := started(t)
	r.ask(r.say("", "把发布分支推上去"), "apr_page", "git push origin main")
	r.wait(50 * time.Second)
	r.want(1)
	if w := r.web("POST", "/api/v1/approvals/apr_page/resolve", map[string]any{"approved": true}); w.Code != http.StatusOK {
		t.Fatalf("approve on the page: %d %s", w.Code, w.Body.String())
	}
	waitForCondition(t, 3*time.Second, func() bool { return r.lastPatch() != "" }, "private card updated")
	if card := r.lastPatch(); !strings.Contains(card, "已批准") || strings.Contains(card, "approval_resolve") {
		t.Fatalf("private card after the answer: %s", card)
	}
}

// lastPatch is what the card that was sent before shows now.
func (r *awayRig) lastPatch() (card string) {
	for _, c := range r.mock.snapshotCalls() {
		if c.Method == http.MethodPatch && strings.Contains(c.Path, "/im/v1/messages/") {
			card = readable(c.Body)
		}
	}
	return card
}

// The owner approved and put the phone away. The device never came back for it.
func TestFeishuSaysAnApprovedStepNeverRan(t *testing.T) {
	const page, feishu = "on the page", "in Feishu"
	for _, by := range []string{page, feishu} {
		t.Run(by, func(t *testing.T) {
			r := started(t)
			res := r.say("", "把发布分支推上去")
			r.ask(res, "apr_late", "git push origin main")
			r.wait(50 * time.Second)
			r.want(1)
			away := r.h.nodes.conn("nod_test")
			r.h.nodes.detachConn("nod_test", away)
			if by == page {
				r.web("POST", "/api/v1/approvals/apr_late/resolve", map[string]any{"approved": true})
				waitForCondition(t, 3*time.Second, func() bool { return strings.Contains(r.lastPatch(), "设备回来后执行") }, "card shows the approval")
			} else if resp := r.tap("apr_late", "approve"); resp.Toast == nil || !strings.Contains(resp.Toast.Content, "设备回来后执行") {
				t.Fatalf("approve in Feishu: %+v", resp)
			}
			r.wait(time.Hour)
			r.want(1)

			r.forward(12 * time.Hour)
			r.h.expireApprovals(t.Context())
			waitForCondition(t, 3*time.Second, func() bool { return strings.Contains(r.lastPatch(), "已失效") }, "card says it is void")
			if card := r.lastPatch(); !strings.Contains(card, "没等到设备确认就过期了") || strings.Contains(card, "已批准") {
				t.Fatalf("the old card: %s", card)
			}
			r.wait(10 * time.Second)
			r.want(2, "没有执行", "git push origin main", "把发布分支推上去", "TestNode", linkTo(res))
			r.restart()
			r.wait(time.Hour)
			r.want(2)
		})
	}
}

// The answer was on its way when the computer restarted. A card for the stop itself follows, so one is enough.
func TestFeishuCardOfAnAnswerLostInARestart(t *testing.T) {
	r := started(t)
	res := r.say("", "把发布分支推上去")
	r.ask(res, "apr_lost", "git push origin main")
	r.wait(50 * time.Second)
	r.h.nodes.detachConn("nod_test", r.h.nodes.conn("nod_test"))
	r.tap("apr_lost", "approve")
	sess, err := r.h.store.GetSession(t.Context(), res.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	r.h.reconcileSingleOrphan(t.Context(), sess, "node reconnected without this active session")
	waitForCondition(t, 3*time.Second, func() bool { return strings.Contains(r.lastPatch(), "已失效") }, "card says it is void")
	if card := r.lastPatch(); !strings.Contains(card, "请先核对") {
		t.Fatalf("the old card: %s", card)
	}
	r.wait(time.Hour)
	r.want(2, "已停下", "核对")
}

func TestFeishuNoCardWhenAnsweredInTime(t *testing.T) {
	r := started(t)
	r.ask(r.say("", "把发布分支推上去"), "apr_quick", "git push origin main")
	r.wait(20 * time.Second)
	r.web("POST", "/api/v1/approvals/apr_quick/resolve", map[string]any{"approved": false})
	r.wait(time.Minute)
	r.want(0)
}

// One turn can stop at two steps at once. Answering one leaves the other waiting.
func TestFeishuTellsOwnerAboutTheOtherApproval(t *testing.T) {
	for _, outage := range []bool{false, true} {
		r := started(t)
		res := r.say("", "把发布分支推上去")
		r.ask(res, "apr_one", "git push origin main")
		r.ask(res, "apr_two", "rm -rf build")
		r.online(!outage)
		r.wait(20 * time.Second)
		if outage {
			r.wait(time.Minute)
		}
		if w := r.web("POST", "/api/v1/approvals/apr_one/resolve", map[string]any{"approved": true}); w.Code != http.StatusOK {
			t.Fatalf("approve: %d %s", w.Code, w.Body.String())
		}
		r.wait(10 * time.Second)
		r.online(true)
		r.wait(30 * time.Second)
		r.want(1, "rm -rf build", "批准")
		r.sees("把发布分支推上去", "已发到飞书", false)
		if resp := r.tap("apr_two", "approve"); resp.Toast == nil || resp.Toast.Type != "success" {
			t.Fatalf("approving the other one: %+v", resp)
		}
		r.wait(time.Minute)
		r.want(1)
	}
}

// Approving these changes nothing yet, so they must not buzz the phone.
func TestFeishuNoCardForRequestsWithoutConsequence(t *testing.T) {
	r := started(t)
	res := r.say("", "看看要不要合并")
	args, _ := json.Marshal(map[string]string{"kind": "plan_confirm", "summary": "要不要现在合并"})
	r.h.gateway.Handle(t.Context(), protocol.MCPProxyRequest{SessionID: res.SessionID, NodeID: "nod_test", ToolName: "alex_approval_request", Arguments: args})
	if _, err := r.h.store.CreateApproval(t.Context(), domain.Approval{ThreadID: res.ThreadID, SessionID: res.SessionID, NodeID: "nod_test", Kind: ApprovalKindRSIProposal, Payload: `{"title":"Raise budget"}`, CreatedAt: r.now()}); err != nil {
		t.Fatal(err)
	}
	if list, _ := r.h.store.ListApprovals(t.Context(), "pending"); len(list) != 2 {
		t.Fatalf("setup: %+v", list)
	}
	r.wait(2 * time.Minute)
	r.want(0)
	// The same turn then stops at a real one. Answering the tool's request leaves that one waiting.
	r.ask(res, "apr_real", "git push origin main")
	for _, a := range must(r.h.store.ListApprovals(t.Context(), "pending")) {
		if a.Payload == "要不要现在合并" {
			if w := r.web("POST", "/api/v1/approvals/"+string(a.ID)+"/resolve", map[string]any{"approved": true}); w.Code != http.StatusOK {
				t.Fatalf("answer the tool: %d %s", w.Code, w.Body.String())
			}
		}
	}
	r.wait(2 * time.Minute)
	r.want(1, "git push origin main")
}

func TestFeishuTellsOwnerWhyWorkStopped(t *testing.T) {
	quota := "模型限流，或额度用完了"
	for _, tc := range []struct {
		class     domain.ErrorClass
		why, next string
	}{
		{domain.ErrRateLimit, quota, "换个模型"},
		{domain.ErrQuotaExhaust, "额度用完了", "换个模型"},
		{"no_credit", "账户余额不足", "先充值"},
		{domain.ErrAuthInvalid, "登录失效", "重新登录"},
		{domain.ErrAPI5xx, "模型服务出错", "说「继续」"},
		{domain.ErrTimeout, "太久没有回应", "说「继续」"},
		{domain.ErrProtocol, "执行器报了错", "说「继续」"},
		{"device lost", "设备中途断开", "核对"},
	} {
		t.Run(string(tc.class), func(t *testing.T) {
			r := started(t)
			res := r.say("", "整理这周的账单")
			if tc.class == "device lost" {
				sess, _ := r.h.store.GetSession(t.Context(), res.SessionID)
				r.h.reconcileSingleOrphan(t.Context(), sess, "node reconnected without this active session")
			} else {
				r.fail(res, tc.class, "upstream said no, key sk-proj-abcdefghijklmnopqrstuvwxyz0123456789")
			}
			r.wait(30 * time.Second)
			r.want(0)
			r.wait(20 * time.Second)
			r.want(1, "整理这周的账单", tc.why, "下一步", tc.next, "TestNode", linkTo(res))
			if card := r.cards()[0]; strings.Contains(card, string(tc.class)) || strings.Contains(card, "abcdefghijklmnopqrstuvwxyz") {
				t.Errorf("internal words or a key on the card: %s", card)
			}
			r.wait(10 * time.Minute)
			r.restart()
			r.wait(24 * time.Hour)
			r.want(1)
		})
	}
}

func TestFeishuNoCardWhenOwnerStopsTheWork(t *testing.T) {
	for _, reboot := range []bool{false, true} {
		r := started(t)
		res := r.say("", "整理这周的账单")
		if w := r.web("POST", "/api/v1/threads/"+string(res.ThreadID)+"/interrupt", map[string]any{"session_id": res.SessionID}); w.Code != http.StatusOK {
			t.Fatalf("stop: %d %s", w.Code, w.Body.String())
		}
		if reboot {
			r.restart()
		}
		r.fail(res, domain.ErrProtocol, "interrupted")
		r.wait(5 * time.Minute)
		r.want(0)
	}
}

func TestFeishuConversationIsNotRepeatedInPrivate(t *testing.T) {
	r := started(t)
	res := r.dm("om_bill", "整理这周的账单")
	r.ask(res, "apr_here", "git push origin main")
	waitForCondition(t, 3*time.Second, func() bool {
		rows := r.rows()
		return len(rows) == 1 && rows[0].Status == "sent"
	}, "the request is shown in the conversation")
	r.wait(2 * time.Minute)
	r.want(0)
	r.tap("apr_here", "approve")

	r.fail(res, domain.ErrAPI5xx, "503")
	waitForCondition(t, 3*time.Second, func() bool {
		for _, o := range must(r.h.store.ListOutbox(t.Context(), "sent")) {
			if o.IdempotencyKey == "feishu-reply-om_bill" {
				return true
			}
		}
		return false
	}, "the failure is shown in the conversation")
	r.wait(2 * time.Minute)
	r.want(0)
}

// After a restart the conversation still shows what happens next.
func TestFeishuConversationCutOffByRestart(t *testing.T) {
	r := started(t)
	res := r.dm("om_cut", "整理这周的账单")
	r.restart()
	r.ask(res, "apr_cut", "git push origin main")
	waitForCondition(t, 3*time.Second, func() bool {
		rows := r.rows()
		return len(rows) == 1 && rows[0].Status == "sent" && slices.ContainsFunc(r.mock.snapshotCalls(), func(c mockFeishuCall) bool {
			return strings.HasSuffix(c.Path, "/reply") && strings.Contains(c.Body, "git push origin main")
		})
	}, "the request in the conversation")
	r.wait(50 * time.Second)
	r.tap("apr_cut", "approve")
	r.fail(res, domain.ErrAPI5xx, "503")
	r.settled("om_cut", "没做完：模型服务出错")
	r.wait(5 * time.Minute)
	r.want(0) // all of it was told in the conversation
}

// The owner taps 重试 on the failed answer. A restart then loses the card that shows the new attempt.
func TestFeishuRetryCutOffByRestart(t *testing.T) {
	for _, works := range []bool{true, false} {
		r := started(t)
		first := r.dm("om_again", "整理这周的账单")
		r.fail(first, domain.ErrAPI5xx, "503")
		shown := func() bool {
			return len(must(r.h.store.ListOutbox(t.Context(), "sent"))) == 1
		}
		waitForCondition(t, 3*time.Second, shown, "the failure is shown in the conversation")
		r.wait(time.Minute)
		r.want(0)
		resp, err := r.h.handleFeishuCardAction(t.Context(), &callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
			Operator: &callback.Operator{OpenID: "ou_owner"},
			Action:   &callback.CallBackAction{Value: map[string]any{"action": "retry", "thread_id": string(first.ThreadID)}},
			Context:  &callback.Context{OpenMessageID: "om_failed_card", OpenChatID: "oc_owner"},
		}})
		if err != nil || resp.Toast == nil || resp.Toast.Type != "success" {
			t.Fatalf("retry: %+v %v", resp, err)
		}
		again := SendResult{ThreadID: first.ThreadID, SessionID: must(r.h.store.GetLatestSessionByThread(t.Context(), first.ThreadID)).ID}
		r.restart()
		if works {
			r.device(again, protocol.EventAssistantMessage, map[string]any{"text": "账单整理好了"})
			r.finish(again)
			r.settled("om_failed_card", "账单整理好了")
			r.wait(5 * time.Minute)
			r.want(0)
		} else {
			r.fail(again, domain.ErrAPI5xx, "503")
			r.settled("om_failed_card", "没做完：模型服务出错")
			r.wait(5 * time.Minute)
			r.want(0) // said once is enough
		}
		binding := feishuOwnerBinding(r.h.GetFeishuConfig(t.Context()))
		if list, err := r.h.store.ListFeishuThreads(t.Context(), "oc_owner", "p2p", "", binding, 5); err != nil || len(list) != 1 {
			t.Errorf("「继续」 no longer finds the conversation: %+v %v", list, err)
		}
	}
}

func TestFeishuGroupsStayOutOfPrivateChat(t *testing.T) {
	r := started(t)
	cfg := r.h.GetFeishuConfig(t.Context())
	cfg.AllowedChatIDs = []string{"oc_team"}
	if _, err := r.h.UpdateFeishuConfig(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	for i, sender := range []string{"ou_owner", "ou_colleague"} {
		ev := FeishuInboundEvent{ChatType: "group", ChatID: "oc_team", SenderID: sender, IsMention: true, MessageID: fmt.Sprintf("om_ext_%d", i), MsgType: "text", Text: "帮我推一下"}
		res, err := r.h.HandleFeishuInbound(t.Context(), ev)
		if err != nil {
			t.Fatal(err)
		}
		r.restart()
		r.ask(res, fmt.Sprintf("apr_ext_%d", i), "git push origin main")
		r.wait(2 * time.Minute)
		r.web("POST", fmt.Sprintf("/api/v1/approvals/apr_ext_%d/resolve", i), map[string]any{"approved": true})
		r.fail(res, domain.ErrAPI5xx, "503")
		r.wait(2 * time.Minute)
	}
	r.want(0)
}

func TestFeishuScheduledTaskReportsItsFirstFailureOnly(t *testing.T) {
	r := started(t)
	w := r.web("POST", "/api/v1/triggers", map[string]any{"name": "晨报", "kind": "interval", "schedule_expr": "1h", "prompt": "写一份晨报", "target_node": "TestNode", "enabled": true})
	var tr domain.Trigger
	if err := json.Unmarshal(w.Body.Bytes(), &tr); w.Code != http.StatusOK || err != nil {
		t.Fatalf("create the task: %d %s", w.Code, w.Body.String())
	}
	run := func() SendResult {
		t.Helper()
		r.forward(time.Hour)
		if n := r.h.TickTriggers(t.Context()); n != 1 {
			got, _ := r.h.store.GetTrigger(t.Context(), tr.ID)
			t.Fatalf("%d tasks started: %s", n, got.LastError)
		}
		list, err := r.h.store.ListSessionsByStatus(t.Context(), domain.SessionRunning)
		if err != nil || len(list) != 1 {
			t.Fatalf("running: %+v %v", list, err)
		}
		return SendResult{SessionID: list[0].ID, ThreadID: list[0].ThreadID}
	}
	first := run()
	r.fail(first, domain.ErrQuotaExhaust, "usage limit reached")
	r.wait(time.Minute)
	r.want(1, "晨报", "额度", "不再重复提醒", linkTo(first))
	for range 5 {
		r.fail(run(), domain.ErrQuotaExhaust, "usage limit reached")
		r.wait(time.Minute)
	}
	r.restart()
	r.wait(time.Minute)
	r.want(1)
	r.finish(run())
	r.wait(time.Minute)
	r.want(1)
	r.fail(run(), domain.ErrAPI5xx, "503")
	r.wait(time.Minute)
	r.want(2, "晨报", "模型服务出错")
	r.finish(run())
	r.online(false)
	r.fail(run(), domain.ErrAPI5xx, "503")
	r.wait(time.Minute)
	r.finish(run()) // works again before Feishu is back
	r.online(true)
	r.wait(time.Minute)
	r.want(2)
}

func TestFeishuRetriesDoNotBuzzAgain(t *testing.T) {
	r := started(t)
	res := r.say("", "整理这周的账单")
	r.fail(res, domain.ErrAPI5xx, "503")
	r.wait(20 * time.Second)
	res = r.say(res.ThreadID, "整理这周的账单") // the owner is still there and tries again
	r.wait(time.Minute)
	r.want(0)
	r.fail(res, domain.ErrAPI5xx, "503")
	r.wait(time.Minute)
	r.want(1)
	for range 3 {
		res = r.say(res.ThreadID, "整理这周的账单")
		r.fail(res, domain.ErrAPI5xx, "503")
		r.wait(time.Minute)
	}
	r.want(1)
	res = r.say(res.ThreadID, "那先整理上周的") // another request, another answer
	r.fail(res, domain.ErrAPI5xx, "503")
	r.wait(time.Minute)
	r.want(2)
	r.finish(r.say(res.ThreadID, "继续"))
	res = r.say(res.ThreadID, "整理这周的账单")
	r.fail(res, domain.ErrAPI5xx, "503")
	r.wait(time.Minute)
	r.want(3)
}

// Alex moves a rate-limited task to another model by itself.
func TestFeishuNoCardWhileAnotherModelTakesOver(t *testing.T) {
	r := started(t)
	if err := r.h.store.UpsertNode(t.Context(), domain.Node{ID: "nod_test", Name: "TestNode", Status: domain.NodeOnline, Harnesses: []domain.NodeHarness{
		{Harness: domain.HarnessCodex, Status: "ready", Capabilities: map[string]any{"asks": true}}, {Harness: domain.HarnessCC, Status: "ready", Capabilities: map[string]any{"asks": true}},
	}}); err != nil {
		t.Fatal(err)
	}
	var res SendResult
	w := r.web("POST", "/api/v1/chat/send", map[string]any{"prompt": "整理这周的账单", "tier": "workhorse"})
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatalf("send: %d %s", w.Code, w.Body.String())
	}
	r.fail(res, domain.ErrRateLimit, "429")
	next, err := r.h.store.GetLatestSessionByThread(t.Context(), res.ThreadID)
	if err != nil || next.ID == res.SessionID || next.Status != domain.SessionRunning {
		t.Fatalf("setup, nothing took over: %+v %v", next, err)
	}
	r.wait(time.Hour)
	r.want(0)
	r.fail(SendResult{SessionID: next.ID}, domain.ErrRateLimit, "429")
	r.wait(time.Minute)
	r.want(1, "整理这周的账单", "额度")
}

func TestFeishuRestoredBackupStaysQuiet(t *testing.T) {
	r := started(t)
	r.say("", "备份时还在跑的事")
	dir := t.TempDir()
	if err := r.h.store.Backup(t.Context(), filepath.Join(dir, "backup.db")); err != nil {
		t.Fatal(err)
	}
	st, err := store.Restore(t.Context(), filepath.Join(dir, "backup.db"), filepath.Join(dir, "new", "alex.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	r.h.store = st
	r.forward(24 * time.Hour) // the new computer comes up a day later
	r.restart()
	r.wait(time.Hour)
	r.want(0)
}

func TestFeishuManyAtOnceShareOneCard(t *testing.T) {
	for _, n := range []int{3, 4} {
		r := started(t)
		var all []string
		for i := range n {
			res := r.say("", fmt.Sprintf("第%d件事", i+1))
			if i == 0 {
				r.ask(res, "apr_many", "git push origin main")
				all = append(all, "git push origin main")
			} else {
				r.fail(res, domain.ErrAPI5xx, "503")
				all = append(all, fmt.Sprintf("第%d件事", i+1))
			}
			all = append(all, linkTo(res))
		}
		r.wait(time.Minute)
		if n == 3 {
			r.want(3)
			continue
		}
		r.want(1, append(all, "4 件事")...)
		r.wait(time.Hour)
		r.want(1)
	}
}

func TestFeishuFirstUseLeavesThePastAlone(t *testing.T) {
	r := newAwayRig(t)
	r.fail(r.say("", "上周失败的事"), domain.ErrAPI5xx, "503")
	r.ask(r.say("", "推发布分支"), "apr_old_1", "git push origin main")
	r.ask(r.say("", "清理缓存"), "apr_old_2", "rm -rf build")
	r.wait(3 * time.Hour)
	r.want(1, "git push origin main", "rm -rf build")
	if strings.Contains(r.cards()[0], "上周失败的事") {
		t.Fatalf("an old failure came up: %s", r.cards()[0])
	}
	r.wait(time.Hour)
	r.want(1)
}

func TestFeishuCatchesUpOnceAfterAnOutage(t *testing.T) {
	r := started(t)
	r.online(false)
	r.ask(r.say("", "推发布分支"), "apr_gone", "git push origin main")
	again := r.say("", "清理缓存")
	r.fail(again, domain.ErrAPI5xx, "503")
	stays := r.say("", "整理这周的账单")
	r.fail(stays, domain.ErrRateLimit, "429")
	r.wait(time.Hour)
	r.want(0)
	if rows := r.rows(); len(rows) != 3 {
		t.Fatalf("remembered %+v", rows)
	}
	r.web("POST", "/api/v1/approvals/apr_gone/resolve", map[string]any{"approved": true})
	r.finish(r.say(again.ThreadID, "继续"))
	r.restart()
	r.online(true)
	r.wait(10 * time.Second)
	r.want(1, "整理这周的账单", "额度")
	r.restart()
	r.wait(time.Hour)
	r.want(1)
	for _, o := range r.rows() {
		if want := map[bool]string{true: "sent", false: "canceled"}[strings.Contains(o.IdempotencyKey, lastInput(t.Context(), r.h, stays.ThreadID))]; o.Status != want {
			t.Errorf("%s is %s, want %s", o.IdempotencyKey, o.Status, want)
		}
	}
}

func TestFeishuKeepsTryingUntilTheCardArrives(t *testing.T) {
	r := started(t)
	refuse := func(on bool) {
		r.mock.mu.Lock()
		defer r.mock.mu.Unlock()
		r.mock.createFail = on
	}
	refuse(true)
	r.fail(r.say("", "整理这周的账单"), domain.ErrAPI5xx, "503")
	r.wait(50 * time.Second)
	if len(r.cards()) == 0 {
		t.Fatal("never tried")
	}
	for range 6 * 60 { // an hour, one look every ten seconds
		r.wait(10 * time.Second)
	}
	tries := len(r.cards())
	if tries < 12 || tries > 20 {
		t.Fatalf("%d attempts in an hour", tries)
	}
	refuse(false)
	r.wait(5 * time.Minute)
	r.want(tries+1, "整理这周的账单")
	r.wait(time.Hour)
	r.want(tries + 1)
}

// tamper changes how Feishu behaves from now on.
func (r *awayRig) tamper(change func(*mockFeishuOpenAPI)) {
	r.mock.mu.Lock()
	defer r.mock.mu.Unlock()
	change(r.mock)
}

// phone counts the messages in the private chat that say text.
func (r *awayRig) phone(text string) (n int) {
	r.mock.mu.Lock()
	defer r.mock.mu.Unlock()
	for _, body := range r.mock.inbox {
		if strings.Contains(readable(body), text) {
			n++
		}
	}
	return n
}

// Feishu turns one card down for what it says. Everything else must still come within a minute.
func TestFeishuOneRefusedCardHoldsUpNothing(t *testing.T) {
	r := started(t)
	r.tamper(func(m *mockFeishuOpenAPI) { m.refuseText = "毒" })
	r.fail(r.say("", "毒账单"), domain.ErrAPI5xx, "503")
	for i := range 8 {
		for range 7 * (i + 1) { // further and further into the pauses between attempts
			r.wait(10 * time.Second)
		}
		command := fmt.Sprintf("git push origin v%d", i)
		r.ask(r.say("", fmt.Sprintf("推第%d版", i)), fmt.Sprintf("apr_v%d", i), command)
		for range 6 {
			r.wait(10 * time.Second)
		}
		if n := r.phone(command); n != 1 {
			t.Fatalf("approval %d arrived %d times within a minute", i, n)
		}
	}
	if n := r.phone("毒账单"); n != 0 {
		t.Fatal("setup: it was not turned down")
	}
	for _, o := range r.rows() {
		if o.Status == "pending" && !strings.Contains(o.PayloadJSON, "230099") {
			t.Errorf("the page cannot say why: %s", o.PayloadJSON)
		}
	}
}

func TestFeishuOneRefusedCaseInASharedCard(t *testing.T) {
	r := started(t)
	r.tamper(func(m *mockFeishuOpenAPI) { m.refuseText = "毒" })
	for i, title := range []string{"推甲", "推毒", "推乙", "推丙"} {
		r.ask(r.say("", title), fmt.Sprintf("apr_mix_%d", i), "git push origin "+title)
	}
	r.wait(time.Minute)
	for _, title := range []string{"推甲", "推乙", "推丙"} {
		if n := r.phone("git push origin " + title); n != 1 {
			t.Fatalf("%s arrived %d times", title, n)
		}
		r.sees(title, "已发到飞书", false)
	}
	if got := r.page("推毒"); !got.Failed || !strings.Contains(got.Text, "230099") {
		t.Fatalf("the page about the refused one: %+v", got)
	}
	calls := len(r.cards())
	for range 6 * 60 {
		r.wait(10 * time.Second)
	}
	if tries := len(r.cards()) - calls; tries < 10 || tries > 20 {
		t.Errorf("%d attempts in an hour", tries)
	}
	r.tamper(func(m *mockFeishuOpenAPI) { m.refuseText = "" })
	r.wait(noticeMaxRetry)
	for _, title := range []string{"推甲", "推毒", "推乙", "推丙"} {
		if n := r.phone("git push origin " + title); n != 1 {
			t.Errorf("%s arrived %d times in the end", title, n)
		}
	}
}

// The owner's own words end up on cards, and Feishu takes no pictures it does not host.
func TestFeishuPicturesInTextDoNotCostTheCard(t *testing.T) {
	const words = "![截图](shot.png) 看看这个报错"
	command := "echo '![标志](logo.png)' >> README.md"
	for _, many := range []bool{false, true} {
		r := started(t)
		r.ask(r.say("", words), "apr_pic", command)
		r.fail(r.say("", words), domain.ErrAPI5xx, "bad input "+words)
		if many {
			r.fail(r.say("", "整理这周的账单"), domain.ErrAPI5xx, "503")
			r.fail(r.say("", "备份照片"), domain.ErrAPI5xx, "503")
		}
		r.wait(time.Minute)
		if want := map[bool]int{false: 2, true: 1}[many]; r.phone("") != want {
			t.Fatalf("%d cards arrived, want %d", r.phone(""), want)
		}
		if r.phone("看看这个报错") == 0 || r.phone("README.md") != 1 {
			t.Errorf("cards: %v", r.cards())
		}
	}
	// The same in the conversation itself, where the reply would be lost.
	r := started(t)
	res := r.dm("om_pic", words)
	r.device(res, protocol.EventAssistantMessage, map[string]any{"text": "改好了，效果见 ![效果图](./out/after.png)"})
	r.finish(res)
	waitForCondition(t, 3*time.Second, func() bool {
		for _, o := range must(r.h.store.ListOutbox(t.Context(), "sent")) {
			if o.IdempotencyKey == "feishu-reply-om_pic" {
				return true
			}
		}
		return false
	}, "reply with a picture in it")
}

// The message got through, the confirmation did not. Alex must not send it again as something new.
func TestFeishuLostConfirmationsBringNoDuplicates(t *testing.T) {
	for _, n := range []int{3, 4} { // one card each, and one card for all
		for _, reboot := range []bool{false, true} {
			r := started(t)
			r.tamper(func(m *mockFeishuOpenAPI) { m.loseAnswers = true })
			for i := range n {
				r.ask(r.say("", fmt.Sprintf("推第%d版", i)), fmt.Sprintf("apr_lost_%d", i), fmt.Sprintf("git push origin v%d", i))
			}
			for range 12 {
				r.wait(10 * time.Second)
			}
			if reboot {
				r.restart()
			}
			r.sees("推第0版", "没送到：飞书没连上", true)
			if n == 4 {
				r.web("POST", "/api/v1/approvals/apr_lost_1/resolve", map[string]any{"approved": false})
			}
			r.ask(r.say("", "推新版"), "apr_new", "git push origin next")
			r.wait(time.Minute)
			r.tamper(func(m *mockFeishuOpenAPI) { m.loseAnswers = false })
			for range 6 * 10 {
				r.wait(10 * time.Second)
			}
			for _, command := range []string{"origin v0", "origin v2", "origin next"} {
				if got := r.phone(command); got != 1 {
					t.Errorf("%d at first, restart %v: %q arrived %d times", n, reboot, command, got)
				}
			}
			if got := r.phone("origin v1"); got != 1 {
				t.Errorf("%d at first, restart %v: the second one arrived %d times", n, reboot, got)
			}
			for _, o := range r.rows() {
				if o.Status == "pending" {
					t.Errorf("still being sent: %+v", o)
				}
			}
		}
	}
}

// Alex is shut down while Feishu is taking the first of three cards.
func TestFeishuShutdownWhileSendingBringsNoDuplicates(t *testing.T) {
	r := started(t)
	for i := range 3 {
		r.ask(r.say("", fmt.Sprintf("推第%d版", i)), fmt.Sprintf("apr_cut_%d", i), fmt.Sprintf("git push origin v%d", i))
	}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	r.tamper(func(m *mockFeishuOpenAPI) { m.loseAnswers, m.onSendInteractive = true, func(string) { stop() } })
	r.forward(time.Minute)
	r.n.tick(ctx)
	r.want(1)
	r.tamper(func(m *mockFeishuOpenAPI) { m.loseAnswers, m.onSendInteractive = false, nil })
	r.ask(r.say("", "推新版"), "apr_cut_new", "git push origin next")
	r.forward(time.Minute)
	r.restart()
	for _, command := range []string{"origin v0", "origin v1", "origin v2", "origin next"} {
		if n := r.phone(command); n != 1 {
			t.Errorf("%q arrived %d times", command, n)
		}
	}
}

func TestFeishuTestMessageArrivesInPrivateChat(t *testing.T) {
	r := started(t)
	if w := r.web("POST", "/api/v1/channels/feishu/test-message", map[string]any{}); w.Code != http.StatusOK {
		t.Fatalf("send a test message: %d %s", w.Code, w.Body.String())
	}
	r.want(1, "已连接", "alex.example.org")
}

// A Hub from before notices keeps running on the same database after a rollback.
func TestFeishuNoticesDoNotDisturbReplies(t *testing.T) {
	r := started(t)
	res := r.dm("om_own", "整理这周的账单")
	r.finish(res)
	r.settled("om_own", "已完成")
	r.online(false)
	r.restart()
	r.ask(r.say(res.ThreadID, "把发布分支推上去"), "apr_row", "git push origin main")
	r.wait(time.Minute)
	r.want(0)
	rows := r.rows()
	if len(rows) != 1 || rows[0].Status != "pending" {
		t.Fatalf("rows %+v", rows)
	}
	var payload OutboxPayload
	if err := json.Unmarshal([]byte(rows[0].PayloadJSON), &payload); err != nil || payload.Text != "" {
		t.Errorf("an older Hub would post this row: %s", rows[0].PayloadJSON)
	}
	if rows[0].ThreadID != "" || rows[0].ChatID != "" {
		t.Errorf("the row claims conversation %q %q", rows[0].ThreadID, rows[0].ChatID)
	}
	if _, err := r.h.DrainOutboxOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	if rows = r.rows(); rows[0].Status != "pending" {
		t.Errorf("the reply worker took the row: %+v", rows[0])
	}
	r.want(0)
	if !r.h.botOwnsThread(t.Context(), nil, res.ThreadID) {
		t.Error("the owner's Feishu chat lost its conversation")
	}
	binding := feishuOwnerBinding(r.h.GetFeishuConfig(t.Context()))
	if list, err := r.h.store.ListFeishuThreads(t.Context(), "oc_owner", "p2p", "", binding, 5); err != nil || len(list) != 1 || list[0].ID != res.ThreadID {
		t.Errorf("「继续」 no longer finds the conversation: %+v %v", list, err)
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}
