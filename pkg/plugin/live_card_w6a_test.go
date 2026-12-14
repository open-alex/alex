package plugin

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// w6aFakeHub extends fakeHub with LiveCardHubAPI support for persistence & restart reconcile tests.
type w6aFakeHub struct {
	fakeHub
	lcMu           sync.Mutex
	cards          map[string]ChannelLiveCardInfo
	nextCardNum    int
	reconcileItems []ReconciledChannelLiveCard
	reconcileCalls int
	updateCalls    []UpdateChannelLiveCardRequest
}

func newW6AFakeHub() *w6aFakeHub {
	return &w6aFakeHub{
		cards: make(map[string]ChannelLiveCardInfo),
	}
}

func (h *w6aFakeHub) UpsertChannelLiveCard(_ context.Context, req UpsertChannelLiveCardRequest) (ChannelLiveCardInfo, error) {
	h.lcMu.Lock()
	defer h.lcMu.Unlock()
	for id, existing := range h.cards {
		if existing.SettledAt == nil && existing.Channel == req.Channel && existing.SubjectKind == req.SubjectKind && existing.TurnID == req.TurnID && existing.MatterID == req.MatterID {
			existing.CurrentRunID = req.CurrentRunID
			existing.RenderStateJSON = fallbackStr(req.RenderStateJSON, existing.RenderStateJSON)
			h.cards[id] = existing
			return existing, nil
		}
	}
	h.nextCardNum++
	id := fmt.Sprintf("lc-%d", h.nextCardNum)
	info := ChannelLiveCardInfo{
		ID:              id,
		Channel:         req.Channel,
		SessionKey:      req.SessionKey,
		ChatID:          req.ChatID,
		ThreadKey:       req.ThreadKey,
		ChatType:        req.ChatType,
		SubjectKind:     req.SubjectKind,
		ThreadID:        req.ThreadID,
		TurnID:          req.TurnID,
		MatterID:        req.MatterID,
		OriginMessageID: req.OriginMessageID,
		CurrentRunID:    req.CurrentRunID,
		ShowProcess:     req.ShowProcess != nil && *req.ShowProcess,
		Title:           req.Title,
		NodeID:          req.NodeID,
		Harness:         req.Harness,
		Model:           req.Model,
		WebURL:          req.WebURL,
		RenderStateJSON: fallbackStr(req.RenderStateJSON, "{}"),
		StartedAt:       time.Now().UTC(),
	}
	if req.StartedAt != nil {
		info.StartedAt = *req.StartedAt
	}
	h.cards[id] = info
	return info, nil
}

func (h *w6aFakeHub) UpdateChannelLiveCard(_ context.Context, id string, req UpdateChannelLiveCardRequest) (ChannelLiveCardInfo, error) {
	h.lcMu.Lock()
	defer h.lcMu.Unlock()
	h.updateCalls = append(h.updateCalls, req)
	info := h.cards[id]
	info.ID = id
	if req.CurrentRunID != nil {
		info.CurrentRunID = *req.CurrentRunID
	}
	if req.RenderStateJSON != nil {
		info.RenderStateJSON = *req.RenderStateJSON
	}
	if req.LastRenderedVersion != nil {
		info.LastRenderedVersion = *req.LastRenderedVersion
	}
	if req.Settled != nil && *req.Settled {
		now := time.Now().UTC()
		info.SettledAt = &now
	}
	h.cards[id] = info
	return info, nil
}

func (h *w6aFakeHub) ReconcileChannelLiveCards(_ context.Context, _ string) ([]ReconciledChannelLiveCard, error) {
	h.lcMu.Lock()
	defer h.lcMu.Unlock()
	h.reconcileCalls++
	out := make([]ReconciledChannelLiveCard, len(h.reconcileItems))
	copy(out, h.reconcileItems)
	return out, nil
}

type w6aTurnSession struct {
	mu           sync.Mutex
	msgID        string
	renderState  string
	onChange     func(ctx context.Context, renderStateJSON string) error
	updates      []TurnCardSnapshot
	blockOnce    chan struct{}
	enteredBlock chan struct{}
	updateErr    error
}

func (s *w6aTurnSession) MessageID() string { return s.msgID }

func (s *w6aTurnSession) RenderState() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.renderState
}

func (s *w6aTurnSession) SetOnStateChange(fn func(ctx context.Context, renderStateJSON string) error) {
	s.mu.Lock()
	s.onChange = fn
	s.mu.Unlock()
}

func (s *w6aTurnSession) Update(_ context.Context, snap TurnCardSnapshot) error {
	s.mu.Lock()
	block := s.blockOnce
	entered := s.enteredBlock
	s.blockOnce = nil
	err := s.updateErr
	s.mu.Unlock()

	if block != nil {
		if entered != nil {
			close(entered)
		}
		<-block
	}
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.updates = append(s.updates, cloneSnapshot(snap))
	s.mu.Unlock()
	return nil
}

func (s *w6aTurnSession) snapshotList() []TurnCardSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]TurnCardSnapshot, len(s.updates))
	copy(out, s.updates)
	return out
}

type w6aChannel struct {
	fakeChannel
	cMu         sync.Mutex
	openReqs    []TurnCardOpenRequest
	sessions    []*w6aTurnSession
	resumed     map[string]*w6aTurnSession
	richMsgs    []RichMessage
	richTarget  []ReplyTarget
	openBlock   chan struct{}
	openEntered chan struct{}
	sendBlock   chan struct{}
	sendEntered chan struct{}
}

func newW6AChannel() *w6aChannel {
	return &w6aChannel{
		resumed: make(map[string]*w6aTurnSession),
	}
}

func (c *w6aChannel) OpenTurnCard(_ context.Context, req TurnCardOpenRequest) (TurnCardSession, error) {
	c.cMu.Lock()
	block := c.openBlock
	entered := c.openEntered
	c.openBlock = nil
	c.cMu.Unlock()
	if block != nil {
		if entered != nil {
			close(entered)
		}
		<-block
	}
	c.cMu.Lock()
	defer c.cMu.Unlock()
	msgID := fmt.Sprintf("om_card_%d", len(c.sessions)+1)
	sess := &w6aTurnSession{
		msgID:       msgID,
		renderState: fmt.Sprintf(`{"mode":"cardkit","card_id":"ck_%d","message_id":"%s","seq_high_water":256}`, len(c.sessions)+1, msgID),
		updates:     []TurnCardSnapshot{cloneSnapshot(req.Snapshot)},
	}
	c.openReqs = append(c.openReqs, req)
	c.sessions = append(c.sessions, sess)
	return sess, nil
}

func (c *w6aChannel) ResumeTurnCard(renderStateJSON string) (TurnCardSession, error) {
	c.cMu.Lock()
	defer c.cMu.Unlock()
	if sess, ok := c.resumed[renderStateJSON]; ok {
		return sess, nil
	}
	sess := &w6aTurnSession{
		msgID:       "om_resumed",
		renderState: renderStateJSON,
	}
	c.resumed[renderStateJSON] = sess
	return sess, nil
}

func (c *w6aChannel) SendRichMessage(_ context.Context, target ReplyTarget, msg RichMessage) (string, error) {
	c.cMu.Lock()
	block := c.sendBlock
	entered := c.sendEntered
	c.sendBlock = nil
	c.cMu.Unlock()
	if block != nil {
		if entered != nil {
			close(entered)
		}
		<-block
	}
	c.cMu.Lock()
	defer c.cMu.Unlock()
	c.richMsgs = append(c.richMsgs, msg)
	c.richTarget = append(c.richTarget, target)
	return fmt.Sprintf("om_rich_%d", len(c.richMsgs)), nil
}

func (c *w6aChannel) richSnapshot() ([]RichMessage, []ReplyTarget) {
	c.cMu.Lock()
	defer c.cMu.Unlock()
	msgs := make([]RichMessage, len(c.richMsgs))
	copy(msgs, c.richMsgs)
	targets := make([]ReplyTarget, len(c.richTarget))
	copy(targets, c.richTarget)
	return msgs, targets
}

