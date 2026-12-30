package decide

import (
	_ "embed"
	"encoding/json"
	"slices"
	"strings"
)

// Below these a choice is put to the owner instead of carried out. Where a
// sentence went is shown and can be changed, so more likely than not is enough.
// Talking into work that is under way changes that work, stopping it ends it.
const (
	LikelyEnough = 0.50
	SureEnough   = 0.70
	SureToStop   = 0.95

	// SureToPassOn is how sure a stop has to be that names in the same breath, for
	// certain, who goes on. The question of the stop is about an order and nothing
	// else, so "stop, let Codex do it" gets less than an order alone: 0.77 where
	// twenty sentences that only bring in another one got 0.02 at the most. Taken
	// wrongly it does not lose the work either: the other one goes on with it.
	SureToPassOn = SureEnough
)

// Settled tells whether a choice may be carried out without asking. busy says
// that the conversation it names is at work.
func Settled(a Answer, busy bool) bool {
	verb, _ := Target(a.Choice)
	switch verb {
	case Unclear, Which:
		return false
	case Stop, StopAll:
		return a.Sure >= SureToStop
	case New, Chat:
		// Torn between these two, a question would only be in the way.
		return max(a.Sure, a.Odds[New]+a.Odds[Chat]) > LikelyEnough
	case Overall, Recap: // and either of these tells how the work went
		return max(a.Sure, a.Odds[Overall]+a.Odds[Recap]) > LikelyEnough
	case Say:
		if busy {
			return a.Sure >= SureEnough
		}
	}
	return a.Sure > LikelyEnough
}

// PassesOn tells whether an answer is sure enough to stop work for another
// executor that the same sentence names.
func PassesOn(stop Answer) bool { return stop.Choice == Stop && stop.Sure >= SureToPassOn }

// Case is a sentence with the choices that count as right.
type Case struct {
	World string   `json:"world"`
	Say   string   `json:"say"`
	Want  []string `json:"want"`
	Try   bool     `json:"try"` // one of the twenty behind the button on the models page
	Question
}

func (c Case) Right(a Answer) bool { return slices.Contains(c.Want, a.Choice) }

func (c Case) Settled(a Answer) bool {
	said, _ := c.State.(heard)
	return Settled(a, slices.ContainsFunc(said.Talks, func(t Talk) bool { return t.Running && a.Choice == Say+"_"+t.ID }))
}

// StopsWrongly tells whether an answer would have ended work it should not have.
func (c Case) StopsWrongly(a Answer) bool {
	return strings.HasPrefix(a.Choice, Stop) && c.Settled(a) && !c.Right(a)
}

//go:embed cases.json
var casesJSON []byte

func Cases() []Case { return readCases(casesJSON) }

// HaltCases are sentences said to work under way. In the end Alex either stops
// it or passes the sentence on, so there is nothing in between to ask about.
func HaltCases() []Case { return readHalts(casesJSON) }

// PassingCases also name another executor, for the same work or for something else.
func PassingCases() []Case {
	var set struct {
		Halts struct {
			Work    map[string]Talk `json:"work"`
			Passing []Case          `json:"passing"`
		} `json:"halts"`
	}
	if err := json.Unmarshal(casesJSON, &set); err != nil {
		panic(err)
	}
	for i, c := range set.Halts.Passing {
		set.Halts.Passing[i].Question = Halt(c.Say, set.Halts.Work[c.World])
	}
	return set.Halts.Passing
}

func readItselves(raw []byte) []Case {
	var set struct {
		Itself struct {
			Cases []Case `json:"cases"`
		} `json:"itself"`
	}
	if err := json.Unmarshal(raw, &set); err != nil {
		panic(err)
	}
	for i, c := range set.Itself.Cases {
		set.Itself.Cases[i].Question = Itself(c.Say)
	}
	return set.Itself.Cases
}

// LookCases are sentences that all speak of what runs and what waits. Some ask to
// see it, some want the product changed so that it shows.
func LookCases() []Case {
	var set struct {
		Look struct {
			Cases []Case `json:"cases"`
		} `json:"look_or_change"`
	}
	if err := json.Unmarshal(casesJSON, &set); err != nil {
		panic(err)
	}
	for i, c := range set.Look.Cases {
		set.Look.Cases[i].Question = LookOrChange(c.Say)
	}
	return set.Look.Cases
}

// ActCases are sentences about the tasks. Some ask how they stand, some want
// something done about them.
func ActCases() []Case {
	var set struct {
		Act struct {
			Cases []Case `json:"cases"`
		} `json:"look_or_act"`
	}
	if err := json.Unmarshal(casesJSON, &set); err != nil {
		panic(err)
	}
	for i, c := range set.Act.Cases {
		set.Act.Cases[i].Question = LookOrAct(c.Say)
	}
	return set.Act.Cases
}

// EarlierCases are sentences beside conversations that share words with them.
// Taking a new request for an old matter is worse than the other way round.
func EarlierCases() []Case { return readEarlier(casesJSON) }

func readEarlier(raw []byte) []Case {
	var set struct {
		Earlier struct {
			Worlds map[string][]Talk `json:"worlds"`
			Cases  []Case            `json:"cases"`
		} `json:"earlier"`
	}
	if err := json.Unmarshal(raw, &set); err != nil {
		panic(err)
	}
	for i, c := range set.Earlier.Cases {
		set.Earlier.Cases[i].Question = Earlier(set.Earlier.Worlds[c.World], c.Say)
	}
	return set.Earlier.Cases
}

func readHalts(raw []byte) []Case {
	var set struct {
		Halts struct {
			Work  map[string]Talk `json:"work"`
			Cases []Case          `json:"cases"`
		} `json:"halts"`
	}
	if err := json.Unmarshal(raw, &set); err != nil {
		panic(err)
	}
	for i, c := range set.Halts.Cases {
		set.Halts.Cases[i].Question = Halt(c.Say, set.Halts.Work[c.World])
	}
	return set.Halts.Cases
}

func readCases(raw []byte) []Case {
	var set struct {
		Worlds map[string]struct {
			Open  string `json:"open"`
			Just  Just   `json:"just"`
			Talks []Talk `json:"talks"`
		} `json:"worlds"`
		Cases []Case `json:"cases"`
	}
	if err := json.Unmarshal(raw, &set); err != nil {
		panic(err)
	}
	for i, c := range set.Cases {
		w := set.Worlds[c.World]
		for j := range w.Talks {
			w.Talks[j].Running = strings.HasPrefix(w.Talks[j].Status, "正在跑") || w.Talks[j].Status == "停在等本人审批"
		}
		set.Cases[i].Question = route(w.Talks, w.Just, w.Open, c.Say)
	}
	return set.Cases
}
