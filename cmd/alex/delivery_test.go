package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store/fsroot"
)

type localReadback func(*http.Request) (*http.Response, error)

func (f localReadback) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestLocalDelivery(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"missing", "concurrent", "non-native", "legacy-proof", "old-image", "unbound-node", "short-digest", "failed", "skipped", "stale", "changed", "active", "no-executor", "wrong-gate", "expired", "same-process", "old-hub", "wrong-node", "offline", "stale-heartbeat", "crash", "interrupt", "bad-artifact", "success"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			home, err := fsroot.ResolveHome(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			root, err := home.OpenHub("test", false)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := root.Close(); err != nil {
					t.Error(err)
				}
			}()
			digest := func(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }
			target := localTarget{Platform: "darwin", Source: sourceIdentity{strings.Repeat("b", 40), digest("tree"), true}, Hub: "test", Node: "local", Version: "v1", Artifact: digest("approved"), Previous: digest("old"), OriginRun: "run", Gate: "once", Executor: "controller", HubService: "hub", NodeService: "node", Binary: filepath.Join(root.BasePath, "alex"), Endpoint: "http://127.0.0.1:1234"}
			if err := root.Root.WriteFile("alex", []byte("old"), 0700); err != nil {
				t.Fatal(err)
			}
			staged := "approved"
			if mode == "bad-artifact" {
				staged = "other"
			}
			if err := root.Root.WriteFile(".alex-verified-"+target.Artifact, []byte(staged), 0700); err != nil {
				t.Fatal(err)
			}
			now := time.Now().UTC()
			key, err := target.key()
			if err != nil {
				t.Fatal(err)
			}
			scope := domain.DefaultAuthScope()
			a := deliveryAuthority{Verifier: "independent", Platform: "darwin", Source: target.Source, Executor: target.Executor, Scope: scope, Checks: map[string]checkResult{},
				Origin: domain.Run{ID: "run", TenantID: scope.TenantID, ThreadID: "origin", NodeID: target.Node, State: domain.RunStateSucceeded},
				Gate:   domain.Gate{SpaceID: "space", ID: target.Gate, RunID: "run", ThreadID: "origin", TenantID: scope.TenantID, OwnerUserID: scope.UserID, ActorUserID: scope.UserID, Kind: domain.GateKindHumanQuestion, IdempotencyKey: key, State: domain.GateStateResolved, ChosenOption: "upgrade_local_once", ResolvedAt: new(now.Add(-time.Minute)), ExpiresAt: new(now.Add(time.Hour))}}
			for _, check := range platformChecks(target.Platform) {
				a.Checks[check] = checkResult{"passed", target.Source.Fingerprint, ""}
			}
			switch mode {
			case "non-native":
				a.Platform = "linux"
			case "missing":
				delete(a.Checks, "race-all")
			case "failed", "skipped":
				a.Checks[platformChecks(target.Platform)[8]] = checkResult{mode, target.Source.Fingerprint, "sandbox not applied"}
			case "stale":
				a.Checks["build"] = checkResult{"passed", digest("other"), ""}
			case "active":
				a.Origin.State = domain.RunStateRunning
			case "no-executor":
				a.Executor = ""
			case "wrong-gate":
				a.Gate.IdempotencyKey = "other"
			case "expired":
				a.Gate.ExpiresAt = &now
			}
			restarts := 0
			restored := false
			reads := 0
			d := &localDelivery{root: root, target: target, current: func(context.Context) (deliveryAuthority, error) {
				reads++
				if mode == "changed" && reads == 2 {
					a.Source.Fingerprint = digest("new")
				}
				return a, nil
			}}
			d.client = &http.Client{Transport: localReadback(func(req *http.Request) (*http.Response, error) {
				if req.URL.Host != "127.0.0.1:1234" || req.Method != "GET" {
					t.Fatal("unexpected request")
				}
				hub := openapi.HubRuntimeDTO{ImageBound: new(true), HubId: "test", ProcessId: "hub-old", Version: "v0", FullRevision: strings.Repeat("a", 40), BinarySha256: target.Previous}
				node := openapi.NodeDTO{ImageBound: new(true), Id: target.Node, State: "online", ProcessId: new("node-old"), NodeVersion: new("v0"), FullRevision: new(hub.FullRevision), BinarySha256: new(target.Previous), LastHeartbeatAt: new(now.Add(-time.Second))}
				if restarts == 2 || restored {
					hub.Version, hub.ProcessId, hub.FullRevision, hub.BinarySha256 = target.Version, "hub-new", target.Source.Head, target.Artifact
					node.ProcessId, node.NodeVersion, node.FullRevision, node.BinarySha256, node.LastHeartbeatAt = new("node-new"), new(target.Version), new(target.Source.Head), new(target.Artifact), new(now.Add(-time.Millisecond))
					if !restored {
						switch mode {
						case "old-image":
							hub.BinarySha256 = target.Previous
						case "unbound-node":
							node.ImageBound = new(false)
						case "short-digest":
							hub.BinarySha256 = target.Artifact[:12]
						case "legacy-proof":
							hub.ImageBound = nil
						case "same-process":
							hub.ProcessId = "hub-old"
						case "old-hub":
							hub.FullRevision = strings.Repeat("a", 40)
						case "wrong-node":
							node.Name = target.Node
							node.Id = "not-local"
						case "offline":
							node.State = "offline"
						case "stale-heartbeat":
							node.LastHeartbeatAt = new(now.Add(-time.Hour))
						}
					}
				}
				var payload any
				switch req.URL.Path {
				case "/healthz":
					payload = openapi.HealthResponse{HubId: "test", Status: "ok"}
				case "/api/v1/system":
					payload = hub
				case "/api/v1/nodes":
					payload = []openapi.NodeDTO{node}
				default:
					t.Fatal("unexpected path")
				}
				raw, err := json.Marshal(payload)
				if err != nil {
					t.Fatal(err)
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(raw))}, nil
			})}
			var attempted []byte
			runner := &recordingRunner{handler: func(_ context.Context, req cmdRequest) ([]byte, error) {
				if mode == "concurrent" {
					parallel, lockErr := d.resume(ctx, upgradeDeps{})
					if lockErr == nil {
						t.Fatal("concurrent upgrade accepted", parallel.Phase)
					}
				}
				if req.Name != "launchctl" || len(req.Args) != 3 || req.Args[0] != "kickstart" || req.Args[1] != "-k" {
					t.Fatal("unexpected command", req.Name)
				}
				restarts++
				now = now.Add(time.Second)
				if mode == "crash" || mode == "interrupt" {
					attempted, err = root.Root.ReadFile("runtime/delivery-once.json")
					if err != nil {
						t.Fatal(err)
					}
					var journal deliveryRecord
					if err := json.Unmarshal(attempted, &journal); err != nil || journal.Phase != "attempted" {
						t.Fatal("intent missing before effect", err)
					}
					return nil, context.Canceled
				}
				return nil, nil
			}}
			deps := upgradeDeps{goos: "darwin", runner: runner, now: func() time.Time { return now }, out: io.Discard, delivery: d}
			rec, err := d.resume(ctx, deps)
			installed, readErr := root.Root.ReadFile("alex")
			if readErr != nil {
				t.Fatal(readErr)
			}
			if restarts == 0 {
				if mode == "old-image" || mode == "unbound-node" || mode == "short-digest" || mode == "legacy-proof" || mode == "crash" || mode == "concurrent" || mode == "success" || mode == "interrupt" || mode == "old-hub" || mode == "same-process" || mode == "wrong-node" || mode == "offline" || mode == "stale-heartbeat" {
					t.Fatal("unexpected block", rec.Blockers, err)
				}
				if !errors.Is(err, errDeliveryBlocked) || rec.Phase != "blocked" || len(rec.Blockers) == 0 || string(installed) != "old" {
					t.Fatal(rec.Phase, err)
				}
				return
			}
			if string(installed) != "approved" {
				t.Fatal("did not switch")
			}
			if mode == "success" || mode == "concurrent" {
				if err != nil || rec.Phase != "verified" || restarts != 2 {
					t.Fatal(rec.Phase, err)
				}
			} else if rec.Phase != "unknown" || err == nil {
				t.Fatal("false success", mode, rec.Phase, err)
			}
			// Simulate losing the error handler after the switch. Reopen the exact
			// bytes observed by the restart substitute, without terminating a process.
			if mode == "crash" {
				if err := root.WriteAtomic("runtime/delivery-once.json", attempted, 0600); err != nil {
					t.Fatal(err)
				}
			}
			calls := restarts
			if err := root.Close(); err != nil {
				t.Fatal(err)
			}
			root, err = home.OpenHub("test", false)
			if err != nil {
				t.Fatal(err)
			}
			d.root = root
			if mode == "crash" || mode == "interrupt" {
				again, err := d.resume(ctx, deps)
				if err == nil || again.Phase != "unknown" || restarts != calls {
					t.Fatal("interrupted switch replayed")
				}
			}
			restored = true
			now = now.Add(time.Second)
			for range 2 {
				again, err := d.resume(ctx, deps)
				if err != nil || again.Phase != "verified" || restarts != calls {
					t.Fatal("replay", again.Phase, err, restarts)
				}
			}
		})
	}
}

