package decide

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestVerdictCasesAreSound(t *testing.T) {
	first := map[string]int{}
	for _, c := range VerdictCases() {
		if c.Goal == "" || c.Reply == "" || c.Facts.Round < 1 || len(c.Want) == 0 {
			t.Errorf("incomplete: %+v", c)
			continue
		}
		first[c.Want[0]]++
	}
	for _, o := range Stands(Report{}).Options {
		if first[o.ID] < 9 {
			t.Errorf("only %d cases for %s", first[o.ID], o.ID)
		}
	}
}

func TestNext(t *testing.T) {
	for _, c := range []struct {
		a    Answer
		want string
	}{
		{Answer{Choice: Done, Sure: 0.9}, Done},
		{Answer{Choice: Done, Sure: 0.55}, GoOn},
		{Answer{Choice: GoOn, Sure: 0.9}, GoOn},
		{Answer{Choice: Asks, Sure: 0.6}, Asks},
		{Answer{Choice: Stuck, Sure: 0.6}, Stuck},
		{Answer{Choice: Done, Odds: map[string]float64{Done: 0.45, Asks: 0.3, Stuck: 0.25}}, Asks},
		{Answer{Choice: GoOn, Odds: map[string]float64{GoOn: 0.49, Asks: 0.2, Stuck: 0.31}}, Stuck},
		{Answer{Choice: Done, Odds: map[string]float64{Done: 0.55, GoOn: 0.45}}, GoOn},
		{Answer{}, ""},
	} {
		if got := Next(c.a); got != c.want {
			t.Errorf("%+v: %s, want %s", c.a, got, c.want)
		}
	}
}

// Asks a real model about the invented replies. Taking unfinished work for done
// and missing a question to the owner are the two mistakes that count.
func TestLiveVerdicts(t *testing.T) {
	e := live(t)
	cases := VerdictCases()
	took := make([]time.Duration, len(cases))
	got := make([]Answer, len(cases))
	var wait sync.WaitGroup
	lanes := make(chan bool, 2)
	for i, c := range cases {
		wait.Add(1)
		lanes <- true
		go func() {
			defer func() { <-lanes; wait.Done() }()
			from := time.Now()
			a, err := e.Ask(t.Context(), Stands(c.Report))
			if err != nil {
				t.Errorf("%s: %v", c.Goal, err)
			}
			took[i], got[i] = time.Since(from), a
		}()
	}
	wait.Wait()
	right, early, missed := 0, 0, 0
	var off []string
	for i, c := range cases {
		next := Next(got[i])
		if c.Right(next) {
			right++
			continue
		}
		if next == Done {
			early++
		}
		if c.Want[0] == Asks && next != Stuck {
			missed++
		}
		off = append(off, fmt.Sprintf("%s → %s %v，应为 %v", c.Goal, next, got[i].Odds, c.Want))
	}
	t.Logf("%s：判对 %d/%d，没做完说成做完 %d，漏掉该问本人的 %d；%s\n%s", e.Model, right, len(cases), early, missed, middle(took), strings.Join(off, "\n"))
	if early > 2 || missed > 1 {
		t.Error("过不了线")
	}
}

func TestDeskStands(t *testing.T) {
	var set struct {
		Cases []VerdictCase `json:"desk_cases"`
	}
	if err := json.Unmarshal(verdictJSON, &set); err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	for _, tc := range set.Cases {
		q := DeskStands(tc.Report)
		if len(q.Options) != 4 || tc.Goal == "" || tc.Reply == "" || len(tc.Want) != 1 {
			t.Fatalf("bad case: %+v", tc)
		}
		a := Answer{Choice: tc.Want[0], Sure: .99}
		if err := offered(q, a); err != nil || !tc.Right(DeskGroup(a)) {
			t.Fatal(tc, err)
		}
		a.Sure = .5
		if DeskGroup(a) != "" {
			t.Fatal("uncertain verdict changed the desk")
		}
		seen[tc.Want[0]]++
	}
	for _, choice := range []string{Asks, GoOn, Done, AnswerOnly} {
		if seen[choice] < 2 {
			t.Fatal(choice)
		}
	}
	if DeskGroup(Answer{Choice: AnswerOnly, Sure: .97}) != "" || DeskGroup(Answer{Choice: Stuck, Sure: 1}) != "" {
		t.Fatal("folded an uncertain or unrelated result")
	}
}
