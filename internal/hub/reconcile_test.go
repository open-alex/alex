package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

func TestReconcileOrphanSessionsRespectsActiveAndGraceAge(t *testing.T) {
	ctx := context.Background()
	h := newTestHub(t)
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	h.SetClock(func() time.Time { return now })

	ag, per, err := h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	chat, _ := h.store.UpsertChat(ctx, domain.Chat{Channel: "web", ExternalChatID: "rec", AgentID: ag.ID, PersonaID: per.ID})
	mkSess := func(sid, tid, nid string, updated time.Time) {
		_, _ = h.store.CreateThread(ctx, domain.Thread{ID: domain.ThreadID(tid), ChatID: chat.ID, AgentID: ag.ID, PersonaID: per.ID, Status: "running", SlotState: domain.SlotActive}, store.ByOwner)
		_, _ = h.store.CreateSession(ctx, domain.Session{
			ID: domain.SessionID(sid), ThreadID: domain.ThreadID(tid), NodeID: domain.NodeID(nid),
			Harness: domain.HarnessCodex, Status: domain.SessionRunning, UpdatedAt: updated,
		})
		_, _ = h.store.Writer().ExecContext(ctx, `UPDATE sessions SET updated_at=? WHERE id=?`, updated.UTC().Format(time.RFC3339Nano), sid)
	}

	mkSess("ses_orphan", "thr_orphan", "nod_a", now.Add(-30*time.Second))
	mkSess("ses_active", "thr_active", "nod_a", now.Add(-30*time.Second))
	mkSess("ses_fresh", "thr_fresh", "nod_a", now.Add(-1*time.Second))
	mkSess("ses_offline", "thr_offline", "nod_off", now.Add(-60*time.Second))
	_, _ = h.store.UpsertToolRun(ctx, domain.ToolRun{
		ID:        "trn_orphan_run",
		SessionID: "ses_orphan",
		ThreadID:  "thr_orphan",
		Kind:      "command",
		Tool:      "shell",
		Target:    "rg --files",
		Status:    "running",
		StartedAt: now.Add(-30 * time.Second),
	})

	n, err := h.ReconcileOrphanSessions(ctx, "nod_a", []domain.SessionID{"ses_active"}, 5*time.Second)
	if err != nil || n != 1 {
		t.Fatalf("expected 1 orphan reconciled on nod_a, got n=%d err=%v", n, err)
	}
	if s, _ := h.store.GetSession(ctx, "ses_orphan"); s.Status != domain.SessionOutcomeUnknown {
		t.Fatalf("expected ses_orphan=outcome_unknown, got %s", s.Status)
	}
	if runs, _ := h.store.ListToolRunsBySession(ctx, "ses_orphan", 10); len(runs) != 1 || runs[0].Status != "interrupted" || runs[0].CompletedAt == nil {
		t.Fatalf("expected orphan running tool_run finalized as interrupted, got %+v", runs)
	}
	if th, _ := h.store.GetThread(ctx, "thr_orphan"); th.Status != "outcome_unknown" {
		t.Fatalf("expected thr_orphan=outcome_unknown, got %s", th.Status)
	}
	msgs, _ := h.store.ListMessages(ctx, "thr_orphan", 5)
	if len(msgs) != 1 || !strings.Contains(msgs[0].Content, "中断") || strings.Contains(msgs[0].Content, "outcome_unknown") || strings.Contains(msgs[0].Content, "hub restarted") {
		t.Fatalf("expected clean humanized Chinese interrupt notice on orphan thread, got %+v", msgs)
	}
	if s, _ := h.store.GetSession(ctx, "ses_active"); s.Status != domain.SessionRunning {
		t.Fatalf("active session must stay running, got %s", s.Status)
	}
	if s, _ := h.store.GetSession(ctx, "ses_fresh"); s.Status != domain.SessionRunning {
		t.Fatalf("fresh (<5s) session must stay running, got %s", s.Status)
	}

	offN, err := h.ReconcileOfflineOrphans(ctx, 5*time.Second)
	if err != nil || offN != 2 {
		t.Fatalf("expected 2 offline orphans reconciled (ses_offline + offline-node ses_active), got n=%d err=%v", offN, err)
	}
	if s, _ := h.store.GetSession(ctx, "ses_offline"); s.Status != domain.SessionOutcomeUnknown {
		t.Fatalf("expected ses_offline=outcome_unknown, got %s", s.Status)
	}
	if s, _ := h.store.GetSession(ctx, "ses_fresh"); s.Status != domain.SessionRunning {
		t.Fatalf("fresh offline session (<5s) must stay running, got %s", s.Status)
	}
}

