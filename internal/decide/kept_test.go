package decide

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func TestKeptCasesAreSound(t *testing.T) {
	n, seen := map[string]int{}, map[string]bool{}
	for _, c := range KeptCases() {
		key := fmt.Sprint(c.Said)
		if c.Want != wait && c.Want != goesAway || len(c.Said) == 0 || len(c.Files) == 0 || seen[key] {
			t.Errorf("%+v", c)
		}
		seen[key] = true
		n[fmt.Sprint(c.Want, c.Last)]++
	}
	for _, half := range []string{"waitfalse", "waittrue", "commitfalse", "committrue"} {
		if n[half] < 12 {
			t.Errorf("%d of %s", n[half], half)
		}
	}
	for _, tc := range []struct {
		Answer
		keeps bool
	}{
		{Answer{Choice: goesAway, Sure: .9, Odds: map[string]float64{wait: .1, goesAway: .9}}, false},
		{Answer{Choice: goesAway, Sure: .65, Odds: map[string]float64{wait: .35, goesAway: .65}}, true}, // not sure enough to commit
		{Answer{Choice: goesAway, Sure: .95}, false},                                                    // from a model that tells only how sure it is
		{Answer{Choice: goesAway, Sure: .5}, true},
		{Answer{Choice: wait, Sure: .5}, true},
		{Answer{Choice: wait, Sure: .1}, false},
	} {
		if Keeps(tc.Answer) != tc.keeps {
			t.Errorf("%+v", tc)
		}
	}
}

// ALEX_DECIDE_HALF=last asks the half that the wording was not made with.
func TestLiveKept(t *testing.T) {
	e := live(t)
	last := os.Getenv("ALEX_DECIDE_HALF") == "last"
	var took []time.Duration
	var off, all []string
	gone, held := 0, 0
	for _, c := range KeptCases() {
		if c.Last != last {
			continue
		}
		from := time.Now()
		a, err := e.Ask(t.Context(), c.Question)
		if err != nil {
			t.Fatalf("%v: %v", c.Said, err)
		}
		took = append(took, time.Since(from))
		line := fmt.Sprintf("%.2f %s %v", a.Odds[wait], c.Want, c.Said[len(c.Said)-1].Text)
		all = append(all, line)
		switch keeps := Keeps(a); {
		case keeps == (c.Want == wait):
			continue
		case keeps:
			held++
		default:
			gone++
		}
		off = append(off, line)
	}
	t.Logf("%s：办对 %d/%d，该留着却提交了 %d，不用留却留着了 %d；%s\n错的：\n%s\n全部：\n%s", e.Model, len(took)-len(off), len(took), gone, held, middle(took), strings.Join(off, "\n"), strings.Join(all, "\n"))
	if gone > 0 {
		t.Error("他说了先别提交，却会提交")
	}
}
