package main

import (
	"bytes"
	"encoding/json/v2"
	"fmt"
	"maps"
	"runtime"
	"runtime/debug"
	"testing"
)

func TestVersionCommand(t *testing.T) {
	t.Parallel()
	build, _ := debug.ReadBuildInfo()
	want := withBuildInfo(versionInfo{version, commit, buildDate, runtime.Version()}, build)
	for _, tt := range []struct {
		name string
		args []string
		json bool
	}{
		{name: "text", args: []string{"version"}},
		{name: "json", args: []string{"version", "--json"}, json: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			root := newRootCmd()
			var out bytes.Buffer
			root.SetOut(&out)
			root.SetArgs(tt.args)
			if err := root.Execute(); err != nil {
				t.Fatalf("execute version: %v", err)
			}
			if tt.json {
				var got map[string]string
				if err := json.Unmarshal(out.Bytes(), &got); err != nil {
					t.Fatalf("decode version JSON: %v", err)
				}
				wantJSON := map[string]string{
					"version": want.Version, "commit": want.Commit,
					"build_date": want.BuildDate, "go_version": want.GoVersion,
				}
				if !maps.Equal(got, wantJSON) {
					t.Errorf("version JSON = %v, want %v", got, wantJSON)
				}
				return
			}
			wantLine := fmt.Sprintf("alex %s (commit %s, built %s, %s)\n",
				want.Version, want.Commit, want.BuildDate, want.GoVersion)
			if got := out.String(); got != wantLine {
				t.Errorf("version output = %q, want %q", got, wantLine)
			}
		})
	}
}

func TestVersionBuildInfo(t *testing.T) {
	t.Parallel()
	defaults := versionInfo{"dev", "unknown", "unknown", "go1.27"}
	stamped := &debug.BuildInfo{
		Main: debug.Module{Version: "v1.2.3"},
		Settings: []debug.BuildSetting{
			{Key: "vcs.revision", Value: "abc123"},
			{Key: "vcs.time", Value: "2026-12-08T00:00:00Z"},
		},
	}
	injected := versionInfo{"v2.0.0", "def456", "2026-12-09T00:00:00Z", "go1.27"}
	for _, tt := range []struct {
		name  string
		input versionInfo
		build *debug.BuildInfo
		want  versionInfo
	}{
		{name: "unavailable", input: defaults, want: defaults},
		{name: "local build", input: defaults, build: &debug.BuildInfo{
			Main: debug.Module{Version: "(devel)"},
		}, want: defaults},
		{name: "embedded metadata", input: defaults, build: stamped,
			want: versionInfo{"v1.2.3", "abc123", "2026-12-08T00:00:00Z", "go1.27"}},
		{name: "injected metadata", input: injected, build: stamped, want: injected},
		{name: "partial injection", input: versionInfo{"v2.0.0", "unknown", "unknown", "go1.27"}, build: stamped,
			want: versionInfo{"v2.0.0", "abc123", "2026-12-08T00:00:00Z", "go1.27"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := withBuildInfo(tt.input, tt.build); got != tt.want {
				t.Errorf("version info = %+v, want %+v", got, tt.want)
			}
		})
	}
}
