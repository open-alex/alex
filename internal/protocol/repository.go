package protocol

import "github.com/open-alex/alex/internal/domain"

const MethodRepoScan = "hub.repository_scan"

type RepoScanRequest struct {
	Root string `json:"root"`
}
type RepoScan struct {
	Worktrees []string `json:"-"`
	Root      string   `json:"root"`
	Paths     []string `json:"paths"`
	Skipped   int      `json:"skipped"`
	Limited   bool     `json:"limited"`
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
}
