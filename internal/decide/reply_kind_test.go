package decide

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestReviewOnlyAnAmbiguousProgressCard(t *testing.T) {
	for _, tc := range []struct {
		answer Answer
		review bool
	}{
		{Answer{Choice: Overall, Sure: .5}, false},
		{Answer{Choice: Overall, Sure: .674406}, true},
		{Answer{Choice: Overall, Sure: SureEnough}, false},
		{Answer{Choice: Overall, Sure: .38, Odds: map[string]float64{Overall: .38, Recap: .13}}, true},
		{Answer{Choice: Overall, Sure: .38, Odds: map[string]float64{Overall: .38, Chat: .25}}, false},
		{Answer{Choice: Recap, Sure: .63}, false},
		{Answer{Choice: Chat, Sure: .63}, false},
		{Answer{Choice: StopAll, Sure: .63}, false},
	} {
		if got := ReviewOverall(tc.answer, "现在有什么在做？"); got != tc.review {
			t.Errorf("%+v: got %t, want %t", tc.answer, got, tc.review)
		}
	}
	if !ReviewOverall(Answer{Choice: Overall, Sure: .994}, "这个会话树分不清谁在执行") ||
		ReviewOverall(Answer{Choice: New, Sure: .994}, "这个会话树分不清谁在执行") ||
		ReviewOverall(Answer{Choice: Overall, Sure: .994}, "总台现在有哪些任务在做？") {
		t.Fatal("only a status-card candidate about an interface defect needs this guard")
	}
	q := ReplyKind("同一条话")
	raw, err := json.Marshal(q.State)
	if err != nil || string(raw) != `{"new_message":"同一条话"}` || len(q.Also) != 0 || q.name() != "act" {
		t.Fatalf("review carried more than the sentence: %s (%v)", raw, err)
	}
	for _, tc := range []struct {
		raw, want string
	}{
		{`{"choice":"assessment","sure":0.7}`, Chat},
		{`{"choice":"overall","sure":0.94}`, Overall},
		{`{"choice":"recap","sure":0.86}`, Recap},
		{`{"choice":"assessment","sure":0.69}`, ""},
		{`{"choice":"none","sure":0.99}`, ""},
		{`{"choice":"say_T1","sure":0.99}`, ""},
		{`{"choice":"stop_all","sure":1}`, ""},
	} {
		a, err := Read(q, tc.raw)
		if err != nil && tc.want != "" || ReviewedReply(a) != tc.want {
			t.Errorf("review %q => %+v (%v), want %q", tc.raw, a, err, tc.want)
		}
	}
	if strings.Contains(Prompt(q), "conversations\":") {
		t.Fatal("the standalone prompt contains context from another conversation")
	}
}
