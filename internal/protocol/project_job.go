package protocol

const MethodProjectJob = "hub.project_job"

type ProjectChange struct {
	Repository string `json:"repository"`
	Branch     string `json:"branch"`
	Base       string `json:"base"`
	Before     string `json:"before"`
	After      string `json:"after"`
	DirtyStart bool   `json:"dirty_start"`
	Conflict   string `json:"conflict,omitempty"`
}

// Jobs accept content addresses and named actions, never shell fragments.
type ProjectJob struct {
	ID     string        `json:"id"`
	Step   string        `json:"step"` // check, integrate, release
	Check  string        `json:"check"`
	Finish string        `json:"finish"`
	Change ProjectChange `json:"change"`
}

type ProjectResult struct {
	Status     string `json:"status"` // running, passed, failed, review
	Summary    string `json:"summary"`
	Commit     string `json:"commit,omitempty"`
	BinaryHash string `json:"binary_hash,omitempty"`
}
