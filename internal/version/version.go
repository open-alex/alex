package version

// Single source of truth for Alex 3-part SemVer (MAJOR.MINOR.PATCH) and Wire protocol version.
//
//   - MAJOR (X): Architecture & compatibility generation (0 = pre-1.0 iterative evolution; 1+ = frozen schema/wire/adapter/MCP contracts).
//   - MINOR (Y): Capability milestone with Gxx exit gates & backward-compatible DB migrations.
//   - PATCH (Z): Bug fixes, polish, perf/security patches within the same milestone (drop-in restart).
const (
	Major           = 3
	Minor           = 0
	Patch           = 0
	ProtocolVersion = 1
)

var (
	Version    = "3.0.0"
	Prerelease = ""
	Commit     = "dev"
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
	return Info{
		Version:         Version,
		Prerelease:      Prerelease,
		Major:           Major,
		Minor:           Minor,
		Patch:           Patch,
		ProtocolVersion: ProtocolVersion,
		Commit:          Commit,
		BuildDate:       BuildDate,
	}
}
