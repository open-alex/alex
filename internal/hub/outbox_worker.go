package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/store"
)

// OutboxPayload matches the JSON structure persisted in outbox.payload_json for Feishu replies.
type OutboxPayload struct {
	Inbound        bool   `json:"inbound,omitempty"` // taken in before the work; earlier versions wrote the row after it
	BotScope       string `json:"bot_scope,omitempty"`
	OwnerScope     string `json:"owner_scope,omitempty"`
	FeishuThreadID string `json:"feishu_thread_id,omitempty"`
	ChatID         string `json:"chat_id,omitempty"`
	ReplyTo        string `json:"reply_to,omitempty"`
	ChatType       string `json:"chat_type,omitempty"`
	Text           string `json:"text,omitempty"`

	Kept  *feishuKept       `json:"kept,omitempty"`  // the message itself, until something has come of it
	With  string            `json:"with,omitempty"`  // the message it was put together with, which gets the answer
	About []domain.ThreadID `json:"about,omitempty"` // the conversations a progress answer lists
	Card  string            `json:"card,omitempty"`  // the message with what Alex says about it by itself: a question, or how a stop goes
	Stops []feishu.Stop     `json:"stops,omitempty"` // what it stopped
	Shown feishu.Shown      `json:"shown,omitzero"`
	Woke  domain.MessageID  `json:"woke,omitempty"`  // what began the turn these words come from, if he was not waiting for them
	Files []string          `json:"files,omitempty"` // to send instead of words, and below which answer
	Below domain.OutboxID   `json:"below,omitempty"`

	MissingFiles *feishu.FileIssue `json:"missing_files,omitempty"`
	Parts        map[string]string `json:"parts,omitempty"`    // the files that came in other messages, and in which
	Recalled     string            `json:"recalled,omitempty"` // the message whose author took it back, and is asked whether to stop its work
	Outage       outage            `json:"outage,omitzero"`

	there []string // what an earlier try got to him of it, see landed
}

// outageLimit is how late an answer may still come once Feishu can be reached again.
const outageLimit = 24 * time.Hour

// outage is what has kept a row from Feishu: since when, and since when its words may
// be there all the same. That is kept with the row, as the next process goes on with it.
type outage struct {
	Since  time.Time `json:"since"`
	Unsure time.Time `json:"unsure"`
}

// after is the outage with one more try that began at a time. It is empty unless the try
// failed for want of Feishu.
func (o outage) after(began time.Time, err error) outage {
	if !feishu.Outage(err) {
		return outage{}
	}
	if o.Since.IsZero() {
		o.Since = began
	}
	if o.Unsure.IsZero() && feishu.MayHaveArrived(err) {
		o.Unsure = began
	}
	return o
}

// forgotten tells whether Feishu may take the words for new ones although it has them.
func (o outage) forgotten(now time.Time) bool {
	return !o.Unsure.IsZero() && now.Add(feishu.SendWait).Sub(o.Unsure) > feishu.KnownFor
}

// pause is the time until the next try: as long as it has lasted already, within bounds.
func (o outage) pause(now time.Time) time.Duration {
	return min(noticeMaxRetry, max(10*time.Second, now.Sub(o.Since)))
}

// landed finds in the chat what Feishu took without saying so: the messages of an answer,
// in order, each of them a reply to the one before. In a topic every message replies to
// the first one: if the bot said anything there since, it cannot be told what that was.
// See https://open.feishu.cn/document/server-docs/im-v1/message/intro
func landed(ctx context.Context, client feishu.RichClient, p OutboxPayload) (there []string, err error) {
	chat, ok := client.(interface {
		SaidSince(ctx context.Context, chat, topic string, since time.Time) ([]feishu.Message, error)
	})
	if !ok || p.ReplyTo == "" || len(p.Files) > 0 {
		return nil, errUnclear
	}
	said, err := chat.SaidSince(ctx, p.ChatID, p.FeishuThreadID, p.Outage.Unsure.Add(-2*time.Second)) // the clocks may differ a little
	last := cmp.Or(p.Shown.Message, p.ReplyTo)
	for _, m := range slices.Backward(said) {
		switch {
		case !strings.HasPrefix(m.SenderID, "cli_") || m.MessageID == p.Shown.Message:
		case p.FeishuThreadID != "":
			return nil, errUnclear
		case m.ParentID == last || m.ParentID == p.ReplyTo:
			there, last = append(there, m.MessageID), m.MessageID
		}
	}
	return there, err
}

var errUnclear = errors.New("it may be in Feishu already, and that cannot be told")

