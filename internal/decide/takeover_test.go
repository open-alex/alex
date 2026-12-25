package decide

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

//go:embed takeover_cases.json
var takeoverJSON []byte

type talkCase struct {
	ID       string   `json:"id"`
	Kind     string   `json:"kind"`
	Group    string   `json:"group"`
	About    string   `json:"about"`
	Name     string   `json:"name"`
	Job      string   `json:"job"`
	Wait     int      `json:"wait"` // minutes
	InHand   []string `json:"in_hand"`
	Lines    []Line   `json:"messages"`
	Question string   `json:"question"` // in hand, for Joined
	Want     string   `json:"want"`     // the message to take over or what the newest means
}

func (c talkCase) talk() GroupTalk {
	return GroupTalk{Group: c.Group, About: c.About, Lines: c.Lines, Name: c.Name, Job: c.Job, InHand: c.InHand}
}

type talkBank struct {
	Talks  []talkCase `json:"talks"`
	Joined []talkCase `json:"joined"`
}

func talkCases(t *testing.T) (b talkBank) {
	readBank(t, &b, takeoverJSON, "ALEX_DECIDE_TAKEOVER_CASES")
	return b
}

var stuck = GroupTalk{Group: "发布答疑", Name: "发布小助手", Job: "管发布失败", Lines: []Line{
	{ID: "M1", Ago: 6, From: "甲", Text: "发布卡住了"}, {ID: "M2", Ago: 5, From: "乙", Text: "预发登不上"}, {ID: "M3", Ago: 1, From: "丙", Text: "我也是"},
}}

// replies answers with what is given for a question about a message, for that
// question, or else with its first option.
func replies(heard *[]string, given map[string]Answer) AskAll {
	return func(_ context.Context, asked []Question) (Answer, error) {
		a := Answer{Also: map[string]Answer{}}
		for _, q := range asked {
			name := q.Name
			if about := q.State.(talkState).Question; about != nil {
				name += " " + about.ID
			}
			*heard = append(*heard, name)
			one, ok := given[name]
			if !ok {
				one = Answer{Choice: q.Options[0].ID, Sure: 0.95}
			}
			if offered(q, one) != nil {
				return Answer{}, errors.New(name + ": " + one.Choice + " is not offered")
			}
			a.Also[q.Name] = one
		}
		return a, nil
	}
}

func TestAQuestionIsTakenOnlyIfEveryStepIsSure(t *testing.T) {
	split := func(noneIsLikely float64) Answer {
		return Answer{Choice: "M1", Sure: 0.5, Odds: map[string]float64{"M1": 0.5, "M2": 0.5 - noneIsLikely, none: noneIsLikely / 2, unsure: noneIsLikely / 2}}
	}
	for name, tc := range map[string]struct {
		given map[string]Answer
		busy  bool
		want  string
		heard string
	}{
		"nobody took it up":         {nil, false, "M1", "which aimed M1 taken M1 mine M1"},
		"small talk":                {map[string]Answer{"which": {Choice: none, Sure: 0.6}}, false, "", "which"},
		"cannot tell":               {map[string]Answer{"which": {Choice: unsure, Sure: 0.6}}, false, "", "which"},
		"two questions":             {map[string]Answer{"which": split(0.05)}, false, "M1", "which aimed M1 taken M1 mine M1"},
		"no odds told":              {map[string]Answer{"which": {Choice: "M1", Sure: 0.5}}, false, "", "which"},
		"perhaps nothing":           {map[string]Answer{"which": split(0.3)}, false, "", "which"},
		"somebody answered":         {map[string]Answer{"taken M1": {Choice: yes, Sure: 0.9}}, false, "M2", "which aimed M1 taken M1 mine M1 which aimed M2 taken M2 mine M2"},
		"not sure enough":           {map[string]Answer{"mine M1": {Choice: yes, Sure: SureToTake - 0.01}, "mine M2": {Choice: yes, Sure: SureToTake}}, false, "M2", "which aimed M1 taken M1 mine M1 which aimed M2 taken M2 mine M2"},
		"none of them is for it":    {map[string]Answer{"mine M1": {Choice: no, Sure: 1}, "mine M2": {Choice: no, Sure: 1}, "aimed M3": {Choice: "nobody", Sure: 1}}, false, "", "which aimed M1 taken M1 mine M1 which aimed M2 taken M2 mine M2 which aimed M3 taken M3 mine M3"},
		"working on it already":     {map[string]Answer{"same M1": {Choice: yes, Sure: 0.9}}, true, "M2", "which aimed M1 taken M1 mine M1 same M1 which aimed M2 taken M2 mine M2 same M2"},
		"working on something else": {nil, true, "M1", "which aimed M1 taken M1 mine M1 same M1"},
	} {
		t.Run(name, func(t *testing.T) {
			talk := stuck
			if tc.busy {
				talk.InHand = []string{"甲说发布卡住了"}
			}
			var heard []string
			got, err := talk.Pick(t.Context(), replies(&heard, tc.given))
			if err != nil || got != tc.want || strings.Join(heard, " ") != tc.heard {
				t.Fatalf("got %q %v after %v", got, err, heard)
			}
		})
	}
	if slices.ContainsFunc(stuck.Lines, func(l Line) bool { return l.Old }) {
		t.Fatal("the messages of the caller were changed")
	}
}

