package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
	"github.com/open-alex/alex/internal/version"
)

const deviceToken = "tok-laptop"

// One conversation on one device, with a clock the test moves by hand.
type approvalRig struct {
	*testing.T
	h    *Hub
	srv  *httptest.Server
	now  time.Time
	th   domain.Thread
	sess domain.Session
	seq  int64
	late *protocol.NodeEventParams // journaled while cut off, replayed by the next connect
	deaf *protocol.WireError       // what the next device says to an answer, if it does not take it

	online sync.WaitGroup // the Hub still settles what a device left open after it counts as offline
}

func newApprovalRig(t *testing.T) *approvalRig {
	t.Helper()
	r := &approvalRig{T: t, h: newTestHub(t), now: time.Now().UTC()}
	r.h.SetClock(func() time.Time { return r.now })
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.online.Add(1)
		defer r.online.Done()
		r.h.nodes.ServeWS(w, req)
	}))
	t.Cleanup(func() { r.srv.Close(); r.online.Wait() })
	ctx := t.Context()
	if err := r.h.store.UpsertNode(ctx, domain.Node{ID: "nod_laptop", Name: "笔记本", AuthTokenHash: store.HashToken(deviceToken), Status: domain.NodeOffline}); err != nil {
		t.Fatal(err)
	}
	ag, per, err := r.h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	chat, err := r.h.store.UpsertChat(ctx, domain.Chat{Channel: "web", ExternalChatID: "approvals", AgentID: ag.ID, PersonaID: per.ID})
	if err != nil {
		t.Fatal(err)
	}
	r.th, err = r.h.store.CreateThread(ctx, domain.Thread{ChatID: chat.ID, AgentID: ag.ID, PersonaID: per.ID, TargetNodeID: "nod_laptop", Title: "推送发布分支", Status: "running", SlotState: domain.SlotActive})
	if err != nil {
		t.Fatal(err)
	}
	r.sess, err = r.h.store.CreateSession(ctx, domain.Session{ThreadID: r.th.ID, NodeID: "nod_laptop", Harness: domain.HarnessCodex, Status: domain.SessionRunning})
	if err != nil {
		t.Fatal(err)
	}
	r.h.slots.restore(r.sess.NodeID, r.sess.ID, "", false)
	in, err := r.h.store.AppendMessage(ctx, domain.Message{ChatID: chat.ID, ThreadID: r.th.ID, SenderType: "user", SenderID: "web", Content: "推送发布分支"})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.h.store.QueueDelivery(ctx, store.Delivery{Source: "chat", Item: store.MissionMailboxItem{ID: "cmd_push", ThreadID: r.th.ID, SessionID: r.sess.ID, NodeID: "nod_laptop", InputID: in.ID}}); err != nil {
		t.Fatal(err)
	}
	if err := r.h.store.ClaimDelivery(ctx, "cmd_push"); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *approvalRig) event(kind string, payload any) {
	r.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		r.Fatal(err)
	}
	r.seq++
	if err := r.h.processNodeEvent(r.Context(), protocol.NodeEventParams{NodeID: "nod_laptop", Seq: r.seq, SessionID: r.sess.ID, EventType: kind, Payload: raw}); err != nil {
		r.Fatal(err)
	}
}

// ask plays the executor stopping for permission.
func (r *approvalRig) ask(id string) domain.ApprovalID {
	r.Helper()
	r.event(protocol.EventApprovalRequested, map[string]any{"approval_id": id, "payload": `{"command":"git push origin main"}`})
	if got := r.session().Status; got != domain.SessionWaitingApproval {
		r.Fatalf("session after asking: %s", got)
	}
	return domain.ApprovalID(id)
}

// click is the owner pressing 批准 or 拒绝 on the page.
func (r *approvalRig) click(id domain.ApprovalID, approve bool) (int, string) {
	r.Helper()
	body, _ := json.Marshal(map[string]any{"approved": approve})
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/v1/approvals/"+string(id)+"/resolve", strings.NewReader(string(body)))
	req.RemoteAddr = "127.0.0.1:9000"
	w := httptest.NewRecorder()
	r.h.Handler().ServeHTTP(w, req)
	return w.Code, w.Body.String()
}

