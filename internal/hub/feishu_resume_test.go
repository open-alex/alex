package hub

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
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
	}, store.ByOwner)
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

// What is meant for a group begins nothing in the owner's own environment.
func TestFeishuGroupStartsNothingOfTheOwners(t *testing.T) {
	h, _ := setupFeishuLiveHub(t, newMockFeishuOpenAPI(t), false)
	defer h.StopFeishu(context.Background())
	seedWarmDM(t, h, domain.SessionCompleted, time.Minute)
	before := threadCount(t, h)
	for _, kind := range []string{"group", "topic_group", ""} {
		res, err := h.IntakeSend(t.Context(), SendRequest{Channel: "feishu", Tier: "workhorse", Prompt: "hi", feishuRoute: &OutboxPayload{ChatID: "oc_previous", ChatType: kind}})
		if !errors.Is(err, errOfAGroup) || res.SessionID != "" || threadCount(t, h) != before {
			t.Errorf("%s: %+v %v", kind, res, err)
		}
	}
}

// Without a classifier nobody guesses from the words. A private chat goes on
// with its latest conversation for a day, and everything else starts anew.
func TestFeishuWarmDMContinuity(t *testing.T) {
	const here = "oc_previous"
	for _, tc := range []struct {
		name              string
		status            domain.SessionStatus
		age               time.Duration
		chat, kind, topic string
		prompt, action    string
	}{
		{"after_85_minutes", domain.SessionCompleted, 85 * time.Minute, here, "p2p", "", "你好", "append_warm"},
		{"words_do_not_matter", domain.SessionCompleted, time.Minute, here, "p2p", "", "新任务：继续教育平台的招生简章请整理成一份正式摘要", "append_warm"},
		{"after_a_stop", domain.SessionInterrupted, time.Minute, here, "p2p", "", "那接下来呢？", "append_warm"},
		{"after_an_error", domain.SessionFailed, time.Minute, here, "p2p", "", "继续", "append_warm"},
		{"after_a_limit", domain.SessionPausedQuota, time.Minute, here, "p2p", "", "继续", "append_warm"},
		{"another_chat", domain.SessionCompleted, time.Minute, "oc_other", "p2p", "", "接着说，刚才网页给的新回执是什么？", "new_session"},
		{"error_in_another_chat", domain.SessionFailed, time.Minute, "oc_other", "p2p", "", "继续", "new_session"},
		{"same_title_another_chat", domain.SessionCompleted, time.Minute, "oc_other", "p2p", "", "hi", "new_session"},
		{"another_topic", domain.SessionCompleted, time.Minute, here, "p2p", "omt_2", "hi", "new_session"},
		{"expired_same_title", domain.SessionCompleted, 25 * time.Hour, here, "p2p", "", "hi", "new_session"},
		{"expired", domain.SessionCompleted, 25 * time.Hour, here, "p2p", "", "你好", "new_session"},
		{"detached", domain.SessionDetachedExternal, time.Minute, here, "p2p", "", "hi", "new_session"},
		{"uncertain", domain.SessionOutcomeUnknown, time.Minute, here, "p2p", "", "hi", "append_warm"},
		{"approval", domain.SessionWaitingApproval, time.Minute, here, "p2p", "", "你好", "append_warm"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, _ := setupFeishuLiveHub(t, newMockFeishuOpenAPI(t), false)
			defer h.StopFeishu(context.Background())
			prev, sess := seedWarmDM(t, h, tc.status, tc.age)
			for range 21 {
				if _, err := h.store.CreateThread(t.Context(), domain.Thread{ChatID: prev.ChatID, AgentID: prev.AgentID, PersonaID: prev.PersonaID, Title: "unrelated"}, store.ByOwner); err != nil {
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
			// Its program may still be alive, so the conversation goes on in a new session.
			waits := tc.status == domain.SessionOutcomeUnknown || tc.status == domain.SessionWaitingApproval
			if tc.action == "append_warm" && (res.ThreadID != prev.ID || (res.SessionID != sess.ID) != waits) {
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

// Asking for progress in between must not steal the next "继续" from the work.
func TestFeishuContinueSkipsQuestionsAlexAnswered(t *testing.T) {
	ctx := t.Context()
	h, _, cmds, _ := verifiedDMFixture(t)
	work := sayInFeishu(t, h, "", "统计支付服务的慢查询")
	first := nextDispatch(t, cmds)
	finishReply(t, h, first)
	sorted(t, h).knows(map[string][2]string{"现在在做什么": {decide.Overall}, "继续": {decide.Say, "统计支付服务的慢查询"}})
	asked := sayInFeishu(t, h, "", "现在在做什么")
	if asked.SessionID != "" || len(messagesIn(t, h, asked.ThreadID)) != 2 {
		t.Fatalf("not answered and kept: %+v", asked)
	}
	// The version before this one picks the conversation by these rows alone.
	// If the answer had one, "继续" would go wrong again after a rollback.
	rows, err := h.store.ListOutbox(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.ThreadID == asked.ThreadID {
			t.Fatal("the answer became a conversation to continue")
		}
	}
	again := func() {
		t.Helper()
		if res := sayInFeishu(t, h, "", "继续"); res.ThreadID != work.ThreadID || res.SessionID != work.SessionID {
			t.Fatalf("continued %s, want %s", res.ThreadID, work.ThreadID)
		}
		cmd := nextDispatch(t, cmds)
		if cmd.ResumeRef != "native-"+string(first.SessionID) {
			t.Fatalf("lost the CLI session: %q", cmd.ResumeRef)
		}
		finishReply(t, h, cmd)
	}
	again()

	// Nor may a conversation without a CLI session, even one Feishu knows.
	th, err := h.store.GetThread(ctx, asked.ThreadID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.store.Writer().ExecContext(ctx, "UPDATE threads SET status='completed',updated_at=? WHERE id=?", time.Now().UTC().Format(time.RFC3339Nano), th.ID); err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(OutboxPayload{ChatID: "oc_dm", ChatType: "p2p", OwnerScope: feishuOwnerBinding(h.GetFeishuConfig(ctx))})
	if _, err = h.store.CreateOutbox(ctx, domain.OutboxEntry{Channel: "feishu", ChatID: th.ChatID, ThreadID: th.ID, IdempotencyKey: "feishu-reply-om_bound", PayloadJSON: string(payload), Status: "sent"}); err != nil {
		t.Fatal(err)
	}
	if list, e := h.store.ListFeishuThreads(ctx, "oc_dm", "p2p", "", feishuOwnerBinding(h.GetFeishuConfig(ctx)), 5); e != nil || len(list) != 2 || list[0].ID != th.ID {
		t.Fatalf("fixture: %+v %v", list, e)
	}
	again()
}

// A refused card is sent again later, with the answer in it. A client without
// cards, such as lark-cli, sends the same text.
func TestFeishuProgressAnswerIsSentAgain(t *testing.T) {
	ctx := t.Context()
	mock := newMockFeishuOpenAPI(t)
	h, _ := setupFeishuLiveHub(t, mock, false)
	defer h.StopFeishu(context.Background())
	progressAsked(t, h, "现在在做什么")
	fail := func(code int) {
		mock.mu.Lock()
		defer mock.mu.Unlock()
		mock.replyErrByMsgID["om_ask"] = code
	}
	ask := func(id string) SendResult {
		t.Helper()
		res, err := h.HandleFeishuInbound(ctx, FeishuInboundEvent{MessageID: id, ChatID: "oc_dm", ChatType: "p2p", SenderID: "ou_owner", MsgType: "text", Text: "现在在做什么", ownerBinding: feishuOwnerBinding(h.GetFeishuConfig(ctx))})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	fail(230002)
	res := ask("om_ask")
	fail(0)
	if stats, err := h.DrainOutboxOnce(ctx); err != nil || stats.Sent != 1 {
		t.Fatalf("the answer was dropped: %+v %v", stats, err)
	}
	calls := mock.snapshotCalls()
	if last := calls[len(calls)-1]; !strings.Contains(last.Body, "没有在等你的") {
		t.Fatalf("sent something else: %s", last.Body)
	}
	// Feishu may deliver the same message twice.
	if again := ask("om_ask"); again.StatusText != "" || len(messagesIn(t, h, res.ThreadID)) != 2 {
		t.Fatalf("answered twice: %+v", again)
	}

	plain := &fakeFeishuSender{}
	h.SetFeishuClient(plain)
	ask("om_plain")
	if _, err := h.DrainOutboxOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if sent := plain.getCalls(); len(sent) != 1 || sent[0].ReplyTo != "om_plain" || !strings.Contains(sent[0].Text, "没有在等你的") {
		t.Fatalf("no answer without cards: %+v", sent)
	}
}
