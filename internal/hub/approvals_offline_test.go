package hub

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

func (d *device) leave() {
	d.r.Helper()
	_ = d.conn.CloseNow()
	waitForCondition(d.r.T, 3*time.Second, func() bool { return !d.r.h.nodes.IsOnline("nod_laptop") }, "device offline")
}

func TestDecisionWaitsForDevice(t *testing.T) {
	for name, approve := range map[string]bool{"approve": true, "deny": false} {
		t.Run(name, func(t *testing.T) {
			r := newApprovalRig(t)
			d := r.connect(r.sess.ID)
			id := r.ask("apr_lid")
			d.leave()

			code, body := r.click(id, approve)
			if code != http.StatusOK || !strings.Contains(body, "已记下，设备回来后") {
				t.Fatalf("answer while the lid is closed: %d %s", code, body)
			}
			r.wantSaid("已记下，设备回来后")
			if got := r.session().Status; got != domain.SessionWaitingApproval {
				t.Fatalf("session claims %s although the device heard nothing", got)
			}
			if r.waiting() != 0 {
				t.Fatal("answered request still listed")
			}

			d = r.connect(r.sess.ID)
			got := d.decisions()
			if len(got) != 1 || got[0].ApprovalID != id || got[0].Approved != approve {
				t.Fatalf("device heard %+v", got)
			}
			if s := r.session().Status; s != domain.SessionRunning {
				t.Fatalf("session is %s after the device heard", s)
			}
			r.event(protocol.EventAssistantDelta, map[string]string{"text": "好"})
			d.leave()
			if again := r.connect(r.sess.ID).decisions(); len(again) != 0 {
				t.Fatalf("sent again: %+v", again)
			}
		})
	}
}

func TestDecisionSurvivesHubRestart(t *testing.T) {
	r := newApprovalRig(t)
	d := r.connect(r.sess.ID)
	id := r.ask("apr_restart")
	d.leave()
	r.click(id, true)
	r.h = New(r.h.store, r.h.vault, Config{})
	if got := r.connect(r.sess.ID).decisions(); len(got) != 1 || !got[0].Approved {
		t.Fatalf("device heard %+v", got)
	}
}

// A sleeping laptop leaves a socket the Hub can still write to for minutes.
func TestDecisionSurvivesHalfOpenConnection(t *testing.T) {
	for _, wake := range []string{"replaced by reconnect", "reconnect replays an older event", "noticed, then Hub restarted"} {
		t.Run(wake, func(t *testing.T) {
			r := newApprovalRig(t)
			d := r.connect(r.sess.ID)
			id := r.ask("apr_asleep")
			d.asleep.Store(true)
			if code, body := r.click(id, true); code != http.StatusOK {
				t.Fatalf("approve: %d %s", code, body)
			}
			if got := d.decisions(); len(got) != 1 {
				t.Fatalf("wrote %+v", got)
			}
			switch wake {
			case "reconnect replays an older event": // written before the answer, so no proof that it arrived
				r.late = &protocol.NodeEventParams{Seq: 9, SessionID: r.sess.ID, EventType: protocol.EventAssistantDelta, Payload: json.RawMessage(`{"text":"稍等"}`)}
			case "noticed, then Hub restarted":
				d.leave()
				waitForCondition(t, 3*time.Second, func() bool { return r.session().Status == domain.SessionWaitingApproval }, "decision no longer trusted")
				r.h = New(r.h.store, r.h.vault, Config{})
			}
			d = r.connect(r.sess.ID)
			if got := d.decisions(); len(got) != 1 || !got[0].Approved {
				t.Fatalf("after waking up the device heard %+v", got)
			}
			if got := d.decisions(); len(got) != 0 {
				t.Fatalf("heartbeat repeated it: %+v", got)
			}
			if s := r.session().Status; s != domain.SessionRunning {
				t.Fatalf("session is %s", s)
			}
		})
	}
}