func (r *approvalRig) session() domain.Session {
	r.Helper()
	s, err := r.h.store.GetSession(r.Context(), r.sess.ID)
	if err != nil {
		r.Fatal(err)
	}
	return s
}

func (r *approvalRig) approval(id domain.ApprovalID) domain.Approval {
	r.Helper()
	a, err := r.h.lookupApproval(r.Context(), id)
	if err != nil {
		r.Fatal(err)
	}
	return a
}

// said returns what the conversation tells the owner outside the replies.
func (r *approvalRig) said() string {
	r.Helper()
	msgs, err := r.h.store.ListMessages(r.Context(), r.th.ID, 50)
	if err != nil {
		r.Fatal(err)
	}
	var out []string
	for _, m := range msgs {
		if m.SenderType == "system" {
			out = append(out, m.Content)
		}
	}
	return strings.Join(out, "\n")
}

func (r *approvalRig) wantSaid(parts ...string) {
	r.Helper()
	got := r.said()
	// The words may come a moment after the approval changed.
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end) && slices.ContainsFunc(parts, func(p string) bool { return !strings.Contains(got, p) }); got = r.said() {
		time.Sleep(10 * time.Millisecond)
	}
	for _, p := range parts {
		if !strings.Contains(got, p) {
			r.Errorf("the conversation does not say %q:\n%s", p, got)
		}
	}
}

func (r *approvalRig) waiting() int {
	r.Helper()
	list, err := r.h.store.ListApprovals(r.Context(), "pending")
	if err != nil {
		r.Fatal(err)
	}
	return len(list)
}

// device is a bare connection, so a test counts exactly what the Hub wrote to it.
type device struct {
	r      *approvalRig
	conn   *websocket.Conn
	got    chan protocol.ResolveApprovalParams
	pong   chan struct{}
	asleep atomic.Bool // what the Hub writes is lost, and the Hub does not know
}

func (r *approvalRig) connect(active ...domain.SessionID) *device {
	r.Helper()
	hdr := http.Header{"Authorization": {"Bearer " + deviceToken}, "X-Alex-Node-Id": {"nod_laptop"}}
	c, resp, err := websocket.Dial(r.Context(), "ws"+strings.TrimPrefix(r.srv.URL, "http"), &websocket.DialOptions{HTTPHeader: hdr})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		r.Fatal(err)
	}
	d := &device{r: r, conn: c, got: make(chan protocol.ResolveApprovalParams, 16), pong: make(chan struct{}, 16)}
	r.Cleanup(func() { _ = c.CloseNow() })
	deaf := r.deaf
	go func() {
		for {
			_, raw, err := c.Read(r.Context())
			if err != nil {
				return
			}
			var msg protocol.WireMessage
			if json.Unmarshal(raw, &msg) != nil {
				continue
			}
			if msg.Method == protocol.MethodResolveApproval {
				var p protocol.ResolveApprovalParams
				if json.Unmarshal(msg.Params, &p) == nil {
					d.got <- p
				}
				if !d.asleep.Load() {
					reply, _ := json.Marshal(protocol.WireMessage{JSONRPC: "2.0", ID: msg.ID, Result: json.RawMessage(`{"ok":true}`), Error: deaf})
					_ = c.Write(r.Context(), websocket.MessageText, reply)
				}
			}
			if msg.Method == protocol.MethodInterruptTurn {
				reply, _ := json.Marshal(protocol.WireMessage{JSONRPC: "2.0", ID: msg.ID, Result: json.RawMessage(`{"ok":true}`)})
				_ = c.Write(r.Context(), websocket.MessageText, reply)
			}
			if msg.Method == "" {
				d.pong <- struct{}{}
			}
		}
	}()
	reg := protocol.NodeRegisterParams{NodeName: "笔记本", ProtocolVersion: version.ProtocolVersion, ActiveSessionIDs: active}
	if r.late != nil {
		reg.LastNodeEventSeq = r.late.Seq
	}
	d.send(protocol.MethodNodeRegister, reg)
	if r.late != nil {
		d.write(protocol.MethodNodeEvent, *r.late)
	}
	d.beat(active...)
	return d
}

