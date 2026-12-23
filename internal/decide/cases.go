package decide

import (
	_ "embed"
	"encoding/json"
	"slices"
	"strings"
)

// Below these a choice is put to the owner instead of carried out.
const (
	SureEnough = 0.70
	SureToStop = 0.95
)

// Settled tells whether a choice may be carried out without asking.
func Settled(a Answer) bool {
	verb, _ := Target(a.Choice)
	switch verb {
	case Unclear, Which:
		return false
	case Stop, StopAll:
		return a.Sure >= SureToStop
	case New, Chat:
		// Torn between these two, a question would only be in the way.
		return max(a.Sure, a.Odds[New]+a.Odds[Chat]) >= SureEnough
	}
	return a.Sure >= SureEnough
}

// Case is a sentence with the choices that count as right.
type Case struct {
	World string   `json:"world"`
	Say   string   `json:"say"`
	Want  []string `json:"want"`
	Try   bool     `json:"try"` // one of the twenty behind the button on the models page
	Question
}

func (c Case) Right(a Answer) bool { return slices.Contains(c.Want, a.Choice) }

// StopsWrongly tells whether an answer would have ended work it should not have.
func (c Case) StopsWrongly(a Answer) bool {
	return strings.HasPrefix(a.Choice, Stop) && Settled(a) && !c.Right(a)
}

//go:embed cases.json
var casesJSON []byte

func Cases() []Case {
	var set struct {
		Worlds map[string]struct {
			Open  string `json:"open"`
			Talks []Talk `json:"talks"`
		} `json:"worlds"`
		Cases []Case `json:"cases"`
	}
	if err := json.Unmarshal(casesJSON, &set); err != nil {
		panic(err)
	}
	for i, c := range set.Cases {
		w := set.Worlds[c.World]
		for j := range w.Talks {
			w.Talks[j].Running = strings.HasPrefix(w.Talks[j].Status, "正在跑")
		}
		set.Cases[i].Question = route(w.Talks, w.Open, c.Say)
	}
	return set.Cases
}
