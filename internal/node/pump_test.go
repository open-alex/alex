package node

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// heardFrom collects what comes out of a pump.
type heardFrom struct {
	mu  sync.Mutex
	out []protocol.AdapterEvent
	at  []time.Time
}

func (h *heardFrom) hear(ev protocol.AdapterEvent) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.out, h.at = append(h.out, ev), append(h.at, time.Now())
}

func (h *heardFrom) said() (out []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, ev := range h.out {
		out = append(out, ev.Kind+ev.Part+":"+ev.Text)
	}
	return out
}

func words(part, text string) protocol.AdapterEvent {
	return protocol.AdapterEvent{SessionID: "ses", Kind: "delta", Part: part, Text: text}
}

func TestTextIsGatheredWithoutChangingWhatWasTold(t *testing.T) {
	t.Parallel()
	var p pump
	var h heardFrom
	step := protocol.AdapterEvent{SessionID: "ses", Kind: "tool_started"}
	block, blocked := make(chan struct{}), make(chan struct{})
	p.put(words("1", "a"), func(ev protocol.AdapterEvent) { h.hear(ev); close(blocked); <-block })
	<-blocked // the first piece waits for nothing
	for _, ev := range []protocol.AdapterEvent{words("1", "b"), words("1", "c"), step, words("1", "d"), words("1", "e"), words("2", "f"), words("2", "g"), step, step} {
		p.put(ev, h.hear)
	}
	close(block)
	p.wait("ses", func() { h.hear(protocol.AdapterEvent{Kind: "own"}) })
	want := []string{"delta1:a", "delta1:bc", "tool_started:", "delta1:de", "delta2:fg", "tool_started:", "tool_started:", "own:"}
	if got := h.said(); !slices.Equal(got, want) {
		t.Fatalf("told %q, want %q", got, want)
	}
}

func TestTextWaitsNoLongerThanItMay(t *testing.T) {
	t.Parallel()
	var p pump
	var h heardFrom
	p.put(words("1", "a"), h.hear)
	for len(h.said()) == 0 {
		time.Sleep(time.Millisecond)
	}
	p.put(words("1", "b"), h.hear)
	p.put(words("1", "c"), h.hear)
	p.drain() // nothing else comes
	p.put(words("1", "d"), h.hear)
	for len(h.said()) == 2 {
		time.Sleep(time.Millisecond)
	}
	p.put(words("1", "e"), h.hear)
	began := time.Now()
	p.put(words("2", "f"), h.hear) // another paragraph takes along what is before it
	for len(h.said()) < 5 {
		time.Sleep(time.Millisecond)
	}
	if took := time.Since(began); took > textPause*9/10 {
		t.Fatalf("a new paragraph waited %s", took)
	}
	if want := []string{"delta1:a", "delta1:bc", "delta1:d", "delta1:e", "delta2:f"}; !slices.Equal(h.said(), want) {
		t.Fatalf("told %q, want %q", h.said(), want)
	}
	if waited := h.at[1].Sub(h.at[0]); waited < textPause*9/10 || waited > textPause*3 {
		t.Fatalf("the second piece waited %s", waited)
	}
}

// A line goes away when it is empty. What comes in at that very moment must neither get
// lost nor overtake anything.
func TestNothingIsLostWhenALineRunsDry(t *testing.T) {
	t.Parallel()
	var p pump
	var all sync.WaitGroup
	for c := range 8 {
		all.Go(func() {
			sid := domain.SessionID(fmt.Sprint(c))
			busy, next := false, 0 // no lock: one line, one goroutine at a time, or -race tells
			for i := range 3000 {
				p.put(protocol.AdapterEvent{SessionID: sid, Kind: "usage", InputTokens: int64(i)}, func(ev protocol.AdapterEvent) {
					if busy || ev.InputTokens != int64(next) {
						t.Errorf("%s told %d in place of %d, two at once: %v", sid, ev.InputTokens, next, busy)
					}
					busy = true
					next++
					busy = false
				})
				if rand.IntN(3) == 0 {
					time.Sleep(time.Duration(rand.IntN(20)) * time.Microsecond)
				}
				if i%500 == 0 {
					p.wait(sid, func() {})
				}
			}
			p.wait(sid, func() {
				if next != 3000 {
					t.Errorf("%s told %d of 3000", sid, next)
				}
			})
		})
	}
	all.Wait()
	p.drain()
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.lines) > 0 {
		t.Fatalf("%d lines are left", len(p.lines))
	}
}
