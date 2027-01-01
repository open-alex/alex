package protocol

// TurnTimes is how long the parts of a turn took, in milliseconds. A part that it did
// not come to, or that nobody knows of, is missing.
type TurnTimes map[string]int64

// What a device knows of, by its own clock. It comes as "took" with the event that ends
// the turn. An older device leaves it out.
const (
	TurnGit      = "git"       // the repository before the turn, with a copy of it if it gets one
	TurnSetup    = "setup"     // attachments, skills and what else the executor is given
	TurnStart    = "start"     // the executor, until it has opened the session
	TurnFirst    = "first"     // until the model says or does something
	TurnWork     = "work"      // until it did so last
	TurnGitAfter = "git_after" // what the turn changed
)

// TurnParts has them in their order. Each begins where the one before it ends.
var TurnParts = []string{TurnGit, TurnSetup, TurnStart, TurnFirst, TurnWork, TurnGitAfter}
