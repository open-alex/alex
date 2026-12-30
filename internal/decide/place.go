package decide

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// Spot is a device or a project the owner may name in a sentence.
type Spot struct {
	ID    string   `json:"id"`
	Name  string   `json:"name"`
	Known []string `json:"known"` // what else it is called
	Has   []string `json:"has"`   // what tells it from others: display=yes
}

func (s Spot) String() string {
	text := s.Name
	if len(s.Known) > 0 {
		text += ", also called " + strings.Join(s.Known, ", ")
	}
	if len(s.Has) > 0 {
		text += ", which has " + strings.Join(s.Has, ", ")
	}
	return text
}

const (
	Device  = "device"
	Project = "project"

	unsaid = "unsaid"

	// SureOfPlace is how sure an answer about the place has to be. Work that
	// goes to the wrong device is worse than work the usual rules place, so it
	// is higher than SureEnough. There is no asking back: less sure means the
	// owner named nothing.
	SureOfPlace = 0.85
)

// Where asks on which device and in which project the owner wants something
// done. The wording is measured with the places in cases.json: change one only
// together with the other.
func Where(devices, projects []Spot, message string) (asked []Question) {
	state := struct {
		Message string `json:"new_message"`
	}{message}
	if len(devices) > 0 {
		asked = append(asked, Question{Name: Device, State: state,
			Ask:     "On which device does the user want new_message carried out? They may name it or describe what it has.",
			Options: spots(devices, "user wants it done on %s", "user does not ask for a device, or only talks about one"),
		})
	}
	if len(projects) > 0 {
		asked = append(asked, Question{Name: Project, State: state,
			Ask:     "Which of these projects does the user name as the one to work in?",
			Options: spots(projects, "the work is on the project %s, which the user names", "no project is named: the subject only sounds alike, or the user calls the assistant, whose name is Alex"),
		})
	}
	return asked
}

func spots(all []Spot, means, none string) (options []Option) {
	for _, s := range all {
		options = append(options, Option{s.ID, fmt.Sprintf(means, s)})
	}
	return append(options, Option{unsaid, none})
}

// Named is what an answer about the place comes to: nothing if the owner most
// likely said nothing about it. "The one with a display" may fit two devices.
// The odds are split between them then, and either will do.
func Named(a Answer) []string { return likeliest(a, unsaid, SureOfPlace) }

// likeliest takes the most likely options until together they are sure enough. It
// takes none if the one that stands for nothing comes before that.
func likeliest(a Answer, nothing string, enough float64) (ids []string) {
	odds := a.Odds
	if len(odds) == 0 {
		odds = map[string]float64{a.Choice: a.Sure}
	}
	var likely []string
	for id := range odds {
		likely = append(likely, id)
	}
	slices.SortFunc(likely, func(x, y string) int { return cmp.Or(cmp.Compare(odds[y], odds[x]), cmp.Compare(x, y)) })
	sure := 0.0
	for _, id := range likely {
		if id == nothing || odds[id] <= 0 {
			return nil
		}
		ids = append(ids, id)
		if sure += odds[id]; sure >= enough {
			return ids
		}
	}
	return nil
}

// PlaceCase is a sentence with the places that count as right: "unsaid" if it
// names none, "D1 D2" if either fits.
type PlaceCase struct {
	World   string   `json:"world"`
	Say     string   `json:"say"`
	Device  []string `json:"device"`
	Project []string `json:"project"`
	Asked   []Question
}

// PlaceCases are the invented sentences the questions of Where are measured with.
func PlaceCases() []PlaceCase {
	set := places()
	for i, c := range set.Cases {
		w := set.Worlds[c.World]
		set.Cases[i].Asked = Where(w.Devices, w.Projects, c.Say)
	}
	return set.Cases
}

type placeSet struct {
	Worlds map[string]struct {
		Devices  []Spot `json:"devices"`
		Projects []Spot `json:"projects"`
	} `json:"worlds"`
	Cases []PlaceCase `json:"cases"`
}

func places() placeSet {
	var set struct {
		Places placeSet `json:"places"`
	}
	if err := json.Unmarshal(casesJSON, &set); err != nil {
		panic(err)
	}
	return set.Places
}
