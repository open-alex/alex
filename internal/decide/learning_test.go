package decide

import (
	"context"
	_ "embed"
	"encoding/json"
	"os"
	"testing"
	"time"
)

//go:embed testdata/learning_cases.json
var learningCases []byte

type learningCase struct {
	LearningText
	Want string
}

func TestLearningSet(t *testing.T) {
	var cases []learningCase
	if err := json.Unmarshal(learningCases, &cases); err != nil {
		t.Fatal(err)
	}
	var endpoint Endpoint
	live := os.Getenv("ALEX_LEARNING_SET") != ""
	if live {
		cases = nil
		endpoint = localExam(t, "ALEX_LEARNING_SET", &cases)
	}
	if len(cases) < 80 {
		t.Fatal("too few examples")
	}
	seen, counts := map[string]bool{}, map[string]int{}
	var wanted, adopted, negative, falsePos, reports, review, exact, calls int
	var tokens int64
	for i, c := range cases {
		if c.Excerpt == "" || seen[c.Excerpt] {
			t.Fatalf("empty or duplicate #%d", i+1)
		}
		seen[c.Excerpt] = true
		counts[c.Want]++
		switch c.Want {
		case "requirement", "correction", "decision":
			if c.Report {
				t.Fatal("report cannot speak for owner")
			}
		case "pitfall", "practice", "concept":
			if !c.Report {
				t.Fatal("expected a report")
			}
		case "skip":
		default:
			t.Fatalf("bad label #%d", i+1)
		}
		if !live {
			continue
		}
		a, err := Learn(c.LearningText, func(q Question) (Answer, error) {
			if len(q.Options) < 2 || len(q.Options) > 3 {
				t.Fatal("too many choices")
			}
			ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
			defer cancel()
			calls++
			answer, err := endpoint.Ask(ctx, q)
			tokens += answer.Input + answer.Output
			return answer, err
		})
		if err != nil {
			t.Fatalf("#%d: %v", i+1, err)
		}
		auto := c.Automatic(a)
		want := c.Want
		switch want {
		case "requirement", "correction":
			wanted++
			if auto && a.Choice == "requirement" {
				adopted++
			}
			want = "requirement"
		case "skip":
			negative++
			if a.Choice != "skip" {
				falsePos++
			}
		case "decision":
		default:
			reports++
			if a.Choice != "skip" {
				review++
			}
		}
		if a.Choice == want && (want == "skip" || c.Report || auto) {
			exact++
		} else {
			t.Logf("#%d want=%s got=%s sure=%.3f auto=%t", i+1, c.Want, a.Choice, a.Sure, auto)
		}
	}
	for _, kind := range []string{"requirement", "correction", "decision", "skip", "concept", "pitfall", "practice"} {
		if counts[kind] == 0 {
			t.Fatalf("missing %s", kind)
		}
	}
	if live {
		t.Logf("cases=%d exact=%d calls=%d tokens=%d adopted=%d/%d false_positive=%d/%d reports_reviewed=%d/%d", len(cases), exact, calls, tokens, adopted, wanted, falsePos, negative, review, reports)
		if adopted*100 < 80*wanted || falsePos*100 > 3*negative {
			t.Fail()
		}
	}
}
