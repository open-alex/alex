package plugin

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

type w6b1FakeHub struct {
	w6aFakeHub
	mu            sync.Mutex
	threadsResp   ChannelBindingThreadsResponse
	lastRouteReq  RouteInboundChannelRequest
	nextRouteNote string
	lastPrefsReq  UpdateChannelBindingPrefsRequest
}

func (h *w6b1FakeHub) RouteInboundChannel(_ context.Context, req RouteInboundChannelRequest) (RouteInboundChannelResponse, error) {
	h.mu.Lock()
	h.lastRouteReq = req
	note := h.nextRouteNote
	h.mu.Unlock()
	return RouteInboundChannelResponse{
		Thread:      ThreadInfo{ID: "th-main", SpaceID: "default", Kind: "topic", State: "open", Title: "默认话题"},
		Binding:     ChannelBindingInfo{Channel: req.Channel, SessionKey: req.SessionKey, ActiveThreadID: "th-main"},
		MatchedBy:   "channel_binding",
		RoutingNote: note,
	}, nil
}

func (h *w6b1FakeHub) getLastRouteReq() RouteInboundChannelRequest {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.lastRouteReq
}

func (h *w6b1FakeHub) UpdateChannelBindingPrefs(_ context.Context, req UpdateChannelBindingPrefsRequest) (ChannelBindingInfo, error) {
	h.lastPrefsReq = req
	if req.MultiThreadEnabled != nil {
		h.threadsResp.MultiThreadEnabled = *req.MultiThreadEnabled
	}
	return ChannelBindingInfo{
		Channel:        req.Channel,
		SessionKey:     req.SessionKey,
		ActiveThreadID: "th-main",
		Prefs: ChannelBindingPrefsInfo{
			ShowProcess:        req.ShowProcess,
			MultiThreadEnabled: req.MultiThreadEnabled,
		},
		UpdatedAt: time.Now().UTC(),
	}, nil
}

func (h *w6b1FakeHub) ListChannelBindingThreads(_ context.Context, _, _ string) (ChannelBindingThreadsResponse, error) {
	return h.threadsResp, nil
}

