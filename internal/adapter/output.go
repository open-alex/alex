package adapter

import (
	"context"

	"github.com/open-alex/alex/internal/protocol"
)

// A burst of output must not evict a reply, approval, or terminal receipt.
// Apply back pressure until the journal consumer catches up. Closing the
// adapter releases a blocked producer without closing a multi-writer channel.
type eventStream struct {
	events chan protocol.AdapterEvent
	life   context.Context
	stop   context.CancelFunc
}

func newEventStream() *eventStream {
	life, stop := context.WithCancel(context.Background())
	return &eventStream{events: make(chan protocol.AdapterEvent, 256), life: life, stop: stop}
}
func (s *eventStream) Events() <-chan protocol.AdapterEvent { return s.events }
func (s *eventStream) emit(ev protocol.AdapterEvent) {
	select {
	case s.events <- ev:
	case <-s.life.Done():
	}
}
