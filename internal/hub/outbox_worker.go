package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

// OutboxPayload matches the JSON structure persisted in outbox.payload_json for Feishu replies.
type OutboxPayload struct {
	Inbound        bool   `json:"inbound,omitempty"` // taken in before the work; earlier versions wrote the row after it
	BotScope       string `json:"bot_scope,omitempty"`
	OwnerScope     string `json:"owner_scope,omitempty"`
	FeishuThreadID string `json:"feishu_thread_id,omitempty"`
	ChatID         string `json:"chat_id"`
	ReplyTo        string `json:"reply_to"`
	ChatType       string `json:"chat_type,omitempty"`
	Text           string `json:"text"`
}

// OutboxWorkerConfig configures polling, retry count, and exponential backoff for OutboxWorker.
type OutboxWorkerConfig struct {
	PollInterval time.Duration
	BaseBackoff  time.Duration
	MaxBackoff   time.Duration
	MaxRetries   int
	Now          func() time.Time
}

// OutboxDrainStats summarizes one DrainOnce pass.
type OutboxDrainStats struct {
	Sent    int
	Retried int
	Failed  int
	Skipped int
}

// OutboxWorker drains pending Feishu outbox rows via FeishuClient.ReplyMessage with
// exponential retry/backoff, idempotency-key deduplication, graceful ctx shutdown,
// and strict skipping of non-pending rows (including post-restore 'needs_review').
type OutboxWorker struct {
	botFn    func(context.Context, string) FeishuClient
	store    *store.Store
	senderFn func(ctx context.Context) FeishuClient
	cfg      OutboxWorkerConfig

	mu          sync.Mutex
	inFlight    map[domain.OutboxID]bool
	sentKeys    map[string]bool
	nextAttempt map[domain.OutboxID]time.Time
	lastError   string
	running     bool
	cancel      context.CancelFunc
	done        chan struct{}
}

// NewOutboxWorker constructs a new worker without starting any background goroutine.
func NewOutboxWorker(st *store.Store, senderFn func(ctx context.Context) FeishuClient, cfg OutboxWorkerConfig) *OutboxWorker {
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = 500 * time.Millisecond
	}
	if cfg.BaseBackoff <= 0 {
		cfg.BaseBackoff = 500 * time.Millisecond
	}
	if cfg.MaxBackoff <= 0 {
		cfg.MaxBackoff = 30 * time.Second
	}
	if cfg.MaxRetries <= 0 {
		cfg.MaxRetries = 5
	}
	return &OutboxWorker{
		store:       st,
		senderFn:    senderFn,
		cfg:         cfg,
		inFlight:    make(map[domain.OutboxID]bool),
		sentKeys:    make(map[string]bool),
		nextAttempt: make(map[domain.OutboxID]time.Time),
	}
}

func (w *OutboxWorker) now() time.Time {
	if w.cfg.Now != nil {
		return w.cfg.Now().UTC()
	}
	return time.Now().UTC()
}

func (w *OutboxWorker) backoffDuration(retryCount int) time.Duration {
	if retryCount <= 1 {
		return w.cfg.BaseBackoff
	}
	d := w.cfg.BaseBackoff
	for i := 1; i < retryCount; i++ {
		d *= 2
		if d >= w.cfg.MaxBackoff {
			return w.cfg.MaxBackoff
		}
	}
	if d > w.cfg.MaxBackoff {
		return w.cfg.MaxBackoff
	}
	return d
}

// Start launches the polling loop bound to ctx (idempotent if already running).
func (w *OutboxWorker) Start(ctx context.Context) {
	w.mu.Lock()
	if w.running {
		w.mu.Unlock()
		return
	}
	subCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	w.cancel = cancel
	w.done = done
	w.running = true
	w.mu.Unlock()

	go func() {
		defer close(done)
		defer func() {
			w.mu.Lock()
			w.running = false
			w.cancel = nil
			w.mu.Unlock()
		}()
		w.Run(subCtx)
	}()
}

