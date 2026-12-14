package plugin

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeRichChannel struct {
	fakeChannel
	rmu  sync.Mutex
	rich []RichMessage
}

func (c *fakeRichChannel) SendRichMessage(_ context.Context, _ ReplyTarget, msg RichMessage) (string, error) {
	c.rmu.Lock()
	defer c.rmu.Unlock()
	c.rich = append(c.rich, msg)
	return "om_rich_msg_1", nil
}

func TestRuntimeRichMilestoneAndMultiSegmentDedup(t *testing.T) {
	t.Parallel()
	hub := &fakeHub{}
	ch := &fakeRichChannel{}
	rt, err := NewRuntime(hub, ch, RuntimeConfig{
		InstanceKey:     "personal",
		OwnerExternalID: "ou_owner",
		HideProcess:     true,
		WebBaseURL:      "https://alex.example.com",
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Close() }()

	ctx := context.Background()
	if err := rt.HandleMessage(ctx, InboundMessage{
		Channel:    "mock-im",
		MessageID:  "om_in_rich",
		Target:     ReplyTarget{ChatID: "oc_p2p", ChatType: "p2p"},
		SenderID:   "ou_owner",
		SenderName: "Owner",
		Text:       "帮我看一下状态",
		OccurredAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("HandleMessage: %v", err)
	}

	// 1. Agent emits a standalone update segment during the active run.
	rt.handleSSEEvent(ctx, SSEEvent{
		Event: "thread.update",
		Data: map[string]any{
			"thread_id":  "th-main",
			"run_id":     "run-1",
			"title":      "初步核查结果",
			"markdown":   "4 台节点全部在线，无逾期定时器。",
			"link_url":   "https://alex.example.com/?t=th-main",
			"link_label": "查看详情",
		},
	})

	// 2. Terminal run event repeats the exact same text -> must be suppressed (no duplicate!).
	rt.handleSSEEvent(ctx, SSEEvent{
		Event: "run.event",
		Data: map[string]any{
			"run_id":         "run-1",
			"kind":           "terminal",
			"terminal":       true,
			"terminal_state": "succeeded",
			"text":           "4 台节点全部在线，无逾期定时器。",
		},
	})

	ch.rmu.Lock()
	if len(ch.rich) != 1 {
		t.Fatalf("expected exactly 1 rich message (duplicate terminal reply suppressed), got %d: %+v", len(ch.rich), ch.rich)
	}
	if ch.rich[0].Title != "初步核查结果" || len(ch.rich[0].FooterLinks) != 1 {
		t.Fatalf("unexpected thread.update rich message: %+v", ch.rich[0])
	}
	ch.rmu.Unlock()

	// 3. Milestone event must render via RichMessagePlugin (borderless post) and still record quote-reply ref.
	rt.handleSSEEvent(ctx, SSEEvent{
		Event: "matter.milestone",
		Data: map[string]any{
			"matter_id":        "m-2",
			"matter_thread_id": "th-child-2",
			"origin_thread_id": "th-main",
			"title":            "修复定时统计",
			"to_state":         "verifying",
			"text":             "派生事项 **修复定时统计** 已进入「待确认」：PR #2 CI 全绿。",
		},
	})

	ch.rmu.Lock()
	if len(ch.rich) != 2 {
		t.Fatalf("expected 2 rich messages after milestone, got %d", len(ch.rich))
	}
	ms := ch.rich[1]
	ch.rmu.Unlock()
	if ms.Title != "修复定时统计 · 待确认" {
		t.Fatalf("unexpected milestone title: %q", ms.Title)
	}
	if strings.HasPrefix(ms.Markdown, "派生事项") || !strings.Contains(ms.Markdown, "PR #2 CI 全绿") {
		t.Fatalf("expected boilerplate stripped from milestone markdown, got %q", ms.Markdown)
	}
	if len(ms.FooterLinks) != 1 || ms.FooterLinks[0].URL != "https://alex.example.com/?t=th-child-2" {
		t.Fatalf("unexpected milestone footer links: %+v", ms.FooterLinks)
	}

	hub.mu.Lock()
	defer hub.mu.Unlock()
	var mapped bool
	for _, ref := range hub.messageRefs {
		if ref.ExternalMessageID == "om_rich_msg_1" && ref.ThreadID == "th-child-2" {
			mapped = true
		}
	}
	if !mapped {
		t.Fatalf("expected rich milestone message ref mapped to th-child-2, got %+v", hub.messageRefs)
	}
}
