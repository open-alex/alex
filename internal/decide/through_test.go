package decide

import (
	"fmt"
	"strings"
	"testing"
)

func TestSeenThroughCasesAreSound(t *testing.T) {
	n := map[string]int{}
	for _, c := range SeenThroughCases() {
		if len(c.Want) != 1 || c.Want[0] != through && c.Want[0] != once {
			t.Errorf("%s: %v is not offered", c.Say, c.Want)
			continue
		}
		n[c.Want[0]]++
	}
	if n[through] < 10 || n[once] < 20 {
		t.Fatal(n)
	}
}

func TestThroughOnlyWhenSure(t *testing.T) {
	for a, want := range map[string]Answer{
		"sure":   {Choice: through, Sure: SureEnough},
		"unsure": {Choice: through, Sure: SureEnough - .01},
		"once":   {Choice: once, Sure: 1},
		"none":   {},
	} {
		if got := Through(want); got != (a == "sure") {
			t.Errorf("%s: %v", a, got)
		}
	}
}

func TestLiveSeenThrough(t *testing.T) {
	e := live(t)
	var all []string
	for _, c := range SeenThroughCases() {
		a, err := e.Ask(t.Context(), c.Question)
		if err != nil {
			t.Fatalf("%s: %v", c.Say, err)
		}
		line := fmt.Sprintf("%s → %s %.2f", c.Say, a.Choice, a.Sure)
		if Through(a) != (c.Want[0] == through) {
			t.Errorf("%s，应为 %s", line, c.Want[0])
		}
		all = append(all, line)
	}
	t.Logf("%s\n%s", e.Model, strings.Join(all, "\n"))
}
