package plugin

import (
	"context"
	"sync"
	"testing"
	"time"
)

type fakeHub struct {
	mu             sync.Mutex
	events         []IngestEventRequest
	bindings       map[string]ChannelBindingInfo
	uploads        []UploadAttachmentRequest
	turnReqs       []SendThreadTurnRequest
	messageRefs    []RecordChannelMessageRefRequest
	runs           int
	canceledRuns   []string
	lastOperatorID string
	resolvedGate   string
	resolvedOpt    string
	transcripts    map[string]string
}

func (f *fakeHub) BaseURL() string { return "http://127.0.0.1:9740" }
func (f *fakeHub) UploadAttachment(_ context.Context, req UploadAttachmentRequest) (AttachmentRef, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.uploads = append(f.uploads, req)
	kind := "file"
	switch {
	case len(req.MediaType) >= 6 && req.MediaType[:6] == "image/":
		kind = "image"
	case len(req.MediaType) >= 6 && req.MediaType[:6] == "audio/":
		kind = "audio"
	case len(req.MediaType) >= 6 && req.MediaType[:6] == "video/":
		kind = "video"
	}
	return AttachmentRef{
		ArtifactID: "art-fake",
		Kind:       kind,
		Name:       req.Name,
		MediaType:  req.MediaType,
		SizeBytes:  int64(len(req.Data)),
		SHA256:     "deadbeef",
		DurationMS: req.DurationMS,
		SourceKey:  req.SourceKey,
		Origin:     req.Origin,
	}, nil
}
func (f *fakeHub) IngestEvent(_ context.Context, req IngestEventRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, req)
	return nil
}
func (f *fakeHub) RouteInboundChannel(_ context.Context, req RouteInboundChannelRequest) (RouteInboundChannelResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.bindings == nil {
		f.bindings = make(map[string]ChannelBindingInfo)
	}
	bKey := req.Channel + "|" + req.SessionKey
	b, ok := f.bindings[bKey]
	if !ok {
		b = ChannelBindingInfo{
			Channel:        req.Channel,
			SessionKey:     req.SessionKey,
			ChatID:         req.ChatID,
			ThreadKey:      req.ThreadKey,
			ChatType:       req.ChatType,
			ActiveThreadID: "th-main",
		}
		f.bindings[bKey] = b
	}
	return RouteInboundChannelResponse{
		Thread:    ThreadInfo{ID: b.ActiveThreadID, SpaceID: "personal", Kind: "main", State: "open"},
		Binding:   b,
		MatchedBy: "main_thread",
	}, nil
}
func (f *fakeHub) ResetChannelBinding(_ context.Context, req ResetChannelBindingRequest) (RouteInboundChannelResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.bindings == nil {
		f.bindings = make(map[string]ChannelBindingInfo)
	}
	tid := "th-main"
	kind := "main"
	if req.TargetMode != "main" {
		tid = "th-new"
		kind = "topic"
	}
	b := ChannelBindingInfo{
		Channel:        req.Channel,
		SessionKey:     req.SessionKey,
		ChatID:         req.ChatID,
		ThreadKey:      req.ThreadKey,
		ChatType:       req.ChatType,
		ActiveThreadID: tid,
	}
	f.bindings[req.Channel+"|"+req.SessionKey] = b
	return RouteInboundChannelResponse{
		Thread:    ThreadInfo{ID: tid, SpaceID: "personal", Kind: kind, State: "open", Title: req.Title},
		Binding:   b,
		MatchedBy: req.TargetMode,
	}, nil
}
func (f *fakeHub) UpdateChannelBindingPrefs(_ context.Context, req UpdateChannelBindingPrefsRequest) (ChannelBindingInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.bindings == nil {
		f.bindings = make(map[string]ChannelBindingInfo)
	}
	bKey := req.Channel + "|" + req.SessionKey
	b := f.bindings[bKey]
	if b.ActiveThreadID == "" {
		b = ChannelBindingInfo{
			Channel:        req.Channel,
			SessionKey:     req.SessionKey,
			ChatID:         req.ChatID,
			ThreadKey:      req.ThreadKey,
			ChatType:       req.ChatType,
			ActiveThreadID: "th-main",
		}
	}
	if req.Harness != nil {
		b.Prefs.Harness = *req.Harness
	}
	if req.Model != nil {
		b.Prefs.Model = *req.Model
	}
	if req.ShowProcess != nil {
		v := *req.ShowProcess
		b.Prefs.ShowProcess = &v
	}
	f.bindings[bKey] = b
	return b, nil
}
func (f *fakeHub) ListChannelBindings(_ context.Context, channel string) ([]ChannelBindingInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []ChannelBindingInfo
	for _, b := range f.bindings {
		if b.Channel == channel {
			out = append(out, b)
		}
	}
	return out, nil
}
func (f *fakeHub) RecordChannelMessageRef(_ context.Context, req RecordChannelMessageRefRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.messageRefs = append(f.messageRefs, req)
	return nil
}
func (f *fakeHub) SendThreadTurn(_ context.Context, threadID string, req SendThreadTurnRequest) (SendThreadTurnResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runs++
	f.turnReqs = append(f.turnReqs, req)
	return SendThreadTurnResponse{
		Turn: TurnInfo{ID: "turn-1", ThreadID: threadID, Seq: int64(f.runs), UserText: req.Prompt, Status: "running"},
		Run: RunInfo{
			ID:                "run-1",
			ThreadID:          threadID,
			TurnID:            "turn-1",
			NodeID:            "local-workstation",
			HarnessInstanceID: fallbackStr(req.HarnessInstanceID, "agy"),
			Model:             req.Model,
			State:             "queued",
		},
	}, nil
}
func (f *fakeHub) PromoteThreadToMatter(_ context.Context, _ string, req PromoteThreadRequest) (PromoteThreadResponse, error) {
	return PromoteThreadResponse{
		Matter: MatterInfo{ID: "m-1", ThreadID: "th-m-1", Title: req.Title, State: "intake"},
		Thread: ThreadInfo{ID: "th-m-1", Kind: "matter", State: "open", Title: req.Title},
	}, nil
}
func (f *fakeHub) CancelRun(_ context.Context, runID, operatorID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.canceledRuns = append(f.canceledRuns, runID)
	f.lastOperatorID = operatorID
	return nil
}
func (f *fakeHub) ResolveGate(_ context.Context, gateID, chosenOption, _, operatorID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resolvedGate = gateID
	f.resolvedOpt = chosenOption
	f.lastOperatorID = operatorID
	return nil
}
func (f *fakeHub) ListNodes(_ context.Context) ([]NodeSummary, error) {
	return []NodeSummary{{
		ID:               "local-workstation",
		Name:             "Mac Workstation",
		State:            "online",
		CapacitySlots:    4,
		HarnessInstances: []string{"agy", "codex"},
	}}, nil
}
func (f *fakeHub) GetRunTranscript(_ context.Context, runID string) (string, error) {
	return f.transcripts[runID], nil
}
func (f *fakeHub) RegisterMCPServer(_ context.Context, _ MCPServerRegistration) error { return nil }
func (f *fakeHub) StreamEvents(ctx context.Context, _ func(SSEEvent)) error {
	<-ctx.Done()
	return ctx.Err()
}