func TestW6B1ThreadsSlashCommandAndAmbiguousRoutingNote(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	hub := &w6b1FakeHub{
		w6aFakeHub: *newW6AFakeHub(),
		threadsResp: ChannelBindingThreadsResponse{
			MultiThreadEnabled: false,
			Threads: []ChannelBindingThreadInfo{
				{ThreadID: "th-main", Role: "default", Title: "默认对话", Active: true, LastRoutedAt: time.Now().UTC()},
				{ThreadID: "th-redis", Role: "candidate", Title: "Redis 故障切换", StatusLine: "已完成方案评审", LastRoutedAt: time.Now().UTC().Add(-time.Hour)},
			},
		},
	}
	ch := newW6AChannel()
	rt, err := NewRuntime(hub, ch, RuntimeConfig{
		InstanceKey:     "work",
		OwnerExternalID: "ou_owner",
		HideProcess:     true,
		WebBaseURL:      "https://alex.example.com",
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}

	target := ReplyTarget{ChatID: "oc_chat1", ChatType: "p2p", ReplyToMessageID: "om_1"}

	// 1. `/threads` lists active threads & flag status.
	if err := rt.HandleMessage(ctx, InboundMessage{Channel: "mock-im", MessageID: "om_1", Target: target, SenderID: "ou_owner", Text: "/threads"}); err != nil {
		t.Fatalf("/threads: %v", err)
	}
	ch.mu.Lock()
	listOut := ch.texts[len(ch.texts)-1]
	ch.mu.Unlock()
	if !strings.Contains(listOut, "Redis 故障切换") || !strings.Contains(listOut, "关闭") || !strings.Contains(listOut, "https://alex.example.com/?t=th-redis") {
		t.Fatalf("unexpected /threads output: %q", listOut)
	}

	// 2. `/threads on` persists multi_thread_enabled=true.
	if err := rt.HandleMessage(ctx, InboundMessage{Channel: "mock-im", MessageID: "om_2", Target: target, SenderID: "ou_owner", Text: "/threads on"}); err != nil {
		t.Fatalf("/threads on: %v", err)
	}
	if hub.lastPrefsReq.MultiThreadEnabled == nil || !*hub.lastPrefsReq.MultiThreadEnabled {
		t.Fatalf("expected multi_thread_enabled=true sent to Hub, got %+v", hub.lastPrefsReq)
	}

	// 3. Regular prompt forwards clean MessageText to RouteInboundChannel and appends RoutingNote once on reply.
	hub.nextRouteNote = "已归入《默认话题》，如不对请引用对应消息回复或发 `/new`"
	if err := rt.HandleMessage(ctx, InboundMessage{
		Channel:   "mock-im",
		MessageID: "om_3",
		Target:    ReplyTarget{ChatID: "oc_chat1", ChatType: "p2p", ReplyToMessageID: "om_3"},
		SenderID:  "ou_owner",
		Text:      "把这个参数改成 3 秒并跑回归",
	}); err != nil {
		t.Fatalf("HandleMessage prompt: %v", err)
	}
	if req := hub.getLastRouteReq(); req.MessageText != "把这个参数改成 3 秒并跑回归" || req.IsSlashCommand {
		t.Fatalf("unexpected route req: %+v", req)
	}
	rt.handleSSEEvent(ctx, SSEEvent{
		Event: "run.terminal",
		Data: map[string]any{
			"run_id":         "run-1",
			"turn_id":        "turn-1",
			"kind":           "terminal",
			"terminal":       true,
			"terminal_state": "succeeded",
			"text":           "已调整完成。",
		},
	})
	msgs, _ := ch.richSnapshot()
	if len(msgs) != 1 || !strings.Contains(msgs[0].Markdown, "已调整完成。") || !strings.Contains(msgs[0].Markdown, "已归入《默认话题》") {
		t.Fatalf("expected ambiguous routing note appended to reply, got %+v", msgs)
	}

	// 4. Opus P2-7: `/threads on` in a group chat explains P2P-only and does NOT enable multi-thread.
	hub.lastPrefsReq = UpdateChannelBindingPrefsRequest{}
	if err := rt.HandleMessage(ctx, InboundMessage{
		Channel:   "mock-im",
		MessageID: "om_grp_1",
		Target:    ReplyTarget{ChatID: "oc_group_1", ChatType: "group", ReplyToMessageID: "om_grp_1"},
		SenderID:  "ou_owner",
		Mentioned: true,
		Text:      "/threads on",
	}); err != nil {
		t.Fatalf("/threads on group: %v", err)
	}
	if hub.lastPrefsReq.MultiThreadEnabled != nil {
		t.Fatalf("group /threads on must not persist MultiThreadEnabled, got %+v", hub.lastPrefsReq)
	}
	ch.mu.Lock()
	grpOut := ch.texts[len(ch.texts)-1]
	ch.mu.Unlock()
	if !strings.Contains(grpOut, "仅适用于单聊") {
		t.Fatalf("expected P2P-only message for group /threads on, got %q", grpOut)
	}

	// 5. Opus P2-5: card retry bypasses multi-thread classifier (sets IsSlashCommand=true).
	if _, err := rt.HandleAction(ctx, ActionCallback{
		Channel:    "mock-im",
		Action:     "retry",
		ChatID:     "oc_chat1",
		OperatorID: "ou_owner",
	}); err != nil {
		t.Fatalf("HandleAction retry: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if req := hub.getLastRouteReq(); req.IsSlashCommand && req.MessageText == "把这个参数改成 3 秒并跑回归" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if req := hub.getLastRouteReq(); !req.IsSlashCommand {
		t.Fatalf("expected retry action to bypass multi-thread routing (IsSlashCommand=true), got %+v", req)
	}
}
