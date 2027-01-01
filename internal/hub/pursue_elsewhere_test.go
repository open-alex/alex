package hub

import (
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// He has just set a goal, and the program cannot get at its model. The next one of the tier
// does what he said, and the goal goes on with it: that was no round that failed.
func TestAnotherProgramTakesOverWhatHeSaid(t *testing.T) {
	d := twoPrograms(t)
	tierHas(t, d.h, "workhorse", domain.ModelCandidate{Harness: domain.HarnessCC}, domain.ModelCandidate{Harness: domain.HarnessCodex})
	mid, cmd := d.assign("")
	d.mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrUnreachable, "message": "exit 1"}))
	other := d.next()
	if other.Harness == cmd.Harness || other.ThreadID != cmd.ThreadID {
		t.Fatalf("not taken over: %+v", other)
	}
	d.is(mid, goalUnderWay, 1)
	d.proves(other, 1)
	d.finish(other, "第一份对完了，还差一份。")
	round := d.next()
	d.isRound(round, cmd.ThreadID, "第 2 轮", "乙的结果")
	if round.Harness != other.Harness {
		t.Fatalf("goes back to the one that cannot: %+v", round)
	}
	r := d.is(mid, goalUnderWay, 2)
	if n := len(r.Rounds); n != 1 || r.Rounds[0].Broke || !r.Rounds[0].Progress {
		t.Fatalf("%+v", r.Rounds)
	}
}
