package hub

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// handAdapter is an executor that does what the test tells it to.
type handAdapter struct {
	events  chan protocol.AdapterEvent
	started chan domain.SessionID
	asked   chan protocol.AdapterStartRequest // what it was started with, if a test wants to know
	stopped chan domain.SessionID             // likewise
	allowed chan domain.ApprovalID
	line    sync.RWMutex // files wait while a test holds it
}

func (a *handAdapter) Kind() domain.HarnessKind { return domain.HarnessFake }
func (a *handAdapter) StartOrResume(_ context.Context, req protocol.AdapterStartRequest) error {
	if a.started <- req.SessionID; a.asked != nil {
		a.asked <- req
	}
	return nil
}
func (a *handAdapter) Steer(context.Context, domain.SessionID, string, ...protocol.StagedAttachment) error {
	return nil
}
func (a *handAdapter) Interrupt(_ context.Context, sid domain.SessionID) error {
	if a.stopped != nil {
		a.stopped <- sid
	}
	return nil
}
func (a *handAdapter) ResolveApproval(_ context.Context, _ domain.SessionID, id domain.ApprovalID, _ bool) error {
	if a.allowed != nil {
		a.allowed <- id
	}
	return nil
}
func (a *handAdapter) Events() <-chan protocol.AdapterEvent { return a.events }
func (a *handAdapter) Close(context.Context) error          { return nil }

func full(t *testing.T, h *Hub, on bool) {
	t.Helper()
	pragma := "PRAGMA query_only=0"
	if on {
		pragma = "PRAGMA query_only=1"
	}
	if _, err := h.store.Writer().ExecContext(t.Context(), pragma); err != nil {
		t.Fatal(err)
	}
}

func rows(t *testing.T, h *Hub, query string, args ...any) (n int) {
	t.Helper()
	if err := h.store.Reader().QueryRowContext(t.Context(), query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// A full disk is Alex's own trouble. The device program is the real one: those
// already installed send their records again too.
func TestDeviceStaysWhileAlexCannotStore(t *testing.T) {
	h := newTestHub(t)
	h.nodes.retry = 50 * time.Millisecond
	id := domain.NodeID("nod_mac")
	if err := h.store.UpsertNode(t.Context(), domain.Node{ID: id, Name: "mac", AuthTokenHash: store.HashToken("t"), Status: domain.NodeOffline}); err != nil {
		t.Fatal(err)
	}
	var connections atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		connections.Add(1)
		h.nodes.ServeWS(w, r)
	}))
	defer srv.Close()
	hand := &handAdapter{events: make(chan protocol.AdapterEvent, 16), started: make(chan domain.SessionID, 1)}
	d, err := node.NewDaemon(t.Context(), node.DaemonConfig{NodeID: string(id), NodeName: "mac", NodeDir: t.TempDir(), BearerToken: "t",
		HubWSURL: "ws" + strings.TrimPrefix(srv.URL, "http"), Harnesses: []domain.NodeHarness{{Harness: domain.HarnessFake, Status: "ready"}},
		Adapters: map[domain.HarnessKind]protocol.HarnessAdapter{domain.HarnessFake: hand}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close(context.WithoutCancel(t.Context())) }()
	go func() { _ = d.Run(t.Context()) }()
	if err := d.WaitConnected(t.Context()); err != nil {
		t.Fatal(err)
	}

	sent := chat(t, h, "生成压测报表", nil)
	sid := <-hand.started
	hand.events <- protocol.AdapterEvent{SessionID: sid, Kind: "started", CLISessionID: "native"}
	hand.events <- protocol.AdapterEvent{SessionID: sid, Kind: "tool_started", ToolCallID: "t1", ToolKind: "command", ToolName: "shell", ToolTarget: "make bench"}
	waitForCondition(t, 3*time.Second, func() bool { return rows(t, h, "SELECT count(*) FROM tool_runs") == 1 }, "the first step")

	full(t, h, true)
	for _, ev := range []protocol.AdapterEvent{
		{Kind: "tool_completed", ToolCallID: "t1", ToolKind: "command", ToolName: "shell", ToolTarget: "make bench", ToolStatus: "ok"},
		{Kind: "usage", InputTokens: 100, OutputTokens: 7}, {Kind: "message", Text: "报表做好了"}, {Kind: "completed"},
	} {
		ev.SessionID = sid
		hand.events <- ev
	}
	time.Sleep(time.Second)
	if n := connections.Load(); n != 1 || !h.nodes.IsOnline(id) {
		t.Fatalf("the device had to connect %d times", n)
	}
	full(t, h, false)
	waitForCondition(t, 5*time.Second, func() bool { return openThread(t, h, sent.ThreadID).Session.Status == domain.SessionCompleted }, "the turn to end")
	v := openThread(t, h, sent.ThreadID)
	if strings.Count(v.said(), "报表做好了") != 1 || strings.Contains(v.said(), "没能存下来") {
		t.Fatalf("lost, doubled or given up:\n%s", v.said())
	}
	if n := rows(t, h, "SELECT count(*) FROM usage_events"); n != 1 {
		t.Fatalf("usage counted %d times", n)
	}
	if n := rows(t, h, "SELECT count(*) FROM tool_runs WHERE status='ok'"); n != 1 {
		t.Fatalf("%d finished steps", n)
	}
	if n := connections.Load(); n != 1 {
		t.Fatalf("the device had to connect %d times", n)
	}
}

