package node

import (
	"sync"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// textPause is how far apart the pieces of one text go out. An executor hands them over
// a word or two at a time, and each one that goes out by itself is a row in the journal
// here, one at the Hub, and a message to every page that is open.
const textPause = 100 * time.Millisecond

// pump passes on what the conversations of this device have to tell. Each has a line of
// its own, which keeps the order, so one that takes its time, as when a turn ends and its
// changes are looked at, holds up no other.
//
// A line has no limit. A full one could only hold up the executor, which all of its
// conversations share, or lose something. Text does not make it longer, see put.
type pump struct {
	mu    sync.Mutex
	lines map[domain.SessionID]*line
}

type line struct {
	waiting []item
	more    chan struct{} // has something when an item was added
	over    chan struct{} // closed once all of it is out
}

type item struct {
	ev protocol.AdapterEvent
	do func(protocol.AdapterEvent)
}

func (i item) continues(part string) bool { return i.ev.Kind == "delta" && i.ev.Part == part }

// put has do called with ev, after all that this conversation has told before. Text right
// behind other text of the same part that still waits becomes one with it.
func (p *pump) put(ev protocol.AdapterEvent, do func(protocol.AdapterEvent)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	l := p.lines[ev.SessionID]
	if l == nil {
		if p.lines == nil {
			p.lines = map[domain.SessionID]*line{}
		}
		l = &line{more: make(chan struct{}, 1), over: make(chan struct{})}
		p.lines[ev.SessionID] = l
		go p.run(ev.SessionID, l)
	}
	if n := len(l.waiting); n > 0 && ev.Kind == "delta" && l.waiting[n-1].continues(ev.Part) {
		l.waiting[n-1].ev.Text += ev.Text
		return
	}
	l.waiting = append(l.waiting, item{ev, do})
	select {
	case l.more <- struct{}{}:
	default:
	}
}

// wait has do called in its turn like put, and returns when that is done. What is called
// from a line cannot wait for that line.
func (p *pump) wait(sid domain.SessionID, do func()) {
	done := make(chan struct{})
	p.put(protocol.AdapterEvent{SessionID: sid}, func(protocol.AdapterEvent) { defer close(done); do() })
	<-done
}

// run ends when nothing is left. Whether anything is, and that the line is no longer
// there for put, is settled under one lock: nothing can come in between.
func (p *pump) run(sid domain.SessionID, l *line) {
	defer close(l.over)
	var part string     // of the text that went out last
	var until time.Time // more of it stays here until then, unless something is behind it
	for {
		p.mu.Lock()
		n, pause := len(l.waiting), time.Until(until)
		if pause > 0 && (n == 0 || n == 1 && l.waiting[0].continues(part)) {
			p.mu.Unlock()
			select {
			case <-l.more:
			case <-time.After(pause):
			}
			continue
		}
		if n == 0 {
			delete(p.lines, sid)
			p.mu.Unlock()
			return
		}
		next := l.waiting[0]
		l.waiting = l.waiting[1:]
		p.mu.Unlock()
		until = time.Time{}
		if next.ev.Kind == "delta" {
			part, until = next.ev.Part, time.Now().Add(textPause)
		}
		next.do(next.ev)
	}
}

// drain returns once every line is through.
func (p *pump) drain() {
	for {
		p.mu.Lock()
		var left *line
		for _, left = range p.lines {
			break
		}
		p.mu.Unlock()
		if left == nil {
			return
		}
		<-left.over
	}
}