func (d *device) write(method string, params any) {
	d.r.Helper()
	raw, err := json.Marshal(params)
	if err != nil {
		d.r.Fatal(err)
	}
	frame, _ := json.Marshal(protocol.WireMessage{JSONRPC: "2.0", ID: domain.NewID("rpc"), Method: method, Params: raw})
	if err := d.conn.Write(d.r.Context(), websocket.MessageText, frame); err != nil {
		d.r.Fatal(err)
	}
}

func (d *device) send(method string, params any) {
	d.r.Helper()
	d.write(method, params)
	select {
	case <-d.pong:
	case <-time.After(5 * time.Second):
		d.r.Fatalf("no answer to %s", method)
	}
}

// beat returns after the Hub has finished reconciling this device.
func (d *device) beat(active ...domain.SessionID) {
	d.r.Helper()
	d.send(protocol.MethodNodeHeartbeat, protocol.NodeHeartbeatParams{NodeID: "nod_laptop", ActiveSessionIDs: active})
}

func (d *device) decisions() []protocol.ResolveApprovalParams {
	d.r.Helper()
	d.beat(d.r.sess.ID)
	d.beat(d.r.sess.ID) // the Hub has read the reply to what came with the first one
	var out []protocol.ResolveApprovalParams
	for {
		select {
		case p := <-d.got:
			out = append(out, p)
		default:
			return out
		}
	}
}

func TestApprovalLastsHalfADay(t *testing.T) {
	r := newApprovalRig(t)
	d := r.connect(r.sess.ID)
	id := r.ask("apr_meeting")

	r.now = r.now.Add(3 * time.Hour) // a long meeting
	r.h.expireApprovals(r.Context())
	if code, body := r.click(id, true); code != http.StatusOK {
		t.Fatalf("approve after three hours: %d %s", code, body)
	}
	if got := d.decisions(); len(got) != 1 || !got[0].Approved {
		t.Fatalf("executor heard %+v", got)
	}

	id = r.ask("apr_overnight")
	r.now = r.now.Add(12*time.Hour - time.Minute)
	r.h.expireApprovals(r.Context())
	if r.waiting() != 1 {
		t.Fatal("expired before its deadline")
	}
	r.now = r.now.Add(time.Minute)
	r.h.expireApprovals(r.Context())
	if r.waiting() != 0 || r.approval(id).Status != domain.ApprovalExpired {
		t.Fatalf("still open after 12 hours: %+v", r.approval(id))
	}
	if got := d.decisions(); len(got) != 1 || got[0].Approved {
		t.Fatalf("executor must be released with a refusal, heard %+v", got)
	}
	r.wantSaid("git push origin main", "没有执行", "要继续就直接说")
	if code, body := r.click(id, true); code != http.StatusGone || !strings.Contains(body, "没有执行") {
		t.Fatalf("late click: %d %s", code, body)
	}
}

func TestStoppedTurnRetiresItsApproval(t *testing.T) {
	stop := map[string]func(*approvalRig){
		"stopped or failed": func(r *approvalRig) {
			r.event(protocol.EventSessionError, map[string]string{"error_class": "protocol", "message": "interrupted"})
		},
		"rate limited": func(r *approvalRig) {
			r.event(protocol.EventSessionError, map[string]string{"error_class": string(domain.ErrRateLimit), "message": "429"})
		},
		"device came back without it": func(r *approvalRig) {
			r.connect(r.sess.ID).leave()
			r.connect()
		},
		"device was back before the Hub missed it": func(r *approvalRig) {
			r.connect(r.sess.ID)
			r.connect()
		},
		"taken over in a terminal": func(r *approvalRig) {
			if _, err := r.h.DetachSession(r.Context(), r.sess.ID, ""); err != nil {
				r.Fatal(err)
			}
		},
		"ended by code that never heard of approvals": func(r *approvalRig) {
			if err := r.h.store.UpdateSessionStatus(r.Context(), r.sess.ID, domain.SessionInterrupted, "", "", ""); err != nil {
				r.Fatal(err)
			}
			r.h.expireApprovals(r.Context())
		},
	}
	for name, end := range stop {
		t.Run(name, func(t *testing.T) {
			r := newApprovalRig(t)
			id := r.ask("apr_stop")
			end(r)
			if n := r.waiting(); n != 0 {
				t.Errorf("%d request still waiting for the owner", n)
			}
			if got := r.approval(id).Status; got != domain.ApprovalExpired {
				t.Errorf("approval is %s", got)
			}
			r.wantSaid("git push origin main", "没有执行")
			if code, body := r.click(id, true); code == http.StatusOK || !strings.Contains(body, "没有执行") {
				t.Errorf("approving a dead request: %d %s", code, body)
			}
		})
	}
}

