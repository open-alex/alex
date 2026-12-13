package main

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
)

type processProof struct{ ID, Version, Revision, Digest string }
type liveObservation struct {
	Hub, Node       processProof
	Healthy, Online bool
	Slots           int
	Heartbeat       time.Time
}

const localHeartbeatLimit = 45 * time.Second

// The client is supplied by the trusted executor. Never forward its authorization
// through a redirect or resolve an arbitrary hostname from a plan.
func (d *localDelivery) read(ctx context.Context, path string, result any) (retErr error) {
	u, err := url.Parse(d.target.Endpoint)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || !net.ParseIP(u.Hostname()).IsLoopback() || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return errDeliveryBlocked
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.target.Endpoint+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Cache-Control", "no-cache")
	client := *d.client
	client.Timeout = defaultUpgradeHTTPTimeout
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, resp.Body.Close()) }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("readback %s HTTP %d", path, resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxNodesAPIBodyBytes+1))
	if err != nil {
		return err
	}
	if len(raw) > maxNodesAPIBodyBytes {
		return domain.ErrInvalidInput
	}
	return json.Unmarshal(raw, result)
}

// Unbound path digests and abbreviated identifiers are never image evidence.
func boundImageDigest(bound *bool, digest string) string {
	if bound == nil || !*bound || !validHex(digest, 64) {
		return ""
	}
	return digest
}

func (d *localDelivery) observe(ctx context.Context, now time.Time) (liveObservation, error) {
	var o liveObservation
	var health openapi.HealthResponse
	if err := d.read(ctx, "/healthz", &health); err != nil {
		return o, err
	}
	var hub openapi.HubRuntimeDTO
	if err := d.read(ctx, "/api/v1/system", &hub); err != nil {
		return o, err
	}
	o.Hub = processProof{hub.ProcessId, hub.Version, hub.FullRevision, boundImageDigest(hub.ImageBound, hub.BinarySha256)}
	o.Healthy = health.Status == "ok" && health.HubId == d.target.Hub && hub.HubId == d.target.Hub && o.Hub.ID != ""
	var nodes []openapi.NodeDTO
	if err := d.read(ctx, "/api/v1/nodes", &nodes); err != nil {
		return o, err
	}
	for _, n := range nodes {
		if n.Id != d.target.Node {
			continue
		}
		if n.NodeVersion != nil {
			o.Node.Version = *n.NodeVersion
		}
		if n.NodeCommit != nil {
			o.Node.Revision = *n.NodeCommit
		}
		if n.ProcessId != nil {
			o.Node.ID = *n.ProcessId
		}
		if n.FullRevision != nil {
			o.Node.Revision = *n.FullRevision
		}
		if n.BinarySha256 != nil {
			o.Node.Digest = boundImageDigest(n.ImageBound, *n.BinarySha256)
		}
		if n.LastHeartbeatAt == nil {
			return o, nil
		}
		o.Heartbeat = *n.LastHeartbeatAt
		o.Slots = n.ActiveSlots
		age := now.Sub(o.Heartbeat)
		o.Online = n.State == string(domain.NodeStateOnline) && o.Node.ID != "" && (n.Revoked == nil || !*n.Revoked) && age >= 0 && age <= localHeartbeatLimit
		return o, nil
	}
	return o, nil
}

func (d *localDelivery) prepare(ctx context.Context, r *deliveryRecord, platform string, now time.Time) error {
	a, err := d.current(ctx)
	if err != nil {
		r.Blockers = []string{"authoritative evidence unavailable"}
		return err
	}
	r.Checks, r.Blockers = reviewChecks(d.target.Source, d.target.Platform, a.Checks)
	if d.target.Platform != platform {
		r.Blockers = append(r.Blockers, "executor platform differs from target")
	}
	failures, err := d.target.blockers(a, now)
	if err != nil {
		return err
	}
	r.Blockers = append(r.Blockers, failures...)
	if len(r.Blockers) > 0 {
		return errDeliveryBlocked
	}
	o, err := d.observe(ctx, now)
	r.Before = o
	if err != nil || !o.Healthy || !o.Online || o.Slots != 0 || o.Hub.ID == o.Node.ID || !validHex(d.target.Previous, 64) || o.Hub.Digest != d.target.Previous || o.Node.Digest != d.target.Previous || d.target.Previous == d.target.Artifact {
		r.Blockers = []string{"require identified healthy Hub and idle online Node on the authorized previous binary"}
		return errors.Join(errDeliveryBlocked, err)
	}
	if err := d.checkFiles(); err != nil {
		r.Blockers = []string{"staged or installed binary digest mismatch"}
		return errors.Join(errDeliveryBlocked, err)
	}
	return nil
}

func (d *localDelivery) checkFiles() (retErr error) {
	root, err := os.OpenRoot(filepath.Dir(d.target.Binary))
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	for name, want := range map[string]string{filepath.Base(d.target.Binary): d.target.Previous, ".alex-verified-" + d.target.Artifact: d.target.Artifact} {
		info, err := root.Lstat(name)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
			return errDeliveryBlocked
		}
		got, err := rootDigest(root, name)
		if err != nil {
			return err
		}
		if got != want {
			return errDeliveryBlocked
		}
	}
	return nil
}

// Only a previously verified artifact in the executor's protected installation
// directory is eligible. No builds or workspace commands run in this context.
func (d *localDelivery) switchLocal(ctx context.Context, deps upgradeDeps) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := d.checkFiles(); err != nil {
		return err
	}
	staged := filepath.Join(filepath.Dir(d.target.Binary), ".alex-verified-"+d.target.Artifact)
	if err := replaceLocalBinary(staged, d.target.Binary); err != nil {
		return err
	}
	return restartLocalServices(ctx, []string{d.target.HubService, d.target.NodeService}, false, deps)
}

func (d *localDelivery) reconcile(ctx context.Context, r *deliveryRecord, save func() error, now time.Time) (deliveryRecord, error) {
	o, err := d.observe(ctx, now)
	r.Observed = o
	r.Phase = "unknown"
	r.Blockers = nil
	matches := func(p processProof, old string) bool {
		return validHex(d.target.Artifact, 64) && old != "" && p.ID != "" && p.ID != old && p.Revision == d.target.Source.Head && p.Digest == d.target.Artifact && p.Version == d.target.Version
	}
	if err != nil || !o.Healthy || !matches(o.Hub, r.Before.Hub.ID) {
		r.Blockers = append(r.Blockers, "Hub identity, version or health not confirmed")
	}
	if err != nil || !o.Online || !o.Heartbeat.After(r.AttemptedAt) || !matches(o.Node, r.Before.Node.ID) || o.Node.ID == o.Hub.ID {
		r.Blockers = append(r.Blockers, "Node restart, version or fresh heartbeat not confirmed")
	}
	if len(r.Blockers) == 0 {
		r.Phase = "verified"
	} else {
		err = errors.Join(errDeliveryBlocked, err)
	}
	return *r, errors.Join(err, save())
}