func TestDecisionExpiresBeforeDeviceReturns(t *testing.T) {
	for _, tick := range []bool{true, false} {
		r := newApprovalRig(t)
		d := r.connect(r.sess.ID)
		id := r.ask("apr_weekend")
		d.leave()
		r.click(id, true)
		r.now = r.now.Add(13 * time.Hour)
		if tick {
			r.h.expireApprovals(t.Context())
			r.wantSaid("过期", "要继续就直接说")
		}
		if got := r.connect(r.sess.ID).decisions(); len(got) != 1 || got[0].Approved {
			t.Fatalf("a stale approval ran: %+v", got)
		}
		r.wantSaid("git push origin main", "过期")
		if n := strings.Count(r.said(), "过期"); n != 1 {
			t.Errorf("told the owner %d times", n)
		}
		if got := r.approval(id).Status; got != domain.ApprovalExpired {
			t.Errorf("approval is %s", got)
		}
	}
}

// The laptop rebooted: nobody can say whether the step ran.
func TestDecisionOutlivesItsExecutor(t *testing.T) {
	for _, noticed := range []bool{true, false} {
		r := newApprovalRig(t)
		d := r.connect(r.sess.ID)
		id := r.ask("apr_reboot")
		d.asleep.Store(true)
		if noticed {
			d.leave()
		}
		r.click(id, true)
		d = r.connect()
		r.wantSaid("没有确认收到你的批准", "请先核对")
		if got := r.approval(id).Status; got != domain.ApprovalExpired {
			t.Errorf("approval is %s", got)
		}
		if got := r.session().Status; got != domain.SessionOutcomeUnknown {
			t.Errorf("session is %s", got)
		}
		if got := d.decisions(); len(got) != 0 {
			t.Fatalf("sent to a dead session: %+v", got)
		}
	}
}

// A computer that lost power never answers on its old connection. The Hub must not wait for it.
func TestReconnectDoesNotWaitForTheOldConnection(t *testing.T) {
	r := newApprovalRig(t)
	hdr := http.Header{"Authorization": {"Bearer " + deviceToken}, "X-Alex-Node-Id": {"nod_laptop"}}
	dead, resp, err := websocket.Dial(t.Context(), "ws"+strings.TrimPrefix(r.srv.URL, "http"), &websocket.DialOptions{HTTPHeader: hdr})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dead.CloseNow() }()
	waitForCondition(t, 3*time.Second, func() bool { return r.h.nodes.IsOnline("nod_laptop") }, "device online")
	began := time.Now()
	r.connect(r.sess.ID)
	if took := time.Since(began); took > 2*time.Second {
		t.Fatalf("every device was out of reach for %v", took)
	}
}

func TestDenialEndsTheWait(t *testing.T) {
	r := newApprovalRig(t)
	d := r.connect(r.sess.ID)
	id := r.ask("apr_deny")
	if code, body := r.click(id, false); code != http.StatusOK {
		t.Fatalf("deny: %d %s", code, body)
	}
	if got := d.decisions(); len(got) != 1 || got[0].Approved {
		t.Fatalf("device heard %+v", got)
	}
	th, err := r.h.store.GetThread(t.Context(), r.th.ID)
	if err != nil || th.Status != "running" || r.session().Status != domain.SessionRunning {
		t.Fatalf("still shown as waiting for approval: %s %v", th.Status, err)
	}
}

// Losing the device between promotion and delivery must not fail the task.
func TestQueuedDecisionSurvivesDisconnect(t *testing.T) {
	r := newApprovalRig(t)
	d := r.connect(r.sess.ID)
	id := r.ask("apr_slot")
	for _, other := range []domain.SessionID{"ses_a", "ses_b"} {
		if ok, _ := r.h.slots.TryAcquire(r.th.AgentID, 2, QueuedTurn{SessionID: other, ThreadID: "thr_other"}); !ok {
			t.Fatal("slot not free")
		}
	}
	if code, body := r.click(id, true); code != http.StatusOK {
		t.Fatalf("approve: %d %s", code, body)
	}
	if got := d.decisions(); len(got) != 0 {
		t.Fatalf("ran without a slot: %+v", got)
	}
	d.leave()
	for _, next := range r.h.slots.Complete(r.th.AgentID, "ses_a") {
		r.h.dispatchPromoted(t.Context(), next)
	}
	if got := r.session().Status; got != domain.SessionWaitingApproval {
		t.Fatalf("session is %s", got)
	}
	if got := r.connect(r.sess.ID).decisions(); len(got) != 1 || !got[0].Approved {
		t.Fatalf("device heard %+v", got)
	}
}