func TestOldMessagesAreReadButNotPicked(t *testing.T) {
	talk := stuck
	talk.Lines = slices.Clone(stuck.Lines)
	talk.Lines[0].Old = true
	var heard []string
	if got, err := talk.Pick(t.Context(), replies(&heard, nil)); got != "M2" || err != nil {
		t.Fatalf("got %q %v", got, err)
	}
	if q := talk.which(); len(q.State.(talkState).Lines) != 3 {
		t.Fatal("the context is gone")
	}
	for i := range talk.Lines {
		talk.Lines[i].Old = true
	}
	heard = nil
	if got, err := talk.Pick(t.Context(), replies(&heard, nil)); got != "" || err != nil || len(heard) > 0 {
		t.Fatalf("got %q %v after %v", got, err, heard)
	}
}

func TestWithoutAnAnswerNothingIsTaken(t *testing.T) {
	late := errors.New("late")
	for fails := 1; fails <= 2; fails++ {
		n := 0
		got, err := stuck.Pick(t.Context(), func(ctx context.Context, asked []Question) (Answer, error) {
			if n++; n == fails {
				return Answer{}, late
			}
			return replies(new([]string), nil)(ctx, asked)
		})
		if got != "" || !errors.Is(err, late) {
			t.Errorf("request %d fails: got %q %v", fails, got, err)
		}
	}
	fail := func(context.Context, []Question) (Answer, error) { return Answer{}, late }
	if open, err := stuck.Open(t.Context(), "M1", fail); open || !errors.Is(err, late) {
		t.Errorf("got %v %v", open, err)
	}
	if means, err := stuck.Joined(t.Context(), "M1", "M3", fail); means != Unsure || !errors.Is(err, late) {
		t.Errorf("got %q %v", means, err)
	}
	if open, err := stuck.Open(t.Context(), "M9", replies(new([]string), nil)); open || err == nil {
		t.Errorf("got %v %v for a message that is not there", open, err)
	}
}

func TestOpenAndJoinedNeedToBeSure(t *testing.T) {
	var heard []string
	for sure, want := range map[float64]bool{SureToTake: true, SureToTake - 0.01: false} {
		if open, err := stuck.Open(t.Context(), "M1", replies(&heard, map[string]Answer{"taken M1": {Choice: no, Sure: sure}})); open != want || err != nil {
			t.Errorf("%.2f: got %v %v", sure, open, err)
		}
		want := map[bool]string{true: TakesItOver, false: Unsure}[want]
		if means, err := stuck.Joined(t.Context(), "M1", "M3", replies(&heard, map[string]Answer{"joined M1": {Choice: TakesItOver, Sure: sure}})); means != want || err != nil {
			t.Errorf("%.2f: got %q %v", sure, means, err)
		}
	}
	if open, _ := stuck.Open(t.Context(), "M1", replies(&heard, map[string]Answer{"taken M1": {Choice: yes, Sure: 1}})); open {
		t.Error("somebody has taken it up")
	}
}

func TestTheTalksAreSound(t *testing.T) {
	b := talkCases(t)
	for _, c := range b.Talks {
		if at := c.talk().at(c.Want); c.Want != "" && (at < 0 || c.Lines[at].Ago < c.Wait) || (c.Kind == "take") != (c.Want != "") {
			t.Errorf("%s, %s: %q cannot be taken over", c.ID, c.Kind, c.Want)
		}
	}
	for i, c := range b.Joined {
		if c.talk().at(c.Question) < 0 || !slices.Contains([]string{TakesItOver, AddsToIt, "apart", Unsure}, c.Want) {
			t.Errorf("%d: %q", i, c.Want)
		}
	}
}

// TestLiveTakeover needs a real model, see live. The questions were worded with
// the talks in the repository and nobody has examined them with others.
// ALEX_DECIDE_TAKEOVER_CASES names a file with some.
func TestLiveTakeover(t *testing.T) {
	ask, spent := gently(t, live(t))
	b := talkCases(t)
	var wanted, taken, wrong int
	var took []time.Duration
	var off []string
	for _, c := range b.Talks {
		*spent = 0
		got, err := c.talk().Pick(t.Context(), ask)
		if err != nil {
			t.Fatalf("%s: %v", c.ID, err)
		}
		took = append(took, *spent)
		if at := c.talk().at(got); at >= 0 && c.Lines[at].Ago < c.Wait {
			got = "" // whoever calls Pick waits
		}
		if c.Want != "" {
			wanted++
		}
		switch {
		case got == c.Want && got != "":
			taken++
		case got != "":
			wrong++
			off = append(off, fmt.Sprintf("误接 %s %s 接了 %s", c.ID, c.Kind, got))
		case c.Want != "":
			off = append(off, fmt.Sprintf("没接 %s", c.ID))
		}
	}
	t.Logf("%d 段：该接 %d，接到 %d，误接 %d；每段%s\n%s", len(b.Talks), wanted, taken, wrong, middle(took), strings.Join(off, "\n"))
	right := 0
	for _, c := range b.Joined {
		got, err := c.talk().Joined(t.Context(), c.Question, c.Lines[len(c.Lines)-1].ID, ask)
		if err != nil {
			t.Fatal(err)
		}
		if got == c.Want {
			right++
		} else {
			t.Logf("插话：要 %s 给 %s，%s", c.Want, got, c.Lines[len(c.Lines)-1].Text)
		}
	}
	t.Logf("插话 %d 段，对 %d", len(b.Joined), right)
}
