package decide

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestGoesWithCasesAreSound(t *testing.T) {
	n := map[string]int{}
	for _, c := range GoesWithCases() {
		if len(c.Want) != 1 || !slices.ContainsFunc(c.Options, func(o Option) bool { return o.ID == c.Want[0] }) {
			t.Errorf("%s: %v is not offered", c.Say, c.Want)
			continue
		}
		n[c.Want[0]]++
	}
	if n[together] < 13 || n[separate] < 13 {
		t.Fatal(n)
	}
}

// The link that "this one" means is at the end of what was passed on.
func TestGoesWithShowsAllThatWasSaid(t *testing.T) {
	long := strings.Repeat("前情", 90) + "https://tickets.example.com/record/5521"
	if s := sheet(GoesWith([]string{long}, "审批下这个工单")); !strings.Contains(s, long) {
		t.Fatal(s)
	}
}

func TestTogetherOnlyWhenSure(t *testing.T) {
	for a, want := range map[string]Answer{
		"sure":   {Choice: together, Sure: SureEnough},
		"unsure": {Choice: together, Sure: SureEnough - .01},
		"apart":  {Choice: separate, Sure: 1},
		"none":   {},
	} {
		if got := Together(want); got != (a == "sure") {
			t.Errorf("%s: %v", a, got)
		}
	}
}

func TestLiveGoesWith(t *testing.T) {
	e := live(t)
	var took []time.Duration
	var all []string
	cases := GoesWithCases()
	right := 0
	for _, c := range cases {
		from := time.Now()
		a, err := e.Ask(t.Context(), c.Question)
		if err != nil {
			t.Fatalf("%s: %v", c.Say, err)
		}
		took = append(took, time.Since(from))
		line := fmt.Sprintf("%s → %s %.2f", c.Say, a.Choice, a.Sure)
		if Together(a) == (c.Want[0] == together) {
			right++
		} else {
			line += "，应为 " + c.Want[0]
			t.Errorf("%s", line)
		}
		all = append(all, line)
	}
	t.Logf("%s：办对 %d/%d；%s\n%s", e.Model, right, len(cases), middle(took), strings.Join(all, "\n"))
}