// While its ending waits to be stored, a turn is no longer among those the device
// runs. That must not pass for a turn that got lost.
func TestEndedTurnIsNotGivenUpWhileItsEndingCannotBeStored(t *testing.T) {
	h := newTestHub(t)
	oneAtATime(t, h)
	h.nodes.retry = 20 * time.Millisecond
	mac := newStopDevice(t, h, "mac")
	sent := chat(t, h, "生成压测报表", nil)
	cmd := mac.dispatched(1)
	next := chat(t, h, "整理会议纪要", nil)
	h.SetClock(func() time.Time { return time.Now().Add(time.Hour) })
	resend := func() (n int) {
		mac.mu.Lock()
		defer mac.mu.Unlock()
		for _, m := range mac.got {
			var r protocol.NodeRegisterResult
			if m.Method == "" && json.Unmarshal(m.Result, &r) == nil && r.NodeID == mac.id {
				n++
			}
		}
		return n
	}

	full(t, h, true)
	seq := mac.emit(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": "报表做好了"}))
	mac.emit(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
	waitForCondition(t, 3*time.Second, func() bool { return resend() == 1 }, "being asked for the records again")
	full(t, h, false)
	mac.heartbeat()
	mac.seq = seq - 1
	mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": "报表做好了"}))
	mac.heartbeat()
	mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
	if v := openThread(t, h, sent.ThreadID); v.Session.Status != domain.SessionCompleted || strings.Count(v.said(), "报表做好了") != 1 || strings.Contains(v.said(), "中断") {
		t.Fatalf("%s\n%s", v.Session.Status, v.said())
	}
	if got := mac.dispatched(2); got.SessionID != next.SessionID {
		t.Fatalf("what waited behind it: %+v", got)
	}
}

// refuse makes the database turn one kind of record down, whatever it is asked.
func refuse(t *testing.T, h *Hub, when string) {
	t.Helper()
	if _, err := h.store.Writer().ExecContext(t.Context(), "CREATE TRIGGER refuse_"+domain.NewID("x")+" BEFORE "+when+" BEGIN SELECT RAISE(ABORT,'not a valid record'); END"); err != nil {
		t.Fatal(err)
	}
}

func TestRecordThatCannotBeStoredIsSkippedWithAWord(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	refuse(t, h, "INSERT ON tool_runs WHEN NEW.target='bad'")
	refuse(t, h, "INSERT ON messages WHEN NEW.content='bad'")
	sent := chat(t, h, "生成压测报表", nil)
	cmd := mac.dispatched(1)
	conn := h.nodes.conn(mac.id)
	for _, id := range []string{"t1", "t2"} {
		mac.event(cmd.SessionID, protocol.EventToolStarted, ending(cmd, map[string]any{"id": id, "kind": "command", "tool": "shell", "target": "bad"}))
	}
	mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": "bad"}))
	mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": "报表做好了"}))
	mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
	if h.nodes.conn(mac.id) != conn {
		t.Fatal("one bad record cost the device its connection")
	}
	v := openThread(t, h, sent.ThreadID)
	if v.Session.Status != domain.SessionCompleted || strings.Count(v.said(), "报表做好了") != 1 {
		t.Fatalf("what came after it: %s\n%s", v.Session.Status, v.said())
	}
	if strings.Count(v.said(), "执行记录没能存下来") != 1 || strings.Count(v.said(), "一段回答没能存下来") != 1 {
		t.Fatalf("nobody is told, or told over and over:\n%s", v.said())
	}
}

func TestTurnWhoseEndingCannotBeStoredIsSettled(t *testing.T) {
	h := newTestHub(t)
	oneAtATime(t, h)
	mac := newStopDevice(t, h, "mac")
	refuse(t, h, "UPDATE ON instructions WHEN NEW.delivery='done'")
	sent := chat(t, h, "生成压测报表", nil)
	cmd := mac.dispatched(1)
	next := chat(t, h, "整理会议纪要", nil)
	mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
	if got := mac.dispatched(2); got.SessionID != next.SessionID {
		t.Fatalf("what waited behind it is still waiting, %s came", got.SessionID)
	}
	v := openThread(t, h, sent.ThreadID)
	if v.Thread.Status == "running" || !strings.Contains(v.said(), "收尾没能存下来") {
		t.Fatalf("%s\n%s", v.Thread.Status, v.said())
	}
	if left, err := h.store.OpenDeliveries(t.Context()); err != nil || len(left) != 1 || left[0].Item.SessionID != next.SessionID {
		t.Fatalf("still open: %+v %v", left, err)
	}
}

// An approval nobody can see would hold its turn for good.
func TestApprovalThatCannotBeStoredIsRefused(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	refuse(t, h, "INSERT ON approvals")
	sent := chat(t, h, "推送发布分支", nil)
	cmd := mac.dispatched(1)
	mac.event(cmd.SessionID, protocol.EventApprovalRequested, ending(cmd, map[string]any{"approval_id": "apr_1", "kind": "tool_perm", "payload": `{"command":"git push"}`}))
	var p protocol.ResolveApprovalParams
	mac.wait(protocol.MethodResolveApproval, 1, &p)
	if p.ApprovalID != "apr_1" || p.Approved || p.SessionID != cmd.SessionID {
		t.Fatalf("answered %+v", p)
	}
	if v := openThread(t, h, sent.ThreadID); !strings.Contains(v.said(), "已经替你拒绝") {
		t.Fatal(v.said())
	}
}

// Not everything that goes wrong is the database's doing. Whatever keeps going
// wrong with one record must not hold up the ones behind it forever.
func TestRecordThatKeepsFailingIsSkipped(t *testing.T) {
	h := newTestHub(t)
	h.nodes.retry = 5 * time.Millisecond
	mac := newStopDevice(t, h, "mac")
	tries := 0
	take := h.nodes.onEvent
	h.nodes.onEvent = func(ctx context.Context, ev protocol.NodeEventParams) error {
		if ev.EventType == protocol.EventActivityNote {
			tries++
			return errors.New("no idea what to do with this")
		}
		return take(ctx, ev)
	}
	sent := chat(t, h, "生成压测报表", nil)
	cmd := mac.dispatched(1)
	note := mac.seq + 1
	for range recordTries {
		mac.seq = note - 1
		mac.emit(cmd.SessionID, protocol.EventActivityNote, ending(cmd, map[string]any{"text": "看一下"}))
	}
	mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
	if v := openThread(t, h, sent.ThreadID); v.Session.Status != domain.SessionCompleted || tries != recordTries {
		t.Fatalf("%s after %d tries", v.Session.Status, tries)
	}
}
