package decide

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestEvidenceCasesAreSound(t *testing.T) {
	n := map[bool]int{}
	for _, c := range EvidenceCases() {
		if c.Query == "" || len(c.Among) < 3 || c.Want != none && !slices.Contains(c.Among[1:], c.Want) || strings.Contains(sheet(c.Question), `"text": ""`) {
			t.Errorf("%s: %q in %v", c.Query, c.Want, c.Among)
		}
		n[c.Want == none]++
	}
	if n[false] < 12 || n[true] < 5 {
		t.Fatal(n)
	}
}

func TestAnswering(t *testing.T) {
	for name, tc := range map[string]struct {
		Answer
		want map[int]float64
	}{
		"nothing said":        {Answer{}, nil},
		"one, no odds told":   {Answer{Choice: "E2", Sure: .9}, map[int]float64{1: .9}},
		"unsure, no odds":     {Answer{Choice: "E2", Sure: .6}, nil},
		"two that both do":    {Answer{Choice: "E1", Sure: .5, Odds: map[string]float64{"E1": .5, "E3": .4, none: .1}}, map[int]float64{0: .5, 2: .4}},
		"most likely none":    {Answer{Choice: none, Sure: .6, Odds: map[string]float64{"E1": .4, none: .6}}, nil},
		"none before it does": {Answer{Choice: "E1", Sure: .5, Odds: map[string]float64{"E1": .5, none: .4, "E2": .1}}, nil},
	} {
		if got := Answering(tc.Answer); !maps.Equal(got, tc.want) {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestLiveEvidence(t *testing.T) {
	e := live(t)
	var took []time.Duration
	var off []string
	wrong := 0
	for _, c := range EvidenceCases() {
		from := time.Now()
		a, err := e.Ask(t.Context(), c.Question)
		if err != nil {
			t.Fatalf("%s: %v", c.Query, err)
		}
		took = append(took, time.Since(from))
		var got []string
		for i := range Answering(a) {
			got = append(got, c.Among[i])
		}
		if c.Want == none && len(got) == 0 || len(got) == 1 && got[0] == c.Want {
			continue
		}
		if len(got) > 0 && !slices.Contains(got, c.Want) {
			wrong++
		}
		off = append(off, fmt.Sprintf("%s → %v %.2f，应为 %s", c.Query, got, a.Sure, c.Want))
	}
	t.Logf("%s：选对 %d/%d，选错 %d，其余拿不准照旧按字面排；%s\n%s", e.Model, len(took)-len(off), len(took), wrong, middle(took), strings.Join(off, "\n"))
	if wrong*10 > len(took) {
		t.Error("选错的太多")
	}
}
