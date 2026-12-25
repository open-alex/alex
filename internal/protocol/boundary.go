package protocol

import (
	"slices"

	"github.com/open-alex/alex/internal/domain"
)

// Who a turn is for. A device that cannot tell takes it for an outsider's.
const (
	ByOwner    = "owner"    // he said it himself in a conversation of his own
	ByTask     = "task"     // a goal, a schedule or a hosted project, he is not there
	ByOutsider = "outsider" // somebody in a group, or himself in front of the others
)

// Asked goes with every turn the Hub hands to a device. The lists are all that
// the robot's profile names, and count for an outsider only.
type Asked struct {
	By    string   `json:"by"`
	Repos []string `json:"repos,omitempty"` // checkouts on the device, to be read as a copy
	Tools []string `json:"tools,omitempty"` // of Alex, by name
}

const (
	NetworkLoopback = "loopback"
	NetworkOpen     = "open"
)

// Boundary is all that one turn may touch. The device works it out once, before
// anything starts, and whatever comes later only looks here. The zero value
// allows nothing. "*" stands for every tool, "/" for every directory.
type Boundary struct {
	By       string
	Own      bool // the owner's own home, settings, hooks and memory
	Grant    *WorkspaceGrant
	Mode     domain.PermissionMode
	Home     string
	Config   string // where the executor keeps its settings and conversations
	Work     string // where it starts, empty for what the dispatch says
	Read     []string
	Write    []string
	Except   []string // inside Write, but not to be written to
	Network  string   // empty for none
	Commands bool
	Tools    []string // the executor's own
	Alex     []string // Alex's
	Asks     bool     // a step may wait for the owner's answer
	Env      []string // the variables that stay, "LC_*" for all that begin so
}

func (b Boundary) MayCall(tool string) bool {
	return slices.Contains(b.Alex, "*") || slices.Contains(b.Alex, tool)
}