func TestDeliverySourceAndUntrustedCaller(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close() // Read-only directory handle.
	runner := &recordingRunner{handler: func(_ context.Context, req cmdRequest) ([]byte, error) {
		if req.Name != "git" {
			t.Fatal("unexpected command")
		}
		switch req.Args[3] {
		case "rev-parse":
			return []byte(strings.Repeat("a", 40)), nil
		case "ls-files":
			return []byte("tracked\x00new\x00"), nil
		case "status":
			return []byte("?? new"), nil
		default:
			t.Fatal("not a read")
		}
		return nil, nil
	}}
	if err := root.WriteFile("tracked", []byte("content"), 0600); err != nil {
		t.Fatal(err)
	}
	var previous string
	for _, content := range []string{"one", "two"} {
		if err := root.WriteFile("new", []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		var output bytes.Buffer
		err := requestLocalDelivery(ctx, dir, upgradeDeps{goos: "darwin", runner: runner, out: &output})
		if !errors.Is(err, errDeliveryBlocked) {
			t.Fatal(err)
		}
		var rec deliveryRecord
		if err := json.Unmarshal(output.Bytes(), &rec); err != nil {
			t.Fatal(err)
		}
		if rec.Phase != "blocked" || rec.Target.Source.Clean || rec.Target.Source.Fingerprint == previous || rec.Checks["race-all"].State != "missing" {
			t.Fatal(rec)
		}
		previous = rec.Target.Source.Fingerprint
	}
}

func TestDeliveryRejectsOverrides(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"--handoff"}, {"--handoff", "--local-only", "--no-restart"}, {"--handoff", "--local-only", "--skip-web"}, {"--handoff", "--local-only", "--services=other"}, {"--local-only", "--observe-node=local", "--hub-url=http://invalid.invalid"}, {"--local-only", "--observe-node=local", "--handoff"}} {
		cmd := newUpgradeCmd(new(string))
		cmd.SetArgs(args)
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		if err := cmd.ExecuteContext(t.Context()); err == nil {
			t.Fatal("accepted overrides", args)
		}
	}
}

func TestManagedRunRefusesManualUpgrade(t *testing.T) {
	t.Setenv("ALEX_MANAGED_RUN", "1")
	cmd := newUpgradeCmd(new(string))
	cmd.SetArgs([]string{"--local-only", "--config", "must-not-be-read"})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	if err := cmd.ExecuteContext(t.Context()); !errors.Is(err, errDeliveryBlocked) {
		t.Fatal("expected pre-configuration refusal", err)
	}
}