func TestW6ASynctestPeriodicFlushVsTerminalOrdering(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		hub := newW6AFakeHub()
		ch := newW6AChannel()
		rt, err := NewRuntime(hub, ch, RuntimeConfig{
			InstanceKey:       "work",
			OwnerExternalID:   "ou_owner",
			WebBaseURL:        "https://alex.example.com",
			CardFlushInterval: 300 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("NewRuntime: %v", err)
		}
		rt.now = func() time.Time { return time.Now().UTC() }
		rt.bindings["oc_chat1"] = &SessionBinding{
			SessionKey: "oc_chat1",
			Target:     ReplyTarget{ChatID: "oc_chat1", ChatType: "p2p"},
			ThreadID:   "th_origin",
		}
		rt.threadToKey["th_origin"] = "oc_chat1"

		// Open parent turn card + child matter handoff card.
		parentBlock := make(chan struct{})
		parentEntered := make(chan struct{})
		parentSess := &w6aTurnSession{
			msgID:        "om_parent",
			blockOnce:    parentBlock,
			enteredBlock: parentEntered,
		}
		childSess := &w6aTurnSession{msgID: "om_child"}

		parentCard := newLiveCard("turn", "turn:t1")
		parentCard.session = parentSess
		parentCard.showProcess = true
		parentCard.startedAt = time.Now().UTC()
		parentCard.snap = TurnCardSnapshot{State: TurnStateRunning, RunID: "run_parent"}
		parentCard.dirty = true

		childCard := newLiveCard("matter", "matter:m1")
		childCard.matterID = "m1"
		childCard.title = "Child Job"
		childCard.session = childSess
		childCard.showProcess = true
		childCard.startedAt = time.Now().UTC()
		childCard.snap = TurnCardSnapshot{State: TurnStateRunning, MatterID: "m1", RunID: "run_child", Phase: "执行工具：Read"}
		childCard.activeRunID = "run_child"
		childCard.activeRunIDs["run_child"] = struct{}{}
		childCard.dirty = true

		rt.mu.Lock()
		rt.cards[parentCard.subjectKey] = parentCard
		rt.runToCard["run_parent"] = parentCard
		rt.cards[childCard.subjectKey] = childCard
		rt.runToCard["run_child"] = childCard
		rt.mu.Unlock()

		// Launch flushDirtyTurns concurrently; wait until it captures a running batch and blocks on parentSess.
		doneFlush := make(chan struct{})
		go func() {
			defer close(doneFlush)
			rt.flushDirtyTurns(ctx)
		}()

		// Wait until flush either blocks on parentSess (if parent came first in map) or completes.
		synctest.Wait()
		select {
		case <-parentEntered:
			// While flush is blocked holding stale running snapshot for childCard, deliver terminal failure!
			rt.handleSSEEvent(ctx, SSEEvent{
				Event: "run.terminal",
				Data: map[string]any{
					"run_id":         "run_child",
					"matter_id":      "m1",
					"kind":           "terminal",
					"terminal":       true,
					"terminal_state": "failed_fatal",
					"error_message":  "boom",
				},
			})
			close(parentBlock)
		default:
			// Map iteration happened to visit childCard first; test direct stale version send explicitly too.
			rt.handleSSEEvent(ctx, SSEEvent{
				Event: "run.terminal",
				Data: map[string]any{
					"run_id":         "run_child",
					"matter_id":      "m1",
					"kind":           "terminal",
					"terminal":       true,
					"terminal_state": "failed_fatal",
					"error_message":  "boom",
				},
			})
		}
		<-doneFlush

		// Even if an older version arrives AFTER terminal, sendCardSnapshot MUST drop it.
		if err := rt.sendCardSnapshot(ctx, childCard, childSess, 1, TurnCardSnapshot{State: TurnStateRunning, Phase: "stale"}); err != nil {
			t.Fatalf("sendCardSnapshot stale: %v", err)
		}

		snaps := childSess.snapshotList()
		if len(snaps) == 0 {
			t.Fatal("expected childSess to receive terminal snapshot")
		}
		last := snaps[len(snaps)-1]
		if last.State != TurnStateFailed {
			t.Fatalf("last state on child card = %q, want failed (all=%+v)", last.State, snaps)
		}
		seenFailed := false
		for _, s := range snaps {
			if seenFailed && s.State == TurnStateRunning {
				t.Fatalf("stale running snapshot overwrote terminal failed state: %+v", snaps)
			}
			if s.State == TurnStateFailed {
				seenFailed = true
			}
		}
	})
}

func TestW6ASynctestNoFlushStormAfterSuccessAndOpenGate(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		hub := newW6AFakeHub()
		ch := newW6AChannel()
		rt, err := NewRuntime(hub, ch, RuntimeConfig{
			InstanceKey:       "work",
			OwnerExternalID:   "ou_owner",
			WebBaseURL:        "https://alex.example.com",
			CardFlushInterval: 1 * time.Second,
		})
		if err != nil {
			t.Fatalf("NewRuntime: %v", err)
		}
		rt.now = func() time.Time { return time.Now().UTC() }
		rt.bindings["oc_chat1"] = &SessionBinding{
			SessionKey: "oc_chat1",
			Target:     ReplyTarget{ChatID: "oc_chat1", ChatType: "p2p"},
			ThreadID:   "th_origin",
		}
		rt.threadToKey["th_origin"] = "oc_chat1"

		// 1. Open handoff card for m_gate (show_process=true).
		rt.handleSSEEvent(ctx, SSEEvent{
			Event: "matter.created",
			Data: map[string]any{
				"matter_id":         "m_gate",
				"thread_id":         "th_m_gate",
				"run_id":            "run_m_gate",
				"origin_thread_id":  "th_origin",
				"origin_message_id": "om_u1",
				"source_channel":    "mock-im:work",
				"node_id":           "devbox",
				"show_process":      true,
				"title":             "Write Feishu Doc",
			},
		})
		// 2. Child run succeeds and opens a permission Gate (even with escalate_external=false!).
		time.Sleep(2 * time.Second)
		rt.handleSSEEvent(ctx, SSEEvent{
			Event: "run.terminal",
			Data: map[string]any{
				"run_id":         "run_m_gate",
				"matter_id":      "m_gate",
				"kind":           "terminal",
				"terminal":       true,
				"terminal_state": "succeeded",
			},
		})
		rt.handleSSEEvent(ctx, SSEEvent{
			Event: "gate.opened",
			Data: map[string]any{
				"source_channel":    "mock-im:work",
				"escalate_external": false,
				"gate": map[string]any{
					"id":        "g_1",
					"matter_id": "m_gate",
					"thread_id": "th_m_gate",
					"run_id":    "run_m_gate",
					"title":     "Need doc permission",
				},
			},
		})

		// 3. Also test suppressed verifying milestone settles card silently and stops ticking.
		rt.handleSSEEvent(ctx, SSEEvent{
			Event: "matter.created",
			Data: map[string]any{
				"matter_id":         "m_verify_suppressed",
				"thread_id":         "th_m_ver",
				"run_id":            "run_m_ver",
				"origin_thread_id":  "th_origin",
				"origin_message_id": "om_u2",
				"source_channel":    "mock-im:work",
				"node_id":           "devbox",
				"show_process":      true,
				"title":             "Quiet Hours Verify",
			},
		})
		rt.handleSSEEvent(ctx, SSEEvent{
			Event: "matter.milestone",
			Data: map[string]any{
				"matter_id":         "m_verify_suppressed",
				"origin_thread_id":  "th_origin",
				"source_channel":    "mock-im:work",
				"title":             "Quiet Hours Verify",
				"to_state":          "verifying",
				"text":              "已完成改动，待验收。",
				"escalate_external": false,
			},
		})

		gateBefore := len(ch.sessions[0].snapshotList())
		verBefore := len(ch.sessions[1].snapshotList())

		loopDone := make(chan struct{})
		go func() {
			defer close(loopDone)
			_ = rt.runFlushLoop(ctx)
		}()

		// Advance virtual clock by 1 full hour: MUST trigger 0 extra flushes on both cards!
		time.Sleep(time.Hour)
		cancel()
		<-loopDone

		gateSnaps := ch.sessions[0].snapshotList()
		if len(gateSnaps) != gateBefore {
			t.Fatalf("gate-paused card kept flushing over 1h: before=%d after=%d", gateBefore, len(gateSnaps))
		}
		if last := gateSnaps[len(gateSnaps)-1]; last.State != TurnStateCompleted || last.Phase != "等待你的决策" {
			t.Fatalf("expected gate-paused card phase '等待你的决策', got %+v", last)
		}

		verSnaps := ch.sessions[1].snapshotList()
		if len(verSnaps) != verBefore {
			t.Fatalf("suppressed verifying card kept flushing over 1h: before=%d after=%d", verBefore, len(verSnaps))
		}
		if last := verSnaps[len(verSnaps)-1]; last.State != TurnStateCompleted || last.Phase != "待你确认验收" {
			t.Fatalf("expected suppressed verifying card settled as '待你确认验收', got %+v", last)
		}
	})
}

