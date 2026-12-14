package plugin

import (
	"context"
	"strings"
	"sync"
	"testing"
)

type stubExternalAssistantHub struct {
	fakeHub
	extMu   sync.Mutex
	extReqs []ExternalAssistantReplyRequest
	extResp ExternalAssistantReplyResponse
	extErr  error
}

func (h *stubExternalAssistantHub) ExternalAssistantReply(_ context.Context, req ExternalAssistantReplyRequest) (ExternalAssistantReplyResponse, error) {
	h.extMu.Lock()
	h.extReqs = append(h.extReqs, req)
	resp, err := h.extResp, h.extErr
	h.extMu.Unlock()
	return resp, err
}

func TestRuntimeA11Tier2WhitelistAssistantForwardingAndIsolation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	hub := &stubExternalAssistantHub{
		extResp: ExternalAssistantReplyResponse{
			AuditID:   "aud-1",
			ReplyText: "Public FAQ answer: SLA is 99.9%.",
			Verdict:   "passed",
		},
	}
	ch := &spySecurityChannel{ownerTarget: ReplyTarget{ChatID: "oc_owner_dm", ChatType: "p2p"}}
	rt, err := NewRuntime(hub, ch, RuntimeConfig{
		InstanceKey:     "desk",
		OwnerExternalID: "ou_owner",
		AccessPolicy:    "whitelist_assistant",
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}

	// 1. Group message from colleague WITHOUT @self must still be rejected.
	decUnmentioned := rt.AdmitInbound(ctx, InboundEnvelope{
		Channel: "feishu", MessageID: "om_g1",
		Target: ReplyTarget{ChatID: "oc_grp", ChatType: "group"}, SenderID: "ou_colleague", MentionedSelf: false,
	})
	if decUnmentioned.Allow {
		t.Fatalf("expected unmentioned group colleague message to be rejected, got %+v", decUnmentioned)
	}

	// 2. Group message from colleague WITH @self is admitted as ExternalAssistant.
	decMentioned := rt.AdmitInbound(ctx, InboundEnvelope{
		Channel: "feishu", MessageID: "om_g2",
		Target: ReplyTarget{ChatID: "oc_grp", ChatType: "group"}, SenderID: "ou_colleague", MentionedSelf: true,
	})
	if !decMentioned.Allow || !decMentioned.ExternalAssistant {
		t.Fatalf("expected mentioned group colleague message to admit as ExternalAssistant, got %+v", decMentioned)
	}

	// 3. Slash command from colleague is rejected cleanly without touching Owner Hub routes/events.
	if err := rt.HandleMessage(ctx, InboundMessage{
		Channel: "feishu", MessageID: "om_slash",
		Target:   ReplyTarget{ChatID: "oc_colleague_dm", ChatType: "p2p"},
		SenderID: "ou_colleague", SenderName: "Colleague A", Text: "/status",
	}); err != nil {
		t.Fatalf("HandleMessage slash: %v", err)
	}
	hub.extMu.Lock()
	extCallsAfterSlash := len(hub.extReqs)
	hub.extMu.Unlock()
	if extCallsAfterSlash != 0 {
		t.Fatalf("slash command from colleague must not call ExternalAssistantReply")
	}

	// 4. Normal question from colleague calls ExternalAssistantReply, quotes msg.MessageID, and NEVER touches Owner bindings/turns.
	if err := rt.HandleMessage(ctx, InboundMessage{
		Channel: "feishu", MessageID: "om_q1",
		Target:   ReplyTarget{ChatID: "oc_colleague_dm", ChatType: "p2p"},
		SenderID: "ou_colleague", SenderName: "Colleague A", Text: "What is the product SLA?",
	}); err != nil {
		t.Fatalf("HandleMessage question: %v", err)
	}

	hub.extMu.Lock()
	gotExtReqs := append([]ExternalAssistantReplyRequest(nil), hub.extReqs...)
	hub.extMu.Unlock()
	if len(gotExtReqs) != 1 || gotExtReqs[0].SenderID != "ou_colleague" || gotExtReqs[0].Text != "What is the product SLA?" {
		t.Fatalf("unexpected ExternalAssistantReply requests: %+v", gotExtReqs)
	}

	hub.mu.Lock()
	if len(hub.turnReqs) != 0 || len(hub.events) != 0 {
		t.Fatalf("Tier-2 assistant must make ZERO Owner turn/event calls, got turns=%d events=%d", len(hub.turnReqs), len(hub.events))
	}
	hub.mu.Unlock()

	ch.mu.Lock()
	defer ch.mu.Unlock()
	if len(ch.texts) != 2 || !strings.Contains(ch.texts[0], "仅限本人使用") || ch.texts[1] != "Public FAQ answer: SLA is 99.9%." {
		t.Fatalf("unexpected sent replies: %q", ch.texts)
	}
	if ch.textTargets[1].ReplyToMessageID != "om_q1" {
		t.Fatalf("expected Tier-2 reply to quote om_q1, got %q", ch.textTargets[1].ReplyToMessageID)
	}
}

