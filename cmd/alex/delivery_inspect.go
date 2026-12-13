package main

import (
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/open-alex/alex/internal/store/fsroot"
)

// Local observations never supply a Gate, executor, journal or independent attestations.
type localInspection struct {
	ArtifactSHA256, Revision, Platform, Arch, ArtifactState string
	Recovery                                                string
}

func inspectLocalArtifact(repo string, source sourceIdentity, platform, arch string) (out *localInspection) {
	out = &localInspection{ArtifactState: "unreadable", Recovery: "not_requested"}
	root, err := os.OpenRoot(repo)
	if err != nil {
		return out
	}
	defer func() {
		if err := root.Close(); err != nil {
			out.ArtifactState = "unreadable"
		}
	}()
	info, err := root.Lstat("bin/alex")
	if errors.Is(err, os.ErrNotExist) {
		out.ArtifactState = "missing"
		return out
	}
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return out
	}
	f, err := root.Open("bin/alex")
	if err != nil {
		return out
	}
	defer func() {
		if err := f.Close(); err != nil {
			out.ArtifactState = "unreadable"
		}
	}()
	sum := sha256.New()
	if _, err := io.Copy(sum, f); err != nil {
		return out
	}
	out.ArtifactSHA256 = hex.EncodeToString(sum.Sum(nil))
	bi, err := buildinfo.Read(f)
	if err != nil || bi.Path != "github.com/open-alex/alex/cmd/alex" {
		out.ArtifactState = "not_alex"
		return out
	}
	modified := ""
	for _, setting := range bi.Settings {
		switch setting.Key {
		case "GOOS":
			out.Platform = setting.Value
		case "GOARCH":
			out.Arch = setting.Value
		case "vcs.revision":
			out.Revision = setting.Value
		case "vcs.modified":
			modified = setting.Value
		}
	}
	after, err := root.Lstat("bin/alex")
	if err != nil || !os.SameFile(info, after) || !info.ModTime().Equal(after.ModTime()) || info.Size() != after.Size() {
		out.ArtifactState = "changed"
		return out
	}
	switch {
	case out.Platform != platform || out.Arch != arch:
		out.ArtifactState = "wrong_platform"
	case !validHex(out.Revision, 40) || modified == "":
		out.ArtifactState = "unknown_revision"
	case source.Fingerprint == "":
		out.ArtifactState = "source_unavailable"
	case out.Revision != source.Head:
		out.ArtifactState = "revision_mismatch"
	case modified != "false" || !source.Clean:
		out.ArtifactState = "dirty_source"
	default:
		out.ArtifactState = "revision_matches"
	}
	return out
}

func diagnosticChecks(source sourceIdentity, platform string, i *localInspection) (map[string]checkResult, []string) {
	local := map[string]checkResult{
		"workspace-clean":     {State: "passed", Source: source.Fingerprint},
		"artifact-inspection": {State: "passed", Source: source.Fingerprint, Reason: i.ArtifactState},
	}
	if source.Fingerprint == "" {
		local["workspace-clean"] = checkResult{State: "missing", Reason: "source unavailable"}
	} else if !source.Clean {
		local["workspace-clean"] = checkResult{"failed", source.Fingerprint, "uncommitted changes"}
	}
	if i.ArtifactState != "revision_matches" {
		state := "failed"
		if i.ArtifactState == "missing" || i.ArtifactState == "unknown_revision" || i.ArtifactState == "source_unavailable" {
			state = "missing"
		}
		local["artifact-inspection"] = checkResult{state, source.Fingerprint, i.ArtifactState}
	}
	checks, blockers := reviewChecks(source, platform, local)
	for _, name := range []string{"workspace-clean", "artifact-inspection"} {
		checks[name] = local[name]
		if local[name].State != "passed" {
			blockers = append(blockers, name)
		}
	}
	return checks, blockers
}

// Only the built-in loopback endpoint can receive the existing Hub identity.
// No credential is requested for offline preflight or taken from a checkout.
type observerTransport struct {
	token     string
	transport http.RoundTripper
}

func (t observerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodGet || req.URL.Scheme+"://"+req.URL.Host != defaultHubURL || req.URL.User != nil || t.token == "" {
		return nil, errDeliveryBlocked
	}
	switch req.URL.Path {
	case "/api/v1/system", "/api/v1/nodes":
		req.Header.Set("Authorization", "Bearer "+t.token)
	case "/healthz":
	default:
		return nil, errDeliveryBlocked
	}
	return t.transport.RoundTrip(req)
}

func localObserver(token string) *http.Client {
	if strings.TrimSpace(token) == "" {
		return nil
	}
	return &http.Client{Transport: observerTransport{token, &http.Transport{Proxy: nil, DisableKeepAlives: true}}}
}

// observeLocalDelivery is read-only even when a caller has installation rights.
// It cannot infer that an upgrade occurred from an observation of matching bits.
func observeLocalDelivery(ctx context.Context, repo, node string, deps upgradeDeps, client *http.Client) error {
	if fsroot.ValidateSegment(node) != nil {
		return errDeliveryBlocked
	}
	source, err := sourceSnapshot(ctx, repo, deps.runner)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// A missing checkout must not prevent reading the process evidence.
		source = sourceIdentity{}
	}
	target := localTarget{Hub: fsroot.DefaultHubID, Node: node, Source: source, Platform: deps.goos, Endpoint: defaultHubURL}
	i := inspectLocalArtifact(repo, source, deps.goos, deps.goarch)
	rec := deliveryRecord{Target: target, Inspection: i, Phase: "observation_only"}
	rec.Checks, rec.Blockers = diagnosticChecks(source, deps.goos, i)
	rec.Blockers = append(rec.Blockers, "observation only; no independent execution or approval")
	i.Recovery = "identity_unavailable"
	if client != nil {
		reader := localDelivery{target: target, client: client}
		rec.Observed, err = reader.observe(ctx, deps.now())
		if err != nil {
			i.Recovery = "readback_unavailable"
		} else {
			i.Recovery = compareLive(i, rec.Observed)
		}
	}
	data, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintln(deps.out, string(data)); err != nil {
		return err
	}
	if i.Recovery != "observed_match" {
		return errDeliveryBlocked
	}
	return nil
}

func compareLive(i *localInspection, o liveObservation) string {
	switch {
	case !o.Healthy:
		return "hub_unconfirmed"
	case !o.Online:
		return "node_unconfirmed"
	case o.Hub.ID == o.Node.ID:
		return "same_process"
	case i.ArtifactState != "revision_matches":
		return "artifact_unconfirmed"
	case !validHex(i.Revision, 40) || o.Hub.Version == "" || o.Node.Version == "" || o.Hub.Version != o.Node.Version:
		return "version_unconfirmed"
	case o.Hub.Revision != i.Revision || o.Node.Revision != i.Revision:
		return "revision_mismatch"
	case !validHex(o.Hub.Digest, 64) || !validHex(o.Node.Digest, 64):
		return "image_unconfirmed"
	case o.Hub.Digest != i.ArtifactSHA256 || o.Node.Digest != i.ArtifactSHA256:
		return "binary_mismatch"
	default:
		return "observed_match"
	}
}
