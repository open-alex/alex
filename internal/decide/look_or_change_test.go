package decide

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestLookCasesAreSound(t *testing.T) {
	n := map[string]int{}
	for _, c := range LookCases() {
		if len(c.Want) != 1 || !slices.ContainsFunc(c.Options, func(o Option) bool { return o.ID == c.Want[0] }) {
			t.Errorf("%s: %v is not offered", c.Say, c.Want)
			continue
		}
		n[c.Want[0]]++
	}
	if n[look] < 13 || n[change] < 13 {
		t.Fatal(n)
	}
}

// A wish for a count of what runs is no question about what runs, however sure
// the model is that it is one. Without a sure answer the progress card stays.
func TestAWishForTheProductIsNoLookAtTheProgress(t *testing.T) {
	const say = "左边那两类对话旁边标个数吧，这样我一眼能看到几件在跑、几件等我点头"
	talks := []Talk{{ID: "T1", Title: "一", Running: true}, {ID: "T2", Title: "二"}}
	for name, tc := range map[string]struct {
		first, second Answer
		err           error
		want          string
		asked         int
	}{
		"a wish":            {Answer{Choice: Overall, Sure: .995}, Answer{Choice: change, Sure: .99}, nil, New, 2},
		"a wish, less sure": {Answer{Choice: Overall, Sure: .55}, Answer{Choice: change, Sure: SureEnough}, nil, New, 2},
		"a look":            {Answer{Choice: Overall, Sure: .995}, Answer{Choice: look, Sure: .99}, nil, Overall, 2},
		"cannot tell":       {Answer{Choice: Overall, Sure: .995}, Answer{Choice: change, Sure: .69}, nil, Overall, 2},
		"no answer":         {Answer{Choice: Overall, Sure: .995}, Answer{}, errors.New("down"), Overall, 2},
		"asks the owner":    {Answer{Choice: Overall, Sure: .4}, Answer{Choice: change, Sure: .99}, nil, Overall, 1},
		"something else":    {Answer{Choice: Recap, Sure: .99}, Answer{Choice: change, Sure: .99}, nil, Recap, 1},
	} {
		t.Run(name, func(t *testing.T) {
			asked := 0
			a, err := Ask(t.Context(), Route(talks, Just{}, say), func(_ context.Context, q Question) (Answer, error) {
				if asked++; asked == 1 {
					return tc.first, nil
				}
				if q.name() != "look_or_change" || !strings.Contains(sheet(q), say) || strings.Contains(sheet(q), "conversations") {
					t.Errorf("asked something else: %s", sheet(q))
				}
				return tc.second, tc.err
			})
			if err != nil || a.Choice != tc.want || asked != tc.asked || !Settled(a, false) && tc.asked == 2 {
				t.Fatalf("got %+v after %d questions (%v)", a, asked, err)
			}
		})
	}
}

func TestLiveLookOrChange(t *testing.T) {
	e := live(t)
	var took []time.Duration
	var off []string
	for _, c := range LookCases() {
		from := time.Now()
		a, err := e.Ask(t.Context(), c.Question)
		if err != nil {
			t.Fatalf("%s: %v", c.Say, err)
		}
		took = append(took, time.Since(from))
		if changes := a.Choice == change && a.Sure >= SureEnough; changes != (c.Want[0] == change) {
			off = append(off, fmt.Sprintf("%s → %s %.2f，应为 %v", c.Say, a.Choice, a.Sure, c.Want))
		}
	}
	t.Logf("%s：判对 %d/%d；%s", e.Model, len(took)-len(off), len(took), middle(took))
	if len(off) > 0 {
		t.Error(strings.Join(off, "\n"))
	}
}