func TestW6ARestartReconcileCompletedRunningAndExpiredFallback(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2026, 12, 14, 19, 0, 0, 0, time.UTC)
	startedDone := now.Add(-10 * time.Minute)
	finishedDone := startedDone.Add(4*time.Minute + 12*time.Second)
	startedRunning := now.Add(-2 * time.Minute)

	hub := newW6AFakeHub()
	ch := newW6AChannel()

	doneState := `{"mode":"cardkit","card_id":"ck_done","message_id":"om_done","seq_high_water":256}`
	runState := `{"mode":"cardkit","card_id":"ck_run","message_id":"om_run","seq_high_water":256}`
	expState := `{"mode":"cardkit","card_id":"ck_exp","message_id":"om_exp","seq_high_water":256}`

	doneSess := &w6aTurnSession{msgID: "om_done", renderState: doneState}
	runSess := &w6aTurnSession{msgID: "om_run", renderState: runState}
	expSess := &w6aTurnSession{msgID: "om_exp", renderState: expState, updateErr: errors.New("feishu edit window expired")}
	ch.resumed[doneState] = doneSess
	ch.resumed[runState] = runSess
	ch.resumed[expState] = expSess

	hub.reconcileItems = []ReconciledChannelLiveCard{
		{
			Card: ChannelLiveCardInfo{
				ID:                  "lc_done",
				Channel:             "mock-im:work",
				SessionKey:          "oc_chat1",
				ChatID:              "oc_chat1",
				ChatType:            "p2p",
				SubjectKind:         "matter",
				ThreadID:            "th_m_done",
				MatterID:            "m_done",
				OriginMessageID:     "om_user_done",
				CurrentRunID:        "run_done",
				ShowProcess:         true,
				Title:               "Review MR !63",
				NodeID:              "devbox",
				Harness:             "codex",
				Model:               "gpt-6.2-sol",
				WebURL:              "https://alex.example.com/?t=th_m_done",
				RenderStateJSON:     doneState,
				LastRenderedVersion: 3,
				StartedAt:           startedDone,
			},
			Phase:      "completed",
			FinalText:  "MR !63 已评审完成，无阻塞问题。",
			TokensIn:   12000,
			TokensOut:  800,
			CostUSD:    0.05,
			FinishedAt: &finishedDone,
		},
		{
			Card: ChannelLiveCardInfo{
				ID:                  "lc_run",
				Channel:             "mock-im:work",
				SessionKey:          "oc_chat1",
				ChatID:              "oc_chat1",
				ChatType:            "p2p",
				SubjectKind:         "matter",
				ThreadID:            "th_m_run",
				MatterID:            "m_run",
				OriginMessageID:     "om_user_run",
				CurrentRunID:        "run_live_2",
				ShowProcess:         true,
				Title:               "Long Audit",
				NodeID:              "devbox",
				Harness:             "codex",
				RenderStateJSON:     runState,
				LastRenderedVersion: 2,
				StartedAt:           startedRunning,
			},
			Phase:        "running",
			CurrentRunID: "run_live_2",
			NodeID:       "devbox",
			Harness:      "codex",
		},
		{
			Card: ChannelLiveCardInfo{
				ID:                  "lc_exp",
				Channel:             "mock-im:work",
				SessionKey:          "oc_chat1",
				ChatID:              "oc_chat1",
				ChatType:            "p2p",
				SubjectKind:         "turn",
				ThreadID:            "th_origin",
				TurnID:              "turn_exp",
				OriginMessageID:     "om_user_exp",
				CurrentRunID:        "run_exp",
				ShowProcess:         true,
				RenderStateJSON:     expState,
				LastRenderedVersion: 1,
				StartedAt:           startedDone,
			},
			Phase:      "completed",
			FinalText:  "迟到的结论通过引用回复送达。",
			FinishedAt: &finishedDone,
		},
	}

	rt, err := NewRuntime(hub, ch, RuntimeConfig{
		InstanceKey:     "work",
		OwnerExternalID: "ou_owner",
		WebBaseURL:      "https://alex.example.com",
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	rt.now = func() time.Time { return now }

	// Trigger reconcile via system.resync SSE event.
	rt.handleSSEEvent(ctx, SSEEvent{Event: "system.resync", Data: map[string]any{"reason": "sse_reconnected"}})

	if hub.reconcileCalls != 1 {
		t.Fatalf("expected 1 reconcile call on system.resync, got %d", hub.reconcileCalls)
	}

	// 1. Completed matter card settled in place with exact elapsed & usage + quoted reply sent.
	doneSnaps := doneSess.snapshotList()
	if len(doneSnaps) != 1 {
		t.Fatalf("expected 1 settle update on doneSess, got %d", len(doneSnaps))
	}
	if doneSnaps[0].State != TurnStateCompleted || doneSnaps[0].Elapsed != 4*time.Minute+12*time.Second || doneSnaps[0].TokensIn != 12000 {
		t.Fatalf("unexpected settled done card snapshot: %+v", doneSnaps[0])
	}
	if hub.cards["lc_done"].SettledAt == nil {
		t.Fatal("expected lc_done marked settled in Hub")
	}

	// 2. Expired turn card fell back to quoted rich reply AND marked settled.
	if hub.cards["lc_exp"].SettledAt == nil {
		t.Fatal("expected lc_exp marked settled in Hub even after in-place update failure")
	}
	if len(ch.richMsgs) != 2 {
		t.Fatalf("expected 2 quoted rich replies (m_done conclusion + t_expired fallback), got %d: %+v", len(ch.richMsgs), ch.richMsgs)
	}
	if ch.richTarget[0].ReplyToMessageID != "om_user_done" || !strings.Contains(ch.richMsgs[0].Markdown, "MR !63") {
		t.Fatalf("expected m_done quoted reply referencing om_user_done, got target=%+v msg=%+v", ch.richTarget[0], ch.richMsgs[0])
	}
	if ch.richTarget[1].ReplyToMessageID != "om_user_exp" || !strings.Contains(ch.richMsgs[1].Markdown, "引用回复送达") {
		t.Fatalf("expected t_expired fallback reply referencing om_user_exp, got target=%+v msg=%+v", ch.richTarget[1], ch.richMsgs[1])
	}

	// 3. Running matter card resumed tracking and continues receiving live tool events on run_live_2.
	runSnaps := runSess.snapshotList()
	if len(runSnaps) != 1 || runSnaps[0].State != TurnStateRunning || runSnaps[0].Elapsed != 2*time.Minute || !strings.Contains(runSnaps[0].Phase, "已恢复跟踪") {
		t.Fatalf("unexpected resumed running card snapshot: %+v", runSnaps)
	}
	if hub.cards["lc_run"].SettledAt != nil {
		t.Fatal("still-running card must remain unsettled in Hub")
	}
	now = now.Add(5 * time.Second)
	rt.handleSSEEvent(ctx, SSEEvent{
		Event: "run.tool_call",
		Data: map[string]any{
			"run_id":    "run_live_2",
			"matter_id": "m_run",
			"kind":      "tool_call",
			"summary":   "Read",
		},
	})
	runSnaps = runSess.snapshotList()
	if len(runSnaps) < 2 || len(runSnaps[len(runSnaps)-1].Tools) != 1 || runSnaps[len(runSnaps)-1].Elapsed != 2*time.Minute+5*time.Second {
		t.Fatalf("expected resumed card to continue receiving live run events, snaps=%+v", runSnaps)
	}
}

func TestW6AFallbackAndColdRetryRunIDSwapKeepsUpdatingSameTurnCard(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2026, 12, 14, 19, 10, 0, 0, time.UTC)
	hub := newW6AFakeHub()
	ch := newW6AChannel()
	rt, err := NewRuntime(hub, ch, RuntimeConfig{
		InstanceKey:     "work",
		OwnerExternalID: "ou_owner",
		WebBaseURL:      "https://alex.example.com",
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	rt.now = func() time.Time { return now }

	if err := rt.HandleMessage(ctx, InboundMessage{
		Channel:   "mock-im",
		SenderID:  "ou_owner",
		MessageID: "om_msg_1",
		Target:    ReplyTarget{ChatID: "oc_chat1", ChatType: "p2p", ReplyToMessageID: "om_msg_1"},
		Text:      "帮我查下状态",
	}); err != nil {
		t.Fatalf("HandleMessage: %v", err)
	}
	if len(ch.sessions) != 1 {
		t.Fatalf("expected 1 turn card opened, got %d", len(ch.sessions))
	}
	if len(hub.turnReqs) != 1 || hub.turnReqs[0].ShowProcess == nil || !*hub.turnReqs[0].ShowProcess {
		t.Fatalf("expected SendThreadTurnRequest to carry ShowProcess=true snapshot, got %+v", hub.turnReqs)
	}

	// Original run-1 fails with quota; Hub dispatches run-2 under the SAME turn-1.
	now = now.Add(2 * time.Second)
	rt.handleSSEEvent(ctx, SSEEvent{
		Event: "run.terminal",
		Data: map[string]any{
			"run_id":         "run-1",
			"turn_id":        "turn-1",
			"kind":           "terminal",
			"terminal":       true,
			"terminal_state": "failed_quota",
			"error_message":  "quota exhausted",
		},
	})
	now = now.Add(1 * time.Second)
	rt.handleSSEEvent(ctx, SSEEvent{
		Event: "run.started",
		Data: map[string]any{
			"run_id":              "run-2",
			"turn_id":             "turn-1",
			"node_id":             "devbox",
			"harness_instance_id": "claude-code",
			"kind":                "started",
		},
	})
	now = now.Add(2 * time.Second)
	rt.handleSSEEvent(ctx, SSEEvent{
		Event: "run.terminal",
		Data: map[string]any{
			"run_id":         "run-2",
			"turn_id":        "turn-1",
			"kind":           "terminal",
			"terminal":       true,
			"terminal_state": "succeeded",
			"text":           "已切换节点完成回答。",
		},
	})

	if len(ch.sessions) != 1 {
		t.Fatalf("fallback retry must reuse the same turn card, opened=%d", len(ch.sessions))
	}
	snaps := ch.sessions[0].snapshotList()
	last := snaps[len(snaps)-1]
	if last.State != TurnStateCompleted || last.RunID != "run-2" || !strings.Contains(last.Markdown, "已切换节点完成回答") {
		t.Fatalf("expected same card updated and settled by fallback run-2, got %+v", last)
	}
}

func TestW6AShowProcessSnapshotIsolationAndQuietHandoff(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2026, 12, 14, 19, 20, 0, 0, time.UTC)
	hub := newW6AFakeHub()
	ch := newW6AChannel()
	rt, err := NewRuntime(hub, ch, RuntimeConfig{
		InstanceKey:     "work",
		OwnerExternalID: "ou_owner",
		WebBaseURL:      "https://alex.example.com",
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	rt.now = func() time.Time { return now }

	// 1. Start a turn while show_process=true.
	if err := rt.HandleMessage(ctx, InboundMessage{
		Channel:   "mock-im",
		SenderID:  "ou_owner",
		MessageID: "om_1",
		Target:    ReplyTarget{ChatID: "oc_chat1", ChatType: "p2p", ReplyToMessageID: "om_1"},
		Text:      "执行任务一",
	}); err != nil {
		t.Fatalf("HandleMessage: %v", err)
	}

	// 2. Toggle /process off MID-TURN.
	if err := rt.HandleMessage(ctx, InboundMessage{
		Channel:   "mock-im",
		SenderID:  "ou_owner",
		MessageID: "om_2",
		Target:    ReplyTarget{ChatID: "oc_chat1", ChatType: "p2p", ReplyToMessageID: "om_2"},
		Text:      "/process off",
	}); err != nil {
		t.Fatalf("/process off: %v", err)
	}
	ch.mu.Lock()
	procReply := ch.texts[len(ch.texts)-1]
	ch.mu.Unlock()
	if !strings.Contains(procReply, "从你的下一条消息开始生效") {
		t.Fatalf("expected updated /process off scope copy, got %q", procReply)
	}

	// Active turn-1 card MUST still keep updating and settle cleanly.
	now = now.Add(2 * time.Second)
	rt.handleSSEEvent(ctx, SSEEvent{
		Event: "run.terminal",
		Data: map[string]any{
			"run_id":         "run-1",
			"turn_id":        "turn-1",
			"kind":           "terminal",
			"terminal":       true,
			"terminal_state": "succeeded",
			"text":           "任务一完成。",
		},
	})
	t1Snaps := ch.sessions[0].snapshotList()
	if last := t1Snaps[len(t1Snaps)-1]; last.State != TurnStateCompleted || last.Markdown != "任务一完成。" {
		t.Fatalf("in-flight turn card must not stop updating after /process off, got %+v", last)
	}

	// 3. Queued/permission turn.created carrying snapshot show_process=true STILL opens a card despite binding off.
	rt.handleSSEEvent(ctx, SSEEvent{
		Event: "turn.created",
		Data: map[string]any{
			"thread_id":      "th-main",
			"turn_id":        "turn_queued_snap",
			"run_id":         "run_queued_snap",
			"origin":         "channel",
			"source_channel": "mock-im:work",
			"from_inbox":     true,
			"show_process":   true,
		},
	})
	if len(ch.sessions) != 2 {
		t.Fatalf("expected queued turn with show_process=true snapshot to open card despite binding off, got %d", len(ch.sessions))
	}

	// 4. Derived matter with show_process=false opens ZERO cards, persists a quiet tracking row
	// (show_process=false, render_state_json="{}") for restart/resync durability, sends ONE concise
	// quoted receipt, ignores run.progress (no command leak), and sends ONE quoted conclusion reply.
	cardsBefore := len(ch.sessions)
	rt.handleSSEEvent(ctx, SSEEvent{
		Event: "matter.created",
		Data: map[string]any{
			"matter_id":         "m_quiet",
			"thread_id":         "th_m_quiet",
			"run_id":            "run_m_quiet",
			"origin_thread_id":  "th-main",
			"origin_message_id": "om_quiet_user",
			"source_channel":    "mock-im:work",
			"node_id":           "devbox",
			"readonly":          true,
			"show_process":      false,
			"title":             "Quiet Review",
		},
	})
	if len(ch.sessions) != cardsBefore {
		t.Fatalf("show_process=false handoff must NOT open a live card; sessions=%d vs %d", len(ch.sessions), cardsBefore)
	}
	foundQuietPersisted := false
	for _, c := range hub.cards {
		if c.MatterID == "m_quiet" && !c.ShowProcess && c.RenderStateJSON == "{}" {
			foundQuietPersisted = true
		}
	}
	if !foundQuietPersisted {
		t.Fatalf("expected show_process=false handoff to persist empty-handle tracking row for resync durability, cards=%+v", hub.cards)
	}
	if len(ch.richMsgs) != 1 || ch.richTarget[0].ReplyToMessageID != "om_quiet_user" || !strings.Contains(ch.richMsgs[0].Markdown, "Quiet Review") {
		t.Fatalf("expected 1 quoted quiet handoff receipt, got msgs=%+v targets=%+v", ch.richMsgs, ch.richTarget)
	}

	// Send progress + tool_call with sensitive text: must be completely ignored.
	rt.handleSSEEvent(ctx, SSEEvent{
		Event: "run.progress",
		Data: map[string]any{
			"run_id":    "run_m_quiet",
			"matter_id": "m_quiet",
			"kind":      "progress",
			"summary":   "psql postgres://secret@10.0.0.5/prod",
		},
	})
	if len(ch.sessions) != cardsBefore || len(ch.richMsgs) != 1 {
		t.Fatalf("show_process=false handoff must ignore progress events, sessions=%d richMsgs=%d", len(ch.sessions), len(ch.richMsgs))
	}

	// Completion milestone sends ONE quoted conclusion reply referencing om_quiet_user.
	rt.handleSSEEvent(ctx, SSEEvent{
		Event: "matter.milestone",
		Data: map[string]any{
			"matter_id":         "m_quiet",
			"matter_thread_id":  "th_m_quiet",
			"origin_thread_id":  "th-main",
			"origin_message_id": "om_quiet_user",
			"source_channel":    "mock-im:work",
			"title":             "Quiet Review",
			"to_state":          "done",
			"text":              "安静模式评审完成，共 2 条建议。",
			"escalate_external": true,
		},
	})
	if len(ch.richMsgs) != 2 || ch.richTarget[1].ReplyToMessageID != "om_quiet_user" || !strings.Contains(ch.richMsgs[1].Markdown, "安静模式评审完成") {
		t.Fatalf("expected quoted completion reply for quiet handoff, got msgs=%+v targets=%+v", ch.richMsgs, ch.richTarget)
	}
}

func TestW6AStructuredMilestoneParallelDAGAndToolResults(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2026, 12, 14, 19, 30, 0, 0, time.UTC)
	hub := newW6AFakeHub()
	ch := newW6AChannel()
	rt, err := NewRuntime(hub, ch, RuntimeConfig{
		InstanceKey:     "work",
		OwnerExternalID: "ou_owner",
		WebBaseURL:      "https://alex.example.com",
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

	// 1. Open DAG handoff card and run 2 parallel steps (P2-6) + tool_result/tool_error (P2-8).
	rt.handleSSEEvent(ctx, SSEEvent{
		Event: "matter.created",
		Data: map[string]any{
			"matter_id":         "m_dag",
			"thread_id":         "th_dag",
			"run_id":            "run_step_1",
			"origin_thread_id":  "th_origin",
			"origin_message_id": "om_dag",
			"source_channel":    "mock-im:work",
			"node_id":           "devbox",
			"show_process":      true,
			"title":             "Parallel DAG",
		},
	})
	now = now.Add(2 * time.Second)
	rt.handleSSEEvent(ctx, SSEEvent{
		Event: "run.started",
		Data:  map[string]any{"run_id": "run_step_2", "matter_id": "m_dag", "kind": "started"},
	})
	now = now.Add(1 * time.Second)
	rt.handleSSEEvent(ctx, SSEEvent{
		Event: "run.tool_call",
		Data:  map[string]any{"run_id": "run_step_1", "matter_id": "m_dag", "kind": "tool_call", "summary": "Read"},
	})
	now = now.Add(1 * time.Second)
	rt.handleSSEEvent(ctx, SSEEvent{
		Event: "run.tool_result",
		Data:  map[string]any{"run_id": "run_step_1", "matter_id": "m_dag", "kind": "tool_result", "summary": "Read"},
	})
	now = now.Add(1 * time.Second)
	rt.handleSSEEvent(ctx, SSEEvent{
		Event: "run.tool_call",
		Data:  map[string]any{"run_id": "run_step_2", "matter_id": "m_dag", "kind": "tool_call", "summary": "Bash"},
	})
	now = now.Add(1 * time.Second)
	rt.handleSSEEvent(ctx, SSEEvent{
		Event: "run.tool_error",
		Data:  map[string]any{"run_id": "run_step_2", "matter_id": "m_dag", "kind": "tool_error", "summary": "Bash [error]"},
	})
	snaps := ch.sessions[0].snapshotList()
	latest := snaps[len(snaps)-1]
	if len(latest.Tools) != 2 || latest.Tools[0].Status != "done" || latest.Tools[1].Status != "error" {
		t.Fatalf("expected tool_result -> done and tool_error -> error (P2-8), got %+v", latest.Tools)
	}

	// Step 1 fails while step 2 is still active: card MUST stay running and NOT reset elapsed (P2-6).
	now = now.Add(4 * time.Second)
	rt.handleSSEEvent(ctx, SSEEvent{
		Event: "run.terminal",
		Data: map[string]any{
			"run_id":         "run_step_1",
			"matter_id":      "m_dag",
			"kind":           "terminal",
			"terminal":       true,
			"terminal_state": "failed_fatal",
			"error_message":  "step 1 err",
		},
	})
	snaps = ch.sessions[0].snapshotList()
	if last := snaps[len(snaps)-1]; last.State != TurnStateRunning || last.Elapsed != 10*time.Second {
		t.Fatalf("parallel DAG card must stay running without resetting elapsed while step 2 is active, got %+v", last)
	}

	// 2. Opus P2-5: waiting_human milestone mentioning "测试失败" WITHOUT failure outcome stays TurnStateCompleted ("等待你的决策").
	rt.handleSSEEvent(ctx, SSEEvent{
		Event: "matter.created",
		Data: map[string]any{
			"matter_id":         "m_ask",
			"thread_id":         "th_ask",
			"origin_thread_id":  "th_origin",
			"origin_message_id": "om_ask",
			"source_channel":    "mock-im:work",
			"show_process":      true,
			"title":             "Ask Decision",
		},
	})
	rt.handleSSEEvent(ctx, SSEEvent{
		Event: "matter.milestone",
		Data: map[string]any{
			"matter_id":         "m_ask",
			"matter_thread_id":  "th_ask",
			"origin_thread_id":  "th_origin",
			"source_channel":    "mock-im:work",
			"title":             "Ask Decision",
			"to_state":          "waiting_human",
			"text":              "单测中有 1 条测试失败，请问是否跳过并继续发布？",
			"escalate_external": true,
		},
	})
	askSnaps := ch.sessions[1].snapshotList()
	if last := askSnaps[len(askSnaps)-1]; last.State != TurnStateCompleted || last.Phase != "等待你的决策" {
		t.Fatalf("waiting_human decision mentioning '失败' without failure outcome must stay waiting_decision, got %+v", last)
	}
	if !strings.Contains(ch.richMsgs[len(ch.richMsgs)-1].Title, "待决策") {
		t.Fatalf("expected non-failure waiting_human title suffix '待决策', got %q", ch.richMsgs[len(ch.richMsgs)-1].Title)
	}
}

// TestW6AOffModeTurnPersistedAndDeliveredAcrossRestartAndReconnect covers Opus P1-1:
// default show_process=false turns persist an empty-handle row so Hub restarts or SSE drops never
// lose the final reply, and repeated resyncs never duplicate it.
func TestW6AOffModeTurnPersistedAndDeliveredAcrossRestartAndReconnect(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	hub := newW6AFakeHub()
	ch1 := newW6AChannel()

	rt1, err := NewRuntime(hub, ch1, RuntimeConfig{
		InstanceKey:     "work",
		OwnerExternalID: "ou_owner",
		HideProcess:     true,
		WebBaseURL:      "https://alex.example.com",
	})
	if err != nil {
		t.Fatalf("NewRuntime 1: %v", err)
	}
	if err := rt1.HandleMessage(ctx, InboundMessage{
		Channel:   "mock-im",
		SenderID:  "ou_owner",
		MessageID: "om_off_1",
		Target:    ReplyTarget{ChatID: "oc_chat1", ChatType: "p2p", ReplyToMessageID: "om_off_1"},
		Text:      "默认隐藏过程提问",
	}); err != nil {
		t.Fatalf("HandleMessage: %v", err)
	}
	if len(ch1.sessions) != 0 {
		t.Fatalf("show_process=false must not open a card, got %d", len(ch1.sessions))
	}
	hub.lcMu.Lock()
	var saved CardInfoAlias
	for _, c := range hub.cards {
		saved = c
	}
	hub.lcMu.Unlock()
	if saved.ID == "" || saved.ShowProcess || saved.RenderStateJSON != "{}" || saved.TurnID != "turn-1" {
		t.Fatalf("expected persisted empty-handle row for off-mode turn, got %+v", saved)
	}

	// Scenario A: Hub restarts while run-1 is still running -> reconcile restores tracking, then run.terminal delivers reply ONCE.
	hub.reconcileItems = []ReconciledChannelLiveCard{{
		Card:         saved,
		Phase:        "running",
		CurrentRunID: "run-1",
	}}
	ch2 := newW6AChannel()
	rt2, err := NewRuntime(hub, ch2, RuntimeConfig{
		InstanceKey:     "work",
		OwnerExternalID: "ou_owner",
		HideProcess:     true,
		WebBaseURL:      "https://alex.example.com",
	})
	if err != nil {
		t.Fatalf("NewRuntime 2: %v", err)
	}
	rt2.handleSSEEvent(ctx, SSEEvent{Event: "system.resync", Data: map[string]any{"reason": "sse_connected"}})
	rt2.handleSSEEvent(ctx, SSEEvent{
		Event: "run.terminal",
		Data: map[string]any{
			"run_id":         "run-1",
			"turn_id":        "turn-1",
			"kind":           "terminal",
			"terminal":       true,
			"terminal_state": "succeeded",
			"text":           "重启后仍然送达的最终答复。",
		},
	})
	if len(ch2.richMsgs) != 1 || ch2.richMsgs[0].Markdown != "重启后仍然送达的最终答复。" || ch2.richTarget[0].ReplyToMessageID != "om_off_1" {
		t.Fatalf("expected 1 quoted reply after restart+terminal, got msgs=%+v targets=%+v", ch2.richMsgs, ch2.richTarget)
	}
	if hub.cards[saved.ID].SettledAt == nil {
		t.Fatal("expected off-mode turn marked settled in Hub after reply delivery")
	}

	// Scenario B: Hub restarts AFTER turn already completed -> reconcile delivers reply ONCE and settles DB.
	saved2 := saved
	saved2.ID = "lc-off-done"
	saved2.TurnID = "turn-off-done"
	saved2.CurrentRunID = "run-off-done"
	hub.cards[saved2.ID] = saved2
	hub.reconcileItems = []ReconciledChannelLiveCard{{
		Card:         saved2,
		Phase:        "completed",
		CurrentRunID: "run-off-done",
		FinalText:    "断线期间完成的最终答复。",
	}}
	ch3 := newW6AChannel()
	rt3, err := NewRuntime(hub, ch3, RuntimeConfig{
		InstanceKey:     "work",
		OwnerExternalID: "ou_owner",
		HideProcess:     true,
		WebBaseURL:      "https://alex.example.com",
	})
	if err != nil {
		t.Fatalf("NewRuntime 3: %v", err)
	}
	rt3.handleSSEEvent(ctx, SSEEvent{Event: "system.resync", Data: map[string]any{"reason": "sse_connected"}})
	// Repeated resync must NOT duplicate the reply.
	rt3.handleSSEEvent(ctx, SSEEvent{Event: "system.resync", Data: map[string]any{"reason": "sse_reconnected"}})
	if len(ch3.richMsgs) != 1 || ch3.richMsgs[0].Markdown != "断线期间完成的最终答复。" {
		t.Fatalf("expected exactly 1 reply across repeated resyncs, got %+v", ch3.richMsgs)
	}
}

type CardInfoAlias = ChannelLiveCardInfo

// TestW6AResyncMissedMilestoneAndAsyncReconcileLoop covers Opus P1-2:
// 1. In-memory card whose matter.milestone was dropped during SSE outage delivers conclusion ONCE on resync.
// 2. Runtime.Run runs reconcile asynchronously off SSE goroutine and retries transient failures with backoff.
func TestW6AResyncMissedMilestoneAndAsyncReconcileLoop(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		hub := newW6AFakeHub()
		ch := newW6AChannel()
		rt, err := NewRuntime(hub, ch, RuntimeConfig{
			InstanceKey:     "work",
			OwnerExternalID: "ou_owner",
			WebBaseURL:      "https://alex.example.com",
		})
		if err != nil {
			t.Fatalf("NewRuntime: %v", err)
		}
		rt.now = func() time.Time { return time.Now().UTC() }
		rt.bindings["oc_chat1"] = &SessionBinding{
			SessionKey: "oc_chat1",
			Target:     ReplyTarget{ChatID: "oc_chat1", ChatType: "p2p"},
			ThreadID:   "th_origin",
		}
		rt.threadToKey["th_origin"] = "oc_chat1"

		// 1. Open in-memory handoff card.
		rt.handleSSEEvent(ctx, SSEEvent{
			Event: "matter.created",
			Data: map[string]any{
				"matter_id":         "m_resync",
				"thread_id":         "th_m_resync",
				"run_id":            "run_m_resync",
				"origin_thread_id":  "th_origin",
				"origin_message_id": "om_u_resync",
				"source_channel":    "mock-im:work",
				"node_id":           "devbox",
				"show_process":      true,
				"title":             "Review",
			},
		})
		var persisted ChannelLiveCardInfo
		for _, c := range hub.cards {
			persisted = c
		}
		hub.reconcileItems = []ReconciledChannelLiveCard{{
			Card:         persisted,
			Phase:        "completed",
			CurrentRunID: "run_m_resync",
			FinalText:    "断线期间完成的 Review 结论。",
		}}

		// Start single-flight reconcile loop and send system.resync (as SSE reconnect does).
		loopDone := make(chan struct{})
		go func() {
			defer close(loopDone)
			_ = rt.runReconcileLoop(ctx)
		}()
		synctest.Wait()

		rt.handleSSEEvent(ctx, SSEEvent{Event: "system.resync", Data: map[string]any{"reason": "sse_reconnected"}})
		synctest.Wait()

		// Even though card was ALREADY in memory (restored=false), missed milestone conclusion MUST be delivered ONCE!
		if len(ch.richMsgs) != 1 || !strings.Contains(ch.richMsgs[0].Markdown, "Review 结论") || ch.richTarget[0].ReplyToMessageID != "om_u_resync" {
			t.Fatalf("expected in-memory card resync to deliver missed milestone reply once, got msgs=%+v targets=%+v", ch.richMsgs, ch.richTarget)
		}
		// Duplicate late matter.milestone or second resync must NOT double-deliver.
		rt.handleSSEEvent(ctx, SSEEvent{
			Event: "matter.milestone",
			Data: map[string]any{
				"matter_id":         "m_resync",
				"matter_thread_id":  "th_m_resync",
				"origin_thread_id":  "th_origin",
				"origin_message_id": "om_u_resync",
				"source_channel":    "mock-im:work",
				"title":             "Review",
				"to_state":          "done",
				"text":              "断线期间完成的 Review 结论。",
				"escalate_external": true,
			},
		})
		if len(ch.richMsgs) != 1 {
			t.Fatalf("late milestone after resync must not duplicate reply, got %d", len(ch.richMsgs))
		}
		cancel()
		<-loopDone
	})
}

// TestW6AGatePauseLeavesDBUnsettledAndQuotaFallbackNoSpuriousFailure covers Opus P2-1 and P2-2.
func TestW6AGatePauseLeavesDBUnsettledAndQuotaFallbackNoSpuriousFailure(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	hub := newW6AFakeHub()
	ch := newW6AChannel()

	// Part 1 (P2-1): Gate opened pauses card flushing WITHOUT setting settled_at in Hub DB.
	rtOn, err := NewRuntime(hub, ch, RuntimeConfig{
		InstanceKey:     "work",
		OwnerExternalID: "ou_owner",
		WebBaseURL:      "https://alex.example.com",
	})
	if err != nil {
		t.Fatalf("NewRuntime on: %v", err)
	}
	if err := rtOn.HandleMessage(ctx, InboundMessage{
		Channel:   "mock-im",
		SenderID:  "ou_owner",
		MessageID: "om_gate_u1",
		Target:    ReplyTarget{ChatID: "oc_chat1", ChatType: "p2p", ReplyToMessageID: "om_gate_u1"},
		Text:      "执行需要审批的操作",
	}); err != nil {
		t.Fatalf("HandleMessage: %v", err)
	}
	var cardID string
	for id := range hub.cards {
		cardID = id
	}
	rtOn.handleSSEEvent(ctx, SSEEvent{
		Event: "gate.opened",
		Data: map[string]any{
			"source_channel":    "mock-im:work",
			"escalate_external": false,
			"gate": map[string]any{
				"id":        "gate_p21",
				"thread_id": "th-main",
				"run_id":    "run-1",
				"title":     "Confirm command",
			},
		},
	})
	if hub.cards[cardID].SettledAt != nil {
		t.Fatalf("P2-1: gate pause must NOT set settled_at in Hub DB while approval is pending")
	}

	// Part 2 (P2-2): Off-mode turn hitting failed_quota emits ZERO spurious failure reply;
	// fallback run-2 succeeds and sends ONLY the real answer.
	hub2 := newW6AFakeHub()
	ch2 := newW6AChannel()
	rtOff, err := NewRuntime(hub2, ch2, RuntimeConfig{
		InstanceKey:     "work",
		OwnerExternalID: "ou_owner",
		HideProcess:     true,
		WebBaseURL:      "https://alex.example.com",
	})
	if err != nil {
		t.Fatalf("NewRuntime off: %v", err)
	}
	if err := rtOff.HandleMessage(ctx, InboundMessage{
		Channel:   "mock-im",
		SenderID:  "ou_owner",
		MessageID: "om_q1",
		Target:    ReplyTarget{ChatID: "oc_chat1", ChatType: "p2p", ReplyToMessageID: "om_q1"},
		Text:      "查下状态",
	}); err != nil {
		t.Fatalf("HandleMessage off: %v", err)
	}
	rtOff.handleSSEEvent(ctx, SSEEvent{
		Event: "run.terminal",
		Data: map[string]any{
			"run_id":         "run-1",
			"turn_id":        "turn-1",
			"kind":           "terminal",
			"terminal":       true,
			"terminal_state": "failed_quota",
			"error_message":  "quota exhausted",
		},
	})
	if len(ch2.richMsgs) != 0 {
		t.Fatalf("P2-2: failed_quota must NOT send premature failure reply before fallback attempt, got %+v", ch2.richMsgs)
	}
	rtOff.handleSSEEvent(ctx, SSEEvent{
		Event: "run.started",
		Data:  map[string]any{"run_id": "run-2", "turn_id": "turn-1", "kind": "started"},
	})
	rtOff.handleSSEEvent(ctx, SSEEvent{
		Event: "run.terminal",
		Data: map[string]any{
			"run_id":         "run-2",
			"turn_id":        "turn-1",
			"kind":           "terminal",
			"terminal":       true,
			"terminal_state": "succeeded",
			"text":           "状态正常",
		},
	})
	if len(ch2.richMsgs) != 1 || ch2.richMsgs[0].Markdown != "状态正常" {
		t.Fatalf("P2-2: expected single final reply '状态正常' after quota fallback, got %+v", ch2.richMsgs)
	}

	// Part 3 (P2-2 exhausted): When Hub exhausts fallbacks and emits turn.terminal, deliver failure reply ONCE and settle.
	hub3 := newW6AFakeHub()
	ch3 := newW6AChannel()
	rtExh, err := NewRuntime(hub3, ch3, RuntimeConfig{
		InstanceKey:     "work",
		OwnerExternalID: "ou_owner",
		HideProcess:     true,
		WebBaseURL:      "https://alex.example.com",
	})
	if err != nil {
		t.Fatalf("NewRuntime exhausted: %v", err)
	}
	if err := rtExh.HandleMessage(ctx, InboundMessage{
		Channel:   "mock-im",
		SenderID:  "ou_owner",
		MessageID: "om_q2",
		Target:    ReplyTarget{ChatID: "oc_chat1", ChatType: "p2p", ReplyToMessageID: "om_q2"},
		Text:      "查下状态2",
	}); err != nil {
		t.Fatalf("HandleMessage exhausted: %v", err)
	}
	rtExh.handleSSEEvent(ctx, SSEEvent{
		Event: "run.terminal",
		Data: map[string]any{
			"run_id":         "run-1",
			"turn_id":        "turn-1",
			"kind":           "terminal",
			"terminal":       true,
			"terminal_state": "failed_quota",
			"error_message":  "all harnesses exhausted",
		},
	})
	if len(ch3.richMsgs) != 0 {
		t.Fatalf("must wait for turn.terminal before sending quota failure reply, got %+v", ch3.richMsgs)
	}
	rtExh.handleSSEEvent(ctx, SSEEvent{
		Event: "turn.terminal",
		Data: map[string]any{
			"run_id":         "run-1",
			"turn_id":        "turn-1",
			"terminal_state": "failed_quota",
			"error_message":  "all harnesses exhausted",
		},
	})
	if len(ch3.richMsgs) != 1 || !strings.Contains(ch3.richMsgs[0].Markdown, "all harnesses exhausted") {
		t.Fatalf("expected single failure reply on turn.terminal after quota exhaustion, got %+v", ch3.richMsgs)
	}
}

// TestW6AFinalConclusionDeliveredAfterIntermediateMilestone covers Opus Recheck 1 P1-A:
// intermediate waiting_human milestones (both non-failure design/merge Gates and failed retryable runs)
// in both show_process=true and show_process=false modes MUST NOT suppress the final done conclusion.
func TestW6AFinalConclusionDeliveredAfterIntermediateMilestone(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name           string
		showProcess    bool
		firstIsFailure bool
		retryNewRun    bool
	}{
		{name: "on_non_failure_gate_then_retry_done", showProcess: true, firstIsFailure: false, retryNewRun: true},
		{name: "off_non_failure_gate_then_retry_done", showProcess: false, firstIsFailure: false, retryNewRun: true},
		{name: "on_failure_then_retry_done", showProcess: true, firstIsFailure: true, retryNewRun: true},
		{name: "off_failure_then_retry_done", showProcess: false, firstIsFailure: true, retryNewRun: true},
		{name: "on_non_failure_gate_direct_done_no_new_run", showProcess: true, firstIsFailure: false, retryNewRun: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			now := time.Date(2026, 12, 14, 20, 0, 0, 0, time.UTC)
			hub := newW6AFakeHub()
			ch := newW6AChannel()
			rt, err := NewRuntime(hub, ch, RuntimeConfig{
				InstanceKey:     "work",
				OwnerExternalID: "ou_owner",
				WebBaseURL:      "https://alex.example.com",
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

			// 1. Matter handoff created.
			rt.handleSSEEvent(ctx, SSEEvent{
				Event: "matter.created",
				Data: map[string]any{
					"matter_id":         "m_p1a",
					"thread_id":         "th_m_p1a",
					"run_id":            "run_1",
					"origin_thread_id":  "th_origin",
					"origin_message_id": "om_u_p1a",
					"source_channel":    "mock-im:work",
					"node_id":           "devbox",
					"show_process":      tc.showProcess,
					"title":             "Fix Blockers",
				},
			})

			// 2. First run hits either failed_fatal or intermediate design/merge Gate waiting_human.
			now = now.Add(2 * time.Second)
			if tc.firstIsFailure {
				rt.handleSSEEvent(ctx, SSEEvent{
					Event: "run.terminal",
					Data: map[string]any{
						"run_id":         "run_1",
						"matter_id":      "m_p1a",
						"kind":           "terminal",
						"terminal":       true,
						"terminal_state": "failed_fatal",
						"error_message":  "build failed",
					},
				})
			}
			firstData := map[string]any{
				"matter_id":         "m_p1a",
				"matter_thread_id":  "th_m_p1a",
				"origin_thread_id":  "th_origin",
				"origin_message_id": "om_u_p1a",
				"source_channel":    "mock-im:work",
				"title":             "Fix Blockers",
				"to_state":          "waiting_human",
				"text":              "需要你处理：请确认或重试。",
				"escalate_external": true,
			}
			if tc.firstIsFailure {
				firstData["outcome"] = "failed"
				firstData["error_code"] = "run_failed"
			}
			rt.handleSSEEvent(ctx, SSEEvent{Event: "matter.milestone", Data: firstData})

			// 3. Optionally retry with run_2 started -> succeeded.
			if tc.retryNewRun {
				now = now.Add(3 * time.Second)
				rt.handleSSEEvent(ctx, SSEEvent{
					Event: "run.started",
					Data: map[string]any{
						"run_id":    "run_2",
						"matter_id": "m_p1a",
						"node_id":   "devbox",
						"kind":      "started",
					},
				})
				now = now.Add(4 * time.Second)
				rt.handleSSEEvent(ctx, SSEEvent{
					Event: "run.terminal",
					Data: map[string]any{
						"run_id":         "run_2",
						"matter_id":      "m_p1a",
						"kind":           "terminal",
						"terminal":       true,
						"terminal_state": "succeeded",
					},
				})
			}

			// 4. Final done milestone MUST deliver conclusion once!
			now = now.Add(1 * time.Second)
			doneEv := SSEEvent{
				Event: "matter.milestone",
				Data: map[string]any{
					"matter_id":         "m_p1a",
					"matter_thread_id":  "th_m_p1a",
					"origin_thread_id":  "th_origin",
					"origin_message_id": "om_u_p1a",
					"source_channel":    "mock-im:work",
					"title":             "Fix Blockers",
					"to_state":          "done",
					"text":              "两处阻塞已修复。",
					"escalate_external": true,
				},
			}
			rt.handleSSEEvent(ctx, doneEv)
			// Duplicate done milestone for the exact same run must NOT double-deliver.
			rt.handleSSEEvent(ctx, doneEv)

			msgs, targets := ch.richSnapshot()
			finalCount := 0
			for i, m := range msgs {
				if strings.Contains(m.Markdown, "两处阻塞已修复") {
					finalCount++
					if targets[i].ReplyToMessageID != "om_u_p1a" {
						t.Fatalf("final conclusion missing origin quote, target=%+v", targets[i])
					}
				}
			}
			if finalCount != 1 {
				t.Fatalf("P1-A: expected final conclusion delivered exactly 1 time, got %d (msgs=%+v)", finalCount, msgs)
			}
			if tc.showProcess {
				snaps := ch.sessions[0].snapshotList()
				last := snaps[len(snaps)-1]
				if last.State != TurnStateCompleted || !strings.Contains(last.Phase, "已完成") {
					t.Fatalf("P1-A: expected live card settled as 已完成, got %+v", last)
				}
			}
		})
	}
}

// TestW6AReconcileAndTerminalOrderingNoDuplicate covers Opus Recheck 1 P2-A:
// 1. Reconcile delivers off-mode turn reply first, then run.terminal arrives -> exactly 1 reply.
// 2. run.terminal begins slow reply delivery while concurrent reconcile runs -> exactly 1 reply under -race.
func TestW6AReconcileAndTerminalOrderingNoDuplicate(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// Direction 1: Reconcile first, then run.terminal SSE.
	hub1 := newW6AFakeHub()
	ch1 := newW6AChannel()
	rt1, err := NewRuntime(hub1, ch1, RuntimeConfig{
		InstanceKey:     "work",
		OwnerExternalID: "ou_owner",
		HideProcess:     true,
		WebBaseURL:      "https://alex.example.com",
	})
	if err != nil {
		t.Fatalf("NewRuntime 1: %v", err)
	}
	if err := rt1.HandleMessage(ctx, InboundMessage{
		Channel:   "mock-im",
		SenderID:  "ou_owner",
		MessageID: "om_p2a_1",
		Target:    ReplyTarget{ChatID: "oc_chat1", ChatType: "p2p", ReplyToMessageID: "om_p2a_1"},
		Text:      "问个问题",
	}); err != nil {
		t.Fatalf("HandleMessage 1: %v", err)
	}
	var saved1 ChannelLiveCardInfo
	for _, c := range hub1.cards {
		saved1 = c
	}
	hub1.reconcileItems = []ReconciledChannelLiveCard{{
		Card:         saved1,
		Phase:        "completed",
		CurrentRunID: "run-1",
		FinalText:    "最终答复",
	}}
	rt1.handleSSEEvent(ctx, SSEEvent{Event: "system.resync", Data: map[string]any{"reason": "periodic"}})
	rt1.handleSSEEvent(ctx, SSEEvent{
		Event: "run.terminal",
		Data: map[string]any{
			"run_id":         "run-1",
			"turn_id":        "turn-1",
			"kind":           "terminal",
			"terminal":       true,
			"terminal_state": "succeeded",
			"text":           "最终答复",
		},
	})
	msgs1, _ := ch1.richSnapshot()
	if len(msgs1) != 1 || msgs1[0].Markdown != "最终答复" {
		t.Fatalf("P2-A (reconcile->terminal): expected exactly 1 reply, got %+v", msgs1)
	}

	// Direction 2: run.terminal blocks inside SendRichMessage while reconcile runs concurrently.
	hub2 := newW6AFakeHub()
	ch2 := newW6AChannel()
	sendBlock := make(chan struct{})
	sendEntered := make(chan struct{})
	ch2.sendBlock = sendBlock
	ch2.sendEntered = sendEntered
	rt2, err := NewRuntime(hub2, ch2, RuntimeConfig{
		InstanceKey:     "work",
		OwnerExternalID: "ou_owner",
		HideProcess:     true,
		WebBaseURL:      "https://alex.example.com",
	})
	if err != nil {
		t.Fatalf("NewRuntime 2: %v", err)
	}
	if err := rt2.HandleMessage(ctx, InboundMessage{
		Channel:   "mock-im",
		SenderID:  "ou_owner",
		MessageID: "om_p2a_2",
		Target:    ReplyTarget{ChatID: "oc_chat1", ChatType: "p2p", ReplyToMessageID: "om_p2a_2"},
		Text:      "并发问个问题",
	}); err != nil {
		t.Fatalf("HandleMessage 2: %v", err)
	}
	var saved2 ChannelLiveCardInfo
	for _, c := range hub2.cards {
		saved2 = c
	}
	hub2.reconcileItems = []ReconciledChannelLiveCard{{
		Card:         saved2,
		Phase:        "completed",
		CurrentRunID: "run-1",
		FinalText:    "并发最终答复",
	}}
	doneTerm := make(chan struct{})
	go func() {
		defer close(doneTerm)
		rt2.handleSSEEvent(ctx, SSEEvent{
			Event: "run.terminal",
			Data: map[string]any{
				"run_id":         "run-1",
				"turn_id":        "turn-1",
				"kind":           "terminal",
				"terminal":       true,
				"terminal_state": "succeeded",
				"text":           "并发最终答复",
			},
		})
	}()
	<-sendEntered
	if err := rt2.reconcileActiveLiveCards(ctx); err != nil {
		t.Fatalf("reconcileActiveLiveCards: %v", err)
	}
	close(sendBlock)
	<-doneTerm
	msgs2, _ := ch2.richSnapshot()
	if len(msgs2) != 1 || msgs2[0].Markdown != "并发最终答复" {
		t.Fatalf("P2-A (concurrent terminal+reconcile): expected exactly 1 reply, got %+v", msgs2)
	}
}

// TestW6AStaleReconcileDoesNotDowngradeSettledCard covers Opus Recheck 1 P2-B:
// a stale reconcile returning phase="running" for the same run_id MUST NOT downgrade a locally
// settled card back to running or re-enable periodic flushes; only a genuinely newer run_id may reactivate.
func TestW6AStaleReconcileDoesNotDowngradeSettledCard(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		hub := newW6AFakeHub()
		ch := newW6AChannel()
		rt, err := NewRuntime(hub, ch, RuntimeConfig{
			InstanceKey:       "work",
			OwnerExternalID:   "ou_owner",
			WebBaseURL:        "https://alex.example.com",
			CardFlushInterval: 1 * time.Second,
		})
		if err != nil {
			t.Fatalf("NewRuntime: %v", err)
		}
		rt.now = func() time.Time { return time.Now().UTC() }

		if err := rt.HandleMessage(ctx, InboundMessage{
			Channel:   "mock-im",
			SenderID:  "ou_owner",
			MessageID: "om_p2b",
			Target:    ReplyTarget{ChatID: "oc_chat1", ChatType: "p2p", ReplyToMessageID: "om_p2b"},
			Text:      "检查状态",
		}); err != nil {
			t.Fatalf("HandleMessage: %v", err)
		}
		var saved ChannelLiveCardInfo
		for _, c := range hub.cards {
			saved = c
		}

		// Local SSE settles turn-1 / run-1.
		rt.handleSSEEvent(ctx, SSEEvent{
			Event: "run.terminal",
			Data: map[string]any{
				"run_id":         "run-1",
				"turn_id":        "turn-1",
				"kind":           "terminal",
				"terminal":       true,
				"terminal_state": "succeeded",
				"text":           "一切正常。",
			},
		})
		snapsAfterSettle := len(ch.sessions[0].snapshotList())

		// Stale reconcile returns phase="running" with the SAME run-1.
		hub.reconcileItems = []ReconciledChannelLiveCard{{
			Card:         saved,
			Phase:        "running",
			CurrentRunID: "run-1",
		}}
		if err := rt.reconcileActiveLiveCards(ctx); err != nil {
			t.Fatalf("reconcileActiveLiveCards stale: %v", err)
		}

		rt.mu.Lock()
		card := rt.cards["turn:turn-1"]
		settled := card.settled
		state := card.snap.State
		rt.mu.Unlock()
		if !settled || state != TurnStateCompleted {
			t.Fatalf("P2-B: stale running reconcile downgraded settled card: settled=%v state=%q", settled, state)
		}

		// Advance virtual clock by 10 minutes: MUST NOT emit any zombie periodic flush!
		loopDone := make(chan struct{})
		go func() {
			defer close(loopDone)
			_ = rt.runFlushLoop(ctx)
		}()
		time.Sleep(10 * time.Minute)
		cancel()
		<-loopDone

		if got := len(ch.sessions[0].snapshotList()); got != snapsAfterSettle {
			t.Fatalf("P2-B: settled card emitted zombie flushes after stale reconcile: before=%d after=%d", snapsAfterSettle, got)
		}

		// A genuinely NEWER run_id (run-2) from reconcile DOES reactivate cleanly.
		hub.reconcileItems = []ReconciledChannelLiveCard{{
			Card:         saved,
			Phase:        "running",
			CurrentRunID: "run-2",
		}}
		if err := rt.reconcileActiveLiveCards(context.Background()); err != nil {
			t.Fatalf("reconcileActiveLiveCards newer run: %v", err)
		}
		rt.mu.Lock()
		settledAfterNew := card.settled
		stateAfterNew := card.snap.State
		activeRunAfterNew := card.activeRunID
		rt.mu.Unlock()
		if settledAfterNew || stateAfterNew != TurnStateRunning || activeRunAfterNew != "run-2" {
			t.Fatalf("expected genuinely newer run-2 to reactivate card, got settled=%v state=%q activeRun=%q", settledAfterNew, stateAfterNew, activeRunAfterNew)
		}
	})
}

