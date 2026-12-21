package protocol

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
type RepositoryInventory struct {
	Copies                  []RepositoryIdentity
	Roots, Skipped, Outside int
	Limited                 bool
	Problem                 string
}
