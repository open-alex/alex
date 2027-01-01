package protocol

import "github.com/open-alex/alex/internal/domain"

const MethodRepoScan = "hub.repository_scan"

type RepoScanRequest struct {
	Root string `json:"root"`
}
type RepoScan struct {
	Worktrees []string `json:"-"`
	Silent    []string `json:"-"` // some of the unread, which gave no answer at all
	Root      string   `json:"root"`
	Paths     []string `json:"paths"`
	Skipped   int      `json:"skipped"`
	Limited   bool     `json:"limited"`
	Unread    []string `json:"unread,omitempty"` // some of those skipped, by name
}

const MethodRepositoryMap = "hub.repository_map"

type ManifestFact struct {
	File, Package string
	Requires      []string `json:",omitempty"`
}
type RepositoryIdentity struct {
	Manifests                  []ManifestFact `json:",omitempty"`
	DiscoveryOnly              bool
	Path, Main, Remote, Branch string
	Tools                      []string
	Sessions                   int
}

// ID is the same for every copy of a repository. One without an address is known on
// its device only.
func (r RepositoryIdentity) ID(node domain.NodeID) string {
	if r.Remote != "" {
		return domain.ComputeHash("origin", r.Remote)[:24]
	}
	return domain.ComputeHash("local", string(node), r.Main)[:24]
}

// SessionDirs asks for the directories in which the owner talked to his coding
// tools too. DiscoveryOnce also looks outside of the granted ones, this one time.
type SessionDirs struct {
	Days          int
	DiscoveryOnce bool
}

type RepositoryInventory struct {
	Copies                  []RepositoryIdentity
	Roots, Skipped, Outside int
	Limited                 bool
	Problem                 string
	Unread                  []string `json:",omitempty"` // directories that did not open
}

// MethodRepositoryChange is the owner at work on a repository of a device, from his page.
const MethodRepositoryChange = "hub.repository_change"

const (
	RepositoryLook     = "look"     // changes nothing
	RepositoryBranches = "branches" // neither, and lists them
	RepositoryBranch   = "branch"
	RepositoryPull     = "pull"
	RepositoryMove     = "move"
	RepositoryDelete   = "delete"
)

type RepositoryChange struct {
	Do, Path string
	To       string // the branch, or where it goes
	Seen     string // for delete: RepositoryStanding.Seen of what he was shown
}

// RepositoryStanding is what there is to know before something is done to a working
// directory, and how it stands afterwards.
type RepositoryStanding struct {
	RepositoryIdentity
	Branches      []string
	At            int64 // when the last commit here was made, in seconds
	Upstream      string
	Ahead, Behind int
	Changed       int      // files that are not committed
	Unpushed      int      // commits that are nowhere else: on no remote, or for a worktree on no branch
	Stashes       int      // of a repository, not of its worktrees
	Worktrees     []string // that hang on it
	Inside        []string // other repositories that lie in it
	Seen          string

	// After it is gone.
	Trash string // where it lies now. Empty when nothing was lost with it
	Kept  string // the branch that has the commits
}