// TestW6ARapidTerminalDuringOpenTurnCardNoDoubleReply covers Opus Recheck 1 P2-F:
// if run.terminal arrives while OpenTurnCard is still in flight, Runtime renders the final state
// once on the opened card without emitting a duplicate direct reply or racing on card.session.
func TestW6ARapidTerminalDuringOpenTurnCardNoDoubleReply(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	hub := newW6AFakeHub()
	ch := newW6AChannel()
	openBlock := make(chan struct{})
	openEntered := make(chan struct{})
	ch.openBlock = openBlock
	ch.openEntered = openEntered

	rt, err := NewRuntime(hub, ch, RuntimeConfig{
		InstanceKey:     "work",
		OwnerExternalID: "ou_owner",
		WebBaseURL:      "https://alex.example.com",
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}

	dispatchDone := make(chan error, 1)
	go func() {
		dispatchDone <- rt.HandleMessage(ctx, InboundMessage{
			Channel:   "mock-im",
			SenderID:  "ou_owner",
			MessageID: "om_p2f",
			Target:    ReplyTarget{ChatID: "oc_chat1", ChatType: "p2p", ReplyToMessageID: "om_p2f"},
			Text:      "快速失败或完成",
		})
	}()

	// Wait until dispatchPromptTurn is blocked inside OpenTurnCard, then deliver rapid run.terminal!
	<-openEntered
	rt.handleSSEEvent(ctx, SSEEvent{
		Event: "run.terminal",
		Data: map[string]any{
			"run_id":         "run-1",
			"turn_id":        "turn-1",
			"kind":           "terminal",
			"terminal":       true,
			"terminal_state": "succeeded",
			"text":           "秒回结论。",
		},
	})
	close(openBlock)

	if err := <-dispatchDone; err != nil {
		t.Fatalf("HandleMessage: %v", err)
	}

	msgs, _ := ch.richSnapshot()
	if len(msgs) != 0 {
		t.Fatalf("P2-F: rapid terminal during OpenTurnCard must NOT emit duplicate direct reply, got %+v", msgs)
	}
	ch.cMu.Lock()
	sessCount := len(ch.sessions)
	var sess *w6aTurnSession
	if sessCount > 0 {
		sess = ch.sessions[0]
	}
	ch.cMu.Unlock()
	if sessCount != 1 {
		t.Fatalf("P2-F: expected 1 opened card, got %d", sessCount)
	}
	snaps := sess.snapshotList()
	last := snaps[len(snaps)-1]
	if last.State != TurnStateCompleted || last.Markdown != "秒回结论。" {
		t.Fatalf("P2-F: expected opened card replayed to final state, got %+v", last)
	}
	hub.lcMu.Lock()
	settledCount := 0
	for _, c := range hub.cards {
		if c.SettledAt != nil {
			settledCount++
		}
	}
	hub.lcMu.Unlock()
	if settledCount != 1 {
		t.Fatalf("P2-F: expected persisted card settled in Hub DB, settledCount=%d", settledCount)
	}
}
