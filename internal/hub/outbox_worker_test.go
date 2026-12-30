package hub

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
)

type fakeReplyCall struct {
	ChatID  string
	ReplyTo string
	Text    string
}

type fakeFeishuSender struct {
	mu    sync.Mutex
	calls []fakeReplyCall
	errFn func(attempt int, call fakeReplyCall) error
}

func (f *fakeFeishuSender) GetMessage(_ context.Context, _ string) (feishu.Message, error) {
	return feishu.Message{}, nil
}

func (f *fakeFeishuSender) ListRecentMessages(_ context.Context, _ string, _ int) ([]feishu.Message, string, error) {
	return nil, "fake", nil
}

func (f *fakeFeishuSender) SearchMessages(_ context.Context, _ string, _ int) ([]feishu.Message, string, error) {
	return nil, "fake", nil
}

func (f *fakeFeishuSender) ReplyMessage(_ context.Context, to feishu.ReplyTarget, text string) error {
	if err := to.Private(); err != nil {
		return err
	}
	return f.sent(fakeReplyCall{ChatID: to.ChatID, ReplyTo: to.OriginMessageID, Text: text})
}

func (f *fakeFeishuSender) sent(call fakeReplyCall) error {
	f.mu.Lock()
	attempt := len(f.calls) + 1
	f.calls = append(f.calls, call)
	fn := f.errFn
	f.mu.Unlock()
	if fn != nil {
		return fn(attempt, call)
	}
	return nil
}

func (f *fakeFeishuSender) PostGroup(_ context.Context, at feishu.GroupPlace, text decide.Cleared, whom, _ string) (feishu.GroupPost, error) {
	return "", f.sent(fakeReplyCall{ChatID: at.Chat, ReplyTo: at.Under, Text: feishu.Called(whom) + text.In(at.Room())})
}

func (f *fakeFeishuSender) getCalls() []fakeReplyCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]fakeReplyCall, len(f.calls))
	copy(out, f.calls)
	return out
}

func TestOutboxWorkerDrainsPendingAndSkipsNeedsReview(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	fake := &fakeFeishuSender{}
	w := NewOutboxWorker(h.Store(), func(_ context.Context) feishu.Client { return fake }, OutboxWorkerConfig{
		BaseBackoff: 10 * time.Millisecond,
		MaxRetries:  3,
	})

	pending, err := h.Store().CreateOutbox(ctx, domain.OutboxEntry{
		Channel:        "feishu",
		ChatID:         "cht_1",
		ThreadID:       "thr_1",
		IdempotencyKey: "feishu-reply-ok",
		PayloadJSON:    `{"chat_id":"oc_1","chat_type":"p2p","reply_to":"om_1","text":"hello owner"}`,
		Status:         "pending",
	})
	if err != nil {
		t.Fatal(err)
	}
	// Post-restore row marked needs_review MUST NEVER be sent.
	needsReview, err := h.Store().CreateOutbox(ctx, domain.OutboxEntry{
		Channel:        "feishu",
		ChatID:         "cht_1",
		ThreadID:       "thr_1",
		IdempotencyKey: "feishu-reply-review",
		PayloadJSON:    `{"chat_id":"oc_1","chat_type":"p2p","reply_to":"om_2","text":"do not send"}`,
		Status:         "needs_review",
	})
	if err != nil {
		t.Fatal(err)
	}
	// Pending row awaiting assistant reply text should be skipped cleanly.
	awaiting, err := h.Store().CreateOutbox(ctx, domain.OutboxEntry{
		Channel:        "feishu",
		ChatID:         "cht_1",
		ThreadID:       "thr_2",
		IdempotencyKey: "feishu-reply-awaiting",
		PayloadJSON:    `{"chat_id":"oc_1","chat_type":"p2p","reply_to":"om_3"}`,
		Status:         "pending",
	})
	if err != nil {
		t.Fatal(err)
	}

	stats, err := w.DrainOnce(ctx)
	if err != nil {
		t.Fatalf("DrainOnce: %v", err)
	}
	if stats.Sent != 1 || stats.Skipped != 1 || stats.Failed != 0 || stats.Retried != 0 {
		t.Fatalf("unexpected stats: %+v", stats)
	}
	calls := fake.getCalls()
	if len(calls) != 1 || calls[0].ReplyTo != "om_1" || calls[0].Text != "hello owner" {
		t.Fatalf("unexpected calls: %+v", calls)
	}

	// Verify DB statuses.
	sentRows, _ := h.Store().ListOutbox(ctx, "sent")
	if len(sentRows) != 1 || sentRows[0].ID != pending.ID {
		t.Fatalf("expected pending row marked sent, got %+v", sentRows)
	}
	reviewRows, _ := h.Store().ListOutbox(ctx, "needs_review")
	if len(reviewRows) != 1 || reviewRows[0].ID != needsReview.ID {
		t.Fatalf("expected needs_review row untouched, got %+v", reviewRows)
	}
	pendingRows, _ := h.Store().ListOutbox(ctx, "pending")
	if len(pendingRows) != 1 || pendingRows[0].ID != awaiting.ID {
		t.Fatalf("expected awaiting row still pending, got %+v", pendingRows)
	}

	// Verify SQL-level guard refuses to mutate needs_review.
	if updated, err := h.Store().UpdateOutboxStatus(ctx, needsReview.ID, "sent", 0); err != nil || updated {
		t.Fatalf("expected UpdateOutboxStatus to refuse needs_review, updated=%v err=%v", updated, err)
	}
	if updated, err := h.Store().UpdateOutboxPayload(ctx, needsReview.ID, `{"text":"mutated"}`); err != nil || updated {
		t.Fatalf("expected UpdateOutboxPayload to refuse needs_review, updated=%v err=%v", updated, err)
	}
}