type fakeTurnSession struct {
	mu      sync.Mutex
	updates []TurnCardSnapshot
}

func (s *fakeTurnSession) MessageID() string { return "om_turn_1" }
func (s *fakeTurnSession) Update(_ context.Context, snap TurnCardSnapshot) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.updates = append(s.updates, snap)
	return nil
}

type fakeChannel struct {
	mu        sync.Mutex
	texts     []string
	turnSess  *fakeTurnSession
	gateCards []GateCardRequest
}

func (c *fakeChannel) Manifest() Manifest {
	return Manifest{
		ID:           "mock-im",
		Name:         "Mock IM",
		Version:      "0.1.0",
		Capabilities: []Capability{CapabilityStreamingCards, CapabilityInteractiveButtons},
	}
}
func (c *fakeChannel) Start(ctx context.Context, _ InboundSink) error {
	<-ctx.Done()
	return ctx.Err()
}
func (c *fakeChannel) DefaultOwnerTarget() ReplyTarget {
	return ReplyTarget{ChatID: "oc_owner", ChatType: "p2p"}
}
func (c *fakeChannel) OpenTurnCard(_ context.Context, req TurnCardOpenRequest) (TurnCardSession, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.turnSess = &fakeTurnSession{updates: []TurnCardSnapshot{req.Snapshot}}
	return c.turnSess, nil
}
func (c *fakeChannel) SendGateCard(_ context.Context, req GateCardRequest) (GateCardReceipt, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gateCards = append(c.gateCards, req)
	return GateCardReceipt{MessageID: "om_gate_1", ChatID: req.Target.ChatID}, nil
}
func (c *fakeChannel) UpdateGateCard(_ context.Context, _ GateCardReceipt, _ GateCardResolution) error {
	return nil
}
func (c *fakeChannel) SendText(_ context.Context, _ ReplyTarget, text string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.texts = append(c.texts, text)
	return nil
}

