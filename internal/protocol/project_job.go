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

// ProjectFiles names what is not committed in a checkout: around a turn, or now
// if the Hub asks. Without it there are only the trees to compare. The device is
// an older one then, or there are too many files to name.
type ProjectFiles struct {
	Head   string   `json:"head"` // the commit and the branch it is on now
	Branch string   `json:"branch"`
	Found  []string `json:"found,omitempty"`  // there before the turn
	Made   []string `json:"made,omitempty"`   // changed by the turn
	Left   []string `json:"left,omitempty"`   // there now
	Taken  []string `json:"taken,omitempty"`  // of these, committed by somebody since the commit that was asked about
	Staged []string `json:"staged,omitempty"` // in the index other than as the file is, which a commit of the file would undo

	// What was in the files that a turn found, and what is in those that are left.
	// It tells whether anybody has written to them while no turn ran.
	FoundAs map[string]string `json:"found_as,omitempty"`
	LeftAs  map[string]string `json:"left_as,omitempty"`
	BaseAs  map[string]string `json:"base_as,omitempty"` // and what is committed of those
	Later   map[string]string `json:"later"`             // committed since the commit that was asked about, with the job of Alex that did it if one did. Nothing at all if git cannot say
}

// ProjectReport is what a device says of a checkout, at the end of a turn or
// when the Hub asks.
type ProjectReport struct {
	Change *ProjectChange `json:"project_change,omitempty"`
	Files  *ProjectFiles  `json:"project_files,omitempty"`
	Why    string         `json:"project_error,omitempty"` // in the words of git, if it says none of this
}

// Changed tells whether the turn did anything to the files.
func (r ProjectReport) Changed() bool {
	if r.Files != nil {
		return len(r.Files.Made) > 0
	}
	return r.Change.Before != r.Change.After
}

// Jobs accept content addresses and named actions, never shell fragments.
type ProjectJob struct {
	ID     string        `json:"id"`
	Step   string        `json:"step"` // check, integrate, release; or stop, for a check that is running
	Check  string        `json:"check"`
	Finish string        `json:"finish"`
	Change ProjectChange `json:"change"`
	Paths  []string      `json:"paths,omitempty"`  // the files the change is made of
	Agreed []string      `json:"agreed,omitempty"` // files the owner has said may go along, whatever is done to them
	Title  string        `json:"title,omitempty"`  // what the change does, for the first line of its commit

	// Over is what turns of other conversations have made of these files since. That is
	// not committed, and stays in the checkout. It is no part of what a job is.
	Over map[string]string `json:"over,omitempty"`
}

type ProjectResult struct {
	Status     string   `json:"status"` // running, passed, failed, review, interrupted; or moved, if the checkout is not as it was
	Summary    string   `json:"summary"`
	Commit     string   `json:"commit,omitempty"`
	BinaryHash string   `json:"binary_hash,omitempty"`
	Ask        []string `json:"ask,omitempty"`   // files the owner has to agree to first
	Named      bool     `json:"named,omitempty"` // and the summary says which
}