// Stop cancels the running worker loop and waits for graceful shutdown.
func (w *OutboxWorker) Stop() {
	w.mu.Lock()
	cancel := w.cancel
	done := w.done
	w.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

// Run blocks until ctx is cancelled, draining pending outbox entries periodically.
func (w *OutboxWorker) Run(ctx context.Context) {
	_, _ = w.DrainOnce(ctx)
	ticker := time.NewTicker(w.cfg.PollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_, _ = w.DrainOnce(ctx)
		}
	}
}

// DrainOnce attempts a single pass over status='pending' Feishu outbox entries.
// Rows with status 'needs_review' (or any status other than 'pending') are strictly skipped.
func (w *OutboxWorker) DrainOnce(ctx context.Context) (OutboxDrainStats, error) {
	var stats OutboxDrainStats
	if ctx.Err() != nil {
		return stats, ctx.Err()
	}
	entries, err := w.store.ListOutbox(ctx, "pending")
	if err != nil {
		return stats, err
	}
	client := w.senderFn(ctx)
	if client == nil {
		stats.Skipped = len(entries)
		return stats, nil
	}

	// Preload already-sent idempotency keys from DB so restarts remain idempotent.
	if sentRows, err := w.store.ListOutbox(ctx, "sent"); err == nil {
		w.mu.Lock()
		for _, sr := range sentRows {
			if sr.IdempotencyKey != "" {
				w.sentKeys[sr.IdempotencyKey] = true
			}
		}
		w.mu.Unlock()
	}

	for _, entry := range entries {
		if ctx.Err() != nil {
			return stats, ctx.Err()
		}
		// Hard post-restore safety gate: strictly skip anything not 'pending'.
		if entry.Status != "pending" || entry.Channel != "feishu" {
			stats.Skipped++
			continue
		}
		var payload OutboxPayload
		if err := json.Unmarshal([]byte(entry.PayloadJSON), &payload); err != nil {
			_, _ = w.store.UpdateOutboxStatus(ctx, entry.ID, "failed", entry.RetryCount+1)
			stats.Failed++
			w.setLastError(fmt.Sprintf("outbox %s invalid payload: %v", entry.ID, err))
			continue
		}
		client := client
		if payload.BotScope != "" {
			if w.botFn == nil {
				stats.Skipped++
				continue
			}
			client = w.botFn(ctx, payload.BotScope)
			if client == nil {
				stats.Skipped++
				continue
			}
		}
		if strings.TrimSpace(payload.Text) == "" {
			// Waiting for assistant reply text to be attached.
			stats.Skipped++
			continue
		}
		if payload.ChatID == "" && payload.ReplyTo == "" {
			_, _ = w.store.UpdateOutboxStatus(ctx, entry.ID, "failed", entry.RetryCount+1)
			stats.Failed++
			w.setLastError(fmt.Sprintf("outbox %s missing chat_id and reply_to", entry.ID))
			continue
		}

		now := w.now()
		w.mu.Lock()
		if w.inFlight[entry.ID] {
			w.mu.Unlock()
			stats.Skipped++
			continue
		}
		if entry.IdempotencyKey != "" && w.sentKeys[entry.IdempotencyKey] {
			w.mu.Unlock()
			if updated, _ := w.store.UpdateOutboxStatus(ctx, entry.ID, "sent", entry.RetryCount); updated {
				stats.Sent++
			} else {
				stats.Skipped++
			}
			continue
		}
		if due, ok := w.nextAttempt[entry.ID]; ok && now.Before(due) {
			w.mu.Unlock()
			stats.Skipped++
			continue
		}
		w.inFlight[entry.ID] = true
		w.mu.Unlock()

		var sendErr error
		if richCli, ok := client.(FeishuRichClient); ok && strings.TrimSpace(payload.ChatType) != "" {
			sendErr = richCli.ReplyRichText(ctx, payload.ChatID, payload.ReplyTo, payload.ChatType, payload.Text, entry.IdempotencyKey)
		} else {
			sendErr = client.ReplyMessage(ctx, payload.ChatID, payload.ReplyTo, payload.Text)
		}

		w.mu.Lock()
		delete(w.inFlight, entry.ID)
		if sendErr != nil && ctx.Err() != nil {
			w.mu.Unlock()
			return stats, ctx.Err()
		}
		if sendErr == nil {
			if entry.IdempotencyKey != "" {
				w.sentKeys[entry.IdempotencyKey] = true
			}
			delete(w.nextAttempt, entry.ID)
			w.mu.Unlock()
			if updated, _ := w.store.UpdateOutboxStatus(ctx, entry.ID, "sent", entry.RetryCount); updated {
				stats.Sent++
			} else {
				stats.Skipped++
			}
			continue
		}

		nextRetry := entry.RetryCount + 1
		w.lastError = sendErr.Error()
		if nextRetry >= w.cfg.MaxRetries {
			delete(w.nextAttempt, entry.ID)
			w.mu.Unlock()
			if updated, _ := w.store.UpdateOutboxStatus(ctx, entry.ID, "failed", nextRetry); updated {
				stats.Failed++
			} else {
				stats.Skipped++
			}
			continue
		}
		w.nextAttempt[entry.ID] = now.Add(w.backoffDuration(nextRetry))
		w.mu.Unlock()
		if updated, _ := w.store.UpdateOutboxStatus(ctx, entry.ID, "pending", nextRetry); updated {
			stats.Retried++
		} else {
			stats.Skipped++
		}
	}
	return stats, nil
}