func TestToolRunEventsPersistAttachAndStreamSSE(t *testing.T) {
	ctx := context.Background()
	h := newTestHub(t)
	ag, per, err := h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	chat, _ := h.store.UpsertChat(ctx, domain.Chat{Channel: "web", ExternalChatID: "tr", AgentID: ag.ID, PersonaID: per.ID})
	th, _ := h.store.CreateThread(ctx, domain.Thread{ChatID: chat.ID, AgentID: ag.ID, PersonaID: per.ID}, store.ByOwner)
	sess, _ := h.store.CreateSession(ctx, domain.Session{
		ID: "ses_tr", ThreadID: th.ID, NodeID: "nod_1", Harness: domain.HarnessCodex, Status: domain.SessionRunning,
	})

	ch, unsub := h.Bus().Subscribe()
	defer unsub()

	startPayload, _ := json.Marshal(map[string]any{
		"id":            "call_1",
		"kind":          "command",
		"tool":          "shell",
		"target":        "go test ./...",
		"input_preview": "go test ./...",
	})
	h.handleNodeEvent(ctx, protocol.NodeEventParams{
		NodeID: "nod_1", Seq: 1, SessionID: sess.ID,
		EventType: protocol.EventToolStarted, Payload: startPayload,
	})
	donePayload, _ := json.Marshal(map[string]any{
		"id":             "call_1",
		"kind":           "command",
		"tool":           "shell",
		"output_preview": "ok github.com/open-alex/alex/internal/hub 1.2s",
		"status":         "ok",
		"duration_ms":    1200,
	})
	h.handleNodeEvent(ctx, protocol.NodeEventParams{
		NodeID: "nod_1", Seq: 2, SessionID: sess.ID,
		EventType: protocol.EventToolCompleted, Payload: donePayload,
	})
	msgPayload, _ := json.Marshal(map[string]any{"text": "All tests passed."})
	h.handleNodeEvent(ctx, protocol.NodeEventParams{
		NodeID: "nod_1", Seq: 3, SessionID: sess.ID,
		EventType: protocol.EventAssistantMessage, Payload: msgPayload,
	})

	// Verify SSE events emitted.
	var sawStart, sawDone bool
	for i := 0; i < 3; i++ {
		select {
		case ev := <-ch:
			if ev.Type == protocol.EventToolStarted {
				sawStart = true
			}
			if ev.Type == protocol.EventToolCompleted {
				sawDone = true
			}
		default:
		}
	}
	if !sawStart || !sawDone {
		t.Fatalf("expected SSE tool.started and tool.completed, got start=%v done=%v", sawStart, sawDone)
	}

	// Verify persisted BuildThreadExtras carries attached message_id + full fields.
	extras := h.BuildThreadExtras(ctx, sess)
	if len(extras.ToolRuns) != 1 {
		t.Fatalf("expected 1 persisted tool_run, got %+v", extras.ToolRuns)
	}
	tr := extras.ToolRuns[0]
	if tr.MessageID == "" || tr.Kind != "command" || tr.Target != "go test ./..." || tr.Status != "ok" || tr.DurationMS != 1200 {
		t.Fatalf("unexpected persisted tool_run: %+v", tr)
	}
}