// address is where a row goes, without anything of what it says there. Whoever has
// something else to say in the same place begins with this.
func (p OutboxPayload) address() OutboxPayload {
	return OutboxPayload{BotScope: p.BotScope, OwnerScope: p.OwnerScope, FeishuThreadID: p.FeishuThreadID, ChatID: p.ChatID, ReplyTo: p.ReplyTo, ChatType: p.ChatType}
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

// OutboxWorker drains pending Feishu outbox rows via feishu.Client.ReplyMessage with
// exponential retry/backoff, idempotency-key deduplication, graceful ctx shutdown,
// and strict skipping of non-pending rows (including post-restore 'needs_review').
type OutboxWorker struct {
	botFn    func(context.Context, string) feishu.Client
	settle   func(context.Context, feishu.RichClient, domain.OutboxEntry, OutboxPayload) error // brings what the owner sees of a message to its end
	follow   func(context.Context, feishu.RichClient, domain.OutboxEntry, OutboxPayload)       // looks whether what was to stop has stopped
	below    func(context.Context, feishu.RichClient, domain.OutboxEntry, OutboxPayload) error // sends the files of an answer
	lost     func(context.Context, feishu.RichClient, domain.OutboxEntry, OutboxPayload)       // shows him that an answer does not come
	store    *store.Store
	senderFn func(ctx context.Context) feishu.Client
	cfg      OutboxWorkerConfig

	mu          sync.Mutex
	inFlight    map[domain.OutboxID]int // with what hurries was when it began
	hurries     int
	sentKeys    map[string]bool
	nextAttempt map[domain.OutboxID]time.Time
	lastError   string
	running     bool
	runCtx      context.Context
	cancel      context.CancelFunc
	done        chan struct{}
	aside       sync.WaitGroup // files on their way, which no answer waits for
}

// NewOutboxWorker constructs a new worker without starting any background goroutine.
func NewOutboxWorker(st *store.Store, senderFn func(ctx context.Context) feishu.Client, cfg OutboxWorkerConfig) *OutboxWorker {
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
		inFlight:    make(map[domain.OutboxID]int),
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

// Start launches the polling loop bound to ctx, in place of one that is on its
// way out already.
func (w *OutboxWorker) Start(ctx context.Context) {
	w.mu.Lock()
	for w.running {
		if w.runCtx.Err() == nil {
			w.mu.Unlock()
			return
		}
		done := w.done
		w.mu.Unlock()
		<-done
		w.mu.Lock()
	}
	subCtx, cancel := context.WithCancel(ctx)
	w.runCtx = subCtx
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
	defer w.aside.Wait()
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
	held := map[domain.ThreadID]bool{} // conversations whose earlier words have not got through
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
			w.giveUp(ctx, entry, &stats, fmt.Sprintf("invalid payload: %v", err))
			continue
		}
		client := client
		if payload.BotScope != "" {
			if w.botFn == nil {
				stats.Skipped++
				continue
			}
			client = w.botFn(ctx, payload.BotScope)
		}
		if client == nil {
			if payload.Outage.Since.IsZero() && payload.ChatType == "p2p" && (strings.TrimSpace(payload.Text) != "" || len(payload.Files) > 0) {
				_, _ = w.store.PatchOutbox(ctx, entry.ID, OutboxPayload{Outage: outage{Since: w.now()}})
			}
			stats.Skipped++
			continue
		}
		if strings.TrimSpace(payload.Text) == "" && len(payload.Files) == 0 {
			if rich, ok := client.(feishu.RichClient); ok && payload.Card != "" && (len(payload.Stops) > 0 || payload.Recalled != "") && w.follow != nil {
				w.follow(ctx, rich, entry, payload)
			}
			// Waiting for assistant reply text to be attached.
			stats.Skipped++
			continue
		}
		// An earlier version answered groups from here, see feishu.PostToGroup.
		if payload.ChatType != "p2p" {
			_, _ = w.store.UpdateOutboxStatus(ctx, entry.ID, "canceled", entry.RetryCount)
			stats.Skipped++
			w.setLastError(fmt.Sprintf("outbox %s is not known to be private", entry.ID))
			continue
		}
		if payload.ChatID == "" && payload.ReplyTo == "" {
			w.giveUp(ctx, entry, &stats, "missing chat_id and reply_to")
			continue
		}

		key := entry.IdempotencyKey
		if payload.Shown.Again > 0 && key != "" {
			key += fmt.Sprint(":", payload.Shown.Again)
		}
		entry.IdempotencyKey = key
		now := w.now()
		w.mu.Lock()
		if w.inFlight[entry.ID] > 0 {
			w.mu.Unlock()
			stats.Skipped++
			continue
		}
		if key != "" && w.sentKeys[key] {
			w.mu.Unlock()
			if updated, _ := w.store.UpdateOutboxStatus(ctx, entry.ID, "sent", entry.RetryCount); updated {
				stats.Sent++
			} else {
				stats.Skipped++
			}
			continue
		}
		words := len(payload.Files) == 0 && entry.ThreadID != "" // no answer waits for files
		if due := w.nextAttempt[entry.ID]; now.Before(due) || words && held[entry.ThreadID] {
			w.mu.Unlock()
			if words && !payload.Outage.Since.IsZero() {
				held[entry.ThreadID] = true
			}
			stats.Skipped++
			continue
		}
		if since := payload.Outage.Since; !since.IsZero() && now.Sub(since) > outageLimit {
			w.mu.Unlock()
			if rich, ok := client.(feishu.RichClient); ok && w.lost != nil {
				w.lost(ctx, rich, entry, payload)
			}
			w.giveUp(ctx, entry, &stats, fmt.Sprintf("Feishu could not be reached since %s", since))
			continue
		}
		w.hurries = max(w.hurries, 1)
		w.inFlight[entry.ID] = w.hurries
		w.mu.Unlock()

		var sendErr error
		richCli, ok := client.(feishu.RichClient)
		if ok && payload.Outage.forgotten(now) {
			payload.there, sendErr = landed(ctx, richCli, payload)
			if sendErr == nil && len(payload.there) == 0 {
				payload.Outage.Unsure = time.Time{}
			}
		}
		settles := ok && w.settle != nil && (payload.Shown.Visible() || payload.Woke != "")
		switch {
		case sendErr != nil:
			if w.lost != nil && !feishu.Outage(sendErr) && entry.RetryCount+1 >= w.cfg.MaxRetries {
				w.lost(ctx, richCli, entry, payload)
			}
		case ok && w.below != nil && len(payload.Files) > 0:
			w.aside.Go(func() {
				err := w.below(ctx, richCli, entry, payload)
				w.ended(ctx, entry, payload.Outage.after(now, err), true, err, &OutboxDrainStats{})
			})
			continue
		case settles:
			sendErr = w.settle(ctx, richCli, entry, payload)
		case ok:
			sendErr = richCli.ReplyRichText(ctx, feishu.ReplyTarget{ChatID: payload.ChatID, OriginMessageID: payload.ReplyTo, ChatType: payload.ChatType, There: payload.there}, payload.Text, key)
		default:
			sendErr = client.ReplyMessage(ctx, feishu.ReplyTarget{ChatID: payload.ChatID, OriginMessageID: payload.ReplyTo, ChatType: payload.ChatType}, payload.Text)
		}
		missed := payload.Outage.after(now, sendErr)
		if words && !missed.Since.IsZero() {
			held[entry.ThreadID] = true
		}
		w.ended(ctx, entry, missed, settles, sendErr, &stats)
		if sendErr != nil && ctx.Err() != nil {
			return stats, ctx.Err()
		}
	}
	return stats, nil
}

