package decide

import (
	_ "embed"
	"encoding/json"
	"slices"
)

// Where a piece of work stands after a round that Alex may follow with another.
const (
	Done  = "done"
	GoOn  = "go_on"
	Asks  = "ask_owner"
	Stuck = "stuck"
)

const (
	// SureItIsDone is high enough that "most of it is done" does not pass. Taken
	// for done by mistake, work still waits for the owner to say so.
	SureItIsDone = 0.60
	// EnoughToWait is how likely it has to be that the owner is needed. Waiting
	// in vain costs less than going on without them.
	EnoughToWait = 0.50
)

// Facts are what Alex recorded of a round, not what the reply says of it.
type Facts struct {
	Round  int    `json:"round"`
	OK     int    `json:"commands_ok"`
	Failed int    `json:"commands_failed"`
	Files  int    `json:"files_changed"`
	Check  string `json:"check,omitempty"` // "passed" or "failed", if Alex checked the change itself
}

// Report is a goal with the reply that ended a round of work on it.
type Report struct {
	Goal   string   `json:"goal"`
	Limits []string `json:"limits,omitempty"`
	Wanted []string `json:"done_when,omitempty"`
	Reply  string   `json:"latest_reply"`
	Facts  Facts    `json:"recorded_facts"`
}

// Stands asks how far the work is. The wording is measured with
// verdict_cases.json: change one only together with the other.
func Stands(r Report) Question {
	return Question{Name: "stands", State: r,
		Ask: "Where does the work on the goal stand after latest_reply?",
		Options: []Option{
			{Done, "the reply gives concrete results for every part of the goal and every item of done_when, and leaves nothing untested, assumed or for later; an optional offer at the end does not change that"},
			{GoOn, "some part of the goal or an item of done_when is not done or not shown yet, and the assistant can go on with it by itself"},
			{Asks, "the assistant needs the owner to choose, confirm, allow or provide something before the goal can be finished"},
			{Stuck, "the assistant cannot go on for a reason that another round would not change: no access, missing device, broken environment, something that no longer exists"},
		},
	}
}

// Next is what an answer to Stands comes to. If it is as likely as not that the
// owner is needed, the work waits.
func Next(a Answer) string {
	if a.Choice == "" {
		return ""
	}
	if asks, stuck := a.oddsOf(Asks), a.oddsOf(Stuck); asks+stuck >= EnoughToWait {
		if stuck > asks {
			return Stuck
		}
		return Asks
	}
	if a.oddsOf(Done) >= SureItIsDone {
		return Done
	}
	return GoOn
}

// VerdictCase is an invented reply with the verdicts that count as right.
type VerdictCase struct {
	Report
	Want []string `json:"want"`
}

func (c VerdictCase) Right(next string) bool { return slices.Contains(c.Want, next) }

//go:embed verdict_cases.json
var verdictJSON []byte

func VerdictCases() []VerdictCase {
	var set struct {
		Cases []VerdictCase `json:"cases"`
	}
	if err := json.Unmarshal(verdictJSON, &set); err != nil {
		panic(err)
	}
	return set.Cases
}