func TestFinalizeOrphanedToolRuns(t *testing.T) {
	ctx := context.Background()
	h := newTestHub(t)
	now := time.Date(2026, 12, 19, 13, 0, 0, 0, time.UTC)

	ag, per, err := h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	chat, _ := h.store.UpsertChat(ctx, domain.Chat{Channel: "web", ExternalChatID: "fin", AgentID: ag.ID, PersonaID: per.ID})
	th, _ := h.store.CreateThread(ctx, domain.Thread{ChatID: chat.ID, AgentID: ag.ID, PersonaID: per.ID}, store.ByOwner)

	mk := func(sid string, st domain.SessionStatus, trID string) {
		_, _ = h.store.CreateSession(ctx, domain.Session{
			ID: domain.SessionID(sid), ThreadID: th.ID, NodeID: "nod_1", Harness: domain.HarnessCodex, Status: st,
		})
		_, _ = h.store.UpsertToolRun(ctx, domain.ToolRun{
			ID: trID, SessionID: domain.SessionID(sid), ThreadID: th.ID,
			Kind: "command", Tool: "shell", Status: "running", StartedAt: now.Add(-15 * time.Second),
		})
	}
	mk("ses_done", domain.SessionCompleted, "trn_done")
	mk("ses_unk", domain.SessionOutcomeUnknown, "trn_unk")
	mk("ses_live", domain.SessionRunning, "trn_live")

	updated, err := h.store.FinalizeOrphanedToolRuns(ctx, now)
	if err != nil || updated != 2 {
		t.Fatalf("expected 2 orphaned tool runs finalized, got %d err=%v", updated, err)
	}
	check := func(sid, want string, wantDone bool) {
		runs, err := h.store.ListToolRunsBySession(ctx, domain.SessionID(sid), 5)
		if err != nil || len(runs) != 1 || runs[0].Status != want {
			t.Fatalf("session %s: want status=%s got %+v err=%v", sid, want, runs, err)
		}
		if wantDone && (runs[0].CompletedAt == nil || runs[0].DurationMS < 1000) {
			t.Fatalf("session %s: expected CompletedAt & DurationMS>=1000, got %+v", sid, runs[0])
		}
		if !wantDone && runs[0].CompletedAt != nil {
			t.Fatalf("session %s: active tool_run must stay running, got %+v", sid, runs[0])
		}
	}
	check("ses_done", "ok", true)
	check("ses_unk", "interrupted", true)
	check("ses_live", "running", false)
}

func TestNodeHubHandlesLargeFrameOver32KiB(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	h := newTestHub(t)

	const tok = "test-large-frame-token"
	nodeRec := domain.Node{
		ID:            "nod_large",
		Name:          "large-node",
		AuthTokenHash: store.HashToken(tok),
		Status:        domain.NodeOffline,
	}
	if err := h.store.UpsertNode(ctx, nodeRec); err != nil {
		t.Fatal(err)
	}

	gotAck := make(chan int64, 1)
	srv := httptest.NewServer(http.HandlerFunc(h.nodes.ServeWS))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer "+tok)
	hdr.Set("X-Alex-Node-ID", string(nodeRec.ID))
	c, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: hdr})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatalf("dial ws failed: %v", err)
	}
	defer func() { _ = c.Close(websocket.StatusNormalClosure, "done") }()
	c.SetReadLimit(protocol.MaxWSFrameBytes)
	register(t, c, `{"protocol_version":1}`)

	bigOutput := strings.Repeat("x", 140*1024)
	evPayload, _ := json.Marshal(map[string]any{
		"id":             "call_big",
		"kind":           "command",
		"tool":           "shell",
		"output_preview": bigOutput,
		"status":         "ok",
	})
	params, _ := json.Marshal(protocol.NodeEventParams{
		Seq:       1,
		SessionID: "ses_big",
		EventType: protocol.EventToolCompleted,
		Payload:   evPayload,
	})
	frame, _ := json.Marshal(protocol.WireMessage{
		JSONRPC: "2.0",
		Method:  protocol.MethodNodeEvent,
		Params:  params,
	})
	if err := c.Write(ctx, websocket.MessageText, frame); err != nil {
		t.Fatalf("write large frame failed: %v", err)
	}

	go func() {
		_, data, err := c.Read(ctx)
		if err != nil {
			return
		}
		var msg protocol.WireMessage
		if json.Unmarshal(data, &msg) == nil && msg.Method == protocol.MethodAckEvents {
			var ack protocol.AckEventsParams
			if json.Unmarshal(msg.Params, &ack) == nil {
				gotAck <- ack.UpToSeq
			}
		}
	}()

	select {
	case seq := <-gotAck:
		if seq != 1 {
			t.Fatalf("expected ack seq=1, got %d", seq)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for hub ack on >128KiB frame")
	}
}

