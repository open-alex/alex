package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store/fsroot"
	"golang.org/x/sys/unix"
)

var errDeliveryBlocked = errors.New("local delivery blocked")

type sourceIdentity struct {
	Head, Fingerprint string
	Clean             bool
}
type checkResult struct{ State, Source, Reason string }
type localTarget struct {
	Platform                                                          string
	Source                                                            sourceIdentity
	Hub, Node, Version, Artifact, Previous, OriginRun, Gate, Executor string
	HubService, NodeService, Binary, Endpoint                         string
}
type deliveryRecord struct {
	Target           localTarget
	Checks           map[string]checkResult
	Phase            string
	Blockers         []string
	Before, Observed liveObservation
	AttemptedAt      time.Time
	Inspection       *localInspection `json:",omitempty"`
}

// This dependency is deliberately absent in an ordinary CLI or interactive Run.
// The executor owns the protected journal, staged artifact and authoritative reads.
type localDelivery struct {
	root    *fsroot.HubRoot
	target  localTarget
	client  *http.Client
	current func(context.Context) (deliveryAuthority, error)
}
type deliveryAuthority struct {
	Scope    domain.AuthScope
	Origin   domain.Run
	Gate     domain.Gate
	Checks   map[string]checkResult
	Executor string
	Verifier string
	Platform string
	Source   sourceIdentity
}

func platformChecks(platform string) []string {
	names := []string{"format", "vet", "fix", "lint", "contracts", "web", "build", "race-all"}
	switch platform {
	case "darwin":
		return append(names, "TestOSSandboxBlocksSecretsAndReadOnlyWrites", "TestOSSandboxAllowsWorktreeGitCommit")
	case "linux":
		return append(names, "TestBuildBwrapArgsIsolationAndReadOnly", "linux-bwrap-native")
	default:
		return append(names, "unsupported-platform")
	}
}

func reviewChecks(source sourceIdentity, platform string, results map[string]checkResult) (map[string]checkResult, []string) {
	requiredChecks := platformChecks(platform)
	checks := make(map[string]checkResult, len(requiredChecks))
	var blockers []string
	for _, name := range requiredChecks {
		r, ok := results[name]
		switch {
		case name == "unsupported-platform":
			r = checkResult{"unsupported", source.Fingerprint, "no supported local upgrade and sandbox policy for target"}
		case !ok:
			r = checkResult{"missing", source.Fingerprint, "require independent evidence for this exact source"}
		case r.Source != source.Fingerprint:
			r.State = "stale"
			r.Reason = "source changed; repeat verification"
		case r.State != "passed" && r.State != "failed":
			r.State = "missing"
			r.Reason = "skipped or incomplete check"
		}
		if r.State != "passed" {
			blockers = append(blockers, name)
		}
		checks[name] = r
	}
	if source.Fingerprint != "" && !source.Clean {
		blockers = append(blockers, "require an immutable clean revision before installation")
	}
	return checks, blockers
}

// sourceSnapshot hashes names, modes and bytes, including untracked source and deletions.
// It is a diagnostic, never an attestation or a reason to execute a checkout.
func sourceSnapshot(ctx context.Context, repo string, runner cmdRunner) (id sourceIdentity, retErr error) {
	git := func(args ...string) ([]byte, error) {
		return runner.Run(ctx, cmdRequest{Name: "git", Dir: repo, Args: append([]string{"--no-optional-locks", "-c", "core.fsmonitor=false"}, args...)})
	}
	rev, err := git("rev-parse", "HEAD")
	if err != nil {
		return id, err
	}
	id.Head = strings.TrimSpace(string(rev))
	names, err := git("ls-files", "--cached", "--others", "--exclude-standard", "-z")
	if err != nil {
		return id, err
	}
	root, err := os.OpenRoot(repo)
	if err != nil {
		return id, err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	sum := sha256.New()
	if _, err := fmt.Fprintln(sum, id.Head); err != nil {
		return id, err
	}
	for raw := range bytes.SplitSeq(names, []byte{0}) {
		if len(raw) == 0 {
			continue
		}
		if err := ctx.Err(); err != nil {
			return id, err
		}
		name := string(raw)
		info, err := root.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			if _, err := fmt.Fprintf(sum, "%q deleted\n", name); err != nil {
				return id, err
			}
			continue
		}
		if err != nil {
			return id, err
		}
		if !info.Mode().IsRegular() {
			return id, fmt.Errorf("unsupported source entry: %w", domain.ErrInvalidInput)
		}
		digest, err := rootDigest(root, name)
		if err != nil {
			return id, err
		}
		if _, err := fmt.Fprintf(sum, "%q %o %s\n", name, info.Mode().Perm(), digest); err != nil {
			return id, err
		}
	}
	status, err := git("status", "--porcelain=v1", "--untracked-files=normal", "--ignore-submodules=none")
	if err != nil {
		return id, err
	}
	id.Clean = len(status) == 0
	id.Fingerprint = hex.EncodeToString(sum.Sum(nil))
	return id, nil
}

