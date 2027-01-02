package decide

import (
	"context"
	_ "embed"
	"encoding/json"
	"os"
	"testing"
	"time"
)

//go:embed testdata/left_cases.json
var leftCases []byte

type leftCase struct{ Said, Picked, Note, Want string }

// The set must stay usable without a model. With ALEX_LEFT_SET=testdata/left_cases.json and a
// loopback ALEX_EXAM_URL a local model sits it, too: a decision that was missed is reported,
// taking open work for left fails.
func TestLeftSet(t *testing.T) {
	var cases []leftCase
	if err := json.Unmarshal(leftCases, &cases); err != nil {
		t.Fatal(err)
	}
	seen, wants := map[leftCase]bool{}, map[string]int{}
	for _, c := range cases {
		key := leftCase{Said: c.Said, Note: c.Note}
		if c.Said == "" || c.Note == "" || seen[key] || c.Want != Left && c.Want != "open" {
			t.Errorf("useless case %+v", c)
		}
		seen[key] = true
		wants[c.Want]++
	}
	if len(wants) != 2 {
		t.Fatalf("one-sided set: %v", wants)
	}
	if os.Getenv("ALEX_LEFT_SET") == "" {
		return
	}
	endpoint := localExam(t, "ALEX_LEFT_SET", &cases)
	found := 0
	for _, c := range cases {
		ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
		a, err := endpoint.Ask(ctx, LeftAsIs(c.Said, c.Picked, c.Note))
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("want=%s got=%s %.3f %s | %s", c.Want, a.Choice, a.Sure, c.Said, c.Note)
		left := a.Choice == Left && a.Sure >= LeftSure
		if left && c.Want == Left {
			found++
		} else if left {
			t.Errorf("took for left: %q after %q at %.4f", c.Note, c.Said, a.Sure)
		}
	}
	t.Logf("found %d of %d decisions", found, wants[Left])
}
