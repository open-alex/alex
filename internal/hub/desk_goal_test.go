package hub

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// goalAtDesk is a goal set at the desk, with two pieces of work handed out for it.
func goalAtDesk(t *testing.T) (r *deskRig, goal domain.MissionID, said string, work []domain.ThreadID) {
	t.Helper()
	r = newDeskRig(t, domain.HarnessCC)
	r.says("负责到底：两处毛病分头修好并上线", nil)
	cmd := r.turn(1)
	r.mac.works(cmd, "cli-desk")
	said = eventAbout(t, cmd, "负责到底")
	asks(t, r.h, cmd, map[string]any{"action": "goal", "goal": "两处毛病都修好上线", "milestones": []string{"第一处好了", "第二处好了"}})
	goal = mustThread(t, r.h, r.desk).MissionID
	work = []domain.ThreadID{r.starts(cmd, said, 1, "修第一处"), r.starts(cmd, said, 2, "修第二处")}
	r.settles(cmd, "todo", "两件都派出去了", said)
	r.ends(cmd, "派出去了。")
	waitForCondition(t, 5*time.Second, func() bool { return r.h.AtRest(t.Context(), r.desk) }, "the desk to rest")
	return r, goal, said, work
}

func (r *deskRig) pursues() {
	r.h.tickControls(r.Context())
	carryOn(r.Context(), r.h)
}

// A goal waits for what it handed out, and begins no round of its own meanwhile.
func TestAGoalAtTheDeskWaitsForWhatItHandedOut(t *testing.T) {
	r, goal, said, work := goalAtDesk(t)
	r.pursues()
	g := pursuitOf(t.Context(), r.h, goal)
	if g == nil || g.State != goalHeld || !strings.Contains(g.Reason, "2 件") {
		t.Fatalf("it does not wait: %+v", g)
	}
	r.quiet(1)
	r.ends(r.work(work[0], 1), "第一处修好了，已上线。")
	r.ends(r.work(work[1], 1), "第二处修好了，已上线。")
	// It hears of both in one turn, or of the second in the next if that took longer.
	for turn, left := 2, []string{"修第一处", "修第二处"}; len(left) > 0; turn++ {
		heard := r.turn(turn)
		r.pursues()
		if got := len(r.turns(r.desk)); got != turn {
			t.Fatalf("a round began beside the turn that hears of the work: %d", got)
		}
		r.mac.works(heard, "cli-desk")
		before := len(left)
		left = slices.DeleteFunc(left, func(n string) bool {
			if !strings.Contains(heard.LedgerBlock, "派出的任务做完了《"+n+"》") {
				return false
			}
			r.settles(heard, "done", "", eventAbout(t, heard, n))
			if _, refused := calls(t, r.h, heard, "alex_product", map[string]any{"result": map[string]any{"title": n, "summary": "好了"},
				"products": []map[string]any{{"kind": "finding", "title": n, "note": "线上打开核对过", "for": []int{map[string]int{"修第一处": 1, "修第二处": 2}[n]}}}}); refused != "" {
				t.Fatal(refused)
			}
			return true
		})
		if len(left) == before {
			t.Fatalf("turn %d hears of neither:\n%s", turn, heard.LedgerBlock)
		}
		r.ends(heard, "核对过了。")
	}
	waitForCondition(t, 10*time.Second, func() bool {
		r.pursues()
		g := pursuitOf(t.Context(), r.h, goal)
		return g != nil && (g.State == goalMet || g.checking() != nil)
	}, "the goal to be checked")
	if r.state(said) == store.DeskSettled && pursuitOf(t.Context(), r.h, goal).State != goalMet {
		t.Fatal("settled before it was reached")
	}
}

// Once the conversation has left the desk, it still hears how its work ended, and whoever
// sits there now does not do the same a second time.
func TestAGoalThatLeftTheDeskHearsOfItsWork(t *testing.T) {
	r, goal, _, work := goalAtDesk(t)
	first := r.desk
	r.pursues()
	r.says("另一件不相干的事：看看天气", nil)
	cmd := r.turn(2)
	r.mac.works(cmd, "cli-desk-2")
	out, why := r.uses(cmd, protocol.DeskPassTool, map[string]any{})
	if why != "" {
		t.Fatal(why)
	}
	r.ends(cmd, "转出去了。")
	now := readDesk(t.Context(), r.h).Thread
	if now == first {
		t.Fatalf("it still sits there: %v", out)
	}
	weather := r.work(now, 1)
	r.settles(weather, "done", "", eventAbout(t, weather, "看看天气"))
	r.ends(weather, "晴天。")
	r.ends(r.work(work[0], 1), "第一处修好了。")
	r.ends(r.work(work[1], 1), "第二处没修好。")
	waitForCondition(t, 20*time.Second, func() bool {
		tendDesk(t.Context(), r.h)
		r.pursues()
		return len(r.turns(first)) >= 3
	}, "the next round of the goal")
	round := r.turns(first)[2]
	for _, has := range []string{"两处毛病都修好上线", string(work[0]), string(work[1]), "alex_desk_task"} {
		if !strings.Contains(round.UserPrompt, has) {
			t.Fatalf("not told %q:\n%s", has, round.UserPrompt)
		}
	}
	told, err := r.h.store.DeskEvents(t.Context(), store.DeskOpen, store.DeskTodo, store.DeskSettled)
	for _, e := range told {
		if e.Kind != store.DeskSaid {
			t.Errorf("who sits there now hears of it too: %+v", e)
		}
	}
	if err != nil || len(told) == 0 {
		t.Fatalf("%v %v", told, err)
	}
	if g := pursuitOf(t.Context(), r.h, goal); g.Round != 2 {
		t.Fatalf("%+v", g)
	}
}
