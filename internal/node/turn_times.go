package node

import (
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// turnMarks are the moments in which the parts of a turn were over, by the time the
// device took it on.
type turnMarks struct {
	from time.Time
	over map[string]time.Time
}

func (m turnMarks) mark(part string) {
	if m.over != nil {
		m.over[part] = time.Now()
	}
}

// hear takes what an executor sends. d.mu is held.
func (m turnMarks) hear(ev protocol.AdapterEvent) {
	switch ev.Kind {
	case "started":
		if _, again := m.over[protocol.TurnStart]; !again {
			m.mark(protocol.TurnStart)
		}
	case "delta", "message", "tool_started", "activity":
		if ev.ToolKind == protocol.ActivityNotice || ev.ErrorClass != "" { // Alex or the executor itself speaks
			return
		}
		if _, again := m.over[protocol.TurnFirst]; !again {
			m.mark(protocol.TurnFirst)
		}
		m.mark(protocol.TurnWork)
	}
}

// took leaves out a part if it is not known when it began or ended.
func (m turnMarks) took() protocol.TurnTimes {
	out, from := protocol.TurnTimes{}, m.from
	for _, part := range protocol.TurnParts {
		at := m.over[part]
		if !from.IsZero() && !at.Before(from) {
			out[part] = at.Sub(from).Milliseconds()
		}
		from = at
	}
	return out
}

func (d *Daemon) partOver(sid domain.SessionID, part string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.access[sid].marks.mark(part)
}
