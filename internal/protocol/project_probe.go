package protocol

const MethodProjectProbe = "hub.project_probe"

// The Hub can select a check by name, never supply a command to execute.
type ProjectProbe struct {
	Repository string `json:"repository"`
	Kind       string `json:"kind"`
	Commit     string `json:"commit,omitempty"`
	Branch     string `json:"branch,omitempty"`
	Name       string `json:"name,omitempty"`
}
type ProbeResult struct {
	Subject string `json:"subject,omitempty"`
	Ready   bool   `json:"ready"`
	Detail  string `json:"detail,omitempty"`
}
