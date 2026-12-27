package decide

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"
)

// A local endpoint and an independently supplied file are both required.
// Routine regression never opens any connection to a real model.
func localExam(t *testing.T, name string, cases any) Endpoint {
	t.Helper()
	path := os.Getenv(name)
	if path == "" {
		t.Skip("no local exam requested")
	}
	url, err := Clean(os.Getenv("ALEX_EXAM_URL"))
	if err != nil || Reach(url) != "here" {
		t.Fatal("a loopback endpoint is required")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, cases); err != nil {
		t.Fatal(err)
	}
	return Endpoint{URL: url, Model: os.Getenv("ALEX_EXAM_MODEL")}
}

func TestLiveTopicSet(t *testing.T) {
	var cases []TopicCase
	endpoint := localExam(t, "ALEX_TOPIC_SET", &cases)
	var score TopicScore
	for _, c := range cases {
		ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
		a, err := endpoint.Ask(ctx, SameMatter(c.Current, c.Candidates))
		cancel()
		if err != nil {
			t.Fatalf("%s: %v", c.ID, err)
		}
		score.Count(c, a)
		t.Logf("%s want=%s got=%s sure=%.5f", c.ID, c.Want, a.Choice, a.Sure)
	}
	t.Logf("topic: tested=%d correct=%d/%d wrong=%d pass=%t", score.Total, score.Right, score.Same, score.Wrong, score.Passed())
	if !score.Passed() {
		t.Fail()
	}
}
