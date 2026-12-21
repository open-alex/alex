package protocol

const MethodRepoScan = "hub.repository_scan"

type RepoScanRequest struct {
	Root string `json:"root"`
}
type RepoScan struct {
	Root    string   `json:"root"`
	Paths   []string `json:"paths"`
	Skipped int      `json:"skipped"`
	Limited bool     `json:"limited"`
}
