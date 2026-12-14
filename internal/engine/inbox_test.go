package engine_test

import (
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
)

func TestInboxProjectionFiltersWebNoiseKeepsMaskedChannelAndIdempotentRead(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, svc, _, scope := openTopologyTestEnv(t)
	t.Cleanup(svc.Close)

	now := time.Now().UTC()
	space := domain.SeedDefaultSpaceID
	mainTh, err := svc.EnsureMainThread(ctx, scope, space)
	if err != nil {
		t.Fatal(err)
	}
	// Ordinary Web chat turns must NOT pollute Inbox.
	if _, err := st.Threads().CreateTurn(ctx, scope, domain.Turn{
		ThreadID:      mainTh.ID,
		SourceChannel: "web",
		Origin:        "web",
		UserText:      "你还在跑吗？",
		Status:        domain.TurnStatusSucceeded,
		CreatedAt:     now,
		CompletedAt:   &now,
	}); err != nil {
		t.Fatal(err)
	}

	// Create a masked archived channel thread with an external message — must stay visible while unread/pending.
	maskedTh, err := svc.CreateThread(ctx, scope, engine.CreateThreadInput{
		SpaceID:       space,
		Title:         "飞书咨询",
		OriginMaskID:  "work-mask",
		SourceChannel: "feishu:work",
	})
	if err != nil {
		t.Fatal(err)
	}
	maskedTh.State = domain.ThreadStateArchived
	maskedTh.UpdatedAt = now
	if err := st.Threads().UpdateThread(ctx, scope, maskedTh); err != nil {
		t.Fatal(err)
	}
	extTurn, err := st.Threads().CreateTurn(ctx, scope, domain.Turn{
		ThreadID:        maskedTh.ID,
		SourceChannel:   "feishu:work",
		SourceActor:     "Alice",
		SourceActorID:   "ou_alice_123456",
		SourceMessageID: "om_msg_001",
		Origin:          "channel",
		UserText:        "请帮我确认下发布时间",
		Status:          domain.TurnStatusSucceeded,
		CreatedAt:       now.Add(time.Second),
		CompletedAt:     &now,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Open matter for filing + actionable verifying milestone + closed matter milestone (should be hidden).
	openMatter, err := svc.CreateMatter(ctx, scope, engine.CreateMatterInput{
		SpaceID: space,
		Title:   "跟进发布",
		Intent:  "确认发布计划",
	})
	if err != nil {
		t.Fatal(err)
	}
	closedMatter, err := svc.CreateMatter(ctx, scope, engine.CreateMatterInput{
		SpaceID: space,
		Title:   "已关闭事项",
		Intent:  "旧任务",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.MoveMatter(ctx, scope, closedMatter.ID, domain.MatterStateDone, "已完成"); err != nil {
		t.Fatal(err)
	}
	// Actionable milestone for open matter -> visible; milestone for closed matter -> excluded; done receipt -> excluded.
	if _, err := st.Threads().CreateTurn(ctx, scope, domain.Turn{
		ThreadID:        mainTh.ID,
		SourceChannel:   "engine",
		SourceActor:     "matter",
		SourceMessageID: "milestone:" + openMatter.ID + ":" + openMatter.ThreadID + ":verifying:1",
		Origin:          "system",
		AssistantText:   "派生事项 **跟进发布** 已进入「待确认」：请核对发布说明",
		Status:          domain.TurnStatusSucceeded,
		CreatedAt:       now.Add(2 * time.Second),
		CompletedAt:     &now,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Threads().CreateTurn(ctx, scope, domain.Turn{
		ThreadID:        mainTh.ID,
		SourceChannel:   "engine",
		SourceActor:     "matter",
		SourceMessageID: "milestone:" + closedMatter.ID + ":" + closedMatter.ThreadID + ":verifying:2",
		Origin:          "system",
		AssistantText:   "派生事项 **已关闭事项** 已进入「待确认」：历史回执",
		Status:          domain.TurnStatusSucceeded,
		CreatedAt:       now.Add(3 * time.Second),
		CompletedAt:     &now,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Threads().CreateTurn(ctx, scope, domain.Turn{
		ThreadID:        mainTh.ID,
		SourceChannel:   "engine",
		SourceActor:     "matter",
		SourceMessageID: "milestone:" + openMatter.ID + ":" + openMatter.ThreadID + ":done:3",
		Origin:          "system",
		AssistantText:   "派生事项 **跟进发布** 已进入「已完成」",
		Status:          domain.TurnStatusSucceeded,
		CreatedAt:       now.Add(4 * time.Second),
		CompletedAt:     &now,
	}); err != nil {
		t.Fatal(err)
	}

	page, err := svc.Inbox(ctx, scope, space, domain.InboxFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Messages) != 2 {
		t.Fatalf("expected 2 inbox messages (masked channel + open verifying milestone), got %d: %+v", len(page.Messages), page.Messages)
	}
	if page.Unread != 2 || page.Pending != 1 {
		t.Fatalf("unexpected counts unread=%d pending=%d", page.Unread, page.Pending)
	}

	var extItem domain.InboxMessage
	for _, m := range page.Messages {
		if m.ID == extTurn.ID {
			extItem = m
		}
	}
	if extItem.ID == "" || !extItem.Masked || extItem.Read || extItem.Version != 0 {
		t.Fatalf("unexpected masked channel item: %+v", extItem)
	}

	// Auto-marking read on open MUST NOT bump version or conflict with immediate filing using version 0.
	if err := svc.ClassifyInbox(ctx, scope, space, extTurn.ID, "read", "", 0); err != nil {
		t.Fatalf("mark read failed: %v", err)
	}
	if err := svc.ClassifyInbox(ctx, scope, space, extTurn.ID, "link", openMatter.ID, 0); err != nil {
		t.Fatalf("link after auto-read with version=0 must succeed without 409: %v", err)
	}

	// Single-matter scoped count must only count that matter's messages.
	scoped, err := svc.Inbox(ctx, scope, space, domain.InboxFilter{Matter: openMatter.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(scoped.Messages) != 2 || scoped.Unread != 1 || scoped.Pending != 0 {
		t.Fatalf("unexpected matter-scoped inbox: len=%d unread=%d pending=%d", len(scoped.Messages), scoped.Unread, scoped.Pending)
	}

	// Mark all remaining read.
	if err := svc.ClassifyInbox(ctx, scope, space, "", "read_all", "", 0); err != nil {
		t.Fatalf("read_all failed: %v", err)
	}
	afterAll, err := svc.Inbox(ctx, scope, space, domain.InboxFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if afterAll.Unread != 0 {
		t.Fatalf("expected 0 unread after read_all, got %d", afterAll.Unread)
	}
}

func TestInboundChannelMessageDeduplicatesInTx(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, svc, _, scope := openTopologyTestEnv(t)
	t.Cleanup(svc.Close)

	th, err := svc.CreateThread(ctx, scope, engine.CreateThreadInput{
		SpaceID:       domain.SeedDefaultSpaceID,
		Title:         "飞书私聊",
		SourceChannel: "feishu:personal",
	})
	if err != nil {
		t.Fatal(err)
	}
	first, err := svc.SendThreadTurn(ctx, scope, th.ID, engine.SendThreadTurnInput{
		Prompt:            "你好",
		HarnessInstanceID: "mock",
		ExplicitNodeID:    "node-a",
		SourceChannel:     "feishu:personal",
		SourceActor:       "Bob",
		SourceActorID:     "ou_bob_999999",
		SourceMessageID:   "om_dup_001",
		Origin:            "channel",
	})
	if err != nil || first.Turn == nil || first.Run == nil {
		t.Fatalf("first send failed: res=%+v err=%v", first, err)
	}
	// Redelivering the exact same (origin="channel", channel, message_id) while active must deduplicate to original turn.
	dup, err := svc.SendThreadTurn(ctx, scope, th.ID, engine.SendThreadTurnInput{
		Prompt:            "你好",
		HarnessInstanceID: "mock",
		ExplicitNodeID:    "node-a",
		SourceChannel:     "feishu:personal",
		SourceActor:       "Bob",
		SourceActorID:     "ou_bob_999999",
		SourceMessageID:   "om_dup_001",
		Origin:            "channel",
	})
	if err != nil {
		t.Fatalf("duplicate send returned err: %v", err)
	}
	if dup.Turn == nil || dup.Turn.ID != first.Turn.ID {
		t.Fatalf("expected duplicate to return original turn %s, got %+v", first.Turn.ID, dup)
	}
	runs, err := st.Runs().ListRunsByThread(ctx, scope, th.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 {
		t.Fatalf("expected exactly 1 run after redelivery, got %d", len(runs))
	}

	// P0 #1: event_rule uses an isolated dedup namespace so it never hijacks or collides with a channel message_id,
	// yet duplicate event_rule deliveries still deduplicate against each other.
	rule1, err := svc.SendThreadTurn(ctx, scope, th.ID, engine.SendThreadTurnInput{
		Prompt:            "[event_rule] follow-up",
		HarnessInstanceID: "mock",
		ExplicitNodeID:    "node-a",
		SourceChannel:     "feishu:personal",
		SourceActor:       "Bob",
		SourceActorID:     "ou_bob_999999",
		SourceMessageID:   "om_dup_001",
		Origin:            "event_rule",
	})
	if err != nil {
		t.Fatalf("event_rule send 1 err: %v", err)
	}
	if !rule1.Queued || rule1.InboxItem == nil {
		t.Fatalf("expected event_rule with same external message_id to NOT collide with channel turn, got %+v", rule1)
	}
	rule2, err := svc.SendThreadTurn(ctx, scope, th.ID, engine.SendThreadTurnInput{
		Prompt:            "[event_rule] follow-up",
		HarnessInstanceID: "mock",
		ExplicitNodeID:    "node-a",
		SourceChannel:     "feishu:personal",
		SourceActor:       "Bob",
		SourceActorID:     "ou_bob_999999",
		SourceMessageID:   "om_dup_001",
		Origin:            "event_rule",
	})
	if err != nil {
		t.Fatalf("event_rule send 2 err: %v", err)
	}
	if rule2.InboxItem != nil || rule2.Turn != nil || rule2.QueuedCount != 1 {
		t.Fatalf("expected duplicate event_rule delivery to be deduplicated without enqueuing a second item, got %+v", rule2)
	}
	queued, err := st.Threads().ListQueuedThreadInbox(ctx, scope, th.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(queued) != 1 {
		t.Fatalf("expected exactly 1 queued event_rule inbox item, got %d", len(queued))
	}
}
