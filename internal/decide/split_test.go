package decide

import (
	"context"
	_ "embed"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

type splitCase struct {
	ID    string   `json:"id"`
	Text  string   `json:"text"`
	Parts []string `json:"parts"`
}

//go:embed split_cases.json
var splitSet []byte

func TestSplitBoundaries(t *testing.T) {
	var cases []splitCase
	if err := json.Unmarshal(splitSet, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		cuts := Boundaries(c.Text)
		if len(c.Parts) > 0 && (!slices.Contains(cuts, len(c.Parts[0])) || strings.Join(c.Parts, "") != c.Text) {
			t.Errorf("%s cannot be split exactly at %d", c.ID, len(c.Parts[0]))
		}
	}
	for _, s := range []string{"翻译“关闭；保存”", "替换 \x60a,b\x60", "代码如下，~~~a\nb~~~", strings.Repeat("字", 300) + ",新任务"} {
		if len(Boundaries(s)) != 0 {
			t.Fatalf("unsafe cuts in %s", s)
		}
	}
}

func TestLiveSplitSet(t *testing.T) {
	var cases []splitCase
	endpoint := localExam(t, "ALEX_SPLIT_SET", &cases)
	var same, right, wrong int
	for _, c := range cases {
		var a Answer
		cuts := Boundaries(c.Text)
		if len(cuts) > 0 {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			var err error
			a, err = endpoint.Ask(ctx, Divide(Route(nil, Just{}, c.Text), c.Text, cuts))
			cancel()
			if err != nil {
				t.Fatal(c.ID, err)
			}
		}
		parts := Parts(c.Text, cuts, a)
		if len(c.Parts) > 0 {
			same++
		}
		if len(parts) > 0 {
			if slices.Equal(c.Parts, parts) {
				right++
			} else {
				wrong++
			}
		}
		t.Logf("%s want=%d got=%s sure=%.5f", c.ID, len(c.Parts), a.Choice, a.Sure)
	}
	t.Logf("split: tested=%d correct=%d/%d wrong=%d", len(cases), right, same, wrong)
	if same == 0 || right*2 < same || wrong > 1 {
		t.Fail()
	}
}