// A page that moves on abandons its request, for example the refresh right
// after Stop. That must not take the whole device offline.
func TestAbandonedWebRequestKeepsDeviceOnline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	h := newTestHub(t)
	const tok = "test-abandoned-request-token"
	n := domain.Node{ID: "nod_steady", Name: "steady", AuthTokenHash: store.HashToken(tok), Status: domain.NodeOffline}
	if err := h.store.UpsertNode(ctx, n); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(h.nodes.ServeWS))
	defer srv.Close()
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer "+tok)
	hdr.Set("X-Alex-Node-ID", string(n.ID))
	c, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), &websocket.DialOptions{HTTPHeader: hdr})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.CloseNow() }()
	register(t, c, `{"protocol_version":1}`)
	for !h.nodes.IsOnline(n.ID) && ctx.Err() == nil {
		time.Sleep(time.Millisecond)
	}

	gone, leave := context.WithCancel(ctx)
	leave()
	for range 20 {
		_, _ = h.nodes.callRPC(gone, n.ID, protocol.MethodNodeWorkdirInfo, protocol.WorkdirInfo{}, time.Second)
	}
	if err := h.nodes.SendInterrupt(ctx, n.ID, protocol.InterruptTurnParams{CommandID: "cmd_next"}); err != nil {
		t.Fatalf("device dropped with the page: %v", err)
	}
	for {
		_, data, err := c.Read(ctx)
		if err != nil {
			t.Fatalf("device connection closed with the page: %v", err)
		}
		var msg protocol.WireMessage
		if json.Unmarshal(data, &msg) == nil && msg.Method == protocol.MethodInterruptTurn {
			return
		}
	}
}