// Built-in tools ask and end their turn; the owner answers afterwards.
func TestFinishedTurnKeepsItsRequest(t *testing.T) {
	r := newApprovalRig(t)
	_, err := r.h.store.CreateApproval(t.Context(), domain.Approval{ID: "ask_merge", SessionID: r.sess.ID, ThreadID: r.th.ID, NodeID: "nod_laptop", Kind: domain.ApprovalPlanConfirm, Payload: "要不要现在合并", CreatedAt: r.now})
	if err != nil {
		t.Fatal(err)
	}
	r.event(protocol.EventSessionCompleted, map[string]any{})
	r.h.expireApprovals(t.Context())
	if r.waiting() != 1 {
		t.Fatal("a finished turn lost its request")
	}
}

func TestApprovalSaysWhatItHoldsUp(t *testing.T) {
	r := newApprovalRig(t)
	r.h.slots.restore(r.sess.NodeID, r.sess.ID, "nod_laptop:/repo", false)
	r.ask("apr_blocking")
	for i, key := range []string{"nod_laptop:/repo", "nod_laptop:/repo", "nod_laptop:/other"} {
		r.h.slots.cap = 1
		r.h.slots.TryAcquire(QueuedTurn{NodeID: r.sess.NodeID, SessionID: domain.SessionID(rune('a' + i)), ThreadID: "thr_x", ExclusiveKey: key})
	}
	for _, path := range []string{"/api/v1/approvals?status=pending", "/api/v1/threads/" + string(r.th.ID)} {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1"+path, nil)
		req.RemoteAddr = "127.0.0.1:9000"
		w := httptest.NewRecorder()
		r.h.Handler().ServeHTTP(w, req)
		var body struct {
			Approvals []struct{ Behind int } `json:"approvals"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || len(body.Approvals) != 1 || body.Approvals[0].Behind != 2 {
			t.Errorf("%s: %s %v", path, w.Body.String(), err)
		}
	}
}

func TestFeishuCardOfDeadApproval(t *testing.T) {
	ctx := t.Context()
	mock := newMockFeishuOpenAPI(t)
	h, _ := setupFeishuLiveHub(t, mock, true)
	defer h.StopFeishu(ctx)
	res, err := h.HandleFeishuInbound(ctx, FeishuInboundEvent{MessageID: "om_dead", ChatID: "oc_dead", ChatType: "p2p", SenderID: "ou_owner", MsgType: "text", Text: "推送发布分支"})
	if err != nil {
		t.Fatal(err)
	}
	ask, _ := json.Marshal(map[string]any{"approval_id": "apr_dead", "payload": `{"command":"git push origin main"}`})
	h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: res.SessionID, EventType: protocol.EventApprovalRequested, Payload: ask})
	waitForCondition(t, 3*time.Second, func() bool {
		h.feishuLive.mu.Lock()
		ref := h.feishuLive.approvals["apr_dead"]
		h.feishuLive.mu.Unlock()
		if ref == nil {
			return false
		}
		ref.mu.Lock()
		defer ref.mu.Unlock()
		return ref.messageID != ""
	}, "approval card sent")

	h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: res.SessionID, EventType: protocol.EventSessionError, Payload: json.RawMessage(`{"message":"interrupted"}`)})
	waitForCondition(t, 3*time.Second, func() bool {
		return mock.countPathContains("/im/v1/messages/", http.MethodPatch) >= 1
	}, "card of the stopped task updated")

	resp, err := h.handleFeishuCardAction(ctx, &callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
		Operator: &callback.Operator{OpenID: "ou_owner"},
		Action:   &callback.CallBackAction{Value: map[string]any{"action": "approval_resolve", "approval_id": "apr_dead", "decision": "approve"}},
	}})
	if err != nil || resp.Toast == nil || resp.Toast.Type == "success" || !strings.Contains(resp.Toast.Content, "没有执行") {
		t.Fatalf("clicking the old card: %+v %v", resp, err)
	}
	card, _ := json.Marshal(resp.Card)
	if !strings.Contains(string(card), "已失效") || strings.Contains(string(card), "已拒绝") {
		t.Fatalf("old card: %s", card)
	}
}

// The device drops off or an answer goes out at the moment the turn ends. What
// has ended stays ended, or the conversation would show it as running for good.
func TestALateStepLeavesAnEndedTurnAlone(t *testing.T) {
	for name, late := range map[string]func(context.Context, *Hub, QueuedTurn){
		"the device dropped off":  parkDecision,
		"the answer is going out": func(ctx context.Context, h *Hub, turn QueuedTurn) { sendDecision(ctx, h, turn) },
	} {
		r := newApprovalRig(t)
		r.connect(r.sess.ID)
		a := r.approval(r.ask("apr_late"))
		r.event(protocol.EventSessionCompleted, map[string]any{"command_id": "cmd_push"})
		turn := QueuedTurn{ThreadID: r.th.ID, SessionID: r.sess.ID, NodeID: r.sess.NodeID, Approval: &a}
		r.h.slots.ResumeAfterApproval(turn)
		late(t.Context(), r.h, turn)
		th, err := r.h.store.GetThread(t.Context(), r.th.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got := r.session().Status; got != domain.SessionCompleted || th.Status != "completed" {
			t.Errorf("%s: the finished turn became %s and its conversation %s", name, got, th.Status)
		}
		if got := r.h.slots.Status(r.sess.NodeID); got.Active+got.WaitingApproval+got.Queued != 0 {
			t.Errorf("%s: the finished turn still takes a slot: %+v", name, got)
		}
	}
}

// What the owner added while the approval was open is next in the same session.
// The late step belongs to the turn before it.
func TestALateStepLeavesTheNextTurnAlone(t *testing.T) {
	const words, dir = "标题改短一点", "nod_mac:/repo"
	for name, late := range map[string]func(context.Context, *Hub, QueuedTurn){
		"the device dropped off":  parkDecision,
		"the answer is going out": func(ctx context.Context, h *Hub, turn QueuedTurn) { sendDecision(ctx, h, turn) },
	} {
		for _, promoted := range []bool{false, true} {
			h := newTestHub(t)
			h.slots.cap = 2
			mac := newStopDevice(t, h, "mac")
			res := chat(t, h, "整理值班手册", nil)
			first := mac.dispatched(1)
			mac.event(res.SessionID, protocol.EventApprovalRequested, map[string]any{"approval_id": "apr_1", "command_id": first.CommandID, "payload": `{"command":"git push"}`})
			for _, other := range []domain.SessionID{"ses_a", "ses_b"} {
				if ok, _ := h.slots.TryAcquire(QueuedTurn{NodeID: mac.id, SessionID: other, ThreadID: "thr_other"}); !ok {
					t.Fatal("slot not free")
				}
			}
			if more := tell(t, h, res.ThreadID, words, nil); !more.Held {
				t.Fatalf("%+v", more)
			}
			a, err := h.lookupApproval(t.Context(), "apr_1")
			if err != nil {
				t.Fatal(err)
			}
			mac.event(res.SessionID, protocol.EventSessionCompleted, ending(first, map[string]any{}))
			waitForCondition(t, 3*time.Second, func() bool { n, _ := h.slots.place(mac.id, res.SessionID); return n == 1 }, "the next turn to stand in line")
			h.slots.on(mac.id).queue[0].ExclusiveKey = dir
			var starting []QueuedTurn
			if promoted { // it has its place, and the page is not told yet
				starting = h.slots.Complete(mac.id, "ses_a")
			}

			turn := QueuedTurn{ThreadID: res.ThreadID, SessionID: res.SessionID, NodeID: mac.id, Approval: &a}
			h.slots.ResumeAfterApproval(turn)
			late(t.Context(), h, turn)

			if !promoted {
				starting = h.slots.Complete(mac.id, "ses_a")
			}
			if len(starting) != 1 || starting[0].Approval != nil {
				t.Errorf("%s, promoted %v: %d turns start", name, promoted, len(starting))
				continue
			}
			if now := h.slots.on(mac.id); len(now.active) != 2 || len(now.queue) != 0 || now.writers[res.SessionID] != dir {
				t.Errorf("%s, promoted %v: the next turn lost its place or its directory: %+v", name, promoted, now)
			}
			h.dispatchPromoted(t.Context(), starting[0])
			if next := mac.dispatched(2); next.UserPrompt != words {
				t.Errorf("%s, promoted %v: %q", name, promoted, next.UserPrompt)
			}
			if got := openThread(t, h, res.ThreadID).Thread.Status; got != "running" {
				t.Errorf("%s, promoted %v: the conversation shows %s", name, promoted, got)
			}
		}
	}
}

// Claude's questions take another way through the device program than what it
// prints. On a busy device the first one arrives before the turn is reported
// as started, and must not disappear behind that report.
func TestQuestionOutlivesALateStart(t *testing.T) {
	h, mac := ownerDesk(t)
	res := chat(t, h, "跑一下测试", map[string]string{"harness": "cc"})
	cmd := mac.dispatched(1)
	mac.event(cmd.SessionID, protocol.EventApprovalRequested, map[string]any{"approval_id": "apr_1", "command_id": cmd.CommandID, "payload": `{"command":"go test ./..."}`})
	mac.event(cmd.SessionID, protocol.EventSessionStarted, map[string]any{"command_id": cmd.CommandID, "cli_session_ref": "native"})
	if s := openThread(t, h, res.ThreadID).Session; s.Status != domain.SessionWaitingApproval || s.CLISessionRef != "native" {
		t.Fatalf("while the question is open the turn is %s in %q", s.Status, s.CLISessionRef)
	}
	if w := webCall(t, h, "POST", "/api/v1/approvals/apr_1/resolve", map[string]any{"approved": true}, nil); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if s := openThread(t, h, res.ThreadID).Session; s.Status != domain.SessionRunning {
		t.Fatalf("answered, and the turn is %s", s.Status)
	}
}

// The start is reported late, and the owner answers while the Hub is noting it.
// The turn goes on and must not be shown as waiting for him again.
func TestALateStartDoesNotReopenAnAnsweredQuestion(t *testing.T) {
	r := newApprovalRig(t)
	r.ask("apr_1")
	db := r.h.store.Writer()
	busy, err := db.Conn(t.Context()) // the only one that writes
	if err != nil {
		t.Fatal(err)
	}
	waited := db.Stats().WaitCount
	noted := make(chan error, 1)
	go func() {
		noted <- r.h.processNodeEvent(t.Context(), protocol.NodeEventParams{NodeID: "nod_laptop", SessionID: r.sess.ID, EventType: protocol.EventSessionStarted, Payload: json.RawMessage(`{"command_id":"cmd_push","cli_session_ref":"native"}`)})
	}()
	waitForCondition(t, 3*time.Second, func() bool { return db.Stats().WaitCount > waited }, "the start being noted")
	if _, err = busy.ExecContext(t.Context(), `UPDATE sessions SET status='running' WHERE id=?`, r.sess.ID); err != nil {
		t.Fatal(err)
	}
	_ = busy.Close()
	if err = <-noted; err != nil {
		t.Fatal(err)
	}
	if s := r.session(); s.Status != domain.SessionRunning || s.CLISessionRef != "native" {
		t.Fatalf("answered, and the turn is %s in %q", s.Status, s.CLISessionRef)
	}
}

// An answer that was on its way when the device dropped off goes back to
// waiting, and so does the place of its turn on that device.
func TestAnAnswerThatDidNotArriveGivesThePlaceBack(t *testing.T) {
	r := newApprovalRig(t)
	d := r.connect(r.sess.ID)
	id := r.ask("apr_1")
	d.asleep.Store(true)
	r.click(id, true)
	d.leave()
	if got := r.session().Status; got != domain.SessionWaitingApproval {
		t.Fatalf("wrong fixture: the turn is %s", got)
	}
	if got := r.h.slots.Status(r.sess.NodeID); got.Active != 0 || got.WaitingApproval != 1 {
		t.Errorf("while the device is away: %+v", got)
	}
	if got := r.connect(r.sess.ID).decisions(); len(got) != 1 {
		t.Fatalf("the device heard %+v", got)
	}
	if got := r.h.slots.Status(r.sess.NodeID); got.Active != 1 || got.WaitingApproval != 0 {
		t.Errorf("back again: %+v", got)
	}
}