// giveUp is for a row that is not worth another try.
func (w *OutboxWorker) giveUp(ctx context.Context, entry domain.OutboxEntry, stats *OutboxDrainStats, why string) {
	_, _ = w.store.UpdateOutboxStatus(ctx, entry.ID, "failed", entry.RetryCount+1)
	stats.Failed++
	w.setLastError(fmt.Sprintf("outbox %s: %s", entry.ID, why))
}

// Hurry has what could not be sent try again now, as Feishu has just been reached. What
// is on its way may still fail on the old connection, and does not wait after that either.
func (w *OutboxWorker) Hurry() {
	w.mu.Lock()
	w.hurries++
	clear(w.nextAttempt)
	w.mu.Unlock()
}

// ended notes how it went with a row, and when to try again. What Feishu turned down is
// tried a few times. What did not get to it, see missed, goes on for as long as it may.
func (w *OutboxWorker) ended(ctx context.Context, entry domain.OutboxEntry, missed outage, settles bool, sendErr error, stats *OutboxDrainStats) {
	out := !missed.Since.IsZero()
	if out { // also if the Hub stops: the next one has to know that the words may be there
		_, _ = w.store.PatchOutbox(context.WithoutCancel(ctx), entry.ID, OutboxPayload{Outage: missed})
	}
	w.mu.Lock()
	hurried := w.inFlight[entry.ID] != w.hurries
	delete(w.inFlight, entry.ID)
	if sendErr != nil && ctx.Err() != nil {
		w.mu.Unlock()
		return
	}
	if sendErr == nil {
		if entry.IdempotencyKey != "" {
			w.sentKeys[entry.IdempotencyKey] = true
		}
		delete(w.nextAttempt, entry.ID)
		w.mu.Unlock()
		if updated, _ := w.store.UpdateOutboxStatus(ctx, entry.ID, "sent", entry.RetryCount); updated || settles {
			stats.Sent++
		} else {
			stats.Skipped++
		}
		return
	}

	nextRetry := entry.RetryCount + 1
	w.lastError = sendErr.Error()
	if out {
		if now := w.now(); !hurried {
			w.nextAttempt[entry.ID] = now.Add(missed.pause(now))
		}
		w.mu.Unlock()
		stats.Retried++
		return
	}
	if nextRetry >= w.cfg.MaxRetries {
		delete(w.nextAttempt, entry.ID)
		w.mu.Unlock()
		if updated, _ := w.store.UpdateOutboxStatus(ctx, entry.ID, "failed", nextRetry); updated {
			stats.Failed++
		} else {
			stats.Skipped++
		}
		return
	}
	w.nextAttempt[entry.ID] = w.now().Add(w.backoffDuration(nextRetry))
	w.mu.Unlock()
	if updated, _ := w.store.UpdateOutboxStatus(ctx, entry.ID, "pending", nextRetry); updated {
		stats.Retried++
	} else {
		stats.Skipped++
	}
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
	takeUpReplies(ctx, h)
	h.ensureOutboxWorker().Start(ctx)
	h.groups.resume(ctx, h)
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
		h.outboxWorker = NewOutboxWorker(h.store, func(ctx context.Context) feishu.Client {
			return h.getFeishuClient(ctx)
		}, OutboxWorkerConfig{
			Now: h.now,
		})
		h.outboxWorker.botFn = h.botClient
		h.outboxWorker.settle = func(ctx context.Context, client feishu.RichClient, row domain.OutboxEntry, p OutboxPayload) error {
			if p.Woke != "" {
				return sayWithFiles(ctx, h, client, row, p)
			}
			return h.feishuLive.settle(ctx, client, row, p)
		}
		h.outboxWorker.lost = func(ctx context.Context, client feishu.RichClient, row domain.OutboxEntry, p OutboxPayload) {
			if marks := h.feishuLive.reactions; p.Shown.Reaction != "" { // his message still says that Alex is at it
				marks.Keep(p.ReplyTo, row.ID, p.Shown.Reaction)
				marks.SetState(ctx, client, p.ReplyTo, feishu.ReactionFailed)
				marks.Forget(p.ReplyTo)
			}
		}
		h.outboxWorker.below = func(ctx context.Context, client feishu.RichClient, row domain.OutboxEntry, p OutboxPayload) error {
			return sendBelow(ctx, h, client, row, p)
		}
		h.outboxWorker.follow = func(ctx context.Context, client feishu.RichClient, row domain.OutboxEntry, p OutboxPayload) {
			followStop(ctx, h, client, row, p)
		}
	}
	return h.outboxWorker
}