func TestRuntimeA11SystemDefaultNoticeRoutingAndOpenIDMirrorGuard_OpusP2C(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// 1. System notice & owner DM notice strictly match target_channel == r.sourceChannelTag().
	hubA := &fakeHub{}
	chA := &spySecurityChannel{ownerTarget: ReplyTarget{ChatID: "oc_owner_dm_a", ChatType: "p2p"}}
	rtA, err := NewRuntime(hubA, chA, RuntimeConfig{
		InstanceKey:     "alpha",
		OwnerExternalID: "ou_owner",
		IsSystemDefault: true,
	})
	if err != nil {
		t.Fatalf("NewRuntime A: %v", err)
	}
	chB := &spySecurityChannel{ownerTarget: ReplyTarget{ChatID: "oc_owner_dm_b", ChatType: "p2p"}}
	rtB, err := NewRuntime(&fakeHub{}, chB, RuntimeConfig{
		InstanceKey:     "beta",
		OwnerExternalID: "ou_owner",
		IsSystemDefault: false,
	})
	if err != nil {
		t.Fatalf("NewRuntime B: %v", err)
	}

	sysEv := SSEEvent{
		Event: "system.notice",
		Data: map[string]any{
			"target_channel": rtA.sourceChannelTag(),
			"kind":           "system.watchdog.low_disk",
			"summary":        "Free space below 5GB",
		},
	}
	rtA.handleSystemNoticeSSE(ctx, sysEv)
	rtB.handleSystemNoticeSSE(ctx, sysEv)

	dmEv := SSEEvent{
		Event: "owner.dm_notice",
		Data: map[string]any{
			"target_channel": rtA.sourceChannelTag(),
			"title":          "Egress Diverted",
			"body":           "Private details diverted here",
		},
	}
	rtA.handleOwnerDMNoticeSSE(ctx, dmEv)
	rtB.handleOwnerDMNoticeSSE(ctx, dmEv)

	chA.mu.Lock()
	gotA := len(chA.texts)
	chA.mu.Unlock()
	chB.mu.Lock()
	gotB := len(chB.texts)
	chB.mu.Unlock()
	if gotA != 2 || gotB != 0 {
		t.Fatalf("expected system/owner-dm notices delivered strictly to target bot A (got A=%d B=%d)", gotA, gotB)
	}

	// 2. Opus P2-C: MirrorWebTurns must NOT mirror to synthetic "open_id:..." fallback target!
	chFallback := &spySecurityChannel{ownerTarget: ReplyTarget{ChatID: "open_id:ou_owner", ChatType: "p2p"}}
	rtFallback, err := NewRuntime(&fakeHub{}, chFallback, RuntimeConfig{
		InstanceKey:     "mirror",
		OwnerExternalID: "ou_owner",
		MirrorWebTurns:  true,
	})
	if err != nil {
		t.Fatalf("NewRuntime mirror: %v", err)
	}
	rtFallback.bindings["oc_colleague_dm"] = &SessionBinding{
		SessionKey: "oc_colleague_dm",
		Target:     ReplyTarget{ChatID: "oc_colleague_dm", ChatType: "p2p"},
		ThreadID:   "th-web",
	}
	rtFallback.handleTurnCreatedSSE(ctx, SSEEvent{
		Event: "turn.created",
		Data: map[string]any{
			"thread_id": "th-web",
			"turn_id":   "turn-web-1",
			"run_id":    "run-web-1",
			"origin":    "web",
			"prompt":    "private web prompt",
		},
	})
	chFallback.mu.Lock()
	mirroredTexts := len(chFallback.texts)
	mirroredCard := chFallback.turnSess != nil
	chFallback.mu.Unlock()
	if mirroredTexts != 0 || mirroredCard {
		t.Fatalf("Opus P2-C violation: MirrorWebTurns must skip open_id: fallback target (texts=%d card=%v)", mirroredTexts, mirroredCard)
	}
}
