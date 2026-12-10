package main

import (
	"encoding/json/v2"
	"fmt"
	"runtime"
	"runtime/debug"

	"github.com/spf13/cobra"
)

const (
	devVersion   = "dev"
	unknownBuild = "unknown"
)

// Release builds can set these values with -ldflags -X main.<name>=<value>.
var (
	version   = devVersion
	commit    = unknownBuild
	buildDate = unknownBuild
)

type versionInfo struct {
	Version   string `json:"version"`
	Commit    string `json:"commit"`
	BuildDate string `json:"build_date"`
	GoVersion string `json:"go_version"`
}

func newVersionCmd() *cobra.Command {
	var jsonOutput bool
	cmd := &cobra.Command{
		Use:   "version",
		Short: "Print Alex version and build information",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			build, _ := debug.ReadBuildInfo() // Returns nil when build information is unavailable.
			info := withBuildInfo(versionInfo{
				Version:   version,
				Commit:    commit,
				BuildDate: buildDate,
				GoVersion: runtime.Version(),
			}, build)
			out := cmd.OutOrStdout()
			if jsonOutput {
				data, err := json.Marshal(info)
				if err != nil {
					return fmt.Errorf("encode version information: %w", err)
				}
				_, err = fmt.Fprintf(out, "%s\n", data)
				return err
			}
			_, err := fmt.Fprintf(out, "alex %s (commit %s, built %s, %s)\n",
				info.Version, info.Commit, info.BuildDate, info.GoVersion)
			return err
		},
	}
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "Print build information as JSON")
	return cmd
}

func withBuildInfo(info versionInfo, build *debug.BuildInfo) versionInfo {
	if build == nil {
		return info
	}
	if info.Version == devVersion && build.Main.Version != "" && build.Main.Version != "(devel)" {
		info.Version = build.Main.Version
	}
	for _, setting := range build.Settings {
		if setting.Value == "" {
			continue
		}
		switch setting.Key {
		case "vcs.revision":
			if info.Commit == unknownBuild {
				info.Commit = setting.Value
			}
		case "vcs.time":
			if info.BuildDate == unknownBuild {
				info.BuildDate = setting.Value
			}
		}
	}
	return info
}
