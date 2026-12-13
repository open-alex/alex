package main

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

func TestPreflightWithoutHome(t *testing.T) {
	t.Parallel()
	home := filepath.Join(t.TempDir(), "fresh")
	cmd := newRootCmd()
	var out bytes.Buffer
	cmd.SetArgs([]string{"doctor", "--home", home, "--preflight", "--json"})
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	err := cmd.ExecuteContext(t.Context())
	var report preflightReport
	if parseErr := json.Unmarshal(out.Bytes(), &report); parseErr != nil {
		t.Fatal(parseErr)
	}
	// A source-only checkout has no web bundle until the web build runs.
	if (err == nil) != report.WebUI || report.Next == "" {
		t.Fatalf("unexpected result %+v, err=%v", report, err)
	}
	if _, err := os.Stat(home); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("preflight touched data directory: %v", err)
	}
}

func TestPreflightBundle(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		assets fstest.MapFS
		ready  bool
	}{
		{"unbuilt", fstest.MapFS{}, false},
		{"empty", fstest.MapFS{"index.html": {Data: nil}}, false},
		{"built", fstest.MapFS{"index.html": {Data: []byte("<html></html>")}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r, err := inspectPreflight(tc.assets)
			if err != nil || r.WebUI != tc.ready || (!r.WebUI && !strings.Contains(r.Next, "make build")) {
				t.Fatalf("preflight = %+v err=%v", r, err)
			}
		})
	}
}
