package adapter

import (
	"sync"

	"github.com/open-alex/alex/internal/protocol"
)

// A burst of output must not evict a reply, approval, or terminal receipt.
// Apply back pressure until the journal consumer catches up. Closing the
// adapter releases a blocked producer without closing a multi-writer channel.
type eventStream struct {
	events chan protocol.AdapterEvent
	halt   chan struct{}
	once   sync.Once
}

func newEventStream() *eventStream {
	return &eventStream{events: make(chan protocol.AdapterEvent, 256), halt: make(chan struct{})}
}
func (s *eventStream) Events() <-chan protocol.AdapterEvent { return s.events }
func (s *eventStream) stop()                                { s.once.Do(func() { close(s.halt) }) }
func (s *eventStream) emit(ev protocol.AdapterEvent) {
	select {
	case s.events <- ev:
	case <-s.halt:
	}
}
