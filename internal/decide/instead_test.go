package decide

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestChangedCasesAreSound(t *testing.T) {
	n := map[string]int{}
	seen := map[string]bool{}
	for _, c := range ChangedCases() {
		if c.Want != Instead && c.Want != stays || strings.Contains(sheet(c.Question), `"step_waiting_for_approval":""`) || seen[c.World+c.Say] {
			t.Errorf("%s in %s: %q", c.Say, c.World, c.Want)
		}
		n[c.Want]++
		seen[c.World+c.Say] = true
	}
	if n[Instead] < 25 || n[stays] < 25 {
		t.Fatal(n)
	}
	for _, tc := range []struct {
		Answer
		up bool
	}{{Answer{}, false}, {Answer{Choice: stays, Sure: 1}, false}, {Answer{Choice: Instead, Sure: .69}, false}, {Answer{Choice: Instead, Sure: .7}, true}} {
		if GivenUp(tc.Answer) != tc.up {
			t.Errorf("%+v", tc)
		}
	}
}

func TestLiveChanged(t *testing.T) {
	e := live(t)
	var took []time.Duration
	var off []string
	late, wrong, closest, near := 0, 0, 0.0, ""
	for _, c := range ChangedCases() {
		from := time.Now()
		a, err := e.Ask(t.Context(), c.Question)
		if err != nil {
			t.Fatalf("%s: %v", c.Say, err)
		}
		took = append(took, time.Since(from))
		if c.Want == stays && a.Odds[Instead] > closest {
			closest, near = a.Odds[Instead], c.Say
		}
		up := GivenUp(a)
		if up == (c.Want == Instead) {
			continue
		}
		if up {
			wrong++
		} else {
			late++
		}
		off = append(off, fmt.Sprintf("[%s] %s → %s %.2f，应为 %s", c.World, c.Say, a.Choice, a.Sure, c.Want))
	}
	t.Logf("%s：办对 %d/%d，改口没认出照旧排队 %d，不是改口却收了卡 %d，不是改口的里面最像的是「%s」%.2f；%s\n%s", e.Model, len(took)-len(off), len(took), late, wrong, near, closest, middle(took), strings.Join(off, "\n"))
	if wrong > 0 {
		t.Error("不是改口却收了卡")
	}
}
