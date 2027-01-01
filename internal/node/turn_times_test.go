package node

import (
	"maps"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// A part is there if it is known when it began and when it ended.
func TestPartsOfATurn(t *testing.T) {
	from := time.Now()
	after := func(ms int) time.Time { return from.Add(time.Duration(ms) * time.Millisecond) }
	for name, one := range map[string]struct {
		over map[string]time.Time
		want protocol.TurnTimes
	}{
		"all of it": {map[string]time.Time{protocol.TurnGit: after(700), protocol.TurnSetup: after(750), protocol.TurnStart: after(1750), protocol.TurnFirst: after(4000), protocol.TurnWork: after(9000), protocol.TurnGitAfter: after(9200)},
			protocol.TurnTimes{protocol.TurnGit: 700, protocol.TurnSetup: 50, protocol.TurnStart: 1000, protocol.TurnFirst: 2250, protocol.TurnWork: 5000, protocol.TurnGitAfter: 200}},
		"an executor that does not say when it is there": {map[string]time.Time{protocol.TurnGit: after(700), protocol.TurnSetup: after(750), protocol.TurnFirst: after(4000), protocol.TurnWork: after(9000), protocol.TurnGitAfter: after(9200)},
			protocol.TurnTimes{protocol.TurnGit: 700, protocol.TurnSetup: 50, protocol.TurnWork: 5000, protocol.TurnGitAfter: 200}},
		"it did not begin": {map[string]time.Time{protocol.TurnGitAfter: after(30)}, protocol.TurnTimes{}},
	} {
		if got := (turnMarks{from, one.over}).took(); !maps.Equal(got, one.want) {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestOnlyTheModelEndsTheWaitForIt(t *testing.T) {
	m := turnMarks{time.Now(), map[string]time.Time{}}
	m.hear(protocol.AdapterEvent{Kind: "started"})
	started := m.over[protocol.TurnStart]
	for _, ev := range []protocol.AdapterEvent{{Kind: "started"}, {Kind: "usage"}, {Kind: "activity", ToolKind: protocol.ActivityNotice}, {Kind: "activity", ErrorClass: domain.ErrQuotaExhaust}} {
		if m.hear(ev); len(m.over) != 1 || m.over[protocol.TurnStart] != started {
			t.Fatalf("%+v: %v", ev, m.over)
		}
	}
	m.hear(protocol.AdapterEvent{Kind: "delta", Text: "好"})
	first := m.over[protocol.TurnFirst]
	time.Sleep(time.Millisecond)
	m.hear(protocol.AdapterEvent{Kind: "tool_started"})
	if first.IsZero() || m.over[protocol.TurnFirst] != first || !m.over[protocol.TurnWork].After(first) {
		t.Fatalf("%v", m.over)
	}
	turnMarks{}.hear(protocol.AdapterEvent{Kind: "delta"}) // nobody knows of this turn
}