func TestOutboxWorkerRetryBackoffAndMaxRetries(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)

	fake := &fakeFeishuSender{
		errFn: func(attempt int, _ fakeReplyCall) error {
			if attempt < 3 {
				return errors.New("temporary 503")
			}
			return nil
		},
	}
	w := NewOutboxWorker(h.Store(), func(_ context.Context) feishu.Client { return fake }, OutboxWorkerConfig{
		BaseBackoff: 10 * time.Second,
		MaxBackoff:  60 * time.Second,
		MaxRetries:  3,
		Now:         func() time.Time { return now },
	})

	_, err := h.Store().CreateOutbox(ctx, domain.OutboxEntry{
		Channel:        "feishu",
		ChatID:         "cht_r",
		IdempotencyKey: "feishu-retry-1",
		PayloadJSON:    `{"chat_id":"oc_r","chat_type":"p2p","reply_to":"om_r","text":"retry me"}`,
		Status:         "pending",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Attempt 1 fails -> retry scheduled at +10s.
	s1, _ := w.DrainOnce(ctx)
	if s1.Retried != 1 || len(fake.getCalls()) != 1 {
		t.Fatalf("attempt 1 unexpected: stats=%+v calls=%d", s1, len(fake.getCalls()))
	}
	// Before backoff elapses -> skipped, no new call.
	now = now.Add(5 * time.Second)
	sSkip, _ := w.DrainOnce(ctx)
	if sSkip.Skipped != 1 || len(fake.getCalls()) != 1 {
		t.Fatalf("backoff skip failed: stats=%+v calls=%d", sSkip, len(fake.getCalls()))
	}
	// Advance past 10s -> attempt 2 fails, backoff doubles to 20s.
	now = now.Add(6 * time.Second)
	s2, _ := w.DrainOnce(ctx)
	if s2.Retried != 1 || len(fake.getCalls()) != 2 {
		t.Fatalf("attempt 2 unexpected: stats=%+v calls=%d", s2, len(fake.getCalls()))
	}
	// Advance only 10s -> still in 20s backoff.
	now = now.Add(10 * time.Second)
	sSkip2, _ := w.DrainOnce(ctx)
	if sSkip2.Skipped != 1 || len(fake.getCalls()) != 2 {
		t.Fatalf("second backoff skip failed: stats=%+v calls=%d", sSkip2, len(fake.getCalls()))
	}
	// Advance past 20s -> attempt 3 succeeds!
	now = now.Add(11 * time.Second)
	s3, _ := w.DrainOnce(ctx)
	if s3.Sent != 1 || len(fake.getCalls()) != 3 {
		t.Fatalf("attempt 3 unexpected: stats=%+v calls=%d", s3, len(fake.getCalls()))
	}

	// Exhaust max retries -> transitions to 'failed'.
	alwaysFail := &fakeFeishuSender{errFn: func(_ int, _ fakeReplyCall) error { return errors.New("perm 500") }}
	wFail := NewOutboxWorker(h.Store(), func(_ context.Context) feishu.Client { return alwaysFail }, OutboxWorkerConfig{
		BaseBackoff: time.Second,
		MaxRetries:  2,
		Now:         func() time.Time { return now },
	})
	_, _ = h.Store().CreateOutbox(ctx, domain.OutboxEntry{
		Channel:        "feishu",
		ChatID:         "cht_f",
		IdempotencyKey: "feishu-fail-1",
		PayloadJSON:    `{"chat_id":"oc_f","chat_type":"p2p","reply_to":"om_f","text":"fail me"}`,
		Status:         "pending",
	})
	_, _ = wFail.DrainOnce(ctx)
	now = now.Add(2 * time.Second)
	sf, _ := wFail.DrainOnce(ctx)
	if sf.Failed != 1 {
		t.Fatalf("expected failed=1 after max retries, got %+v", sf)
	}
	failedRows, _ := h.Store().ListOutbox(ctx, "failed")
	if len(failedRows) != 1 || failedRows[0].RetryCount != 2 {
		t.Fatalf("expected 1 failed row with retry_count=2, got %+v", failedRows)
	}
}

func TestOutboxWorkerIdempotencyAndGracefulShutdown(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	fake := &fakeFeishuSender{}
	w := NewOutboxWorker(h.Store(), func(_ context.Context) feishu.Client { return fake }, OutboxWorkerConfig{
		PollInterval: 15 * time.Millisecond,
	})

	_, _ = h.Store().CreateOutbox(ctx, domain.OutboxEntry{
		Channel:        "feishu",
		ChatID:         "cht_i",
		IdempotencyKey: "idem-dup-1",
		PayloadJSON:    `{"chat_id":"oc_i","chat_type":"p2p","reply_to":"om_i","text":"already sent"}`,
		Status:         "sent",
	})
	_, _ = h.Store().CreateOutbox(ctx, domain.OutboxEntry{
		Channel:        "feishu",
		ChatID:         "cht_i",
		IdempotencyKey: "idem-dup-1-alt",
		PayloadJSON:    `{"chat_id":"oc_i","chat_type":"p2p","reply_to":"om_i2","text":"fresh send"}`,
		Status:         "pending",
	})
	// Pre-seed idempotency key already known as sent inside worker memory.
	w.sentKeys["idem-dup-mem"] = true
	_, _ = h.Store().CreateOutbox(ctx, domain.OutboxEntry{
		Channel:        "feishu",
		ChatID:         "cht_i",
		IdempotencyKey: "idem-dup-mem",
		PayloadJSON:    `{"chat_id":"oc_i","chat_type":"p2p","reply_to":"om_i3","text":"should dedupe"}`,
		Status:         "pending",
	})

	runCtx, cancel := context.WithCancel(ctx)
	w.Start(runCtx)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		pend, _ := h.Store().ListOutbox(ctx, "pending")
		if len(pend) == 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	cancel()
	w.Stop()

	calls := fake.getCalls()
	if len(calls) != 1 || calls[0].ReplyTo != "om_i2" {
		t.Fatalf("expected exactly 1 call for om_i2 (deduped idem-dup-mem), got %+v", calls)
	}
}

// Started again while the one before is still busy with its last look.
func TestAWorkerOnItsWayOutIsReplaced(t *testing.T) {
	h := newTestHub(t)
	busy, over := make(chan struct{}), make(chan struct{})
	var looks atomic.Int32
	w := NewOutboxWorker(h.Store(), func(context.Context) feishu.Client {
		if looks.Add(1) == 1 {
			close(busy)
			<-over
		}
		return nil
	}, OutboxWorkerConfig{PollInterval: time.Millisecond})
	first, cancel := context.WithCancel(t.Context())
	w.Start(first)
	<-busy
	cancel()
	started := make(chan struct{})
	go func() { w.Start(t.Context()); close(started) }()
	time.Sleep(50 * time.Millisecond) // it has seen that the first is still there
	close(over)
	<-started
	waitForCondition(t, 5*time.Second, func() bool { return looks.Load() > 1 }, "somebody to look at what waits")
	w.Stop()
}

func TestAttachPendingFeishuReplyIgnoresNeedsReview(t *testing.T) {
	h, _, conn, cmds := feishuInbox(t)
	for _, tc := range []struct{ message, status, want string }{
		{"om_rev", "needs_review", ""},
		{"om_ok", "pending", "final assistant answer"},
	} {
		feishuSays(t, conn, tc.message, "oc_dm", "p2p", "ou_owner", "/new 整理一份报告")
		cmd := nextDispatch(t, cmds)
		h.feishuLive.Stop() // what has a live card is answered there
		row, err := h.store.OutboxByKey(t.Context(), "feishu-reply-"+tc.message)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.store.UpdateOutboxStatus(t.Context(), row.ID, tc.status, 0); err != nil {
			t.Fatal(err)
		}
		h.attachPendingFeishuReply(t.Context(), cmd.ThreadID, cmd.SessionID, cmd.CommandID, "final assistant answer")
		if row, err = h.store.OutboxByKey(t.Context(), "feishu-reply-"+tc.message); err != nil {
			t.Fatal(err)
		}
		var p OutboxPayload
		if err := json.Unmarshal([]byte(row.PayloadJSON), &p); err != nil || p.Text != tc.want || row.Status != tc.status {
			t.Fatalf("%s: %s %s %v", tc.message, row.Status, row.PayloadJSON, err)
		}
	}
}