func rootDigest(root *os.Root, name string) (string, error) {
	f, err := root.Open(name)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	_, err = io.Copy(h, f)
	if err = errors.Join(err, f.Close()); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func requestLocalDelivery(ctx context.Context, repo string, deps upgradeDeps) error {
	var record deliveryRecord
	var err error
	if deps.delivery == nil {
		source, e := sourceSnapshot(ctx, repo, deps.runner)
		if e != nil {
			return e
		}
		record.Target.Source = source
		record.Target.Platform = deps.goos
		record.Phase = "blocked"
		record.Inspection = inspectLocalArtifact(repo, source, deps.goos, deps.goarch)
		record.Checks, record.Blockers = diagnosticChecks(source, deps.goos, record.Inspection)
		record.Blockers = append(record.Blockers, "trusted local executor, terminal origin Run, exact Gate and staged binary required")
		err = errDeliveryBlocked
	} else {
		record, err = deps.delivery.resume(ctx, deps)
	}
	data, encodeErr := json.Marshal(record)
	if encodeErr != nil {
		return errors.Join(err, encodeErr)
	}
	if deps.delivery == nil {
		// Advisory only. Never load this untrusted workspace file as authority.
		if e := savePreflight(repo, record.Target.Source.Fingerprint, data); e != nil {
			return errors.Join(err, e)
		}
	}
	_, writeErr := fmt.Fprintln(deps.out, string(data))
	return errors.Join(err, writeErr)
}

func savePreflight(repo, fingerprint string, data []byte) (retErr error) {
	root, err := os.OpenRoot(repo)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	if err := root.MkdirAll("bin", 0700); err != nil {
		return err
	}
	tmp := "bin/.delivery-" + domain.NewID()
	file, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	if err = errors.Join(err, file.Sync(), file.Close()); err != nil {
		return errors.Join(err, root.Remove(tmp))
	}
	if err := root.Rename(tmp, "bin/local-delivery-"+fingerprint+".json"); err != nil {
		return errors.Join(err, root.Remove(tmp))
	}
	return nil
}

func validHex(s string, n int) bool {
	_, err := hex.DecodeString(s)
	return len(s) == n && err == nil
}

func (t localTarget) key() (string, error) {
	raw, err := json.Marshal(t, json.Deterministic(true))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("local-upgrade:%x", sha256.Sum256(raw)), nil
}

func (t localTarget) blockers(a deliveryAuthority, now time.Time) ([]string, error) {
	key, err := t.key()
	if err != nil {
		return nil, err
	}
	var reasons []string
	if !validHex(t.Source.Head, 40) || !validHex(t.Source.Fingerprint, 64) || !validHex(t.Artifact, 64) || t.Source != a.Source || !t.Source.Clean || t.Version == "" || t.Hub == "" || t.Node == "" || t.HubService == "" || t.NodeService == "" || t.NodeService == t.HubService || !filepath.IsAbs(t.Binary) || filepath.Clean(t.Binary) != t.Binary {
		reasons = append(reasons, "target or source mismatch")
	}
	r, g := a.Origin, a.Gate
	if (t.Platform != "darwin" && t.Platform != "linux") || a.Platform != t.Platform || a.Verifier == "" || a.Verifier == t.OriginRun {
		reasons = append(reasons, "independent native evidence for the exact target platform required")
	}
	if r.ThreadID == "" || t.Executor == "" || a.Executor != t.Executor || t.Executor == r.ID || t.OriginRun == "" || r.ID != t.OriginRun || r.State != domain.RunStateSucceeded || r.ReadOnly || r.NodeID != t.Node || r.TenantID != a.Scope.TenantID || a.Scope.UserID == "" || a.Scope.TenantID == "" {
		reasons = append(reasons, "independent executor and completed writable origin required")
	}
	if g.StepID != r.StepID || g.SpaceID == "" || t.Gate == "" || g.ID != t.Gate || g.Kind != domain.GateKindHumanQuestion || g.State != domain.GateStateResolved || g.RunID != r.ID || g.MatterID != r.MatterID || g.ThreadID != r.ThreadID || g.OwnerUserID != a.Scope.UserID || g.ActorUserID != a.Scope.UserID || g.TenantID != a.Scope.TenantID || g.IdempotencyKey != key || g.ChosenOption != "upgrade_local_once" || g.ResolvedAt == nil || g.ResolvedAt.After(now) || g.ExpiresAt == nil || !g.ExpiresAt.After(now) {
		reasons = append(reasons, "fresh owner approval for this exact local target required")
	}
	return reasons, nil
}

// resume never uses checkout-controlled receipts for authority. The durable
// attempt precedes all effects; any later invocation is observation-only.
func (d *localDelivery) resume(ctx context.Context, deps upgradeDeps) (rec deliveryRecord, retErr error) {
	if d.root == nil || d.root.Root == nil || d.root.HubID != d.target.Hub || d.current == nil || d.client == nil || fsroot.ValidateSegment(d.target.Gate) != nil {
		return rec, errDeliveryBlocked
	}
	lock, err := d.root.Root.OpenFile("runtime/delivery.lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return rec, err
	}
	defer func() { retErr = errors.Join(retErr, lock.Close()) }()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return rec, err
	}
	path := "runtime/delivery-" + d.target.Gate + ".json"
	save := func() error {
		data, err := json.Marshal(rec)
		if err != nil {
			return err
		}
		if err := d.root.WriteAtomic(path, data, 0600); err != nil {
			return err
		}
		dir, err := d.root.Root.Open("runtime")
		if err != nil {
			return err
		}
		return errors.Join(dir.Sync(), dir.Close())
	}
	data, err := d.root.Root.ReadFile(path)
	switch {
	case err == nil:
		if err := json.Unmarshal(data, &rec); err != nil {
			return rec, err
		}
		if rec.Target != d.target {
			return rec, errDeliveryBlocked
		}
		switch rec.Phase {
		case "verified", "attempted", "unknown":
			return d.reconcile(ctx, &rec, save, deps.now())
		case "blocked", "planned":
		default:
			return rec, errDeliveryBlocked
		}
	case !errors.Is(err, os.ErrNotExist):
		return rec, err
	default:
		rec.Target = d.target
	}
	if err := d.prepare(ctx, &rec, deps.goos, deps.now()); err != nil {
		rec.Phase = "blocked"
		return rec, errors.Join(err, save())
	}
	rec.Phase = "planned"
	if err := save(); err != nil {
		return rec, err
	}
	if err := d.prepare(ctx, &rec, deps.goos, deps.now()); err != nil {
		rec.Phase = "blocked"
		return rec, errors.Join(err, save())
	}
	rec.Phase = "attempted"
	rec.AttemptedAt = deps.now().UTC()
	if err := save(); err != nil {
		return rec, err
	}
	if err := d.switchLocal(ctx, deps); err != nil {
		rec.Phase = "unknown"
		rec.Blockers = []string{"interrupted after attempt; reconcile without repeating effects"}
		return rec, errors.Join(err, save())
	}
	return d.reconcile(ctx, &rec, save, deps.now())
}
