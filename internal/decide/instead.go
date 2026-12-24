package decide

import (
	_ "embed"
	"encoding/json"
)

const (
	Instead = "instead"
	stays   = "stays"

	// SureOfInstead is how sure an answer has to be before a step that waits for
	// approval is given up. Given up by mistake, it is asked for once more. Never
	// does any answer let the step run.
	SureOfInstead = 0.7
)

//go:embed instead_cases.json
var insteadJSON []byte

// Changed asks whether what the owner says while a step waits for his approval
// does away with that step. The wording is measured with instead_cases.json:
// change one only together with the other.
func Changed(step string, before Said, message string) Question {
	return Question{Name: Instead,
		State: struct {
			Before  Said   `json:"just_before,omitzero"`
			Step    string `json:"step_waiting_for_approval"`
			Message string `json:"new_message"`
		}{before, step, message},
		Ask: "The assistant waits for the user to approve step_waiting_for_approval exactly as it stands. Does new_message do away with that step?",
		Options: []Option{
			{Instead, "yes: the user does not want it done, not now or not like this, corrects what was meant so that it no longer fits, wants another way or something else in its place, or has the answer already"},
			{stays, "no: the user agrees to it or tells the assistant to get on with it, only asks something, adds what to do once it is done, says something unrelated, or it is not clear"},
		}}
}

// GivenUp tells whether an answer is sure enough to give the step up.
func GivenUp(a Answer) bool { return a.Choice == Instead && a.Sure >= SureOfInstead }

// ChangedCase is a sentence said while a step waits for approval.
type ChangedCase struct {
	World string `json:"world"`
	Say   string `json:"say"`
	Want  string `json:"want"`
	Question
}

// ChangedCases are the invented sentences the question of Changed is measured with.
func ChangedCases() []ChangedCase {
	var set struct {
		Worlds map[string]struct {
			Step   string `json:"step"`
			Before Said   `json:"before"`
		} `json:"worlds"`
		Cases []ChangedCase `json:"cases"`
	}
	if err := json.Unmarshal(insteadJSON, &set); err != nil {
		panic(err)
	}
	for i, c := range set.Cases {
		w := set.Worlds[c.World]
		set.Cases[i].Question = Changed(w.Step, w.Before, c.Say)
	}
	return set.Cases
}