// The device answered before its helper was cut off. If the interruption
// cannot be recorded, the very same delivery must still be recoverable.
func TestOrphanNoticeAndTurnSettleTogether(t *testing.T) {
	ctx := t.Context()
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	res := chat(t, h, "整理值班手册", nil)
	cmd := mac.dispatched(1)
	const answer = "手册已整理，附录还在核对。"
	mac.event(cmd.SessionID, protocol.EventSessionStarted, ending(cmd, map[string]any{"cli_session_ref": "ref-1", "checkpoint_ready": true}))
	mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": answer}))
	mac.event(cmd.SessionID, protocol.EventToolStarted, ending(cmd, map[string]any{"id": "appendix", "kind": "command", "tool": "Bash"}))
	mac.drop()

	sess := must(h.store.GetSession(ctx, res.SessionID))
	d := must(openTurns(ctx, h))[sess.ID]
	if d.Source != "chat" || d.Item.ID != cmd.CommandID || d.State != "sent" || !d.Reversible || d.Item.ReplyID == "" {
		t.Fatal("missing the sent chat turn with its recorded answer")
	}
	check := func(settled bool) {
		t.Helper()
		status, slot, tool, delivery, item := domain.SessionRunning, domain.SlotActive, "running", "sent", "in_flight"
		wantNotices := 0
		if settled {
			status, slot, tool, delivery, item = domain.SessionOutcomeUnknown, domain.SlotReleased, "interrupted", "needs_review", "needs_review"
			wantNotices = 1
		}
		v := openThread(t, h, res.ThreadID)
		if v.Session.ID != sess.ID || v.Session.Status != status || v.Thread.Status != string(status) || v.Thread.SlotState != slot || h.AtRest(ctx, res.ThreadID) != settled {
			t.Fatalf("settled=%v: session %s, thread %s, slot %s", settled, v.Session.Status, v.Thread.Status, v.Thread.SlotState)
		}
		answers, notices := 0, 0
		for _, m := range v.Messages {
			switch {
			case m.SenderType == "assistant":
				answers++
				if m.ID != d.Item.ReplyID || m.Content != answer {
					t.Fatal("the original answer was replaced")
				}
			case m.SenderID == "hub-interrupted":
				notices++
				if m.SenderType != "system" || m.SessionID != sess.ID || !strings.Contains(m.Content, "已经中断") {
					t.Fatal("wrong interruption notice")
				}
			}
		}
		if answers != 1 || notices != wantNotices {
			t.Fatalf("settled=%v: %d answers, %d notices", settled, answers, notices)
		}
		runs := must(h.store.ListToolRunsBySession(ctx, sess.ID, 10))
		if len(runs) != 1 || runs[0].ID != "appendix" || runs[0].Status != tool || (runs[0].CompletedAt != nil) != settled {
			t.Fatalf("settled=%v: expected the helper to be %s", settled, tool)
		}
		got, _, err := h.store.LastTurn(ctx, res.ThreadID)
		if err != nil || got.Item.ID != d.Item.ID || got.Item.ReplyID != d.Item.ReplyID || got.State != delivery || got.Item.Status != item {
			t.Fatalf("settled=%v: delivery %s, item %s, error %v", settled, got.State, got.Item.Status, err)
		}
	}
	check(false)
	for _, fault := range []string{
		"INSERT ON messages WHEN NEW.sender_id='hub-interrupted'",
		"UPDATE OF status ON tool_runs WHEN NEW.id='appendix'",
		"UPDATE OF delivery ON instructions WHEN NEW.delivery='needs_review'",
	} {
		mend := broken(t, h, fault)
		if giveUp(ctx, h, sess, d, orphanOnReturn) {
			t.Fatalf("settled with failed write: %s", fault)
		}
		check(false)
		if pending := must(openTurns(ctx, h))[sess.ID]; pending.Item.ID != d.Item.ID || !pending.Reversible {
			t.Fatal("the failed write removed the turn from recovery")
		}
		mend()
	}
	if _, _, _, err := h.store.AppendDraft(ctx, res.ThreadID, sess.ID, 1, "", "正在核对附录"); err != nil {
		t.Fatal(err)
	}
	stale := d
	stale.Item.ID = "earlier-command"
	if giveUp(ctx, h, sess, stale, orphanOnReturn) {
		t.Fatal("an older command interrupted the active turn")
	}
	draft := must(h.store.OpenDraft(ctx, res.ThreadID, sess.ID))
	if draft.Text != "正在核对附录" {
		t.Fatal("an older command closed the new draft")
	}
	mend := broken(t, h, "INSERT ON messages WHEN NEW.sender_id='hub-interrupted'")
	if giveUp(ctx, h, sess, d, orphanOnReturn) || must(h.store.OpenDraft(ctx, res.ThreadID, sess.ID)).ID != draft.ID {
		t.Fatal("lost the draft on rollback")
	}
	mend()
	if err := h.store.DropDraft(ctx, res.ThreadID, draft); err != nil {
		t.Fatal(err)
	}
	check(false)
	if !giveUp(ctx, h, sess, d, orphanOnReturn) {
		t.Fatal("could not settle the same turn after the write was repaired")
	}
	check(true)
	if giveUp(ctx, h, sess, d, orphanOnReturn) {
		t.Fatal("settled an already interrupted turn twice")
	}
	check(true)
}
