package hub

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/open-alex/alex/internal/protocol"
)

// An event that names a thread_id tells that this conversation changed. A page reads it again,
// and those it shows that refer to it. What changes others, too, names none: then all are read.
type SSEEvent struct {
	id      uint64 // when it was sent, in milliseconds. Of a change also its revision
	Type    string `json:"type"`
	Payload any    `json:"payload,omitempty"`
}

// passing is what a page can do without: the next piece has it ask for what it missed.
func (ev SSEEvent) passing() bool {
	return ev.Type == protocol.EventAssistantDelta || ev.Type == protocol.EventActivityNote
}

// As many events wait for a slow page. The last piece of an answer is worth less than the word
// that the turn is over, so pieces leave most of the room to the others.
const (
	waitForPage   = 1024
	piecesForPage = 256
)

// EventBus broadcasts Hub state transitions to connected Web ADE SSE subscribers.
type EventBus struct {
	// The time of the last change that pages are told of, later for each. Pieces of an answer do
	// not count. Settings, knowledge and more are saved without a word, so the same revision does
	// not mean that nothing changed: after a cut a page reads everything again.
	revision atomic.Uint64
	mu       sync.Mutex
	subs     map[chan SSEEvent]*atomic.Bool // whether it missed a change
	closed   bool
}

func NewEventBus() *EventBus {
	b := &EventBus{subs: make(map[chan SSEEvent]*atomic.Bool)}
	b.revision.Store(uint64(time.Now().UnixMilli()))
	return b
}

func (b *EventBus) Subscribe() (chan SSEEvent, func()) {
	ch, _, leave := b.subscribe()
	return ch, leave
}

func (b *EventBus) subscribe() (ch chan SSEEvent, missed *atomic.Bool, leave func()) {
	ch, missed = make(chan SSEEvent, waitForPage), new(atomic.Bool)
	b.mu.Lock()
	if b.closed {
		close(ch)
	} else {
		b.subs[ch] = missed
	}
	b.mu.Unlock()
	return ch, missed, func() {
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

// Publish never waits for a page. One that is too slow for the changes is told so, see ServeSSE.
func (b *EventBus) Publish(evType string, payload any) {
	if b == nil {
		return
	}
	ev := SSEEvent{Type: evType, Payload: payload}
	// Revisions reach each page in their order, or the last one it heard would not tell
	// that it has heard all before.
	b.mu.Lock()
	defer b.mu.Unlock()
	ev.id = uint64(time.Now().UnixMilli())
	if !ev.passing() {
		ev.id = max(ev.id, b.revision.Load()+1)
		b.revision.Store(ev.id)
	}
	for ch, missed := range b.subs {
		if ev.passing() && len(ch) >= piecesForPage {
			continue
		}
		select {
		case ch <- ev:
		default:
			if !ev.passing() {
				missed.Store(true)
			}
		}
	}
}

// stamped has every answer say how recent it is at least: the revision is taken before anything
// is read for it, so a change during the read counts as missed. It tells when Alex was last at
// work, which is for the owner's page only.
func (b *EventBus) stamped(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if directWeb(r) || isWebOwner(r) {
			w.Header().Set("X-Alex-Revision", strconv.FormatUint(b.revision.Load(), 10))
		}
		next.ServeHTTP(w, r)
	})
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

	ch, missed, leave := b.subscribe()
	defer leave()

	// From here on the page hears of every change. What it has read is to be as recent as this.
	ready := func() {
		_, _ = fmt.Fprintf(w, "event: ready\ndata: {\"status\":\"ok\",\"revision\":%d}\n\n", b.revision.Load())
		flusher.Flush()
	}
	ready()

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
			if missed.Swap(false) { // it has to read everything again, and needs nothing that still waits
				for len(ch) > 0 {
					<-ch
				}
				ready()
				continue
			}
			raw, err := json.Marshal(ev.Payload)
			if err != nil {
				raw = []byte("{}")
			}
			_, _ = fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", ev.id, ev.Type, raw)
			flusher.Flush()
		}
	}
}
