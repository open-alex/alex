package decide

import "encoding/json"

// Repository asks which of the repositories on record the work is about.
const Repository = "repository"

// Within asks whether the owner wants something done in one of the repositories
// whose name is in the sentence. That a name is there says nothing yet: "docs" is
// a word like any other, and Alex is also who he talks to. The wording is
// measured with the sentences in cases.json: change one only together with the
// other.
func Within(repositories []Spot, message string) (asked []Question) {
	if len(repositories) == 0 {
		return nil
	}
	return []Question{{Name: Repository,
		State: struct {
			Message string `json:"new_message"`
		}{message},
		Ask: "Does new_message ask for something that has to be read, run or changed in one of these code repositories, and in which?",
		Options: spots(repositories, "it is about the code, files or history in the repository %s",
			"it is about none of them: the word means something else there, it only calls the assistant, whose name is Alex, or it only talks about the name"),
	}}
}

// RepositoryCase is a sentence with the repositories whose names are in it, and
// those that count as right: "unsaid" if it is about none, "R5 R6" if either fits.
type RepositoryCase struct {
	Say   string   `json:"say"`
	Among []string `json:"among"`
	Want  []string `json:"want"`
	Question
}

// RepositoryCases are the invented sentences the question of Within is measured
// with.
func RepositoryCases() []RepositoryCase {
	var set struct {
		Repositories struct {
			All   []Spot           `json:"all"`
			Cases []RepositoryCase `json:"cases"`
		} `json:"repositories"`
	}
	if err := json.Unmarshal(casesJSON, &set); err != nil {
		panic(err)
	}
	for i, c := range set.Repositories.Cases {
		var among []Spot
		for _, id := range c.Among {
			for _, s := range set.Repositories.All {
				if s.ID == id {
					among = append(among, s)
				}
			}
		}
		set.Repositories.Cases[i].Question = Within(among, c.Say)[0]
	}
	return set.Repositories.Cases
}
