package plugin

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

type spyHandoffChannel struct {
	fakeChannel
	mu       sync.Mutex
	openReqs []TurnCardOpenRequest
	sessions []*fakeTurnSession
}

func (s *spyHandoffChannel) OpenTurnCard(_ context.Context, req TurnCardOpenRequest) (TurnCardSession, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess := &fakeTurnSession{updates: []TurnCardSnapshot{req.Snapshot}}
	s.openReqs = append(s.openReqs, req)
	s.sessions = append(s.sessions, sess)
	return sess, nil
}

func TestW53HandoffCardInPlaceUpdateAndLongTaskReply(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)
	ch := &spyHandoffChannel{}
	hub := &fakeHub{}
	rt, err := NewRuntime(hub, ch, RuntimeConfig{
		InstanceKey: "work",
		WebBaseURL:  "https://alex.example.com",
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	rt.now = func() time.Time { return now }
	rt.bindings["oc_chat1"] = &SessionBinding{
		SessionKey: "oc_chat1",
		Target:     ReplyTarget{ChatID: "oc_chat1", ChatType: "p2p"},
		ThreadID:   "th_origin",
	}
	rt.threadToKey["th_origin"] = "oc_chat1"

	// 1. matter.created opens positive action-first handoff card.
	rt.handleSSEEvent(context.Background(), SSEEvent{
		Event: "matter.created",
		Data: map[string]any{
			"matter_id":         "m_short",
			"thread_id":         "th_child_short",
			"origin_thread_id":  "th_origin",
			"origin_message_id": "om_user_short",
			"source_channel":    "mock-im:work",
			"node_id":           "devbox",
			"harness":           "codex",
			"readonly":          true,
			"title":             "Review MR !62",
		},
	})
	if len(ch.openReqs) != 1 {
		t.Fatalf("expected 1 handoff card opened, got %d", len(ch.openReqs))
	}
	if !strings.Contains(ch.openReqs[0].Snapshot.Phase, "已转交 devbox") {
		t.Fatalf("expected positive action-first phase, got %q", ch.openReqs[0].Snapshot.Phase)
	}

	// 2. Short task (5m <= 15m) completing with to_state=done updates the handoff card in place.
	now = now.Add(5 * time.Minute)
	rt.handleSSEEvent(context.Background(), SSEEvent{
		Event: "matter.milestone",
		Data: map[string]any{
			"matter_id":         "m_short",
			"matter_thread_id":  "th_child_short",
			"origin_thread_id":  "th_origin",
			"source_channel":    "mock-im:work",
			"title":             "Review MR !62",
			"to_state":          "done",
			"text":              "派生事项 **Review MR !62** 已进入「已完成」：发现 1 项信号量泄漏阻塞项。",
			"escalate_external": true,
		},
	})
	if len(ch.openReqs) != 1 {
		t.Fatalf("short task should update handoff card in place instead of opening a second card, got %d opened", len(ch.openReqs))
	}
	lastUpd := ch.sessions[0].updates[len(ch.sessions[0].updates)-1]
	if lastUpd.State != TurnStateCompleted || !strings.Contains(lastUpd.Markdown, "信号量泄漏") {
		t.Fatalf("expected in-place completed card update, got %+v", lastUpd)
	}

	// 3. Long task (20m > 15m) completing with to_state=done sends a fresh reply referencing origin_message_id.
	rt.handleSSEEvent(context.Background(), SSEEvent{
		Event: "matter.created",
		Data: map[string]any{
			"matter_id":         "m_long",
			"thread_id":         "th_child_long",
			"origin_thread_id":  "th_origin",
			"origin_message_id": "om_user_long",
			"source_channel":    "mock-im:work",
			"node_id":           "devbox",
			"harness":           "codex",
			"readonly":          true,
			"title":             "深度架构调研",
		},
	})
	now = now.Add(20 * time.Minute)
	rt.handleSSEEvent(context.Background(), SSEEvent{
		Event: "matter.milestone",
		Data: map[string]any{
			"matter_id":         "m_long",
			"matter_thread_id":  "th_child_long",
			"origin_thread_id":  "th_origin",
			"source_channel":    "mock-im:work",
			"title":             "深度架构调研",
			"to_state":          "done",
			"text":              "派生事项 **深度架构调研** 已进入「已完成」：报告已整理完毕。",
			"escalate_external": true,
		},
	})
	if len(ch.openReqs) != 3 {
		t.Fatalf("long task (>15m) should send a fresh reply card to alert mobile, got %d opened", len(ch.openReqs))
	}
	if ch.openReqs[2].Target.ReplyToMessageID != "om_user_long" {
		t.Fatalf("expected long-task completion to reply to om_user_long, got %q", ch.openReqs[2].Target.ReplyToMessageID)
	}

	// 4. P2-8: Even without in-memory handoffs entry (e.g. after bridge restart), matter.milestone
	// uses origin_message_id from SSE payload to thread-reply to the originating Feishu message.
	rt.handleSSEEvent(context.Background(), SSEEvent{
		Event: "matter.milestone",
		Data: map[string]any{
			"matter_id":         "m_after_restart",
			"matter_thread_id":  "th_child_restart",
			"origin_thread_id":  "th_origin",
			"origin_message_id": "om_orig_restart",
			"source_channel":    "mock-im:work",
			"title":             "Restarted Matter",
			"to_state":          "done",
			"text":              "重启后仍准确回复原消息。",
			"escalate_external": true,
		},
	})
	if len(ch.openReqs) != 4 || ch.openReqs[3].Target.ReplyToMessageID != "om_orig_restart" {
		t.Fatalf("expected post-restart milestone to fallback to origin_message_id, got %+v", ch.openReqs)
	}

	// 5. Self-Catch #5: Thread-only permission_request Gate (matter_id=="") routes via threadToKey
	// and computes threadWebURL instead of dropping or sending empty link.
	rt.handleSSEEvent(context.Background(), SSEEvent{
		Event: "gate.opened",
		Data: map[string]any{
			"source_channel":    "mock-im:work",
			"escalate_external": true,
			"gate": map[string]any{
				"id":        "gate_perm_1",
				"thread_id": "th_origin",
				"matter_id": "",
				"kind":      "permission_request",
				"priority":  "urgent",
				"title":     "需要授权飞书文档写入权限",
				"summary":   "缺少 docx 权限",
			},
		},
	})
	ch.fakeChannel.mu.Lock()
	gateCards := append([]GateCardRequest(nil), ch.gateCards...)
	ch.fakeChannel.mu.Unlock()
	if len(gateCards) != 1 || gateCards[0].Target.ChatID != "oc_chat1" || !strings.Contains(gateCards[0].WebURL, "t=th_origin") {
		t.Fatalf("expected thread-only permission gate card routed to oc_chat1 with thread WebURL, got %+v", gateCards)
	}

	// 6. Self-Catch #4: permission_gate resumed turn tracks & delivers reply even when MirrorWebTurns=false.
	rt.handleSSEEvent(context.Background(), SSEEvent{
		Event: "turn.created",
		Data: map[string]any{
			"thread_id":      "th_origin",
			"turn_id":        "turn_perm_resume",
			"run_id":         "run_perm_resume",
			"origin":         "system",
			"source_channel": "permission_gate",
		},
	})
	rt.mu.Lock()
	_, trackedPermRun := rt.turns["run_perm_resume"]
	rt.mu.Unlock()
	if !trackedPermRun {
		t.Fatalf("expected permission_gate resumed turn to be tracked when MirrorWebTurns=false")
	}

	// 7. P2-3: Slash command /stop still executes when replying to a quoted message carrying QuotedAttachments.
	if err := rt.HandleMessage(context.Background(), InboundMessage{
		Channel:   "mock-im",
		MessageID: "om_stop_cmd",
		Target:    ReplyTarget{ChatID: "oc_chat1", ChatType: "p2p"},
		Text:      "/stop",
		Quoted: &QuotedMessage{
			MessageID: "om_img_quoted",
			Text:      "[图片]",
		},
		QuotedAttachments: []RawInboundAttachment{{Kind: "image", Name: "quoted.png", Data: []byte("png")}},
	}); err != nil {
		t.Fatalf("HandleMessage /stop with QuotedAttachments: %v", err)
	}
	ch.fakeChannel.mu.Lock()
	sentTexts := append([]string(nil), ch.texts...)
	ch.fakeChannel.mu.Unlock()
	if len(sentTexts) == 0 || !strings.Contains(sentTexts[len(sentTexts)-1], "已请求中断任务") {
		t.Fatalf("expected /stop slash command to execute instead of dispatching prompt, sentTexts=%v", sentTexts)
	}
}

func TestHandoffCardTracksRunProgressElapsedAndFailureSettlement(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 14, 18, 20, 0, 0, time.UTC)
	ch := &spyHandoffChannel{}
	hub := &fakeHub{}
	rt, err := NewRuntime(hub, ch, RuntimeConfig{
		InstanceKey: "work",
		WebBaseURL:  "https://alex.example.com",
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	rt.now = func() time.Time { return now }
	rt.bindings["oc_chat1"] = &SessionBinding{
		SessionKey: "oc_chat1",
		Target:     ReplyTarget{ChatID: "oc_chat1", ChatType: "p2p"},
		ThreadID:   "th_origin",
	}
	rt.threadToKey["th_origin"] = "oc_chat1"

	// 1. matter.created opens handoff card with run_id & model.
	rt.handleSSEEvent(context.Background(), SSEEvent{
		Event: "matter.created",
		Data: map[string]any{
			"matter_id":         "m_fail",
			"thread_id":         "th_child_fail",
			"run_id":            "run_child_1",
			"origin_thread_id":  "th_origin",
			"origin_message_id": "om_user_fail",
			"source_channel":    "mock-im:work",
			"node_id":           "devbox",
			"harness":           "codex",
			"model":             "gpt-6.2-sol",
			"readonly":          true,
			"title":             "Review MR !63",
		},
	})
	if len(ch.sessions) != 1 {
		t.Fatalf("expected 1 handoff card opened, got %d", len(ch.sessions))
	}

	// 2. Periodic flushDirtyTurns updates Elapsed on running handoff card.
	now = now.Add(6 * time.Second)
	rt.flushDirtyTurns(context.Background())
	upd := ch.sessions[0].updates[len(ch.sessions[0].updates)-1]
	if upd.Elapsed != 6*time.Second || upd.State != TurnStateRunning || upd.RunID != "run_child_1" {
		t.Fatalf("expected periodic flush to advance handoff elapsed to 6s, got %+v", upd)
	}

	// 3. run.tool_call mirrors tool activity and phase onto the handoff card.
	now = now.Add(2 * time.Second)
	rt.handleSSEEvent(context.Background(), SSEEvent{
		Event: "run.tool_call",
		Data: map[string]any{
			"run_id":              "run_child_1",
			"matter_id":           "m_fail",
			"node_id":             "devbox",
			"harness_instance_id": "codex",
			"kind":                "tool_call",
			"summary":             "shell: git fetch origin",
		},
	})
	upd = ch.sessions[0].updates[len(ch.sessions[0].updates)-1]
	if len(upd.Tools) != 1 || upd.Elapsed != 8*time.Second || !strings.Contains(upd.Phase, "git fetch") {
		t.Fatalf("expected run.tool_call to update handoff card tools/phase/elapsed, got %+v", upd)
	}

	// 4. run.terminal (failed_fatal) immediately settles the handoff card to TurnStateFailed with error & elapsed.
	now = now.Add(2 * time.Second)
	rt.handleSSEEvent(context.Background(), SSEEvent{
		Event: "run.terminal",
		Data: map[string]any{
			"run_id":              "run_child_1",
			"matter_id":           "m_fail",
			"node_id":             "devbox",
			"harness_instance_id": "codex",
			"kind":                "terminal",
			"terminal":            true,
			"terminal_state":      "failed_fatal",
			"error_message":       "provider auth command failed: cpa-api-key not found",
		},
	})
	upd = ch.sessions[0].updates[len(ch.sessions[0].updates)-1]
	if upd.State != TurnStateFailed || upd.Elapsed != 10*time.Second || !strings.Contains(upd.ErrorMessage, "cpa-api-key") {
		t.Fatalf("expected failed run.terminal to settle handoff card as failed with 10s elapsed, got %+v", upd)
	}

	// 5. Subsequent flushDirtyTurns must NOT keep ticking a settled failed handoff card.
	countBeforeTick := len(ch.sessions[0].updates)
	now = now.Add(15 * time.Second)
	rt.flushDirtyTurns(context.Background())
	if len(ch.sessions[0].updates) != countBeforeTick {
		t.Fatalf("settled failed handoff card must not be ticked by flushDirtyTurns")
	}

	// 6. matter.milestone (waiting_human failure) sends a quoted alert referencing origin_message_id.
	rt.handleSSEEvent(context.Background(), SSEEvent{
		Event: "matter.milestone",
		Data: map[string]any{
			"matter_id":         "m_fail",
			"matter_thread_id":  "th_child_fail",
			"origin_thread_id":  "th_origin",
			"origin_message_id": "om_user_fail",
			"source_channel":    "mock-im:work",
			"title":             "Review MR !63",
			"to_state":          "waiting_human",
			"text":              "派生事项 **Review MR !63** 已进入「待决策」：子任务执行失败（devbox / codex）：cpa-api-key not found",
			"escalate_external": true,
		},
	})
	if len(ch.openReqs) != 2 || ch.openReqs[1].Target.ReplyToMessageID != "om_user_fail" || ch.openReqs[1].Snapshot.State != TurnStateFailed {
		t.Fatalf("expected waiting_human failure milestone to send quoted failed reply, got %+v", ch.openReqs)
	}

	// 7. Suppressed milestone (e.g. manual Web UI close) settles an active handoff card quietly without a new message.
	rt.handleSSEEvent(context.Background(), SSEEvent{
		Event: "matter.created",
		Data: map[string]any{
			"matter_id":         "m_manual",
			"thread_id":         "th_child_manual",
			"origin_thread_id":  "th_origin",
			"origin_message_id": "om_user_manual",
			"source_channel":    "mock-im:work",
			"node_id":           "devbox",
			"harness":           "codex",
			"title":             "Manual Close Task",
		},
	})
	now = now.Add(12 * time.Second)
	openBefore := len(ch.openReqs)
	rt.handleSSEEvent(context.Background(), SSEEvent{
		Event: "matter.milestone",
		Data: map[string]any{
			"matter_id":              "m_manual",
			"matter_thread_id":       "th_child_manual",
			"origin_thread_id":       "th_origin",
			"source_channel":         "mock-im:work",
			"title":                  "Manual Close Task",
			"to_state":               "done",
			"text":                   "已在 Web 端验收完成。",
			"escalate_external":      false,
			"suppress_external_echo": true,
		},
	})
	if len(ch.openReqs) != openBefore {
		t.Fatalf("suppressed milestone must not open a new message, got %d vs %d", len(ch.openReqs), openBefore)
	}
	manualUpd := ch.sessions[len(ch.sessions)-1].updates[len(ch.sessions[len(ch.sessions)-1].updates)-1]
	if manualUpd.State != TurnStateCompleted || manualUpd.Elapsed != 12*time.Second {
		t.Fatalf("expected suppressed milestone to silently settle handoff card with 12s elapsed, got %+v", manualUpd)
	}
}