// Two answers wait for one free slot. Whoever gets it must hear both, or the turn never ends.
func TestBothAnswersArriveOnceASlotIsFree(t *testing.T) {
	r := newApprovalRig(t)
	d := r.connect(r.sess.ID)
	one, two := r.ask("apr_one"), r.ask("apr_two")
	for _, other := range []domain.SessionID{"ses_a", "ses_b"} {
		if ok, _ := r.h.slots.TryAcquire(r.th.AgentID, 2, QueuedTurn{SessionID: other, ThreadID: "thr_other"}); !ok {
			t.Fatal("slot not free")
		}
	}
	r.click(one, true)
	r.click(two, false)
	if got := d.decisions(); len(got) != 0 {
		t.Fatalf("ran without a slot: %+v", got)
	}
	for _, next := range r.h.slots.Complete(r.th.AgentID, "ses_a") {
		r.h.dispatchPromoted(t.Context(), next)
	}
	heard := map[domain.ApprovalID]bool{}
	for _, p := range d.decisions() {
		if _, twice := heard[p.ApprovalID]; twice {
			t.Errorf("%s was sent twice", p.ApprovalID)
		}
		heard[p.ApprovalID] = p.Approved
	}
	if len(heard) != 2 || !heard[one] || heard[two] {
		t.Fatalf("device heard %v", heard)
	}
	if st := r.h.slots.Status(r.th.AgentID, 2); st.Queued != 0 || st.Active != 2 {
		t.Fatalf("slots %+v", st)
	}
}

// Built-in tools read the answer later; a closed laptop must not hold it back.
func TestAnswerToFinishedTurnNeedsNoDevice(t *testing.T) {
	r := newApprovalRig(t)
	a, err := r.h.store.CreateApproval(t.Context(), domain.Approval{ID: "ask_merge", SessionID: r.sess.ID, ThreadID: r.th.ID, NodeID: "nod_laptop", Kind: domain.ApprovalPlanConfirm, Payload: "要不要现在合并", CreatedAt: r.now})
	if err != nil {
		t.Fatal(err)
	}
	r.event(protocol.EventSessionCompleted, map[string]any{})
	if code, body := r.click(a.ID, true); code != http.StatusOK || strings.Contains(body, "设备回来") {
		t.Fatalf("answer: %d %s", code, body)
	}
}

func TestFeishuApprovalWhileDeviceIsAway(t *testing.T) {
	ctx := t.Context()
	mock := newMockFeishuOpenAPI(t)
	h, _ := setupFeishuLiveHub(t, mock, true)
	defer h.StopFeishu(ctx)
	res, err := h.HandleFeishuInbound(ctx, FeishuInboundEvent{MessageID: "om_away", ChatID: "oc_away", ChatType: "p2p", SenderID: "ou_owner", MsgType: "text", Text: "推送发布分支"})
	if err != nil {
		t.Fatal(err)
	}
	ask, _ := json.Marshal(map[string]any{"approval_id": "apr_away", "payload": `{"command":"git push origin main"}`})
	h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: res.SessionID, EventType: protocol.EventApprovalRequested, Payload: ask})
	h.nodes.DisconnectNode("nod_test")
	resp, err := h.handleFeishuCardAction(ctx, &callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
		Operator: &callback.Operator{OpenID: "ou_owner"},
		Action:   &callback.CallBackAction{Value: map[string]any{"action": "approval_resolve", "approval_id": "apr_away", "decision": "approve"}},
	}})
	if err != nil || resp.Toast == nil || resp.Toast.Type != "success" || !strings.Contains(resp.Toast.Content, "设备回来后执行") {
		t.Fatalf("approving on the phone: %+v %v", resp.Toast, err)
	}
	if err := h.ResolveApproval(ctx, "apr_away", true, "owner", ""); !errors.Is(err, store.ErrApprovalClosed) {
		t.Fatalf("second answer: %v", err)
	}
}
