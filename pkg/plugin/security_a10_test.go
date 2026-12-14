package plugin

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

type spySecurityChannel struct {
	fakeChannel
	ownerTarget ReplyTarget
	textTargets []ReplyTarget
}

func (c *spySecurityChannel) DefaultOwnerTarget() ReplyTarget {
	return c.ownerTarget
}

func (c *spySecurityChannel) SendText(ctx context.Context, target ReplyTarget, text string) error {
	c.mu.Lock()
	c.textTargets = append(c.textTargets, target)
	c.mu.Unlock()
	return c.fakeChannel.SendText(ctx, target, text)
}

func TestRuntimeA10CardActionOwnerAuthorization(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	hub := &fakeHub{}
	ch := &spySecurityChannel{ownerTarget: ReplyTarget{ChatID: "oc_owner_dm", ChatType: "p2p"}}
	rt, err := NewRuntime(hub, ch, RuntimeConfig{
		InstanceKey:     "bot",
		OwnerExternalID: "ou_owner",
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	rt.bindings["oc_owner_dm"] = &SessionBinding{
		SessionKey:  "oc_owner_dm",
		Target:      ReplyTarget{ChatID: "oc_owner_dm", ChatType: "p2p"},
		ThreadID:    "th-1",
		ActiveRunID: "run-1",
		LastPrompt:  "owner secret prompt",
	}

	// Non-owner and empty operator must be denied for gate_resolve, interrupt, and retry with ZERO Hub calls.
	for _, opID := range []string{"ou_colleague", ""} {
		for _, cb := range []ActionCallback{
			{Action: "gate_resolve", GateID: "g-1", Option: "approve", OperatorID: opID},
			{Action: "interrupt", RunID: "run-1", OperatorID: opID},
			{Action: "retry", ChatID: "oc_owner_dm", OperatorID: opID},
		} {
			res, aErr := rt.HandleAction(ctx, cb)
			if aErr != nil {
				t.Fatalf("HandleAction(%s, %q): %v", cb.Action, opID, aErr)
			}
			if res.ToastType != "error" || !strings.Contains(res.ToastText, "仅主人可操作") {
				t.Fatalf("expected owner-only denial for %s/%q, got %+v", cb.Action, opID, res)
			}
		}
	}
	hub.mu.Lock()
	if hub.resolvedGate != "" || len(hub.canceledRuns) != 0 || len(hub.turnReqs) != 0 {
		t.Fatalf("non-owner card actions must make ZERO Hub calls: resolved=%q canceled=%v turns=%d", hub.resolvedGate, hub.canceledRuns, len(hub.turnReqs))
	}
	hub.mu.Unlock()

	// Unpaired instance (OwnerExternalID == "") also fails closed.
	unpairedRT, err := NewRuntime(hub, ch, RuntimeConfig{InstanceKey: "unpaired"})
	if err != nil {
		t.Fatalf("NewRuntime unpaired: %v", err)
	}
	if res, _ := unpairedRT.HandleAction(ctx, ActionCallback{Action: "gate_resolve", GateID: "g-1", Option: "approve", OperatorID: "ou_owner"}); res.ToastType != "error" {
		t.Fatalf("unpaired runtime must deny card actions, got %+v", res)
	}

	// Verified owner succeeds and forwards OperatorID to Hub.
	if res, aErr := rt.HandleAction(ctx, ActionCallback{Action: "gate_resolve", GateID: "g-1", Option: "approve_once", OperatorID: "ou_owner"}); aErr != nil || res.ToastType != "success" {
		t.Fatalf("owner gate_resolve failed: res=%+v err=%v", res, aErr)
	}
	if res, aErr := rt.HandleAction(ctx, ActionCallback{Action: "interrupt", RunID: "run-1", OperatorID: "ou_owner"}); aErr != nil || res.ToastType != "info" {
		t.Fatalf("owner interrupt failed: res=%+v err=%v", res, aErr)
	}
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if hub.resolvedGate != "g-1" || len(hub.canceledRuns) != 1 || hub.lastOperatorID != "ou_owner" {
		t.Fatalf("expected Hub calls with owner operator_id, got gate=%q canceled=%v op=%q", hub.resolvedGate, hub.canceledRuns, hub.lastOperatorID)
	}
}

func TestRuntimeA10N1SensitiveGatesOnlyDeliveredToOwnerDM(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	sensitiveKinds := []string{
		"secret_grant",
		"high_risk_tool",
		"permission_request",
		"code_merge",
		"budget_cap",
		"outbound_send",
		"mitigation_approval",
	}

	for _, kind := range sensitiveKinds {
		t.Run("non_owner_p2p_"+kind, func(t *testing.T) {
			t.Parallel()
			hub := &fakeHub{}
			ch := &spySecurityChannel{ownerTarget: ReplyTarget{ChatID: "oc_owner_dm", ChatType: "p2p"}}
			rt, err := NewRuntime(hub, ch, RuntimeConfig{
				InstanceKey:     "work",
				OwnerExternalID: "ou_owner",
			})
			if err != nil {
				t.Fatalf("NewRuntime: %v", err)
			}
			// Simulate a legacy/attacker P2P binding on the matter.
			rt.bindings["oc_attacker_p2p"] = &SessionBinding{
				SessionKey: "oc_attacker_p2p",
				Target:     ReplyTarget{ChatID: "oc_attacker_p2p", ChatType: "p2p"},
				ThreadID:   "th-atk",
				MatterID:   "m-atk",
			}
			rt.matterToKey["m-atk"] = "oc_attacker_p2p"

			rt.handleSSEEvent(ctx, SSEEvent{
				Event: "gate.opened",
				Data: map[string]any{
					"source_channel":    "mock-im:work",
					"origin_message_id": "om_atk_msg",
					"escalate_external": true,
					"gate": map[string]any{
						"id":        "gate-" + kind,
						"matter_id": "m-atk",
						"thread_id": "th-atk",
						"kind":      kind,
						"title":     "Privileged approval",
						"summary":   "Sensitive secret detail",
					},
				},
			})

			ch.mu.Lock()
			defer ch.mu.Unlock()
			if len(ch.gateCards) != 1 {
				t.Fatalf("expected 1 gate card diverted to owner DM, got %d", len(ch.gateCards))
			}
			if ch.gateCards[0].Target.ChatID != "oc_owner_dm" || ch.gateCards[0].Target.ReplyToMessageID != "" {
				t.Fatalf("sensitive gate MUST be delivered ONLY to oc_owner_dm without attacker message quote, got %+v", ch.gateCards[0].Target)
			}
			if len(ch.texts) != 0 {
				t.Fatalf("non-owner P2P must receive ZERO notices when sensitive gate is diverted, got %v", ch.texts)
			}
		})
	}

	// Group chat: sensitive gate diverts interactive buttons strictly to owner DM and posts only a 1-line neutral notice in group.
	t.Run("shared_group_diverts_to_owner_dm_with_neutral_notice", func(t *testing.T) {
		t.Parallel()
		hub := &fakeHub{}
		ch := &spySecurityChannel{ownerTarget: ReplyTarget{ChatID: "oc_owner_dm", ChatType: "p2p"}}
		rt, err := NewRuntime(hub, ch, RuntimeConfig{
			InstanceKey:     "work",
			OwnerExternalID: "ou_owner",
		})
		if err != nil {
			t.Fatalf("NewRuntime: %v", err)
		}
		rt.bindings["oc_group_1"] = &SessionBinding{
			SessionKey: "oc_group_1",
			Target:     ReplyTarget{ChatID: "oc_group_1", ChatType: "group"},
			ThreadID:   "th-grp",
			MatterID:   "m-grp",
		}
		rt.matterToKey["m-grp"] = "oc_group_1"

		rt.handleSSEEvent(ctx, SSEEvent{
			Event: "gate.opened",
			Data: map[string]any{
				"source_channel":    "mock-im:work",
				"origin_message_id": "om_grp_msg",
				"escalate_external": true,
				"gate": map[string]any{
					"id":        "gate-grp-secret",
					"matter_id": "m-grp",
					"thread_id": "th-grp",
					"kind":      "secret_grant",
					"title":     "Inject PROD_DB_KEY",
					"summary":   "Needs PROD_DB_KEY",
				},
			},
		})

		ch.mu.Lock()
		defer ch.mu.Unlock()
		if len(ch.gateCards) != 1 || ch.gateCards[0].Target.ChatID != "oc_owner_dm" {
			t.Fatalf("expected interactive card ONLY in owner DM, got %+v", ch.gateCards)
		}
		if len(ch.texts) != 1 || len(ch.textTargets) != 1 || ch.textTargets[0].ChatID != "oc_group_1" {
			t.Fatalf("expected 1 neutral text notice in group, got texts=%v targets=%+v", ch.texts, ch.textTargets)
		}
		if strings.Contains(ch.texts[0], "PROD_DB_KEY") {
			t.Fatalf("neutral group notice must not leak secret details: %q", ch.texts[0])
		}
		// Opus A10 P1-1 Layer A: diverted DM gate card MUST NOT record a message_ref pointing back to the group thread!
		hub.mu.Lock()
		defer hub.mu.Unlock()
		if len(hub.messageRefs) != 0 {
			t.Fatalf("diverted DM gate card must NOT record message_ref to group thread, got %+v", hub.messageRefs)
		}
	})

	// Hub-authoritative owner_only_delivery=true flag diverts even unknown future Gate kinds (Opus P2-3).
	t.Run("hub_owner_only_delivery_flag_diverts_unknown_gate_kind", func(t *testing.T) {
		t.Parallel()
		hub := &fakeHub{}
		ch := &spySecurityChannel{ownerTarget: ReplyTarget{ChatID: "oc_owner_dm", ChatType: "p2p"}}
		rt, err := NewRuntime(hub, ch, RuntimeConfig{
			InstanceKey:     "work",
			OwnerExternalID: "ou_owner",
		})
		if err != nil {
			t.Fatalf("NewRuntime: %v", err)
		}
		rt.bindings["oc_group_1"] = &SessionBinding{
			SessionKey: "oc_group_1",
			Target:     ReplyTarget{ChatID: "oc_group_1", ChatType: "group"},
			ThreadID:   "th-grp",
			MatterID:   "m-grp",
		}
		rt.matterToKey["m-grp"] = "oc_group_1"

		rt.handleSSEEvent(ctx, SSEEvent{
			Event: "gate.opened",
			Data: map[string]any{
				"source_channel":      "mock-im:work",
				"escalate_external":   true,
				"owner_only_delivery": true,
				"gate": map[string]any{
					"id":        "gate-future-kind",
					"matter_id": "m-grp",
					"thread_id": "th-grp",
					"kind":      "future_privileged_action",
					"title":     "Future privileged op",
				},
			},
		})
		ch.mu.Lock()
		defer ch.mu.Unlock()
		if len(ch.gateCards) != 1 || ch.gateCards[0].Target.ChatID != "oc_owner_dm" {
			t.Fatalf("expected Hub owner_only_delivery flag to divert card to owner DM, got %+v", ch.gateCards)
		}
		hub.mu.Lock()
		defer hub.mu.Unlock()
		if len(hub.messageRefs) != 0 {
			t.Fatalf("diverted future gate card must NOT record message_ref, got %+v", hub.messageRefs)
		}
	})

	// Unpaired instance (no owner DM target) must suppress sensitive gates completely.
	t.Run("unpaired_suppresses_sensitive_gate", func(t *testing.T) {
		t.Parallel()
		hub := &fakeHub{}
		ch := &spySecurityChannel{ownerTarget: ReplyTarget{}}
		rt, err := NewRuntime(hub, ch, RuntimeConfig{InstanceKey: "unpaired"})
		if err != nil {
			t.Fatalf("NewRuntime: %v", err)
		}
		rt.bindings["oc_group_1"] = &SessionBinding{
			SessionKey: "oc_group_1",
			Target:     ReplyTarget{ChatID: "oc_group_1", ChatType: "group"},
			ThreadID:   "th-grp",
			MatterID:   "m-grp",
		}
		rt.matterToKey["m-grp"] = "oc_group_1"

		rt.handleSSEEvent(ctx, SSEEvent{
			Event: "gate.opened",
			Data: map[string]any{
				"source_channel":    "mock-im:unpaired",
				"escalate_external": true,
				"gate": map[string]any{
					"id":        "gate-unpaired",
					"matter_id": "m-grp",
					"kind":      "secret_grant",
					"title":     "Secret",
				},
			},
		})
		ch.mu.Lock()
		defer ch.mu.Unlock()
		if len(ch.gateCards) != 0 || len(ch.texts) != 0 {
			t.Fatalf("unpaired runtime must suppress sensitive gate completely, got cards=%d texts=%d", len(ch.gateCards), len(ch.texts))
		}
	})
}

func TestRuntimeA10SharedGroupSafeguardsAndMirrorWebIsolation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	hub := &fakeHub{}
	ch := &spySecurityChannel{ownerTarget: ReplyTarget{ChatID: "oc_owner_dm", ChatType: "p2p"}}
	rt, err := NewRuntime(hub, ch, RuntimeConfig{
		InstanceKey:     "personal",
		OwnerExternalID: "ou_owner",
		HideProcess:     false, // even when ShowProcess is enabled globally, shared groups force it OFF
		MirrorWebTurns:  true,
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}

	groupTarget := ReplyTarget{ChatID: "oc_group_shared", ChatType: "group", ReplyToMessageID: "om_g1"}

	// 1. /main in group is rejected without calling Hub.
	if err := rt.HandleMessage(ctx, InboundMessage{
		Channel: "mock-im", MessageID: "om_g_main", Target: groupTarget, SenderID: "ou_owner", Mentioned: true, Text: "/main",
	}); err != nil {
		t.Fatalf("/main in group: %v", err)
	}
	// 2. /process on in group is rejected.
	if err := rt.HandleMessage(ctx, InboundMessage{
		Channel: "mock-im", MessageID: "om_g_proc", Target: groupTarget, SenderID: "ou_owner", Mentioned: true, Text: "/process on",
	}); err != nil {
		t.Fatalf("/process on in group: %v", err)
	}
	// 3. /status in group sends node details to owner DM only, posting neutral notice in group.
	if err := rt.HandleMessage(ctx, InboundMessage{
		Channel: "mock-im", MessageID: "om_g_status", Target: groupTarget, SenderID: "ou_owner", Mentioned: true, Text: "/status",
	}); err != nil {
		t.Fatalf("/status in group: %v", err)
	}
	ch.mu.Lock()
	var dmGotNodes, groupLeakedNodes bool
	for i, txt := range ch.texts {
		tgt := ch.textTargets[i]
		if tgt.ChatID == "oc_owner_dm" && strings.Contains(txt, "local-workstation") {
			dmGotNodes = true
		}
		if tgt.ChatID == "oc_group_shared" && strings.Contains(txt, "local-workstation") {
			groupLeakedNodes = true
		}
	}
	ch.mu.Unlock()
	if !dmGotNodes || groupLeakedNodes {
		t.Fatalf("expected /status details routed to owner DM only (dmGotNodes=%v groupLeakedNodes=%v)", dmGotNodes, groupLeakedNodes)
	}

	// 4. Normal group prompt forces ShowProcess=false and forwards ChatType="group".
	if err := rt.HandleMessage(ctx, InboundMessage{
		Channel: "mock-im", MessageID: "om_g_prompt", Target: groupTarget, SenderID: "ou_owner", Mentioned: true, Text: "总结一下结论",
	}); err != nil {
		t.Fatalf("group prompt: %v", err)
	}
	hub.mu.Lock()
	if len(hub.turnReqs) != 1 || hub.turnReqs[0].ShowProcess == nil || *hub.turnReqs[0].ShowProcess || hub.turnReqs[0].ChatType != "group" {
		t.Fatalf("expected group turn ShowProcess=false and ChatType=group, got %+v", hub.turnReqs)
	}
	hub.mu.Unlock()
	if ch.turnSess != nil {
		t.Fatalf("shared group must NOT open streaming process trace card")
	}

	// 5. MirrorWebTurns=true must NOT mirror private Web turns into a group binding (N5)
	//    or a legacy non-owner P2P binding (Opus P2-10).
	rt.bindings["oc_legacy_non_owner_p2p"] = &SessionBinding{
		SessionKey: "oc_legacy_non_owner_p2p",
		Target:     ReplyTarget{ChatID: "oc_legacy_non_owner_p2p", ChatType: "p2p"},
		ThreadID:   "th-legacy-p2p",
	}
	rt.handleSSEEvent(ctx, SSEEvent{
		Event: "turn.created",
		Data: map[string]any{
			"thread_id":      "th-main",
			"turn_id":        "turn-web-private",
			"run_id":         "run-web-private",
			"origin":         "web",
			"source_channel": "web",
		},
	})
	rt.handleSSEEvent(ctx, SSEEvent{
		Event: "turn.created",
		Data: map[string]any{
			"thread_id":      "th-legacy-p2p",
			"turn_id":        "turn-web-legacy",
			"run_id":         "run-web-legacy",
			"origin":         "web",
			"source_channel": "web",
		},
	})
	rt.mu.Lock()
	_, mirroredGroup := rt.runToCard["run-web-private"]
	_, mirroredLegacy := rt.runToCard["run-web-legacy"]
	rt.mu.Unlock()
	if mirroredGroup || mirroredLegacy {
		t.Fatalf("private Web turn must NEVER mirror into group or non-owner P2P binding (group=%v legacy=%v)", mirroredGroup, mirroredLegacy)
	}
}

func TestRuntimeA10NonOwnerStaticReplyCooldownSynctest(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		hub := &fakeHub{}
		ch := &spySecurityChannel{ownerTarget: ReplyTarget{ChatID: "oc_owner_dm", ChatType: "p2p"}}
		rt, err := NewRuntime(hub, ch, RuntimeConfig{
			InstanceKey:       "assistant",
			OwnerExternalID:   "ou_owner",
			NonOwnerReplyText: "当前助手仅开放给授权联系人使用。",
		})
		if err != nil {
			t.Fatalf("NewRuntime: %v", err)
		}
		// Use standard time.Now() inside synctest bubble so virtual clock controls 24h cooldown deterministically!
		rt.now = func() time.Time { return time.Now().UTC() }

		dmEnv := InboundEnvelope{
			Channel:   "mock-im",
			MessageID: "om_ext_1",
			Target:    ReplyTarget{ChatID: "oc_ext_dm", ChatType: "p2p"},
			SenderID:  "ou_colleague_a",
		}
		// 1st DM -> rejected with static notice.
		d1 := rt.AdmitInbound(ctx, dmEnv)
		if d1.Allow || d1.Reason != "non_owner" || d1.AutoReply != "当前助手仅开放给授权联系人使用。" {
			t.Fatalf("expected 1st non-owner DM to emit static notice, got %+v", d1)
		}
		// 2nd DM 1 hour later -> silently dropped (cooldown active).
		time.Sleep(1 * time.Hour)
		d2 := rt.AdmitInbound(ctx, dmEnv)
		if d2.Allow || d2.AutoReply != "" {
			t.Fatalf("expected 2nd DM within 24h to be silent, got %+v", d2)
		}
		// Unmentioned group chatter by a different colleague -> NEVER emits auto-reply.
		dGrpSilent := rt.AdmitInbound(ctx, InboundEnvelope{
			Channel:       "mock-im",
			MessageID:     "om_grp_chat",
			Target:        ReplyTarget{ChatID: "oc_grp", ChatType: "group"},
			SenderID:      "ou_colleague_b",
			MentionedSelf: false,
		})
		if dGrpSilent.Allow || dGrpSilent.AutoReply != "" {
			t.Fatalf("unmentioned group chatter must NEVER trigger auto-reply, got %+v", dGrpSilent)
		}
		// Still within 24h (23h59m total) -> silent.
		time.Sleep(22*time.Hour + 59*time.Minute)
		d3 := rt.AdmitInbound(ctx, dmEnv)
		if d3.Allow || d3.AutoReply != "" {
			t.Fatalf("expected DM at 23h59m to remain silent, got %+v", d3)
		}
		// Past 24h -> emits notice again once.
		time.Sleep(2 * time.Minute)
		d4 := rt.AdmitInbound(ctx, dmEnv)
		if d4.Allow || d4.AutoReply != "当前助手仅开放给授权联系人使用。" {
			t.Fatalf("expected DM after 24h cooldown to emit static notice again, got %+v", d4)
		}
		// Zero Hub calls throughout.
		hub.mu.Lock()
		defer hub.mu.Unlock()
		if len(hub.events) != 0 || len(hub.turnReqs) != 0 {
			t.Fatalf("denied messages must make ZERO Hub calls")
		}
	})
}

func TestRuntimeA10NonOwnerCooldownMapCapFailsClosed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	hub := &fakeHub{}
	ch := &spySecurityChannel{ownerTarget: ReplyTarget{ChatID: "oc_owner_dm", ChatType: "p2p"}}
	rt, err := NewRuntime(hub, ch, RuntimeConfig{
		InstanceKey:       "assistant",
		OwnerExternalID:   "ou_owner",
		NonOwnerReplyText: "仅主人可用",
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	rt.now = func() time.Time { return now }

	// Fill cooldown table to capacity with unexpired entries (Opus P2-5).
	rt.mu.Lock()
	for i := range maxTrackedNonOwnerSenders {
		rt.nonOwnerNotified["ou_seed_"+string(rune(0x1000+i))] = now
	}
	rt.mu.Unlock()

	dec := rt.AdmitInbound(ctx, InboundEnvelope{
		Channel:   "mock-im",
		MessageID: "om_flood",
		Target:    ReplyTarget{ChatID: "oc_flood", ChatType: "p2p"},
		SenderID:  "ou_attacker_513",
	})
	if dec.Allow || dec.AutoReply != "" {
		t.Fatalf("when cooldown table is full with unexpired entries, must fail closed without auto-reply, got %+v", dec)
	}
}
