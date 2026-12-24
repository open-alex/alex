package decide

import "encoding/json"

const (
	Executor = "executor"

	// SureToSwitch is how sure an answer has to be before another executor takes
	// over. It starts without what the one so far had open, and costs its own quota.
	SureToSwitch = 0.95
)

// Said is what was said last in the conversation a sentence goes to.
type Said struct {
	User      string `json:"user,omitempty"`
	Assistant string `json:"assistant,omitempty"`
}

// Who asks which executor the owner wants for a sentence. now is the one at work
// in the conversation, others are those it could go to instead. The wording is
// measured with the executors in cases.json: change one only together with the
// other.
func Who(now string, others []Spot, before Said, message string) Question {
	return Question{Name: Executor,
		State: struct {
			Now     string `json:"working_here,omitempty"`
			Before  Said   `json:"just_before,omitzero"`
			Message string `json:"new_message"`
		}{now, before, message},
		Ask: "Which executor does the user tell to do the work of new_message now? One that is only to step in if something fails later is not told to do it now. Executors are the programs that carry work out.",
		Options: spots(others, "the user wants this done, taken over or gone on with by %s",
			"the user names no executor for this, names the one in working_here or tells \"you\" to do it or to go on with it, whichever others are mentioned, or only talks about one: what it said, wrote, did or left undone before, how it works, its settings, quota or price, or its name is part of a text, a file or a task"),
	}
}

// Switch is the executor an answer comes to, if any, and whether that is sure
// enough to act on.
func Switch(a Answer) (id string, sure bool) {
	if a.Choice == unsaid || a.Sure < LikelyEnough {
		return "", false
	}
	return a.Choice, a.Sure >= SureToSwitch
}

// ExecutorCase is a sentence with the executors that count as right: "unsaid" if
// it is to stay where it is.
type ExecutorCase struct {
	World string   `json:"world"`
	Say   string   `json:"say"`
	Want  []string `json:"want"`
	Question
}

// ExecutorCases are the invented sentences the question of Who is measured with.
func ExecutorCases() []ExecutorCase {
	var set struct {
		Executors struct {
			All    []Spot `json:"all"`
			Worlds map[string]struct {
				Now    string `json:"now"`
				Before Said   `json:"before"`
			} `json:"worlds"`
			Cases []ExecutorCase `json:"cases"`
		} `json:"executors"`
	}
	if err := json.Unmarshal(casesJSON, &set); err != nil {
		panic(err)
	}
	for i, c := range set.Executors.Cases {
		w := set.Executors.Worlds[c.World]
		now, others := "", []Spot{}
		for _, s := range set.Executors.All {
			if s.ID == w.Now {
				now = s.Name
			} else {
				others = append(others, s)
			}
		}
		set.Executors.Cases[i].Question = Who(now, others, w.Before, c.Say)
	}
	return set.Executors.Cases
}
