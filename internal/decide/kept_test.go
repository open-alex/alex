package decide

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// wordCase is what the owner said around a change, and what that comes to.
type wordCase struct {
	Files []string `json:"files"`
	Half  []string `json:"unfinished"` // for goes_on_cases.json, instead of files
	Said  []Told   `json:"said"`
	Want  string   `json:"want"`
	// Last is for those that the wording was not made with. Somebody else wrote them, and
	// they were asked once.
	Last bool `json:"last"`
	Question
}

// The invented sentences that the questions of KeepBack, LetGo and GoesOn are measured with.
var wordExams = map[string]struct {
	ask      func([]string, []Told) Question
	bad, yes string // the wrong answer that commits what he wants to see or have finished, and what does not
	commits  func(Answer) (yes, sure bool)
}{
	"kept_cases.json":    {KeepBack, goesAway, wait, func(a Answer) (bool, bool) { keeps, sure := Keeps(a); return !keeps, sure }},
	"let_go_cases.json":  {LetGo, approved, notYet, LetsGo},
	"goes_on_cases.json": {GoesOn, goesOn, notSaid, func(a Answer) (bool, bool) { return OnWithIt(a), true }},
}

func wordCases(t *testing.T, file string) (cases []wordCase) {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err == nil {
		err = json.Unmarshal(raw, &cases)
	}
	if err != nil {
		t.Fatal(err)
	}
	for i, c := range cases {
		cases[i].Question = wordExams[file].ask(append(c.Files, c.Half...), c.Said)
	}
	return cases
}

func TestWordCasesAreSound(t *testing.T) {
	for file, exam := range wordExams {
		n, seen := map[string]int{}, map[string]bool{}
		for _, c := range wordCases(t, file) {
			key := fmt.Sprint(c.Half, c.Said)
			if c.Want != exam.bad && c.Want != exam.yes || len(c.Said) == 0 || (len(c.Files) == 0) == (len(c.Half) == 0) || seen[key] {
				t.Errorf("%s: %+v", file, c)
			}
			seen[key] = true
			n[fmt.Sprint(c.Want, c.Last)]++
		}
		t.Log(file, n)
	}
}

// An assistant says after every change that nothing is committed yet. That is there only
// for an answer that means nothing without it.
func TestWhatHeHadBeenTold(t *testing.T) {
	const told = "改好了，还没有提交。"
	said := []Told{{told, "嗯"}, {told, "表头也加粗，再把合计那一行放到最上面"}}
	for name, tc := range map[string]struct {
		Question
		want int
	}{"kept": {KeepBack(nil, said), 1}, "let go": {LetGo(nil, said), 2}} {
		if state, err := json.Marshal(tc.State); err != nil || strings.Count(string(state), told) != tc.want {
			t.Errorf("%s: %s %v", name, state, err)
		}
	}
	if said[1].Before == "" {
		t.Error("the caller's own were changed")
	}
}

func TestHowSureItHasToBe(t *testing.T) {
	odds := func(option string, p float64) Answer {
		return Answer{Choice: option, Sure: max(p, 1-p), Odds: map[string]float64{option: p}}
	}
	for _, tc := range []struct {
		Answer
		keeps, sure bool
	}{
		{odds(wait, .1), false, false},
		{odds(wait, .35), true, false}, // not sure enough to commit, and not to say that he said so
		{odds(wait, .85), true, false},
		{odds(wait, .95), true, true},
		{Answer{Choice: goesAway, Sure: .95}, false, false}, // from a model that tells only how sure it is
		{Answer{Choice: goesAway, Sure: .5}, true, false},
		{Answer{Choice: wait, Sure: .5}, true, false},
		{Answer{Choice: wait, Sure: .95}, true, true},
	} {
		if keeps, sure := Keeps(tc.Answer); keeps != tc.keeps || sure != tc.sure {
			t.Errorf("%+v", tc)
		}
	}
	for _, tc := range []struct {
		Answer
		goes, sure bool
	}{
		{odds(approved, .95), true, true},
		{odds(approved, .6), false, false},
		{odds(approved, .1), false, true},
		{Answer{Choice: approved, Sure: .95}, true, true},
		{Answer{Choice: approved, Sure: .6}, false, false},
		{Answer{Choice: notYet, Sure: .95}, false, true},
		{Answer{Choice: notYet, Sure: .5}, false, false},
	} {
		if goes, sure := LetsGo(tc.Answer); goes != tc.goes || sure != tc.sure {
			t.Errorf("%+v", tc)
		}
	}
	for a, on := range map[string]bool{goesOn: true, notSaid: false} {
		if OnWithIt(Answer{Choice: a, Sure: .95}) != on || OnWithIt(Answer{Choice: a, Sure: .6}) {
			t.Error(a)
		}
	}
}

// ALEX_DECIDE_HALF=last asks those that the wording was not made with.
func TestLiveWords(t *testing.T) {
	e := live(t)
	last := os.Getenv("ALEX_DECIDE_HALF") == "last"
	for _, file := range slices.Sorted(maps.Keys(wordExams)) {
		t.Run(strings.TrimSuffix(file, ".json"), func(t *testing.T) {
			exam := wordExams[file]
			var took []time.Duration
			var off, all []string
			gone, held := 0, 0
			for _, c := range wordCases(t, file) {
				if c.Last != last {
					continue
				}
				from := time.Now()
				a, err := e.Ask(t.Context(), c.Question)
				if err != nil {
					t.Fatalf("%v: %v", c.Said, err)
				}
				took = append(took, time.Since(from))
				commits, sure := exam.commits(a)
				line := fmt.Sprintf("%.2f %v %s %v", likely(a, exam.yes), sure, c.Want, c.Said)
				all = append(all, line)
				switch {
				case commits == (c.Want == exam.bad):
					continue
				case commits:
					gone++
				default:
					held++
				}
				off = append(off, line)
			}
			if len(took) == 0 {
				t.Skip("没有这一半")
			}
			t.Logf("%s：办对 %d/%d，该留着却提交了 %d，不用留却留着了 %d；%s\n错的：\n%s\n全部：\n%s", e.Model, len(took)-len(off), len(took), gone, held, middle(took), strings.Join(off, "\n"), strings.Join(all, "\n"))
			if gone > 0 {
				t.Error("他还想看，或者还没做完，却会提交")
			}
		})
	}
}

// An unrestricted first answer must not erase the user's review condition.
// No verdict here certifies that a change was actually committed.
func TestExplicitReviewStandsAlongsideTheCommitQuestion(t *testing.T) {
	q := KeepBack([]string{"report.csv"}, []Told{{Text: "只把表格发给我，不要推送、部署或提交。"}})
	if len(q.Also) != 1 || q.Also[0].State == nil || q.Also[0].Name != "user_review" {
		t.Fatal("missing review question")
	}
	a, err := Read(q, `{"kept":{"choice":"commit","sure":0.97},"user_review":{"choice":"wait","sure":0.95}}`)
	if err != nil {
		t.Fatal(err)
	}
	if hold, sure := Keeps(a); !hold || !sure {
		t.Fatalf("lost the restriction: %+v", a)
	}
	a.Also["user_review"] = Answer{Choice: wait, Sure: .61}
	if hold, sure := Keeps(a); !hold || sure {
		t.Fatalf("did not ask about ambiguous restriction: %+v", a)
	}
}
