package hub

import (
	"context"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// Seed the pre-upgrade format: every Feishu chat shared "main" and only
// outbox.payload_json recorded the actual destination.
func seedWarmDM(t *testing.T, h *Hub, status domain.SessionStatus, age time.Duration) (domain.Thread, domain.Session) {
	t.Helper()
	ctx := t.Context()
	ag, persona, err := h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	chat, err := h.store.UpsertChat(ctx, domain.Chat{Channel: "feishu", ExternalChatID: "main", AgentID: ag.ID, PersonaID: persona.ID})
	if err != nil {
		t.Fatal(err)
	}
	th, err := h.store.CreateThread(ctx, domain.Thread{
		ChatID: chat.ID, AgentID: ag.ID, PersonaID: persona.ID, TargetNodeID: "nod_test",
		Title: "hi", Status: string(status), SlotState: domain.SlotReleased, UpdatedAt: h.now().Add(-age),
	})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := h.store.CreateSession(ctx, domain.Session{
		ThreadID: th.ID, NodeID: "nod_test", Harness: domain.HarnessCodex, Tier: "workhorse",
		Effort: "medium", PermissionMode: domain.PermDefault, CWD: ".", Status: status,
		CLISessionRef: "qa-native-ref", UpdatedAt: th.UpdatedAt,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.store.CreateOutbox(ctx, domain.OutboxEntry{
		Channel: "feishu", ChatID: chat.ID, ThreadID: th.ID, IdempotencyKey: "feishu-reply-om_prev",
		PayloadJSON: `{"chat_id":"oc_previous","chat_type":"p2p","reply_to":"om_prev"}`, Status: "sent",
	})
	if err != nil {
		t.Fatal(err)
	}
	return th, sess
}

func TestFeishuWarmDMContinuity(t *testing.T) {
	for _, tc := range []struct {
		name                              string
		status                            domain.SessionStatus
		age                               time.Duration
		chat, kind, topic, prompt, action string
	}{
		{"prior_release_after_85_minutes", domain.SessionCompleted, 85 * time.Minute, "oc_previous", "p2p", "", "你好", "append_warm"},
		{"web_to_feishu_long_follow_up", domain.SessionCompleted, time.Minute, "oc_previous", "p2p", "", "接着说，刚才网页给的新回执是什么？只答回执，不调工具。", "append_warm"},
		{"reference_to_previous", domain.SessionCompleted, time.Minute, "oc_previous", "p2p", "", "刚才那份清单里，第二项应该怎么执行？", "append_warm"},
		{"explicit_new_topic", domain.SessionCompleted, time.Minute, "oc_previous", "p2p", "", "新话题：接着说我们的部署安排", "new_session"},
		{"long_follow_up_another_chat", domain.SessionCompleted, time.Minute, "oc_other", "p2p", "", "接着说，刚才网页给的新回执是什么？只答回执，不调工具。", "new_session"},
		{"unrelated_long", domain.SessionCompleted, time.Minute, "oc_previous", "p2p", "", "继续教育平台的招生简章请整理成一份正式摘要。", "new_session"},
		{"follow_up", domain.SessionInterrupted, time.Minute, "oc_previous", "p2p", "", "那接下来呢？", "append_warm"},
		{"continue_after_error", domain.SessionFailed, time.Minute, "oc_previous", "p2p", "", "继续", "append_warm"},
		{"continue_after_limit", domain.SessionPausedQuota, time.Minute, "oc_previous", "p2p", "", "继续", "append_warm"},
		{"error_in_another_chat", domain.SessionFailed, time.Minute, "oc_other", "p2p", "", "继续", "new_session"},
		{"same_title_different_chat", domain.SessionCompleted, time.Minute, "oc_other", "p2p", "", "hi", "new_session"},
		{"group", domain.SessionCompleted, time.Minute, "oc_previous", "group", "", "hi", "new_session"},
		{"other_topic", domain.SessionCompleted, time.Minute, "oc_previous", "p2p", "omt_2", "hi", "new_session"},
		{"expired_title_exact_match", domain.SessionCompleted, 25 * time.Hour, "oc_previous", "p2p", "", "hi", "new_session"},
		{"expired", domain.SessionCompleted, 25 * time.Hour, "oc_previous", "p2p", "", "你好", "new_session"},
		{"detached", domain.SessionDetachedExternal, time.Minute, "oc_previous", "p2p", "", "hi", "new_session"},
		{"uncertain", domain.SessionOutcomeUnknown, time.Minute, "oc_previous", "p2p", "", "hi", "new_session"},
		{"approval", domain.SessionWaitingApproval, time.Minute, "oc_previous", "p2p", "", "你好", "new_session"},
		{"status", domain.SessionCompleted, time.Minute, "oc_previous", "p2p", "", "当前进度", "status_reply"},
		{"new_topic", domain.SessionCompleted, time.Minute, "oc_previous", "p2p", "", "新任务：hi", "new_session"},
		{"separate_task", domain.SessionCompleted, time.Minute, "oc_previous", "p2p", "", "请把这个新项目的部署清单按环境分别列出来", "new_session"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, _ := setupFeishuLiveHub(t, newMockFeishuOpenAPI(t), false)
			defer h.StopFeishu(context.Background())
			prev, sess := seedWarmDM(t, h, tc.status, tc.age)
			for range 21 {
				if _, err := h.store.CreateThread(t.Context(), domain.Thread{ChatID: prev.ChatID, AgentID: prev.AgentID, PersonaID: prev.PersonaID, Title: "unrelated"}); err != nil {
					t.Fatal(err)
				}
			}
			res, err := h.IntakeSend(t.Context(), SendRequest{Channel: "feishu", Tier: "workhorse", Prompt: tc.prompt,
				feishuRoute: &OutboxPayload{ChatID: tc.chat, ChatType: tc.kind, FeishuThreadID: tc.topic}})
			if err != nil {
				t.Fatal(err)
			}
			if res.RouteAction != tc.action {
				t.Fatalf("got %s (%s), want %s", res.RouteAction, res.RouteReason, tc.action)
			}
			if tc.action == "append_warm" && (res.ThreadID != prev.ID || res.SessionID != sess.ID) {
				t.Fatal("lost thread or session identity")
			}
			if tc.action == "new_session" && (res.ThreadID == prev.ID || res.SessionID == sess.ID) {
				t.Fatal("cross-scope resume")
			}
		})
	}
}

func TestFeishuWarmNodeReconnect(t *testing.T) {
	h, _ := setupFeishuLiveHub(t, newMockFeishuOpenAPI(t), false)
	defer h.StopFeishu(context.Background())
	prev, sess := seedWarmDM(t, h, domain.SessionCompleted, 85*time.Minute)
	// Alphabetical dispatch would send this turn to the local node.
	other := domain.Node{ID: "nod_early", Name: "A-local", Status: domain.NodeOnline, Harnesses: []domain.NodeHarness{{Harness: domain.HarnessCodex, Status: "ready"}}}
	if err := h.store.UpsertNode(t.Context(), other); err != nil {
		t.Fatal(err)
	}
	h.nodes.mu.Lock()
	remote := h.nodes.conns[sess.NodeID]
	delete(h.nodes.conns, sess.NodeID)
	h.nodes.conns[other.ID] = remote
	h.nodes.mu.Unlock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		time.Sleep(150 * time.Millisecond)
		h.nodes.attachConn(sess.NodeID, remote)
	}()
	res, err := h.IntakeSend(t.Context(), SendRequest{Channel: "feishu", Tier: "workhorse", Prompt: "你好", feishuRoute: &OutboxPayload{ChatID: "oc_previous", ChatType: "p2p"}})
	<-done
	if err != nil {
		t.Fatal(err)
	}
	if res.NodeID != sess.NodeID || res.SessionID != sess.ID || res.ThreadID != prev.ID {
		t.Fatalf("lost original node/session: %+v", res)
	}
}

// A prior version could accidentally direct more than one audience to the
// same thread. Do not resurrect it just because it has a matching title.
func TestFeishuWarmRejectMixedDestinations(t *testing.T) {
	h := newTestHub(t)
	th, _ := seedWarmDM(t, h, domain.SessionCompleted, time.Minute)
	_, err := h.store.CreateOutbox(t.Context(), domain.OutboxEntry{
		Channel: "feishu", ChatID: th.ChatID, ThreadID: th.ID, IdempotencyKey: "feishu-reply-om_other",
		PayloadJSON: `{"chat_id":"oc_other","chat_type":"p2p","reply_to":"om_other"}`, Status: "sent",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, chat := range []string{"oc_previous", "oc_other"} {
		threads, err := h.store.ListFeishuThreads(t.Context(), chat, "p2p", "", "", 20)
		if err != nil || len(threads) != 0 {
			t.Fatalf("mixed history was routed: %d, %v", len(threads), err)
		}
	}
}
