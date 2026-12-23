package version

import "fmt"

const ProtocolVersion = 1

// scripts/ldflags.sh sets Version and Commit together, with the number of commits
// as the third part. Only the first two are written here, see docs/design/roadmap.md.
// A plain `go build` leaves both as they are.
var (
	Version    = "3.0.0"
	Commit     = "dev"
	Prerelease = ""
	BuildDate  = ""
)

type Info struct {
	Version         string `json:"version"`
	Prerelease      string `json:"prerelease,omitempty"`
	Major           int    `json:"major"`
	Minor           int    `json:"minor"`
	Patch           int    `json:"patch"`
	ProtocolVersion int    `json:"protocol_version"`
	Commit          string `json:"commit"`
	BuildDate       string `json:"build_date,omitempty"`
}

// Keep the existing three-part wire field intact. Human-facing diagnostics
// include the qualifier so a candidate cannot be mistaken for the stable build.
func (i Info) Label() string {
	if i.Prerelease != "" {
		return i.Version + "-" + i.Prerelease
	}
	return i.Version
}

func Current() Info {
	v := Info{
		Version:         Version,
		Prerelease:      Prerelease,
		ProtocolVersion: ProtocolVersion,
		Commit:          Commit,
		BuildDate:       BuildDate,
	}
	_, _ = fmt.Sscanf(Version, "%d.%d.%d", &v.Major, &v.Minor, &v.Patch)
	return v
}