func (w *OutboxWorker) setLastError(msg string) {
	w.mu.Lock()
	w.lastError = msg
	w.mu.Unlock()
}

// LastError returns the most recent delivery error recorded by the worker.
func (w *OutboxWorker) LastError() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.lastError
}

// StartOutboxWorker starts the Hub's Feishu outbox reply worker bound to ctx.
func (h *Hub) StartOutboxWorker(ctx context.Context) {
	answerCutOff(ctx, h)
	h.ensureOutboxWorker().Start(ctx)
}

// StopOutboxWorker gracefully stops the Hub's Feishu outbox reply worker.
func (h *Hub) StopOutboxWorker() {
	h.mu.Lock()
	w := h.outboxWorker
	h.mu.Unlock()
	if w != nil {
		w.Stop()
	}
}

// DrainOutboxOnce triggers a single synchronous drain pass over pending Feishu outbox rows.
func (h *Hub) DrainOutboxOnce(ctx context.Context) (OutboxDrainStats, error) {
	return h.ensureOutboxWorker().DrainOnce(ctx)
}

func (h *Hub) ensureOutboxWorker() *OutboxWorker {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.outboxWorker == nil {
		h.outboxWorker = NewOutboxWorker(h.store, func(ctx context.Context) FeishuClient {
			return h.getFeishuClient(ctx)
		}, OutboxWorkerConfig{
			Now: h.now,
		})
		h.outboxWorker.botFn = h.botClient
	}
	return h.outboxWorker
}

// attachPendingFeishuReply fills assistant reply text onto the oldest pending Feishu outbox
// entry for threadID that does not yet have text. Never modifies needs_review or sent rows.
func (h *Hub) attachPendingFeishuReply(ctx context.Context, threadID domain.ThreadID, text string) {
	text = strings.TrimSpace(text)
	if threadID == "" || text == "" {
		return
	}
	entries, err := h.store.ListOutbox(ctx, "pending")
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.Status != "pending" || entry.Channel != "feishu" || entry.ThreadID != threadID {
			continue
		}
		var payload OutboxPayload
		if err := json.Unmarshal([]byte(entry.PayloadJSON), &payload); err != nil {
			continue
		}
		if strings.TrimSpace(payload.Text) != "" {
			continue
		}
		payload.Text = text
		b, err := json.Marshal(payload)
		if err != nil {
			return
		}
		if updated, _ := h.store.UpdateOutboxPayload(ctx, entry.ID, string(b)); updated {
			return
		}
	}
}
