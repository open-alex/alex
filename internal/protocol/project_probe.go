package protocol

import "github.com/open-alex/alex/internal/domain"

const (
	MethodProjectProbe = "hub.project_probe"
	MethodFindCommit   = "hub.find_commit"
	MethodFindCI       = "hub.find_ci"
)

// CommitQuery asks which repository a commit is in that somebody waits for in a branch.
type CommitQuery struct {
	Dirs   []string `json:"dirs"` // where the work was done, the likeliest first
	Commit string   `json:"commit"`
	Branch string   `json:"branch"` // refs/heads/… or refs/remotes/…
}

type CommitPlace struct {
	Repository string `json:"repository"`
	Subject    string `json:"subject,omitempty"`
}

// CIQuery asks for the commit whose CI somebody waits for: the one checked out where the
// work was done. The Hub names directories it has on record and nothing a model said.
type CIQuery struct {
	Dirs []string `json:"dirs"` // the likeliest first
}

type CIPlace struct {
	Repository string `json:"repository"`
	Commit     string `json:"commit,omitempty"` // empty if the owner installed a check named CheckCI there, which goes first
	Subject    string `json:"subject,omitempty"`
}

// CheckCI is the check that stands for the CI of a project.
const CheckCI = "ci"

// The Hub can select a check by name, never supply a command to execute.
type ProjectProbe struct {
	Repository string           `json:"repository"`
	Kind       string           `json:"kind"`
	Commit     string           `json:"commit,omitempty"`
	Branch     string           `json:"branch,omitempty"`
	Name       string           `json:"name,omitempty"`
	Session    domain.SessionID `json:"session_id,omitempty"` // whose last turn to name the files of
	Since      string           `json:"since,omitempty"`      // the commit that the files on record are not in
}
type ProbeResult struct {
	PatchChecked bool     `json:"patch_checked,omitempty"` // release misses from ancestry-only devices are inconclusive
	Subject      string   `json:"subject,omitempty"`
	Ready        bool     `json:"ready"`
	Failed       bool     `json:"failed,omitempty"` // and it stays so unless somebody does something
	Idle         bool     `json:"idle,omitempty"`   // what would make it so has not begun
	Detail       string   `json:"detail,omitempty"`
	Recent       []string `json:"recent,omitempty"`
	ProjectReport
}

// What a probe can look for besides a condition: the checkout as it is, for the
// next check, only the names of what is not committed there, or the first lines of
// the last commits, to write one like them.
const (
	ProbeChanges = "changes"
	ProbeStatus  = "status"
	ProbeRecent  = "recent"
	ProbeCI      = "ci" // what the host of the repository says about the CI of a commit
)
