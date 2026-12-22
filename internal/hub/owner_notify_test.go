package hub

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// The owner with a phone browser, a Feishu chat with Alex, and one device at
// home. The test moves the clock by hand.
type awayRig struct {
	*testing.T
	h      *Hub
	mock   *mockFeishuOpenAPI
	n      *ownerNotices
	start  time.Time
	passed atomic.Int64
}

func (r *awayRig) now() time.Time          { return r.start.Add(time.Duration(r.passed.Load())) }
func (r *awayRig) forward(d time.Duration) { r.passed.Add(int64(d)) }

func newAwayRig(t *testing.T) *awayRig {
	t.Helper()
	r := &awayRig{T: t, mock: newMockFeishuOpenAPI(t), start: time.Now().UTC()}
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
	h.nodes.attachConn("nod_test", r.h.nodes.conn("nod_test"))
	h.feishuMgr.activeClient, h.feishuClient = r.h.feishuMgr.activeClient, r.h.feishuClient
	r.h, r.n = h, &ownerNotices{hub: h}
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
	var card string
	waitForCondition(t, 3*time.Second, func() bool {
		for _, c := range r.mock.snapshotCalls() {
			if c.Method == http.MethodPatch && strings.Contains(c.Path, "/im/v1/messages/") {
				card = readable(c.Body)
			}
		}
		return card != ""
	}, "private card updated")
	if !strings.Contains(card, "已批准") || strings.Contains(card, "approval_resolve") {
		t.Fatalf("private card after the answer: %s", card)
	}
}

func TestFeishuNoCardWhenAnsweredInTime(t *testing.T) {
	r := started(t)
	r.ask(r.say("", "把发布分支推上去"), "apr_quick", "git push origin main")
	r.wait(20 * time.Second)
	r.web("POST", "/api/v1/approvals/apr_quick/resolve", map[string]any{"approved": false})
	r.wait(time.Minute)
	r.want(0)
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
	r.online(false)
	r.restart()
	r.ask(res, "apr_row", "git push origin main")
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
