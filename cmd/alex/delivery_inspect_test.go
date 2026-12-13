package main

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/api/gen/openapi"
)

func TestLocalPlatformEvidence(t *testing.T) {
	t.Parallel()
	source := sourceIdentity{strings.Repeat("a", 40), strings.Repeat("b", 64), true}
	for _, platform := range []string{"darwin", "linux", "other"} {
		results := map[string]checkResult{}
		for _, name := range platformChecks("linux") {
			results[name] = checkResult{"passed", source.Fingerprint, ""}
		}
		checks, blocks := reviewChecks(source, platform, results)
		if (len(blocks) == 0) != (platform == "linux") {
			t.Fatal(platform, blocks)
		}
		if platform == "other" && checks["unsupported-platform"].State != "unsupported" {
			t.Fatal(checks)
		}
		if platform == "darwin" && checks["TestOSSandboxAllowsWorktreeGitCommit"].State != "missing" {
			t.Fatal(checks)
		}
	}
}

func TestLocalObserverReadOnly(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := root.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err := root.Mkdir("bin", 0700); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile("bin/alex", []byte("not executable code"), 0700); err != nil {
		t.Fatal(err)
	}
	runner := &recordingRunner{handler: func(_ context.Context, r cmdRequest) ([]byte, error) {
		if r.Name != "git" {
			t.Fatal("unexpected command")
		}
		switch r.Args[3] {
		case "rev-parse":
			return []byte(strings.Repeat("a", 40)), nil
		case "ls-files", "status":
			return nil, nil
		}
		t.Fatal("unexpected git operation")
		return nil, nil
	}}
	now := time.Now().UTC()
	digest := strings.Repeat("b", 64)
	revision := strings.Repeat("a", 40)
	count := 0
	client := &http.Client{Transport: localReadback(func(req *http.Request) (*http.Response, error) {
		if req.Method != "GET" || req.URL.Host != "127.0.0.1:9740" {
			t.Fatal("not a fixed loopback GET")
		}
		count++
		var payload any
		switch req.URL.Path {
		case "/healthz":
			payload = openapi.HealthResponse{Status: "ok", HubId: "default"}
		case "/api/v1/system":
			payload = openapi.HubRuntimeDTO{HubId: "default", ProcessId: "hub", FullRevision: revision, BinarySha256: digest, ImageBound: new(true), Version: "v1"}
		case "/api/v1/nodes":
			payload = []openapi.NodeDTO{{Id: "local", State: "online", ProcessId: new("node"), FullRevision: &revision, BinarySha256: &digest, NodeVersion: new("v1"), LastHeartbeatAt: &now, ImageBound: new(true)}}
		default:
			t.Fatal("unexpected route")
		}
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(raw))}, nil
	})}
	var out bytes.Buffer
	deps := upgradeDeps{out: &out, goos: "darwin", goarch: "arm64", runner: runner, now: func() time.Time { return now }}
	for _, client := range []*http.Client{nil, client, client} {
		out.Reset()
		if err := observeLocalDelivery(t.Context(), dir, "local", deps, client); !errors.Is(err, errDeliveryBlocked) {
			t.Fatal("unexpected acceptance", err)
		}
		var rec deliveryRecord
		if err := json.Unmarshal(out.Bytes(), &rec); err != nil {
			t.Fatal(err)
		}
		if rec.Phase != "observation_only" || rec.Inspection.ArtifactState != "not_alex" || rec.Checks["race-all"].State != "missing" || rec.Checks["workspace-clean"].State != "passed" {
			t.Fatal(rec)
		}
		if client == nil {
			if rec.Inspection.Recovery != "identity_unavailable" {
				t.Fatal(rec.Inspection)
			}
			continue
		}
		if rec.Inspection.Recovery != "artifact_unconfirmed" || !rec.Observed.Online {
			t.Fatal(rec.Inspection)
		}
		sample := &localInspection{ArtifactSHA256: digest, Revision: revision, ArtifactState: "revision_matches"}
		if compareLive(sample, rec.Observed) != "observed_match" {
			t.Fatal("matching evidence rejected")
		}
		rec.Observed.Hub.Digest = strings.Repeat("c", 64)
		if compareLive(sample, rec.Observed) != "binary_mismatch" {
			t.Fatal("old image accepted under same version")
		}
		rec.Observed.Hub.Digest = ""
		if compareLive(sample, rec.Observed) != "image_unconfirmed" {
			t.Fatal("missing image accepted")
		}
	}
	if count != 6 {
		t.Fatal(count)
	}
	entries, err := fs.ReadDir(root.FS(), "bin")
	if err != nil || len(entries) != 1 {
		t.Fatal("observer wrote a receipt", err)
	}
}