// followUpInFeishu says something in the owner's private conversation that no
// message of his is waiting for, like what came of a condition. id keeps it from
// being said twice.
func followUpInFeishu(ctx context.Context, h *Hub, threadID domain.ThreadID, id, text string) {
	followUpWith(ctx, h, threadID, OutboxPayload{Text: text}, id)
}

func followUpWith(ctx context.Context, h *Hub, threadID domain.ThreadID, words OutboxPayload, id string) {
	th, err := h.store.GetThread(ctx, threadID)
	if err != nil || strings.TrimSpace(words.Text) == "" || !h.localProfileAllowed(ctx, th) {
		return
	}
	route, ok := privateRoute(ctx, h, threadID)
	if !ok {
		return
	}
	route.Text, route.Woke = words.Text, words.Woke
	payload, _ := json.Marshal(route)
	if _, err = h.store.CreateOutbox(ctx, domain.OutboxEntry{Channel: "feishu", ChatID: th.ChatID, ThreadID: th.ID, IdempotencyKey: "feishu-" + id, PayloadJSON: string(payload)}); err != nil && !errors.Is(err, store.ErrOutboxTaken) {
		feishu.Log("对话 %s 有后续，没能记下要发的话: %v", threadID, err)
	}
}

// privateRoute is where he hears of a conversation without having said anything: in his
// own chat with the bot, if its latest answer went there.
func privateRoute(ctx context.Context, h *Hub, tid domain.ThreadID) (OutboxPayload, bool) {
	route, ok := feishuRoute(ctx, h, tid)
	route.Inbound, route.Text, route.Shown = false, "", feishu.Shown{}
	return route, ok && route.ChatType == "p2p" && h.verifiedOwner(ctx, route.OwnerScope)
}
