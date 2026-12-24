package adapter

import (
	"context"
	"strconv"
	"time"

	"github.com/open-alex/alex/internal/domain"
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

// retrying is a turn that goes on: the model did not answer and is asked again.
// None is when it is heard after that, though it may only think for now. status is
// what came instead, see httpStatus.
func retrying(id domain.SessionID, times int64, status int64) protocol.AdapterEvent {
	why := ""
	switch status {
	case 0:
		why = protocol.RetryLink
	case 429:
		why = protocol.RetryLimit
	}
	return protocol.AdapterEvent{SessionID: id, Kind: "activity", ToolKind: protocol.ActivityRetry, ToolCallID: why, Text: strconv.FormatInt(times, 10)}
}

// httpStatus is 0 where a program says that there was no answer at all, and -1
// where it does not say.
func httpStatus(told map[string]any, key string) int64 {
	if status, ok := told[key]; ok {
		return int64FromAny(status)
	}
	return -1
}

// thinks tells now and then that the model is at it. Thinking has no words to
// show, and for minutes nothing else may come.
type thinks struct{ told time.Time }

const thinksEvery = 5 * time.Second

func (t *thinks) note(id domain.SessionID, tell func(protocol.AdapterEvent)) {
	if time.Since(t.told) < thinksEvery {
		return
	}
	t.told = time.Now()
	tell(protocol.AdapterEvent{SessionID: id, Kind: "activity", ToolKind: protocol.ActivityThinking})
}

// numbering counts what an executor says in one turn. A new number begins a new
// paragraph, or two answers would read as one sentence.
type numbering struct {
	n   int
	id  string
	cut bool
}

// of is for programs that name what they say.
func (p *numbering) of(id string) string {
	if p.id != id {
		p.id, p.cut = id, true
	}
	return p.now()
}

func (p *numbering) now() string {
	if p.cut {
		p.n, p.cut = p.n+1, false
	}
	return strconv.Itoa(p.n)
}
