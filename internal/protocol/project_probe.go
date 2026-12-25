package protocol

import "github.com/open-alex/alex/internal/domain"

const MethodProjectProbe = "hub.project_probe"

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
	Subject string   `json:"subject,omitempty"`
	Ready   bool     `json:"ready"`
	Detail  string   `json:"detail,omitempty"`
	Recent  []string `json:"recent,omitempty"`
	ProjectReport
}

// What a probe can look for besides a condition: the checkout as it is, for the
// next check, only the names of what is not committed there, or the first lines of
// the last commits, to write one like them.
const (
	ProbeChanges = "changes"
	ProbeStatus  = "status"
	ProbeRecent  = "recent"
)