func TestRegistryLifecycle(t *testing.T) {
	t.Parallel()
	reg := NewRegistry()
	manifest := Manifest{
		ID:   "feishu",
		Name: "Feishu",
		Icons: IconSet{
			DefaultSVG: []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`),
			Variants: map[string][]byte{
				"alt": []byte(`<svg xmlns="http://www.w3.org/2000/svg" id="alt"/>`),
			},
		},
	}
	if err := reg.Register(manifest, func(_ map[string]any) (ChannelPlugin, error) {
		return &fakeChannel{}, nil
	}); err != nil {
		t.Fatalf("Register failed: %v", err)
	}
	if err := reg.Register(Manifest{ID: "feishu"}, func(_ map[string]any) (ChannelPlugin, error) {
		return &fakeChannel{}, nil
	}); err == nil {
		t.Fatal("expected duplicate registration error")
	}
	if ids := reg.IDs(); len(ids) != 1 || ids[0] != "feishu" {
		t.Fatalf("unexpected IDs: %v", ids)
	}
	got, ok := reg.Manifest("feishu")
	if !ok {
		t.Fatal("expected registered manifest")
	}
	if raw, ok := got.Icons.Resolve(""); !ok || string(raw) != string(manifest.Icons.DefaultSVG) {
		t.Fatalf("unexpected default icon: ok=%v raw=%q", ok, string(raw))
	}
	if raw, ok := got.Icons.Resolve("alt"); !ok || string(raw) != string(manifest.Icons.Variants["alt"]) {
		t.Fatalf("unexpected variant icon: ok=%v raw=%q", ok, string(raw))
	}
	if raw, ok := got.Icons.Resolve("missing"); !ok || string(raw) != string(manifest.Icons.DefaultSVG) {
		t.Fatalf("expected fallback to default icon: ok=%v raw=%q", ok, string(raw))
	}
	p, err := reg.Create("feishu", nil)
	if err != nil || p == nil {
		t.Fatalf("Create failed: %v", err)
	}
}

func TestRuntimeTurnStreamingAndGateLifecycle(t *testing.T) {
	t.Parallel()
	hub := &fakeHub{transcripts: map[string]string{}}
	ch := &fakeChannel{}
	rt, err := NewRuntime(hub, ch, RuntimeConfig{
		OwnerExternalID:   "ou_owner",
		DefaultHarness:    "agy",
		CardFlushInterval: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewRuntime failed: %v", err)
	}
	defer func() { _ = rt.Close() }()

	ctx := context.Background()
	target := ReplyTarget{ChatID: "oc_chat_1", ChatType: "p2p"}

	if err := rt.HandleMessage(ctx, InboundMessage{
		Channel:   "mock-im",
		MessageID: "om_in_1",
		Target:    target,
		SenderID:  "ou_owner",
		Text:      "分析一下当前节点状态",
	}); err != nil {
		t.Fatalf("HandleMessage failed: %v", err)
	}

	if ch.turnSess == nil {
		t.Fatal("expected OpenTurnCard to be called")
	}
	if ch.turnSess.updates[0].Title != "" {
		t.Fatalf("expected empty card header title on main P2P thread, got %q", ch.turnSess.updates[0].Title)
	}
	if len(hub.messageRefs) != 1 || hub.messageRefs[0].ExternalMessageID != "om_turn_1" || hub.messageRefs[0].ThreadID != "th-main" {
		t.Fatalf("expected outbound card message ref recorded, got %+v", hub.messageRefs)
	}

	// Stream tool_call, message, and terminal SSE events.
	rt.handleSSEEvent(ctx, SSEEvent{
		Event: "run.tool_call",
		Data:  map[string]any{"run_id": "run-1", "kind": "tool_call", "summary": "read_file [active]: config.toml"},
	})
	rt.handleSSEEvent(ctx, SSEEvent{
		Event: "run.tool_call",
		Data:  map[string]any{"run_id": "run-1", "kind": "tool_call", "summary": "read_file [done]: config.toml"},
	})
	rt.handleSSEEvent(ctx, SSEEvent{
		Event: "run.message",
		Data:  map[string]any{"run_id": "run-1", "kind": "message", "text": "## 节点健康\n所有节点在线。"},
	})
	rt.handleSSEEvent(ctx, SSEEvent{
		Event: "run.terminal",
		Data: map[string]any{
			"run_id":         "run-1",
			"kind":           "terminal",
			"terminal":       true,
			"terminal_state": "succeeded",
			"tokens_in":      float64(1200),
			"tokens_out":     float64(300),
			"cost_usd":       0.012,
		},
	})

	last := ch.turnSess.updates[len(ch.turnSess.updates)-1]
	if last.State != TurnStateCompleted {
		t.Fatalf("expected completed state, got %s", last.State)
	}
	if len(last.Tools) != 1 || last.Tools[0].Name != "read_file" || last.Tools[0].Status != "done" {
		t.Fatalf("unexpected tools: %+v", last.Tools)
	}
	if last.Markdown != "## 节点健康\n所有节点在线。" {
		t.Fatalf("unexpected markdown: %q", last.Markdown)
	}

	// Gate suppressed by presence should NOT send card.
	rt.handleSSEEvent(ctx, SSEEvent{
		Event: "gate.opened",
		Data: map[string]any{
			"escalate_external": false,
			"presence_reason":   "suppressed_owner_viewing_matter",
			"gate":              map[string]any{"id": "g-suppressed", "matter_id": "m-1", "title": "Suppressed"},
		},
	})
	if len(ch.gateCards) != 0 {
		t.Fatalf("expected 0 gate cards when suppressed, got %d", len(ch.gateCards))
	}

	// Gate escalated should send card and resolve via callback.
	rt.handleSSEEvent(ctx, SSEEvent{
		Event: "gate.opened",
		Data: map[string]any{
			"escalate_external": true,
			"gate": map[string]any{
				"id":        "g-1",
				"matter_id": "m-1",
				"title":     "批准合并 PR",
				"summary":   "请确认合并到 main",
				"options":   []any{"approve", "reject"},
			},
		},
	})
	if len(ch.gateCards) != 1 || ch.gateCards[0].GateID != "g-1" {
		t.Fatalf("expected gate card g-1, got %+v", ch.gateCards)
	}

	res, err := rt.HandleAction(ctx, ActionCallback{
		Action:     "gate_resolve",
		GateID:     "g-1",
		Option:     "approve",
		OperatorID: "ou_owner",
	})
	if err != nil {
		t.Fatalf("HandleAction failed: %v", err)
	}
	if hub.resolvedGate != "g-1" || hub.resolvedOpt != "approve" {
		t.Fatalf("expected gate resolved in Hub, got %s/%s", hub.resolvedGate, hub.resolvedOpt)
	}
	if res.GateUpdated == nil || res.GateUpdated.Option != "approve" {
		t.Fatalf("expected GateUpdated payload, got %+v", res)
	}

	// Hydrate bindings from Hub SQLite API in a fresh Runtime (no local bindings.json).
	rt2, err := NewRuntime(hub, ch, RuntimeConfig{})
	if err != nil {
		t.Fatalf("NewRuntime reload failed: %v", err)
	}
	defer func() { _ = rt2.Close() }()
	rt2.syncBindingsFromHub(ctx)
	if rt2.bindings[target.SessionKey()] == nil || rt2.bindings[target.SessionKey()].ThreadID != "th-main" {
		t.Fatalf("expected Hub-synced binding for %s", target.SessionKey())
	}
}

func TestRuntimeProcessToggleDirectResultMode(t *testing.T) {
	t.Parallel()
	hub := &fakeHub{transcripts: map[string]string{}}
	ch := &fakeChannel{}

	rt, err := NewRuntime(hub, ch, RuntimeConfig{
		OwnerExternalID: "ou_1",
		DefaultHarness:  "agy",
	})
	if err != nil {
		t.Fatalf("NewRuntime failed: %v", err)
	}
	defer func() { _ = rt.Close() }()

	ctx := context.Background()
	target := ReplyTarget{ChatID: "oc_quiet", ChatType: "p2p"}

	// Toggle process display off via slash command.
	if err := rt.HandleMessage(ctx, InboundMessage{
		Channel:   "mock-im",
		MessageID: "om_cmd",
		Target:    target,
		SenderID:  "ou_1",
		Text:      "/process off",
	}); err != nil {
		t.Fatalf("/process off failed: %v", err)
	}

	// Send a normal prompt: should NOT open a process/trace card while tools run.
	if err := rt.HandleMessage(ctx, InboundMessage{
		Channel:   "mock-im",
		MessageID: "om_q1",
		Target:    target,
		SenderID:  "ou_1",
		Text:      "直接告诉我当前状态",
	}); err != nil {
		t.Fatalf("HandleMessage failed: %v", err)
	}
	if ch.turnSess != nil {
		t.Fatal("expected NO turn trace card when /process is off")
	}

	// Tool call and progress events stay silent; terminal delivers direct final text.
	rt.handleSSEEvent(ctx, SSEEvent{
		Event: "run.tool_call",
		Data:  map[string]any{"run_id": "run-1", "kind": "tool_call", "summary": "read_file [done]: a.go"},
	})
	beforeTexts := len(ch.texts)
	rt.handleSSEEvent(ctx, SSEEvent{
		Event: "run.terminal",
		Data: map[string]any{
			"run_id":         "run-1",
			"kind":           "terminal",
			"terminal":       true,
			"terminal_state": "succeeded",
			"text":           "一切正常，共 2 台节点在线。",
		},
	})
	if len(ch.texts) != beforeTexts+1 || ch.texts[len(ch.texts)-1] != "一切正常，共 2 台节点在线。" {
		t.Fatalf("expected direct final answer text, got %v", ch.texts)
	}
}

func TestRuntimeMultiInstanceGateIsolation(t *testing.T) {
	t.Parallel()
	hub := &fakeHub{transcripts: map[string]string{}}
	personalCh := &fakeChannel{}
	workCh := &fakeChannel{}

	allowUnbound := true
	denyUnbound := false
	rtPersonal, err := NewRuntime(hub, personalCh, RuntimeConfig{
		InstanceKey:         "personal",
		ReceiveUnboundGates: &allowUnbound,
	})
	if err != nil {
		t.Fatalf("NewRuntime personal: %v", err)
	}
	defer func() { _ = rtPersonal.Close() }()

	rtWork, err := NewRuntime(hub, workCh, RuntimeConfig{
		InstanceKey:         "work",
		ReceiveUnboundGates: &denyUnbound,
	})
	if err != nil {
		t.Fatalf("NewRuntime work: %v", err)
	}
	defer func() { _ = rtWork.Close() }()

	ctx := context.Background()
	// 1. Gate originating from mock-im:work MUST NOT cross-post to mock-im:personal.
	workGate := SSEEvent{
		Event: "gate.opened",
		Data: map[string]any{
			"escalate_external": true,
			"source_channel":    "mock-im:work",
			"gate":              map[string]any{"id": "g-work", "matter_id": "m-work", "title": "Work approval"},
		},
	}
	rtPersonal.handleSSEEvent(ctx, workGate)
	rtWork.handleSSEEvent(ctx, workGate)
	if len(personalCh.gateCards) != 0 {
		t.Fatalf("personal bot must NOT receive work bot gate, got %v", personalCh.gateCards)
	}
	if len(workCh.gateCards) != 1 || workCh.gateCards[0].GateID != "g-work" {
		t.Fatalf("work bot expected g-work, got %+v", workCh.gateCards)
	}

	// 2. Unbound Web gate goes ONLY to the instance with ReceiveUnboundGates=true.
	webGate := SSEEvent{
		Event: "gate.opened",
		Data: map[string]any{
			"escalate_external": true,
			"source_channel":    "web",
			"gate":              map[string]any{"id": "g-web", "matter_id": "m-web", "title": "Web merge gate"},
		},
	}
	rtPersonal.handleSSEEvent(ctx, webGate)
	rtWork.handleSSEEvent(ctx, webGate)
	if len(personalCh.gateCards) != 1 || personalCh.gateCards[0].GateID != "g-web" {
		t.Fatalf("personal bot expected unbound g-web, got %+v", personalCh.gateCards)
	}
	if len(workCh.gateCards) != 1 {
		t.Fatalf("work bot with ReceiveUnboundGates=false must NOT receive g-web, got %v", workCh.gateCards)
	}
}

func TestRuntimeHandleMessageOmitsRawSenderIDFromSourceActor(t *testing.T) {
	t.Parallel()
	hub := &fakeHub{}
	ch := &fakeChannel{}
	rt, err := NewRuntime(hub, ch, RuntimeConfig{
		InstanceKey:     "bot1",
		OwnerExternalID: "ou_example1234567890abcdef",
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Close() }()

	err = rt.HandleMessage(context.Background(), InboundMessage{
		Channel:    "mock-im",
		MessageID:  "om_1234567890",
		Target:     ReplyTarget{ChatID: "oc_chat1", ChatType: "p2p"},
		SenderID:   "ou_example1234567890abcdef",
		SenderName: "",
		Text:       "hello",
		OccurredAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatalf("HandleMessage: %v", err)
	}
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if len(hub.turnReqs) != 1 {
		t.Fatalf("expected 1 sent turn, got %d", len(hub.turnReqs))
	}
	if got := hub.turnReqs[0].SourceActor; got != "" {
		t.Fatalf("expected empty SourceActor when SenderName is unresolved, got %q", got)
	}
	if len(hub.events) == 0 || hub.events[0].Payload["sender_id"] != "ou_example1234567890abcdef" {
		t.Fatalf("expected raw sender_id preserved in inbound event payload, got %+v", hub.events)
	}
}

func TestRuntimeMatterMilestoneRoutesReplyToMatterThread(t *testing.T) {
	t.Parallel()
	hub := &fakeHub{}
	ch := &fakeChannel{}
	rt, err := NewRuntime(hub, ch, RuntimeConfig{
		InstanceKey:     "personal",
		OwnerExternalID: "ou_owner",
		WebBaseURL:      "https://alex.example.com",
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Close() }()

	ctx := context.Background()
	// Establish a binding on the origin thread via one inbound message.
	if err := rt.HandleMessage(ctx, InboundMessage{
		Channel:    "mock-im",
		MessageID:  "om_in_1",
		Target:     ReplyTarget{ChatID: "oc_p2p", ChatType: "p2p"},
		SenderID:   "ou_owner",
		SenderName: "Owner",
		Text:       "帮我跟进线上告警",
		OccurredAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("HandleMessage: %v", err)
	}

	rt.handleSSEEvent(ctx, SSEEvent{
		Event: "matter.milestone",
		Data: map[string]any{
			"matter_id":        "m-child-1",
			"matter_thread_id": "th-child-1",
			"origin_thread_id": "th-main",
			"title":            "修复告警根因",
			"to_state":         "done",
			"text":             "派生事项 **修复告警根因** 已进入「已完成」：回归测试全绿",
		},
	})

	ch.mu.Lock()
	sess := ch.turnSess
	ch.mu.Unlock()
	if sess == nil || len(sess.updates) == 0 || sess.updates[0].MatterID != "m-child-1" {
		t.Fatalf("expected milestone receipt card opened for m-child-1, got %+v", sess)
	}
	hub.mu.Lock()
	defer hub.mu.Unlock()
	var mappedToChild bool
	for _, ref := range hub.messageRefs {
		if ref.ThreadID == "th-child-1" {
			mappedToChild = true
		}
	}
	if !mappedToChild {
		t.Fatalf("expected milestone card message ref mapped to matter_thread_id th-child-1, got %+v", hub.messageRefs)
	}
}

func TestRuntimeMatterMilestoneColdCacheFallbackAndInstanceIsolation(t *testing.T) {
	t.Parallel()
	hub := &fakeHub{}
	ch := &fakeChannel{}
	rt, err := NewRuntime(hub, ch, RuntimeConfig{
		InstanceKey: "personal",
		WebBaseURL:  "https://alex.example.com",
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Close() }()

	ctx := context.Background()
	// Event from a sibling bot instance must be ignored even if matching space.
	rt.handleSSEEvent(ctx, SSEEvent{
		Event: "matter.milestone",
		Data: map[string]any{
			"matter_id":        "m-work-1",
			"matter_thread_id": "th-work-child",
			"origin_thread_id": "th-main",
			"source_channel":   "mock-im:work",
			"title":            "工作事项",
			"to_state":         "verifying",
			"text":             "工作事项待确认",
		},
	})
	ch.mu.Lock()
	gotWork := ch.turnSess
	ch.mu.Unlock()
	if gotWork != nil {
		t.Fatalf("expected sibling channel milestone to be ignored, got %+v", gotWork)
	}

	// Event from this exact channel instance with cold binding map falls back to DefaultOwnerTarget.
	rt.handleSSEEvent(ctx, SSEEvent{
		Event: "matter.milestone",
		Data: map[string]any{
			"matter_id":        "m-personal-1",
			"matter_thread_id": "th-personal-child",
			"origin_thread_id": "th-main",
			"source_channel":   "mock-im:personal",
			"title":            "个人调研",
			"to_state":         "verifying",
			"text":             "个人调研待确认",
		},
	})
	ch.mu.Lock()
	gotPersonal := ch.turnSess
	ch.mu.Unlock()
	if gotPersonal == nil || len(gotPersonal.updates) != 1 || gotPersonal.updates[0].MatterID != "m-personal-1" {
		t.Fatalf("expected DefaultOwnerTarget fallback milestone card, got %+v", gotPersonal)
	}
}
