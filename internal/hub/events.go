package hub

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

type SSEEvent struct {
	sent    time.Time
	Type    string `json:"type"`
	Payload any    `json:"payload,omitempty"`
}

// EventBus broadcasts Hub state transitions to connected Web ADE SSE subscribers.
type EventBus struct {
	revision atomic.Uint64 // compare a page read with the moment its stream subscribed
	mu       sync.RWMutex
	subs     map[chan SSEEvent]struct{}
	closed   bool
}

func NewEventBus() *EventBus {
	b := &EventBus{subs: make(map[chan SSEEvent]struct{})}
	b.revision.Store(uint64(time.Now().UnixMilli()))
	return b
}

func (b *EventBus) Subscribe() (chan SSEEvent, func()) {
	ch := make(chan SSEEvent, 64)
	b.mu.Lock()
	if b.closed {
		close(ch)
	} else {
		b.subs[ch] = struct{}{}
	}
	b.mu.Unlock()
	return ch, func() {
		b.mu.Lock()
		if _, ok := b.subs[ch]; ok {
			delete(b.subs, ch)
			close(ch)
		}
		b.mu.Unlock()
	}
}

// Close ends every open page's event stream, so stopping the Hub does not wait for them.
func (b *EventBus) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	for ch := range b.subs {
		delete(b.subs, ch)
		close(ch)
	}
}

func (b *EventBus) Publish(evType string, payload any) {
	if b == nil {
		return
	}
	b.revision.Add(1)
	ev := SSEEvent{Type: evType, Payload: payload, sent: time.Now()}
	b.mu.RLock()
	defer b.mu.RUnlock()
	for ch := range b.subs {
		select {
		case ch <- ev:
		default:
			// Drop slow client event rather than stalling Hub control plane.
		}
	}
}

func (b *EventBus) ServeSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	ch, unsub := b.Subscribe()
	defer unsub()

	_, _ = fmt.Fprintf(w, "event: ready\ndata: {\"status\":\"ok\",\"revision\":%d}\n\n", b.revision.Load())
	flusher.Flush()

	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			// A named event, not a comment: the page has to see it to notice a silently dead connection.
			_, _ = fmt.Fprintf(w, "event: ping\ndata: {}\n\n")
			flusher.Flush()
		case ev, open := <-ch:
			if !open {
				return
			}
			raw, err := json.Marshal(ev.Payload)
			if err != nil {
				raw = []byte("{}")
			}
			_, _ = fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", ev.sent.UnixMilli(), ev.Type, raw)
			flusher.Flush()
		}
	}
}
